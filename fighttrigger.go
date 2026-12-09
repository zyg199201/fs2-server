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
	// WhenState 持有状态限定：持有者须带任一状态才触发（八景宫 161010 清净：
	// 回合末处于蓄力/隐身/封印/中邪才回蓝）。
	WhenState []string
	Cond      string // 伤害类型限定：physical/magic（复仇反击限物理、灭灵限法术）
	// RequireState / RequireStateAbsent 顶层状态前置条件（魂族 479 索命
	//「需消耗梦魇状态」）：与嵌套 effect 的同名键口径一致，但作用于整个
	// 触发声明（不满足则整条不触发）。death/leave 事件状态已在清场时移除，
	// 判定走 TriggerMeta.StateSnapshot（清场前快照）。
	RequireState      string
	RequireStateAbsent string
	// EveryN 计数触发（灵兽潜踪 360「触发后的第 2 次未暴击法术伤害会再次
	// 触发」）：同一持有者+事件+来源每累计 N 次满足条件触发一次（N<=1 每次）。
	EveryN int32
}

// TriggerMeta 事件上下文（hit/attacked 的伤害信息与相对方）。
type TriggerMeta struct {
	Other    int32  // 相对方：hit=被打者 / attacked=攻击者；其余事件 0
	Dmg      int32  // 本次伤害值（heal_pct_of_damage 等原语消费）
	Physical bool   // 本次伤害是否物理
	Skill    string // cast 事件的技能 id
	Crit     bool   // 本次伤害是否暴击（cond=crit/no_crit，碧磷/潜踪等）
	// StateSnapshot 死亡单位清场前的状态名集合（479 索命 death 触发的
	// require_caster_state 判定用）；空集表示走 ctx 实时查询（非死亡事件）。
	StateSnapshot []string
	// Killed 本次命中是否击杀目标（654/655 追杀「法术技能杀死单位后」）
	Killed bool
	// Element 本次技能的伤害元素（648/649 灭灵「风属性法术攻击时」）
	Element string
}

// triggerEventSet trigger.def 的 on 枚举（数据校验与路由用）。
var triggerEventSet = map[string]bool{
	"hit": true, "attacked": true, "enter": true, "leave": true,
	"death": true, "round": true, "round_end": true, "cast": true,
	// break：单位因行动解除 break_on_action 状态时对持有者发射（灵兽奇袭
	// 315/316「解除隐身状态回合的攻击提升暴击等级」，纯数据驱动）。
	"break": true,
	// summon_in：灵兽「出场」事件（349 潜伏「出场时有几率进入隐身」）——入场
	// 首回合对已登记灵兽发射，独立于通用 enter，便于未来召唤/重新出场扩展。
	"summon_in": true,
	// enter_triggered：入场技「实际触发」后对持有者发射（611 下凡「当你的入场
	// 技能被触发，则获得瞩目状态」）。数据 trigger 声明即可，不再走 Go 静态钩子。
	"enter_triggered": true,
	// master_death：灵兽的主人阵亡时对该灵兽发射（神兽 960 生死劫「主人死亡
	// 则属性减半、每回合掉血」）。只对主人是英雄的灵兽派发，见 runOnDeath。
	"master_death": true,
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
	// 顶层状态前置（索命 479 desc「需消耗梦魇状态」）：旧实现 parseTriggerDef
	// 不读这两个键，data 写了也空转——死亡照常追加伤害且不消耗梦魇。
	if s, ok := p["require_caster_state"].(string); ok {
		t.RequireState = s
	}
	if s, ok := p["require_caster_state_absent"].(string); ok {
		t.RequireStateAbsent = s
	}
	if ws, ok := p["when_state"].([]any); ok {
		for _, x := range ws {
			if s, ok := x.(string); ok {
				t.WhenState = append(t.WhenState, s)
			}
		}
	}
	if n, ok := p["every_n"].(float64); ok && n >= 1 {
		t.EveryN = int32(n)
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
	// Cond 支持 "+" 组合的通用条件（physical/magic/crit/no_crit）：
	// 碧磷 3465「法术命中且暴击」= magic+crit；潜踪 3605「法术命中未暴击」
	// = magic+no_crit。条件枚举是通用机制，不含任何技能 id 分支。
	for _, c := range strings.Split(t.Cond, "+") {
		switch strings.TrimSpace(c) {
		case "":
			continue
		case "physical":
			if !meta.Physical {
				return false
			}
		case "magic":
			if meta.Physical {
				return false
			}
		case "crit":
			if !meta.Crit {
				return false
			}
		case "no_crit":
			if meta.Crit {
				return false
			}
		case "kill":
			if !meta.Killed {
				return false
			}
		default:
			// element 限定（648/649 灭灵「风属性法术技能攻击时」）：条件串
			// 用 "element:风" 表达，通用键不认技能 id。
			if strings.HasPrefix(c, "element:") {
				if meta.Element != strings.TrimPrefix(c, "element:") {
					return false
				}
			}
		}
	}
	return true
}

// triggerStatePasses 顶层状态前置条件（require_caster_state / _absent）：
// death/leave 事件传清场前 StateSnapshot，其余事件按 ctx 实时状态判定。
func (t *TriggerDef) triggerStatePasses(ctx *TurnCtx, holder int32, meta TriggerMeta) bool {
	has := func(key string) bool {
		if key == "" {
			return false
		}
		if len(meta.StateSnapshot) > 0 {
			for _, k := range meta.StateSnapshot {
				if k == key {
					return true
				}
			}
			return false
		}
		return ctx.FindState(holder, key) != nil
	}
	if t.RequireState != "" && !has(t.RequireState) {
		return false
	}
	if t.RequireStateAbsent != "" && has(t.RequireStateAbsent) {
		return false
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
// 双集合，归一走 summonSkillDataLookup——面板 id 是 base+"1"，by_id 的 pet 只留
// 最高等级形态，需族内归一后才知道配了什么）。
func collectSummonTriggers(data *SkillDataFile, raw []string) []TriggerDef {
	seen := map[string]bool{}
	out := []TriggerDef{}
	for _, id := range raw {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		info, _ := summonSkillDataLookup(data, id)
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
// value_formula：buff 属性值公式（灵兽奇袭 315/316 的暴击等级提升）——漏了
// 会让触发路径的 scope 缺 iJingjie/iGrade，属性求值恒 0。
var formulaParamKeys = []string{"formula", "formula2", "value", "value_formula", "chance_formula", "pct", "amount", "mp_shield_chance_formula"}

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
		if !t.triggerPasses(meta, triggerSkillName(meta.Skill)) ||
			!t.triggerStatePasses(e.ctx, holder, meta) {
			continue
		}
		// every_n 计数：每累计 N 次满足条件触发一次（潜踪 360「第 2 次再触发」）。
		if t.EveryN > 1 {
			key := t.Source + "|" + t.On + "|" + strconv.Itoa(int(holder))
			if e.ctx.CountTrigger(key)%t.EveryN != 0 {
				continue
			}
		}
		if err := runEffectDefs(e.ctx, e.g, t.Effect, env); err != nil {
			log.Printf("fight: 触发技结算失败 fid=%d event=%s src=%s: %v", holder, event, t.Source, err)
		} else if event == "enter" {
			// 入场技实际触发 → 通用事件 enter_triggered（611 下凡等数据 trigger
			// 消费）。旧实现走 summonXiafanBuff 静态钩子，改为事件后不再有技能
			// id 分支；enter_triggered 自身不会再触发 enter，无递归。
			e.fireTriggers(TriggerEnterTriggered, holder, TriggerMeta{})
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
	fs := sess.getBattle()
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
		// per-level 公式解析（八景宫 161010 清净：trigger 的 restore_mp 用
		// formula 数字索引，按住者已学最高级技能的 by_id.Formulas 解析；
		// 不解析则组级触发器只能写死满级常数，低级按满级回蓝）。
		if data, derr := LoadSkillData(); derr == nil {
			if info := data.ByID[t.Source]; info != nil && len(info.Formulas) > 0 {
				if r, rerr := resolveEffectFormulas(t.Effect, info.Formulas); rerr == nil {
					t.Effect = r
				}
			}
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
		if !t.triggerPasses(meta, triggerSkillName(meta.Skill)) ||
			!t.triggerStatePasses(fs.Ctx, fid, meta) {
			continue
		}
		// every_n 计数（与 fireTriggers 同口径）。
		if t.EveryN > 1 {
			key := t.Source + "|" + t.On + "|" + strconv.Itoa(int(fid))
			if fs.Ctx.CountTrigger(key)%t.EveryN != 0 {
				continue
			}
		}
		// when_state：持有者须带任一声明状态（清净 161010：回合末处于
		// 蓄力/隐身/封印/中邪才回蓝）。
		if len(t.WhenState) > 0 && !holderHasAnyState(fs.Ctx, fid, t.WhenState) {
			continue
		}
		if err := runEffectDefs(fs.Ctx, g, t.Effect, e.env); err != nil {
			log.Printf("fight: 触发技结算失败 fid=%d event=%s src=%s: %v", fid, t.On, t.Source, err)
		} else if t.On == "enter" {
			// 入场技实际触发 → 通用事件 enter_triggered（下凡 611 数据 trigger）。
			e.fireTriggers(TriggerEnterTriggered, fid, TriggerMeta{})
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

// holderHasAnyState 持有者是否带声明状态中的任意一个（when_state 闸）。
func holderHasAnyState(ctx *TurnCtx, fid int32, states []string) bool {
	for _, s := range states {
		if ctx.HasState(fid, s) {
			return true
		}
	}
	return false
}

// fireScheduledTriggers 回合开始的调度型触发（round + 首次 enter）：遍历全部
// 已登记触发单位，逐个独立发射。settleTurn 回合起点调用（tables 加载后，
// 操作者行动前——入场技先于本回合出手生效，保佑/瞩目口径）。
func (s *Server) fireScheduledTriggers(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	for _, fid := range fs.Ctx.TriggerHolders() {
		meta := TriggerMeta{}
		s.fireStandaloneTriggers(sess, tables, fid, meta, "round")
		// enter 首回合一次性（EnterFired 去重在 fireTriggers/fireStandalone 内）
		if !fs.Ctx.EnterFired(fid) {
			// 灵兽「出场」事件（349 潜伏「出场时有几率进入隐身」）：入场首回合
			// 对已登记灵兽发射，独立于通用 enter（未来召唤/重新出场可复用）。
			if ut, ok := fs.Ctx.UnitOf(fid); ok && ut == UnitSummon && len(fs.Ctx.TriggersOf(fid, "summon_in")) > 0 {
				s.fireStandaloneTriggers(sess, tables, fid, meta, "summon_in")
			}
			if len(fs.Ctx.TriggersOf(fid, "enter")) > 0 {
				s.fireStandaloneTriggers(sess, tables, fid, meta, "enter")
			} else {
				// 无 enter 声明也标记，避免每回合重复扫描
				fs.Ctx.MarkEnterFired(fid)
			}
		}
	}
	// 显圣（6365）已改为数据 trigger（on=round → clear_states +
	// call_random_owned），不再走 summonXianshengRound 静态钩子。
}

// fireRoundEndTriggers 回合末的调度型触发（round_end 事件；八景宫 161010
// 清净「回合结束时处于蓄力/隐身/封印/中邪状态则回蓝」——客户端 qingjing
// 状态描述里的权威时机是回合末）。settleTurn 在 tickLingers 之后、
// 下一回合开始之前调用。
func (s *Server) fireRoundEndTriggers(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	if fs == nil || fs.Finishing || fs.Ctx == nil {
		return
	}
	for _, fid := range fs.Ctx.TriggerHolders() {
		if len(fs.Ctx.TriggersOf(fid, "round_end")) == 0 {
			continue
		}
		s.fireStandaloneTriggers(sess, tables, fid, TriggerMeta{}, "round_end")
	}
}

// summonXianshengRound 显圣 round 判定的发射包装（独立组独立计划）。
func (s *Server) summonXianshengRound(sess *session, tables *FightTables, fid int32) {
	fs := sess.getBattle()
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
	// TriggerEnterTriggered 入场技「实际触发」后的事件（611 下凡数据 trigger）。
	TriggerEnterTriggered = "enter_triggered"
	// TriggerMasterDeath 灵兽主人阵亡事件（神兽 960 生死劫数据 trigger）。
	TriggerMasterDeath = "master_death"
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
func collectSummonStatMods(data *SkillDataFile, raw []string, scope map[string]uint64, skillLibLen int) map[string]int64 {
	seen := map[string]bool{}
	mods := map[string]int64{}
	for _, id := range raw {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		info, _ := summonSkillDataLookup(data, id)
		if info == nil {
			continue
		}
		for _, def := range info.EffectDefs {
			if def.Type != "stat_mod" {
				continue
			}
			// require_skill_lib_min（神兽 910-913「已收集技能数量达到6个」）：
			// 技能库条目数不足时该被动属性不生效——纯数据门槛，不认技能 id。
			if min, ok := effInt(def.Params, "require_skill_lib_min"); ok && skillLibLen < int(min) {
				continue
			}
			// attr 支持字符串或数组（震爆 336/337「法术攻击降低10%」= 宠物强法
			// 四系 iQianghuo/iQiangshui/iQiangfeng/iQiangdi 各降 10%，一条声明
			// 多点生效，数据驱动无技能分支）。
			var attrs []string
			switch av := def.Params["attr"].(type) {
			case string:
				if av != "" {
					attrs = []string{av}
				}
			case []any:
				for _, x := range av {
					if s, ok := x.(string); ok && s != "" {
						attrs = append(attrs, s)
					}
				}
			}
			if len(attrs) == 0 {
				continue
			}
			calc := func(attr string) int64 {
				switch {
				case def.Params["pct"] != nil:
					// 百分比形态（可负：狂怒/震爆「攻击降低10%」）——按当前属性值
					// 计算。表达式引擎按 brief 不支持负中间结果，负增量走本形态。
					pf, _ := def.Params["pct"].(float64)
					return int64(float64(scope[attr]) * pf / 100)
				case def.Params["formula"] != nil:
					f, _ := def.Params["formula"].(string)
					v, err := evalSkillExpr(f, scope)
					if err != nil {
						log.Printf("fight: stat_mod 公式求值失败 fid技能=%s attr=%s: %v", id, attr, err)
						return 0
					}
					return int64(v)
				default:
					f, _ := def.Params["value"].(float64)
					return int64(f)
				}
			}
			for _, attr := range attrs {
				mods[attr] += calc(attr)
			}
		}
	}
	return mods
}

// registerSummonStatMods 结算灵兽 stat_mod 并注入 BattleState 叠加层。
// 由 registerSummonUnit 调用（开战 / 玩家召唤 / 同仇敌惺 375·385 三条路径共用）。
// 战斗中的 Attr/Attrs 查询实时生效（暴击率换算、伤害公式 scope 都经 AttrOf 走本层）。
// 不进 fireTriggers。
func registerSummonStatMods(fs *BattleState, fid int32, s *SummonInstance, skillRaw []string) {
	var mods map[string]int64
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 灵兽 stat_mod 登记跳过（技能表加载失败）: %v", err)
	} else {
		mods = collectSummonStatMods(data, skillRaw, summonAttrs(s), len(s.SkillLib))
	}
	// 内丹增量与技能 mods 同层叠加：owner 从战斗归属表反查 PlayerState。
	// 技能表不可用时也要让内丹独立生效，所以不能在上面直接 return。
	var st *PlayerState
	if uid, ok := fs.ownerOfFID(fid); ok {
		if p := fs.playerOfUID(uid); p != nil {
			st = p.St
		}
	}
	if bonus := NeidanBonus(st, uint32(fid), mods); len(bonus) > 0 {
		if mods == nil {
			mods = map[string]int64{}
		}
		for k, v := range bonus {
			mods[k] += v
		}
	}
	if len(mods) == 0 {
		return
	}
	if fs.SummonAttrMods == nil {
		fs.SummonAttrMods = map[int32]map[string]int64{}
	}
	fs.SummonAttrMods[fid] = mods
}

// SummonPanelAttrs 计算灵兽**面板**要显示的 stat_mod 增量（406/402 下发时用）。
//
// 口径与战斗侧 registerSummonUnit **同源**：只吃已激活的 `s.Skills`（下方「已激活
// 技能」栏），不用 `SkillLib ∪ Skills`。面板与战斗必须同口径，否则会出现「面板
// 加了、战斗没加」这种更难查的错位。
//
// 返回 attr→增量（同 attr 多技累加）；技能表加载失败时返回 nil 并打日志，
// 调用方**静默回落裸值**——面板不能因为叠加算不出来就不下发。
//
// 绝不能把返回值写回 SummonInstance 的属性字段：公式基数（scope）就是那些裸值
// （summonAttrs），写回去会让战斗叠加层再算一次 = 双算。
func SummonPanelAttrs(s *SummonInstance) map[string]int64 {
	if s == nil || len(s.Skills) == 0 {
		return nil
	}
	data, err := LoadSkillData()
	if err != nil || data == nil {
		log.Printf("summon: 面板 stat_mod 叠加跳过（技能表不可用）: %v", err)
		return nil
	}
	return collectSummonStatMods(data, s.Skills, summonAttrs(s), len(s.SkillLib))
}

// SummonPanelDelta 取单个属性的面板增量（钁到 int32 正值域），无增量返回 0。
//
// 供 402 summon_element_t 这类「无基础值、纯靠技能加成」的字段使用
// （破防/免疫/穿透/抗性以及暴击程度）；mods 为 SummonPanelAttrs 的返回值。
func SummonPanelDelta(mods map[string]int64, attr string) int32 {
	if mods == nil {
		return 0
	}
	return summonPanelClamp(0, mods[attr])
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

// summonDeathHook 特化 death 钩子的权威参数（几率基数/递减幅度/衰减资源键/
// 效果声明）——全部从 skills_data.json 的 hook 段读取，Go 侧不含技能数值分支。
// 分母 1/(境界-5+1) 是所有 death 钩子共用的通用机制，由 summonJingjieDenom 承担。
func summonDeathHook(id string) (base, decay int64, resource string, defs []Effect, ok bool) {
	data, err := LoadSkillData()
	if err != nil || data.ByID[id] == nil || data.ByID[id].Hook == nil {
		return 0, 0, "", nil, false
	}
	h := data.ByID[id].Hook
	b, _ := h["chance_base"].(float64)
	d, _ := h["decay"].(float64)
	resource, _ = h["decay_resource"].(string)
	if raw, yes := h["effects"].([]any); yes {
		defs = effectsFromJSON(raw)
	}
	return int64(b), int64(d), resource, defs, true
}

// summonChongsheng 重生（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*数据基数 回复数据声明的气血法力；每次成功后几率按数据递减
// （495 desc 只说"下次降低"，幅度未给 → hook.decay_authority=legacy 沿用旧口径）。
// 成功返回 true（走数据 effects 的 revive 效果行，不再静态构建）。
func summonChongsheng(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) bool {
	if !fs.summonHasGroup(fid, "495") {
		return false
	}
	base, decay, res, defs, ok := summonDeathHook("495")
	if !ok || len(defs) == 0 {
		return false
	}
	chance := base / summonJingjieDenom(fs.Ctx, fid)
	chance -= int64(fs.Ctx.ResourceOf(fid, res))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return false
	}
	// 克隆 env：revive 无自带目标，Fixed 指向尸体自身（不能落「敌方点选」兆底），
	// NoTrigger 抑制复活回血重入触发
	env = &EffectEnv{Caster: fid, SkillID: "495", Scope: env.Scope, CmdForce: env.CmdForce,
		CmdOrder: env.CmdOrder, GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
	if err := runEffectDefs(fs.Ctx, g, defs, env); err != nil {
		log.Printf("fight: 重生复活失败 fid=%d: %v", fid, err)
		return false
	}
	fs.Ctx.AddResource(fid, res, int32(decay))
	return true
}

// summonReinforcement 同仇敌忾（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*60（高级 385=100）召唤灵兽列表中排序靠前的未上场存活灵兽
// 真实上场；每次成功后几率 -20（会话内，AddResource 累计）。
// 上场三件套：62（UTF-8，中文名）+ 7/1/15…/2/8 初始血条 + 66 整表重发。
// 客户端对战斗中途 62 无基线先例，真机不渲染时降级路径见设计 §6.9-7。
func (s *Server) summonReinforcement(sess *session, tables *FightTables, fid int32) {
	fs := sess.getBattle()
	// 替补从"死去的那只灵兽的主人"的灵兽列表里选（S2-37）：旧实现固定取队长，
	// 非队长玩家的灵兽死亡时会从队长列表里拉一只替上来。归属反查优先 OpOwner，
	// 未登记（英雄/敌方死亡等过渡路径）才退回队长。
	ownerUID, ok := fs.ownerOfFID(fid)
	if !ok {
		ownerUID = fs.primaryUID()
	}
	owner := fs.playerOfUID(ownerUID)
	if owner == nil || owner.St == nil {
		return
	}
	id := "375"
	if fs.summonHasGroup(fid, "385") {
		id = "385"
	}
	base, decay, res, _, ok := summonDeathHook(id)
	if !ok {
		return
	}
	chance := base/summonJingjieDenom(fs.Ctx, fid) - int64(fs.Ctx.ResourceOf(fid, res))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return
	}
	st := owner.St
	for i := range st.Summons {
		su := &st.Summons[i]
		if uint32(fid) == su.SummonID || su.HP <= 0 {
			continue // 排除当前出战与阵亡候选
		}
		if _, already := fs.Ctx.UnitOf(int32(su.SummonID)); already {
			continue
		}
		// 登记口径统一到 registerSummonUnit（开战 / 玩家召唤 / 本条路径共用）。
		// 站位用 freeSummonOrder：优先补齐 3/5/7/9 空位，不再一律"最大 order+1"
		// （旧口径会把替补排到后排，且战死宠物摘位后仍不回收格子）。
		order := freeSummonOrder(fs.Ctx)
		registerSummonUnit(fs, owner, su, order)
		// 62 添加战士（UTF-8，与 StartFight 同款；名字空回退 TypeID）
		name := su.Name
		if name == "" {
			name = strconv.FormatUint(uint64(su.TypeID), 10)
		}
		s.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
			su.SummonID, name, order, su.Resid), true))
		// 15 初始气血（包在 7…8 动作列表内，15 只在列表内生效）。
		// 上限走 HPInfo/MPInfo（单一真值源），与伤害帧同口径。
		subFID := int32(su.SummonID)
		hp, hpMax, okHP := fs.HPInfo(subFID)
		mp, mpMax, _ := fs.MPInfo(subFID)
		pct := int32(100)
		if okHP && hpMax > 0 {
			pct = battlePct(hp, hpMax)
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		mpPct := int32(100)
		if mpMax > 0 {
			mpPct = battlePct(mp, mpMax)
		}
		if mpPct < 0 {
			mpPct = 0
		}
		if mpPct > 100 {
			mpPct = 100
		}
		init := []fightbuilder.Cmd{{7, "1110101"}, {1},
			{15, subFID, "iHpMax", hpMax},
			{15, subFID, "iHp", hp},
			{15, subFID, "iHpPercent", pct},
			{15, subFID, "iMpMax", mpMax},
			{15, subFID, "iMp", mp},
			{15, subFID, "iMpPercent", mpPct},
			{2}, {8}}
		s.broadcastBattle(fs, BuildFightMsg(init, false))
		// 66 可操作列表整表重发（turnOperators 含新登记单位；按玩家个性化下发）。
		// 这里保持「全员各发一次本机列表」：新增单位是战场公共事件（62/15 已
		// 全员广播），且 localOperators 已按 owner 过滤——owner 收到含替补的
		// 列表，其他玩家收到的列表不变（幂等重发）。只发给 owner 会让其他玩家
		// 的客户端状态与已广播的 62 不一致，故不做单发裁剪。
		for _, playerUID := range fs.playerUIDs() {
			s.sendBattleTo(fs, playerUID,
				buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
		}
		log.Printf("fight: 同仇敌忾替补上场 fid=%d 替补=%d order=%d", fid, su.SummonID, order)
		fs.Ctx.AddResource(fid, res, int32(decay))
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
	// +20% 攻击与四系强法（非上限属性保持增量行口径，客户端按属性差显示）
	for _, key := range []string{"iAttack", "iQiangdi", "iQianghuo", "iQiangfeng", "iQiangshui"} {
		if v, ok := fs.Ctx.AttrOf(fid, key); ok {
			delta := int64(float64(v) * 0.2)
			if delta != 0 {
				e.g.Percents = append(e.g.Percents, PercentRow{Target: fid, Prop: key, Value: int32(delta)})
			}
		}
	}
}
