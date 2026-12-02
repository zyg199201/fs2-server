package fs2server

// fighttrigger.go 灵兽触发技框架（设计 2026-12-02-summon-trigger-hooks §6.1-6.4）：
// EffectDef 扩 trigger 类型（on=hit/attacked/enter/leave/death/round/cast，
// chance_formula 几率公式，effects 嵌套效果序列），引擎在 6 个事件点统一
// fireTriggers；触发体复用 runEffectDefs 走四道咽喉（数据驱动，与 M5 同构）。
//
// 事件接线全景：
//   hit/attacked → 咽喉⑦ passiveOnDamage 末尾（攻击侧/受击侧各一次）
//   death/leave  → runOnDeath 死亡后置钩子（leave 先于 death，同组先后触发）
//   round/enter  → settleTurn 回合开始（enter 首回合一次性，EnterFired 去重）
//   cast         → castPlan 非壳计划发射后（玩家/灵兽/敌方统一覆盖）
//
// 防互递归：ctx.TriggerDepth 限深 2（trigger→cast_skill→trigger 链路），配合
// env.Depth（cast_skill/on_death 已有）双闸。
//
// 几率口径：chance_formula 在持有者属性 scope 求值（0~100 百分比），缺省 100
// 必触发；掷骰 rand.Intn(100) < chance。公式取值失败视为不触发（数据错误
// 不放大成战斗异常，注记在管道 _why_impl）。

import (
	"log"
	"math/rand"
	"sort"
	"strings"
)

// TriggerDef 一条已解析的触发声明（by_id effect_defs 中 type=="trigger" 的条目）。
type TriggerDef struct {
	On       string   // 事件名（枚举见上）
	Chance   string   // 几率公式（空=100%）
	Source   string   // 来源技能 id（错误信息/env.SkillID 用）
	Effect   []Effect // 嵌套效果序列
	WhenCast []string // cast 事件限定：触发源技能名须在列（悔梦/沉梦「使用XX技能时」）
	Cond     string   // 伤害类型限定：physical/magic（复仇反击限物理、灭灵限法术）
}

// TriggerMeta 事件上下文（hit/attacked 的伤害信息与相对方）。
type TriggerMeta struct {
	Other    int32  // 相对方：hit=被打者 / attacked=攻击者；其余事件 0
	Dmg      int32  // 本次伤害值（heal_pct_of_damage 等原语消费）
	Physical bool   // 本次伤害是否物理
	Skill    string // cast 事件的技能 id
}

// triggerEventSet trigger.def 的 on 枚举（数据校验与路由用）。
var triggerEventSet = map[string]bool{
	"hit": true, "attacked": true, "enter": true, "leave": true,
	"death": true, "round": true, "cast": true,
}

// parseTriggerDef 从 effect_defs 条目解析触发声明；on 缺失/非法返回 nil
// （管道自校验会拦截，Go 侧双保险）。
func parseTriggerDef(def Effect, source string) *TriggerDef {
	on, _ := def.Params["on"].(string)
	if !triggerEventSet[on] {
		return nil
	}
	t := &TriggerDef{On: on, Source: source}
	if ch, ok := def.Params["chance_formula"].(string); ok {
		t.Chance = ch
	}
	if raw, ok := def.Params["effects"].([]any); ok {
		t.Effect = effectsFromJSON(raw)
	}
	if wc, ok := def.Params["when_cast"].([]any); ok {
		for _, x := range wc {
			if s, ok := x.(string); ok {
				t.WhenCast = append(t.WhenCast, s)
			}
		}
	}
	if c, ok := def.Params["cond"].(string); ok {
		t.Cond = c
	}
	return t
}

// triggerPasses 事件附加条件（meta 上下文 + 声明限定）：cast 技能名限定与
// 伤害类型限定（physical/magic）。不满足返回 false。
func (t *TriggerDef) triggerPasses(meta TriggerMeta, skillName string) bool {
	if len(t.WhenCast) > 0 {
		if skillName == "" {
			return false
		}
		hit := false
		for _, n := range t.WhenCast {
			if n == skillName {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	switch t.Cond {
	case "physical":
		if !meta.Physical {
			return false
		}
	case "magic":
		if meta.Physical {
			return false
		}
	}
	return true
}

// triggerSkillName cast 事件的技能名解析（技能 id → by_id name；
// 非法 id/未收录返回空）。
func triggerSkillName(skillID string) string {
	if skillID == "" {
		return ""
	}
	data, err := LoadSkillData()
	if err != nil {
		return ""
	}
	if info := data.ByID[skillID]; info != nil {
		return info.Name
	}
	return ""
}

// collectSummonTriggers 从灵兽技能原始 id 集合收集触发声明（SkillLib ∪ Skills
// 双集合，归一走 summonSkillDataLookup——pet base 无尾位、fabao 7 位带尾位）。
func collectSummonTriggers(data *SkillDataFile, raw []string) []TriggerDef {
	seen := map[string]bool{}
	out := []TriggerDef{}
	for _, id := range raw {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		info := summonSkillDataLookup(data, id)
		if info == nil {
			continue
		}
		for _, def := range info.EffectDefs {
			if def.Type != "trigger" {
				continue
			}
			if t := parseTriggerDef(def, id); t != nil {
				out = append(out, *t)
			}
		}
	}
	return out
}

// registerSummonTriggers 开战登记灵兽触发声明（fightflow StartFight 调用，
// 与 registerSummonPassives 同点同源）。战斗中不重复遍历技能表。
func registerSummonTriggers(ctx *TurnCtx, fid int32, skillRaw []string) {
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 灵兽触发登记跳过（技能表加载失败）: %v", err)
		return
	}
	defs := collectSummonTriggers(data, skillRaw)
	if len(defs) > 0 {
		ctx.triggers[fid] = append(ctx.triggers[fid], defs...)
	}
}

// —— TurnCtx 触发缓存（M5 触发框架基建）——

// TriggersOf 某单位某事件的触发声明列表（无则空）。
func (c *TurnCtx) TriggersOf(fid int32, event string) []TriggerDef {
	out := []TriggerDef{}
	for _, t := range c.triggers[fid] {
		if t.On == event {
			out = append(out, t)
		}
	}
	return out
}

// TriggerHolders 已登记触发的全部单位（排序稳定，测试断言友好）。
func (c *TurnCtx) TriggerHolders() []int32 {
	out := make([]int32, 0, len(c.triggers))
	for fid, defs := range c.triggers {
		if len(defs) > 0 {
			out = append(out, fid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// EnterFired / MarkEnterFired enter 事件一次性语义（首回合触发后不再重复）。
func (c *TurnCtx) EnterFired(fid int32) bool { return c.enterFired[fid] }
func (c *TurnCtx) MarkEnterFired(fid int32) { c.enterFired[fid] = true }

// —— 引擎侧触发放射 ——

// triggerExprs 收集触发声明内全部公式（嵌套效果 formula/value_formula 等 +
// 几率公式），持有者 scope 一次构建。
func (t *TriggerDef) triggerExprs() []string {
	exprs := []string{}
	if t.Chance != "" {
		exprs = append(exprs, t.Chance)
	}
	for _, ef := range t.Effect {
		for _, key := range formulaParamKeys {
			if v, ok := ef.Params[key].(string); ok && strings.Contains(v, "#") {
				exprs = append(exprs, v)
			}
		}
	}
	return exprs
}

// formulaParamKeys 嵌套效果里可能含公式的参数键（求值 scope 构建用；漏键的
// 后果只是该变量回退 0，与 M5 公式访问器口径一致）。
var formulaParamKeys = []string{"formula", "formula2", "value", "chance_formula", "pct", "amount"}

// fireTriggers 引擎内触发放射（hit/attacked 事件走当前动作组，行随主计划
// 一起下发；round/enter/death/leave/cast 走 fireStandaloneTriggers 独立计划）。
func (e *engine) fireTriggers(event string, holder int32, meta TriggerMeta) {
	if holder == 0 || e.ctx.TriggerDepth > 2 {
		return
	}
	defs := e.ctx.TriggersOf(holder, event)
	if len(defs) == 0 {
		return
	}
	e.ctx.TriggerDepth++
	defer func() { e.ctx.TriggerDepth-- }()
	for _, t := range defs {
		if event == "enter" && e.ctx.EnterFired(holder) {
			continue
		}
		exprs := t.triggerExprs()
		scope := map[string]uint64{}
		for _, ex := range exprs {
			for k, v := range e.holderScope(holder, ex) {
				scope[k] = v
			}
		}
		// 几率掷骰：公式求值失败视为不触发（数据错误不放大成战斗异常）
		if t.Chance != "" {
			ch, err := evalSkillExpr(t.Chance, scope)
			if err != nil || ch <= 0 {
				continue
			}
			if ch < 100 && rand.Intn(100) >= int(ch) {
				continue
			}
		}
		// 缺省目标：hit/attacked 指向相对方（一刀两断打被打者、反震打攻击者），
		// 其余事件指向持有者自身（保佑/瞩目类上状态）。
		def := holder
		if event == "hit" || event == "attacked" {
			def = meta.Other
		}
		force, order := int32(1), fightSelfOrder
		if p, ok := e.ctx.positions[holder]; ok {
			force, order = p.force, p.order
		}
		env := &EffectEnv{
			Caster:    holder,
			SkillID:   t.Source,
			Scope:     scope,
			CmdForce:  force,
			CmdOrder:  order,
			GroupSpec: &targetSpec{FixedSet: true, Fixed: def},
			Depth:     e.env.Depth + 1,
			NoTrigger: true,
			TriggerOther:    meta.Other,
			TriggerDmg:      meta.Dmg,
			TriggerPhysical: meta.Physical,
		}
		// 事件附加条件：cast 技能名限定（悔梦/沉梦）与伤害类型限定（复仇限物理）
		if !t.triggerPasses(meta, triggerSkillName(meta.Skill)) {
			continue
		}
		if err := runEffectDefs(e.ctx, e.g, t.Effect, env); err != nil {
			log.Printf("fight: 触发技结算失败 fid=%d event=%s src=%s: %v", holder, event, t.Source, err)
		}
		if event == "enter" {
			e.ctx.MarkEnterFired(holder)
		}
	}
}

// fireStandaloneTriggers 独立触发放射（round/enter/death/leave/cast）：自建
// ActionGroup 走 castPlan 发 tick 壳计划（与 runOnDeath 同款发射路径，不直接
// sendPacket）。多事件一次遍历共享同一组（leave/death 同点先后）。
func (s *Server) fireStandaloneTriggers(sess *session, tables *FightTables, fid int32, meta TriggerMeta, events ...string) {
	fs := sess.battle
	if fs == nil || fs.Finishing || fs.Ctx == nil || fs.Ctx.TriggerDepth > 2 {
		return
	}
	total := []TriggerDef{}
	for _, ev := range events {
		total = append(total, fs.Ctx.TriggersOf(fid, ev)...)
	}
	if len(total) == 0 {
		return
	}
	fs.Ctx.TriggerDepth++
	defer func() { fs.Ctx.TriggerDepth-- }()

	g := &ActionGroup{}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[fid]; ok {
		force, order = p.force, p.order
	}
	for _, t := range total {
		if t.On == "enter" && fs.Ctx.EnterFired(fid) {
			continue
		}
		e := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{
			Caster: fid, SkillID: t.Source, Scope: map[string]uint64{},
			CmdForce: force, CmdOrder: order,
			GroupSpec: &targetSpec{FixedSet: true, Fixed: fid},
			NoTrigger: true,
			TriggerOther:    meta.Other,
			TriggerDmg:      meta.Dmg,
			TriggerPhysical: meta.Physical,
		}}
		scope := map[string]uint64{}
		for _, ex := range t.triggerExprs() {
			for k, v := range e.holderScope(fid, ex) {
				scope[k] = v
			}
		}
		e.env.Scope = scope
		if t.Chance != "" {
			ch, err := evalSkillExpr(t.Chance, scope)
			if err != nil || ch <= 0 {
				continue
			}
			if ch < 100 && rand.Intn(100) >= int(ch) {
				continue
			}
		}
		// 事件附加条件（悔梦/沉梦 cast 技能名限定等）
		if !t.triggerPasses(meta, triggerSkillName(meta.Skill)) {
			continue
		}
		if err := runEffectDefs(fs.Ctx, g, t.Effect, e.env); err != nil {
			log.Printf("fight: 触发技结算失败 fid=%d event=%s src=%s: %v", fid, t.On, t.Source, err)
		}
		if t.On == "enter" {
			fs.Ctx.MarkEnterFired(fid)
		}
	}
	if len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0 {
		return
	}
	plan := CastPlan{CasterID: fid, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	s.castPlan(sess, &plan, tables)
}

// fireScheduledTriggers 回合开始的调度型触发（round + 首次 enter）：遍历全部
// 已登记触发单位，逐个独立发射。settleTurn 回合起点调用（tables 加载后，
// 操作者行动前——入场技先于本回合出手生效，保佑/瞩目口径）。
func (s *Server) fireScheduledTriggers(sess *session, tables *FightTables) {
	fs := sess.battle
	for _, fid := range fs.Ctx.TriggerHolders() {
		meta := TriggerMeta{}
		s.fireStandaloneTriggers(sess, tables, fid, meta, "round")
		// enter 首回合一次性（EnterFired 去重在 fireTriggers/fireStandalone 内）
		if !fs.Ctx.EnterFired(fid) {
			if len(fs.Ctx.TriggersOf(fid, "enter")) > 0 {
				s.fireStandaloneTriggers(sess, tables, fid, meta, "enter")
			} else {
				// 无 enter 声明也标记，避免每回合重复扫描
				fs.Ctx.MarkEnterFired(fid)
			}
		}
	}
}

// _ 触发事件名常量（调用点可读性）。
var (
	TriggerHit      = "hit"
	TriggerAttacked = "attacked"
	TriggerEnter    = "enter"
	TriggerLeave    = "leave"
	TriggerDeath    = "death"
	TriggerRound    = "round"
	TriggerCast     = "cast"
)

// ---------- stat_mod 属性注入通道（#61，设计 §6.5） ----------

// applyAttrMod stat_mod 叠加（BattleState.Attr/Attrs 查询路径调用）：增量可
// 为负（狂怒攻击-10%），钳 0 下限。
func (fs *BattleState) applyAttrMod(fid int32, key string, v uint64) uint64 {
	m := fs.SummonAttrMods[fid]
	if len(m) == 0 {
		return v
	}
	d, ok := m[key]
	if !ok || d == 0 {
		return v
	}
	nv := int64(v) + d
	if nv < 0 {
		nv = 0
	}
	return uint64(nv)
}

// collectSummonStatMods 收集 stat_mod 声明并按持有者属性快照求值：返回
// attr → 增量合计（同 attr 多技叠加）。三形态：pct（百分比，可负——负号
// 走 Go 侧计算）、formula（绝对增量公式）、value（数值直填）。
func collectSummonStatMods(data *SkillDataFile, raw []string, scope map[string]uint64) map[string]int64 {
	seen := map[string]bool{}
	mods := map[string]int64{}
	for _, id := range raw {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		info := summonSkillDataLookup(data, id)
		if info == nil {
			continue
		}
		for _, def := range info.EffectDefs {
			if def.Type != "stat_mod" {
				continue
			}
			attr, _ := def.Params["attr"].(string)
			if attr == "" {
				continue
			}
			delta := int64(0)
			switch {
			case def.Params["pct"] != nil:
				// 百分比形态（可负：狂怒/震爆「攻击降低10%」）——按当前属性值
				// 计算。表达式引擎按 brief 不支持负中间结果，负增量走本形态。
				pf, _ := def.Params["pct"].(float64)
				base := scope[attr]
				delta = int64(float64(base) * pf / 100)
			case def.Params["formula"] != nil:
				f, _ := def.Params["formula"].(string)
				v, err := evalSkillExpr(f, scope)
				if err != nil {
					log.Printf("fight: stat_mod 公式求值失败 fid技能=%s attr=%s: %v", id, attr, err)
					continue
				}
				delta = int64(v)
			default:
				f, _ := def.Params["value"].(float64)
				delta = int64(f)
			}
			mods[attr] += delta
		}
	}
	return mods
}

// registerSummonStatMods 开战结算灵兽 stat_mod（fightflow StartFight 调用）：
// 一次性注入 BattleState 叠加层，战斗中 Attr/Attrs 查询实时生效（暴击率换算、
// 伤害公式 scope 都经 AttrOf 走本层）。不进 fireTriggers。
func registerSummonStatMods(fs *BattleState, fid int32, s *SummonInstance, skillRaw []string) {
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 灵兽 stat_mod 登记跳过（技能表加载失败）: %v", err)
		return
	}
	mods := collectSummonStatMods(data, skillRaw, summonAttrs(s))
	if len(mods) == 0 {
		return
	}
	if fs.SummonAttrMods == nil {
		fs.SummonAttrMods = map[int32]map[string]int64{}
	}
	fs.SummonAttrMods[fid] = mods
}
