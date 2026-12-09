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
//   revive/shield/gain/interrupt/cd_up/cd_set_group/refresh/reveal/copy_state/drain。

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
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
	// TriggerElement / TriggerKilled 通用触发条件上下文（648/649 灭灵「风属性
	// 法术攻击时」、654/655 追杀「法术技能杀死单位后」）：由 applyDamage 从
	// 数据 element 与实际血量填入，triggerPasses 的 cond=element:X / kill 消费。
	TriggerElement string
	TriggerKilled  bool
	// LastRepeat 本计划上一条 damage 效果的实际段数（连弩 repeat_from_state 等）。
	// 供后续 dot 段消费（见血封喉 desc「撕裂加深毒」——连击 N 段则毒箭叠 N 层）。
	LastRepeat int32
	// LastDamageTargets 本计划上一条 damage 效果的实际命中目标数（河洛 121070
	// 泣血 desc「回复目标的数量等于伤害的目标数量」——heal 段据此动态取 count）。
	LastDamageTargets int32
	// NextSkillDmgPct 冲盈（161030）驱动的本技能增伤百分比（15*层数；0=无）。
	// 由施法入口按施法者「冲盈」层数设置，applyDamage 在 base 上一次性消费。
	NextSkillDmgPct int64
	// DrainByTarget 本技能 drain 各目标吞掉的魔法值（逆境 112030/112040 desc
	// 「逆境状态消失时，归还所扣除法力值的一半」）：drain 记录，随后的 buff
	// 段把一半写进状态 Params["refund_mp"]，tickLingers 到期归还。
	DrainByTarget map[int32]int64
	// LastRemoved 本计划上一条 purge/dispel 实际清除的状态数（异物 788/789
	// 借花献佛「每清除1个状态为主人回复伤害33.3%」、794/795 嫁祸「每清除1个
	// 提升伤害」）。效果按数据顺序消费，不写技能分支。
	LastRemoved int32
	// SelfDying hp_cost 自损后施法者是否已死（174/175 沸血、189/190 焚魄、
	// 785/786 自焚 desc「本次消耗导致自己死亡→追加伤害/扩大范围」）。由
	// applyHPCost 按扣减后血量置位，后续效果用 cond.caster_dying 闸消费。
	SelfDying bool
	// EnemyCast 敌方施法视角标记：技能表里的 side 是绝对阵营（ally=玩家方、
	// enemy=怪物方），敌方 AI 施法时需要在解析目标前翻转 enemy/ally，否则
	// 敌方自愈/增益会落到玩家身上、控制/嘲讽会落到怪物自己身上（设计 §4.1）。
	// 只在 buildEnemySpellPlan 及其 cast_skill 嵌套里置位。
	EnemyCast bool
}

// engine 一次效果执行的上下文（g 为产出目标动作组）。
type engine struct {
	ctx *TurnCtx
	g   *ActionGroup
	env *EffectEnv
	// critBonus 本条伤害效果对施法者暴击等级的临时加成（玉虚 151040：
	// desc「增加暴击等级 60/120/190/280/360」加自身，仅作用于本次伤害）。
	critBonus int64
	// redirectDepth 伤害转嫁递归深度（玉虚 152010：防止双方互挂日月逆行时
	// 无限转嫁）。
	redirectDepth int
}

// runEffectDefs 逐条执行效果声明（顺序即数据序：消耗先行的审核约定靠它保证）。
// 单条效果出错即返回（调用侧记日志跳过整条施法——半执行状态不发流，同进退）。
func runEffectDefs(ctx *TurnCtx, g *ActionGroup, defs []Effect, env *EffectEnv) error {
	e := &engine{ctx: ctx, g: g, env: env}
	for _, def := range defs {
		// require_caster_state（魂族「梦魇状态会…」「如果自己处于梦魇状态中」）：
		// 通用前置条件——施法者不带声明状态时整条效果跳过（状态名来自数据，
		// 引擎不写技能分支）。
		if need, ok := effString(def.Params, "require_caster_state"); ok && need != "" &&
			!ctx.HasState(env.Caster, need) {
			continue
		}
		// require_caster_state_absent：施法者**不带**声明状态时生效（神兽 940
		// 「没有梦魇伤害减半」——与 require_caster_state 互斥成对，数据驱动）。
		if need, ok := effString(def.Params, "require_caster_state_absent"); ok && need != "" &&
			ctx.HasState(env.Caster, need) {
			continue
		}
		// require_master_alive：要求灵兽主人存活（神兽 960「主人活着时免疫控制」）。
		// 主人寻址统一走 masterOf（主人自己在场时即施法者本身）。
		if effBool(def.Params, "require_master_alive") {
			if hp, _, ok := ctx.HPInfoOf(e.masterOf(env.Caster)); !ok || hp <= 0 {
				continue
			}
		}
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
	case "remove_state":
		return e.applyRemoveState(def)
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
	case "seed_burst":
		// 玉虚 151080 火葬：先挂火种，再对全部火种目标造成伤害，点选目标
		// 低血追加、结算后只消耗点选目标的火种。
		return e.applySeedBurst(def)
	case "damage_transfer":
		// 玉虚 152010 日月逆行：给自己挂「伤害转嫁」状态（2 回合、上限公式），
		// 期间受到的伤害由 emitDamage → transferByRiyue 转给点选目标。
		return e.applyDamageTransfer(def)
	case "recorded_state":
		// 玉虚 153100 否极泰来：对 153090 记录（幸运）的目标随机挂一种状态。
		return e.applyRecordedState(def)
	case "gain":
		return e.applyGain(def)
	case "interrupt":
		return e.applyInterrupt(def)
	case "cd_up":
		return e.applyCDUp(def)
	case "cd_set_group":
		return e.applyCDSetGroup(def)
	case "refresh":
		return e.applyRefresh(def)
	case "transfer_state":
		// 魂族 484 召梦：把目标灵兽身上的梦魇转移到施法者自己。
		return e.applyTransferState(def)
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
	case "clear_states":
		return e.applyClearStates(def)
	case "call_random_owned":
		return e.applyCallRandomOwned(def)
	case "hp_cost":
		return e.applyHPCost(def)
	case "mp_cost":
		return e.applyMPCost(def)
	case "mp_heal_pct_of_damage":
		return e.applyMPHealPctOfDamage(def)
	case "mp_to_hp":
		return e.applyMPToHP(def)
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
	// 敌方施法视角翻转（设计 §4.1）：技能表的 side 是绝对阵营，敌方 AI 施法
	// 时先翻转 enemy/ally，再交给 resolveTargets 按翻转后的绝对阵营寻址。
	// self 与 Fixed/FixedSet 不受影响。
	if spec != nil && e.env.EnemyCast {
		spec = flipTargetSpec(spec)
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
		// count_by_grade（睥睨天下 113030）：目标上限随技能等级 2/3/4/5。
		// GroupSpec 是组级共享指针，必须复制后再覆盖 Count，避免污染其他效果。
		if len(spec.CountByGrade) > 0 {
			c := *spec
			idx := int(gradeFromID(e.env.SkillID)) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(c.CountByGrade) {
				idx = len(c.CountByGrade) - 1
			}
			if c.CountByGrade[idx] > 0 {
				c.Count = c.CountByGrade[idx]
			}
			spec = &c
		}
	}
	return resolveTargets(e.ctx, spec, e.env.Caster, e.env.CmdForce, e.env.CmdOrder)
}

// masterOf 灵兽/法宝的主人寻址（#60 / S2-34）：施法者是我方灵兽/法宝实例 →
// 主人 = 该单位的 owner uid（OpOwner 优先，撞号时遍历玩家兜底）；英雄自身
// （非灵兽/法宝）→ 主人是自己。归属反查统一走 findSummon/findFabao（S2-E
// 第零步），不再假设 owner 是队长。
func (e *engine) masterOf(fid int32) int32 {
	bs, ok := e.ctx.src.(*BattleState)
	if !ok {
		return fid
	}
	if _, uid, ok := bs.findSummon(fid); ok {
		if uid == 0 {
			uid = bs.primaryUID() // 实例在 fs.Summons 但未登记归属的过渡口径
		}
		return int32(uid)
	}
	if _, uid, ok := bs.findFabao(fid); ok {
		if uid == 0 {
			uid = bs.primaryUID()
		}
		return int32(uid)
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
		// 抗性键名在不同门派客户端公式里不一致：玉虚 153 系/宠物用
		// iQiangfeng、八景宫 162 系用 iQianghuo/iQiangdi——这些键在命中公式
		// 里的语义是**目标抗性**（如"抗火10000"），不是施法者法术强度。
		// 目标有对应属性时按目标值覆盖（真机敌方有抗性表）；目标没有/为 0
		// 时**保留施法者原值**（玉虚 153 系历史公式按施法者强风求值，不能改）。
		for _, k := range []string{"iQianghuo", "iQiangdi", "iQiangfeng"} {
			if v, ok2 := e.ctx.AttrOf(target, k); ok2 && v > 0 {
				scope[k] = v
			}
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
	// target_has_trait：目标带状态原语才通过（昭明散 163090「只对隐身单位
	// 现身并造成伤害」——隐身/封印等带 untargetable trait，非隐身不受伤）。
	if tr, ok := m["target_has_trait"].(string); ok && tr != "" {
		for _, s := range e.ctx.StatesOf(target) {
			if s.hasTrait(tr) {
				return true
			}
		}
		return false
	}
	// caster_dying：施法者 hp_cost 自损致死（沸血/焚魄/自焚致死分支）。
	if dying, ok := m["caster_dying"].(bool); ok {
		return dying == e.env.SelfDying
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
		// target_hp_at_or_above（异物 770 舍生「单位气血超过上限90%则1.5倍伤害」）：
		// 目标当前气血百分比 ≥ 阈值时命中。与 caster_hp_below 互斥使用。
		if f, ok := effFloat(when, "target_hp_at_or_above"); ok {
			hp, maxHP, ok2 := e.ctx.HPInfoOf(target)
			hit = ok2 && maxHP > 0 && hp*100 >= maxHP*int32(f)
		}
		if v, ok := when["target_is_player"]; ok {
			ut, _ := e.ctx.UnitOf(target)
			isPlayer := ut == UnitHero
			want, ok2 := v.(bool)
			hit = ok2 && isPlayer == want
		}
		// target_race（仙灵 624/625 驱鬼「对魂族单位额外+50%」）：按灵兽种族
		// 命中加成，种族数据来自 info_summon_prop。
		if r, ok := when["target_race"].(string); ok && r != "" {
			hit = unitRaceOf(e.ctx, target) == r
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
	// 玄关机制减伤（设计 §9 OnBeforeDamage）：阵眼/同命锁链。只对敌方目标生效。
	dmg = e.mechIncomingDamage(target, dmg)
	// ①½ 暴击掷骰（设计 §6.5）：物理/法术分轨取攻击者暴击率，命中
	// ×(基础倍率 + 程度/100)；放大后进易伤/吸收（先放大后减免，口径注记）。
	crit := false
	if e.baojiRollWithBonus(e.env.Caster, physical, e.critBonus) {
		crit = true
		dmg = dmg * (e.critBaseDamagePct() + e.baojiDegreePct(e.env.Caster, physical)) / 100
		// ①¾ 抗暴击减伤（iKangWuliBaoji / iKangFashuBaoji）：客户端面板权威公式
		//   「被物理暴击时能够减免 X% 的伤害」，X% = value/10
		// 出处 panel/main/detail_prop_panel.lua.dec 的 iKangWuliBaoji 分支。
		// 只在**本次判定为暴击**时生效（非暴击不吃抗暴击），与文本一致。
		kangKey := "iKangWuliBaoji"
		if !physical {
			kangKey = "iKangFashuBaoji"
		}
		if kang, ok := e.ctx.AttrOf(target, kangKey); ok && kang > 0 {
			reduce := int64(kang) / 10
			if reduce > maxKangBaojiPct {
				reduce = maxKangBaojiPct
			}
			if reduce > 0 {
				dmg = dmg * (100 - reduce) / 100
				if dmg < 1 {
					dmg = 1
				}
			}
		}
	}
	// ② 受击易伤（吸血蛊 +20%）
	for _, s := range e.ctx.StatesOf(target) {
		if v, ok := stateParamFloat(s.Params, "vulnerable"); ok && v > 0 {
			dmg = dmg * (100 + int64(v)) / 100
		}
	}
	// ②½ 通用防御/抗性减伤（统一线性基准，2026-12-09 用户拍板）：
	// 玄关敌方 / 灵兽 / 玩家三套体系共用同一条公式 —— 玄关敌方防御数值已在
	// xuanguan_enemy_rules.json 按等效减伤重标定到新基准，玩家/灵兽用客户端
	// 原生面板值。公式：减伤% = 属性值×100/basis（0~20000 → 0~100%），封顶 75%
	// （damageReduction 配置段，缺失时启动报错）。双曲线旧口径
	// dmg×2000/(2000+def) 已废弃 —— 它只对敌方曲线（def≤1600）校准过，
	// 灵兽 def 2000~5000 会吃到 53~71% 减伤，严重失衡。
	if physical {
		if def, ok := e.ctx.AttrOf(target, "iDefence"); ok && def > 0 {
			if r := DamageReductionPct(def); r > 0 {
				dmg = dmg * (100 - r) / 100
			}
		}
	} else if kang, ok := e.ctx.AttrOf(target, "iFashuKangxing"); ok && kang > 0 {
		if r := DamageReductionPct(kang); r > 0 {
			dmg = dmg * (100 - r) / 100
		}
	}
	if dmg < 1 {
		dmg = 1
	}
	// ③ 吸收池（同袍/蚩尤之力/长生散：按池吸；苦行：减免计入池耗）
	// ②¾ 物理免疫 / 破防（iWuliMianyi / iWuliPofang）：客户端面板权威公式
	//   rate% = value^0.667 × 100 / (iGrade×1.5 + 20)
	// 出处 panel/main/detail_prop_panel.lua.dec：
	//   iWuliMianyi「受到物理伤害时，能够减免 X% 的物理伤害」
	//   iWuliPofang 「面对同等级敌人时，能够忽视对方 X% 的物理免疫」
	// iGrade 取**受击方**等级（两条描述都是相对承受方的能力口径）。
	//
	// 结算顺序：先取受击方免疫率，再按攻击者破防率折减，最后作用到伤害上。
	//   eff = 免疫率 × (1 - 破防率/100)
	// 破防只「忽视免疫」，不直接增伤——对方没有物理免疫时破防无收益，
	// 与面板文本「忽视对方的物理免疫」严格一致。
	if physical {
		mi, hasMI := e.ctx.AttrOf(target, "iWuliMianyi")
		if hasMI && mi > 0 {
			grade, _ := e.ctx.AttrOf(target, "iGrade")
			rate := pofangMianyiRate(mi, grade)
			// 攻击者破防：同样以受击方等级代入（面板口径「同等级敌人」）
			if po, ok := e.ctx.AttrOf(e.env.Caster, "iWuliPofang"); ok && po > 0 {
				pierce := pofangMianyiRate(po, grade)
				if pierce > 0 {
					rate = rate * (100 - pierce) / 100
				}
			}
			if rate > 0 {
				dmg = dmg * (100 - rate) / 100
				if dmg < 1 {
					dmg = 1
				}
			}
		}
	}
	// ②⅞ 全抗减伤（iQuankang）：对**物理与法术**同时生效的通用减免。
	// 客户端 data_prop_rule 只给了属性名（全抗），无独立公式；沿用同族
	// 减伤属性的换算 value^0.667 × 100 / (iGrade×1.5 + 20)
	// （iWuliMianyi / iFashuKangxing 同口径），保证三条减伤曲线量级一致。
	// 与物理免疫叠加时先后相乘，不会互相覆盖。
	if qk, ok := e.ctx.AttrOf(target, "iQuankang"); ok && qk > 0 {
		grade, _ := e.ctx.AttrOf(target, "iGrade")
		if rate := pofangMianyiRate(qk, grade); rate > 0 {
			dmg = dmg * (100 - rate) / 100
			if dmg < 1 {
				dmg = 1
			}
		}
	}
	dmg = e.absorbAndReduce(target, dmg, physical)
	if dmg <= 0 {
		return 0
	}
	// ④¼ 绝境（九黎 133090）：使会把目标血量打到 20% 以下的伤害**整次失效**
	// （desc「使一个会让你血量下降到20%的伤害失效」，基线 _dmg=0）。内置 CD 8/7/6。
	if e.tryJueJing(target, dmg) {
		return 0
	}
	// ④½ 神明（九黎 133110）：减免 25% 所受伤害（基线 _dmg=int(_dmg*0.75)）。
	// 顺序对齐基线：吸收/护持/苦行 → 绝境 → 神明（神明最后作用于剩余伤害）。
	dmg = e.shenMingDamage(target, dmg)
	if dmg <= 0 {
		return 0
	}
	// ④⅓ 日月逆行（玉虚 152010）：2 回合内受到的伤害转嫁给指定目标，
	// 累计不超过上限；转嫁后自身不再掉血（超出上限的部分仍由自己承担）。
	if dmg > 0 && e.redirectDepth < 2 {
		dmg = e.transferByRiyue(target, dmg, physical)
		if dmg <= 0 {
			return 0
		}
	}
	// ④ 太上法身（161070 熄灭：受击耗蓝不耗血）：「直到法力剩余 1/3」——
	// 法力仍 > 上限 1/3 时整段伤害转法力损耗；跌破 1/3 时状态立即失效并
	// 恢复正常扣血（旧实现法力打空后整段伤害消失且状态永不去除）。
	if e.ctx.HasState(target, "太上法身") {
		if mp, maxMP, ok := e.ctx.MPInfoOf(target); ok && maxMP > 0 && int64(mp)*3 > int64(maxMP) {
			lost := dmg
			if lost > int64(mp) {
				lost = int64(mp)
			}
			if lost > 0 {
				e.emitMP(target, -lost)
			}
			return lost
		}
		e.removeStateRows(target, "太上法身")
	}
	// ④½ 通用法力抵伤（545 化灵「受到攻击时 X% 几率用法力代替气血消耗，每 1 点
	// 法力替换 2 气血，法力最多损耗到上限 20%」）：状态携带 mp_shield_ratio /
	// mp_shield_floor_pct / __mp_shield_chance（挂状态时固化），数据驱动。
	if dmg > 0 {
		if cover := e.applyMPShield(target, dmg); cover > 0 {
			dmg -= cover
			if dmg <= 0 {
				return 0
			}
		}
	}
	// ⑤½ 保佑（状态致死保护，618/619 desc「能够抵御1次致死的伤害」）：通用
	// trait lethal_guard_once——致死伤害钳到剩 1 血并消耗该状态。
	dmg = e.clampByLethalGuard(target, dmg)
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
	// 击杀上下文（654/655 追杀「法术技能杀死单位后」）：pct=0 即本次伤害
	// 把目标打到 0，广播给 hit 触发的 cond=kill 消费；不屈/保佑已钳到 1 血
	// 时 pct>0，不算击杀，与客户端演绎一致。
	if pct == 0 {
		e.env.TriggerKilled = true
	}
	// ⑥¾ 狂血（九黎 133020）：被暴击时提高气血上限（=回复量）并回复气血。
	// 放在血行之后：先落本次伤害，再回血，行序与客户端演绎一致。
	if crit {
		e.applyKuangXue(target)
	}
	// ⑥½ 重劫账本（九黎 131110 被动）：目标带「重劫」状态时累计本次直接伤害，
	// 回合末由 settleChongjie 按冻结比例追加一次。放在血量行之后是为了只记
	// 实际造成的伤害（减伤/护盾/无敌之后），与 desc「受到的所有伤害」一致。
	if e.ctx.HasState(target, "重劫") {
		e.ctx.AddChongjieDmg(target, dmg)
	}
	// ⑥¾ 玉虚 153070 请君入梦：昏睡目标受到任意伤害立即醒来——移除状态与
	// 回合回血，之后不再昏睡/回血；本次伤害照常结算。
	e.wakeOnDamage(target)
	// ⑥⅘ 玉虚 151050 瞬息风雷：暴击后消耗持有者身上的暴击加成状态，并由
	// 被动持有者为自身+随机己方单位重新挂 5 回合加成。
	if crit {
		e.consumeCritBuff(e.env.Caster)
		e.triggerShunxi(e.env.Caster)
	}
	// ⑥⅚ 玉虚 152110 九转玄功：血量 ≤10% 触发 2 回合受击回血；线性回复
	// （10% 血时 M/2，0% 血时 M），2 回合累计不超过 M。
	e.handleJiuzhuan(target, pct)
	// ⑥⅙ 元清散（163040）：desc「此状态下的目标每次施放技能或者受击会回复
	// (强地+常数)*0.3 气血，受击回血效果每回合最多发动 3 次」——受击侧在此
	// 结算（施放侧在 castPlan 收尾）；公式与属性快照挂状态时冻结。
	if st := e.ctx.FindState(target, "元清散"); st != nil {
		if expr, ok := effString(st.Params, "on_hit_heal_formula"); ok && expr != "" {
			maxN := int32(3)
			if n, ok2 := effInt(st.Params, "on_hit_heal_max"); ok2 && n > 0 {
				maxN = n
			}
			if e.ctx.HitHealCount(target) < maxN {
				var scope map[string]uint64
				if sc, ok3 := st.Params["__scope"].(map[string]uint64); ok3 {
					scope = copyScope(sc)
				}
				if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
					e.emitHeal(target, int64(v), true)
					e.ctx.IncHitHealCount(target)
				}
			}
		}
	}
	// ⑥⅞ 迷惑（河洛 123070）：desc「目标每次受到非持续伤害该状态释放一次，
	// 每次释放都会给目标造成风伤害，最多释放3次」。emitDamage 只在非持续伤害
	// 路径调用（DOT tick 直接构行），此处逐次追加一条独立伤害行，不递归走
	// emitDamage（避免再触发减伤/被动导致连锁）。
	if st := e.ctx.FindState(target, "迷惑"); st != nil {
		if expr, ok := effString(st.Params, "on_hit_damage_formula"); ok && expr != "" {
			maxN := int32(3)
			if n, ok2 := effInt(st.Params, "max_triggers"); ok2 && n > 0 {
				maxN = n
			}
			if st.Triggers < maxN {
				var scope map[string]uint64
				if sc, ok3 := st.Params["__scope"].(map[string]uint64); ok3 {
					scope = copyScope(sc)
				}
				if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
					if hp, _, ok2 := e.ctx.HPInfoOf(target); ok2 && hp > 0 {
						d := int64(v)
						if d > int64(hp) {
							d = int64(hp)
						}
						if pct2, ok3 := e.hpPercentAfter(target, -int32(d)); ok3 {
							e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: -int32(d), Kind: "hp", Hit: true})
							e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iHpPercent", Value: pct2})
							e.env.DealtTotal += d
							st.Triggers++
							if st.Triggers >= maxN {
								e.removeStateRows(target, "迷惑")
							}
						}
					}
				}
			}
		}
	}
	// 玄关机制受伤后（吸血/反击姿态）。
	e.mechAfterDamage(target, dmg, physical)
	// ⑦ 被动钩子（受击侧/攻击侧）
	e.passiveOnDamage(e.env.Caster, target, int32(dmg), physical, crit)
	return dmg
}

// applyMPShield 受击时法力抵伤（通用 545 化灵）。返回被法力抵消的伤害值。
// 状态参数：mp_shield_ratio（1 点法力抵多少气血）、mp_shield_floor_pct
// （法力保留下限%）、__mp_shield_chance（每次受击触发几率%，缺省恒触发）。
func (e *engine) applyMPShield(target int32, dmg int64) int64 {
	for _, st := range e.ctx.StatesOf(target) {
		ratioV, ok := effInt(st.Params, "mp_shield_ratio")
		if !ok || ratioV <= 0 {
			continue
		}
		if ch, ok := effFloat(st.Params, "__mp_shield_chance"); ok {
			if ch <= 0 || (ch < 100 && rand.Intn(100) >= int(ch)) {
				continue
			}
		}
		mp, maxMP, ok := e.ctx.MPInfoOf(target)
		if !ok || mp <= 0 {
			continue
		}
		floor := int64(0)
		if fp, ok := effFloat(st.Params, "mp_shield_floor_pct"); ok && fp > 0 && maxMP > 0 {
			floor = int64(maxMP) * int64(fp) / 100
		}
		usable := int64(mp) - floor
		if usable <= 0 {
			continue
		}
		needMP := (dmg + int64(ratioV) - 1) / int64(ratioV)
		if needMP > usable {
			needMP = usable
		}
		if needMP <= 0 {
			continue
		}
		e.emitMP(target, -needMP)
		cover := needMP * int64(ratioV)
		if cover > dmg {
			cover = dmg
		}
		return cover
	}
	return 0
}

// transferByRiyue 日月逆行伤害转嫁（玉虚 152010）。返回施法者实际承担的
// 剩余伤害：转移量 = min(本次伤害, 剩余上限)，扣减上限后通过一次独立伤害行
// 落到被转嫁目标；上限耗尽立即清状态。
func (e *engine) transferByRiyue(target int32, dmg int64, physical bool) int64 {
	// 转移账本挂在承伤者（施法者自己）的「日月逆行技能」上（riyuenixing_self）；
	// 被转嫁敌人身上的「日月逆行」只是客户端标记，无参数、不参与转移。
	const selfKey = "日月逆行技能"
	s := e.ctx.FindState(target, selfKey)
	if s == nil {
		return dmg
	}
	toF, okTo := stateParamFloat(s.Params, "__transfer_to")
	leftF, okLeft := stateParamFloat(s.Params, "__transfer_left")
	if !okTo || !okLeft || toF <= 0 || leftF <= 0 {
		return dmg
	}
	moved := dmg
	if moved > int64(leftF) {
		moved = int64(leftF)
	}
	if moved > 0 {
		e.redirectDepth++
		e.emitDamage(int32(toF), moved, physical)
		e.redirectDepth--
		s.Params["__transfer_left"] = leftF - float64(moved)
	}
	if float64(leftF)-float64(moved) <= 0 {
		e.removeStateRows(target, selfKey)
		e.ctx.RemoveLinger(target, selfKey)
		if to := int32(toF); to > 0 {
			e.removeStateRows(to, "日月逆行")
			e.ctx.RemoveLinger(to, "日月逆行")
		}
	}
	return dmg - moved
}

// wakeOnDamageStates 昏睡类状态键兜底：数据漏配 wake_on_damage 时仍能在受击后唤醒。
// info_fight_status 里「梦蝶」「请君入梦」的 desc 均为「此目标昏睡了」；「昏睡」
// 作为通用键一并覆盖。只作用于直接伤害（applyDamage 末尾），持续伤害不唤醒。
var wakeOnDamageStates = map[string]bool{"昏睡": true, "梦蝶": true, "请君入梦": true}

// wakeOnDamage 昏睡（请君入梦/梦蝶）受击唤醒：移除状态 + 回合回血 Linger + 控制标记。
func (e *engine) wakeOnDamage(target int32) {
	for _, s := range e.ctx.StatesOf(target) {
		if !stateParamBool(s.Params, "wake_on_damage") && !wakeOnDamageStates[s.Key] {
			continue
		}
		e.removeStateRows(target, s.Key)
		e.ctx.RemoveLinger(target, s.Key)
		return
	}
}

// consumeCritBuff 暴击后消耗「瞬息风雷」加成状态（desc：此状态在产生一个
// 暴击后消失）。
func (e *engine) consumeCritBuff(fid int32) {
	if e.ctx.HasState(fid, "瞬息风雷") {
		e.removeStateRows(fid, "瞬息风雷")
		e.ctx.RemoveLinger(fid, "瞬息风雷")
	}
}

// triggerShunxi 玉虚 151050 被动：造成暴击时，自己和一个随机己方单位获得
// 物理/法术暴击等级提高状态 5 回合。数值按被动技能等级 120/190/280/360。
func (e *engine) triggerShunxi(caster int32) {
	if caster == 0 || !e.hasPassive(caster, "151050") {
		return
	}
	lv := e.passiveLevel(caster, "151050")
	vals := []int64{120, 190, 280, 360}
	if lv < 1 || int(lv) > len(vals) {
		return
	}
	v := vals[lv-1]
	apply := func(fid int32) {
		if fid == 0 {
			return
		}
		e.applyState(fid, "瞬息风雷", 5, false, nil,
			map[string]int32{"iWuliBaoji": int32(v), "iFashuBaoji": int32(v)}, nil)
		e.ctx.AddLinger(LingerTick{Target: fid, Key: "瞬息风雷", Rounds: 5})
	}
	apply(caster)
	apply(e.randomAlly(caster))
}

// randomAlly 随机一个同阵营存活单位（不含自己）；找不到返回 0。
func (e *engine) randomAlly(caster int32) int32 {
	pos, ok := e.ctx.positions[caster]
	if !ok {
		return 0
	}
	var cands []int32
	for order := int32(1); order <= 15; order++ {
		fid, ok := e.ctx.FighterAt(pos.force, order)
		if !ok || fid == caster {
			continue
		}
		if hp, _, ok2 := e.ctx.HPInfoOf(fid); ok2 && hp > 0 {
			cands = append(cands, fid)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}

// handleJiuzhuan 玉虚 152110 九转玄功：
//   - 血量 ≤10%、未被控制、内置 CD 就绪 → 挂 2 回合「九转玄功」并进入 8 回合 CD；
//   - 状态存在时每次受击按当前血量百分比线性回血：
//     p=10% → M/2，p=0% → M；2 回合累计不超过 M。
func (e *engine) handleJiuzhuan(target int32, hpPct int32) {
	if target == 0 || !e.hasPassive(target, "152110") {
		return
	}
	if e.ctx.HasFlag(target, FlagNoAct) {
		return
	}
	if st := e.ctx.FindState(target, "九转玄功"); st != nil {
		capF, _ := stateParamFloat(st.Params, "__cap")
		leftF, _ := stateParamFloat(st.Params, "__left")
		if capF <= 0 || leftF <= 0 {
			return
		}
		p := float64(hpPct) / 100
		amount := capF / 2
		if p < 0.10 {
			amount += capF / 2 * (0.10 - p) / 0.10
		}
		if amount > leftF {
			amount = leftF
		}
		if amount >= 1 {
			e.emitHeal(target, int64(math.Round(amount)), false)
			st.Params["__left"] = leftF - math.Round(amount)
			if leftF-math.Round(amount) <= 0 {
				e.removeStateRows(target, "九转玄功")
				e.ctx.RemoveLinger(target, "九转玄功")
			}
		}
		return
	}
	if hpPct > 10 {
		return
	}
	if left, ok := e.ctx.CDLeft(target, "passive:152110"); ok && left > 0 {
		return
	}
	cap := e.knownSkillFormulaValue(target, "152110")
	if cap <= 0 {
		return
	}
	e.ctx.SetCD(target, "passive:152110", 8)
	e.applyState(target, "九转玄功", 2, false, nil, nil,
		map[string]any{"__cap": float64(cap), "__left": float64(cap)})
	e.ctx.AddLinger(LingerTick{Target: target, Key: "九转玄功", Rounds: 2})
}

// stateCaster 状态施加者（transfer_to_caster 专用）：受击时 engine.env.Caster 是
// **攻击者**，直接拿它回血会把转移治疗发给敌人（真机 2026-12-03 录像
// `4,900002,262`——护持转血回给了攻击的怪）。applyBuffDebuff 挂状态时把施放者
// 冻结进 state.Params["__caster"]，这里优先取它。
func (e *engine) stateCaster(s *activeState) int32 {
	if s != nil {
		if v, ok := stateParamFloat(s.Params, "__caster"); ok && v > 0 {
			return int32(v)
		}
	}
	return e.env.Caster
}

// absorbAndReduce 吸收池与减伤扣减（③）：护持减免转移施法者回血；苦行/护盾池
// 按序消耗，池空触发状态终结（51 + on_break_rain）。
func (e *engine) absorbAndReduce(target int32, dmg int64, physical bool) int64 {
	// 池来源两条：①目标自身状态对应的池（原口径）；②shared 池的成员资格
	// （同袍 132110：状态只挂中心给客户端画一个罩子，但 desc 是"吸收覆盖
	// 范围内所有伤害"，非中心成员挨打也要走同一个池）。按 key 去重，中心
	// 同时命中两条时只吸收一次。
	type poolRef struct {
		pool *shieldPool
		st   *activeState // 成员补入时为 nil（无自身状态，只走吸收池型）
	}
	seen := map[string]bool{}
	refs := make([]poolRef, 0, 2)
	for _, s := range e.ctx.StatesOf(target) {
		pool := e.ctx.ShieldPool(s.Key)
		if pool == nil || seen[s.Key] {
			continue
		}
		seen[s.Key] = true
		refs = append(refs, poolRef{pool: pool, st: s})
	}
	for key, pool := range e.ctx.ShieldPools() {
		if pool == nil || seen[key] || !pool.Members[target] {
			continue
		}
		seen[key] = true
		refs = append(refs, poolRef{pool: pool})
	}
	for _, ref := range refs {
		if dmg <= 0 {
			break
		}
		pool, s := ref.pool, ref.st
		if pool.PhysicalOnly && !physical {
			continue // 蚩尤之力：免物理不免魔法
		}
		if pool.ReduceOnly {
			if s == nil {
				continue // 减免型需要状态参数，成员补入不参与
			}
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
			pool.Absorbed += reduced
			dmg -= reduced
			if pool.Amount <= 0 {
				e.breakPool(pool)
			} else {
				e.emitPoolParam(pool) // 52：更新客户端「免疫伤害量剩余」
			}
			continue
		}
		if s != nil {
			// 护持型（reduce + transfer_to_caster，无池）：减免一半转施法者回血
			if rv, ok := stateParamFloat(s.Params, "reduce"); ok && rv > 0 {
				reduced := dmg * int64(rv) / 100
				if reduced > dmg {
					reduced = dmg
				}
				dmg -= reduced
				// transfer_to_caster：减免的一半转施加者回血。基线 stub_login.py:6136
				// 明文守卫——caster==target 时不能回血（否则自挂护持=减免后全额回自己，
				// 等效 100% 免伤），只保留减免本身。
				if stateParamBool(s.Params, "transfer_to_caster") && reduced > 0 {
					caster := e.stateCaster(s) // 施加者，不是当前攻击者
					if caster != target {
						e.emitHeal(caster, reduced, true)
					}
				}
				continue
			}
		}
		// 吸收池型（同袍/蚩尤/长生散）
		if pool.Amount > 0 {
			absorbed := dmg
			if absorbed > pool.Amount {
				absorbed = pool.Amount
			}
			pool.Amount -= absorbed
			pool.Absorbed += absorbed
			dmg -= absorbed
			if pool.Amount <= 0 {
				e.breakPool(pool)
			} else {
				e.emitPoolParam(pool) // 52：更新客户端「免疫伤害量剩余」
			}
		}
	}
	// ⑥ 无池减伤型（护持 133070）：状态带 reduce 但**没有吸收池**
	// （无 absorb_cap_formula → 不建池 → 上面的 refs 收集为空），旧实现里
	// reduce/transfer 分支永不可达 → 减伤与转移回血双双失效（133 保真 N1 P0）。
	// 全仓 reduce 只出现在 133030（有池，走上面）与 133070（无池，走这里）。
	if dmg > 0 {
		for _, s := range e.ctx.StatesOf(target) {
			if e.ctx.ShieldPool(s.Key) != nil {
				continue // 有池状态已在上面的 refs 处理，避免双算
			}
			// 护主（771/772 desc「主人降低 X% 伤害，施术者将受到 Y% 伤害」）：
			// 通用代受原语——目标减免 share_to_caster_pct%，减免量作为伤害
			// 打给挂状态的施术者（不是回血，区别于 transfer_to_caster）。
			if share, ok := stateParamFloat(s.Params, "share_to_caster_pct"); ok && share > 0 {
				caster := e.stateCaster(s)
				if caster != 0 && caster != target {
					part := dmg * int64(share) / 100
					if part > dmg {
						part = dmg
					}
					if part > 0 {
						dmg -= part
						e.emitDamage(caster, part, physical) // 施术者承担（走咽喉：受击易伤/池/不屈照常）
					}
				}
			}
			// 固定值减伤（河洛 121020 水镜：desc「受到伤害时会减免固定值，最多
			// 5 次」）。数值按施加者属性冻结的 __scope 求值，触发次数记在状态上；
			// 达上限后清状态（消失回血量 desc 未给，当前不补血）。
			if expr, ok := s.Params["reduce_value_formula"].(string); ok && expr != "" {
				maxTrig := int32(0)
				if v, ok2 := s.Params["max_triggers"].(float64); ok2 {
					maxTrig = int32(v)
				}
				if maxTrig <= 0 || s.Triggers < maxTrig {
					scope, _ := s.Params["__scope"].(map[string]uint64)
					if v, err := evalSkillExpr(expr, copyScope(scope)); err == nil && v > 0 {
						reduced := int64(v)
						if reduced > dmg {
							reduced = dmg
						}
						dmg -= reduced
						s.Triggers++
						if maxTrig > 0 && s.Triggers >= maxTrig {
							e.removeStateRows(target, s.Key)
						}
					}
				}
				if dmg <= 0 {
					break
				}
				continue
			}
			rv, ok := stateParamFloat(s.Params, "reduce")
			if !ok || rv <= 0 {
				continue
			}
			reduced := dmg * int64(rv) / 100
			if reduced > dmg {
				reduced = dmg
			}
			dmg -= reduced
			// transfer_to_caster：减免的一半转施加者回血；自施放不回血（基线守卫）
			if stateParamBool(s.Params, "transfer_to_caster") && reduced > 0 {
				caster := e.stateCaster(s) // 施加者，不是当前攻击者
				if caster != target {
					e.emitHeal(caster, reduced, true)
				}
			}
			if dmg <= 0 {
				break
			}
		}
	}
	return dmg
}

// emitPoolParam 池消耗后重发 52 状态属性：客户端 desc_ex 用 param_list 显示
// 「免疫伤害量剩余：%s」（苦行 kuxing / 同袍 tongpao 的表已配），让玩家看到
// 护盾/免伤总量还剩多少。只发给**挂状态的目标**（shared 池只挂中心），池未破。
func (e *engine) emitPoolParam(pool *shieldPool) {
	if pool == nil || pool.Amount < 0 {
		return
	}
	wire, ok := statusWireKey(pool.Key)
	if !ok {
		return
	}
	for fid := range pool.Members {
		if e.ctx.FindState(fid, pool.Key) == nil {
			continue
		}
		e.g.Addons = append(e.g.Addons, AddonRow{Target: fid, Key: wire,
			Params: []int32{int32(pool.Amount)}})
		return
	}
}

// breakPool 吸收池终结：池内成员清状态（51）+ 移除池 + on_break_rain 雨泽咒
// （同袍 _why：盾被击爆时盾内所有单位获得雨泽咒 3 回合）。
func (e *engine) breakPool(pool *shieldPool) {
	for fid := range pool.Members {
		e.removeStateRows(fid, pool.Key)
	}
	// 玉虚 152040 金光神盾：盾消失（击爆/到期）时按已吸收量的 50% 给施法者回血。
	if pool.HealPctOnEnd > 0 && pool.Absorbed > 0 && pool.caster != 0 {
		e.emitHeal(pool.caster, pool.Absorbed*pool.HealPctOnEnd/100, true)
	}
	if pool.OnBreakRain {
		formula := e.yuzeFormulaFor(pool.caster)
		for fid := range pool.Members {
			if _, maxHP, ok := e.ctx.HPInfoOf(fid); !ok || maxHP <= 0 {
				continue
			}
			// 雨泽咒状态：每回合回血按施法者所学 132030 等级公式（用户拍板），
			// 持续 4 回合（权威 bout_last=4），获得时立即回 1 次（基线确认）。
			e.applyHotState(fid, "雨泽咒", 4, formula, pool.scope, true)
		}
	}
	e.ctx.RemoveShieldPool(pool.Key)
}

// yuzeFormulaFor 按单位所学雨泽咒（132030）实际等级取每回合回血公式。
// 用户拍板：同袍盾爆雨泽咒按「角色学习的雨泽实际等级」。未学/数据缺失时
// 回落到组级满级公式（兜底，正常不应走到）。
func (e *engine) yuzeFormulaFor(fid int32) string {
	if fid != 0 {
		if ids, ok := e.ctx.SkillsOf(fid); ok {
			data, err := LoadSkillData()
			if err == nil {
				for _, sid := range ids {
					s := fmt.Sprintf("%d", sid)
					if len(s) >= 6 && s[:6] == "132030" {
						if info := data.ByID[s]; info != nil && info.Formula != nil {
							return *info.Formula
						}
					}
				}
				if g := data.ByGroup["132030"]; g != nil && len(g.Formulas) > 0 {
					return g.Formulas[len(g.Formulas)-1]
				}
			}
		}
	}
	return ""
}

// clampByLethalGuard 状态致死保护（保佑 618/619 等）：本次伤害将把目标打到 0
// 时钳到剩 1 血，并消耗携带 lethal_guard_once trait 的状态。数据只声明 trait，
// 引擎不写状态名/技能 id 分支。
func (e *engine) clampByLethalGuard(target int32, dmg int64) int64 {
	hp, _, ok := e.ctx.HPInfoOf(target)
	if !ok {
		return dmg
	}
	pending := int64(hp) + int64(e.groupHPDelta(target))
	if pending <= 0 || pending-dmg > 0 {
		return dmg // 已经死了（前序伤害）或本次不至于致死
	}
	for _, st := range e.ctx.StatesOf(target) {
		for _, tr := range st.Traits {
			if tr == "lethal_guard_once" {
				e.removeStateRows(target, st.Key)
				return pending - 1
			}
		}
	}
	return dmg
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

// emitHeal 治疗咽喉：受治疗加成（仰生+33%，heal_bonus_pct）→ 受治疗降低
// （竭泽，只影响直接治疗）→ 施法侧输出加成（圣巫 out_heal_bonus_pct）→
// 血行 + 血条（上限钳制）→ 化魄治疗累计。
//
// 施法侧与受治疗侧是两个独立钩子：圣巫 132090 desc「该形态下所有治疗效果
// 增加50%」按基线 stub_login.py:4307-4312 是施法者输出加成，参数名
// out_heal_bonus_pct；heal_bonus_pct 只表示目标「受治疗加成」，不能混用
// （全仓无 trait 消费点，禁止写 traits）。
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
	// iHealInPct（通用受治疗加成属性）：由 stat_mod 等数据通道注入属性层
	//（精怪 3285/3295 凝神 desc「受到治疗时气血恢复效果提升50%/100%」），
	// 引擎只读属性键，不写技能 id 分支。AttrOf 已含 SummonAttrMods 叠加。
	if pv, ok := e.ctx.AttrOf(target, "iHealInPct"); ok && pv > 0 {
		heal = heal * (100 + int64(pv)) / 100
	}
	// 圣巫（132090）施法侧输出加成：遍历施法者状态，读 out_heal_bonus_pct。
	// 必须放在血行之前、与受治疗侧加成相乘（两口径可叠加，互不覆盖）。
	if e.env != nil && e.env.Caster != 0 {
		for _, s := range e.ctx.StatesOf(e.env.Caster) {
			if v, ok := stateParamFloat(s.Params, "out_heal_bonus_pct"); ok && v > 0 {
				heal = heal * (100 + int64(v)) / 100
			}
		}
	}
	// 玄关机制：禁疗图腾（玩家/灵兽受治疗减半）。
	heal = e.mechHealAmount(target, heal)
	if heal <= 0 {
		return 0
	}
	// 主动治疗（direct=true）：行值 = 实际有效治疗量（满血 → 0 不产行，
	// 用户口径 2026-12-03「满血不再显示治疗量」）；转化/被动回血（direct=false，
	// 如星落 DOT 伤害 30% 转治疗）：保留请求值沿用既有表现，落库由 applyPlan
	// 上限钳制防溢出。
	effective := heal
	if direct {
		if hp, maxHP, ok2 := e.ctx.HPInfoOf(target); ok2 && maxHP > 0 {
			remain := int64(maxHP) - int64(hp) - int64(e.groupHPDelta(target))
			if remain < 0 {
				remain = 0
			}
			if effective > remain {
				effective = remain
			}
		}
		if effective <= 0 {
			return 0
		}
	}
	pct, ok := e.hpPercentAfter(target, int32(effective))
	if !ok {
		return 0
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(effective), Kind: "hp", Hit: true})
	e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iHpPercent", Value: pct})
	// 化魄（132080）条件②：有效治疗每累计 10000 点 +1 灵魂（回合末结算）。
	// 只统计实际落到血上的量（满血目标不算有效治疗）。
	if e.env != nil && e.env.Caster != 0 && e.hasPassive(e.env.Caster, "132080") {
		e.ctx.AddHealAcc(e.env.Caster, effective)
	}
	return effective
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
	pct := battlePct(int32(after), maxMP)
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(delta), Kind: "mp"})
	e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: "iMpPercent", Value: pct})
	// 蓄锐（161020）：「所消耗的法力值纳入蓄锐统计」——法力损耗走任何路径
	// （太上法身转伤/吞蓝/灼烧）都计入账本；仅目标学了 161020 时入账。
	if delta < 0 && e.hasPassive(target, "161020") {
		emitXuruiRow(e.g, target, e.ctx.AddXurui(target, -delta))
	}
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

// blockedByState 通用状态互斥闸：目标任一活动状态携带 block_<trait>（由技能
// 数据的 traits 声明），而本次待挂状态携带同名 trait 时拒绝挂载。引擎只认
// trait 声明，不含技能 id / 状态名分支——638/656 明鉴 desc「持续2回合无法
// 隐身」由数据 side 的 block_stealth + 隐身技能的 stealth 完整表达。
func (e *engine) blockedByState(target int32, traits []string) bool {
	if len(traits) == 0 {
		return false
	}
	for _, s := range e.ctx.StatesOf(target) {
		for _, existing := range s.Traits {
			if !strings.HasPrefix(existing, "block_") {
				continue
			}
			blocked := strings.TrimPrefix(existing, "block_")
			for _, t := range traits {
				if t == blocked {
					return true
				}
			}
		}
	}
	return false
}

// applyState 状态登记咽喉：50 行（状态名有客户端映射才发——无映射按基线
// _send_effect_states 口径跳行，服务端状态照常）+ 状态表 + 到期 Linger + 控制标记。
func (e *engine) applyState(target int32, key string, turns int32, negative bool, traits []string, attrs map[string]int32, params map[string]any) {
	if e.blockedByState(target, traits) {
		return
	}
	if wire, ok := statusWireKey(key); ok {
		// 同一动作组内重复挂同一状态只发一条 50 行：多段技能（万里长焚多段灼烧、
		// 电光石火多颗火种）会在同一组里多次 applyState，重复 50 会重置客户端
		// bout 且 composer W5 直接拒整条计划（表现为「选了技能没动画/放不出」）。
		merged := false
		for i := range e.g.Addons {
			a := &e.g.Addons[i]
			if a.Target != target || a.Key != wire || a.Clear {
				continue
			}
			// 已有常驻状态保持常驻；临时状态取较长回合。
			if a.Bout != nil && turns > *a.Bout {
				bt := turns
				a.Bout = &bt
			}
			merged = true
			break
		}
		if !merged {
			row := AddonRow{Target: target, Key: wire}
			if turns > 0 {
				row.Bout = &turns
			}
			e.g.Addons = append(e.g.Addons, row)
		}
	}
	// 打断原语：新挂的控制状态（cannot_act）会打断目标身上声明
	// interrupt_on_control 的持续状态（魂族 480 邪视 desc「自己或目标死亡、
	// 被控制将打断邪视」）。纯 trait 驱动，不认技能 id / 状态名。
	for _, tr := range traits {
		if tr == "cannot_act" {
			var broken []string
			for _, s := range e.ctx.StatesOf(target) {
				if s.hasTrait("interrupt_on_control") {
					broken = append(broken, s.Key)
				}
			}
			for _, k := range broken {
				e.removeStateRows(target, k)
			}
			break
		}
	}
	e.ctx.AddState(target, &activeState{Key: key, Turns: turns, Negative: negative, Traits: traits, Attrs: attrs, Params: params})
	for _, flag := range stateFlagsList(traits) {
		e.ctx.SetFlag(target, flag)
	}
	// 15 属性行统一在 applyState 内下发，覆盖所有直接调用方（applyBuffDebuff /
	// 狂血 / 瞬息风雷等），避免某条路径漏发导致客户端量程不更新（H-2/H-3）。
	// 状态内部仍存增量；这里按权威属性表转成绝对值。
	if len(attrs) > 0 {
		e.emitStateAttrRows(target, attrs)
	}
}

// removeStateRows 移除状态并发 51 清除行（驱散/到期/破池共用；无客户端映射的
// 状态跳行——与 applyState 同口径，服务端照清）。
func (e *engine) removeStateRows(fid int32, key string) bool {
	st := e.ctx.FindState(fid, key)
	if !e.ctx.RemoveState(fid, key) {
		return false
	}
	// 上限类状态到期：客户端量程不会自己复原，必须回写权威上限并重算百分比。
	// 与挂载路径（emitStateAttrRows）成对，避免血条/属性面板停在 buff 期间的值（H-3）。
	if st != nil {
		e.emitMaxRestoreRows(fid, st.Attrs)
	}
	if wire, ok := statusWireKey(key); ok {
		e.g.Addons = append(e.g.Addons, AddonRow{Target: fid, Key: wire, Clear: true})
	}
	// 状态级标记清理：同标记的其它状态仍存活则保留标记
	e.recomputeFlags(fid)
	return true
}

// emitStateAttrRows 以客户端可消费的「绝对值」下发状态属性。
// 状态实例内部保存的是增量（activeState.Attrs 供 StateAttrMods 累加），
// 但 15 号「属性」在客户端是 set_batch 绝对值赋值（prop_mgr._set），
// 直接下发增量会把 iHpMax/iMpMax/iAttack 等写成增量值（H-2）。
func (e *engine) emitStateAttrRows(target int32, attrs map[string]int32) {
	for k, delta := range attrs {
		switch k {
		case "iHpMax":
			hp, maxHP, ok := e.ctx.HPInfoOf(target)
			if !ok || maxHP <= 0 {
				continue
			}
			cur := int64(hp) + int64(e.groupHPDelta(target))
			if cur < 0 {
				cur = 0
			}
			if cur > int64(maxHP) {
				cur = int64(maxHP)
			}
			e.g.Percents = append(e.g.Percents,
				PercentRow{Target: target, Prop: "iHpMax", Value: maxHP},
				PercentRow{Target: target, Prop: "iHpPercent", Value: battlePct(int32(cur), maxHP)},
			)
		case "iMpMax":
			mp, maxMP, ok := e.ctx.MPInfoOf(target)
			if !ok || maxMP <= 0 {
				continue
			}
			cur := int64(mp) + int64(e.groupMPDelta(target))
			if cur < 0 {
				cur = 0
			}
			if cur > int64(maxMP) {
				cur = int64(maxMP)
			}
			e.g.Percents = append(e.g.Percents,
				PercentRow{Target: target, Prop: "iMpMax", Value: maxMP},
				PercentRow{Target: target, Prop: "iMpPercent", Value: battlePct(int32(cur), maxMP)},
			)
		default:
			// 非上限属性保持原口径（增量行），避免改变既有客户端表现与回归断言。
			// 本次只修已确认被客户端当作绝对值消费的 iHpMax/iMpMax。
			e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: k, Value: delta})
		}
	}
}

// emitMaxRestoreRows 状态移除后回写仍生效的权威上限与当前百分比（H-3）。
func (e *engine) emitMaxRestoreRows(fid int32, removedAttrs map[string]int32) {
	if removedAttrs == nil {
		return
	}
	if _, ok := removedAttrs["iHpMax"]; ok {
		if hp, maxHP, ok2 := e.ctx.HPInfoOf(fid); ok2 && maxHP > 0 {
			cur := int64(hp) + int64(e.groupHPDelta(fid))
			if cur < 0 {
				cur = 0
			}
			if cur > int64(maxHP) {
				cur = int64(maxHP)
			}
			e.g.Percents = append(e.g.Percents,
				PercentRow{Target: fid, Prop: "iHpMax", Value: maxHP},
				PercentRow{Target: fid, Prop: "iHpPercent", Value: battlePct(int32(cur), maxHP)},
			)
		}
	}
	if _, ok := removedAttrs["iMpMax"]; ok {
		if mp, maxMP, ok2 := e.ctx.MPInfoOf(fid); ok2 && maxMP > 0 {
			cur := int64(mp) + int64(e.groupMPDelta(fid))
			if cur < 0 {
				cur = 0
			}
			if cur > int64(maxMP) {
				cur = int64(maxMP)
			}
			e.g.Percents = append(e.g.Percents,
				PercentRow{Target: fid, Prop: "iMpMax", Value: maxMP},
				PercentRow{Target: fid, Prop: "iMpPercent", Value: battlePct(int32(cur), maxMP)},
			)
		}
	}
}

// recomputeFlags 按（剩余状态 × 原语）重算控制标记——委托 TurnCtx.RecomputeFlags
// （状态表权威）。嘲讽不经 traits 映射：无「嘲讽」状态时同步清 taunt 关系与标记
// （旧实现无条件 ClearTaunt——驱散任意状态会误清嘲讽，此处按状态存在性收敛）。
func (e *engine) recomputeFlags(fid int32) {
	e.ctx.RecomputeFlags(fid)
	hasTaunt := false
	for _, k := range tauntStateKeys {
		if e.ctx.FindState(fid, k) != nil {
			hasTaunt = true
			break
		}
	}
	if !hasTaunt {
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
	// only_if_target_hp_below_formula（异物 766/767 陪葬「对血量低于 MAX5 的
	// 1 个非玩家单位造成伤害」）：逐目标过滤，当前气血 < 公式阈值才命中。
	if expr, ok := effString(p, "only_if_target_hp_below_formula"); ok && expr != "" {
		th, err := evalSkillExpr(expr, e.env.Scope)
		if err != nil {
			return err
		}
		kept := targets[:0]
		for _, id := range targets {
			if hp, _, ok2 := e.ctx.HPInfoOf(id); ok2 && hp > 0 && int64(hp) < int64(th) {
				kept = append(kept, id)
			}
		}
		targets = kept
		if len(targets) == 0 {
			return nil
		}
	}
	physical := elemIsPhysical(p) // 缺 element 按魔法（AOE 法术技实证）
	// 触发条件上下文：element 从数据声明透传（灭灵 648/649「风属性法术」），
	// 不写技能 id 分支；killed 在 emitDamage 内按实际扣减后的血量判定。
	e.env.TriggerElement, _ = effString(p, "element")
	e.env.TriggerKilled = false
	// 哭泣（121070）等后续 heal 段按「本次伤害目标数」决定治疗人数。
	e.env.LastDamageTargets = int32(len(targets))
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
		// formula_fallback（玉虚 153080）：主公式变量未建模时回退（法术伤害
		// 面板无 iFashu → 普攻面板 iAttack；求值为 0 视为缺失）。
		if base <= 0 {
			if fb, ok := effString(p, "formula_fallback"); ok && fb != "" {
				if fv, err := e.evalFormula(fb); err == nil && fv > 0 {
					base = fv
				}
			}
		}
	}
	// 冲盈（161030）增伤：下一个技能伤害 +15%*层数（在 base 上一次性放大，
	// 多段/多目标共享同一放大后的基础值；消费后由施法入口清层）。
	if pct := e.env.NextSkillDmgPct; pct > 0 {
		base = int64(math.Round(float64(base) * float64(100+pct) / 100))
	}
	// bonus_pct_per_removed（异物 794/795 嫁祸「每清除1个负面提升8.3%/11.1%
	// 伤害」）：基数 ×(1 + pct×上一条 dispel 清除数/100)。
	if pct, ok := effFloat(p, "bonus_pct_per_removed"); ok && pct > 0 && e.env.LastRemoved > 0 {
		base = int64(math.Round(float64(base) * (1 + pct*float64(e.env.LastRemoved)/100)))
	}
	// master_hp_scale（异物 792 仇恨「主人当前气血越少攻击越高，空血2倍」）：
	// 按主人当前气血百分比线性放大：满血 1.0、空血 2.0。
	if effBool(p, "master_hp_scale") {
		if m := e.masterOf(e.env.Caster); m != 0 {
			if hp, maxHP, ok := e.ctx.HPInfoOf(m); ok && maxHP > 0 {
				ratio := 1.0 + (1.0 - float64(hp)/float64(maxHP))
				base = int64(math.Round(float64(base) * ratio))
			}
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
		if fl, _ := effString(rs, "from_layers"); fl != "" {
			// 按施法者状态层数定段数（玄牝之门 161060：「连击次数为冲盈叠加
			// 层数/2」）：repeat = clamp(layers/div, min, max)。
			div, _ := effInt(rs, "div")
			if div < 1 {
				div = 1
			}
			mn, _ := effInt(rs, "min")
			if mn < 1 {
				mn = 1
			}
			n := e.ctx.StateLayers(e.env.Caster, fl) / int32(div)
			if n < int32(mn) {
				n = int32(mn)
			}
			if mx, _ := effInt(rs, "max"); mx > 0 && n > int32(mx) {
				n = int32(mx)
			}
			repeat = n
		} else if st, _ := effString(rs, "state"); st != "" && e.ctx.HasState(e.env.Caster, st) {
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
	// 玉虚 151040：本次伤害临时暴击等级加成（加自身，只影响这条伤害效果）。
	if cb, ok := effFloat(p, "crit_bonus"); ok && cb > 0 {
		e.critBonus = int64(cb)
		defer func() { e.critBonus = 0 }()
	}
	// 玉虚 153050/153080：附加随机伤害倍率（1~2 倍面板普攻/法术伤害）。
	multMin, multMax := 1.0, 1.0
	if mm := mapOf(p["random_mult"]); mm != nil {
		multMin, _ = effFloat(mm, "min")
		multMax, _ = effFloat(mm, "max")
		if multMin <= 0 {
			multMin = 1
		}
		if multMax < multMin {
			multMax = multMin
		}
	}
	restoreMPMult, _ := effFloat(p, "restore_mp_mult")
	e.env.LastRepeat = repeat // 供后续 dot 段读「连击段数」（见血封喉叠毒层数）
	for _, target := range targets {
		// cond 条件闸（风雨交加：目标处于逆境才有追加段）
		if !e.condPass(target, p["cond"]) {
			continue
		}
		dmg := base
		if multMax > multMin {
			dmg = int64(math.Round(float64(dmg) * (multMin + rand.Float64()*(multMax-multMin))))
		}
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
			// to_by_grade：倍率上限随技能等级（万虫蛊 3.0/3.1/3.3/3.3，客户端
			// desc 逐级不同；固定 to 会让低级按满级倍率结算）。
			if arr, ok := rs["to_by_grade"].([]any); ok && len(arr) > 0 {
				lv := int(gradeFromID(e.env.SkillID))
				if lv < 1 {
					lv = 1
				}
				if lv > len(arr) {
					lv = len(arr)
				}
				if f, ok := arr[lv-1].(float64); ok {
					to = f
				}
			}
			// 上限以「掠骨 131060 等级登记的骷髅 cap」为准（8/9/10）：desc 的
			// 满倍率对应 cap 个骷髅，固定 max=10 时 8 个骷髅永远吃不满倍率。
			// max:0（或未声明）→ 自动取资源上限（玄牝之门 161060：蓄锐上限=
			// 强水；万虫蛊先例的硬编码 max 仍按较小者收口）。
			if cap := e.ctx.ResourceCap(e.env.Caster, res); cap > 0 && (mx <= 0 || float64(cap) < mx) {
				mx = float64(cap)
			}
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
			lost := -e.emitMP(target, -dmg)
			// 玉虚 151090 夜焰：为自己回复此次伤害的双倍法力。
			if restoreMPMult > 0 && lost > 0 && e.env.Caster != 0 {
				e.emitMP(e.env.Caster, int64(math.Round(float64(lost)*restoreMPMult)))
			}
			continue
		}
		// 多段（扬威/玄牝之门 repeat N；秘法 repeat_range + repeat_decay 逐段递减）
		for i := int32(0); i < repeat; i++ {
			e.emitDamage(target, dmg, physical)
			dmg = int64(math.Round(float64(dmg) * decay))
		}
		// 玉虚 151020 火种：火系伤害命中后 1/3 几率给目标留种（持续 4 回合，
		// 每回合自燃由 tickLingers 结算；本钩子不递归触发新的火种）。
		if el, ok := effString(p, "element"); ok && strings.Contains(el, "火") {
			e.maybeApplyFireSeed(e.env.Caster, target)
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

// maybeApplyFireSeed 玉虚 151020 火种留种：持有 151020 的单位造成火系伤害时
// 1/3 几率给目标挂「火种」4 回合。自燃公式取持有者所学 151020 对应等级公式。
func (e *engine) maybeApplyFireSeed(caster, target int32) {
	if caster == 0 || target == 0 || !e.hasSkillGroup(caster, "151020") {
		return
	}
	if rand.Intn(3) != 0 {
		return
	}
	formula := e.fireSeedFormula(caster)
	if formula == "" || e.ctx.HasState(target, "火种") {
		return
	}
	e.applyState(target, "火种", 4, true, nil, nil, map[string]any{"__caster": float64(caster)})
	e.ctx.AddLinger(LingerTick{Target: target, Key: "火种", Rounds: 4,
		Formula: formula, Scope: copyScope(e.env.Scope)})
}

// fireSeedFormula 取单位所学 151020 的实际等级公式（by_id 逐级；未学返回空）。
func (e *engine) fireSeedFormula(fid int32) string {
	ids, ok := e.ctx.SkillsOf(fid)
	if !ok {
		return ""
	}
	data, err := LoadSkillData()
	if err != nil {
		return ""
	}
	for _, sid := range ids {
		s := fmt.Sprintf("%d", sid)
		if len(s) >= 6 && s[:6] == "151020" {
			if info := data.ByID[s]; info != nil && info.Formula != nil {
				return *info.Formula
			}
		}
	}
	return ""
}

// hasSkillGroup 单位技能表是否含指定 6 位组前缀（非被动 151020 也用此判定）。
func (e *engine) hasSkillGroup(fid int32, group string) bool {
	ids, ok := e.ctx.SkillsOf(fid)
	if !ok {
		return false
	}
	for _, sid := range ids {
		s := fmt.Sprintf("%d", sid)
		if len(s) >= 6 && s[:6] == group {
			return true
		}
	}
	return false
}

// recordLuckyMiss 玉虚 153090 幸运：施法者学会该被动时，听天由命（153040）
// 与徐缓无常（153060）**未命中**的目标被记录 5 回合（153100 否极泰来的目标源）。
func (e *engine) recordLuckyMiss(target int32) {
	if target == 0 || e.env == nil || e.env.Caster == 0 {
		return
	}
	group := ""
	if len(e.env.SkillID) >= 6 {
		group = e.env.SkillID[:6]
	}
	if group != "153040" && group != "153060" {
		return
	}
	if !e.hasPassive(e.env.Caster, "153090") {
		return
	}
	e.ctx.RecordLucky(target, 5)
}

// seedTargets 全部存活且带指定状态（火种）的单位，按 id 升序稳定输出。
func (e *engine) seedTargets(key string) []int32 {
	out := []int32{}
	for id := range e.ctx.positions {
		if hp, _, ok := e.ctx.HPInfoOf(id); ok && hp > 0 && e.ctx.HasState(id, key) {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// applySeedBurst 玉虚 151080 火葬：先对点选目标施放火种（4 回合，不消耗其他
// 目标的火种），随后对所有火种目标造成 formula 火伤；点选目标施放前血量
// 低于 hp_below%（66%）时再追加 extra_formula 火伤；结算完只消耗点选目标的
// 火种。
func (e *engine) applySeedBurst(def Effect) error {
	p := def.Params
	state, _ := effString(p, "state")
	if state == "" {
		state = "火种"
	}
	turns, _ := effInt(p, "turns")
	if turns <= 0 {
		turns = 4
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	selected := targets[0]
	base, err := e.formulaParam(p, "formula")
	if err != nil {
		return err
	}
	extraExpr, _ := effString(p, "extra_formula")
	// 「对目标施放火种」：无火种则挂上；已有火种则刷新持续回合（desc
	// 「有火种状态刷新火种持续回合」）。自燃 Linger 同步重置——否则旧
	// Linger 先到期会出现「图标还在、持续伤害没了」。
	seedFormula := e.fireSeedFormula(e.env.Caster)
	e.applyState(selected, state, turns, true, nil, nil,
		map[string]any{"__caster": float64(e.env.Caster)})
	e.dropSeedLingers(selected, state)
	if seedFormula != "" {
		e.ctx.AddLinger(LingerTick{Target: selected, Key: state, Rounds: turns,
			Formula: seedFormula, Scope: copyScope(e.env.Scope)})
	}
	// 「血量低于 66%」按施放前（AOE 结算前）血量判定。
	lowHP := false
	if below, ok := effFloat(p, "hp_below"); ok && below > 0 {
		if hp, maxHP, ok2 := e.ctx.HPInfoOf(selected); ok2 && maxHP > 0 {
			lowHP = int64(hp)*100 < int64(maxHP)*int64(below)
		}
	}
	for _, fid := range e.seedTargets(state) {
		e.emitDamage(fid, base, false)
	}
	if lowHP {
		if extraExpr != "" {
			if extra, err := e.evalFormula(extraExpr); err == nil && extra > 0 {
				e.emitDamage(selected, extra, false)
			}
		}
		// 低于 66%：追加伤害后消耗点选目标的火种（其它火种目标保持原状）；
		// 高于 66% 时火种保留并已刷新，desc「施放完后消耗掉目标的火种状态」
		// 只针对低血量分支。
		e.removeStateRows(selected, state)
		e.dropSeedLingers(selected, state)
	}
	return nil
}

// dropSeedLingers 移除某目标某火种类的自燃 Linger（火葬刷新/消耗共用）。
func (e *engine) dropSeedLingers(target int32, state string) {
	kept := e.ctx.Lingers[:0]
	for _, lt := range e.ctx.Lingers {
		if lt.Target == target && lt.Key == state {
			continue
		}
		kept = append(kept, lt)
	}
	e.ctx.Lingers = kept
}

// applyDamageTransfer 玉虚 152010 日月逆行：给自己挂「伤害转嫁」状态，记录
// 转嫁目标与剩余上限（公式值）；持续 turns 回合（desc「2回合内」），到期由
// tickLingers 清状态。真正转嫁在 emitDamage → transferByRiyue 消费。
func (e *engine) applyDamageTransfer(def Effect) error {
	p := def.Params
	state, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("damage_transfer 缺 state")
	}
	_ = state
	turns, _ := effInt(p, "turns")
	if turns <= 0 {
		turns = 2
	}
	capV := int64(0)
	if expr, ok := effString(p, "cap_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		capV = v
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	params := map[string]any{
		"__transfer_to":   float64(targets[0]),
		"__transfer_left": float64(capV),
		"__caster":        float64(e.env.Caster),
	}
	// 客户端状态表有两个键：riyuenixing_self（name「日月逆行技能」，
	// desc「此目标所受伤害会被转移」，挂在施法者自己身上）与
	// riyuenixing（name「日月逆行」，desc「对方所受伤害会转嫁给此目标」，
	// 挂在被转嫁的敌人身上）。旧实现只给施法者挂了「日月逆行」（显示成
	// 对方的状态文案），且敌人身上没有标记——用户 2026-12-03 反馈
	// 「日月逆行的状态目标选错了」。
	const selfKey = "日月逆行技能"
	if !e.ctx.HasState(e.env.Caster, selfKey) {
		e.applyState(e.env.Caster, selfKey, turns, false, nil, nil, params)
	}
	e.ctx.RemoveLinger(e.env.Caster, selfKey)
	e.ctx.AddLinger(LingerTick{Target: e.env.Caster, Key: selfKey, Rounds: turns})
	// 被转嫁目标标记（无参数：敌人受伤绝不能再转嫁出去）。
	if !e.ctx.HasState(targets[0], "日月逆行") {
		e.applyState(targets[0], "日月逆行", turns, true, nil, nil, nil)
	}
	e.ctx.RemoveLinger(targets[0], "日月逆行")
	e.ctx.AddLinger(LingerTick{Target: targets[0], Key: "日月逆行", Rounds: turns})
	return nil
}

// applyRecordedState 玉虚 153100 否极泰来：对 153090 记录（幸运）的目标按
// hit_chance（33%）逐个结算，命中者随机进入 states 中的一种状态，回合数按
// turns_by_grade（1~4 级 = 2/3/4/4）。
func (e *engine) applyRecordedState(def Effect) error {
	p := def.Params
	cands := []map[string]any{}
	if raw, ok := p["states"].([]any); ok {
		for _, x := range raw {
			switch v := x.(type) {
			case string:
				if v != "" {
					cands = append(cands, map[string]any{"state": v})
				}
			case map[string]any:
				if s, ok := effString(v, "state"); ok && s != "" {
					cands = append(cands, v)
				}
			}
		}
	}
	if len(cands) == 0 {
		return nil
	}
	turns, _ := effInt(p, "turns")
	if arr, ok := p["turns_by_grade"].([]any); ok && len(arr) > 0 {
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if f, ok := arr[idx].(float64); ok {
			turns = int32(f)
		}
	}
	if turns <= 0 {
		turns = 2
	}
	ch, _ := effFloat(p, "hit_chance")
	if ch <= 0 {
		ch = 33
	}
	for _, target := range e.ctx.LuckyTargets() {
		if hp, _, ok := e.ctx.HPInfoOf(target); ok && hp <= 0 {
			continue
		}
		if ch < 100 && rand.Intn(100) >= int(ch) {
			continue
		}
		pick := cands[rand.Intn(len(cands))]
		state, _ := effString(pick, "state")
		traits := effectTraits(pick)
		e.applyState(target, state, turns, true, traits, nil,
			map[string]any{"__caster": float64(e.env.Caster)})
		flag := ""
		if traitsHaveNoAct(traits) {
			flag = FlagNoAct
		}
		e.ctx.AddLinger(LingerTick{Target: target, Key: state, Rounds: turns, Flag: flag})
	}
	return nil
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
	case "random":
		// 裁决 1785「0.9~1.4 的随机物理伤害」：区间随机取值，不按血量插值。
		if hi <= lo {
			return lo, nil
		}
		return lo + rand.Int63n(hi-lo+1), nil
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
	// 泣血（121070）：desc「回复目标的数量等于伤害的目标数量」——用上一条
	// damage 的实际命中数覆盖 heal 段 target.count（不放大成固定 5 个）。
	//
	// ★ 2026-12-09 修正：原判据是 `LastDamageTargets > 0` 才覆盖 count，
	// 于是「一个敌人都没打中」时会跳过覆盖、heal 段按声明的 count=5
	// 照常治疗己方单位 —— 与 desc「回复数量 = 伤害数量」直接矛盾（伤害 0
	// 个就该回复 0 个），且这一凭空治疗让组流非空，把「打空」伪装成
	// 「有效施法」，客户端就会播一条落点指向空格的施法包。
	//
	// 正确口径：只要声明了 count_from_damage_targets，count 一律取上一条
	// damage 的实际命中数（含 0）。命中 0 时 heal 段目标数为 0 → 整段
	// 静默跳过，与基线「0 命中不发包」一致。
	if effBool(p, "count_from_damage_targets") {
		if m, ok := p["target"].(map[string]any); ok {
			m2 := make(map[string]any, len(m)+1)
			for k, v := range m {
				m2[k] = v
			}
			m2["count"] = float64(e.env.LastDamageTargets)
			p["target"] = m2
		}
	}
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
			pctAfter := battlePct(int32(hp)-int32(cost), maxHP)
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
		// max_targets_by_grade（睥睨天下 113030：客户端 desc 随机 2/3/4/5 个目标，
		// 每命中一个回 4%——回血倍数必须与随机目标数同源随级）。
		if arr, ok := p["max_targets_by_grade"].([]any); ok && len(arr) > 0 {
			idx := int(gradeFromID(e.env.SkillID)) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(arr) {
				idx = len(arr) - 1
			}
			if f, ok2 := arr[idx].(float64); ok2 && int64(f) > mult {
				mult = int64(f)
			}
		}
		e.emitHeal(e.env.Caster, int64(maxHP)*int64(math.Round(per*100))/100*mult, true)
		return nil
	}
	// 伤害转化治疗（星落：直接+持续伤害 30% 转己方血量最少单位）。
	// direct=false：转化回血不是「主动治疗技能」，满血时保留行（用户口径
	// 2026-12-03 只约束主动治疗不弹数字），落库由 applyPlan 钳制上限。
	if ratio, ok := effFloat(p, "ratio"); ok {
		amount := int64(math.Round(float64(e.env.DealtTotal) * ratio))
		if amount > 0 {
			for _, t := range targets {
				e.emitHeal(t, amount, false)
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
		// resource_mult_by_grade（怒发冲冠 113050：回血量=激怒值×0.5/0.55/0.6/0.65
		// 随技能等级，组级固定 0.65 会让低等级按满级回血）。
		if arr, ok := p["resource_mult_by_grade"].([]any); ok && len(arr) > 0 {
			idx := int(gradeFromID(e.env.SkillID)) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(arr) {
				idx = len(arr) - 1
			}
			if f, ok2 := arr[idx].(float64); ok2 {
				mult = f
			}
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
		// cond 通用闸（自焚 785/786 致死分支：cond.caster_dying=true 才走扩大
		// 3*3 + 效果+50% 的追加治疗段）；cond_state 是另一路状态条件。
		if !e.condPass(t, p["cond"]) {
			continue
		}
		// cond_state（相忘江湖元清散额外回复：目标带任一声明状态才吃该段）
		if !e.condStatePass(t, p["cond_state"]) {
			continue
		}
		amount := base
		if hasPerPos && perPositive > 0 {
			n := e.countStates(t, false)
			mult := 1 + perPositive*float64(n)
			// per_positive_cap：按正面状态数放大后的倍率封顶（春冰咒 132060
			// desc「回复 X*1~X*2」：per_positive=0.2 每增益 +20%，6 个增益本应
			// 2.2 倍，但 desc 明确上限 2 倍，故声明 cap=2.0）。仅声明时生效，
			// 131020 引毒术（desc 无上限「越多伤害越高」）不声明 cap，行为不变。
			if cap, ok := effFloat(p, "per_positive_cap"); ok && cap > 0 && mult > cap {
				mult = cap
			}
			amount = int64(math.Round(float64(amount) * mult))
		}
		healed := e.emitHeal(t, amount, true)
		// 如梦令（121100）联动：desc「当施法者的妙手回春技能产生效果时该状态
		// 的施法者获得相同的气血」——只在妙手回春（121010）实际回血后触发，
		// 回给该「如梦令」的施加者（冻结在状态 Params["__caster"]）。
		if healed > 0 && len(e.env.SkillID) >= 6 && e.env.SkillID[:6] == "121010" {
			if st := e.ctx.FindState(t, "如梦令"); st != nil {
				if caster := e.stateCaster(st); caster != 0 && caster != t {
					e.emitHeal(caster, healed, false)
				}
			}
		}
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
			e.recordLuckyMiss(target)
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
		e.applyState(target, state, turns, true, effectTraits(pick), nil, pick)
		// 定时状态必须登记到期（同 applyBuffDebuff 口径）：旧实现随机状态
		// 只发 50 不登记 Linger，状态永不到期（听天由命 3 回合失效）。
		// cannot_act 类状态（落魄）到期同步清 FlagNoAct。
		if turns > 0 {
			flag := ""
			if traitsHaveNoAct(effectTraits(pick)) {
				flag = FlagNoAct
			}
			e.ctx.AddLinger(LingerTick{Target: target, Key: state, Rounds: turns, Flag: flag})
		}
	}
	return nil
}

// effectTraits 候选状态声明的 traits（cannot_act / untargetable 等原语标签）。
func effectTraits(m map[string]any) []string {
	out := []string{}
	if arr, ok := m["traits"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// traitsHaveNoAct traits 是否含 cannot_act（无法行动）。
func traitsHaveNoAct(traits []string) bool {
	for _, t := range traits {
		if t == "cannot_act" {
			return true
		}
	}
	return false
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
			// no_stack：只刷新不叠层（传染 131090）。desc「获得目标身上的巫毒
			// 持续伤害效果，同时刷新这些状态的持续回合数」——已有该状态的单位
			// 只是续期；旧实现按通用 dot 叠层会把已有毒从 1 层叠到 2 层，
			// 真机实证每跳 589 变 1178（2026-12-03 录像 08-02-24 第 4 回合）。
			if !effBool(p, "no_stack") {
				lt.Layers += inc
			}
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
	// dot 数据声明的 traits 必须进状态表（邪视 interrupt_on_control 靠它
	// 在被控制时打断；旧实现传 nil，dot 上写的 trait 全部丢失）。
	e.applyState(target, key, turns, negative, effectTraits(p), nil, p)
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
	// transfer_to_caster（护持 133070）：把**施放者**冻结进状态参数——受击时
	// engine.env.Caster 是攻击者，转移回血必须回到施加者（真机 12-03 实证
	// 回血发给了攻击的怪 900002）。data 副本每次施法新解析，写入不落盘。
	if _, ok := p["transfer_to_caster"]; ok && p["__caster"] == nil {
		p["__caster"] = float64(e.env.Caster)
	}
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("缺 state")
	}
	// 如梦令（121100）：desc「当施法者的妙手回春技能产生效果时该状态的施法者
	// 获得相同的气血」——联动触发在 121010 的 heal 段，需要冻结上状态的人。
	// 护主（771/772）同理：代受伤害要落到挂状态的宠物身上，不能是当前攻击者。
	if (key == "如梦令" || effBool(p, "__freeze_caster")) && p["__caster"] == nil {
		p["__caster"] = float64(e.env.Caster)
	}
	turns, _ := effInt(p, "turns") // 缺省 = 永久（0）
	// turns_by_grade（护持 133070 等）：desc 回合数随技能等级变化（客户端 bout_last
	// 2/3/4），组级固定 turns 会压成同一值。数组下标 = 技能等级-1，越界首/末钳制
	// （与 value_by_grade 同款惯用法）。
	if arr, ok := p["turns_by_grade"].([]any); ok && len(arr) > 0 {
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if f, ok2 := arr[idx].(float64); ok2 && f >= 0 {
			turns = int32(f)
		}
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// cond_state 闸（木强则折 162040：迟缓只给已中「木强则折」的目标——与
	// desc「使目标进入木强则折和迟缓状态」同一次判定，避免两个 debuff 各自
	// 掷命中骰导致目标集合不一致；真机 2026-12-03 21:50 实证 4 vs 5）。
	if conds, ok := p["cond_state"]; ok {
		filtered := make([]int32, 0, len(targets))
		for _, t := range targets {
			if e.condStatePass(t, conds) {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
		if len(targets) == 0 {
			return nil
		}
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
	// layers_random_by_grade（祭剑 111030：连击 +1/+1~2/+1~2/+1~3/+1~3 随级；
	// 组级固定 [1,2] 会把 1 级抬成 1~2、满级压成 1~2）。数组下标 = 等级-1。
	if arr, ok := p["layers_random_by_grade"].([]any); ok && len(arr) > 0 {
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if pair, ok2 := arr[idx].([]any); ok2 && len(pair) == 2 {
			loF, _ := pair[0].(float64)
			hiF, _ := pair[1].(float64)
			if hiF < loF {
				hiF = loF
			}
			layers = int32(loF) + int32(rand.Intn(int(hiF)-int(loF)+1))
		}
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
	// attr_negative（挑衅 133080）：desc「降低目标攻击力」——skill_engine 不支持
	// 前导负号（见 skill_engine.go 头注释），数据用正公式 + 本标记表达降值。
	// 只对显式声明 attr_negative 的效果生效，不改变其他 buff/debuff 口径。
	if effBool(p, "attr_negative") && attrValue > 0 {
		attrValue = -attrValue
	}
	// heal_down_pct_formula（醉生 173 desc「受治疗效果降低 0.5^(境界-5)*50%」）：
	// 按施法时属性快照求值为整数百分比，冻结进 heal_down_pct 供 emitHeal 消费
	// （后者只读数字，不改通用治疗咽喉）。
	if expr, ok := effString(p, "heal_down_pct_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return fmt.Errorf("heal_down_pct_formula 求值失败: %w", err)
		}
		p["heal_down_pct"] = float64(v)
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
		// 状态互斥闸（明鉴 block_stealth vs 隐身 stealth）：整目标跳过，避免
		// 被拒状态仍登记 Linger/52 行造成客户端幽灵图标（applyState 兜底只拦
		// 状态表与 50 行，此处拦住后续所有副作用）。
		if e.blockedByState(target, traits) {
			continue
		}
		// 逐目标命中（hit_chance_formula 依赖目标抗性，必须逐目标求值；静态
		// hit_chance 无声明时恒真）——旧实现在整批层面掷一次，群体 debuff
		// 要么全中要么全不中。未命中按 153090 幸运记录。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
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
		// pct（通用百分比属性修正：水牢 3415/3425 desc「速度下降20%/40%」，
		// 瞩目 6111「攻击、强法均提升20%」= attr 数组）——按目标当前该属性值
		// 取百分比增量，负值即降低。只在显式声明 pct 时生效。**累加**到 value/
		// value_formula 之上（异物 773 护盾「防御提升771点外加当前防御25%」
		// 需要固定值 + 百分比同时生效）。
		if pv, ok := effFloat(p, "pct"); ok {
			switch av := p["attr"].(type) {
			case string:
				if cur, ok3 := e.ctx.AttrOf(target, av); ok3 {
					attrs[av] += int32(math.Round(float64(cur) * pv / 100))
				}
			case []any:
				for _, x := range av {
					if s, ok2 := x.(string); ok2 {
						if cur, ok3 := e.ctx.AttrOf(target, s); ok3 {
							attrs[s] += int32(math.Round(float64(cur) * pv / 100))
						}
					}
				}
			}
		}
		// 破甲型：无 value 且**无 value_formula** 时按 iAttack*5%×层数（破甲 111040
		// _why 权威口径）；有 value_formula 的效果（挑衅 133080）必须用公式值，
		// 否则本兜底会把已算好的降攻覆盖成正的 atk*5%（133 保真 P0）。
		_, hasValue := effFloat(p, "value")
		_, hasFormula := effString(p, "value_formula")
		if !hasValue && !hasFormula {
			if attr, ok := effString(p, "attr"); ok && attr == "iAttack" {
				if atk, ok2 := e.ctx.AttrOf(target, "iAttack"); ok2 {
					baseAtk := int64(atk)
					// 已有破甲状态时沿用首次记录的基础攻击力，避免把上一层的
					// 加成当成基础值造成指数放大。
					if cur := e.ctx.FindState(target, key); cur != nil {
						if b, ok3 := effInt(cur.Params, "__base_atk"); ok3 && b > 0 {
							baseAtk = int64(b)
						}
					}
					attrs[attr] = int32(math.Round(float64(baseAtk) * 0.05 * float64(curLayers)))
					p["__base_atk"] = float64(baseAtk)
				}
			}
		}
		// hp_max_percent（热血沸腾/一夫当关/宿敌）：上限提升量 + 可选施放即回血
		pctv, hasPct := effFloat(p, "hp_max_percent")
		// hp_max_percent_by_grade（一夫当关 133060）：desc 20/22/24/26 随级，
		// 组级固定值会压成同一百分比（低等级按 26% 超发、高等级少发）。
		if arr, ok := p["hp_max_percent_by_grade"].([]any); ok && len(arr) > 0 {
			idx := int(gradeFromID(e.env.SkillID)) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(arr) {
				idx = len(arr) - 1
			}
			if f, ok2 := arr[idx].(float64); ok2 {
				pctv, hasPct = f, true
			}
		}
		var healOnApply int64
		if hasPct && pctv > 0 {
			_, maxHP, ok2 := e.ctx.HPInfoOf(target)
			if !ok2 || maxHP <= 0 {
				return fmt.Errorf("hp_max_percent 无血量上限")
			}
			// 重施滚动防护：HPInfo 的 maxHP 已叠加本状态 iHpMax 增量（E-F），
			// 直接用会按"提升后的上限"再算一次、越施越大；减去增量回到基础上限。
			baseMax := maxHP
			if d := e.ctx.StateAttrMods(target)["iHpMax"]; d > 0 {
				baseMax = maxHP - int32(d)
			}
			add := int64(baseMax) * int64(pctv) / 100
			attrs["iHpMax"] = int32(add)
			if effBool(p, "heal_on_apply") {
				healOnApply = add
			}
		}
		e.applyState(target, key, turns, negative, traits, attrs, p)
		// 80 变身：状态名命中变身表时，同组追加一条「变身」命令并登记，
		// 供回合到期 / 战斗结束时还原（fight_shape.go）。
		// 客户端 set_resid 完全依赖这里下发的 res_id，缺这一步技能形象不变。
		e.applyShapeChange(target, key)
		// heal_on_apply 必须在 applyState 之后：上限增量先进状态，emitHeal 的
		// hpPercentAfter 才按新上限算（否则满血目标被旧上限钳成 0 回血）。
		if healOnApply > 0 {
			e.emitHeal(target, healOnApply, true)
		}
		// 层数记录（祭剑 layers_random / 风怒 stack_on_recast / 破甲）
		if st := e.ctx.FindState(target, key); st != nil {
			st.Layers = curLayers
			// 按级结算参数固化（通用，数据驱动）：凡声明 *_by_grade 数组的参数，
			// 挂状态时把当级标量写进 Params（如 mp_cost_up/reflect_pct），后续
			// 引擎只读标量，不需要知道技能/状态名。
			// drain 归还（refund_drain_pct：逆境等「状态消失归还所扣法力X%」）：
			// drain 段按目标记录吞噬量，这里按声明比例写入该目标专属参数副本
			//（多目标共享同一 params map 会串值，必须复制）。
			var np map[string]any
			ensure := func() map[string]any {
				if np == nil {
					np = make(map[string]any, len(p)+4)
					for k, v := range p {
						np[k] = v
					}
				}
				return np
			}
			for k, v := range p {
				if !strings.HasSuffix(k, "_by_grade") {
					continue
				}
				arr, ok := v.([]any)
				if !ok || len(arr) == 0 {
					continue
				}
				idx := int(gradeFromID(e.env.SkillID)) - 1
				if idx < 0 {
					idx = 0
				}
				if idx >= len(arr) {
					idx = len(arr) - 1
				}
				ensure()[strings.TrimSuffix(k, "_by_grade")] = arr[idx]
			}
			if pct, ok := effFloat(p, "refund_drain_pct"); ok && pct > 0 && e.env.DrainByTarget != nil {
				if d := e.env.DrainByTarget[target]; d > 0 {
					ensure()["refund_mp"] = float64(d) * pct / 100
				}
			}
			// mp_shield_chance_formula（通用 545 化灵「受击时 X% 几率法力抵伤」）：
			// 挂状态时按持有者属性快照求值固化，emitDamage 的 applyMPShield 每次
			// 受击只读 __mp_shield_chance，不重复求值公式。
			if expr, ok := effString(p, "mp_shield_chance_formula"); ok && expr != "" {
				if v, err := evalSkillExpr(expr, e.env.Scope); err == nil {
					ensure()["__mp_shield_chance"] = float64(v)
				}
			}
			if np != nil {
				st.Params = np
			}
			// 层数变化必须发 52（客户端 desc_ex「冲盈叠加层数：%s」/风怒层数）。
			// 注意：**不能把 52 参数合并进 50 状态行**——builder 对带 Params 的
			// AddonRow 只发 52 不发 50，合并会吞掉首挂状态行（真机 2026-12-03
			// 21:05 实证：冲盈/隐身/太上法身只有 52 无 50，客户端图标不显示）。
			// 只在数据声明了层数语义（stack_on_recast / max_layers）时发独立
			// 52 行；普通 buff（雪衣隐身/镜天/xuli）保持单条 50。
			if curLayers > 0 && (stackOnRecast || hasMaxLayers) {
				if wire, ok := statusWireKey(key); ok {
					e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Params: []int32{curLayers}})
				}
			}
		}
		// 15 属性行已由 applyState 统一下发（含权威上限/百分比）。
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
					// 即时治疗（露华引等）属于主动治疗：满血不显示治疗量
					// （用户口径 2026-12-03）。
					e.emitHeal(target, int64(v), true)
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
			// 苦行 132/133 desc「免伤总量达到 X 后消失」是**单池**：多目标（自己+灵兽）
			// 或重复施放只覆盖不累加，否则总量按目标数翻倍（133 保真 E-E）。
			pool.Amount = int64(v)
		}
		// 定时 buff 统一登记到期 linger（heal_from_value 路径上面已自带）：
		// 旧实现普通 buff（雪衣 隐身 / 固脉 / 金仙阵等 attr、纯状态类）只
		// applyState 不登记 linger——tickLingers 永远扫不到，状态**永不到期**
		//（隐身/封印 turns=2 实际永久，2026-12-02 录像取证修复）。turns=0
		// 仍视为永久不登记；到期标记清理走 RecomputeFlags（状态表权威）。
		// 破甲（111040）：每回合 +1 层由 tickLingers 的 LayerUp 驱动；状态本身
		// 可永久（turns=0），但必须登记 Linger 才会进回合末推进。
		layerUp, _ := effInt(p, "layer_up_per_turn")
		if (turns > 0 || layerUp > 0) && !effBool(p, "heal_from_value") {
			lt := LingerTick{Target: target, Key: key, Rounds: turns}
			// 除秽（629/630）每回合概率驱散：value_formula 按施法时属性快照
			// 冻结进 Scope（与 dot 的 __base 同口径，境界变化不追溯）。
			for _, t := range traits {
				if t == "dispel_per_turn" {
					lt.Scope = copyScope(e.env.Scope)
					break
				}
			}
			if layerUp > 0 {
				lt.LayerUp = true
				if lt.Rounds <= 0 {
					lt.Rounds = 99
				}
			}
			// 玉虚 151020 火种：无论由留种钩子还是 151030/151040 的 debuff 段
			// 挂上，都必须带自燃公式；否则状态可见但不跳伤（真机 2026-12-03
			// 实证：火种无持续伤害、直线 3 火种也不触发）。
			if key == "火种" {
				if f := e.fireSeedFormula(e.env.Caster); f != "" {
					lt.Formula = f
					lt.Scope = copyScope(e.env.Scope)
				}
			}
			e.ctx.AddLinger(lt)
		}
		// on_death 携带（尸爆/玄火针）：登记时冻结施法者属性快照到 __scope，
		// 死亡触发时公式按施法者属性求值（尸爆伤害来自施法者而非尸体）
		if _, hasOD := p["on_death"]; hasOD && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		// 元清散（163040）的施法/受击回血公式同样在挂状态时冻结施法者属性快照
		// （受击时 engine.env.Caster 是攻击者，不能按攻击者属性回血）。
		if _, hasCH := p["on_cast_heal_formula"]; hasCH && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		if _, hasHH := p["on_hit_heal_formula"]; hasHH && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		// 水镜（121020）固定值减伤 / 迷惑（123070）受击反伤的公式同样按施加者
		// 属性求值（受击时 env.Caster 是攻击者），挂状态时冻结快照。
		if _, hasRV := p["reduce_value_formula"]; hasRV && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		if _, hasOH := p["on_hit_damage_formula"]; hasOH && p["__scope"] == nil {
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
			e.recordLuckyMiss(target)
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
		lt := LingerTick{Target: target, Key: key, Rounds: turns, Flag: FlagNoAct}
		// 每回合按血量上限比例回血（玉虚 153070 请君入梦：10%）。
		if hpm, ok := effFloat(p, "heal_pct_max"); ok && hpm > 0 {
			lt.HealPctMax = hpm
		}
		e.ctx.AddLinger(lt)
	}
	return nil
}

// tauntStateKeys 已知的嘲讽类状态键：嘲讽本身 + 玉虚宫三个具名指向状态
// （info_fight_status：金刚指/怒雷指/神目 的 desc 均为「有害法术必须指向此
// 状态的施放者」）。recomputeFlags 按集合判定，避免具名状态被误清标记。
var tauntStateKeys = []string{"嘲讽", "金刚指", "怒雷指", "神目", "仇恨"}

// applyTaunt 嘲讽/仇恨（睥睨天下/一夫当关/一线斩/十字斩/挑衅/金刚指/怒雷指/
// 神目）：状态 + FlagTaunted + tauntBy 强制目标改向（enemyTurn 消费）。
//
// 默认状态键「嘲讽」；数据可声明 state 覆盖（玉虚宫 152050/152080/152090 用
// 客户端 info_fight_status 的三个具名状态，法天象地/显圣真身按该键刷新）。
// 同时支持 attr/value_formula/attr_negative（金刚指降攻击、怒雷指降强四属性），
// 与 buff/debuff 同口径写入状态属性并发 15 行——避免同键再挂一条 debuff
// 触发客户端 W5「同组重复挂同一状态」。
func (e *engine) applyTaunt(def Effect) error {
	p := def.Params
	turns, ok := effInt(p, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("taunt 缺 turns 或非正数")
	}
	key, _ := effString(p, "state")
	if key == "" {
		key = "嘲讽"
	}
	// 属性降值（可选）：value_formula 优先，其次 value；attr_negative 表达降值。
	attrValue := int64(0)
	if expr, ok := effString(p, "value_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		attrValue = v
	} else if v, ok := effFloat(p, "value"); ok {
		attrValue = int64(v)
	}
	if effBool(p, "attr_negative") && attrValue > 0 {
		attrValue = -attrValue
	}
	attrs := map[string]int32{}
	if attrValue != 0 {
		switch av := p["attr"].(type) {
		case string:
			attrs[av] = int32(attrValue)
		case []any:
			for _, x := range av {
				if s, ok := x.(string); ok {
					attrs[s] = int32(attrValue)
				}
			}
		}
	}
	var traits []string
	if tr, ok := p["traits"].([]any); ok {
		for _, x := range tr {
			if s, ok := x.(string); ok && s != "cannot_act" {
				traits = append(traits, s)
			}
		}
	}
	targets := e.targetsOf(def)
	for _, target := range targets {
		// hit_chance_formula（乱眼 3615 等几率嘲讽）：通用逐目标命中闸。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		e.applyState(target, key, turns, true, traits, attrs, p)
		e.ctx.SetTaunt(e.env.Caster, target)
		e.ctx.SetFlag(target, FlagTaunted)
		for k, v := range attrs {
			e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: k, Value: v})
		}
		e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns, Flag: FlagTaunted})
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
	total := int32(0)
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
		total += removed
	}
	e.env.LastRemoved = total
	return nil
}

// applyRemoveState 定点清除指定状态（河洛 123030 无妄：desc「将己方目标从中邪
// 状态中释放出来」——只解中邪，不能像 purge 那样把其它负面一并清掉）。
// applyHPCost 施法自损（魔族 171/172 毁劫「消耗气血上限35%/50%」、174/175/189/190
// 「消耗气血上限30%」）：对施法者直接扣血，不走减伤/护盾。数据声明 pct 或 formula。
// free_cost_next（血影/业火「下一次沸血/焚魄不消耗血量」）：携带该 trait 的状态
// 使本次自损归零并被消耗——纯 trait 驱动，不认技能 id。
func (e *engine) applyHPCost(def Effect) error {
	for _, st := range e.ctx.StatesOf(e.env.Caster) {
		for _, tr := range st.Traits {
			if tr == "free_cost_next" {
				e.removeStateRows(e.env.Caster, st.Key)
				return nil
			}
		}
	}
	hp, maxHP, ok := e.ctx.HPInfoOf(e.env.Caster)
	if !ok || maxHP <= 0 || hp <= 0 {
		return nil
	}
	var cost int64
	if fm, ok2 := effString(def.Params, "formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		cost = v
	} else if pct, ok2 := effFloat(def.Params, "pct"); ok2 && pct > 0 {
		cost = int64(maxHP) * int64(pct) / 100
	}
	if cost <= 0 {
		return nil
	}
	if cost > int64(hp) {
		cost = int64(hp)
	}
	delta := -int32(cost)
	pct, ok3 := e.hpPercentAfter(e.env.Caster, delta)
	e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: delta, Kind: "hp", Hit: true})
	if ok3 {
		e.g.Percents = append(e.g.Percents, PercentRow{Target: e.env.Caster, Prop: "iHpPercent", Value: pct})
	}
	if pct == 0 {
		e.env.SelfDying = true
	}
	return nil
}

// applyMPToHP 法力转气血（魔族 192 幻血 desc「将当前法力1:1转化成气血，最多
// 转化 X 的法力」）：消耗 min(当前法力, max_formula) 并等量回血。通用原语。
func (e *engine) applyMPToHP(def Effect) error {
	mp, _, ok := e.ctx.MPInfoOf(e.env.Caster)
	if !ok || mp <= 0 {
		return nil
	}
	take := int64(mp)
	if fm, ok2 := effString(def.Params, "max_formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		if v < take {
			take = v
		}
	}
	if take <= 0 {
		return nil
	}
	e.emitMP(e.env.Caster, -take)
	if pct, ok3 := e.hpPercentAfter(e.env.Caster, int32(take)); ok3 {
		e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: int32(take), Kind: "hp", Hit: true})
		e.g.Percents = append(e.g.Percents, PercentRow{Target: e.env.Caster, Prop: "iHpPercent", Value: pct})
	}
	return nil
}

// applyMPCost 施法自损法力（魂族 475 易灵「消耗自身法力上限20%」）：通用原语，
// 数据声明 pct 或 formula；按当前法力封顶，不致死。
func (e *engine) applyMPCost(def Effect) error {
	mp, maxMP, ok := e.ctx.MPInfoOf(e.env.Caster)
	if !ok || mp <= 0 {
		return nil
	}
	var cost int64
	if fm, ok2 := effString(def.Params, "formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		cost = v
	} else if pct, ok2 := effFloat(def.Params, "pct"); ok2 && pct > 0 && maxMP > 0 {
		cost = int64(maxMP) * int64(pct) / 100
	}
	if cost <= 0 {
		return nil
	}
	if cost > int64(mp) {
		cost = int64(mp)
	}
	e.emitMP(e.env.Caster, -cost)
	return nil
}

// applyMPHealPctOfDamage 按本计划已造成伤害的比例为施法者回蓝（魂族 468/472
// 「回复所造成伤害50%/30%的法力」）。通用原语，消费 env.DealtTotal。
func (e *engine) applyMPHealPctOfDamage(def Effect) error {
	pct, ok := effFloat(def.Params, "pct")
	if !ok || pct <= 0 || e.env.DealtTotal <= 0 {
		return nil
	}
	v := int64(float64(e.env.DealtTotal) * pct / 100)
	if v <= 0 {
		return nil
	}
	for _, t := range e.targetsOf(def) {
		e.emitMP(t, v)
	}
	return nil
}

// applyClearStates 清除目标全部状态（显圣 6365 desc「清除自身所有状态」）：
// 通用原语——目标声明决定范围，引擎不认技能 id/状态名。
func (e *engine) applyClearStates(def Effect) error {
	for _, t := range e.targetsOf(def) {
		keys := make([]string, 0, 8)
		for _, st := range e.ctx.StatesOf(t) {
			keys = append(keys, st.Key)
		}
		for _, k := range keys {
			e.removeStateRows(t, k)
		}
	}
	return nil
}

// applyCallRandomOwned 从施法者已学技能里随机挑一个声明组并执行其效果（显圣
// 6365 desc「随机触发一个自身有的威慑或保佑技能」）。groups 按前缀匹配；
// trigger 外壳只取 effects（随机触发不再掷自身几率）。纯数据驱动，无技能分支。
func (e *engine) applyCallRandomOwned(def Effect) error {
	var groups []string
	switch gv := def.Params["groups"].(type) {
	case string:
		groups = []string{gv}
	case []any:
		for _, x := range gv {
			if s, ok := x.(string); ok && s != "" {
				groups = append(groups, s)
			}
		}
	}
	if len(groups) == 0 {
		return nil
	}
	data, err := LoadSkillData()
	if err != nil {
		return nil
	}
	pool := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, sid := range e.ctx.PassivesOf(e.env.Caster) {
		matched := false
		for _, g := range groups {
			if sid == g || strings.HasPrefix(sid, g) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		info, resolved := summonSkillDataLookup(data, sid)
		if info == nil || resolved == "" || seen[resolved] {
			continue
		}
		seen[resolved] = true
		pool = append(pool, resolved)
	}
	if len(pool) == 0 {
		return nil
	}
	pick := pool[rand.Intn(len(pool))]
	var exec []Effect
	for _, d := range data.EffectDefsOf(pick) {
		if d.Type == "trigger" {
			if td := parseTriggerDef(d, pick); td != nil {
				exec = append(exec, td.Effect...)
			}
			continue
		}
		exec = append(exec, d)
	}
	if len(exec) == 0 {
		return nil
	}
	env := *e.env
	env.SkillID = pick
	return runEffectDefs(e.ctx, e.g, exec, &env)
}

func (e *engine) applyRemoveState(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok || key == "" {
		return fmt.Errorf("remove_state 缺 state")
	}
	for _, target := range e.targetsOf(def) {
		e.removeStateRows(target, key)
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
		// hit_chance_formula（隐身 3145「有X%几率脱离控制」）：通用逐目标命中闸。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		removed := int32(0)
		if hasNamed {
			for _, x := range named {
				if s, ok := x.(string); ok {
					if e.removeStateRows(target, s) {
						removed++
					}
				}
			}
		} else {
			// count<0 吞全部正面；count>0 清除最多 count 个正面（异物 788/789
			// 借花献佛「最多1/2个增益」、794/795 嫁祸「最多1/2个负面」按
			// purge 走负向，本分支覆盖正向）。旧实现只处理 count<0，count=3
			// 的声明完全无效。
			for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
				if s.Negative {
					continue
				}
				if count >= 0 && removed >= count {
					break
				}
				if e.removeStateRows(target, s.Key) {
					removed++
				}
			}
		}
		e.env.LastRemoved += removed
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
	// 骷髅/灵魂是客户端可见的资源数（命令 75/74）：消耗后必须回写，否则图标
	// 停在消耗前的数量（万虫蛊「消耗所有骷髅」、圣巫「消耗 2 灵魂」同理）。
	// 数量走 74/75（castPlan 收尾统一发），这里只打脏标记，严禁走 50/52。
	syncResourceRows := func() {
		switch res {
		case "skull":
			e.ctx.MarkSkullDirty()
		case "soul":
			e.ctx.MarkSoulDirty()
		case "蓄锐":
			// 蓄锐是客户端可见的 50/52 状态值（玄牝之门清零后必须发 52=0）。
			if e.env != nil {
				emitXuruiRow(e.g, e.env.Caster, e.ctx.ResourceOf(e.env.Caster, "蓄锐"))
			}
		}
	}
	if effBool(p, "spend_all") {
		e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
		syncResourceRows()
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
		syncResourceRows()
		return nil
	}
	// spend-all 形态（amount=999）
	e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
	syncResourceRows()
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
	total := int64(0)
	for _, target := range e.targetsOf(def) {
		if !e.condPass(target, def.Params["cond"]) {
			continue
		}
		total += e.emitMP(target, v)
	}
	// 上善（161100）：「总回复量计入蓄锐统计中」——施法者学了 161020 时，
	// 本次实际回复总量入账（与 161020「消耗法力」口径的差异见待拍板清单）。
	if total > 0 && e.env != nil && e.env.Caster != 0 && e.hasPassive(e.env.Caster, "161020") {
		emitXuruiRow(e.g, e.env.Caster, e.ctx.AddXurui(e.env.Caster, total))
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
		// 尸爆 131100：desc「尸爆状态下无法复活」。状态在死亡清场时已被移除，
		// 故查独立标记（cleanupDead 打标），而不是查状态表。
		if e.ctx.BlockRevive(target) {
			continue
		}
		e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: "die", Clear: true})
		healed := e.emitHeal(target, v, true)
		// 化魄（132080）条件①：用本系技能复活一个单位 → +1 灵魂。
		// 只在尸体真的被拉回（emitHeal 有实际治疗）时入账，尸爆禁复活/无效目标
		// 不发。复用 awardSkulls 的"入账 + 脏标记"模式，命令 74 由 castPlan 收尾发。
		if healed > 0 && e.hasPassive(e.env.Caster, "132080") {
			e.ctx.AddResource(e.env.Caster, "soul", 1)
			e.ctx.MarkSoulDirty()
		}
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
	var v int64
	if pct, ok2 := effFloat(p, "absorb_pct_of_damage"); ok2 && pct > 0 {
		// absorb_pct_of_damage（异物 801/802 反馈/百川归海「为主人增加一个
		// 吸收造成伤害 50% 的护盾」）：吸收池 = 本计划已造成伤害 × pct%。
		v = e.env.DealtTotal * int64(pct) / 100
	} else {
		if !ok {
			return fmt.Errorf("shield 缺 absorb_formula/formula")
		}
		vv, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		v = vv
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	healPct, _ := effFloat(p, "heal_pct_on_end")
	pool := &shieldPool{
		Key:          key,
		Members:      map[int32]bool{},
		Amount:       int64(v),
		HealPctOnEnd: int64(healPct),
		PhysicalOnly: effBool(p, "physical_only"),
		OnBreakRain:  effBool(p, "on_break_rain"),
		formula:      expr,
		scope:        copyScope(e.env.Scope),
		caster:       e.env.Caster,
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
		// 52 状态属性：客户端用 param_list 填充 desc_ex 占位符（蚩尤之力
		// desc_ex「星图效果：免伤上限增加%s」；只发 50 时 %s 为空，用户看不到
		// 吸收上限）。参数 = 本次吸收上限（desc 语义为"上限"，不随消耗变化）。
		if wire, ok := statusWireKey(key); ok && v > 0 {
			e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire,
				Params: []int32{int32(v)}})
		}
		// applyState 只发 50 行、不登记 Linger；不补这条，护盾会一直留在
		// 吸收池里（turns 到期永不清池），且 desc「3 回合到期」无法表达。
		// Formula 为空 → tickLingers 只把它当纯状态到期，不跳伤/跳血；
		// 到期分支按 key 找到 shieldPool 调 expirePool（不触发 on_break_rain）。
		if turns > 0 {
			e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns})
		}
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
	// 灵魂数走命令 74（castPlan 收尾统一发）：入账后打脏标记，严禁走 50/52。
	syncGain := func(n int32) {
		if res == "soul" && n > 0 {
			e.ctx.MarkSoulDirty()
		}
	}
	if effBool(p, "gain_rage_full") {
		e.ctx.AddResource(e.env.Caster, res, e.ctx.ResourceCap(e.env.Caster, res))
		syncGain(e.ctx.ResourceCap(e.env.Caster, res))
		return nil
	}
	if effBool(p, "amount_from_value") {
		e.ctx.AddResource(e.env.Caster, res, int32(e.env.LastValue))
		syncGain(int32(e.env.LastValue))
		return nil
	}
	// amount_formula（九方 113100：desc「自己获得 #f[(iQianghuo+3273)*2.5] 激怒值」
	// ——taunt 不产生 LastValue，amount_from_value 会恒取 0；显式公式取值）。
	if expr, ok := effString(p, "amount_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		e.ctx.AddResource(e.env.Caster, res, int32(v))
		syncGain(int32(v))
		return nil
	}
	amount, ok := effInt(p, "amount")
	if !ok {
		return fmt.Errorf("gain 缺 amount/amount_from_value/gain_rage_full")
	}
	e.ctx.AddResource(e.env.Caster, res, amount)
	syncGain(amount)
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
		if add < 0 {
			// 负值 = 重置（众妙之门 162080「重置目标单位所有技能的冷却回合数」）：
			// AddCDAll 静默改 CD 表、不发 42 通知 → 客户端显示不刷新（真机
			// 2026-12-03 21:50 实证：众妙之门施放后没有任何 42 行）。改为按
			// 技能表逐主动技能 SetCD(0)，SetCD 会登记 42 待发通知。
			e.resetActiveCDs(fid)
			continue
		}
		e.ctx.AddCDAll(fid, add)
		// AddCDAll 只改「已登记 CD 键」：目标从未施放过的主动法术不会 +add
		// （desc「所有主动法术冷却回合数+2」不满足）。按单位技能表补齐未登记
		// 的主动技能 CD（玄之又玄 162050）。
		if add > 0 {
			e.ensureActiveCDsRegistered(fid, add)
		}
	}
	return nil
}

// resetActiveCDs 重置单位技能表里全部主动技能 CD 为 0（众妙之门 162080），
// 逐个 SetCD 以登记 42 待发通知——只改 CD 表不发 42，客户端 CD 显示不会变。
func (e *engine) resetActiveCDs(fid int32) {
	if e.ctx.src == nil {
		return
	}
	skills, ok := e.ctx.src.SkillList(fid)
	if !ok {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if len(sid) < 6 {
			continue
		}
		info := data.ByID[sid]
		if info == nil || info.Passive {
			continue
		}
		e.ctx.SetCD(fid, sid, 0)
	}
}

// ensureActiveCDsRegistered 给单位技能表里**尚未登记 CD** 的主动技能补登记
// 初始 CD（=delta），让 AddCDAll 的「所有主动法术 +N」语义成立（玄之又玄
// 162050 desc「使他的所有主动法术冷却回合数+2」；旧实现只改已登记键）。
func (e *engine) ensureActiveCDsRegistered(fid int32, delta int32) {
	if e.ctx.src == nil {
		return
	}
	skills, ok := e.ctx.src.SkillList(fid)
	if !ok {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if len(sid) < 6 {
			continue
		}
		info := data.ByID[sid]
		if info == nil || info.Passive {
			continue
		}
		if _, has := e.ctx.CDLeft(fid, sid); has {
			continue
		}
		e.ctx.SetCD(fid, sid, delta)
	}
}

// applyCDSetGroup cd_set_group 效果（圣巫 132090/132100 CD 联动）：
// 按 6 位组前缀从技能目录取出全部 7 位技能 id，给目标逐个 SetCD(rounds)。
// 复用 SetCD→cdNotice→sendPendingCDs 链路，命令 42 自动同步给客户端。
// 数据声明：{"type":"cd_set_group","skill":"132090","scope":"allies",
//
//	"exclude_caster":true,"rounds":8}
func (e *engine) applyCDSetGroup(def Effect) error {
	p := def.Params
	skill, ok := effString(p, "skill")
	if !ok || len(skill) < 6 {
		return fmt.Errorf("cd_set_group 缺 skill/6 位组前缀")
	}
	rounds, hasRounds := effInt(p, "rounds")
	if !hasRounds || rounds <= 0 {
		return fmt.Errorf("cd_set_group 缺 rounds 或非正数")
	}
	group := skill[:6]
	// 目标集合：scope=allies 用本方全体（exclude_caster 再由 targetSpec 过滤），
	// scope=caster/self 仅施法者，缺省回落到效果级/组级 target 声明。
	var ids []int32
	switch scope, _ := effString(p, "scope"); scope {
	case "allies", "ally":
		// 本方所有单位（含尸体）：回魂咒 desc「本方所有人」须覆盖同一效果流内
		// 刚被 revive 的单位——其血量行尚未 applyPlan 落库，resolveTargets 的
		// alive 过滤会把它当尸体排除，导致 CD 联动漏掉被复活者（132100 实测）。
		// 尸体上 CD 无害（死亡单位不施法），且「所有人」字面含尸体。
		for id, u := range e.ctx.positions {
			if u.force != 1 {
				continue
			}
			if effBool(p, "exclude_caster") && id == e.env.Caster {
				continue
			}
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	case "caster", "self":
		ids = []int32{e.env.Caster}
	default:
		ids = e.targetsOf(def)
	}
	if len(ids) == 0 {
		return nil
	}
	data, err := LoadSkillData()
	if err != nil {
		return fmt.Errorf("cd_set_group 读技能表: %w", err)
	}
	// CD 表键是完整 7 位技能 id：按组前缀收集各级，逐个写入（未施放过的
	// 队友 cds 表无该键，AdjustCDByGroup 改不到，必须 SetCD 新建）。
	sids := make([]string, 0, 4)
	for id := range data.ByID {
		if len(id) >= 7 && id[:6] == group {
			sids = append(sids, id)
		}
	}
	sort.Strings(sids)
	if len(sids) == 0 {
		return fmt.Errorf("cd_set_group 组 %s 无技能 id", group)
	}
	for _, fid := range ids {
		for _, sid := range sids {
			e.ctx.SetCD(fid, sid, int32(rounds))
		}
	}
	return nil
}

// refreshLingerRounds 同步刷新同 (target,key) 的全部 Linger 剩余回合。
// 状态表 Turns 与 50 行 bout 刷新不代表 Linger 寿命刷新——tickLingers 只认
// Rounds；清源咒（132040）刷新雨泽咒/露华引、传染刷新源（131090）都走这里。
func (e *engine) refreshLingerRounds(target int32, key string, turns int32) {
	for i := range e.ctx.Lingers {
		lt := &e.ctx.Lingers[i]
		if lt.Target == target && lt.Key == key {
			lt.Rounds = turns
		}
	}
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
					// 50 行 bout 与服务端状态表刷新后，Linger 的实际寿命必须
					// 同步重置——否则客户端显示 4 回合、HOT 却按旧 Rounds
					// 提前停跳（清源咒 132040 刷新雨泽咒/露华引）。
					e.refreshLingerRounds(target, key, turns)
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
	// states（可选）：只解除声明状态名的「不可选中」状态（昭明散 163090
	//「使对方范围内所有目标隐身单位现身」——只解「隐身」，封印（seal）虽也带
	// untargetable 但不能被昭明散解除）；未声明则保持旧口径（清全部 untargetable）。
	only := map[string]bool{}
	if arr, ok := def.Params["states"].([]any); ok {
		for _, x := range arr {
			if s, ok2 := x.(string); ok2 && s != "" {
				only[s] = true
			}
		}
	}
	for _, target := range e.targetsOf(def) {
		for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
			if !s.hasTrait("untargetable") {
				continue
			}
			if len(only) > 0 && !only[s.Key] {
				continue
			}
			e.removeStateRows(target, s.Key)
		}
	}
	return nil
}

// applyCopyState copy_state 效果（传染 131090）：把源目标（点选目标 =
// targets[0]）身上的持续伤害状态复制给范围内其它目标，并刷新回合数。
//
// 数据声明：
//
//	{"type":"copy_state","states":["蝎子蛊","钻心蛊"],"refresh_source":true}
//
// states 用**状态集合**而不是单一 "state"：desc 的「巫毒持续伤害效果」是类别，
// 131 系里真实存在并发跳伤的状态只有蝎子蛊/钻心蛊；旧数据写 "巫毒" 在
// statusmap 里没有对应状态键，等于整条效果空转（131090 零生效根因）。
// refresh_source=true 时源目标自身也刷回原始回合（desc「同时刷新这些状态的
// 持续回合数」包含源）。
// applyTransferState 把目标单位身上的某个状态**转移**到施法者自己（通用原语）。
//
// 与 applyCopyState（复制保留源）不同：转移后源状态必须消失（removeStateRows
// 发 51 清除行），目标拿到整份 Linger/属性/参数快照但**不触发 instant 首跳**。
//
// 完全数据驱动：转移哪个状态（state）、触发几率（formula）全部来自 effect_defs，
// 本原语不含任何技能 id / 状态名静态分支。典型数据：魂族 4845 召梦
// （by_id["4845"].effect_defs: type=transfer_state, state=梦魇,
//
//	formula=100*0.5^(iJingjie-5)）。概率用施法者 scope 求值，与 desc 一致。
func (e *engine) applyTransferState(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok || key == "" {
		return fmt.Errorf("transfer_state 缺 state（数据须声明要转移的状态名）")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// 触发几率：desc 的 formula（如 100*0.5^(iJingjie-5)）；缺省必中，
	// 保持数据未写 formula 时按确定转移（不猜测概率）。
	chance := 100.0
	if expr, ok := effString(p, "formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return fmt.Errorf("transfer_state 几率公式求值失败: %w", err)
		}
		chance = float64(v)
	}
	for _, target := range targets {
		if target == e.env.Caster {
			continue
		}
		st := e.ctx.FindState(target, key)
		if st == nil {
			continue // 目标无该状态：转移无从发生（desc「目标身上的梦魇」）
		}
		if chance < 100 && rand.Float64()*100 >= chance {
			continue
		}
		// 快照 Linger（按值，避免 AddLinger 扩容导致指针悬空），回合数取状态
		// 原始 Turns（与 applyCopyState 同口径），搬到施法者。
		var snap LingerTick
		found := false
		for i := range e.ctx.Lingers {
			if e.ctx.Lingers[i].Target == target && e.ctx.Lingers[i].Key == key {
				snap = e.ctx.Lingers[i]
				found = true
				break
			}
		}
		turns := st.Turns
		if found && snap.Rounds > 0 {
			if turns <= 0 {
				turns = snap.Rounds
			}
		}
		e.copyLingerTo(e.env.Caster, key, snap, turns)
		// 源状态移除（含 51 清除行），完成「转移」语义。
		e.removeStateRows(target, key)
	}
	return nil
}

func (e *engine) applyCopyState(def Effect) error {
	p := def.Params
	var keys []string
	if arr, ok := p["states"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				keys = append(keys, s)
			}
		}
	}
	if len(keys) == 0 { // 单 state 兼容旧声明
		if s, ok := effString(p, "state"); ok && s != "" {
			keys = []string{s}
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("copy_state 缺 state/states")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	src := targets[0]
	refreshSrc := effBool(p, "refresh_source")
	// refresh_states：一并刷新、但**不传播**的巫毒系状态（吸血蛊等非持续
	// 伤害状态）。desc 只写"巫毒持续伤害效果"，用户口径：传染应同时把范围
	// 内已有的吸血蛊回合刷回原始值（2026-12-03 真机反馈"没有刷新吸血蛊"）。
	var refreshOnly []string
	if arr, ok := p["refresh_states"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				refreshOnly = append(refreshOnly, s)
			}
		}
	}
	for _, key := range refreshOnly {
		for _, t := range targets {
			st := e.ctx.FindState(t, key)
			if st == nil || st.Turns <= 0 {
				continue
			}
			for i := range e.ctx.Lingers {
				if e.ctx.Lingers[i].Target == t && e.ctx.Lingers[i].Key == key {
					e.ctx.Lingers[i].Rounds = st.Turns
					break
				}
			}
			if wire, ok := statusWireKey(key); ok {
				bt := st.Turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: t, Key: wire, Bout: &bt})
			}
		}
	}
	for _, key := range keys {
		// 源快照按值拷贝：下面 applyDotState 会 AddLinger（可能扩容 Linger 切片），
		// 持有切片元素指针会悬空。
		var snap LingerTick
		found := false
		for i := range e.ctx.Lingers {
			if e.ctx.Lingers[i].Target == src && e.ctx.Lingers[i].Key == key {
				snap = e.ctx.Lingers[i]
				found = true
				break
			}
		}
		if !found {
			continue
		}
		// 状态表 Turns 是登记时的原始回合（tick 只递减 Linger.Rounds），用它
		// 覆盖回合数才是 desc 说的「刷新」，而不是把快过期的剩余值复制出去。
		turns := snap.Rounds
		if st := e.ctx.FindState(src, key); st != nil && st.Turns > 0 {
			turns = st.Turns
		}
		if refreshSrc {
			snap.Rounds = turns
			for i := range e.ctx.Lingers {
				if e.ctx.Lingers[i].Target == src && e.ctx.Lingers[i].Key == key {
					e.ctx.Lingers[i].Rounds = turns
					break
				}
			}
			if wire, ok := statusWireKey(key); ok {
				bt := turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: src, Key: wire, Bout: &bt})
			}
		}
		for _, t := range targets {
			if t == src {
				continue
			}
			e.copyLingerTo(t, key, snap, turns)
		}
	}
	return nil
}

// copyLingerTo 把源状态整份复制到目标（dot / debuff / buff 通用）：源状态表
// 参数（vulnerable、attr、on_death 等）与 Linger（公式/属性快照/递增倍率）
// 一并带过去，只重置回合；不触发 instant 首跳、不叠层。
//
// 传染既要传播蝎子蛊/钻心蛊（持续伤害），也要传播吸血蛊（易伤 debuff）——
// 后者只走 applyDotState 会丢掉 Params["vulnerable"]，复制出来的易伤不生效。
func (e *engine) copyLingerTo(t int32, key string, snap LingerTick, turns int32) {
	srcSt := e.ctx.FindState(snap.Target, key)
	var traits []string
	var attrs map[string]int32
	var params map[string]any
	negative := true
	layers := int32(1)
	if srcSt != nil {
		traits = append([]string{}, srcSt.Traits...)
		if srcSt.Attrs != nil {
			attrs = make(map[string]int32, len(srcSt.Attrs))
			for k, v := range srcSt.Attrs {
				attrs[k] = v
			}
		}
		params = srcSt.Params
		negative = srcSt.Negative
		if srcSt.Layers > 0 {
			layers = srcSt.Layers
		}
	}
	e.applyState(t, key, turns, negative, traits, attrs, params)
	if st := e.ctx.FindState(t, key); st != nil {
		st.Layers = layers
	}
	nt := snap
	nt.Target = t
	nt.Rounds = turns
	// 复制不触发 instant 首跳：源的首跳已在施放时结算过，目标只吃后续跳伤。
	if snap.Formula != "" {
		nt.InstantSettled = true
	}
	e.ctx.AddLinger(nt)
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

// castSkillByGrade cast_skill 的等级驱动形态：skill_by_grade 数组下标 =
// 施法者本技能等级-1（道生一 161080：1 级施放 2 级碎镜…4 级施放 5 级碎镜）。
func castSkillByGrade(p map[string]any, selfSkillID string) string {
	arr, ok := p["skill_by_grade"].([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	lv := int(gradeFromID(selfSkillID))
	if lv < 1 {
		lv = 1
	}
	if lv > len(arr) {
		lv = len(arr)
	}
	s, _ := arr[lv-1].(string)
	return s
}

// applyCastSkill cast_skill 效果（道生一 161080：desc「施放5级碎镜同时进入
// 隐身状态」——嵌套调用另一技能组的效果流）。skill 指向具体等级 id（如
// 1610405=碎镜 5 级），公式按 by_id[skill].Formulas 逐级解析；Depth 限 2
// 防 A→B→A 环。子流的 LastValue/DealtTotal 回写主流（后续效果可消费）。
func (e *engine) applyCastSkill(def Effect) error {
	sid, ok := effString(def.Params, "skill")
	if !ok || sid == "" {
		// skill_by_grade：按施法者自身技能等级取嵌套技能 id（道生一 161080：
		// 「施放 N 级碎镜」——1 级道生一=2 级碎镜 … 4 级=5 级碎镜）。
		sid = castSkillByGrade(def.Params, e.env.SkillID)
	}
	if sid == "" {
		return fmt.Errorf("cast_skill 缺 skill/skill_by_grade")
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
		EnemyCast: e.env.EnemyCast,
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
				if e.env.DrainByTarget == nil {
					e.env.DrainByTarget = map[int32]int64{}
				}
				e.env.DrainByTarget[target] = int64(mp)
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
func (e *engine) passiveOnDamage(attacker, target int32, dmg int32, physical, crit bool) {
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
			p := map[string]any{"heal_down_pct": float64(down), "turns": float64(3)}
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
	if e.hasPassive(attacker, "113110") { // 刚毅：反馈 30% 伤害（几率 = 强火属性/10000，desc 口径）
		qh, _ := e.ctx.AttrOf(attacker, "iQianghuo")
		if qh < 0 {
			qh = 0
		}
		if qh > 10000 {
			qh = 10000
		}
		if rand.Intn(10000) < int(qh) {
			e.emitDamage(attacker, int64(dmg)*30/100, physical)
		}
	}
	// 受击侧
	// 战神（九黎 133010）：单次受到伤害超过自身血量上限 50% 时回复气血。
	// 放在受击侧最前：先回血再跑其他受击被动，行序为「掉血 → 回血」。
	e.applyZhanShen(target, int64(dmg))
	if physical && e.hasPassive(target, "112070") { // 识破：受物理攻击几率使攻击者破胆
		level := e.passiveLevel(target, "112070")
		chance := 30 + (level-1)*5 // 30/35/40
		if chance > 40 {
			chance = 40
		}
		if rand.Intn(100) < int(chance) {
			// 破胆 desc（112020）「无法使用物理系技能」：只挂状态，不降攻击
			// （旧实现误挂 iAttack-754，既未禁物理又白扣攻击）。
			p := map[string]any{"state": "破胆", "turns": float64(3)}
			e.applyState(attacker, "破胆", 3, true, []string{"no_physical_skill"}, nil, p)
			if wire, ok := statusWireKey("破胆"); ok {
				bt := int32(3)
				e.g.Addons = append(e.g.Addons, AddonRow{Target: attacker, Key: wire, Bout: &bt})
			}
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
		e.fireTriggers(TriggerHit, attacker, TriggerMeta{Other: target, Dmg: dmg, Physical: physical, Skill: e.env.SkillID, Crit: crit,
			Element: e.env.TriggerElement, Killed: e.env.TriggerKilled})
		e.fireTriggers(TriggerAttacked, target, TriggerMeta{Other: attacker, Dmg: dmg, Physical: physical, Skill: e.env.SkillID, Crit: crit,
			Element: e.env.TriggerElement, Killed: e.env.TriggerKilled})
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

// knownSkillFormulaValue 按单位**实际学习**的组技能等级公式求值（用该单位
// 自身属性面板，而不是当前施法者）。玉虚 152070 天雷噬法给盾的口径：
// 吸收量按角色学习的 152040 金光神盾等级公式（用户拍板）。
// 技能表优先（152040 不是 passive，不在 PassivesOf），被动表兜底。
func (e *engine) knownSkillFormulaValue(fid int32, group string) int64 {
	ids, _ := e.ctx.SkillsOf(fid)
	data, err := LoadSkillData()
	if err != nil {
		return 0
	}
	bestID, bestLv := "", uint64(0)
	scan := func(s string) {
		if len(s) < 6 || s[:6] != group {
			return
		}
		if g := gradeFromID(s); g > bestLv {
			bestID, bestLv = s, g
		}
	}
	for _, sid := range ids {
		scan(fmt.Sprintf("%d", sid))
	}
	// 被动组（如 152110）可能只在 PassivesOf 中登记。
	for _, s := range e.ctx.PassivesOf(fid) {
		scan(s)
	}
	if bestID == "" {
		return 0
	}
	info := data.ByID[bestID]
	if info == nil || info.Formula == nil {
		return 0
	}
	attrs, ok := e.ctx.AttrsOf(fid)
	if !ok {
		return 0
	}
	v, err := EvalExpr("#f["+*info.Formula+"]", attrs)
	if err != nil {
		return 0
	}
	return int64(v)
}

// knownSkillFormulaExpr 取单位实际学习的组技能公式表达式（by_id 逐级最高档）。
// 未学习该组时回落到 by_id 中该组的最高等级公式（152070 天雷噬法「未学 152040
// 时按可学最高档」的兜底口径）；仍无返回 false。
func (e *engine) knownSkillFormulaExpr(fid int32, group string) (string, bool) {
	data, err := LoadSkillData()
	if err != nil {
		return "", false
	}
	bestID, bestLv := "", uint64(0)
	scan := func(s string) {
		if len(s) < 6 || s[:6] != group {
			return
		}
		if g := gradeFromID(s); g > bestLv {
			bestID, bestLv = s, g
		}
	}
	if ids, ok := e.ctx.SkillsOf(fid); ok {
		for _, sid := range ids {
			scan(fmt.Sprintf("%d", sid))
		}
	}
	for _, s := range e.ctx.PassivesOf(fid) {
		scan(s)
	}
	if bestID == "" {
		for id := range data.ByID {
			if len(id) == 7 {
				scan(id)
			}
		}
	}
	if bestID == "" {
		return "", false
	}
	info := data.ByID[bestID]
	if info == nil || info.Formula == nil || *info.Formula == "" {
		return "", false
	}
	return *info.Formula, true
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

// groupMPDelta 与 groupHPDelta 同构：本组已产出的法力行合计（上限变化时
// 重算 iMpPercent 需要与客户端按组顺序消费的结果一致）。
func (e *engine) groupMPDelta(target int32) int32 {
	sum := int32(0)
	for _, r := range e.g.Rows {
		if r.Kind == "mp" && r.Target == target {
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
	return battlePct(int32(remain), maxHP), true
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
// 返回 float64 以支持小数百分比（异物 788/789 借花献佛 desc「33.3%」、
// 8.3%/11.1% 等）——旧版 int64 截断会把 33.3 变 33，少回血。调用点统一
// math.Round(base*pct/100)，不按技能 id 分支。
func (e *engine) pctParam(p map[string]any, key string) (float64, error) {
	if f, ok := effFloat(p, key); ok {
		return f, nil
	}
	expr, ok := effString(p, key)
	if !ok {
		return 100, nil // 缺省 100%（desc 未给百分比的兜底，注记声明）
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return 0, err
	}
	return float64(v), nil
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
	dmg := int64(math.Round(float64(e.env.TriggerDmg) * pct / 100))
	if dmg <= 0 {
		return nil
	}
	e.emitDamage(e.env.TriggerOther, dmg, true) // 反震为物理伤害（基线 skill_effects 同口径）
	return nil
}

// applyHealPctOfDamage 暗渡（命中回主人血）：主人恢复当次伤害 pct% 的气血。
// 缺省目标 = 主人（desc 口径）；显式 target 优先。
func (e *engine) applyHealPctOfDamage(def Effect) error {
	// from_dealt_total（异物 788/789 借花献佛「为主人回复伤害量33.3%」）：
	// 主动技能没有事件伤害，基数取本计划已产出的直接伤害合计；per_removed
	// 再乘「上一条 purge/dispel 清除状态数」（每清除 1 个回复一份）。
	base := int64(e.env.TriggerDmg)
	if effBool(def.Params, "from_dealt_total") {
		base = e.env.DealtTotal
	}
	if base <= 0 {
		return nil
	}
	pct, err := e.pctParam(def.Params, "pct")
	if err != nil {
		return err
	}
	heal := int64(math.Round(float64(base) * pct / 100))
	if effBool(def.Params, "per_removed") {
		heal *= int64(e.env.LastRemoved)
	}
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
	lost := int64(math.Round(float64(e.env.TriggerDmg) * pct / 100))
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
