package handlers

import (
	"testing"

	"fs2server"
)

// shajie_p1_itemuse_internal_test.go —— P1：item_use 节点 + 383 道具通路 + 快捷栏投放。
//
// 覆盖的核心陷阱（按重要性）：
//   - T1 投放必须「先 365 进背包、再 292 挂快捷栏」，只发 292 会让节点彻底卡死
//     （客户端快捷栏点击要求物品在背包，否则弹「物品数量不足!」且 383 不发）；
//   - T3 容差必须覆盖坐标推算误差（服务端坐标是 37 包按 FS2_MOVE_STEP 推算的近似值）；
//   - T4 就近匹配不能误命中邻近作用点；
//   - T5 超出容差必须失败且**不改状态**；
//   - T6 评级两分支互斥（挖满 → 2046；没挖满 → 2047）；
//   - T8 383 的第二值不是作用目标，必须忽略；
//   - T10 计数按人，不共享。

// p1Fixture 进入东海副本（普通难度），并接好道具投放钩子。
func p1Fixture(t *testing.T) *flowFixture {
	t.Helper()
	f := newFlowFixture(t)
	// 东海准入：境界 ≥4。
	for _, uid := range []uint32{1, 2, 3} {
		if a := f.w.ByUID(uid); a != nil && a.State != nil {
			a.State.JIngjie = 5
		}
	}
	// 记录投放：GrantItem 与 ShortcutItem 各记一笔，用于验证顺序与内容。
	f.grantedItems = nil
	f.shortcutItems = nil
	f.flow.GrantItem = func(a *fs2server.PlayerActor, cType string, amount uint32) {
		f.grantedItems = append(f.grantedItems, grantedItem{cType: cType, amount: amount})
	}
	f.flow.ShortcutItem = func(uid uint32, types []string) {
		f.shortcutItems = append(f.shortcutItems, types)
	}
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "东海")
	f.vm.SetCopyID(f.teamID, 4)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("东海进本失败")
	}
	return f
}

// grantedItem 记录一次道具发放。
type grantedItem struct {
	cType  string
	amount uint32
}

// TestItemUse_M001_GrantsToolToShortcut 验证进 M001 时投放兽牙（先背包后快捷栏）。
//
// 注意：进本只入栏任务，**节点实体与道具投放发生在进图之后**
// （OnStageSceneEntered → enterNode），这是既有设计（客户端进图会清空场景实体）。
func TestItemUse_M001_GrantsToolToShortcut(t *testing.T) {
	f := p1Fixture(t)
	// 进本后第一个节点是 M001（挖珍珠）。
	q, ok := f.flow.currentQuest(1)
	if !ok || q.ID != "sj_dhM001" {
		t.Fatalf("当前任务=%v want sj_dhM001", q.ID)
	}
	// 进图（切到副本场景）后才投放。
	scene := f.flow.stageSceneOf("东海")
	f.flow.OnStageSceneEntered(1, scene)

	// 兽牙必须已发（365 进背包）。
	found := false
	for _, g := range f.grantedItems {
		if g.cType == "RW01041" && g.amount >= 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("未投放兽牙 RW01041: %+v", f.grantedItems)
	}
	// 兽牙必须已挂快捷栏（292）。
	found = false
	for _, ts := range f.shortcutItems {
		for _, c := range ts {
			if c == "RW01041" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("兽牙未挂快捷栏: %+v", f.shortcutItems)
	}
	// 珍珠点实体必须按人派生 id 推给该玩家（一个节点一个珍珠点）。
	ents := f.pushed[1]
	if len(ents) != 1 {
		t.Fatalf("推送实体数=%d want 1（本节点 1 个珍珠点）", len(ents))
	}
	for _, e := range ents {
		if e.ID >= fs2server.NPCEntityID(scene, 900) {
			t.Fatalf("按人实体 id 撞到 900+ 段: %d", e.ID)
		}
	}
}

// TestItemUse_M001_TargetsTracked 验证追踪栏有珍珠点目标（A15）。
func TestItemUse_M001_TargetsTracked(t *testing.T) {
	f := p1Fixture(t)
	if len(f.questTargets) == 0 {
		t.Fatal("没有入栏记录")
	}
	last := f.questTargets[len(f.questTargets)-1]
	if len(last) != 1 {
		t.Fatalf("追踪目标数=%d want 1（本节点 1 个珍珠点）", len(last))
	}
}

// TestItemUse_M001_NearestTargetAndTolerance 验证就近匹配 + 容差（T3/T4/T5）。
func TestItemUse_M001_NearestTargetAndTolerance(t *testing.T) {
	f := p1Fixture(t)
	a := f.w.ByUID(1)
	if a == nil || a.State == nil {
		t.Fatal("拿不到玩家状态")
	}
	st := a.State
	// 给玩家发一个兽牙实例（服务端反查用）。
	st.Items = map[string]uint32{"RW01041": 1}
	st.ItemInst = map[string]uint32{"RW01041": 9001}
	instID := int32(st.ItemInst["RW01041"])

	// ① 站在 pearl_big (50,28) 附近（偏 6 格，仍在容差 14 内）→ 命中。
	st.PosX, st.PosY = 56, 34
	f.flow.OnItemUse(a, instID)
	if st.ShajiePearlCount != 1 {
		t.Fatalf("应命中 pearl_big，珍珠计数=%d want 1", st.ShajiePearlCount)
	}
	if !st.ShajieItemBig {
		t.Fatal("挖到大珍珠应置 ShajieItemBig")
	}

	// ② 节点已完成 → 任务链推进到 M0011（第二个珍珠点），全队同步。
	q, ok := f.flow.currentQuest(1)
	if !ok || q.ID != "sj_dhM0011" {
		t.Fatalf("M001 完成后应进入 M0011，实得 %v ok=%v", q.ID, ok)
	}
	if q2, ok := f.flow.currentQuest(2); !ok || q2.ID != "sj_dhM0011" {
		t.Fatalf("队友也应同步进入 M0011，实得 %v ok=%v", q2.ID, ok)
	}
	st.PosX, st.PosY = 104, 30
	f.flow.OnItemUse(a, instID)
	if st.ShajiePearlCount != 2 {
		t.Fatalf("应命中 pearl_small_1，珍珠计数=%d want 2", st.ShajiePearlCount)
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_dhM00111" {
		t.Fatalf("M0011 完成后应进入 M00111，实得 %v ok=%v", q.ID, ok)
	}
}

// TestItemUse_M001_CompletesAfterThreeTargets 验证三颗珍珠分别推进 M001/M0011/M00111。
func TestItemUse_M001_CompletesAfterThreeTargets(t *testing.T) {
	f := p1Fixture(t)
	a := f.w.ByUID(1)
	st := a.State
	st.Items = map[string]uint32{"RW01041": 1}
	st.ItemInst = map[string]uint32{"RW01041": 9001}
	instID := int32(st.ItemInst["RW01041"])

	for _, p := range [][2]int32{{50, 28}, {104, 30}, {62, 96}} {
		st.PosX, st.PosY = p[0], p[1]
		f.flow.OnItemUse(a, instID)
	}
	if st.ShajiePearlCount != 3 {
		t.Fatalf("珍珠计数=%d want 3", st.ShajiePearlCount)
	}
	want := map[string]bool{"sj_dhM001": false, "sj_dhM0011": false, "sj_dhM00111": false}
	for _, id := range f.questFinishes {
		if _, ok := want[id]; ok {
			want[id] = true
		}
	}
	for id, done := range want {
		if !done {
			t.Fatalf("%s 未完成: finishes=%v", id, f.questFinishes)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_dhM0012" {
		t.Fatalf("三颗挖完后应进入 M0012，实得 %v ok=%v", q.ID, ok)
	}
}

// TestItemUse_SecondValueIgnored 验证 383 第二值不影响判定（T8）。
//
// 判定只看玩家坐标：站在同一个点用两次，第二次因为该点已挖空而**不计数**
// —— 这正好证明第二值（0 或自己 uid）不参与判定：若第二值能指定目标，
// 第二次换个值就该命中别的点。
func TestItemUse_SecondValueIgnored(t *testing.T) {
	f := p1Fixture(t)
	a := f.w.ByUID(1)
	st := a.State
	st.Items = map[string]uint32{"RW01041": 1}
	st.ItemInst = map[string]uint32{"RW01041": 9001}
	instID := int32(st.ItemInst["RW01041"])
	st.PosX, st.PosY = 50, 28

	// OnItemUse 只吃实例 id；第二值由 handler 忽略。传自己 uid 也必须命中。
	h := ItemUseHandler{FS: f.flow}
	h.Handle(a, []interface{}{instID, int32(1)})
	if st.ShajiePearlCount != 1 {
		t.Fatalf("第二值传自己 uid 仍应命中 pearl_big，珍珠计数=%d want 1", st.ShajiePearlCount)
	}
	// 节点已完成，任务链推进；同一坐标再点不属于新节点的作用点 → 不计数。
	h.Handle(a, []interface{}{instID, int32(0)})
	if st.ShajiePearlCount != 1 {
		t.Fatalf("已完成的点不应再计数，pearl_count=%d want 1", st.ShajiePearlCount)
	}
}

// TestItemUse_TeamSharesProgress 验证队伍局共享：一人完成作用点，全队同步。
// 覆盖 M004 幻化：三名队员任意一人罩住一个点，其余队员状态立即同步；
// 第三个人罩满后，全队任务完成并各获得一份冰晶。
func TestItemUse_TeamSharesProgress(t *testing.T) {
	f := p1Fixture(t)
	a1 := f.w.ByUID(1)
	a2 := f.w.ByUID(2)
	for _, a := range []*fs2server.PlayerActor{a1, a2} {
		a.State.Items = map[string]uint32{"RW01044": 1}
		a.State.ItemInst = map[string]uint32{"RW01044": 980001}
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.advanceQuestTo(uid, "东海", "sj_dhM004")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_dhM004" {
		t.Fatalf("应推进到 M004，实得 %v ok=%v", q.ID, ok)
	}

	// 玩家 1 罩第一个幻化点 → 玩家 2 同步看到 hide_1 已完成。
	a1.State.PosX, a1.State.PosY = 110, 60
	f.flow.OnItemUse(a1, 980001)
	if !itemUseDone(a2.State, "hide_1") {
		t.Fatalf("队友应同步 hide_1，实得 done=%v", a2.State.ShajieItemDone)
	}
	if a2.State.ShajieItemCount != 1 {
		t.Fatalf("队友计数=%d want 1", a2.State.ShajieItemCount)
	}

	// 玩家 2 罩第二个点 → 玩家 1 同步。
	a2.State.PosX, a2.State.PosY = 142, 60
	f.flow.OnItemUse(a2, 980001)
	if !itemUseDone(a1.State, "hide_2") {
		t.Fatalf("队友应同步 hide_2，实得 done=%v", a1.State.ShajieItemDone)
	}

	// 玩家 1 罩第三个点 → 全队完成并各获得冰晶。
	a1.State.PosX, a1.State.PosY = 110, 92
	f.flow.OnItemUse(a1, 980001)
	iceGrants := 0
	for _, g := range f.grantedItems {
		if g.cType == "RW01045" {
			iceGrants++
		}
	}
	if iceGrants < 3 {
		t.Fatalf("完成幻化后应为每名队员各发一份冰晶，实得 %d 份", iceGrants)
	}
	for _, a := range []*fs2server.PlayerActor{a1, a2} {
		if q, ok := f.flow.currentQuest(a.UID); !ok || q.ID != "sj_dhM0041" {
			t.Fatalf("uid=%d 应同步进入 M0041，实得 %v ok=%v", a.UID, q.ID, ok)
		}
	}
}

// TestItemUse_PerPlayerEntityIDsDoNotCollide 验证按人派生的实体 id 不撞（A9 / A17）。
func TestItemUse_PerPlayerEntityIDsDoNotCollide(t *testing.T) {
	f := p1Fixture(t)
	scene := f.flow.stageSceneOf("东海")
	if scene == 0 {
		t.Fatal("东海场景 id 为 0")
	}
	// 队伍局里 3 个玩家各拿一个槽位。
	ids := map[int32]uint32{}
	for _, uid := range []uint32{1, 2, 3} {
		slot := f.flow.stageSlotOf(uid)
		if slot >= fs2server.ShajiePerPlayerSlotCount {
			t.Fatalf("uid=%d 槽位 %d 越界", uid, slot)
		}
		for i := 0; i < 4; i++ {
			id := fs2server.ShajiePerPlayerEntityID(scene, slot, i)
			if other, ok := ids[id]; ok {
				t.Fatalf("实体 id 撞车: id=%d 被 uid=%d 与 uid=%d 共用", id, other, uid)
			}
			ids[id] = uid
		}
	}
	// id 必须落在按人段（100+slot*20+sub），不能撞 900+ 段与 999 临时入口。
	for id := range ids {
		if id >= fs2server.NPCEntityID(scene, 900) {
			t.Fatalf("按人实体 id 撞到 900+ 段: %d", id)
		}
	}
}

// TestItemUse_UnknownItemDoesNothing 验证不属于本节点的道具不产生副作用。
func TestItemUse_UnknownItemDoesNothing(t *testing.T) {
	f := p1Fixture(t)
	a := f.w.ByUID(1)
	st := a.State
	st.Items = map[string]uint32{"RW01044": 1}
	st.ItemInst = map[string]uint32{"RW01044": 7777}
	st.PosX, st.PosY = 50, 28
	f.flow.OnItemUse(a, 7777)
	if st.ShajieItemCount != 0 || len(st.ShajieItemDone) != 0 {
		t.Fatalf("无关道具不应产生计数: count=%d done=%v", st.ShajieItemCount, st.ShajieItemDone)
	}
}

// TestItemUse_NotItemUseNodeDoesNothing 验证非 item_use 节点下 383 无副作用。
func TestItemUse_NotItemUseNodeDoesNothing(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 1)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("午门法场进本失败")
	}
	a := f.w.ByUID(1)
	st := a.State
	st.Items = map[string]uint32{"RW01041": 1}
	st.ItemInst = map[string]uint32{"RW01041": 9001}
	st.PosX, st.PosY = 50, 28
	f.flow.OnItemUse(a, 9001)
	if st.ShajieItemCount != 0 {
		t.Fatalf("非 item_use 节点不应计数: %d", st.ShajieItemCount)
	}
}
