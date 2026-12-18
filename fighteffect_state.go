package fs2server

// fighteffect_state.go —— 治疗/法力/状态与受击触发（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
	"sort"
	"strings"
)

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
	cur, pct, ok := e.hpAfter(target, int32(effective))
	if !ok {
		return 0
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: int32(effective), Kind: "hp", Hit: true})
	e.g.Percents = appendHPWire(e.g.Percents, target, cur, pct)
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
	e.g.Percents = append(e.g.Percents,
		PercentRow{Target: target, Prop: "iMp", Value: int32(after)},
		PercentRow{Target: target, Prop: "iMpPercent", Value: pct},
	)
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
	if wire, ok := config.StatusWireKey(key); ok {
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
	if wire, ok := config.StatusWireKey(key); ok {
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
				PercentRow{Target: target, Prop: "iHp", Value: int32(cur)},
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
				PercentRow{Target: target, Prop: "iMp", Value: int32(cur)},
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
				PercentRow{Target: fid, Prop: "iHp", Value: int32(cur)},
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
				PercentRow{Target: fid, Prop: "iMp", Value: int32(cur)},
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
	return config.StatusWireKey(key)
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
		// 玉虚 151020 火种：火系伤害命中后 1/3 几率给目标留种（持续 5 回合，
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
// 1/3 几率给目标挂「火种」4 回合（客户端 desc 原文：持续 4 回合）。
// 自燃公式取持有者所学 151020 对应等级公式。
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
	data, err := skillpkg.LoadSkillData()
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
		turns = 4 // 客户端 151020 desc：火种持续 4 回合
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
