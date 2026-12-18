package handlers

import (
	"testing"
	"time"

	"fs2server"
)

// shajie_llt_internal_test.go —— 玲珑塔阶段引擎守卫（2026-12-14）。
//
// 覆盖本次重设计新增的三条数据驱动通路：
//   1) patrols[].fight：撞见大傀儡时按「娃娃守护」编成开战（不再退回通用模板）；
//   2) blind_patrols：真眼识破让大傀儡失明一段时间，期间不触发明雷战；
//   3) item_use 有形修复者：裂隙萤火在场上推实体、307 一击即死、本局不再恢复。
// 任务 id 只作为取数据的索引，分支判断全部在 Go 侧按数据走。

// lltFixture 进入玲珑塔并接好阶段引擎需要的钩子。
func lltFixture(t *testing.T) *flowFixture {
	t.Helper()
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	// 玲珑塔要求 81 级、四阶境界：把测试三人抬到能进本。
	for _, uid := range []uint32{1, 2, 3} {
		a := f.w.ByUID(uid)
		if a == nil || a.State == nil {
			t.Fatalf("缺 uid=%d 的世界角色", uid)
		}
		a.State.Level = 90
		a.State.JIngjie = 4
	}
	f.vm.SetCopyName(f.teamID, "玲珑塔")
	f.vm.SetCopyID(f.teamID, 105)
	f.vm.SetSelection(f.teamID, 1, "普通")
	f.flow.MoveEntity = func(uid uint32, id, fromX, fromY, toX, toY int32) {
		f.moved = append(f.moved, stageMove{uid: uid, id: id, fromX: fromX, fromY: fromY, toX: toX, toY: toY})
	}
	f.flow.RebuildPlayer = func(uid uint32, icon int32) {
		f.rebuilt = append(f.rebuilt, stageRebuild{uid: uid, icon: icon})
	}
	f.flow.now = func() time.Time { return time.Unix(1700000000, 0) }
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("玲珑塔进本失败")
	}
	return f
}

// lltToDollNode 把任务链推进到「娃娃守护」节点（sj_lltM101）。
// 破阵战 → 空文案节点 → 鲜于恒 → 楼梯 → 两个长老 → 七层幻境 → 娃娃节点。
func lltToDollNode(t *testing.T, f *flowFixture) int32 {
	t.Helper()
	scene := f.flow.stageSceneOf("玲珑塔")
	f.flow.OnStageSceneEntered(1, scene)

	// 破阵战：打完戟将，后面两个节点（空文案 / BOSS 关）自动接上。
	for _, id := range lltIDs(t, f, "sj_lltM00001") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("点戟将 %d 应开战", id)
		}
		if !f.flow.FinishStageFight(1, true) {
			t.Fatalf("破阵战应归阶段引擎结算")
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_lltM0015" {
		t.Fatalf("破阵后应到鲜于恒节点: %+v ok=%v", q, ok)
	}

	// 鲜于恒：左键点世界 NPC，按主表 process 开战。
	if !f.flow.StartBossFight(1, "鲜于恒") {
		t.Fatal("点鲜于恒应开战")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_lltM098" {
		t.Fatalf("鲜于恒后应到拾级而上: %+v ok=%v", q, ok)
	}

	// 一层楼梯口 reach。
	node, _, _ := f.flowData.Node("玲珑塔", "sj_lltM098")
	f.flow.OnStageMove(1, scene, node.Area.X, node.Area.Y)
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_lltM099" {
		t.Fatalf("到达楼梯口后应到路遇邪瞳: %+v ok=%v", q, ok)
	}

	// 二层两个长老：talk 两下完成节点。
	for _, id := range lltIDs(t, f, "sj_lltM099") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话长老 %d 应被处理", id)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_lltM101" {
		t.Fatalf("二层对话后应到娃娃节点: %+v ok=%v", q, ok)
	}
	return scene
}

// TestLlt_PatrolFightUsesConfiguredEnemies：大傀儡的明雷战走 patrols[].fight 编成。
func TestLlt_PatrolFightUsesConfiguredEnemies(t *testing.T) {
	f := lltFixture(t)
	scene := lltToDollNode(t, f)
	node, _, _ := f.flowData.Node("玲珑塔", "sj_lltM101")
	if len(node.Patrols) == 0 {
		t.Fatal("娃娃节点应配置大傀儡巡逻")
	}
	p := node.Patrols[0]

	// 乔装：进节点就该穿壳（真眼的前置）。
	if len(f.rebuilt) == 0 || f.rebuilt[0].icon == 0 {
		t.Fatal("进入娃娃节点应重建乔装外形")
	}
	if node.Patrols[0].Fight == "" {
		t.Fatal("大傀儡应配置 fight 编成")
	}

	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("走进大傀儡视野应开战")
	}
	if len(f.enemies) != 2 {
		t.Fatalf("娃娃守护编成敌数=%d want 2（数据来自 fights[].units）", len(f.enemies))
	}
	for _, e := range f.enemies {
		if e.Name != "娃娃守护·甲" && e.Name != "娃娃守护·乙" {
			t.Fatalf("明雷战敌人 %q 不是配置编成（说明退回了通用模板）", e.Name)
		}
	}

	// 打输：大傀儡留在场上，8 秒后可再撞见。
	f.flow.FinishStageFight(1, false)
	f.parts = nil
	f.flow.now = func() time.Time { return time.Unix(1700000010, 0) }

	// 真眼识破：失明 20 秒内不触发。
	f.flow.blindPatrolsFor(1, "sj_lltM101", 20)
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) != 0 {
		t.Fatalf("失明期间不应开战，实得 participants=%v", f.parts)
	}

	// 失明结束：恢复触发。
	f.flow.now = func() time.Time { return time.Unix(1700000040, 0) }
	f.flow.OnStageMove(1, scene, p.Path[0].X, p.Path[0].Y)
	if len(f.parts) == 0 {
		t.Fatal("失明结束后应恢复触发")
	}
}

// TestLlt_RepairerKilledAndDisguiseGate：萤火的有形判定（307 一击即死记录）与
// 真眼的乔装前置判定。
func TestLlt_RepairerKilledAndDisguiseGate(t *testing.T) {
	st := &fs2server.PlayerState{}
	if shajieStateOn(st, "disguise") {
		t.Fatal("未化妆时真眼前置不成立")
	}
	st.ShajieDisguise = 25002
	if !shajieStateOn(st, "disguise") {
		t.Fatal("化妆后真眼前置应成立")
	}

	if repairerKilled(st, "sj_lltM003", "firefly_a") {
		t.Fatal("没杀过萤火不应判为已死")
	}
	st.ShajieRepairKilled = []string{"sj_lltM001|clam"}
	if repairerKilled(st, "sj_lltM003", "firefly_a") {
		t.Fatal("别的节点的修复者不影响本节点")
	}
	st.ShajieRepairKilled = append(st.ShajieRepairKilled, "sj_lltM003|firefly_a")
	if !repairerKilled(st, "sj_lltM003", "firefly_a") {
		t.Fatal("杀过的萤火应判为已死（本局不再恢复槽位）")
	}
}

// lltIDs 返回玲珑塔某节点全部交互实体的实体 id（按节点内下标）。
func lltIDs(t *testing.T, f *flowFixture, quest string) []int32 {
	t.Helper()
	node, _, ok := f.flowData.Node("玲珑塔", quest)
	if !ok {
		t.Fatalf("阶段配置缺任务 %s", quest)
	}
	scene := f.flow.stageSceneOf("玲珑塔")
	ids := make([]int32, 0, len(node.Entities))
	for i := range node.Entities {
		ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
	}
	return ids
}

// lltJumpTo 把单人任务链索引直接拨到指定节点（只用于本文件名雷/旋盘用例：
// 从进本一路打到旋盘要跑完 12 个节点，与本用例要验证的机制无关）。
func lltJumpTo(t *testing.T, f *flowFixture, quest string) {
	t.Helper()
	nodes := f.flow.chainNodes("玲珑塔")
	idx := -1
	for i := range nodes {
		if nodes[i].Quest == quest {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("玲珑塔链路里没有任务 %s", quest)
	}
	f.flow.mu.Lock()
	f.flow.questCopy[1] = "玲珑塔"
	f.flow.questIndex[1] = idx
	f.flow.mu.Unlock()
	f.flow.OnStageSceneEntered(1, f.flow.stageSceneOf("玲珑塔"))
}

// TestLlt_RotaryNodePushesFireflies：旋盘节点的两只萤火作为有形实体推给全队，
// 307 一击即死并对全队记账、场上撤掉；再进节点不再推。
func TestLlt_RotaryNodePushesFireflies(t *testing.T) {
	f := lltFixture(t)
	scene := f.flow.stageSceneOf("玲珑塔")
	lltJumpTo(t, f, "sj_lltM003")
	rot, _, _ := f.flowData.Node("玲珑塔", "sj_lltM003")
	if len(rot.ItemUse.Repairers) != 2 {
		t.Fatalf("旋盘应配 2 只萤火，实得 %d", len(rot.ItemUse.Repairers))
	}
	// 两只萤火都该被推到场上。
	for i := range rot.ItemUse.Repairers {
		id := fs2server.ShajieStageItemRepairerEntityID(scene, i)
		if !pushedHas(f, 1, id) {
			t.Fatalf("萤火 #%d（id=%d）应被推到场上", i, id)
		}
	}
	flyID := fs2server.ShajieStageItemRepairerEntityID(scene, 0)
	if !f.flow.OnStageKillNPC(1, flyID) {
		t.Fatal("307 打萤火应一击即死")
	}
	if !containsID(f.removed[1], flyID) {
		t.Fatal("萤火被秒杀后应撤掉实体")
	}
	for _, uid := range []uint32{1, 2, 3} {
		st := f.w.ByUID(uid).State
		if !repairerKilled(st, "sj_lltM003", rot.ItemUse.Repairers[0].Key) {
			t.Fatalf("uid=%d 应记下杀死的萤火（全队共享）", uid)
		}
	}
	if f.flow.OnStageKillNPC(1, flyID) {
		t.Fatal("萤火已死，重复 307 应忽略")
	}
	// 再进节点：已死的萤火不再推送。
	before := pushedCount(f, 1, flyID)
	f.flow.OnStageSceneEntered(1, scene)
	if pushedCount(f, 1, flyID) != before {
		t.Fatal("被杀掉的萤火不应再次推送")
	}
}
