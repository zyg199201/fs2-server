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
	skillpkg "fs2server/internal/skill"
	"math/rand"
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
type Effect = skillpkg.EffectDef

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
	// HitRoll 本次施法的 per-target 命中缓存（逆境 112030/112040 方案 A，用户
	// 2026-12-14 口径）：同一技能内先 drain 后 debuff，命中只掷一次骰、两者
	// 同生共死——吞蓝与挂逆境要么都成立、要么都落空，不会出现"蓝被吞了却
	// 没挂上逆境"的撕裂状态。
	HitRoll map[int32]bool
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
		// 方案 A：同一技能内同一目标只掷一次骰（逆境 drain+debuff 同生共死）。
		if e.env.HitRoll != nil {
			if v, hit := e.env.HitRoll[target]; hit {
				return v
			}
		}
		scope := make(map[string]uint64, len(e.env.Scope)+1)
		for k, v := range e.env.Scope {
			scope[k] = v
		}
		// 目标四系抗性一律注入（2026-12-14 口径：命中率按目标实际抗性求值）。
		for _, ch := range []struct{ src, dst string }{
			{"iKangshui", "iKangshui"}, {"iKangfeng", "iKangfeng"},
			{"iKanghuo", "iKanghuo"}, {"iKangdi", "iKangdi"},
		} {
			if v, ok2 := e.ctx.AttrOf(target, ch.src); ok2 {
				scope[ch.dst] = v
			} else {
				scope[ch.dst] = 0
			}
		}
		// 旧写法兼容：公式里没有 #k(iKang*) 时（宠物/灵兽遗留公式），按历史口径把
		// 目标同名 iQiang* 属性覆盖进公式；已改成 #k(iKang*) 的公式不再覆盖，
		// 使 iQiang* 保持"施法者法术强度"的本义（抗性/强度不再混用）。
		if !strings.Contains(expr, "#k(iKang") {
			for _, k := range []string{"iQianghuo", "iQiangdi", "iQiangfeng"} {
				if v, ok2 := e.ctx.AttrOf(target, k); ok2 && v > 0 {
					scope[k] = v
				}
			}
		}
		// 基线 `_qf = attrs.get("qiangshui", 0) or 1`：分母里的施法强度 0 时按 1
		// （防除零）。四系同构——公式统一成 抗性/强度 后都要有这层兜底。
		for _, k := range []string{"iQiangshui", "iQiangfeng", "iQianghuo", "iQiangdi"} {
			if scope[k] == 0 {
				scope[k] = 1
			}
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
		hit := true
		if ch < 100 {
			hit = rand.Intn(100) < int(ch)
		}
		if e.env.HitRoll != nil {
			e.env.HitRoll[target] = hit
		}
		return hit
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
