package fs2server

import (
	"fmt"

	"fs2server/fightbuilder"
)

// fightcomposer.go —— CastPlan → WireBuilder 命令流的机械映射（设计 §4.5，Task 2.2）。
//
// 每个 CastPlan 产出一条 7…8 消息（一次 Build(false)；回合收尾 20 属 T4.3）。
// 职责边界：
//   - P11 组内铺序（粒子→4/5→3→15→50/51/52→die→82）由 WireBuilder.Build 保证，
//     composer 只做行的路由与补全，不自己拼字节（handler 也不允许）；
//   - Dies 的同组三条件：负伤害必须同组存在（缺则 error 上抛，不补伤害）、
//     3 受击由 WireBuilder.Die 自动补、15 血条 0 由 composer 补 PercentRow；
//   - 白名单：SkillID 必须 ∈ client_skill（die/xuli 等内置键除外）、
//     AddonID 必须 ∈ fight_status，违规直接 error，不发脏流。

// builtinSkillKeys 状态类内置键：不是 client_skill 技能，但 7/13 合法。
// 出处：fight_replay.lua.dec fix_fight_msg（死亡→die、隐身→yinshen、遗忘→yiwang）
// 与客户端蓄力→xuli；前四键均存在于 embed/data/fight_status.json，均不在 client_skill.json。
// escape：客户端自己的 escape 操作项即带 skill 键 escape（fight_protocol.lua.dec:49
// 「69,escape,逃跑,escape,指令,,」，与 hold→xuli 同构）；client_skill 表无逃跑技，
// 13 带表外 id 时客户端静默跳过特效（action_effect.lua.dec:87），逃跑演出由 83 本身驱动。
var builtinSkillKeys = map[string]bool{
	"die": true, "xuli": true, "yinshen": true, "yiwang": true, "escape": true,
}

// hpZeroPercent 死亡补全用的 15 行属性名（与 fightbuilder 的 hpProp 同值；
// 该常量未导出，此处按客户端命令字面量维护）。
const hpZeroPercent = "iHpPercent"

// ComposeCast 把一次施法计划组装成命令流（一条 7…8 消息，不含回合收尾 20）。
func ComposeCast(plan *CastPlan, tables *FightTables) ([]fightbuilder.Cmd, error) {
	if err := checkComposeWhitelist(plan, tables); err != nil {
		return nil, err
	}

	targets := planTargets(plan)
	if len(targets) == 0 {
		return nil, fmt.Errorf("compose: CastPlan 没有任何目标行，无法 cast")
	}

	b := fightbuilder.NewWireBuilder(plan.CasterID, plan.SkillID)
	if err := b.Cast(targets, plan.Force, plan.Order); err != nil {
		return nil, fmt.Errorf("compose: cast: %w", err)
	}
	if err := emitGroups(b, plan); err != nil {
		return nil, err
	}

	cmds, err := b.Build(false)
	if err != nil {
		return nil, fmt.Errorf("compose: build: %w", err)
	}
	return cmds, nil
}

// ComposeTick dot/控制回合结算壳（T4.6，设计 §4.7③；基线 stub_login._xk_tick
// "DOT 结算下发"同款）：与 ComposeCast 同一套白名单与行路由，但壳不带 11/12/13
// ——DOT 掉血没有施法动作，每回合重播施法动画属多余演出（基线明确注释）。
// SkillID 仍须 ∈ client_skill（基线壳用普攻 id 1110101 占位，见 tickShellSkillID）。
func ComposeTick(plan *CastPlan, tables *FightTables) ([]fightbuilder.Cmd, error) {
	return composeNoCastShell(plan, tables)
}

// ComposePose 无施法动作壳（设计块 B，基线 _send_charge_pose /
// _charge_drop_dead_targets 同款）：7,skill / 1 / 50/51,self,xuli / 2 / 8，
// 不带 11/12/13。两个调用方：
//   - 蓄力姿势组：蓄力特效来自 50,self,xuli 状态本身，带 13 会先播一遍施法动作
//     （释放时再播一遍）；
//   - 蓄力释放组剥光已死目标后的"整组打空"：13/12 留着就是对尸体空挥。
//
// 与 ComposeTick 同内核（都不带 11/12/13），分成两个导出名只为调用侧语义
// 自解释；白名单/行路由/序列守卫仍走同一实现。
func ComposePose(plan *CastPlan, tables *FightTables) ([]fightbuilder.Cmd, error) {
	return composeNoCastShell(plan, tables)
}

// composeNoCastShell ComposeTick/ComposePose 共用内核：同一套白名单与行路由，
// 壳省略 11/12/13（MarkNoCast）。
func composeNoCastShell(plan *CastPlan, tables *FightTables) ([]fightbuilder.Cmd, error) {
	if err := checkComposeWhitelist(plan, tables); err != nil {
		return nil, err
	}

	b := fightbuilder.NewWireBuilder(plan.CasterID, plan.SkillID)
	b.MarkNoCast()
	if err := emitGroups(b, plan); err != nil {
		return nil, err
	}

	cmds, err := b.Build(false)
	if err != nil {
		return nil, fmt.Errorf("compose: build: %w", err)
	}
	return cmds, nil
}

// checkComposeWhitelist 施法白名单（ComposeCast/ComposeTick 共用，防两份副本
// 漂移）：SkillID ∈ client_skill（内置键除外）、AddonID ∈ fight_status。
func checkComposeWhitelist(plan *CastPlan, tables *FightTables) error {
	if plan == nil {
		return fmt.Errorf("compose: CastPlan 为空")
	}
	if tables == nil {
		return fmt.Errorf("compose: FightTables 为空，无法做白名单校验")
	}
	if !builtinSkillKeys[plan.SkillID] {
		if _, ok := tables.ClientSkills[plan.SkillID]; !ok {
			return fmt.Errorf("compose: SkillID %q 不在 client_skill 表也不在内置键集，拒绝组装", plan.SkillID)
		}
	}
	for gi, g := range plan.Groups {
		for _, a := range g.Addons {
			if !tables.HasStatus(a.Key) {
				return fmt.Errorf("compose: 第 %d 组 AddonID %q 不在 fight_status 表，拒绝组装", gi+1, a.Key)
			}
		}
	}
	return nil
}

// emitGroups 组内行路由（ComposeCast/ComposeTick 共用，防两份副本漂移）：
// 4/5 → 15 → 50/51/52 → die → 82 → 83，组内铺序由 WireBuilder.Build 保证。
func emitGroups(b *fightbuilder.WireBuilder, plan *CastPlan) error {
	for gi, g := range plan.Groups {
		if groupEmpty(&g) {
			return fmt.Errorf("compose: 第 %d 组为空动作组（会静默并组，拒绝）", gi+1)
		}
		if gi > 0 {
			b.BeginGroup()
		}
		// 4 加血/5 加法（W3：hit=true 的目标由 builder 自动进 3 受击）。
		// ★ 3 受击列表**只收伤害目标**（设计块 C 第 2 点）：治疗目标不得进 3，
		//   否则客户端把受击/施法动画挂到治疗目标身上（星落把动画挂回自己
		//   ——heal 段 emitHeal 产出的正是 Hit=true 的正值行）。这里按负值
		//   统一收口：所有效果引擎路径（含 tick 的 hot 回血）都过 composer，
		//   不依赖各 emit 点自觉。
		for _, r := range g.Rows {
			if r.Kind != "hp" && r.Kind != "mp" {
				return fmt.Errorf("compose: 第 %d 组 EffectRow.Kind %q 非法（只支持 hp/mp）", gi+1, r.Kind)
			}
			b.Damage(r.Target, r.Value, r.Kind, r.Crit, r.Hit && r.Value < 0)
		}
		for _, p := range g.Percents {
			b.Percent(p.Target, p.Prop, p.Value)
		}
		for _, a := range g.Addons {
			if a.Clear {
				b.ClearAddon(a.Target, a.Key)
				continue
			}
			if err := b.Addon(a.Target, a.Key, a.Bout, a.Params); err != nil {
				return fmt.Errorf("compose: 第 %d 组挂状态 %s: %w", gi+1, a.Key, err)
			}
		}
		// Dies 同组三条件（W2）：负伤害同组必须已有，缺则 error；
		// 15 血条 0 由 composer 补，3 受击由 builder.Die 补。
		for _, d := range g.Dies {
			if !groupHasNegativeDamage(&g, d) {
				return fmt.Errorf("compose: 第 %d 组 die(%d) 前没有对它的同组负伤害，拒绝组装", gi+1, d)
			}
			if !groupHasHPZero(&g, d) {
				b.Percent(d, hpZeroPercent, 0)
			}
			if err := b.Die(d); err != nil {
				return fmt.Errorf("compose: 第 %d 组 die(%d): %w", gi+1, d, err)
			}
		}
		for _, q := range g.Quits {
			b.Quit(q)
		}
		for _, e := range g.Escapes {
			b.Escape(e)
		}
	}
	return nil
}

// planTargets 从各组行里按出现顺序收集 13 受击位置目标（去重）。
// CastPlan 不带显式目标表，凡是被本计划触碰的单位都算落点。
func planTargets(plan *CastPlan) []int32 {
	seen := map[int32]bool{}
	out := []int32{}
	add := func(id int32) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, g := range plan.Groups {
		for _, h := range g.Hits {
			add(h)
		}
		for _, r := range g.Rows {
			add(r.Target)
		}
		for _, p := range g.Percents {
			add(p.Target)
		}
		for _, a := range g.Addons {
			add(a.Target)
		}
		for _, d := range g.Dies {
			add(d)
		}
		for _, q := range g.Quits {
			add(q)
		}
		for _, e := range g.Escapes {
			add(e)
		}
	}
	return out
}

// groupEmpty 判空动作组：Hits 不算内容（它是派生字段，见 fightplan.go 注释），
// hits-only 组会被判空而响亮报错，避免 BeginGroup 静默并组。
func groupEmpty(g *ActionGroup) bool {
	return len(g.Rows) == 0 && len(g.Percents) == 0 &&
		len(g.Addons) == 0 && len(g.Dies) == 0 && len(g.Quits) == 0 && len(g.Escapes) == 0
}

func groupHasNegativeDamage(g *ActionGroup, target int32) bool {
	for _, r := range g.Rows {
		if r.Target == target && r.Value < 0 {
			return true
		}
	}
	return false
}

func groupHasHPZero(g *ActionGroup, target int32) bool {
	for _, p := range g.Percents {
		if p.Target == target && p.Prop == hpZeroPercent && p.Value == 0 {
			return true
		}
	}
	return false
}
