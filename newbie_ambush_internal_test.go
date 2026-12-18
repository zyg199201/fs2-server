package fs2server

// newbie_ambush_internal_test.go —— M010 忍怒捡石「暗雷战斗」回归测试。
//
// 用户 2026-12-11 需求：任务追踪写的是「采 10 颗玉石（暗雷战斗）」，但实现是
// 点河边石精 NPC 开战。改为：在石场河边一带走动随机遇敌（不点 NPC），每场
// 战斗 5 只石精，打两场（共采 10 颗玉石）完成 M010。
//
// 2026-12-11 二次修正：首版暗雷区设 (210,70) 半径 26，真机实测玩家可走区域
// 到不了那里（追踪点在不可走格上），玩家在 (148~229, 11~50) 一带走动时几乎
// 都在区外，只触发了第一场。改为 (195,45) 半径 32，覆盖石场周边可行走区域。

import (
	questcfg "fs2server/internal/quest"
	"testing"
	"time"
)

// newbieAmbushTestState 造一个处于 M010 第 2 步（暗雷采集）的 6 级玩家。
func newbieAmbushTestState() *PlayerState {
	st := newEscortTestState(6)
	st.NewbieStage = 10
	st.NewbieStep = 1
	st.NewbieCount = 0
	st.NewbieAmbushAcc = 0
	st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
	st.SceneID = 1001
	st.PosX, st.PosY = 195, 45 // 暗雷区中心（newbie_quest.json 配置）
	return st
}

// newbieAmbushTestStep 取 M010 第 2 步配置并校验是暗雷步骤。
func newbieAmbushTestStep(t *testing.T) *questcfg.NewbieStepCfg {
	t.Helper()
	if err := questcfg.LoadNewbieConfig(); err != nil {
		t.Fatalf("加载 newbie_quest.json 失败: %v", err)
	}
	cfg := questcfg.NewbieStageCfgByNo(10)
	if cfg == nil || len(cfg.Steps) != 3 {
		t.Fatalf("M010 步骤配置错: %+v", cfg)
	}
	step := &cfg.Steps[1]
	if !step.Ambush {
		t.Fatalf("M010 第 2 步必须是暗雷步骤: %+v", step)
	}
	return step
}

// TestNewbieAmbushConfigLoad M010 采集步骤的暗雷口径：每场 5 只石精、采 10 颗、
// 走 12 格遇敌、半径 32 格；并且不再刷出可点击的石精动态 NPC。
func TestNewbieAmbushConfigLoad(t *testing.T) {
	step := newbieAmbushTestStep(t)
	if step.Count != 10 || step.FightKillCount != 5 {
		t.Fatalf("采集口径错: count=%d kill=%d（要采 10 颗、每场 5 颗）",
			step.Count, step.FightKillCount)
	}
	if step.FightName != "石精" || step.FightShape != 32044 || step.FightAttack != 30 {
		t.Fatalf("石精配置错: name=%q shape=%d attack=%d",
			step.FightName, step.FightShape, step.FightAttack)
	}
	if got := questcfg.NewbieAmbushRadius(step); got != 32 {
		t.Fatalf("暗雷区半径=%d want 32", got)
	}
	if got := questcfg.NewbieAmbushStepLen(step); got != 12 {
		t.Fatalf("暗雷触发步数=%d want 12", got)
	}
	// 暗雷不该再有可点击的石精实体，否则又回到「点 NPC 开战」。
	for _, n := range questcfg.NewbieSpawnForStep(10, 1) {
		if n.Name == "石精" {
			t.Fatalf("M010 仍会刷出石精动态 NPC: %+v", n)
		}
	}
	// 未配置时回退默认值（其他暗雷步骤复用）。
	if got := questcfg.NewbieAmbushRadius(&questcfg.NewbieStepCfg{}); got != questcfg.NewbieAmbushRadiusDefault {
		t.Fatalf("默认半径=%d want %d", got, questcfg.NewbieAmbushRadiusDefault)
	}
	if got := questcfg.NewbieAmbushStepLen(&questcfg.NewbieStepCfg{}); got != questcfg.NewbieAmbushStepDefault {
		t.Fatalf("默认步数=%d want %d", got, questcfg.NewbieAmbushStepDefault)
	}
}

// TestNewbieAmbushArea 暗雷区判定：中心/边界在区内，越界一格出区，跨场景出区。
func TestNewbieAmbushArea(t *testing.T) {
	step := newbieAmbushTestStep(t)
	st := newbieAmbushTestState()
	if !newbieInAmbushArea(st, step) {
		t.Fatal("暗雷区中心应判定为区内")
	}
	st.PosX, st.PosY = 195+32, 45-32
	if !newbieInAmbushArea(st, step) {
		t.Fatal("(227,13) 应在区边界内")
	}
	st.PosX, st.PosY = 195+33, 45
	if newbieInAmbushArea(st, step) {
		t.Fatal("(228,45) 应出区")
	}
	st.PosX, st.PosY = 195, 45
	st.SceneID = 1002
	if newbieInAmbushArea(st, step) {
		t.Fatal("跨场景不应判定为区内")
	}
}

// TestNewbieAmbushAccumulate 走动累计：区外不计；区内累计满 12 格触发一次并清零；
// 单帧大跳（37 包卡顿积分）只算 8 格。
func TestNewbieAmbushAccumulate(t *testing.T) {
	step := newbieAmbushTestStep(t)
	st := newbieAmbushTestState()

	// 区外一路走 30 格：不累计、不触发。
	st.PosX, st.PosY = 60, 100
	for i := 0; i < 5; i++ {
		st.PosX += 6
		if newbieAmbushAccumulate(st, step) {
			t.Fatal("区外走动不应触发暗雷")
		}
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("区外累计应为 0，实得 %d", st.NewbieAmbushAcc)
	}

	// 进区第一步只对齐坐标基准。
	st.PosX, st.PosY = 170, 45
	if newbieAmbushAccumulate(st, step) {
		t.Fatal("首次进区只对齐基准，不应触发")
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("首次对齐不应累计，实得 %d", st.NewbieAmbushAcc)
	}

	// 单帧跳 50 格（仍在区内）：只算 8 格，不触发。
	st.PosX = 220
	if newbieAmbushAccumulate(st, step) {
		t.Fatal("单帧大跳封顶 8 格，不应直接触发")
	}
	if st.NewbieAmbushAcc != 8 {
		t.Fatalf("单帧大跳累计=%d want 8（封顶）", st.NewbieAmbushAcc)
	}

	// 再走 4 格：累计 12 → 触发并清零。
	st.PosX = 216
	if !newbieAmbushAccumulate(st, step) {
		t.Fatal("区内累计满 12 格应触发暗雷")
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("触发后累计应清零，实得 %d", st.NewbieAmbushAcc)
	}
}

// TestNewbieAmbushFightTrigger 移动触发服务端主动开战：敌人 5 只石精、
// 来源 FightModeNewbie、低攻击力（6 级角色扛得住）。
func TestNewbieAmbushFightTrigger(t *testing.T) {
	st := newbieAmbushTestState()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond
	t.Cleanup(func() {
		if fs := sess.getBattle(); fs != nil {
			fs.stopBattleTimer()
			fs.killTurnTimer()
		}
	})

	// 进区第一步：只对齐，不遇敌。
	srv.newbie().NewbieOnMove(st, sess)
	if sess.getBattle() != nil {
		t.Fatal("进区第一步不应立即开战")
	}
	// 走 6 格：累计 6，未到阈值。
	st.PosX += 6
	srv.newbie().NewbieOnMove(st, sess)
	if sess.getBattle() != nil {
		t.Fatal("走 6 格不应触发（阈值 12 格）")
	}
	// 再走 6 格：累计 12 → 主动开暗雷战斗。
	st.PosX += 6
	srv.newbie().NewbieOnMove(st, sess)
	fs := sess.getBattle()
	if fs == nil || !fs.Active {
		t.Fatal("区内走满 12 格应触发暗雷战斗")
	}
	if fs.Mode != FightModeNewbie {
		t.Fatalf("暗雷战斗来源=%v want FightModeNewbie", fs.Mode)
	}
	if len(fs.Enemies) != newbieAmbushEnemyCount {
		t.Fatalf("暗雷战斗敌人=%d want %d", len(fs.Enemies), newbieAmbushEnemyCount)
	}
	for _, e := range fs.Enemies {
		if e.Name != "石精" {
			t.Fatalf("敌人应为石精: %+v", e)
		}
		if e.Shape != 32044 {
			t.Fatalf("石精形象=%d want 32044", e.Shape)
		}
		if e.Attack != 30 {
			t.Fatalf("石精攻击力=%d want 30（5 只按默认 500 会秒掉 6 级角色）", e.Attack)
		}
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("开战后累计应清零，实得 %d", st.NewbieAmbushAcc)
	}
}

// TestNewbieAmbushTwoFightsComplete 两场战斗完成 M010：每场 +5 颗玉石，
// 第二场后从暗雷步骤推进到「回监工处交差」。
func TestNewbieAmbushTwoFightsComplete(t *testing.T) {
	st := newbieAmbushTestState()
	sess, _ := newEscortSession(t, st)

	// 第一场胜利：采集 +5，仍在暗雷步骤。
	sess.s.newbie().NewbieOnFightEnd(st, sess, true, 0)
	if st.NewbieStage != 10 || st.NewbieStep != 1 {
		t.Fatalf("第一场后应仍在 M010 暗雷步骤，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if st.NewbieCount != 5 {
		t.Fatalf("第一场后采集进度=%d want 5", st.NewbieCount)
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("第一场后暗雷累计应清零，实得 %d", st.NewbieAmbushAcc)
	}

	// 第二场胜利：采集满 10 颗 → 推进到回监工交差。
	sess.s.newbie().NewbieOnFightEnd(st, sess, true, 0)
	if st.NewbieStage != 10 || st.NewbieStep != 2 {
		t.Fatalf("两场后应进入回监工交差步骤，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
}

// TestNewbieAmbushRealTrajectory 真机轨迹回归（2026-12-11 10:16~10:20 客户端
// 坐标上报，用户实测「只触发一场」）。旧配置 (210,70 半径 26) 下战后轨迹几乎
// 全程在区外；新配置 (195,45 半径 32) 用同一串坐标应能连续触发两场。
func TestNewbieAmbushRealTrajectory(t *testing.T) {
	step := newbieAmbushTestStep(t)
	st := newbieAmbushTestState()
	st.NewbieAmbushAcc, st.NewbieAmbushX, st.NewbieAmbushY = 0, 0, 0

	// 第一场前：10:16:37~10:16:42 的坐标上报（新坐标）。
	first := [][2]int32{{189, 49}, {202, 45}, {194, 45}}
	fired := 0
	for _, pt := range first {
		st.PosX, st.PosY = pt[0], pt[1]
		if newbieAmbushAccumulate(st, step) {
			fired++
		}
	}
	if fired != 1 {
		t.Fatalf("第一段轨迹应触发 1 场，实得 %d", fired)
	}

	// 胜利结算：对齐坐标基准（与 NewbieOnFightEnd 一致）。
	sess, _ := newEscortSession(t, st)
	sess.s.newbie().NewbieOnFightEnd(st, sess, true, 0)

	// 第一场结束回城后：10:17:00~10:20:22 的真实坐标上报（新坐标）。
	after := [][2]int32{
		{202, 23}, {184, 21}, {191, 28}, {201, 26}, {196, 25}, {186, 30},
		{185, 30}, {191, 28}, {178, 12}, {172, 18}, {173, 31}, {192, 28},
		{194, 46}, {186, 50}, {161, 45}, {148, 36}, {155, 36}, {170, 46},
		{194, 35}, {206, 28}, {188, 31}, {185, 27}, {178, 20}, {182, 33},
		{192, 22}, {204, 11}, {227, 17}, {229, 24}, {210, 36}, {207, 31},
		{184, 45}, {194, 43}, {193, 32}, {181, 34}, {173, 29}, {181, 30},
	}
	second := false
	for _, pt := range after {
		st.PosX, st.PosY = pt[0], pt[1]
		if newbieAmbushAccumulate(st, step) {
			second = true
			break
		}
	}
	if !second {
		t.Fatal("战后真实轨迹应触发第二场暗雷（旧配置在此轨迹下只出一场）")
	}
}

// TestNewbieAmbushOnlyInStep 只有暗雷步骤才会遇敌：抓蛇环（M006）在暗雷区里
// 乱走也不会凭空开战。
func TestNewbieAmbushOnlyInStep(t *testing.T) {
	st := newbieAmbushTestState()
	st.NewbieStage = 6
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)
	for i := 0; i < 5; i++ {
		st.PosX += 6
		sess.s.newbie().NewbieOnMove(st, sess)
	}
	if sess.getBattle() != nil {
		t.Fatal("非暗雷步骤移动不应触发战斗")
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("非暗雷步骤不应累计，实得 %d", st.NewbieAmbushAcc)
	}
}

// TestNewbieAmbushOutsideArea 不在暗雷区走动不遇敌（区外走满 60 格也不开战）。
func TestNewbieAmbushOutsideArea(t *testing.T) {
	st := newbieAmbushTestState()
	st.PosX, st.PosY = 60, 100
	sess, _ := newEscortSession(t, st)
	for i := 0; i < 10; i++ {
		st.PosX += 6
		sess.s.newbie().NewbieOnMove(st, sess)
		if sess.getBattle() != nil {
			t.Fatal("暗雷区外走动不应触发暗雷战斗")
		}
	}
	if st.NewbieAmbushAcc != 0 {
		t.Fatalf("区外累计应为 0，实得 %d", st.NewbieAmbushAcc)
	}
}
