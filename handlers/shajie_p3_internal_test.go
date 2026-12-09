package handlers

import (
	"testing"
	"time"

	"fs2server"
)

// shajie_p3_internal_test.go —— P3 守卫：乔装变身、潜行刍狗、工匠即死、赶官兵计时。
// 全部按 shajie_flow_data.json 的数据驱动口径断言，Go 侧不写死副本名与任务 id
// （测试里出现任务 id 只是取数据的索引，不参与任何分支判断）。

// p3Fixture 进入午门法场并接好 P3 需要的钩子（移动帧 / 外形重建 / 固定时钟）。
func p3Fixture(t *testing.T) *flowFixture {
	t.Helper()
	f := stageFixture(t)
	f.moved = nil
	f.rebuilt = nil
	f.flow.MoveEntity = func(uid uint32, id, fromX, fromY, toX, toY int32) {
		f.moved = append(f.moved, stageMove{uid: uid, id: id, fromX: fromX, fromY: fromY, toX: toX, toY: toY})
	}
	f.flow.RebuildPlayer = func(uid uint32, icon int32) {
		f.rebuilt = append(f.rebuilt, stageRebuild{uid: uid, icon: icon})
	}
	f.flow.now = func() time.Time { return time.Unix(1700000000, 0) }
	return f
}

// pushedHas 判断某玩家是否被推过指定 id 的动态实体。
func pushedHas(f *flowFixture, uid uint32, id int32) bool {
	return pushedCount(f, uid, id) > 0
}

// pushedCount 统计某玩家被推送指定 id 实体的次数（判断「有没有再推一次」）。
func pushedCount(f *flowFixture, uid uint32, id int32) int {
	n := 0
	for _, e := range f.pushed[uid] {
		if e.ID == id {
			n++
		}
	}
	return n
}

// p3ToM006 把任务链从 M001 推到 M006（不含驱赶），供乔装/驱赶用例复用。
func p3ToM006(t *testing.T, f *flowFixture) {
	t.Helper()
	for _, id := range stageIDs(t, f, "sj_wmfcM001") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("点击线人 %d 应开战", id)
		}
		f.flow.FinishStageFight(1, true)
	}
	for _, id := range stageIDs(t, f, "sj_wmfcM002") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话 %d 应被处理", id)
		}
	}
	for _, id := range stageIDs(t, f, "sj_wmfcM003") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("点击守城官兵 %d 应开战", id)
		}
		f.flow.FinishStageFight(1, true)
	}
	goUpCityTower(t, f)
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点白眼娘应开战")
	}
	// onFightEnd 按参战者逐人结算：三名成员各自推进任务链。
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM006" {
		t.Fatalf("应推进到 M006: %+v ok=%v", q, ok)
	}
}

// TestP3_PatrolVisionStartsFight：落点进入刍狗视野即开战（明雷怪），并给全队记
// 「未避开刍狗」；视野外不触发；战斗失败后刍狗仍在、可再次触发。
func TestP3_PatrolVisionStartsFight(t *testing.T) {
	f := p3Fixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	f.flow.OnStageSceneEntered(1, scene)
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	if len(node.Patrols) == 0 {
		t.Fatal("M001 应配置巡逻刍狗")
	}
	p := node.Patrols[0]

	// 入口在视野外：不触发战斗。
	f.flow.OnStageMove(1, scene, 28, 159)
	if len(f.parts) != 0 {
		t.Fatalf("视野外不应开战，实得 participants=%v", f.parts)
	}
	if f.w.ByUID(1).State.ShajieDogSpotted {
		t.Fatal("视野外不应记未避开")
	}

	// 走进视野：开战并给全队记未避开。
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("进入视野应开战")
	}
	for _, uid := range []uint32{1, 2, 3} {
		if !f.w.ByUID(uid).State.ShajieDogSpotted {
			t.Fatalf("uid=%d 应记未避开刍狗", uid)
		}
	}

	// 战斗失败：刍狗仍在，拨过 8 秒触发冷却后可再次触发。
	if !f.flow.FinishStageFight(1, false) {
		t.Fatal("明雷战斗应归阶段引擎结算")
	}
	f.parts = nil
	f.flow.now = func() time.Time { return time.Unix(1700000100, 0) }
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("失败后刍狗应仍在，可再次开战")
	}
}

// TestP3_RepairerInstantKillAndRepair：刍狗被破坏后工匠出场；307 打工匠即死并计数；
// 工匠死后刍狗到点仍自行恢复（工匠可重复出场，31027「秒杀 7 个工匠」可达的前提）；
// 工匠活着到点同样把刍狗修好。
func TestP3_RepairerInstantKillAndRepair(t *testing.T) {
	f := p3Fixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	f.flow.OnStageSceneEntered(1, scene)
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	p := node.Patrols[0]
	if p.Repairer == nil {
		t.Fatal("第一只刍狗应配置工匠")
	}
	dogID := fs2server.ShajieStagePatrolEntityID(scene, 0)
	repairerID := fs2server.ShajieStageRepairerEntityID(scene, 0)

	// 撞见并打赢：刍狗被破坏，工匠出场。
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	f.flow.FinishStageFight(1, true)
	if !containsID(f.removed[1], dogID) {
		t.Fatal("刍狗被破坏后应撤掉")
	}
	if !pushedHas(f, 1, repairerID) {
		t.Fatal("工匠应出场")
	}

	// 307 打工匠：即死并计数（全队共享）；重复打忽略。
	if !f.flow.OnStageKillNPC(1, repairerID) {
		t.Fatal("307 打工匠应即死")
	}
	for _, uid := range []uint32{1, 2, 3} {
		if got := f.w.ByUID(uid).State.ShajieCraftKills; got != 1 {
			t.Fatalf("uid=%d 工匠秒杀计数=%d want 1（全队共享）", uid, got)
		}
	}
	if f.flow.OnStageKillNPC(1, repairerID) {
		t.Fatal("工匠已死，重复 307 应忽略")
	}
	// 工匠死后刍狗到点仍自行恢复（2026-12-05 用户拍板：工匠可重复出场，
	// 否则配置里只有 3 只带工匠的刍狗，31027「秒杀 7 个工匠」永远不可达）。
	dogPushes := pushedCount(f, 1, dogID)
	f.flow.patrolTick(f.flow.clock().Unix() + int64(p.Repairer.RepairSec) + 1)
	if pushedCount(f, 1, dogID) != dogPushes+1 {
		t.Fatal("工匠被秒杀后刍狗到点应自行恢复并重新推送")
	}
	// 刍狗恢复后可再次被破坏 → 工匠重新出场，计数可继续累加。
	// 拨过 8 秒触发冷却（固定时钟测试需手动推进）。
	f.parts = nil
	f.flow.now = func() time.Time { return time.Unix(1700000100, 0) }
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("恢复后的刍狗应能再次撞见")
	}
	f.flow.FinishStageFight(1, true)
	if !pushedHas(f, 1, repairerID) {
		t.Fatal("刍狗再次被破坏后工匠应重新出场")
	}
	if !f.flow.OnStageKillNPC(1, repairerID) {
		t.Fatal("重新出场的工匠应能再次被秒杀")
	}
	if got := f.w.ByUID(1).State.ShajieCraftKills; got != 2 {
		t.Fatalf("工匠秒杀计数=%d want 2（可重复出场累加）", got)
	}

	// 另一只刍狗：工匠活着到点 → 刍狗修好回原位。
	p2 := node.Patrols[1]
	dog2 := fs2server.ShajieStagePatrolEntityID(scene, 1)
	f.parts = nil
	f.flow.OnStageMove(1, scene, p2.Path[0].X, p2.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("第二只刍狗也应能撞见")
	}
	f.flow.FinishStageFight(1, true)
	if !pushedHas(f, 1, fs2server.ShajieStageRepairerEntityID(scene, 1)) {
		t.Fatal("第二只刍狗的工匠应出场")
	}
	before := pushedCount(f, 1, dog2)
	f.flow.patrolTick(f.flow.clock().Unix() + int64(p2.Repairer.RepairSec) + 1)
	if pushedCount(f, 1, dog2) != before+1 {
		t.Fatal("工匠到点应把刍狗修好并重新推送")
	}
}

// TestP3_PatrolFightCooldownAndPartyMutex：触发冷却与队伍局互斥（真机 2026-12-05
// 实测「刍狗战斗一直不停触发」「战斗还没结束又触发战斗」的守卫）。
//   - 同一只狗开战后 8 秒冷却内不因玩家原地/路过再次触发；
//   - 队伍任一成员在战斗中（或阶段战斗未结算）时，队友的移动帧不开新战斗。
func TestP3_PatrolFightCooldownAndPartyMutex(t *testing.T) {
	f := p3Fixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	f.flow.OnStageSceneEntered(1, scene)
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	if len(node.Patrols) < 2 {
		t.Fatal("M001 应至少配置两只巡逻刍狗")
	}
	p1, p2 := node.Patrols[0], node.Patrols[1]

	// 队友 uid=2 处于战斗中：uid=1 走进两只狗视野交叠处也不开战。
	f.flow.IsInBattle = func(uid uint32) bool { return uid == 2 }
	f.flow.OnStageMove(1, scene, p1.Path[0].X, p1.Path[0].Y)
	f.flow.OnStageMove(1, scene, p2.Path[0].X, p2.Path[0].Y)
	if len(f.parts) != 0 {
		t.Fatal("队友战斗中不应触发新战斗（队伍互斥）")
	}
	if f.w.ByUID(1).State.ShajieDogSpotted {
		t.Fatal("被互斥拦下的落点不应记未避开刍狗")
	}

	// 恢复正常战斗判定：uid=1 触发第一只。
	f.flow.IsInBattle = func(uid uint32) bool { return false }
	f.flow.OnStageMove(1, scene, p1.Path[0].X, p1.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("无互斥时应正常触发")
	}
	flow := f.flow
	if !flow.stageFightBusy(flow.stageKeyOf(1)) {
		t.Fatal("开战后队伍局应处于战斗互斥状态")
	}

	// 冷却期内：战斗失败后原地再撞同一只不开战；拨过 8 秒后可再触发。
	if !f.flow.FinishStageFight(1, false) {
		t.Fatal("明雷战斗应归阶段引擎结算")
	}
	f.parts = nil
	f.flow.OnStageMove(1, scene, p1.Path[0].X, p1.Path[0].Y)
	if len(f.parts) != 0 {
		t.Fatal("8 秒冷却内不应再次触发同一只刍狗")
	}
	f.flow.now = func() time.Time { return time.Unix(1700000100, 0) }
	f.flow.OnStageMove(1, scene, p1.Path[0].X, p1.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("冷却过后应可再次触发")
	}
}

// TestP3_GuardTimeoutFight：M006 守卫倒计时（官方 2011-05 口径 + 2026-12-05 用户
// 补充）：乔装进入驱赶节点起 30 秒倒计时；到点触发守卫战（12 名守卫）；
// 战斗胜利 = 剩余守卫全部清除、节点完成；失败 = 倒计时重启。
func TestP3_GuardTimeoutFight(t *testing.T) {
	f := p3Fixture(t)
	p3ToM006(t, f)

	// 进入 M006（乔装套用）即武装倒计时：deadline = now + 30。
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM006")
	if node.GuardTimeoutSec != 30 || node.GuardFight == "" {
		t.Fatalf("M006 应配 30 秒守卫倒计时与守卫战编成: %d/%s", node.GuardTimeoutSec, node.GuardFight)
	}
	// 倒计时未到：patrolTick 不触发守卫战。
	f.parts = nil
	f.flow.patrolTick(f.flow.clock().Unix())
	if len(f.parts) != 0 {
		t.Fatal("倒计时未到不应触发守卫战")
	}

	// 到点：触发守卫战，编成 12 名守卫。
	f.flow.patrolTick(f.flow.clock().Unix() + int64(node.GuardTimeoutSec) + 1)
	if len(f.parts) == 0 {
		t.Fatal("倒计时到点应触发守卫战")
	}
	if len(f.enemies) != 12 {
		t.Fatalf("守卫战编成=%d want 12 名守卫", len(f.enemies))
	}

	// 胜利：剩余守卫全部清除，节点完成（推进到 M007）。
	if !f.flow.FinishStageFight(1, true) {
		t.Fatal("守卫战应归阶段引擎结算")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM007" {
		t.Fatalf("守卫战胜利后应推进到 M007: %+v ok=%v", q, ok)
	}

	// 失败路径：重新进 M006（新 fixture）→ 到点触发 → 战败 → 倒计时重启。
	g := p3Fixture(t)
	p3ToM006(t, g)
	gNode, _, _ := g.flowData.Node("午门法场", "sj_wmfcM006")
	g.flow.patrolTick(g.flow.clock().Unix() + int64(gNode.GuardTimeoutSec) + 1)
	if len(g.parts) == 0 {
		t.Fatal("失败路径：守卫战应触发")
	}
	if !g.flow.FinishStageFight(1, false) {
		t.Fatal("守卫战失败应归阶段引擎结算")
	}
	// 倒计时重启：再次到点会再触发一场守卫战（f.parts 由 StartFight 记录）。
	g.parts = nil
	g.flow.patrolTick(g.flow.clock().Unix() + int64(gNode.GuardTimeoutSec) + 1)
	if len(g.parts) == 0 {
		t.Fatal("守卫战失败后倒计时应重启并再次触发")
	}
	if !g.flow.FinishStageFight(1, true) {
		t.Fatal("二次守卫战应归阶段引擎结算")
	}
	if q, ok := g.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM007" {
		t.Fatalf("二次守卫战胜利后应推进到 M007: %+v ok=%v", q, ok)
	}
}

// TestP3_PatrolTickMovesDog：巡逻 ticker 让刍狗沿路径移动并推 30 move 帧。
func TestP3_PatrolTickMovesDog(t *testing.T) {
	f := p3Fixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	f.flow.OnStageSceneEntered(1, scene)
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	p := node.Patrols[0]
	dogID := fs2server.ShajieStagePatrolEntityID(scene, 0)

	f.moved = nil
	f.flow.patrolTick(f.flow.clock().Unix())
	moved := false
	for _, m := range f.moved {
		if m.id == dogID {
			moved = true
			if m.toX == m.fromX && m.toY == m.fromY {
				t.Fatal("巡逻移动帧的落点不应等于起点")
			}
		}
	}
	if !moved {
		t.Fatal("巡逻 ticker 应给刍狗推移动帧")
	}
	if p.Speed <= 0 {
		t.Fatal("巡逻速度必须为正")
	}
}

// TestP3_DisguiseGatesDrive：进入 M006 自动乔装；未乔装不能驱赶；驱赶记录时间戳
// 并发逃出监斩区的移动帧；M009 解除乔装。
func TestP3_DisguiseGatesDrive(t *testing.T) {
	f := p3Fixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	p3ToM006(t, f)

	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM006")
	if node.Disguise == nil || node.Zone == nil {
		t.Fatal("M006 应配置乔装与监斩区")
	}
	for _, uid := range []uint32{1, 2, 3} {
		if got := f.w.ByUID(uid).State.ShajieDisguise; got != node.Disguise.Icon {
			t.Fatalf("uid=%d 乔装 icon=%d want %d", uid, got, node.Disguise.Icon)
		}
	}
	// 数据里 rebuild=true：乔装时重建外形（变身开关已打开）。
	if len(f.rebuilt) != 3 {
		t.Fatalf("rebuild=true 应为 3 名队员重建外形，实得 %v", f.rebuilt)
	}
	// 乔装说明台词已喊话。
	if len(f.says) == 0 {
		t.Fatal("乔装应发权威说明台词")
	}

	driveIDs := driveEntityIDs(node, scene)
	// 手动清掉乔装：307 与菜单驱赶都必须被拒。
	f.w.ByUID(1).State.ShajieDisguise = 0
	if f.flow.OnStageKillNPC(1, driveIDs[0]) {
		t.Fatal("未乔装不应能驱赶")
	}
	if f.flow.OnStageEntityAction(1, driveIDs[0], fs2server.ShajieEntityDrive) {
		t.Fatal("未乔装不应能驱赶")
	}
	f.w.ByUID(1).State.ShajieDisguise = node.Disguise.Icon

	// 乔装状态下驱赶：全队记录赶走时间戳，并发逃出监斩区的移动帧。
	f.moved = nil
	for _, id := range driveIDs {
		if !f.flow.OnStageKillNPC(1, id) {
			t.Fatalf("乔装后应能驱赶 %d", id)
		}
	}
	for _, uid := range []uint32{1, 2, 3} {
		times := f.w.ByUID(uid).State.ShajieDriveTimes
		if len(times) != len(driveIDs) {
			t.Fatalf("uid=%d 赶走时间戳数=%d want %d", uid, len(times), len(driveIDs))
		}
	}
	if len(f.moved) == 0 {
		t.Fatal("驱赶应发逃出监斩区的移动帧")
	}
	for _, m := range f.moved {
		if node.Zone.Contains(m.toX, m.toY) {
			t.Fatalf("逃窜落点 (%d,%d) 仍在监斩区内", m.toX, m.toY)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM007" {
		t.Fatalf("赶走全部官兵应推进到 M007: %+v ok=%v", q, ok)
	}

	// M007 → M008 → M009：解除乔装。
	n7, _, _ := f.flowData.Node("午门法场", "sj_wmfcM007")
	f.flow.OnStageMove(1, scene, n7.Area.X, n7.Area.Y)
	if !f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("点监斩官应开战")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}
	for _, uid := range []uint32{1, 2, 3} {
		if got := f.w.ByUID(uid).State.ShajieDisguise; got != 0 {
			t.Fatalf("uid=%d M009 后应解除乔装，实得 %d", uid, got)
		}
	}
}
