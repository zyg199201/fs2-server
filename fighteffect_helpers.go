package fs2server

// fighteffect_helpers.go —— 持续效果复制与通用辅助（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
)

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
	data, err := skillpkg.LoadSkillData()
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
	resolved, err := skillpkg.ResolveEffectFormulas(defs, gd.Formulas)
	if err != nil {
		return fmt.Errorf("cast_skill %s 公式解析: %w", sid, err)
	}
	// 公式表优先用 by_id[skill] 的 per-level 表（cast_skill 指向具体等级 id，
	// 如 1610405=碎镜 5 级——组级 Formulas 是满级口径，会污染低级）
	if s := data.ByID[sid]; s != nil && len(s.Formulas) > 0 {
		if r2, err2 := skillpkg.ResolveEffectFormulas(defs, s.Formulas); err2 == nil {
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
		// 命中闸（逆境 112030/112040 desc 明写命中率，旧实现整条直落 100%）。
		// 与随后的 debuff 逆境共用同一 env.HitRoll 缓存 → 方案 A：同生共死。
		// 仅在声明了 hit_chance_formula/hit_chance 时生效，其余 drain（逝血等
		// desc 无命中率的吸血）保持必中。
		if _, okF := effString(p, "hit_chance_formula"); okF {
			if !e.hitChanceFor(target, p) {
				continue
			}
		} else if ch, okC := effFloat(p, "hit_chance"); okC && ch < 100 {
			if rand.Intn(100) >= int(ch) {
				continue
			}
		}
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
			if wire, ok := config.StatusWireKey("竭泽"); ok {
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
			if wire, ok := config.StatusWireKey("破胆"); ok {
				bt := int32(3)
				e.g.Addons = append(e.g.Addons, AddonRow{Target: attacker, Key: wire, Bout: &bt})
			}
		}
	}
	if e.hasPassive(target, "113060") { // 镇魂：受被嘲讽对象攻击时回血（公式按防守者属性求值——基线用镇魂持有者的 iQianghuo，不能用攻击者 env.Scope）
		if by, ok := e.ctx.TauntBy(attacker); ok && by == target {
			if sid := e.passiveSkill(target, "113060"); sid != "" {
				if data, err := skillpkg.LoadSkillData(); err == nil {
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
	data, err := skillpkg.LoadSkillData()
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
	v, err := skillpkg.EvalExpr("#f["+*info.Formula+"]", attrs)
	if err != nil {
		return 0
	}
	return int64(v)
}

// knownSkillFormulaExpr 取单位实际学习的组技能公式表达式（by_id 逐级最高档）。
// 未学习该组时回落到 by_id 中该组的最高等级公式（152070 天雷噬法「未学 152040
// 时按可学最高档」的兜底口径）；仍无返回 false。
func (e *engine) knownSkillFormulaExpr(fid int32, group string) (string, bool) {
	data, err := skillpkg.LoadSkillData()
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

// hpAfter 血量变化后的组内累计气血绝对值与百分比。
// 客户端把 15「属性」当绝对值 set_batch 消费：头像面板读 iHp，头顶血条读
// iHpPercent。只发 iHpPercent 会让头像上的 HP 条停在开战满血/旧值，与头顶
// 血条不一致（2026-12-16 真机实证）——所有血变都必须成对下发 iHp+iHpPercent。
func (e *engine) hpAfter(target int32, delta int32) (cur, pct int32, ok bool) {
	hp, maxHP, ok := e.ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return 0, 0, false
	}
	remain := int64(hp) + int64(e.groupHPDelta(target)) + int64(delta)
	if remain < 0 {
		remain = 0
	}
	if remain > int64(maxHP) {
		remain = int64(maxHP)
	}
	return int32(remain), battlePct(int32(remain), maxHP), true
}

func appendHPWire(dst []PercentRow, target, hp, pct int32) []PercentRow {
	return append(dst,
		PercentRow{Target: target, Prop: "iHp", Value: hp},
		PercentRow{Target: target, Prop: "iHpPercent", Value: pct},
	)
}

// hpPercentAfter 血量变化后的 15 iHpPercent 行值（组内累计口径：本组先前行 +
// 本次 delta；0 下限 / maxHP 上限钳制，int64 防回绕）。
func (e *engine) hpPercentAfter(target int32, delta int32) (int32, bool) {
	_, pct, ok := e.hpAfter(target, delta)
	return pct, ok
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
		e.g.Percents = appendHPWire(e.g.Percents, e.env.Caster, int32(newC), pctC)
	}
	if dT := int32(newT - int64(thp)); dT != 0 {
		pctT, _ := e.hpPercentAfter(t, dT)
		e.g.Rows = append(e.g.Rows, EffectRow{Target: t, Value: dT, Kind: "hp", Hit: true})
		e.g.Percents = appendHPWire(e.g.Percents, t, int32(newT), pctT)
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
