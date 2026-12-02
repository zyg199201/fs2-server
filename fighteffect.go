package fs2server

// fighteffect.go —— M5 效果引擎：20 类效果全部真实实现（数据驱动）。
//
// 数据源：skills_data.json by_group.effect_defs（M5.1 由
// fs2_emu_dev/tools/merge_effectdefs.py 合并审核表，公式索引已解析为表达式）。
// 语义权威：每条 effect 的 _why 注记（why_impl）+ 基线 stub_login.py 对应区段。
//
// 架构（设计 §4.7①②③ 的 M5 终态）：
//   - runEffectDefs：效果声明 → 行产出 + 引擎登记的唯一入口（handler 敌我通用）；
//   - 伤害/治疗/法力/状态四道"咽喉"（emitDamage/emitHeal/emitMP/emitState）：
//     免疫、吸收池、减伤转移、受击易伤、不屈免死、被动钩子全部收口在咽喉，
//     普攻/技能/AOE/dot 跳伤/敌方反击共用——防同一模板多副本漂移；
//   - 状态表（TurnCtx.states）是 dispel/purge/copy_state/refresh/减伤查询的
//     服务端权威源；到期由 Linger 统一 51 清除（tickLingers，T4.6 口径不变）；
//   - 资源池（rage/soul/skull）镜像基线 skill_mechanics：spend 前置不足即拒绝
//     （官方置灰口径），spend_all/once 语义照 data。
//
// 效果类型全表（20 类，全部真实映射，无 sentinel）：
//   damage/heal/dot/buff/debuff/control/taunt/purge/dispel/spend/restore_mp/
//   revive/shield/gain/interrupt/cd_up/refresh/reveal/copy_state/drain。

import (
	"fmt"
	"math"
	"math/rand"
)

// ErrEffectNotImplemented 保留为历史兼容 sentinel（M5 后引擎无未实现类型，
// 扫描测试改断言"全部真实映射"）；ErrUnknownEffectType 语义不变。
var (
	ErrEffectNotImplemented = fmt.Errorf("效果类型未实现（M5 引擎已全量覆盖，不应触发）")
	ErrUnknownEffectType    = fmt.Errorf("未知效果类型（表外新类型，禁止静默跳过）")
)

// Effect 效果声明的运行时形态（effect_defs 元素）——即 skills_data.EffectDef
// 的别名（同一 JSON 解码产物，两层引用不重复定义）。
type Effect = EffectDef

// EffectEnv 一次效果执行的环境（handler/敌方/嵌套 on_death 共用）。
type EffectEnv struct {
	Caster     int32             // 施法者 fighter_id
	SkillID    string            // 技能 id（错误信息与 CD 登记）
	Scope      map[string]uint64 // 公式变量（施法者属性+iGrade；dot 冻结快照由此拷贝）
	CmdForce   int32             // 客户端点选目标 force（325）
	CmdOrder   int32             // 客户端点选目标 order
	GroupSpec  *targetSpec       // 组级目标声明（效果无自带 target 时回退）
	LastValue  int64             // 上一条公式求值结果（gain amount_from_value 消费）
	DealtTotal int64             // 本计划已产出的直接伤害合计（星落 ratio 治疗消费）
	Depth      int32             // 嵌套深度（cast_skill/on_death 递归限深）
	NoTrigger  bool              // 触发效果体内不回咽喉⑦（#59：防触发伤害重入 hit/attacked 自触发）
	// 触发事件上下文（#60 原语消费）：reflect/heal_pct_of_damage/
	// mp_drain_pct_of_damage 按“当次伤害”结算，targetSpec side=attacker/master 寻址。
	TriggerOther    int32 // 事件相对方（hit=被打者 / attacked=攻击者）
	TriggerDmg      int32 // 当次伤害值
	TriggerPhysical bool  // 当次伤害是否物理
	// LastRepeat 本计划上一条 damage 效果的实际段数（连弩 repeat_from_state 等）。
	// 供后续 dot 段消费（见血封喉 desc「撕裂加深毒」——连击 N 段则毒箭叠 N 层）。
	LastRepeat int32
}

// engine 一次效果执行的上下文（g 为产出目标动作组）。
type engine struct {
	ctx *TurnCtx
	g   *ActionGroup
	env *EffectEnv
}

// runEffectDefs 逐条执行效果声明（顺序即数据序：消耗先行的审核约定靠它保证）。
// 单条效果出错即返回（调用侧记日志跳过整条施法——半执行状态不发流，同进退）。
func runEffectDefs(ctx *TurnCtx, g *ActionGroup, defs []Effect, env *EffectEnv) error {
	e := &engine{ctx: ctx, g: g, env: env}
	for _, def := range defs {
		if err := e.applyOne(def); err != nil {
			return fmt.Errorf("技能 %s 效果 %q: %w", env.SkillID, def.Type, err)
		}
	}
	return nil
}

// applyEffect 单效果单目标直映（M5 兼容入口，被动钩子与单测用）：绕过目标
// 解析，效果直接落在 target 上。多效果/目标选择/咽喉收口的正规入口是
// runEffectDefs（handler/敌方 AI/on_death 均走它）。
// 实现口径：Caster=target + self 定向 spec——damage/heal/mp/buff/control 等
// 对"自身"产出的效果即为目标本身；taunt 等把 Caster 当嘲讽者的效果在此口径下
// 语义退化（fixture 不涉及）。
func applyEffect(ctx *TurnCtx, g *ActionGroup, eff Effect, skillID string, scope map[string]uint64, target int32) error {
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster:    target,
		SkillID:   skillID,
		Scope:     scope,
		GroupSpec: &targetSpec{Side: "self", Selector: "single"},
	}}
	if err := e.applyOne(eff); err != nil {
		return fmt.Errorf("技能 %s 效果 %q: %w", skillID, eff.Type, err)
	}
	return nil
}

// applyOne 单条效果分发（穷尽 20 类 + default 闸）。
func (e *engine) applyOne(def Effect) error {
	switch def.Type {
	case "damage":
		return e.applyDamage(def)
	case "heal":
		return e.applyHeal(def)
	case "cast_skill":
		return e.applyCastSkill(def)
	case "dot":
		return e.applyDot(def)
	case "random_state":
		return e.applyRandomState(def)
	case "buff", "debuff":
		return e.applyBuffDebuff(def, def.Type == "debuff")
	case "control":
		return e.applyControl(def)
	case "taunt":
		return e.applyTaunt(def)
	case "purge":
		return e.applyPurge(def)
	case "dispel":
		return e.applyDispel(def)
	case "spend":
		return e.applySpend(def)
	case "restore_mp":
		return e.applyRestoreMP(def)
	case "revive":
		return e.applyRevive(def)
	case "shield":
		return e.applyShield(def)
	case "gain":
		return e.applyGain(def)
	case "interrupt":
		return e.applyInterrupt(def)
	case "cd_up":
		return e.applyCDUp(def)
	case "refresh":
		return e.applyRefresh(def)
	case "delay_charge":
		return e.applyDelayCharge(def)
	case "reveal":
		return e.applyReveal(def)
	case "copy_state":
		return e.applyCopyState(def)
	case "drain":
		return e.applyDrain(def)
	case "reflect":
		return e.applyReflect(def)
	case "heal_pct_of_damage":
		return e.applyHealPctOfDamage(def)
	case "mp_drain_pct_of_damage":
		return e.applyMPDrainPctOfDamage(def)
	case "swap_hp":
		return e.applySwapHP(def)
	case "stat_mod":
		return nil // 注册期一次性注入（registerSummonStatMods），战斗期不执行
	case "trigger":
		// 触发声明由 fireTriggers 六事件点消费（special 类技 passive=false 但
		// defs 全为 trigger——客户端正常不对其发包，防御性 no-op 不炸回合链）
		return nil
	default:
		return fmt.Errorf("未知效果类型 %q（技能 %s）——禁止静默跳过: %w", def.Type, e.env.SkillID, ErrUnknownEffectType)
	}
}

// ---------- 目标解析 ----------

// targetsOf 效果目标：自带 target 优先，回退组级 spec（组级也没有按
// "敌方点选单体" 兜底——普攻类组声明缺失时的安全口径）。
func (e *engine) targetsOf(def Effect) []int32 {
	spec := parseTargetSpec(mapOf(def.Params["target"]))
	if spec == nil {
		spec = e.env.GroupSpec
	}
	// 触发事件寻址（#60）：side=attacker → 事件相对方；side=master →
	// 施法灵兽的主人（英雄）——暗渡给主人回血、减速给主人加速度。
	if spec != nil {
		switch spec.Side {
		case "attacker":
			if e.env.TriggerOther != 0 {
				return []int32{e.env.TriggerOther}
			}
			return nil
		case "master":
			if m := e.masterOf(e.env.Caster); m != 0 {
				return []int32{m}
			}
			return nil
		}
	}
	return resolveTargets(e.ctx, spec, e.env.Caster, e.env.CmdForce, e.env.CmdOrder)
}

// masterOf 灵兽的主人寻址（#60）：施法者是我方灵兽实例 → 主人 = 玩家 UID；
// 非灵兽（英雄自身触发）→ 主人是自己。
func (e *engine) masterOf(fid int32) int32 {
	if bs, ok := e.ctx.src.(*BattleState); ok && bs.summonByID(fid) != nil {
		return int32(bs.PlayerUID)
	}
	return fid
}

func mapOf(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

// ---------- 参数访问器 ----------

// elemIsPhysical 判断效果是否物理系（element=物理）；缺 element 按魔法。
func elemIsPhysical(p map[string]any) bool {
	s, _ := effString(p, "element")
	return s == "物理"
}

func effString(p map[string]any, key string) (string, bool) {
	v, ok := p[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func effFloat(p map[string]any, key string) (float64, bool) {
	v, ok := p[key]
	if !ok || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	default:
		return 0, false
	}
}

func effInt(p map[string]any, key string) (int32, bool) {
	f, ok := effFloat(p, key)
	if !ok {
		return 0, false
	}
	return int32(f), true
}

func effBool(p map[string]any, key string) bool {
	v, ok := p[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

// evalFormula 求值效果公式（缺公式报错；0 结果由调用侧定口径）。
func (e *engine) evalFormula(expr string) (int64, error) {
	v, err := evalSkillExpr(expr, e.env.Scope)
	if err != nil {
		return 0, err
	}
	if v > skillMaxDamage {
		v = skillMaxDamage
	}
	e.env.LastValue = int64(v)
	return int64(v), nil
}

// formulaParam 取公式参数并求值；必须存在。
func (e *engine) formulaParam(p map[string]any, key string) (int64, error) {
	expr, ok := effString(p, key)
	if !ok {
		return 0, fmt.Errorf("缺 %s 公式", key)
	}
	return e.evalFormula(expr)
}

// hitChance 命中率闸（hit_chance 缺省 100 必中）。
func (e *engine) hitChance(p map[string]any) bool {
	ch, ok := effFloat(p, "hit_chance")
	if !ok || ch >= 100 {
		return true
	}
	return rand.Intn(100) < int(ch)
}

// hitChanceFor 逐目标命中率闸（冰封术 142010：desc/基线 _xk_seal_rate
// stub_login.py:3370-3378 公式——命中率依赖目标抗水，必须逐目标求值）：
//   - hit_chance_formula 存在 → scope = 施法者属性（env.Scope 已含
//     iQiangshui/iFashuChuantou/iGrade）+ 注入目标 iKangshui（敌方无属性表
//     默认 0，对齐基线 "tgt 抗水默认 0（无抗 -> 高命中）"）→ 求值后
//     clamp 0~100 掷骰（基线 max(0,min(100,_r))，且命中率是百分比必须掷骰）；
//   - 否则回退静态 hit_chance（整批口径不变）。
func (e *engine) hitChanceFor(target int32, p map[string]any) bool {
	if expr, ok := effString(p, "hit_chance_formula"); ok && expr != "" {
		scope := make(map[string]uint64, len(e.env.Scope)+1)
		for k, v := range e.env.Scope {
			scope[k] = v
		}
		if ks, ok2 := e.ctx.AttrOf(target, "iKangshui"); ok2 {
			scope["iKangshui"] = ks
		} else {
			scope["iKangshui"] = 0
		}
		// 基线 `_qf = attrs.get("qiangshui", 0) or 1`：强水 0 时按 1（防除零）
		if scope["iQiangshui"] == 0 {
			scope["iQiangshui"] = 1
		}
		v, err := evalSkillExpr(expr, scope)
		if err != nil {
			return false // 公式坏：视为未命中（服务端保守，不发控制）
		}
		ch := float64(v)
		if ch < 0 {
			ch = 0
		}
		if ch > 100 {
			ch = 100
		}
		if ch >= 100 {
			return true
		}
		return rand.Intn(100) < int(ch)
	}
	return e.hitChance(p)
}

// condPass 条件闸（cond: target_has_state / target_mp_at_or_below）。
func (e *engine) condPass(target int32, cond any) bool {
	m := mapOf(cond)
	if m == nil {
		return true
	}
	if st, ok := m["target_has_state"].(string); ok {
		return e.ctx.HasState(target, st)
	}
	if mx, ok := effFloat(m, "target_mp_at_or_below"); ok {
		mp, maxMP, ok2 := e.ctx.MPInfoOf(target)
		if !ok2 || maxMP <= 0 {
			return false
		}
		return int64(mp)*100 <= int64(maxMP)*int64(mx)
	}
	return true
}

// bonusMult 增伤乘数（bonus.when 判定 + multiply；附带爆炸/消耗状态处理，
// 西风烈星落爆炸/伏火火箭引爆语义）。返回乘数与是否触发。
// base 为本次主伤害（爆炸"相同伤害"口径用；<=0 时回退 env.LastValue 兼容
// 只查 when 判定的调用侧）。
func (e *engine) bonusMult(target int32, bonus any, physical bool, base int64) (float64, bool) {
	m := mapOf(bonus)
	if m == nil {
		return 1, false
	}
	when := mapOf(m["when"])
	mult, hasMult := effFloat(m, "multiply")
	if !hasMult {
		mult = 1
	}
	hit := true
	if when != nil {
		hit = false
		matchAny := true // 缺省 any（腐败蛊 target_has_state 数组 any 实证）
		if s, ok := when["match"].(string); ok && s == "all" {
			matchAny = false
		}
		if st, ok := when["target_has_state"]; ok {
			switch v := st.(type) {
			case string:
				hit = e.ctx.HasState(target, v)
			case []any:
				if matchAny {
					hit = false
					for _, x := range v {
						if s, ok := x.(string); ok && e.ctx.HasState(target, s) {
							hit = true
							break
						}
					}
				} else {
					hit = true
					for _, x := range v {
						if s, ok := x.(string); ok && !e.ctx.HasState(target, s) {
							hit = false
							break
						}
					}
				}
			}
		}
		if f, ok := effFloat(when, "caster_hp_below"); ok {
			hp, maxHP, ok2 := e.ctx.HPInfoOf(e.env.Caster)
			if ok2 && maxHP > 0 && hp*100 < maxHP*int32(f) {
				hit = true
			}
		}
		if v, ok := when["target_is_player"]; ok {
			ut, _ := e.ctx.UnitOf(target)
			isPlayer := ut == UnitHero
			want, ok2 := v.(bool)
			hit = ok2 && isPlayer == want
		}
	}
	if !hit {
		return 1, false
	}
	// 爆炸（西风烈：目标及周围受到相同伤害；伏火：目标及周围受到 explode_formula 火伤）
	if ex := mapOf(m["explode"]); ex != nil {
		e.applyExplode(target, m, physical, base)
	}
	// 消耗状态（爆炸消耗星落/火箭——dot 状态一并移除）
	if cs, ok := m["consume_state"].(string); ok {
		e.removeStateRows(target, cs)
	}
	return mult, hasMult && mult != 1
}

// applyExplode 爆炸伤害：目标周围（around 3x3）其他敌方单位各受与主伤害相同的
// 伤害（西风烈 desc「爆炸对目标及周围单位造成相同伤害」；伏火用 explode_formula
// 指定火伤公式）。2026-12-02 修复两处根因：
//  1. 数据 `"explode": {}` 是**空声明**——旧实现让 parseTargetSpec 的空 spec
//     覆盖默认 area/around 声明，选择器退化为 single 只返回中心，中心随后被
//     `id == target` 跳过 → 爆炸实际 0 目标（20:56 样本 900004/900005 未受击）。
//     现在只有带 selector/shape/fanwei 的声明才覆盖默认 3x3 口径。
//  2. 主伤害取调用侧传入的最终值（base），不再读 e.env.LastValue——后者是
//     公式原值，经 scale/per_positive 放大后与主伤害不等（"相同伤害"失真）。
func (e *engine) applyExplode(target int32, bonus map[string]any, physical bool, base int64) {
	spec := &targetSpec{Side: "enemy", Selector: "area", Shape: "around", W: 3, H: 3, Count: 9, AllowSealed: true}
	// 中心 = 主伤害目标本人的站位（爆炸围绕被击中的单位展开）；目标未登记
	// （异常/合成 fixture）时退回本次点选位。
	force, order := e.env.CmdForce, e.env.CmdOrder
	if p, ok := e.ctx.positions[target]; ok {
		force, order = p.force, p.order
	}
	if fs := mapOf(bonus["explode"]); fs != nil {
		if s := parseTargetSpec(fs); s != nil && (s.Selector != "" || s.Shape != "" || s.Fanwei != "") {
			spec = s
		}
	}
	// 爆炸元素（伏火 desc「受到…*0.6]火伤害」）：explode_element 优先于主伤害元素，
	// 否则物理主伤害的爆炸会被按物理结算（法术抗性/减免分轨失真）。
	if el, ok := effString(bonus, "explode_element"); ok && el != "" {
		// elemIsPhysical 对「物理」返回 true、水/火/风等法术元素 false——直接赋值。
		// 旧实现取了反（!elemIsPhysical），水/火爆炸被按物理轨道结算（暴击/物免池
		// 失真，143040 伏火与 142030 六棱飞霜同受影响）。
		physical = elemIsPhysical(map[string]any{"element": el})
	}
	// 中心目标是否也吃爆炸：伏火 desc「使目标以及周围单位受到 0.6 火伤害」→
	// include_center=true 时中心除主伤害外再吃一次爆炸火伤；西风烈 desc
	// 「相同伤害」由主伤害承担，中心不重复（默认 false）。
	includeCenter := false
	if ex := mapOf(bonus["explode"]); ex != nil {
		includeCenter = effBool(ex, "include_center")
	}
	amount := base
	if expr, ok := effString(bonus, "explode_formula"); ok {
		if expr != "" {
			v, err := e.evalFormula(expr)
			if err != nil {
				return // 公式坏：整条爆炸不发（不发 0 值行）
			}
			amount = v
		}
	}
	if amount <= 0 {
		amount = e.env.LastValue
	}
	if amount <= 0 {
		return
	}
	for _, id := range resolveTargets(e.ctx, spec, e.env.Caster, force, order) {
		if id == target && !includeCenter {
			continue // 中心目标本体已吃主伤害（include_center=true 时也吃爆炸火伤）
		}
		e.emitDamage(id, amount, physical)
	}
}

// ---------- 咽喉：伤害 ----------

// emitDamage 伤害咽喉（普攻/技能/AOE/dot 跳伤/爆炸/敌方反击共用）：
// 免疫 → 吸收池/减伤（含护持转移）→ 受击易伤 → 太上法身耗蓝 → 血行 + 血条。
// 返回实际落到血上的伤害（0 = 被免/吸完；供星落 ratio 回合统计）。
func (e *engine) emitDamage(target int32, amount int64, physical bool) int64 {
	if amount <= 0 {
		return 0
	}
	// ① 无敌（圣巫 buff）：全免
	if e.ctx.HasState(target, "无敌") {
		return 0
	}
	dmg := amount
	// ①½ 暴击掷骰（设计 §6.5）：物理/法术分轨取攻击者暴击率，命中
	// ×(1.5 + 程度/100)；放大后进易伤/吸收（先放大后减免，口径注记）。
	crit := false
	if e.baojiRoll(e.env.Caster, physical) {
		crit = true
		dmg = dmg * (baojiBasePct + e.baojiDegreePct(e.env.Caster, physical)) / 100
	}
	// ② 受击易伤（吸血蛊 +20%）
	for _, s := range e.ctx.StatesOf(target) {
		if v, ok := stateParamFloat(s.Params, "vulnerable"); ok && v > 0 {
			dmg = dmg * (100 + int64(v)) / 100
		}
	}
	// ③ 吸收池（同袍/蚩尤之力/长生散：按池吸；苦行：减免计入池耗）
	dmg = e.absorbAndReduce(target, dmg, physical)
	if dmg <= 0 {
		return 0
	}
	// ④ 太上法身（受击耗蓝不耗血）：转法力伤害
	if e.ctx.HasState(target, "太上法身") {
		mp, _, ok := e.ctx.MPInfoOf(target)
		if ok {
			lost := dmg
			if lost > int64(mp) {
				lost = int64(mp)
			}
			if lost > 0 {
				e.emitMP(target, -lost)
			}
			return lost
		}
	}
	// ⑤ 不屈（被动免死）：致死伤害钳到剩 1 血
	dmg = e.clampByBuqu(target, dmg)
	if dmg <= 0 {
		return 0
	}
	// ⑥ 血行 + 血条（组内已累计口径）
	e.env.DealtTotal += dmg
	delta := -int32(dmg)
	pct, ok := e.hpPercentAfter(target, delta)
	if !ok {
		return 0
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: delta, Kind: "hp", Hit: true, Crit: crit})
	e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iHpPercent", Value: pct})
	// ⑦ 被动钩子（受击侧/攻击侧）
	e.passiveOnDamage(e.env.Caster, target, int32(dmg), physical)
	return dmg
}

// absorbAndReduce 吸收池与减伤扣减（③）：护持减免转移施法者回血；苦行/护盾池
// 按序消耗，池空触发状态终结（51 + on_break_rain）。
func (e *engine) absorbAndReduce(target int32, dmg int64, physical bool) int64 {
	for _, s := range e.ctx.StatesOf(target) {
		if dmg <= 0 {
			break
		}
		pool := e.ctx.ShieldPool(s.Key)
		if pool == nil {
			continue
		}
		if pool.PhysicalOnly && !physical {
			continue // 蚩尤之力：免物理不免魔法
		}
		if pool.ReduceOnly {
			// 苦行：减免百分比（角色/灵兽异率），减免量计入合计池
			pct, okPct := stateParamFloat(s.Params, "reduce")
			if ut, isUnit := e.ctx.UnitOf(target); isUnit && ut == UnitSummon {
				if v, ok2 := stateParamFloat(s.Params, "reduce_pet"); ok2 {
					pct, okPct = v, true
				}
			}
			if !okPct || pct <= 0 {
				continue
			}
			reduced := dmg * int64(pct) / 100
			if reduced > pool.Amount {
				reduced = pool.Amount
			}
			if reduced <= 0 {
				continue
			}
			pool.Amount -= reduced
			dmg -= reduced
			if pool.Amount <= 0 {
				e.breakPool(pool)
			}
			continue
		}
		// 护持型（reduce + transfer_to_caster，无池）：减免一半转施法者回血
		if rv, ok := stateParamFloat(s.Params, "reduce"); ok && rv > 0 {
			reduced := dmg * int64(rv) / 100
			if reduced > dmg {
				reduced = dmg
			}
			dmg -= reduced
			// transfer_to_caster：减免的一半转施法者回血。基线 stub_login.py:6136
			// 明文守卫——caster==target 时不能回血（否则自挂护持=减免后全额回自己，
			// 等效 100% 免伤），只保留减免本身。
			if stateParamBool(s.Params, "transfer_to_caster") && reduced > 0 && e.env.Caster != target {
				e.emitHeal(e.env.Caster, reduced, true)
			}
			continue
		}
		// 吸收池型（同袍/蚩尤/长生散）
		if pool.Amount > 0 {
			absorbed := dmg
			if absorbed > pool.Amount {
				absorbed = pool.Amount
			}
			pool.Amount -= absorbed
			dmg -= absorbed
			if pool.Amount <= 0 {
				e.breakPool(pool)
			}
		}
	}
	return dmg
}

// breakPool 吸收池终结：池内成员清状态（51）+ 移除池 + on_break_rain 雨泽咒
// （同袍 _why：盾被击爆时盾内所有单位获得雨泽咒 3 回合）。
func (e *engine) breakPool(pool *shieldPool) {
	for fid := range pool.Members {
		e.removeStateRows(fid, pool.Key)
	}
	if pool.OnBreakRain {
		for fid := range pool.Members {
			if _, maxHP, ok := e.ctx.HPInfoOf(fid); !ok || maxHP <= 0 {
				continue
			}
			e.applyHotState(fid, "雨泽咒", 3, pool.formula, pool.scope, false)
		}
	}
	e.ctx.RemoveShieldPool(pool.Key)
}

// clampByBuqu 不屈免死（被动 113020 组）：本次伤害将把目标打到 0 时钳到剩 1，
// 并登记被动内置 CD（等级递减，下限 2）。
func (e *engine) clampByBuqu(target int32, dmg int64) int64 {
	hp, _, ok := e.ctx.HPInfoOf(target)
	if !ok {
		return dmg
	}
	pending := int64(hp) + int64(e.groupHPDelta(target))
	if pending <= 0 || pending > dmg {
		return dmg // 已经死了（前序伤害）或本次不至于致死
	}
	if pending-dmg > 0 {
		return dmg // 不会致死
	}
	if !e.hasPassive(target, "113020") {
		return dmg
	}
	if left, ok := e.ctx.CDLeft(target, "passive:113020"); ok && left > 0 {
		return dmg // 免死 CD 中
	}
	level := e.passiveLevel(target, "113020")
	cd := int32(6 - level)
	if cd < 2 {
		cd = 2
	}
	e.ctx.SetCD(target, "passive:113020", cd)
	return pending - 1 // 恰好剩 1 血
}

// ---------- 咽喉：治疗 ----------

// emitHeal 治疗咽喉：受治疗加成（仰生+33%/圣巫+50%）→ 受治疗降低（竭泽，
// 只影响直接治疗——hot 跳血绕过）→ 血行 + 血条（上限钳制）。
func (e *engine) emitHeal(target int32, amount int64, direct bool) int64 {
	if amount <= 0 {
		return 0
	}
	heal := amount
	for _, s := range e.ctx.StatesOf(target) {
		if v, ok := stateParamFloat(s.Params, "heal_bonus_pct"); ok && v > 0 {
			heal = heal * (100 + int64(v)) / 100
		}
		// 求诊（11313）仰生：目标身上带「仰生」状态 → 受治疗 ×1.33（基线
		// skill_engine/effects.py heal 求诊段硬编码 `value*1.33`，镜像
		// stub_login `if "yangsheng" in fight_addons`——按状态名判定，
		// 效果数据无参数，不能走 heal_bonus_pct 死路径）。
		if s.Key == "仰生" {
			heal = heal * 133 / 100
		}
		if direct {
			if v, ok := stateParamFloat(s.Params, "heal_down_pct"); ok && v > 0 {
				heal = heal * (100 - int64(v)) / 100
			}
		}
	}
	if heal <= 0 {
		return 0
	}
	pct, ok := e.hpPercentAfter(target, int32(heal))
	if !ok {
		return 0
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(heal), Kind: "hp", Hit: true})
	e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iHpPercent", Value: pct})
	return heal
}

// ---------- 咽喉：法力 ----------

// emitMP 法力咽喉：法力行 + 15 iMpPercent 行（负=扣，正=回；施法者扣蓝同路）。
func (e *engine) emitMP(target int32, delta int64) int64 {
	if delta == 0 {
		return 0
	}
	mp, maxMP, ok := e.ctx.MPInfoOf(target)
	if !ok || maxMP <= 0 {
		return 0
	}
	after := int64(mp) + delta
	if after < 0 {
		delta -= after // 蓝不够扣就扣到 0（吞蓝/耗蓝口径）
		after = 0
	}
	if after > int64(maxMP) {
		delta -= after - int64(maxMP)
		after = int64(maxMP)
	}
	pct := int32(after * 100 / int64(maxMP))
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(delta), Kind: "mp"})
	e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iMpPercent", Value: pct})
	return delta
}

// ---------- 咽喉：状态 ----------

// stateFlagsList 状态原语 → 控制标记集合（一状态可同时携带多标记——封印
// cannot_act+untargetable：desc「无法行动，但是也不会被攻击到」，2026-12-02
// 修复 applyControl 硬编码 cannot_act 丢失配置 traits 的口径）。到期由
// RecomputeFlags 统一清。
func stateFlagsList(traits []string) []string {
	var out []string
	for _, t := range traits {
		switch t {
		case "cannot_act":
			out = append(out, FlagNoAct)
		case "untargetable":
			out = append(out, FlagUntargetable)
		}
	}
	return out
}

// applyState 状态登记咽喉：50 行（状态名有客户端映射才发——无映射按基线
// _send_effect_states 口径跳行，服务端状态照常）+ 状态表 + 到期 Linger + 控制标记。
func (e *engine) applyState(target int32, key string, turns int32, negative bool, traits []string, attrs map[string]int32, params map[string]any) {
	if wire, ok := statusWireKey(key); ok {
		row := AddonRow{Target: target, Key: wire}
		if turns > 0 {
			row.Bout = &turns
		}
		e.g.Addons = append(e.g.Addons, row)
	}
	e.ctx.AddState(target, &activeState{Key: key, Turns: turns, Negative: negative, Traits: traits, Attrs: attrs, Params: params})
	for _, flag := range stateFlagsList(traits) {
		e.ctx.SetFlag(target, flag)
	}
}

// removeStateRows 移除状态并发 51 清除行（驱散/到期/破池共用；无客户端映射的
// 状态跳行——与 applyState 同口径，服务端照清）。
func (e *engine) removeStateRows(fid int32, key string) bool {
	if !e.ctx.RemoveState(fid, key) {
		return false
	}
	if wire, ok := statusWireKey(key); ok {
		e.g.Addons = append(e.g.Addons, AddonRow{Target: fid, Key: wire, Clear: true})
	}
	// 状态级标记清理：同标记的其它状态仍存活则保留标记
	e.recomputeFlags(fid)
	return true
}

// recomputeFlags 按（剩余状态 × 原语）重算控制标记——委托 TurnCtx.RecomputeFlags
// （状态表权威）。嘲讽不经 traits 映射：无「嘲讽」状态时同步清 taunt 关系与标记
// （旧实现无条件 ClearTaunt——驱散任意状态会误清嘲讽，此处按状态存在性收敛）。
func (e *engine) recomputeFlags(fid int32) {
	e.ctx.RecomputeFlags(fid)
	if e.ctx.FindState(fid, "嘲讽") == nil {
		e.ctx.ClearTaunt(fid)
		e.ctx.ClearFlag(fid, FlagTaunted)
	}
}

// applyHotState hot 状态（持续回血 buff）：状态行 + Linger（Heal=true）。
func (e *engine) applyHotState(target int32, key string, turns int32, formula string, scope map[string]uint64, instant bool) {
	e.applyState(target, key, turns, false, nil, nil, nil)
	if instant {
		// 当回合先结算一次（雨泽咒/露华引/泥偶术 _why）
		if v, err := evalSkillExpr(formula, scope); err == nil && v > 0 {
			e.emitHeal(target, int64(v), false) // hot 跳血不受竭泽影响
		}
	}
	e.ctx.AddLinger(LingerTick{Target: target, Key: key, Formula: formula, Rounds: turns, Scope: copyScope(scope), Heal: true})
}

// addonWire 状态行的 50/51/续期行键转换（无映射返回 ok=false，调用侧跳行）。
func addonWire(key string) (string, bool) {
	return statusWireKey(key)
}

// ---------- 逐类实现 ----------

// applyDamage 伤害效果（§参数：formula/span/scale/resource_scale/bonus/
// per_positive/cond/dmg_type/element/repeat/lianji_state）。
func (e *engine) applyDamage(def Effect) error {
	p := def.Params
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil // 无合法目标（点空地且阵亡过滤后）——静默跳过
	}
	physical := elemIsPhysical(p) // 缺 element 按魔法（AOE 法术技实证）
	// 基础伤害：公式或区间插值
	var base int64
	if span := mapOf(p["span"]); span != nil {
		lo, err := e.formulaParam(p, "formula")
		if err != nil {
			return err
		}
		hiExpr, ok := effString(span, "hi_formula")
		if !ok {
			return fmt.Errorf("span 缺 hi_formula")
		}
		hi, err := e.evalFormula(hiExpr)
		if err != nil {
			return err
		}
		base, err = spanValue(e.ctx, e.env, span["by"], target0(targets), lo, hi)
		if err != nil {
			return err
		}
	} else {
		v, err := e.formulaParam(p, "formula")
		if err != nil {
			// default_attack（灵兽技无公式段：基线 skill_value 无公式 fallback
			// 普攻攻击力，stub_login.py:5274 同口径）
			if _, isDA := p["default_attack"]; isDA {
				base = int64(e.env.Scope["iAttack"])
			} else {
				return err
			}
		} else {
			base = v
		}
	}
	repeat := int32(1)
	if n, ok := effInt(p, "repeat"); ok && n > 1 {
		repeat = n
	}
	// repeat_range（灵兽秘法：desc「2至5次」随机段数，基线 effect_multi_hit
	// stub skill_effects.py 同口径）
	if rr := mapOf(p["repeat_range"]); rr != nil {
		mn, _ := effInt(rr, "min")
		mx, _ := effInt(rr, "max")
		if mn < 1 {
			mn = 1
		}
		if mx < mn {
			mx = mn
		}
		repeat = int32(mn) + int32(rand.Intn(int(mx-mn+1)))
	}
	// repeat_decay（灵兽秘法：每段是上一段的一半，基线 skill_effects.py:
	// effect_multi_hit 用户确认规则）
	decay := 1.0
	if dv, ok := effFloat(p, "repeat_decay"); ok && dv > 0 && dv < 1 {
		decay = dv
	}
	// repeat_from_state（聚劲连弩：desc「有连弩状态的单位在使用见血封喉技能时
	// 可进行2-4次额外攻击，释放后状态消失」，基线 stub_login.py:3716-3730）：
	// 施法者带该状态 → 额外随机 [min,max] 段叠加到 repeat；consume=true 移除
	// 施法者状态。min/max 是**额外**次数（基线主击 1 次+额外 2~4）。
	if rs := mapOf(p["repeat_from_state"]); rs != nil {
		if st, _ := effString(rs, "state"); st != "" && e.ctx.HasState(e.env.Caster, st) {
			mn, _ := effInt(rs, "min")
			mx, _ := effInt(rs, "max")
			if mn < 0 {
				mn = 0
			}
			if mx < mn {
				mx = mn
			}
			repeat += int32(mn) + int32(rand.Intn(int(mx-mn+1)))
			if effBool(rs, "consume") {
				e.removeStateRows(e.env.Caster, st)
			}
		}
	}
	perPositive, hasPerPos := effFloat(p, "per_positive")
	e.env.LastRepeat = repeat // 供后续 dot 段读「连击段数」（见血封喉叠毒层数）
	for _, target := range targets {
		// cond 条件闸（风雨交加：目标处于逆境才有追加段）
		if !e.condPass(target, p["cond"]) {
			continue
		}
		dmg := base
		// 猎命 scale：血量百分比曲线（80%→1.0 … 30%→2.0）
		if sc := mapOf(p["scale"]); sc != nil {
			hp, maxHP, ok := e.ctx.HPInfoOf(target)
			if ok && maxHP > 0 {
				pct := float64(hp) / float64(maxHP) * 100
				from, _ := effFloat(sc, "from")
				to, _ := effFloat(sc, "to")
				mn, _ := effFloat(sc, "min")
				mx, _ := effFloat(sc, "max")
				ratio := mn
				if from != to {
					t := (from - pct) / (from - to)
					if t < 0 {
						t = 0
					}
					if t > 1 {
						t = 1
					}
					ratio = mn + (mx-mn)*t
				}
				dmg = int64(math.Round(float64(dmg) * ratio))
			}
		}
		// 万虫蛊 resource_scale：骷髅 0→1.0 … 10→3.3
		if rs := mapOf(p["resource_scale"]); rs != nil {
			res, _ := effString(rs, "resource")
			mx, _ := effFloat(rs, "max")
			from, _ := effFloat(rs, "from")
			to, _ := effFloat(rs, "to")
			have := float64(e.ctx.ResourceOf(e.env.Caster, res))
			if mx > 0 {
				if have > mx {
					have = mx
				}
				ratio := from + (to-from)*have/mx
				dmg = int64(math.Round(float64(dmg) * ratio))
			}
		}
		// 正面状态增益（引毒术/春冰咒：每正面状态 +20%）
		if hasPerPos && perPositive > 0 {
			n := e.countStates(target, false)
			dmg = int64(math.Round(float64(dmg) * (1 + perPositive*float64(n))))
		}
		// bonus 增伤（含爆炸/消耗状态副作用）：爆炸等额伤害以本次最终 dmg 为准
		if mult, triggered := e.bonusMult(target, p["bonus"], physical, dmg); triggered && mult > 1 {
			dmg = int64(math.Round(float64(dmg) * mult))
		}
		// 法力伤害（断喝：扣蓝不扣血）
		if dt, ok := effString(p, "dmg_type"); ok && dt == "mp" {
			e.emitMP(target, -dmg)
			continue
		}
		// 多段（扬威/玄牝之门 repeat N；秘法 repeat_range + repeat_decay 逐段递减）
		for i := int32(0); i < repeat; i++ {
			e.emitDamage(target, dmg, physical)
			dmg = int64(math.Round(float64(dmg) * decay))
		}
		// 连击状态消费（战击 lianji_state：祭剑层数 → 追加一段）
		if ls, ok := effString(p, "lianji_state"); ok {
			e.consumeLianji(e.env.Caster, ls, base, target, physical)
		}
	}
	return nil
}

// consumeLianji 连击状态消费（战击 _why：祭剑权威存储，层数驱动追加攻击）：
// 有该状态则对当前目标追加一段等额伤害并减一层，层尽移除状态。
func (e *engine) consumeLianji(caster int32, key string, base int64, target int32, physical bool) {
	s := e.ctx.FindState(caster, key)
	if s == nil || s.Layers <= 0 {
		return
	}
	e.emitDamage(target, base, physical)
	s.Layers--
	if s.Layers <= 0 {
		e.removeStateRows(caster, key)
	}
}

// spanValue 区间插值（出生入死/气势如虹）：ratio=当前/上限（caster_hp→施法者
// 气血、target_mp→目标法力）钳 0..1，dmg = hi - (hi-lo)*ratio（基线 :5342 同款）。
func spanValue(ctx *TurnCtx, env *EffectEnv, by any, target int32, lo, hi int64) (int64, error) {
	byStr, _ := by.(string)
	var cur, max int64
	switch byStr {
	case "caster_hp":
		hp, maxHP, ok := ctx.HPInfoOf(env.Caster)
		if !ok {
			return 0, fmt.Errorf("span caster_hp 无血量信息")
		}
		cur, max = int64(hp), int64(maxHP)
	case "target_mp":
		mp, maxMP, ok := ctx.MPInfoOf(target)
		if !ok {
			return 0, fmt.Errorf("span target_mp 无法力信息")
		}
		cur, max = int64(mp), int64(maxMP)
	case "target_hp":
		// 夺魄一刀：desc「目标气血越低伤害越高」——气血低 → ratio 低 → 接近 hi
		hp, maxHP, ok := ctx.HPInfoOf(target)
		if !ok {
			return 0, fmt.Errorf("span target_hp 无血量信息")
		}
		cur, max = int64(hp), int64(maxHP)
	default:
		return 0, fmt.Errorf("span by=%q 未支持", byStr)
	}
	ratio := 1.0
	if max > 0 {
		ratio = float64(cur) / float64(max)
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return int64(math.Round(float64(hi) - float64(hi-lo)*ratio)), nil
}

// applyHeal 治疗效果（§参数：formula/self_hp_percent_per_target/per_positive/
// ratio/value_from_resource/resource_mult/target）。
func (e *engine) applyHeal(def Effect) error {
	p := def.Params
	targets := e.targetsOf(def)
	// 施法代价（相忘江湖：desc「消耗自己当前气血的30%」——自耗血不吃减伤/
	// 无敌，直接发施法者负血行+血条行，applyPlan 消费扣血）
	if pct, ok := effFloat(p, "hp_cost_pct"); ok && pct > 0 {
		hp, maxHP, ok2 := e.ctx.HPInfoOf(e.env.Caster)
		if ok2 && maxHP > 0 && hp > 0 {
			cost := int64(hp) * int64(pct) / 100
			if cost < 1 {
				cost = 1
			}
			if cost >= int64(hp) {
				cost = int64(hp) - 1 // 不许把自己耗死
			}
			pctAfter := int32((int64(hp) - cost) * 100 / int64(maxHP))
			e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: -int32(cost), Kind: "hp", Hit: true})
			e.g.Percents = append(e.g.Percents, PercentRow{Target: e.env.Caster, Prop: "iHpPercent", Value: pctAfter})
		}
	}
	// 施法者回血系数（睥睨天下：基线 effects.py heal 固定按 max_targets 倍数
	// —— hmax*pct*max(1,max_targets)，与实际命中数无关；目标声明 self/all
	// 只是路由用，不参与倍数）。
	if per, ok := effFloat(p, "self_hp_percent_per_target"); ok {
		_, maxHP, ok2 := e.ctx.HPInfoOf(e.env.Caster)
		if !ok2 || maxHP <= 0 {
			return fmt.Errorf("self_hp_percent_per_target 无施法者血量上限")
		}
		mult := int64(1)
		if mx, ok := effInt(p, "max_targets"); ok && int64(mx) > mult {
			mult = int64(mx)
		}
		e.emitHeal(e.env.Caster, int64(maxHP)*int64(math.Round(per*100))/100*mult, true)
		return nil
	}
	// 伤害转化治疗（星落：直接+持续伤害 30% 转己方血量最少单位）
	if ratio, ok := effFloat(p, "ratio"); ok {
		amount := int64(math.Round(float64(e.env.DealtTotal) * ratio))
		if amount > 0 {
			for _, t := range targets {
				e.emitHeal(t, amount, true)
			}
		}
		return nil
	}
	// 资源转化治疗（怒发冲冠：激怒值×0.65）
	if res, ok := effString(p, "value_from_resource"); ok {
		mult := 1.0
		if m, ok := effFloat(p, "resource_mult"); ok {
			mult = m
		}
		amount := int64(math.Round(float64(e.ctx.ResourceOf(e.env.Caster, res)) * mult))
		if amount > 0 {
			for _, t := range targets {
				e.emitHeal(t, amount, true)
			}
		}
		return nil
	}
	// 公式治疗（含 per_positive 正面状态增益——春冰咒：先算治疗再吞）
	var base int64
	if expr, ok := effString(p, "formula"); ok {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		base = v
	} else if v, ok := effFloat(p, "value"); ok {
		base = int64(v)
	} else {
		return fmt.Errorf("heal 缺 formula/value")
	}
	perPositive, hasPerPos := effFloat(p, "per_positive")
	for _, t := range targets {
		// cond_state（相忘江湖元清散额外回复：目标带任一声明状态才吃该段）
		if !e.condStatePass(t, p["cond_state"]) {
			continue
		}
		amount := base
		if hasPerPos && perPositive > 0 {
			n := e.countStates(t, false)
			amount = int64(math.Round(float64(amount) * (1 + perPositive*float64(n))))
		}
		e.emitHeal(t, amount, true)
	}
	return nil
}

// applyDot dot 效果（§参数：formula/state/turns/instant/growth/max_layers/
// hit_chance/bonus/element/spread_on_expire）。
func (e *engine) applyDot(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("dot 缺 state")
	}
	turns, ok := effInt(p, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("dot 缺 turns 或非正数")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// 无公式 dot = restack 语义（见血封喉/落星：目标已有毒箭才加深并重算回合；
	// 反噬：状态机层数驱动，先挂状态）
	expr, hasFormula := effString(p, "formula")
	for _, target := range targets {
		if !e.hitChance(p) {
			continue
		}
		// pct_of_trigger_dmg（碧磷 3465：每回合受「触发该状态技能」50% 法术
		// 伤害）——以当次触发伤害 ×pct 冻结为快照基值（trigger 环境注入）
		var base uint64
		if tp, ok := effFloat(p, "pct_of_trigger_dmg"); ok && tp > 0 && e.env.TriggerDmg > 0 {
			base = uint64(int64(e.env.TriggerDmg) * int64(tp) / 100)
			hasFormula = false // 直值口径，无公式
		}
		// bonus（钻心蛊：非玩家 ×1.1）在登记时冻结进快照基值
		if hasFormula {
			v, err := evalSkillExpr(expr, e.env.Scope)
			if err != nil {
				return fmt.Errorf("dot 公式求值失败: %w", err)
			}
			// formula_div（挽歌挂风魂：desc 无独立公式段，基线 stub_login.py:3324
			// _xk_set 风魂 dmg=int(dmg/3)——用主公式整除，随挽歌等级）
			if dv, ok := effInt(p, "formula_div"); ok && dv > 1 {
				v /= uint64(dv)
			}
			if mult, triggered := e.bonusMult(target, p["bonus"], elemIsPhysical(p), int64(v)); triggered && mult > 1 {
				v = uint64(math.Round(float64(v) * mult))
			}
			if v > skillMaxDamage {
				v = skillMaxDamage
			}
			base = v
		}
		e.applyDotState(target, key, turns, expr, base, p)
	}
	return nil
}

// applyRandomState 命中后按权重随机挂一个状态（雷翼 143010/020/030：desc
// 「有 66%/33% 几率射出火箭或者毒箭」——基线 _xk_shoot 命中后 50/50 二选一；
// 旧数据只挂毒箭，火箭分支 0%）。候选声明：
//
//	{"state":"火箭","kind":"buff","turns":3}
//	{"state":"毒箭","kind":"dot","formula":1,"turns":3}
//
// formula 支持 per-level 数字索引（resolveFormulaNode 的 states 递归解析）。
func (e *engine) applyRandomState(def Effect) error {
	p := def.Params
	raw, _ := p["states"].([]any)
	cands := make([]map[string]any, 0, len(raw))
	for _, x := range raw {
		if m, ok := x.(map[string]any); ok {
			cands = append(cands, m)
		}
	}
	if len(cands) == 0 {
		return nil
	}
	weights := make([]float64, len(cands))
	total := 0.0
	for i, c := range cands {
		w := 1.0
		if v, ok := effFloat(c, "weight"); ok && v > 0 {
			w = v
		}
		weights[i] = w
		total += w
	}
	// 逐目标独立掷骰（旧实现在整批层面掷一次：多目标 AOE 要么全挂要么全不挂，
	// 玩家体感"火箭/毒箭几率低"；desc 的 66%/33% 是每个目标各自的触发率）。
	for _, target := range e.targetsOf(def) {
		if !e.hitChanceFor(target, p) {
			continue
		}
		r := rand.Float64() * total
		pick := cands[len(cands)-1]
		for i, w := range weights {
			if r < w {
				pick = cands[i]
				break
			}
			r -= w
		}
		state, _ := effString(pick, "state")
		if state == "" {
			continue
		}
		turns, _ := effInt(pick, "turns")
		if turns <= 0 {
			turns = 3
		}
		kind, _ := effString(pick, "kind")
		if kind == "dot" {
			formula, _ := effString(pick, "formula")
			base := uint64(0)
			if formula != "" {
				if v, err := e.evalFormula(formula); err == nil && v > 0 {
					base = uint64(v)
				}
			}
			e.applyDotState(target, state, turns, formula, base, pick)
			continue
		}
		e.applyState(target, state, turns, true, nil, nil, pick)
	}
	return nil
}

// applyDotState 单目标 dot 登记（层叠/传染/hot 公共底座）。
func (e *engine) applyDotState(target int32, key string, turns int32, formula string, base uint64, p map[string]any) {
	negative := true
	growth, _ := effFloat(p, "growth")
	spread := effBool(p, "spread_on_expire")
	// 连击叠层（见血封喉 desc「撕裂加深毒，最多叠加5层」+ 用户口径"连击几次
	// 叠几层"）：damage 段的连击段数经 env.LastRepeat 传来（连弩额外 2~4 段）。
	inc := int32(1)
	if effBool(p, "layers_from_last_repeat") && e.env.LastRepeat > 1 {
		inc = e.env.LastRepeat
	}
	// 已有同 key dot：叠层/刷新（毒箭 max_layers=5、反噬 max_layers=4——
	// "每次叠加都会刷新回合数"）
	for i := range e.ctx.Lingers {
		lt := &e.ctx.Lingers[i]
		if lt.Target == target && lt.Key == key {
			maxLayers, hasMax := effInt(p, "max_layers")
			if lt.Layers < 1 {
				lt.Layers = 1
			}
			lt.Layers += inc
			if hasMax && maxLayers > 0 && lt.Layers > maxLayers {
				lt.Layers = maxLayers
			}
			lt.Rounds = turns
			if lt.Formula == "" && formula != "" {
				lt.Formula = formula // restack 型补上公式（源自登记）
				lt.Scope = copyScope(e.env.Scope)
			}
			if base > 0 {
				lt.Scope["__base"] = base
			}
			// 50 续期行 + 52 层数行（客户端 desc_ex「毒箭叠加层数：%s」靠 52；
			// 只发 50 时层数显示永远停在 1——见血封喉/落星"加深毒层数"不可见）。
			// Params 非空时 builder 的 Addon 会紧邻跟一条 52（不重复 50，W5 安全）。
			bt := turns
			if wire, ok := statusWireKey(key); ok {
				e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt,
					Params: []int32{lt.Layers}})
			}
			return
		}
	}
	// 新登记（连击叠层：见血封喉在连弩状态下首挂毒箭也要按连击段数叠层）
	maxLayers, hasMax := effInt(p, "max_layers")
	layers := inc
	if hasMax && maxLayers > 0 && layers > maxLayers {
		layers = maxLayers
	}
	lt := LingerTick{Target: target, Key: key, Formula: formula, Rounds: turns,
		Scope: copyScope(e.env.Scope), Heal: false, Growth: growth, Layers: layers, Spread: spread,
		// instant 首跳在本函数末尾立即结算；tickLingers 每回合末照常跳伤
		//（用户口径：回合末必须有持续伤害，且每跳即时转化治疗）。
		InstantSettled: effBool(p, "instant") && formula != ""}
	if base > 0 {
		lt.Scope["__base"] = base
	}
	e.ctx.AddLinger(lt)
	e.applyState(target, key, turns, negative, nil, nil, p)
	// instant：施放当回合先结算一次（蝎子蛊/雨泽咒 _why）
	if effBool(p, "instant") && formula != "" {
		v := int64(base)
		if v == 0 {
			if x, err := evalSkillExpr(formula, lt.Scope); err == nil {
				v = int64(x)
			}
		}
		if v > 0 {
			e.emitDamage(target, v, elemIsPhysical(p))
		}
	}
}

// applyBuffDebuff buff/debuff 效果（§参数：state/turns/attr/value/value_formula/
// target/hit_chance/layers_random/max_layers/vulnerable/on_death/heal_from_value/
// instant/hp_max_percent/heal_on_apply/reduce/reduce_pet/absorb_cap_formula/
// shared_cap/transfer_to_caster/traits）。
func (e *engine) applyBuffDebuff(def Effect, negative bool) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("缺 state")
	}
	turns, _ := effInt(p, "turns") // 缺省 = 永久（0）
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// turns_up（招差术 142060：desc「使目标的施法蓄力延时+1」——只对**已有**
	// 该状态的目标回合+up 并续 50 行，无状态者不挂新状态；基线蓄力延时是
	// 独立语义，不走挂 buff 通道）
	if up, ok := effInt(p, "turns_up"); ok && up > 0 {
		for _, target := range targets {
			s := e.ctx.FindState(target, key)
			if s == nil {
				continue
			}
			s.Turns += int32(up)
			for i := range e.ctx.Lingers {
				lt := &e.ctx.Lingers[i]
				if lt.Target == target && lt.Key == key {
					lt.Rounds = s.Turns
				}
			}
			if wire, ok := statusWireKey(key); ok {
				bt := s.Turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
			}
		}
		return nil
	}
	if !e.hitChance(p) {
		return nil
	}
	// 层数：layers_random 随机；stack_on_recast 叠加（风怒：每次触发 +1 层，
	// max_layers 封顶）。注意不能把 max_layers 直接当"重复施放必叠层"的通用
	// 语义——破甲 111040 的 max_layers=5 是"每回合 +1 层"的另一机制，审核
	// 注记明确"先挂状态不叠加"，通用叠层会改变其数值口径，故叠层必须显式声明。
	layers := int32(1)
	if lr, ok := p["layers_random"].([]any); ok && len(lr) == 2 {
		loF, _ := lr[0].(float64)
		hiF, _ := lr[1].(float64)
		layers = int32(loF) + int32(rand.Intn(int(hiF)-int(loF)+1))
	}
	stackOnRecast := effBool(p, "stack_on_recast")
	maxLayers, hasMaxLayers := effInt(p, "max_layers")
	// 属性值：value_formula / value / value_by_grade
	attrValue := int64(0)
	if expr, ok := effString(p, "value_formula"); ok {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		attrValue = v
	} else if v, ok := effFloat(p, "value"); ok {
		attrValue = int64(v)
	} else if arr, ok := p["value_by_grade"].([]any); ok && len(arr) > 0 {
		// value_by_grade（风怒 141070 等按技能等级给单层增量的 buff）：数组下标 =
		// 技能等级-1。触发技的 env.SkillID 是持有者已学的最高等级被动 id
		// （collectPlayerTriggers 按组取最高级），gradeFromID 即等级尾位；越界
		// 按首/末元素钳制（低等级学 1 级、满级 4 级）。
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if f, ok := arr[idx].(float64); ok {
			attrValue = int64(f)
		}
	}
	// 吸收 cap（苦行）：shared 池登记
	var poolFormula string
	if expr, ok := effString(p, "absorb_cap_formula"); ok {
		poolFormula = expr
	}
	traits := []string{}
	if tr, ok := p["traits"].([]any); ok {
		for _, x := range tr {
			if s, ok := x.(string); ok {
				traits = append(traits, s)
			}
		}
	}
	if v, ok := effFloat(p, "vulnerable"); ok && v > 0 {
		traits = append(traits, "vulnerable_pct")
	}
	for _, target := range targets {
		// 本次层数：stack_on_recast 时按已有状态 +1（max_layers 封顶，无则不限）；
		// 其余 buff 维持单次声明层数（旧口径不变）。
		curLayers := layers
		if stackOnRecast {
			if cur := e.ctx.FindState(target, key); cur != nil && cur.Layers > 0 {
				curLayers = cur.Layers + 1
				if hasMaxLayers && maxLayers > 0 && curLayers > maxLayers {
					curLayers = maxLayers
				}
			}
		}
		attrs := map[string]int32{}
		// attr（字符串或数组——灵公显圣 5 属性同值）
		switch av := p["attr"].(type) {
		case string:
			attrs[av] = int32(attrValue * int64(curLayers))
		case []any:
			for _, x := range av {
				if s, ok := x.(string); ok {
					attrs[s] = int32(attrValue * int64(curLayers))
				}
			}
		}
		// 破甲型：无 value 按 iAttack*5%×层数（_why 权威口径）
		if _, hasValue := effFloat(p, "value"); !hasValue {
			if attr, ok := effString(p, "attr"); ok && attr == "iAttack" {
				if atk, ok2 := e.ctx.AttrOf(target, "iAttack"); ok2 {
					attrs[attr] = int32(math.Round(float64(atk) * 0.05 * float64(curLayers)))
				}
			}
		}
		// hp_max_percent（热血沸腾/一夫当关/宿敌）：上限提升量 + 可选施放即回血
		if pctv, ok := effFloat(p, "hp_max_percent"); ok && pctv > 0 {
			_, maxHP, ok2 := e.ctx.HPInfoOf(target)
			if !ok2 || maxHP <= 0 {
				return fmt.Errorf("hp_max_percent 无血量上限")
			}
			add := int64(maxHP) * int64(pctv) / 100
			attrs["iHpMax"] = int32(add)
			if effBool(p, "heal_on_apply") {
				e.emitHeal(target, add, true) // 一夫当关：加上限同时加当前血
			}
		}
		e.applyState(target, key, turns, negative, traits, attrs, p)
		// 层数记录（祭剑 layers_random / 风怒 stack_on_recast / 破甲）
		if st := e.ctx.FindState(target, key); st != nil {
			st.Layers = curLayers
		}
		// 15 属性行
		for k, v := range attrs {
			e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: k, Value: v})
		}
		// hot（heal_from_value：雨泽咒/露华引/泥偶术/镜天）。镜天 buff 声明
		// 无 formula 键——组级 Formulas[0] 就是回血公式（desc「持续回复#f0
		// 气血」，#f1 是 restore_mp 的 /4 口径，走独立 restore_mp 效果）；
		// 求值冻结进 Scope["__base"]，tick 优先消费。
		if effBool(p, "heal_from_value") {
			expr, _ := effString(p, "formula")
			if expr == "" {
				if data, err := LoadSkillData(); err == nil {
					// 公式表优先 by_id[skill] per-level 权威表（desc 公式随级变化：
					// 镜天 1420701 +340 … 1420704 +3273）——组级 Formulas 是满级
					// 口径，会污染低级（与 cast_skill 公式解析同口径，2026-12-02
					// 镜天说明/生效一致性校正）
					if s := data.ByID[e.env.SkillID]; s != nil && len(s.Formulas) > 0 {
						expr = s.Formulas[0]
					} else if gd := data.GroupOf(e.env.SkillID); gd != nil && len(gd.Formulas) > 0 {
						expr = gd.Formulas[0]
					}
				}
			}
			scope := copyScope(e.env.Scope)
			if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
				scope["__base"] = uint64(v)
			}
			// 持续回蓝与持续回血共用同一条 Linger：AddLinger 对同 Target+Key
			// 原地替换——各登一条会互相覆盖（镜天"只回蓝不回血"即此因）。
			// restore_mp_from_value 时把 MP 公式放进 MPFormula，tick 同帧发 hp+mp 两行。
			mexpr := ""
			if effBool(p, "restore_mp_from_value") {
				mexpr, _ = effString(p, "mp_formula")
				if mexpr == "" {
					if data, err := LoadSkillData(); err == nil {
						if s := data.ByID[e.env.SkillID]; s != nil && len(s.Formulas) > 1 {
							mexpr = s.Formulas[1]
						} else if gd := data.GroupOf(e.env.SkillID); gd != nil && len(gd.Formulas) > 1 {
							mexpr = gd.Formulas[1]
						}
					}
				}
			}
			e.ctx.AddLinger(LingerTick{Target: target, Key: key, Formula: expr,
				Rounds: turns, Scope: scope, Heal: true, MPFormula: mexpr})
			if effBool(p, "instant") && expr != "" {
				if v, err := evalSkillExpr(expr, e.env.Scope); err == nil && v > 0 {
					e.emitHeal(target, int64(v), false)
				}
			}
		}
		// 苦行 shared cap 池
		if poolFormula != "" {
			v, err := evalSkillExpr(poolFormula, e.env.Scope)
			if err != nil {
				return fmt.Errorf("absorb_cap_formula 求值失败: %w", err)
			}
			pool := e.ctx.ShieldPool(key)
			if pool == nil {
				pool = &shieldPool{Key: key, Members: map[int32]bool{}, ReduceOnly: true}
				e.ctx.SetShieldPool(pool)
			}
			pool.Members[target] = true
			pool.Amount += int64(v)
		}
		// 定时 buff 统一登记到期 linger（heal_from_value 路径上面已自带）：
		// 旧实现普通 buff（雪衣 隐身 / 固脉 / 金仙阵等 attr、纯状态类）只
		// applyState 不登记 linger——tickLingers 永远扫不到，状态**永不到期**
		//（隐身/封印 turns=2 实际永久，2026-12-02 录像取证修复）。turns=0
		// 仍视为永久不登记；到期标记清理走 RecomputeFlags（状态表权威）。
		if turns > 0 && !effBool(p, "heal_from_value") {
			e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns})
		}
		// on_death 携带（尸爆/玄火针）：登记时冻结施法者属性快照到 __scope，
		// 死亡触发时公式按施法者属性求值（尸爆伤害来自施法者而非尸体）
		if _, hasOD := p["on_death"]; hasOD && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
	}
	return nil
}

// applyControl control 效果（§参数：state/turns/hit_chance/cond/target）：
// 50 行 + FlagNoAct + 到期 Linger；immune_control 状态免疫。
func (e *engine) applyControl(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("control 缺 state")
	}
	turns, ok := effInt(p, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("control 缺 turns 或非正数")
	}
	targets := e.targetsOf(def)
	for _, target := range targets {
		if !e.condPass(target, p["cond"]) {
			continue
		}
		if !e.hitChanceFor(target, p) {
			continue
		}
		// 免控（众妙之门 trait immune_control）
		if e.hasTrait(target, "immune_control") {
			continue
		}
		// 控制恒带 cannot_act（无法行动）+ 配置 traits（冰封术/凌梦/六棱均声明
		// untargetable——desc「无法行动，但是也不会被攻击到」，2026-12-02 修复
		// 硬编码丢失配置口径）。
		traits := []string{"cannot_act"}
		if tr, ok := p["traits"].([]any); ok {
			for _, x := range tr {
				if s, ok2 := x.(string); ok2 && s != "cannot_act" {
					traits = append(traits, s)
				}
			}
		}
		e.applyState(target, key, turns, true, traits, nil, p)
		e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns, Flag: FlagNoAct})
	}
	return nil
}

// applyTaunt 嘲讽/仇恨（睥睨天下/一夫当关/一线斩/十字斩/挑衅）：
// 状态 + FlagTaunted + tauntBy 强制目标改向（enemyTurn 消费）。
func (e *engine) applyTaunt(def Effect) error {
	turns, ok := effInt(def.Params, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("taunt 缺 turns 或非正数")
	}
	targets := e.targetsOf(def)
	for _, target := range targets {
		e.applyState(target, "嘲讽", turns, true, nil, nil, def.Params)
		e.ctx.SetTaunt(e.env.Caster, target)
		e.ctx.SetFlag(target, FlagTaunted)
		e.ctx.AddLinger(LingerTick{Target: target, Key: "嘲讽", Rounds: turns, Flag: FlagTaunted})
	}
	return nil
}

// applyPurge purge 效果（§参数：count/only_trait/target）：
// 清负面状态；only_trait=cannot_act 只清控制（冰释不误伤毒箭类 dot）。
func (e *engine) applyPurge(def Effect) error {
	p := def.Params
	count := int32(-1)
	if v, ok := effInt(p, "count"); ok {
		count = v
	}
	onlyTrait, _ := effString(p, "only_trait")
	for _, target := range e.targetsOf(def) {
		removed := int32(0)
		for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
			if count >= 0 && removed >= count {
				break
			}
			if !s.Negative {
				continue
			}
			if onlyTrait != "" && !s.hasTrait(onlyTrait) {
				continue
			}
			if e.removeStateRows(target, s.Key) {
				removed++
			}
		}
	}
	return nil
}

// applyDispel dispel 效果（§参数：states/count）：
// states 具名精确解（清虚 9 状态）；count=-1 吞全部正面状态（引毒术/春冰咒）。
func (e *engine) applyDispel(def Effect) error {
	p := def.Params
	named, hasNamed := p["states"].([]any)
	count := int32(0)
	if v, ok := effInt(p, "count"); ok {
		count = v
	}
	for _, target := range e.targetsOf(def) {
		if hasNamed {
			for _, x := range named {
				if s, ok := x.(string); ok {
					e.removeStateRows(target, s)
				}
			}
			continue
		}
		if count < 0 { // 吞正面
			removed := int32(0)
			for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
				if s.Negative {
					continue
				}
				if e.removeStateRows(target, s.Key) {
					removed++
				}
			}
		}
	}
	return nil
}

// applySpend spend 效果（§参数：resource/amount/once/spend_all）：
// 资源消耗；amount<=100 视为硬门槛（不足拒绝——尸爆 2 骷髅/圣巫 2 灵魂/
// 清源咒 1 灵魂的官方置灰口径），>=900 视为"全部消耗"（万虫蛊/回魂咒）。
func (e *engine) applySpend(def Effect) error {
	p := def.Params
	res, ok := effString(p, "resource")
	if !ok {
		return fmt.Errorf("spend 缺 resource")
	}
	amount, hasAmount := effInt(p, "amount")
	if effBool(p, "spend_all") {
		e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
		return nil
	}
	if !hasAmount {
		return fmt.Errorf("spend 缺 amount")
	}
	if amount <= 100 {
		if e.ctx.ResourceOf(e.env.Caster, res) < amount {
			return fmt.Errorf("资源 %s 不足（需 %d 实有 %d）", res, amount, e.ctx.ResourceOf(e.env.Caster, res))
		}
		e.ctx.SpendResource(e.env.Caster, res, amount)
		return nil
	}
	// spend-all 形态（amount=999）
	e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
	return nil
}

// applyRestoreMP restore_mp 效果（§参数：formula）：公式回蓝。
func (e *engine) applyRestoreMP(def Effect) error {
	expr, ok := effString(def.Params, "formula")
	if !ok {
		return fmt.Errorf("restore_mp 缺 formula")
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return err
	}
	for _, target := range e.targetsOf(def) {
		e.emitMP(target, v)
	}
	return nil
}

// applyRevive revive 效果（§参数：formula）：复活死亡己方玩家单位：
// 51,die 清死亡 + 公式回血 + 血条（基线 send_results 口径）。
func (e *engine) applyRevive(def Effect) error {
	expr, ok := effString(def.Params, "formula")
	if !ok {
		return fmt.Errorf("revive 缺 formula")
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return err
	}
	for _, target := range e.targetsOf(def) {
		hp, _, ok := e.ctx.HPInfoOf(target)
		if !ok || hp > 0 {
			continue // 只对尸体生效（泥偶术 _why：只复活玩家）
		}
		e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: "die", Clear: true})
		e.emitHeal(target, v, true)
	}
	return nil
}

// applyShield shield 效果（§参数：state/absorb_formula|formula/turns/shared/
// physical_only/on_break_rain）：吸收池 + 状态（到期 Linger 清池）。
func (e *engine) applyShield(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("shield 缺 state")
	}
	turns, _ := effInt(p, "turns")
	expr, ok := effString(p, "absorb_formula")
	if !ok {
		expr, ok = effString(p, "formula")
	}
	if !ok {
		return fmt.Errorf("shield 缺 absorb_formula/formula")
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return err
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	pool := &shieldPool{
		Key:          key,
		Members:      map[int32]bool{},
		Amount:       int64(v),
		PhysicalOnly: effBool(p, "physical_only"),
		OnBreakRain:  effBool(p, "on_break_rain"),
		formula:      expr,
		scope:        copyScope(e.env.Scope),
	}
	e.ctx.SetShieldPool(pool)
	for i, target := range targets {
		pool.Members[target] = true
		// shared 共享罩子只给中心（首个目标）挂状态发 50 行——每个成员都
		// 挂的话客户端按各自 effect_list 画多个重叠罩子（基线 effects.py
		// "★ 共享罩子只画一个"，members 仍记全部——盾破雨泽咒要用）。
		if effBool(p, "shared") && i > 0 {
			continue
		}
		e.applyState(target, key, turns, false, nil, nil, p)
	}
	return nil
}

// applyGain gain 效果（§参数：resource/amount/amount_from_value/gain_rage_full）：
// 资源获取（rage/soul/skull）。
func (e *engine) applyGain(def Effect) error {
	p := def.Params
	res, ok := effString(p, "resource")
	if !ok {
		return fmt.Errorf("gain 缺 resource")
	}
	if effBool(p, "gain_rage_full") {
		e.ctx.AddResource(e.env.Caster, res, e.ctx.ResourceCap(e.env.Caster, res))
		return nil
	}
	if effBool(p, "amount_from_value") {
		e.ctx.AddResource(e.env.Caster, res, int32(e.env.LastValue))
		return nil
	}
	amount, ok := effInt(p, "amount")
	if !ok {
		return fmt.Errorf("gain 缺 amount/amount_from_value/gain_rage_full")
	}
	e.ctx.AddResource(e.env.Caster, res, amount)
	return nil
}

// applyInterrupt interrupt 效果（玄之又玄/惊神式基线口径，skill_engine/
// effects.py interrupt）：移除目标身上 break_on=interrupt 的状态（蓄力，
// 正在蓄的力白费）+ add>0 时目标全部已登记 CD +add（desc「所有主动法术
// 冷却回合数+2」）。原 M5 草案把 add>0 当作"蓄力延时"是错的——蓄力延时
// 是招差术（14206）的独立状态语义，不在 interrupt 效果内。
func (e *engine) applyInterrupt(def Effect) error {
	add, _ := effInt(def.Params, "add")
	targets := e.targetsOf(def)
	for _, target := range targets {
		if s := e.ctx.FindState(target, "蓄力"); s != nil {
			e.removeStateRows(target, s.Key)
		}
		if add > 0 {
			e.ctx.AddCDAll(target, add)
		}
	}
	return nil
}

// applyCDUp cd_up 效果（§参数：add/scope/all）：
// scope=caster/target 的全部已登记技能 CD 增减（玄之又玄 +2 / 众妙之门 -999
// 重置 / 太上回阳 施法者全技能 +1）。
func (e *engine) applyCDUp(def Effect) error {
	p := def.Params
	add, ok := effInt(p, "add")
	if !ok {
		return fmt.Errorf("cd_up 缺 add")
	}
	// 单技能口径（落星：desc「施放后后羿射日的技能冷却回合-1」）：skill 键
	// 存在 → 对目标该技能 CD 增减（负数缩短，下限 0），不动全表。
	if skill, ok := effString(p, "skill"); ok && skill != "" {
		ids := []int32{e.env.Caster}
		if sc, _ := effString(p, "scope"); sc == "target" {
			ids = e.targetsOf(def)
		}
		for _, fid := range ids {
			// 6 位 = 组前缀（落星 143070 cd_up.skill="143080" 对后羿射日各等级）：
			// CD 表键是 7 位技能 id，精确 SetCD 永远不命中（旧实现 100% 失效）。
			if len(skill) == 6 {
				e.ctx.AdjustCDByGroup(fid, skill, int32(add))
				continue
			}
			cur, _ := e.ctx.CDLeft(fid, skill)
			next := cur + int32(add)
			if next < 0 {
				next = 0
			}
			e.ctx.SetCD(fid, skill, next)
		}
		return nil
	}
	scope, _ := effString(p, "scope")
	ids := []int32{e.env.Caster}
	if scope == "target" {
		ids = e.targetsOf(def)
	}
	for _, fid := range ids {
		e.ctx.AddCDAll(fid, add)
	}
	return nil
}

// applyRefresh refresh 效果（§参数：states/turns/layers_up）：
// 重置指定状态回合数（清源咒刷新雨泽咒/露华引为满回合）；layers_up 供
// 挽歌（三层 dot 层数 +1）。
func (e *engine) applyRefresh(def Effect) error {
	p := def.Params
	states, _ := p["states"].([]any)
	turns, hasTurns := effInt(p, "turns")
	layersUp, _ := effInt(p, "layers_up")
	for _, target := range e.targetsOf(def) {
		for _, x := range states {
			key, ok := x.(string)
			if !ok {
				continue
			}
			if s := e.ctx.FindState(target, key); s != nil {
				if hasTurns && turns > 0 {
					s.Turns = turns
					if wire, ok := statusWireKey(key); ok {
						bt := turns
						// 同一动作组内已挂过该状态（挽歌 141080：dot(风魂) 段先发
						// 50 行，紧随其后的 refresh(风魂) 再发一条）时**合并**为
						// 一次挂状态、只更新 Bout——否则 composer 的 W5「同组重复
						// 挂同一状态会重置 bout、状态清不掉」直接拒整条计划，
						// 挽歌释放组（含 13 与 51,xuli）全部丢失。
						merged := false
						for i := range e.g.Addons {
							a := &e.g.Addons[i]
							if a.Target == target && a.Key == wire && !a.Clear {
								a.Bout = &bt
								merged = true
								break
							}
						}
						if !merged {
							e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
						}
					}
				}
				if layersUp > 0 {
					maxLayers, hasMaxLayers := effInt(p, "max_layers")
					var newLayers int32
					for i := range e.ctx.Lingers {
						lt := &e.ctx.Lingers[i]
						if lt.Target == target && lt.Key == key {
							lt.Layers += layersUp
							if hasMaxLayers && maxLayers > 0 && lt.Layers > maxLayers {
								lt.Layers = maxLayers
							}
							newLayers = lt.Layers
						}
					}
					// 52 状态属性行：客户端 desc_ex 的「风寒叠加层数：%s」靠它显示；
					// 不发的话服务端层数涨了、客户端层数永远停在 1（真机反馈
					// "挽歌不叠加风寒/星落层数"）。合并进已挂的 50 行（builder 的
					// Addon 在 Params 非空时自动跟一条 52），避免同组重复 50 触发 W5。
					if newLayers > 0 {
						if wire, ok := statusWireKey(key); ok {
							params := []int32{newLayers}
							merged := false
							for i := range e.g.Addons {
								a := &e.g.Addons[i]
								if a.Target == target && a.Key == wire && !a.Clear {
									a.Params = params
									merged = true
									break
								}
							}
							if !merged {
								e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Params: params})
							}
							if st := e.ctx.FindState(target, key); st != nil {
								st.Layers = newLayers
							}
						}
					}
				}
			}
		}
	}
	return nil
}

// applyDelayCharge 蓄力延时（招差术 142060：desc「使目标的施法蓄力延时+1」）：
// 给目标累加 ChargeDelay；目标正在蓄力时，releasePendingCharges 会跳过释放并
// 把计划保留到下一回合末（客户端保持 xuli 蓄力动画）。同时挂「迟缓」状态
// （客户端 chihuan，info_fight_status 的 desc 原文即"此目标施法蓄力延时+1"），
// 让玩家在状态栏看到延时生效。
func (e *engine) applyDelayCharge(def Effect) error {
	p := def.Params
	add, _ := effInt(p, "add")
	if add <= 0 {
		add = 1
	}
	state, _ := effString(p, "state")
	turns, _ := effInt(p, "turns")
	if turns <= 0 {
		turns = 1
	}
	if !e.hitChance(p) {
		return nil
	}
	for _, target := range e.targetsOf(def) {
		e.ctx.AddChargeDelay(target, add)
		if state != "" {
			e.applyState(target, state, turns, true, nil, nil, p)
			e.ctx.AddLinger(LingerTick{Target: target, Key: state, Rounds: turns})
		}
	}
	return nil
}

// applyReveal reveal 效果：移除敌方目标的 untargetable 状态（昭明散显形）。
func (e *engine) applyReveal(def Effect) error {
	for _, target := range e.targetsOf(def) {
		for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
			if s.hasTrait("untargetable") {
				e.removeStateRows(target, s.Key)
			}
		}
	}
	return nil
}

// applyCopyState copy_state 效果（传染）：把源目标身上的指定 dot 复制给
// 范围内其它目标并刷新回合（源 = 点选目标）。
func (e *engine) applyCopyState(def Effect) error {
	key, ok := effString(def.Params, "state")
	if !ok {
		return fmt.Errorf("copy_state 缺 state")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	src := targets[0]
	for _, t := range targets {
		if t == src {
			continue
		}
		for i := range e.ctx.Lingers {
			lt := e.ctx.Lingers[i]
			if lt.Target == src && lt.Key == key {
				e.applyDotState(t, key, lt.Rounds, lt.Formula, lt.Scope["__base"], def.Params)
				break
			}
		}
	}
	return nil
}

// condStatePass cond_state 闸：声明为空/缺省 → 通过；否则目标带任一状态才通过。
func (e *engine) condStatePass(target int32, v any) bool {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return true
	}
	for _, x := range arr {
		if s, ok := x.(string); ok && e.ctx.HasState(target, s) {
			return true
		}
	}
	return false
}

// applyCastSkill cast_skill 效果（道生一 161080：desc「施放5级碎镜同时进入
// 隐身状态」——嵌套调用另一技能组的效果流）。skill 指向具体等级 id（如
// 1610405=碎镜 5 级），公式按 by_id[skill].Formulas 逐级解析；Depth 限 2
// 防 A→B→A 环。子流的 LastValue/DealtTotal 回写主流（后续效果可消费）。
func (e *engine) applyCastSkill(def Effect) error {
	sid, ok := effString(def.Params, "skill")
	if !ok || sid == "" {
		return fmt.Errorf("cast_skill 缺 skill")
	}
	if e.env.Depth >= 2 {
		return fmt.Errorf("cast_skill 嵌套过深（技能 %s → %s）", e.env.SkillID, sid)
	}
	data, err := LoadSkillData()
	if err != nil {
		return fmt.Errorf("cast_skill 读技能表: %w", err)
	}
	gd := data.GroupOf(sid)
	if gd == nil {
		return fmt.Errorf("cast_skill 目标技能组 %s 不存在", sid)
	}
	defs := data.EffectDefsOf(sid)
	if len(defs) == 0 {
		return fmt.Errorf("cast_skill 目标技能组 %s 无效果声明", sid)
	}
	resolved, err := resolveEffectFormulas(defs, gd.Formulas)
	if err != nil {
		return fmt.Errorf("cast_skill %s 公式解析: %w", sid, err)
	}
	// 公式表优先用 by_id[skill] 的 per-level 表（cast_skill 指向具体等级 id，
	// 如 1610405=碎镜 5 级——组级 Formulas 是满级口径，会污染低级）
	if s := data.ByID[sid]; s != nil && len(s.Formulas) > 0 {
		if r2, err2 := resolveEffectFormulas(defs, s.Formulas); err2 == nil {
			resolved = r2
		}
	}
	sub := &engine{ctx: e.ctx, g: e.g, env: &EffectEnv{
		Caster: e.env.Caster, SkillID: sid, Scope: e.env.Scope,
		CmdForce: e.env.CmdForce, CmdOrder: e.env.CmdOrder,
		GroupSpec: parseTargetSpec(gd.Target), Depth: e.env.Depth + 1,
		LastValue: e.env.LastValue, DealtTotal: e.env.DealtTotal,
	}}
	for _, subDef := range resolved {
		if err := sub.applyOne(subDef); err != nil {
			return fmt.Errorf("cast_skill %s 效果 %q: %w", sid, subDef.Type, err)
		}
	}
	e.env.LastValue = sub.env.LastValue
	e.env.DealtTotal = sub.env.DealtTotal
	return nil
}

// applyDrain drain 效果（§参数：formula/bonus/all_mp/mp_ratio）：
// 吸血+吸蓝转化自身（逆境/黑云压境吞全蓝；逝血吸血+半额吸蓝）。
func (e *engine) applyDrain(def Effect) error {
	p := def.Params
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	for _, target := range targets {
		if effBool(p, "all_mp") {
			// 吞全蓝（逆境）
			mp, _, ok := e.ctx.MPInfoOf(target)
			if ok && mp > 0 {
				e.emitMP(target, -int64(mp))
			}
			continue
		}
		expr, ok := effString(p, "formula")
		if !ok {
			return fmt.Errorf("drain 缺 formula/all_mp")
		}
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		// bonus（逝血：自身血<30%）：基线 stub_login.py:3200 _ratio=2 只放大
		// 转化（heal=_drain*_ratio、吸蓝=_md*_ratio），伤害 dmg 本身不加倍。
		dealt := e.emitDamage(target, v, false)
		// 转化自身（逝血：气血全额；法力半额——基线 _md=dmg//2 固定口径，
		// 数据无 mp_ratio 键时默认 0.5）
		if dealt > 0 {
			mult := 1.0
			if _, triggered := e.bonusMult(target, p["bonus"], false, dealt); triggered {
				mult = 2
			}
			e.emitHeal(e.env.Caster, int64(math.Round(float64(dealt)*mult)), true)
			mpRatio := 0.5
			if r, ok := effFloat(p, "mp_ratio"); ok {
				mpRatio = r
			}
			e.emitMP(e.env.Caster, int64(math.Round(float64(dealt)*mult*mpRatio)))
		}
	}
	return nil
}

// ---------- 被动钩子 ----------

// holderScope 按持有者属性构造公式 scope（受击方公式口径——镇魂等被动公式
// 基线用防守者的 iQianghuo 求值，不能拿攻击者的 env.Scope）。
func (e *engine) holderScope(holder int32, expr string) map[string]uint64 {
	scope := make(map[string]uint64)
	for _, m := range kVarRe.FindAllStringSubmatch(expr, -1) {
		name := m[1]
		if v, ok := e.ctx.AttrOf(holder, name); ok {
			scope[name] = uint64(v)
		}
	}
	return scope
}

// passiveOnDamage 伤害事件被动钩子（咽喉⑦）：攻击侧（浴血/竭泽/刚毅）
// 与受击侧（蓄势/识破/镇魂）。不屈在 emitDamage 内处理。
func (e *engine) passiveOnDamage(attacker, target int32, dmg int32, physical bool) {
	if e.hasPassive(target, "113040") { // 蓄势（承伤方）：受伤转激怒值
		e.ctx.AddResource(target, "rage", dmg)
	}
	if e.hasPassive(attacker, "111060") { // 竭泽：20% 使目标主动回血降低
		if rand.Intn(100) < 20 {
			level := e.passiveLevel(attacker, "111060")
			down := int32(10 + (level-1)*5) // 10/15/20/25/30
			if down > 25 {
				down = 25
			}
			p := map[string]any{"reduce": float64(down), "turns": float64(3)}
			e.applyState(target, "竭泽", 3, true, nil, nil, p)
			if wire, ok := statusWireKey("竭泽"); ok {
				bt := int32(3)
				e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
			}
		}
	}
	if e.hasPassive(attacker, "111090") { // 浴血：目标血 <30% 几率追加一次攻击
		hp, maxHP, ok := e.ctx.HPInfoOf(target)
		if ok && maxHP > 0 && hp > 0 && hp*100 < maxHP*30 {
			level := e.passiveLevel(attacker, "111090")
			chance := 33 + (level-1)*5 // 33/38/43
			if chance > 43 {
				chance = 43
			}
			if rand.Intn(100) < int(chance) {
				e.emitDamage(target, int64(dmg), physical) // 追加一次等额攻击
			}
		}
	}
	if e.hasPassive(attacker, "113110") { // 刚毅：反馈 30% 伤害（几率 40/45/50 逐级）
		level := e.passiveLevel(attacker, "113110")
		chance := 40 + (level-1)*5 // 40/45/50
		if chance > 50 {
			chance = 50
		}
		if rand.Intn(100) < int(chance) {
			e.emitDamage(attacker, int64(dmg)*30/100, physical)
		}
	}
	// 受击侧
	if physical && e.hasPassive(target, "112070") { // 识破：受物理攻击几率使攻击者破胆
		level := e.passiveLevel(target, "112070")
		chance := 30 + (level-1)*5 // 30/35/40
		if chance > 40 {
			chance = 40
		}
		if rand.Intn(100) < int(chance) {
			p := map[string]any{"state": "破胆", "turns": float64(3), "attr": "iAttack", "value": float64(-754)}
			e.applyState(attacker, "破胆", 3, true, nil, map[string]int32{"iAttack": -754}, p)
			if wire, ok := statusWireKey("破胆"); ok {
				bt := int32(3)
				e.g.Addons = append(e.g.Addons, AddonRow{Target: attacker, Key: wire, Bout: &bt})
			}
			e.g.Percents = append(e.g.Percents, PercentRow{Target: attacker, Prop: "iAttack", Value: -754})
		}
	}
	if e.hasPassive(target, "113060") { // 镇魂：受被嘲讽对象攻击时回血（公式按防守者属性求值——基线用镇魂持有者的 iQianghuo，不能用攻击者 env.Scope）
		if by, ok := e.ctx.TauntBy(attacker); ok && by == target {
			if sid := e.passiveSkill(target, "113060"); sid != "" {
				if data, err := LoadSkillData(); err == nil {
					if info := data.ByID[sid]; info != nil && info.Formula != nil {
						if v, err := evalSkillExpr(*info.Formula, e.holderScope(target, *info.Formula)); err == nil && v > 0 {
							e.emitHeal(target, int64(v), true)
						}
					}
				}
			}
		}
	}
	// 触发框架（#59）：伤害事件的 trigger 声明——攻击侧 hit（一刀两断/
	// 炎火之心/碧磷/暗渡/灭灵），受击侧 attacked（反震/化灵/复仇）。
	// 灵兽被动技的 data-driven 出口，与上面硬编码玩家被动并存。
	// NoTrigger 抑制：触发效果体（含 reflect/嵌套 cast_skill）产生的伤害
	// 不再触发 hit/attacked——防自触发递归与倍伤（实测无闸时一刀两断×3）。
	if !e.env.NoTrigger {
		e.fireTriggers(TriggerHit, attacker, TriggerMeta{Other: target, Dmg: dmg, Physical: physical, Skill: e.env.SkillID})
		e.fireTriggers(TriggerAttacked, target, TriggerMeta{Other: attacker, Dmg: dmg, Physical: physical, Skill: e.env.SkillID})
	}
}

// hasPassive 单位是否已学某被动组（组 id 6 位前缀）。
func (e *engine) hasPassive(fid int32, group string) bool {
	for _, sid := range e.ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			return true
		}
	}
	return false
}

// passiveLevel 该被动组的最高等级（末两位）。
func (e *engine) passiveLevel(fid int32, group string) int32 {
	lv := int32(1)
	for _, sid := range e.ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			if g := gradeFromID(sid); g > 0 && int32(g) > lv {
				lv = int32(g)
			}
		}
	}
	return lv
}

// passiveSkill 该被动组的最高级技能 id。
func (e *engine) passiveSkill(fid int32, group string) string {
	best := ""
	bestLv := int32(0)
	for _, sid := range e.ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			if g := gradeFromID(sid); g > 0 && int32(g) > bestLv {
				bestLv = int32(g)
				best = sid
			}
		}
	}
	return best
}

// hasTrait 单位状态中是否带某原语标签。
func (e *engine) hasTrait(fid int32, trait string) bool {
	for _, s := range e.ctx.StatesOf(fid) {
		if s.hasTrait(trait) {
			return true
		}
	}
	return false
}

// countStates 统计正面/负面状态数（per_positive 用）。
func (e *engine) countStates(fid int32, negative bool) int {
	n := 0
	for _, s := range e.ctx.StatesOf(fid) {
		if s.Negative == negative {
			n++
		}
	}
	return n
}

// groupHPDelta 组内已累计的血量变化（多效果同目标按累计后血量算血条）。
func (e *engine) groupHPDelta(target int32) int32 {
	sum := int32(0)
	for _, r := range e.g.Rows {
		if r.Kind == "hp" && r.Target == target {
			sum += r.Value
		}
	}
	return sum
}

// hpPercentAfter 血量变化后的 15 iHpPercent 行值（组内累计口径：本组先前行 +
// 本次 delta；0 下限 / maxHP 上限钳制，int64 防回绕）。
func (e *engine) hpPercentAfter(target int32, delta int32) (int32, bool) {
	hp, maxHP, ok := e.ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return 0, false
	}
	remain := int64(hp) + int64(e.groupHPDelta(target)) + int64(delta)
	if remain < 0 {
		remain = 0
	}
	if remain > int64(maxHP) {
		remain = int64(maxHP)
	}
	return int32(remain * 100 / int64(maxHP)), true
}

// targetOfCaster 施法者自身的受击目标位（连击追加段以施法者当前目标为准——
// 简化口径：追加段打 primary 点选目标）。
func targetOfCaster(ctx *TurnCtx, caster int32) int32 {
	return 0 // 占位：由 consumeLianji 的调用上下文传入（见 applyDamage 内联分支）
}

// recomputeStateLayers 状态层数归零时移除状态（连击消耗完毕）。
func (e *engine) recomputeStateLayers(fid int32, key string, s *activeState) {
	if s.Layers <= 0 {
		e.removeStateRows(fid, key)
	}
}

// stateParamFloat / stateParamBool 从状态 params 取值（JSON 解出 float64/bool）。
func stateParamFloat(p map[string]any, key string) (float64, bool) {
	if p == nil {
		return 0, false
	}
	v, ok := p[key]
	if !ok {
		return 0, false
	}
	f, ok := v.(float64)
	return f, ok
}

func stateParamBool(p map[string]any, key string) bool {
	if p == nil {
		return false
	}
	v, ok := p[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

// target0 目标列表首元素（span by=target_mp 用）。
func target0(ids []int32) int32 {
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// effectsFromJSON 把 effect_defs 的 JSON 原始形态解码成 []Effect（加载层用）。
// 兼容两种嵌套效果形态：历史数据**平铺**（{"type":"buff","state":...}），
// 新数据可能是 {"type":"buff","params":{...}} 包裹（141070 风怒）。包裹形态
// 不展开会让 applyBuffDebuff 取 p["state"] 落空（"缺 state"），风怒等触发效果
// 全部结算失败。
func effectsFromJSON(raw []any) []Effect {
	out := make([]Effect, 0, len(raw))
	for _, x := range raw {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["type"].(string)
		if inner, ok2 := m["params"].(map[string]any); ok2 {
			out = append(out, Effect{Type: t, Params: inner})
			continue
		}
		delete(m, "type")
		out = append(out, Effect{Type: t, Params: m})
	}
	return out
}

// copyScope 公式变量快照（防外部 map 后续变更污染跳伤求值口径）。
func copyScope(scope map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(scope))
	for k, v := range scope {
		out[k] = v
	}
	return out
}

// jsonToAny 兼容旧调用点（参数透传）。
func jsonToAny(v any) any { return v }

// ---------- 触发事件原语（#60，设计 §6.2） ----------

// pctParam 百分比参数：数值或公式（持有者 scope）双形态。
func (e *engine) pctParam(p map[string]any, key string) (int64, error) {
	if f, ok := effFloat(p, key); ok {
		return int64(f), nil
	}
	expr, ok := effString(p, key)
	if !ok {
		return 100, nil // 缺省 100%（desc 未给百分比的兜底，注记声明）
	}
	return e.evalFormula(expr)
}

// applyReflect 反震（受击反弹）：把当次伤害的 pct% 以物理伤害打回攻击者。
// 触发环境带 NoTrigger，反弹伤害不再触发 hit/attacked（防互弹死循环）。
func (e *engine) applyReflect(def Effect) error {
	if e.env.TriggerOther == 0 || e.env.TriggerDmg <= 0 {
		return nil // 非伤害事件上下文，静默跳过
	}
	pct, err := e.pctParam(def.Params, "pct")
	if err != nil {
		return err
	}
	dmg := int64(e.env.TriggerDmg) * pct / 100
	if dmg <= 0 {
		return nil
	}
	e.emitDamage(e.env.TriggerOther, dmg, true) // 反震为物理伤害（基线 skill_effects 同口径）
	return nil
}

// applyHealPctOfDamage 暗渡（命中回主人血）：主人恢复当次伤害 pct% 的气血。
// 缺省目标 = 主人（desc 口径）；显式 target 优先。
func (e *engine) applyHealPctOfDamage(def Effect) error {
	if e.env.TriggerDmg <= 0 {
		return nil
	}
	pct, err := e.pctParam(def.Params, "pct")
	if err != nil {
		return err
	}
	heal := int64(e.env.TriggerDmg) * pct / 100
	if heal <= 0 {
		return nil
	}
	var targets []int32
	if mapOf(def.Params["target"]) != nil {
		targets = e.targetsOf(def)
	}
	if len(targets) == 0 {
		targets = []int32{e.masterOf(e.env.Caster)}
	}
	e.emitHeal(target0(targets), heal, true)
	return nil
}

// applyMPDrainPctOfDamage 灭灵（命中抽蓝）：目标额外损失当次伤害 pct% 的法力。
// 缺省目标 = 事件相对方（被打者）；显式 target 优先。
func (e *engine) applyMPDrainPctOfDamage(def Effect) error {
	if e.env.TriggerDmg <= 0 || e.env.TriggerOther == 0 {
		return nil
	}
	pct, err := e.pctParam(def.Params, "pct")
	if err != nil {
		return err
	}
	lost := int64(e.env.TriggerDmg) * pct / 100
	if lost <= 0 {
		return nil
	}
	var targets []int32
	if mapOf(def.Params["target"]) != nil {
		targets = e.targetsOf(def)
	}
	if len(targets) == 0 {
		targets = []int32{e.env.TriggerOther}
	}
	e.emitMP(target0(targets), -lost)
	return nil
}

// applySwapHP 灵魂隔断（主动技）：几率将施法者与目标的气血**比例**对换。
// 行为差值行（applyPlan 对所有单位类型都是 delta 语义），比例交换后各自
// 绝对血量 = 对方比例 × 自己上限（血量不等比，比例恒等）。
func (e *engine) applySwapHP(def Effect) error {
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	t := target0(targets)
	if t == e.env.Caster {
		return nil
	}
	// 几率（chance_formula 持有者 scope，灵魂隔断 0.5^(境界-5)*100）
	if cf, ok := effString(def.Params, "chance_formula"); ok {
		ch, err := evalSkillExpr(cf, e.env.Scope)
		if err != nil || ch <= 0 {
			return nil
		}
		if ch < 100 && rand.Intn(100) >= int(ch) {
			return nil
		}
	}
	chp, cmax, ok1 := e.ctx.HPInfoOf(e.env.Caster)
	thp, tmax, ok2 := e.ctx.HPInfoOf(t)
	if !ok1 || !ok2 || cmax <= 0 || tmax <= 0 {
		return nil
	}
	newC := int64(float64(cmax) * float64(thp) / float64(tmax))
	newT := int64(float64(tmax) * float64(chp) / float64(cmax))
	newC = clampInt64(newC, 0, int64(cmax))
	newT = clampInt64(newT, 0, int64(tmax))
	// 施法者行（比例对换后自己视角）
	if dC := int32(newC - int64(chp)); dC != 0 {
		pctC, _ := e.hpPercentAfter(e.env.Caster, dC)
		e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: dC, Kind: "hp", Hit: true})
		e.g.Percents = append(e.g.Percents, PercentRow{Target: e.env.Caster, Prop: "iHpPercent", Value: pctC})
	}
	if dT := int32(newT - int64(thp)); dT != 0 {
		pctT, _ := e.hpPercentAfter(t, dT)
		e.g.Rows = append(e.g.Rows, EffectRow{Target: t, Value: dT, Kind: "hp", Hit: true})
		e.g.Percents = append(e.g.Percents, PercentRow{Target: t, Prop: "iHpPercent", Value: pctT})
	}
	return nil
}

// clampInt64 区间钳制（swap 血量边界）。
func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
