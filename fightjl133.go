package fs2server

import skillpkg "fs2server/internal/skill"

// fightjl133.go 九黎 133 木正系被动钩子（战神/狂血/绝境/神明）。
//
// 依据：
//   - desc（embed/info/info_skill_config.lua.dec 133 系）
//   - 断言表 tmp/xk_team/133_assertions.md §4（逐条证据）
//   - 引擎复核 tmp/xk_team/133_engine_gap.md §1 E-A..E-D（插入点与影响面）
//
// 数据契约（skills_data.json）：
//   - 133010 战神：受击单次伤害 > 自身血量上限 50% → 回复 by_id 公式气血；
//   - 133020 狂血：被暴击 → 提高气血上限（=回复量，用户拍板）并回复公式/2.4 气血；
//   - 133090 绝境：使会把自己血量打到 20% 以下的伤害整次失效，内置 CD 8/7/6；
//   - 133110 神明：所受伤害 ×75%。
//
// 注意：本文件只提供钩子函数；调用点（emitDamage ③ 后 / passiveOnDamage 受击侧 /
// 暴击分支）由同批补丁在 fighteffect.go 插桩，插桩前这些函数不会被执行。

const (
	jl133ZhanShen = "133010"
	jl133KuangXue = "133020"
	jl133JueJing  = "133090"
	jl133ShenMing = "133110"

	// jl133KuangXueState 狂血上限提升的**内部状态键**。
	// 用独立键而不是「狂血」：status_names.json 有 kuangxue 映射，若用「狂血」
	// 每次暴击都会给客户端发 50/52 图标；狂血 desc 没有状态表现需求。
	// 该状态 turns=0（战斗内永久），只用 Attrs["iHpMax"] 承载上限增量，
	// HPInfo 叠加 StateAttrMods 后生效（同批 E-F 修复）。
	jl133KuangXueState = "狂血上限"

	// jl133JueJingCDKey 绝境内置冷却键（与技能 CD 表分离，同 113020 不屈口径）。
	jl133JueJingCDKey = "passive:133090"
)

// passiveGroupFormula 该被动组最高级技能的 by_id 公式值（按持有者属性求值）。
// 受击方公式必须用 holderScope（敌方普攻 env.Scope=nil，不能拿攻击者 scope 求值）；
// 参考镇魂 113060 的写法（fighteffect.go passiveOnDamage）。
func (e *engine) passiveGroupFormula(holder int32, group string) int64 {
	sid := e.passiveSkill(holder, group)
	if sid == "" {
		return 0
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return 0
	}
	info := data.ByID[sid]
	if info == nil || info.Formula == nil || *info.Formula == "" {
		return 0
	}
	expr := *info.Formula
	v, err := evalSkillExpr(expr, e.holderScope(holder, expr))
	if err != nil || v == 0 {
		return 0
	}
	return int64(v)
}

// emitRawHeal 不经治疗加成的直回血（狂血专用）。
// 不走 emitHeal 的原因（E-B 复核）：emitHeal 会吃被治疗/施法侧加成（圣巫 +50%），
// 还会触发化魄治疗账本，破坏「上限提升量 = 回复量」的等式语义。
// 仍走 hpPercentAfter 产 15 行，保证血条百分比正确。
func (e *engine) emitRawHeal(target int32, amount int64) {
	if amount <= 0 {
		return
	}
	cur, pct, ok := e.hpAfter(target, int32(amount))
	if !ok {
		return
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(amount), Kind: "hp", Hit: true})
	e.g.Percents = appendHPWire(e.g.Percents, target, cur, pct)
}

// applyZhanShen 战神（133010）：单次受到伤害超过自身血量上限 50% 时回复气血。
// 调用点：passiveOnDamage 受击侧（dmg 为实际落血伤害，符合 desc「受到伤害」）。
func (e *engine) applyZhanShen(target int32, dmg int64) {
	if dmg <= 0 || !e.hasPassive(target, jl133ZhanShen) {
		return
	}
	_, maxHP, ok := e.ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 || dmg*2 <= int64(maxHP) {
		return // 「超过 50%」= 严格大于
	}
	if v := e.passiveGroupFormula(target, jl133ZhanShen); v > 0 {
		e.emitHeal(target, v, false)
	}
}

// applyKuangXue 狂血（133020）：被暴击时提高气血上限（=回复量）并回复公式气血。
// 上限增量用内部状态承载（HPInfo 叠加 StateAttrMods["iHpMax"]），战斗结束随状态清空，
// 不写回存档（收场段写回的是 PlayerMax 原值）。
func (e *engine) applyKuangXue(target int32) {
	if !e.hasPassive(target, jl133KuangXue) {
		return
	}
	heal := e.passiveGroupFormula(target, jl133KuangXue)
	if heal <= 0 {
		return
	}
	if st := e.ctx.FindState(target, jl133KuangXueState); st != nil {
		// 每次被暴击都「立即提高」，同状态累加上限；层数保持 1（无客户端表现）。
		st.Attrs["iHpMax"] += int32(heal)
	} else {
		e.applyState(target, jl133KuangXueState, 0, false, nil,
			map[string]int32{"iHpMax": int32(heal)},
			map[string]any{"hp_max_raise": float64(heal)})
	}
	e.emitRawHeal(target, heal)
}

// tryJueJing 绝境（133090）：本次伤害会把目标血量打到 20% 以下时整次失效；
// 内置 CD 8/7/6（被动等级 1/2/3，= 9-level）。返回 true 表示伤害失效。
//
// 边界按基线 stub_login.py:4293-4300：触发前必须在 20% 以上（pending > th），
// 且本次会降到 20% 以下（pending-dmg < th，严格小于）。
func (e *engine) tryJueJing(target int32, dmg int64) bool {
	if dmg <= 0 || !e.hasPassive(target, jl133JueJing) {
		return false
	}
	hp, maxHP, ok := e.ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return false
	}
	th := int64(maxHP) * 20 / 100
	pending := int64(hp) + int64(e.groupHPDelta(target))
	if pending <= th || pending-dmg >= th {
		return false // 已低于阈值，或本次不致降到阈值以下
	}
	if left, ok2 := e.ctx.CDLeft(target, jl133JueJingCDKey); ok2 && left > 0 {
		return false // 内置 CD 中
	}
	level := e.passiveLevel(target, jl133JueJing)
	cd := int32(9 - level) // 1→8 / 2→7 / 3→6
	if cd < 6 {
		cd = 6
	}
	if cd > 8 {
		cd = 8
	}
	e.ctx.SetCD(target, jl133JueJingCDKey, cd)
	return true
}

// shenMingDamage 神明（133110）：所受伤害 ×75%（向下截断，基线 int(_dmg*0.75)）。
// 单级被动，按组前缀判定即可（by_id 仅 1331101）。
func (e *engine) shenMingDamage(target int32, dmg int64) int64 {
	if dmg <= 0 || !e.hasPassive(target, jl133ShenMing) {
		return dmg
	}
	return dmg * 75 / 100
}
