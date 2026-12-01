package fs2server

// fighthandler_internal_test.go —— ActionHandler 注册表与空过 handler 的单测（Task 3.1）。

import (
	"strings"
	"testing"
	"time"
)

// TestActionHandlersCoverWhitelist 注册表键集合必须与 325 白名单十值完全一致，
// 防止后续增删指令时两边漂移。
func TestActionHandlersCoverWhitelist(t *testing.T) {
	if len(actionHandlers) != len(fightCmdWhitelist) {
		t.Fatalf("注册表键数 %d 与白名单键数 %d 不一致", len(actionHandlers), len(fightCmdWhitelist))
	}
	for k := range fightCmdWhitelist {
		if _, ok := actionHandlers[k]; !ok {
			t.Errorf("白名单指令 %q 未注册 handler", k)
		}
	}
	for k := range actionHandlers {
		if !fightCmdWhitelist[k] {
			t.Errorf("注册表指令 %q 不在白名单内", k)
		}
	}
}

// TestHoldResolveEmpty hold/auto 空过：返回零 CastPlan、无 error，
// 消费方（T4.2 回合引擎）据此跳过施法流、回合照常推进。
func TestHoldResolveEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"hold", "auto"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestPassThroughHandlersEmpty item/summon/catch 空过：返回零 CastPlan、无 error。
func TestPassThroughHandlersEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"item", "summon", "catch"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestStubHandlersReturnError skill/fabao 的真 handler 属 T3.3，注册表暂放占位：
// 必须返回 error，防止接线后静默空过。attack（T3.2）、defense/escape（T3.4）已真实现。
func TestStubHandlersReturnError(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"skill", "fabao"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err == nil {
			t.Errorf("%s 占位 handler 应返回 error，实际 nil", action)
		} else if !strings.Contains(err.Error(), "未实现") {
			t.Errorf("%s 占位错误信息应说明未实现，实际 %q", action, err.Error())
		}
		if len(plans) != 0 {
			t.Errorf("%s 占位 handler 返回 error 时不应有 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// ---------- attackHandler（T3.2，设计 §3.2）----------

// stubUnitSource 单测桩：map 存属性与血量，模拟 BattleState 的实时状态源。
type stubUnitSource struct {
	attrs map[int32]map[string]uint64
	hps   map[int32][2]int32 // fighter_id -> {hp, maxHP}
}

func (s *stubUnitSource) Attr(id int32, key string) (uint64, bool) {
	m := s.attrs[id]
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	return v, ok
}

func (s *stubUnitSource) HPInfo(id int32) (int32, int32, bool) {
	p, ok := s.hps[id]
	if !ok {
		return 0, 0, false
	}
	return p[0], p[1], true
}

// newAttackCtx 构造寻址与状态源就绪的上下文：玩家 100001（我方 order 8，
// 攻击力 playerAtk）、敌 900001（敌方 order 13，血 5000/5000）、
// 敌 900002（敌方 order 8，血 100/500）。站位口径与 StartFight 的 62 下发一致。
func newAttackCtx(playerAtk uint64) *TurnCtx {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.RegisterAt(900002, UnitEnemy, 2, 8)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iAttack": playerAtk}},
		hps: map[int32][2]int32{
			100001: {12800, 12800},
			900001: {5000, 5000},
			900002: {100, 500},
		},
	})
	return ctx
}

// TestAttackResolvePlan 普攻解析：13 用 1110101、单动作组、负 4 行 + 15 iHpPercent 行
// 成对（§4.7① damage 模板），血条按伤害后百分比（iAttack=307 打 5000 血 → 93）。
func TestAttackResolvePlan(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("普攻应产出 1 个 CastPlan，实得 %d", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != "1110101" ||
		plan.Force != 2 || plan.Order != 13 {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	if len(plan.Groups) != 1 {
		t.Fatalf("普攻应单动作组，实得 %d 组", len(plan.Groups))
	}
	g := plan.Groups[0]
	if len(g.Rows) != 1 {
		t.Fatalf("应恰 1 条 4 行，实得 %d 条", len(g.Rows))
	}
	row := g.Rows[0]
	if row.Target != 900001 || row.Value != -307 || row.Kind != "hp" || row.Crit || !row.Hit {
		t.Fatalf("负 4 行不符（hit=true 应进 3 受击）: %+v", row)
	}
	if len(g.Percents) != 1 {
		t.Fatalf("应恰 1 条 15 行（§4.7① damage 模板），实得 %d 条", len(g.Percents))
	}
	pct := g.Percents[0]
	if pct.Target != 900001 || pct.Prop != "iHpPercent" || pct.Value != 93 {
		t.Fatalf("血条行不符（(5000-307)*100/5000=93）: %+v", pct)
	}
}

// TestAttackPercentFloor 伤害溢出血量：血条钳 0 下限（负数先钳再乘 100，防溢出）。
func TestAttackPercentFloor(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 8})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	g := plans[0].Groups[0]
	if g.Percents[0].Value != 0 || g.Rows[0].Value != -307 {
		t.Fatalf("100 血打 307 伤害应剩 0 血条: %+v", g)
	}
}

// TestAttackResolveErrors 异常目标/缺数据一律 error，不静默改打别的目标：
// 寻址失败（无效 order / 打我方无效位）、状态源未注入、缺 iAttack、
// 缺血量信息、目标已死亡。
func TestAttackResolveErrors(t *testing.T) {
	cases := []struct {
		name string
		ctx  func() *TurnCtx
		cmd  FightCmd
	}{
		{"无效 order", func() *TurnCtx { return newAttackCtx(307) },
			FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 99}},
		{"我方无效位", func() *TurnCtx { return newAttackCtx(307) },
			FightCmd{OpID: 100001, Action: "attack", Force: 1, Order: 13}},
		{"状态源未注入", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"缺 iAttack", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{ // 无 attrs 条目
				hps: map[int32][2]int32{900001: {5000, 5000}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"缺血量信息", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{
				attrs: map[int32]map[string]uint64{100001: {"iAttack": 307}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"目标已死亡", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{
				attrs: map[int32]map[string]uint64{100001: {"iAttack": 307}},
				hps:   map[int32][2]int32{900001: {0, 5000}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans, err := attackHandler{}.Resolve(tc.ctx(), tc.cmd)
			if err == nil {
				t.Fatalf("%s 应返回 error，实得 plan=%+v", tc.name, plans)
			}
			if len(plans) != 0 {
				t.Fatalf("%s 出错时不应有 CastPlan，实得 %d 个", tc.name, len(plans))
			}
		})
	}
}

// TestAttackOracleLoop 解码回环（设计 §4.7-B）：attackHandler 产出的 CastPlan →
// ComposeCast（真实 client_skill 白名单校验 1110101）→ 321 串行化 → 解码 →
// compareWithPlan 逐项比对应全绿。
func TestAttackOracleLoop(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	msg := planToMsg(t, &plans[0])
	if err := compareWithPlan(&plans[0], msg); err != nil {
		t.Fatalf("普攻回环比对应通过: %v", err)
	}
	// 13 放法确实用 1110101（compareWithPlan 比对 plan 侧字段，此处再锁客户端视角）
	casts := CastsIn(DecodeMsgs(msg))
	if len(casts) != 1 || casts[0].Skill != "1110101" {
		t.Fatalf("解码 13 放法不符: %+v", casts)
	}
}

// ---------- defenseHandler / escapeHandler（T3.4，设计 §3.2）----------

// TestDefenseResolveFlagAndNoPlan 防御：设计 §3.2"无动作组"——不产出任何 CastPlan，
// 只在 TurnCtx 给施法者置本回合免伤标志，敌方结算（enemyTurn）据此把伤害减半。
func TestDefenseResolveFlagAndNoPlan(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := defenseHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "defense"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 0 {
		t.Fatalf("防御无动作组，应返回零 CastPlan，实得 %d 个", len(plans))
	}
	if !ctx.HasFlag(100001, FlagDefending) {
		t.Fatal("防御后施法者应带 FlagDefending 免伤标志")
	}
}

// TestEscapeResolvePlanAndFlag 逃跑：动作组内 83,uid（客户端有逃跑演出），
// CastPlan.SkillID 用内置键 "escape"（fight_protocol.lua.dec:49 客户端自己的
// escape 操作项就带 skill 键 escape，与 hold→xuli 同构），落点同敌方反击的
// 自施法口径（force=1, order=fightSelfOrder）；同时置 FlagEscapeRequested
// 供收场结算触发 FinishFight（不记斩妖，T4.2 回合引擎消费）。
func TestEscapeResolvePlanAndFlag(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := escapeHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "escape"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("逃跑应产出 1 个 CastPlan，实得 %d 个", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != "escape" ||
		plan.Force != 1 || plan.Order != fightSelfOrder {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	if len(plan.Groups) != 1 {
		t.Fatalf("逃跑应单动作组，实得 %d 组", len(plan.Groups))
	}
	g := plan.Groups[0]
	if len(g.Escapes) != 1 || g.Escapes[0] != 100001 {
		t.Fatalf("动作组应为 [83,施法者]：%+v", g.Escapes)
	}
	if len(g.Rows) != 0 || len(g.Percents) != 0 || len(g.Dies) != 0 || len(g.Quits) != 0 {
		t.Fatalf("逃跑组不应带伤害/血条/死亡/离场行: %+v", g)
	}
	if !ctx.HasFlag(100001, FlagEscapeRequested) {
		t.Fatal("逃跑后施法者应带 FlagEscapeRequested 收场标记")
	}
}

// TestEscapeOracleLoop 解码回环（设计 §4.7-B）：escapeHandler 产出的 CastPlan →
// ComposeCast（内置键 escape 过白名单）→ 321 串行化 → 解码 → compareWithPlan
// 逐项比对全绿，且客户端视角确有 [83,uid]。
func TestEscapeOracleLoop(t *testing.T) {
	ctx := newAttackCtx(307)
	plans, err := escapeHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "escape"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	msg := planToMsg(t, &plans[0])
	if err := compareWithPlan(&plans[0], msg); err != nil {
		t.Fatalf("逃跑回环比对应通过: %v", err)
	}
	escapes := EscapesIn(DecodeMsgs(msg))
	if len(escapes) != 1 || escapes[0] != 100001 {
		t.Fatalf("解码 83 逃跑应为 [100001]，实得 %v", escapes)
	}
}

// TestFightCtxWiredForAttack StartFight 接线守卫：开战后 TurnCtx 带站位与实时状态源，
// FighterAt 按（force,order）寻址到 62 下发的同一批单位，属性/血量可查。
func TestFightCtxWiredForAttack(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	ctx := sess.battle.Ctx
	enemy, ok := ctx.FighterAt(2, 13)
	if !ok || enemy != zhanmoFighterID {
		t.Fatalf("FighterAt(2,13) 应寻址斩妖怪 %d，实得 (%d,%v)", zhanmoFighterID, enemy, ok)
	}
	self, ok := ctx.FighterAt(1, 8)
	if !ok || self != 100002 {
		t.Fatalf("FighterAt(1,8) 应寻址玩家 100002，实得 (%d,%v)", self, ok)
	}
	atk, ok := ctx.AttrOf(100002, "iAttack")
	if !ok || atk != 307 {
		t.Fatalf("玩家 iAttack 应为 307（实时引用 PlayerState.Attrs），实得 (%d,%v)", atk, ok)
	}
	hp, maxHP, ok := ctx.HPInfoOf(zhanmoFighterID)
	if !ok || hp != fightEnemyHP || maxHP != fightEnemyHP {
		t.Fatalf("怪血量应为 %d/%d，实得 (%d,%d,%v)", fightEnemyHP, fightEnemyHP, hp, maxHP, ok)
	}
	if _, _, ok := ctx.HPInfoOf(12345); ok {
		t.Fatal("未登记单位不应查到血量")
	}
}
