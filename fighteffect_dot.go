package fs2server

// fighteffect_dot.go —— 伤害转移、治疗与持续伤害（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	"math"
	"math/rand"
)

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
			hpAfterCost := int32(hp) - int32(cost)
			pctAfter := battlePct(hpAfterCost, maxHP)
			e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: -int32(cost), Kind: "hp", Hit: true})
			e.g.Percents = appendHPWire(e.g.Percents, e.env.Caster, hpAfterCost, pctAfter)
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
	// 每回合 +1 层（钻心蛊）：层数由回合驱动，补发只续期、不再额外加层。
	layerUp, _ := effInt(p, "layer_up_per_turn")
	// 连击叠层（见血封喉 desc「撕裂加深毒，最多叠加5层」+ 用户口径"连击几次
	// 叠几层"）：damage 段的连击段数经 env.LastRepeat 传来（连弩额外 2~4 段）。
	inc := int32(1)
	if effBool(p, "layers_from_last_repeat") && e.env.LastRepeat > 1 {
		inc = e.env.LastRepeat
	}
	// 已有同 key dot：叠层/刷新（毒箭 max_layers=5、反噬 max_layers=4——
	// "每次叠加都会刷新回合数"）
	// 层数上限（用户口径 2026-12-15）：默认 = desc 写的最大持续回合数 turns，
	// 数据显式声明 max_layers 时以它为准（反噬 desc「最多4层」而 turns 只有 2）。
	// 不管补发多少次、刷不刷新，层数都不得超过这个上限——旧实现没有上限，
	// 九黎 131 的蝎子蛊/钻心蛊每补一发就 +1 层，跳伤按层数乘，真机表现成
	// 「无限叠加/无限翻倍」。
	limit := dotLayerCap(p, turns)
	// showLayer 客户端 desc_ex 是否有「叠加层数：%s」可填：只有会涨层的 dot 才发 52，
	// 乘数型（通幽/清谈，desc_ex 是星图文案）发过去会把星图数字改成层数。
	showLayer := growth <= 1 && !effBool(p, "no_stack")
	for i := range e.ctx.Lingers {
		lt := &e.ctx.Lingers[i]
		if lt.Target == target && lt.Key == key {
			if lt.Layers < 1 {
				lt.Layers = 1
			}
			// 档位低的技能补发不得把高层数打回去（见血封喉叠到 5 层的毒箭，
			// 被百步穿杨补发时仍应保持 5 层，只是不再继续涨）。
			if limit < lt.Layers {
				limit = lt.Layers
			}
			// 叠层来源（用户口径 2026-12-15「可叠层的伤害技能都是这种逻辑」）：
			//   ① 补发叠层型（毒箭/蝎子蛊/伤寒…）：每补一发 +inc 层；
			//   ② 每回合 +1 型（layer_up_per_turn，钻心蛊）：层数由回合推进，补发只续期；
			//   ③ 乘数型（growth，仅 desc 明写百分比的通幽/清谈）：单实例，不叠层——
			//      否则「层数 × 乘数」会双算，抬出指数级伤害。
			// 三者互斥：跳伤永远 = 基值 × 层数（× 乘数，仅 ③）。
			switch {
			case effBool(p, "no_stack"):
				// 只刷新不叠层（传染 131090）：旧实现按通用 dot 叠层，真机实证
				// 每跳 589 变 1178（2026-12-03 录像 08-02-24 第 4 回合）。
			case layerUp > 0:
				// 层数归回合引擎推进
			case growth > 1:
				lt.Layers = 1
			default:
				lt.Layers += inc
			}
			if lt.Layers > limit {
				lt.Layers = limit
			}
			lt.Rounds = turns
			if lt.Formula == "" && formula != "" {
				lt.Formula = formula // restack 型补上公式（源自登记）
				lt.Scope = copyScope(e.env.Scope)
			}
			if base > 0 {
				lt.Scope["__base"] = base
			}
			if growth > 1 {
				lt.Growth = growth
				lt.MaxMult = dotMultCap(growth, limit)
			}
			// 每回合 +1 层的 dot（钻心蛊）：层数就是"递增档"，补发只续期、不加层，
			// 也不能把已涨上去的层数打回 1（用户口径 2026-12-15：每跳 = 基值 × 层数）。
			if layerUp > 0 {
				lt.LayerUp = true
				lt.LayerCap = limit
				if lt.Layers > limit {
					lt.Layers = limit
				}
			}
			// 状态表回合数必须同步：传染（131090 的 refresh_states 读 st.Turns）、
			// 驱散、刷新都按状态表判定，只改 Linger 会出现「显示已续期、状态表
			// 还是旧回合」的脱节（2026-12-15 用户报告「不刷新回合数」）。
			if st := e.ctx.FindState(target, key); st != nil {
				st.Turns = turns
				// 层数抬到 1，LayerUp 每回合从它往上加（客户端 52 行也读它）。
				if lt.LayerUp && st.Layers < lt.Layers {
					st.Layers = lt.Layers
				}
			}
			// 续期必须发两条：50 带 bout 刷回合数、52 带层数刷「叠加层数：%s」。
			// 合成一条（Bout+Params）时 composer 按 Params-only 只发 52，50 被吞
			// 掉 → 客户端回合数不刷新（2026-12-15 用户报告「不刷新回合数」）。
			bt := turns
			if wire, ok := config.StatusWireKey(key); ok {
				e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
				if showLayer {
					e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire,
						Params: []int32{lt.Layers}})
				}
			}
			// instant 首跳：目标已经带着同名 dot 时同样要结算一次（旧实现直接
			// return，重复施放零伤害——2026-12-15 用户报告「没有释放时的一跳伤害」）。
			// 基值走本次施放的快照（base 或重新按公式求值），续期同时刷新伤害。
			e.emitDotInstant(target, formula, base, lt.Scope, p, lt.Layers)
			return
		}
	}
	// 新登记（连击叠层：见血封喉在连弩状态下首挂毒箭也要按连击段数叠层）
	layers := inc
	// 乘数型（growth，通幽/清谈）单实例：层数固定 1，递增只走乘数，避免层数×乘数双算。
	if growth > 1 {
		layers = 1
	}
	if layers > limit {
		layers = limit
	}
	lt := LingerTick{Target: target, Key: key, Formula: formula, Rounds: turns,
		Scope: copyScope(e.env.Scope), Heal: false, Growth: growth, Layers: layers, Spread: spread,
		// instant 首跳在本函数末尾立即结算；tickLingers 每回合末照常跳伤
		//（用户口径：回合末必须有持续伤害，且每跳即时转化治疗）。
		InstantSettled: effBool(p, "instant") && formula != ""}
	if growth > 1 {
		lt.MaxMult = dotMultCap(growth, limit)
	}
	// 每回合 +1 层的 dot（钻心蛊 desc「该伤害每回合递增」+ 用户口径：每跳 =
	// 基值 × 层数）：不乘递增乘数，层数每回合 +1 封顶 layerCap。
	if layerUp > 0 {
		lt.LayerUp = true
		lt.LayerCap = limit
		lt.Growth = 0
		lt.MaxMult = 0
	}
	if base > 0 {
		lt.Scope["__base"] = base
	}
	e.ctx.AddLinger(lt)
	// dot 数据声明的 traits 必须进状态表（邪视 interrupt_on_control 靠它
	// 在被控制时打断；旧实现传 nil，dot 上写的 trait 全部丢失）。
	e.applyState(target, key, turns, negative, effectTraits(p), nil, p)
	if lt.LayerUp {
		if st := e.ctx.FindState(target, key); st != nil {
			st.Layers = lt.Layers
		}
	}
	// 首挂也补一条 52：客户端 desc_ex「叠加层数：%s」只在收到 param_list 时才渲染，
	// 否则右键单位只看到回合数、看不到层数（2026-12-15 用户反馈）。
	if showLayer {
		if wire, ok := config.StatusWireKey(key); ok {
			e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire,
				Params: []int32{lt.Layers}})
		}
	}
	// instant：施放当回合先结算一次（蝎子蛊/雨泽咒 _why）
	e.emitDotInstant(target, formula, base, lt.Scope, p, lt.Layers)
}

// dotLayerCap dot 层数上限：数据显式 max_layers 优先（反噬 desc「最多叠加
// 4层」而最大持续回合数只有 2），否则取 desc 写的最大持续回合数（用户口径
// 2026-12-15：不管刷新不刷新，层数不得超过最大持续回合数）。
func dotLayerCap(p map[string]any, turns int32) int32 {
	limit := turns
	if v, ok := effInt(p, "max_layers"); ok && v > 0 {
		limit = v
	}
	if limit < 1 {
		limit = 1
	}
	return limit
}

// dotMultCap 每跳递增（growth）的乘数上限：层数上限封顶时乘数同步封顶，
// 否则补发续期会让「每回合递增」无限翻倍（无上限的 growth 会一直被乘）。
func dotMultCap(growth float64, limit int32) float64 {
	if growth <= 1 || limit < 1 {
		return 0
	}
	return math.Pow(growth, float64(limit-1))
}

// emitDotInstant dot 的 instant 首跳（施放当回合立即结算一次）。新登记与
// 「目标已有同名 dot 的补发」两条路径共用同一口径：都按本次施放冻结的基值
// （__base）或公式求值，避免两条路径伤害不一致。layers 同 tick 口径相乘
// （钻心蛊「每跳 = 基值 × 层数」，补发时按当前层数结算）。
func (e *engine) emitDotInstant(target int32, formula string, base uint64, scope map[string]uint64, p map[string]any, layers int32) {
	if !effBool(p, "instant") || formula == "" {
		return
	}
	v := int64(base)
	if v == 0 {
		if x, err := evalSkillExpr(formula, scope); err == nil {
			v = int64(x)
		}
	}
	if v > 0 && layers > 1 {
		v *= int64(layers)
	}
	if v > 0 {
		e.emitDamage(target, v, elemIsPhysical(p))
	}
}
