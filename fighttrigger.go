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
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"fs2server/fightbuilder"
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
//
// 两种数据形态都支持：历史 trigger 数据是**平铺**（{"type":"trigger","on":...}，
// effect_defs 的 EffectDef 解码约定）；141070 风怒等新数据写成
// {"type":"trigger","params":{...}} 包裹——EffectDef 解码只抽 "type"，包裹形态
// 会把整层参数留在 Params["params"] 下，不展开则 on 永远缺失、触发声明被静默
// 丢弃（风怒永不触发）。展开只影响本函数，不动全局解码口径。
func parseTriggerDef(def Effect, source string) *TriggerDef {
	p := def.Params
	if inner, ok := p["params"].(map[string]any); ok {
		p = inner
	}
	on, _ := p["on"].(string)
	if !triggerEventSet[on] {
		return nil
	}
	t := &TriggerDef{On: on, Source: source}
	if ch, ok := p["chance_formula"].(string); ok {
		t.Chance = ch
	}
	if raw, ok := p["effects"].([]any); ok {
		t.Effect = effectsFromJSON(raw)
	}
	if wc, ok := p["when_cast"].([]any); ok {
		for _, x := range wc {
			if s, ok := x.(string); ok {
				t.WhenCast = append(t.WhenCast, s)
			}
		}
	}
	if c, ok := p["cond"].(string); ok {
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

// collectPlayerTriggers 从玩家技能列表（PlayerState.Skills，7 位带等级尾位）
// 收集触发声明（块 G：风怒 141070 的玩家被动入口）。effect_defs 挂 by_group、
// 同一组各级共享，故按组去重取最高级（与 registerPassivesAtStart 同口径）——
// 否则同一触发会被 4 个等级各登记一次，一次施法叠 4 层。组内无 trigger 声明
// 的组自然跳过。
//
// 登记入口在 fighthandler.registerPlayerTriggers（engine-turn 写范围）：
// 那里只做 LoadSkillData + ctx.AddTriggers(fid, collectPlayerTriggers(data, skills))，
// 收集/去重逻辑统一收敛在本函数，防两处口径漂移。
func collectPlayerTriggers(data *SkillDataFile, skills []uint32) []TriggerDef {
	if data == nil || len(skills) == 0 {
		return nil
	}
	// 组 id -> 该组已学的最高等级技能 id（"141070" -> "1410704"）
	best := map[string]string{}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if sid == "0" {
			continue
		}
		g := sid
		if len(sid) >= 6 {
			g = sid[:6]
		}
		if cur, ok := best[g]; !ok || gradeFromID(sid) > gradeFromID(cur) {
			best[g] = sid
		}
	}
	groups := make([]string, 0, len(best))
	for g := range best {
		groups = append(groups, g)
	}
	sort.Strings(groups) // 稳定登记顺序（日志/测试可复现）
	out := []TriggerDef{}
	for _, g := range groups {
		sid := best[g]
		info := data.GroupOf(sid)
		if info == nil {
			continue
		}
		for _, def := range info.EffectDefs {
			if def.Type != "trigger" {
				continue
			}
			if t := parseTriggerDef(def, sid); t != nil {
				out = append(out, *t)
			}
		}
	}
	return out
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
func (c *TurnCtx) MarkEnterFired(fid int32)  { c.enterFired[fid] = true }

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
			Caster:          holder,
			SkillID:         t.Source,
			Scope:           scope,
			CmdForce:        force,
			CmdOrder:        order,
			GroupSpec:       &targetSpec{FixedSet: true, Fixed: def},
			Depth:           e.env.Depth + 1,
			NoTrigger:       true,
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
		} else if event == "enter" {
			// 下凡（#62）：入场技实际触发 → 持有者获得瞩目
			if bs, ok := e.ctx.src.(*BattleState); ok {
				summonXiafanBuff(bs, holder, e.g, env)
			}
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
			GroupSpec:       &targetSpec{FixedSet: true, Fixed: fid},
			NoTrigger:       true,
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
		} else if t.On == "enter" {
			// 下凡（#62）：入场技实际触发 → 持有者获得瞩目
			if bs, ok := fs.Ctx.src.(*BattleState); ok {
				summonXiafanBuff(bs, fid, g, e.env)
			}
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
	// 显圣（#62）：持有 6365 的灵兽每回合额外一次随机联动判定（独立于数据
	// round 触发；成功在 fireStandaloneTriggers 外独立发射——需要 Server 发包
	// 能力，抽成带组的方法在下方复用 emitTriggerGroup）
	for _, fid := range fs.Ctx.TriggerHolders() {
		s.summonXianshengRound(sess, tables, fid)
	}
}

// summonXianshengRound 显圣 round 判定的发射包装（独立组独立计划）。
func (s *Server) summonXianshengRound(sess *session, tables *FightTables, fid int32) {
	fs := sess.battle
	if fs == nil || fs.Finishing || fs.Ctx == nil || fs.Ctx.TriggerDepth > 2 {
		return
	}
	g := &ActionGroup{}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[fid]; ok {
		force, order = p.force, p.order
	}
	env := &EffectEnv{Caster: fid, SkillID: "6365", Scope: map[string]uint64{},
		CmdForce: force, CmdOrder: order,
		GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
	if !summonXiansheng(fs, fid, g, env) {
		return
	}
	if len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0 {
		return
	}
	plan := CastPlan{CasterID: fid, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	s.castPlan(sess, &plan, tables)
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

// ---------- 特化钩子（#62，设计 §6.6/§6.9） ----------
// 四条数据表达不了的触发技在 Go 实现（管道侧不为这些组挂 trigger defs，
// why_impl 注记声明）：重生 495（几率递减+复活）、显圣 6365（清状态+随机
// 联动威慑/保佑）、下凡 6111（监听入场技获得瞩目）、同仇敌忾 375/385
// （替补真实上场）。

// summonHasGroup 持有者是否拥有某组灵兽被动（pet 短 id 精确匹配或 6 位
// 前缀——hasPassive 只认 6 位前缀，pet id 常短于 6 位）。
func (fs *BattleState) summonHasGroup(fid int32, groups ...string) bool {
	for _, sid := range fs.Ctx.PassivesOf(fid) {
		for _, g := range groups {
			if sid == g || (len(sid) >= 6 && sid[:6] == g) {
				return true
			}
		}
	}
	return false
}

// summonJingjieDenom 几率分母 1/(境界-5+1)，境界 <6 时按 1（不放大）。
func summonJingjieDenom(ctx *TurnCtx, fid int32) int64 {
	jj, ok := ctx.AttrOf(fid, "iJingjie")
	if !ok {
		return 1
	}
	den := int64(jj) - 5 + 1
	if den < 1 {
		den = 1
	}
	return den
}

// summonChongsheng 重生（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*30 回复 200000 气血法力；每次成功后几率 -20（百分点，递减
// 幅度 desc 未给、发明口径注记）。成功返回 true（走 revive 效果行）。
func summonChongsheng(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) bool {
	if !fs.summonHasGroup(fid, "495") {
		return false
	}
	chance := 30 / summonJingjieDenom(fs.Ctx, fid)
	chance -= int64(fs.Ctx.ResourceOf(fid, "cs_decay"))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return false
	}
	// 克隆 env：revive 无自带目标，Fixed 指向尸体自身（不能落「敌方点选」兆底），
	// NoTrigger 抑制复活回血重入触发
	env = &EffectEnv{Caster: fid, SkillID: "495", Scope: env.Scope, CmdForce: env.CmdForce,
		CmdOrder: env.CmdOrder, GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	def := Effect{Type: "revive", Params: map[string]any{"formula": "200000"}}
	if err := runEffectDefs(fs.Ctx, g, []Effect{def}, e.env); err != nil {
		log.Printf("fight: 重生复活失败 fid=%d: %v", fid, err)
		return false
	}
	fs.Ctx.AddResource(fid, "cs_decay", 20)
	return true
}

// summonReinforcement 同仇敌忾（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*60（高级 385=100）召唤灵兽列表中排序靠前的未上场存活灵兽
// 真实上场；每次成功后几率 -20（会话内，AddResource 累计）。
// 上场三件套：62（UTF-8，中文名）+ 7/1/15…/2/8 初始血条 + 66 整表重发。
// 客户端对战斗中途 62 无基线先例，真机不渲染时降级路径见设计 §6.9-7。
func (s *Server) summonReinforcement(sess *session, tables *FightTables, fid int32) {
	fs := sess.battle
	if fs.PlayerState == nil {
		return
	}
	base := int64(60)
	if fs.summonHasGroup(fid, "385") {
		base = 100
	}
	chance := base/summonJingjieDenom(fs.Ctx, fid) - int64(fs.Ctx.ResourceOf(fid, "tc_decay"))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return
	}
	st := fs.PlayerState
	for i := range st.Summons {
		su := &st.Summons[i]
		if uint32(fid) == su.SummonID || su.HP <= 0 {
			continue // 排除当前出战与阵亡候选
		}
		if _, already := fs.Ctx.UnitOf(int32(su.SummonID)); already {
			continue
		}
		// 登记：Summons 查表层（指针直挂 PlayerState 元素，血量改动随存档
		// 实时持久化）+ Ctx 站位（freeOrder = 我方现有最大 order+1）
		if fs.Summons == nil {
			fs.Summons = map[int32]*SummonInstance{}
		}
		fs.Summons[int32(su.SummonID)] = su
		order := int32(fightSummonOrder)
		for _, p := range fs.Ctx.positions {
			if p.force == 1 && p.order >= order {
				order = p.order + 1
			}
		}
		fs.Ctx.RegisterAt(int32(su.SummonID), UnitSummon, 1, order)
		// 62 添加战士（UTF-8，与 StartFight 同款；名字空回退 TypeID）
		name := su.Name
		if name == "" {
			name = strconv.FormatUint(uint64(su.TypeID), 10)
		}
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
			su.SummonID, name, order, su.Resid), true))
		// 15 初始气血（包在 7…8 动作列表内，15 只在列表内生效）
		pct := int32(100)
		if su.MaxHP > 0 {
			pct = int32(su.HP) * 100 / int32(su.MaxHP)
		}
		mpPct := int32(100)
		if su.MaxMP > 0 {
			mpPct = int32(su.MP) * 100 / int32(su.MaxMP)
		}
		init := []fightbuilder.Cmd{{7, "1110101"}, {1},
			{15, int32(su.SummonID), "iHpMax", int32(su.MaxHP)},
			{15, int32(su.SummonID), "iHp", int32(su.HP)},
			{15, int32(su.SummonID), "iHpPercent", pct},
			{15, int32(su.SummonID), "iMpMax", int32(su.MaxMP)},
			{15, int32(su.SummonID), "iMp", int32(su.MP)},
			{15, int32(su.SummonID), "iMpPercent", mpPct},
			{2}, {8}}
		s.sendPacket(sess, BuildFightMsg(init, false))
		// 66 可操作列表整表重发（turnOperators 含新登记单位）
		s.sendPacket(sess, buildFightMsgString(BuildFightOperatorCmd(fs.turnOperators()), false))
		log.Printf("fight: 同仇敌忾替补上场 fid=%d 替补=%d order=%d", fid, su.SummonID, order)
		fs.Ctx.AddResource(fid, "tc_decay", 20)
		return
	}
}

// summonXiansheng 显圣（round 钩子，fireScheduledTriggers 调用）：每回合几率
// 50*0.5^(境界-5) 清除自身所有状态，并随机触发一个自身持有的威慑（6165/6175）
// 或保佑（6185/6195）技能的入场效果（被选中技不再掷自身几率——desc「随机触发
// 一个」，注记声明）。
func summonXiansheng(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) bool {
	if !fs.summonHasGroup(fid, "6365") {
		return false
	}
	scope := map[string]uint64{}
	for _, k := range []string{"iJingjie", "iAttack", "iQiangdi", "iQianghuo", "iQiangfeng", "iQiangshui"} {
		if v, ok := fs.Ctx.AttrOf(fid, k); ok {
			scope[k] = v
		}
	}
	ch, err := evalSkillExpr("50*0.5^(#k(iJingjie)-5)", scope)
	if err != nil || ch <= 0 || rand.Intn(100) >= int(ch) {
		return false
	}
	// 清自身所有状态（purge self 语义）
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	_ = e.applyPurge(Effect{Params: map[string]any{"target": map[string]any{"side": "self", "selector": "single"}, "all": true}})
	// 随机联动
	held := []string{}
	for _, sid := range fs.Ctx.PassivesOf(fid) {
		if sid == "6165" || sid == "6175" || sid == "6185" || sid == "6195" {
			held = append(held, sid)
		}
	}
	if len(held) == 0 {
		return true
	}
	pick := held[rand.Intn(len(held))]
	data, err := LoadSkillData()
	if err != nil {
		return true
	}
	if info := data.ByID[pick]; info != nil {
		for _, def := range info.EffectDefs {
			if def.Type == "trigger" {
				if on, _ := def.Params["on"].(string); on == "enter" {
					if raw, ok := def.Params["effects"].([]any); ok {
						_ = runEffectDefs(fs.Ctx, g, effectsFromJSON(raw), e.env)
					}
				}
			}
		}
	}
	return true
}

// summonXiafanBuff 下凡（enter 监听）：持有者任一入场技实际触发后获得瞩目
// （攻击/强法提升 20%——强法按四系强 X 各 +20% 近似，注记声明）。6111 与
// 9501 的被动段同口径。
func summonXiafanBuff(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) {
	if !fs.summonHasGroup(fid, "6111") && !fs.summonHasGroup(fid, "9501") {
		return
	}
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	p := map[string]any{"state": "瞩目", "turns": float64(3)}
	e.applyBuffDebuff(Effect{Params: p}, false)
	// +20% 攻击与四系强法（绝对值行，客户端按属性差显示）
	for _, key := range []string{"iAttack", "iQiangdi", "iQianghuo", "iQiangfeng", "iQiangshui"} {
		if v, ok := fs.Ctx.AttrOf(fid, key); ok {
			delta := int64(float64(v) * 0.2)
			if delta != 0 {
				e.g.Percents = append(e.g.Percents, PercentRow{Target: fid, Prop: key, Value: int32(delta)})
			}
		}
	}
}
