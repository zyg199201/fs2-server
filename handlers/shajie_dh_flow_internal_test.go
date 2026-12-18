package handlers

import (
	shajiepkg "fs2server/internal/shajie"
	"testing"

	"fs2server"
)

// shajie_dh_flow_internal_test.go —— 东海 14 节点全链路守卫。
// 覆盖：任务链顺序、数据守卫、从进本到敖丙战的完整推进、避水珠掉落、冰晶前置。

var dhQuestOrder = []string{
	"sj_dhM001", "sj_dhM0011", "sj_dhM00111", "sj_dhM0012",
	"sj_dhM002", "sj_dhM0022", "sj_dhM0021", "sj_dhM0023",
	"sj_dhM006", "sj_dhM003", "sj_dhM004", "sj_dhM0041", "sj_dhM0042", "sj_dhM007",
}

func dhFixture(t *testing.T) *flowFixture {
	t.Helper()
	f := newFlowFixture(t)
	// 测试里直接用存档计数模拟 365 发放。
	f.flow.GrantItem = func(a *fs2server.PlayerActor, cType string, amount uint32) {
		if a != nil && a.State != nil {
			if a.State.Items == nil {
				a.State.Items = map[string]uint32{}
			}
			a.State.Items[cType] += amount
		}
	}
	f.flow.ShortcutItem = func(uid uint32, types []string) {}
	for _, uid := range []uint32{1, 2, 3} {
		if a := f.w.ByUID(uid); a != nil && a.State != nil {
			a.State.JIngjie = 5
		}
	}
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "东海")
	f.vm.SetCopyID(f.teamID, 104)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("东海进本失败")
	}
	f.flow.OnStageSceneEntered(1, f.flow.stageSceneOf("东海"))
	return f
}

// TestDH_FlowDataGuard：14 节点顺序、坐标范围、道具 id、成就条目。
func TestDH_FlowDataGuard(t *testing.T) {
	flow, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载流程: %v", err)
	}
	cp := flow.Copy("东海")
	if cp == nil {
		t.Fatal("缺东海流程")
	}
	if len(cp.Nodes) != len(dhQuestOrder) {
		t.Fatalf("东海节点数=%d want %d", len(cp.Nodes), len(dhQuestOrder))
	}
	for i, want := range dhQuestOrder {
		if cp.Nodes[i].Quest != want {
			t.Fatalf("第 %d 个节点=%s want %s", i+1, cp.Nodes[i].Quest, want)
		}
	}
	for _, n := range cp.Nodes {
		if n.ItemUse != nil {
			for _, tool := range n.ItemUse.Tools {
				switch tool.Item {
				case "RW01041", "RW01042", "RW01043", "RW01044", "RW01045":
				default:
					t.Fatalf("节点 %s 使用了非法道具 %q", n.Quest, tool.Item)
				}
				for _, tg := range tool.Targets {
					if tg.X < 0 || tg.X >= 197 || tg.Y < 0 || tg.Y >= 143 {
						t.Fatalf("节点 %s 作用点 %s 坐标越界 (%d,%d)", n.Quest, tg.Key, tg.X, tg.Y)
					}
				}
			}
		}
		for _, e := range n.Entities {
			if e.X < 0 || e.X >= 197 || e.Y < 0 || e.Y >= 143 {
				t.Fatalf("节点 %s 实体 %s 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
			}
		}
	}
	ach, err := shajiepkg.LoadShajieAchievementData()
	if err != nil {
		t.Fatalf("加载成就: %v", err)
	}
	acp := ach.Copy("东海")
	if acp == nil || len(acp.Achievements) != 8 {
		t.Fatalf("东海成就条目=%v want 8", acp)
	}
}

// TestDH_UndergroundAutoEntryAndVisual 验证坐标入土、拉出/再入的模型显隐，
// 以及割断嫩芽隐藏、蚌精修复后重新显示。
func TestDH_UndergroundAutoEntryAndVisual(t *testing.T) {
	f := dhFixture(t)
	a := f.w.ByUID(1)
	st := a.State
	scene := f.flow.stageSceneOf("东海")

	type alphaCall struct {
		char  uint32
		alpha int32
	}
	var calls []alphaCall
	f.flow.CharAlpha = func(_, charUID uint32, alpha int32) {
		calls = append(calls, alphaCall{char: charUID, alpha: alpha})
	}
	hasAlpha := func(want int32) bool {
		for _, c := range calls {
			if c.char == 1 && c.alpha == want {
				return true
			}
		}
		return false
	}

	// 直接推进到 M0022（坐标入土）。
	f.flow.advanceQuestTo(1, "东海", "sj_dhM0022")
	f.flow.OnStageMove(1, scene, 30, 35)
	if !st.ShajieUnderground {
		t.Fatal("站在 (30,35) 应自动入土")
	}
	if !hasAlpha(0) {
		t.Fatalf("入土应下发 alpha=0 隐藏模型，实得 %+v", calls)
	}

	// 走到掘土龟危险区 → 被拉出沙土，模型恢复。
	st.PosX, st.PosY = 60, 50
	f.flow.tickItemUse(1000)
	if st.ShajieUnderground {
		t.Fatal("进入掘土龟危险区应被拉出沙土")
	}
	if !hasAlpha(255) {
		t.Fatalf("被拉出沙土应恢复 alpha=255，实得 %+v", calls)
	}

	// 回到 (30,35) → 可以再次潜入沙土。
	st.PosX, st.PosY = 30, 35
	f.flow.tickItemUse(1001)
	if !st.ShajieUnderground {
		t.Fatal("回到 (30,35) 应能再次入土")
	}

	// 割断一株嫩芽 → 实体立即隐藏。
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	st.Items["RW01042"] = 1
	st.ItemInst["RW01042"] = 990001
	st.PosX, st.PosY = 42, 12
	f.flow.OnItemUse(a, 990001)
	budSub := 1 // entry 占 sub 0，第一株嫩芽是 sub 1
	budID := fs2server.ShajiePerPlayerEntityID(scene, f.flow.stageSlotOf(1), budSub)
	foundRemoved := false
	for _, id := range f.removed[1] {
		if id == budID {
			foundRemoved = true
		}
	}
	if !foundRemoved {
		t.Fatalf("割断嫩芽应撤掉实体 %d，实得 removed=%v", budID, f.removed[1])
	}

	// 蚌精修复 → 嫩芽实体重新推送显示。
	st.ShajieRepairUnix = 0
	f.flow.tickItemUse(2000) // 初始化修复计时
	f.flow.tickItemUse(2011) // 超过 interval_sec=10
	foundRepush := false
	for _, e := range f.pushed[1] {
		if e.Name == "嫩芽" && (e.X == 42 && e.Y == 12) {
			foundRepush = true
		}
	}
	if !foundRepush {
		t.Fatalf("蚌精修复后应重新推送嫩芽实体，实得 pushed=%+v", f.pushed[1])
	}
}

// TestDH_FullChain 从进本一路推进到敖丙战胜利。
func TestDH_FullChain(t *testing.T) {
	f := dhFixture(t)
	a := f.w.ByUID(1)
	st := a.State
	scene := f.flow.stageSceneOf("东海")

	usePearl := func(item string, inst int32, x, y int32) {
		st.Items = map[string]uint32{item: 1}
		st.ItemInst = map[string]uint32{item: uint32(inst)}
		st.PosX, st.PosY = x, y
		f.flow.OnItemUse(a, inst)
	}
	usePearl("RW01041", 880001, 50, 28)
	usePearl("RW01041", 880001, 104, 30)
	usePearl("RW01041", 880001, 62, 96)
	if st.ShajiePearlCount != 3 {
		t.Fatalf("珍珠计数=%d want 3", st.ShajiePearlCount)
	}

	// M0012：大蚌壳 + 2 只守壳蚌精。
	entIDs := func(quest string) []int32 {
		node, _, ok := f.flowData.Node("东海", quest)
		if !ok {
			t.Fatalf("缺节点 %s", quest)
		}
		ids := make([]int32, 0, len(node.Entities))
		for i, e := range node.Entities {
			ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
			_ = e
		}
		return ids
	}
	ids := entIDs("sj_dhM0012")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityTalk) {
		t.Fatal("大蚌壳对话应被处理")
	}
	for _, id := range ids[1:] {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("守壳蚌精 %d 应开战", id)
		}
		f.flow.FinishStageFight(1, true)
	}

	// M002 李艮：点动态 BOSS 实体开战（真机不渲染静态副本 NPC）。
	ids = entIDs("sj_dhM002")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityFight) {
		t.Fatal("点李艮动态实体应开战")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})

	// M0022 入土：站到坐标 (30,35) 自动潜入沙土（不再有海螺 NPC）。
	f.flow.OnStageMove(1, scene, 30, 35)
	if !st.ShajieUnderground {
		t.Fatal("入土后 ShajieUnderground 应为 true")
	}

	// M0021 连根拔起：4 株嫩芽。
	instOf := func(cType string) int32 {
		for _, s := range st.BagStacks {
			if s.CType == cType {
				return int32(s.InstID)
			}
		}
		return 0
	}
	st.Items["RW01042"] = 1
	knife := instOf("RW01042")
	if knife == 0 {
		st.ItemInst = map[string]uint32{"RW01042": 880003}
		knife = 880003
	}
	for _, p := range [][2]int32{{42, 12}, {100, 12}, {42, 40}, {100, 40}} {
		st.PosX, st.PosY = p[0], p[1]
		f.flow.OnItemUse(a, knife)
	}
	if st.ShajieBudCut != 4 {
		t.Fatalf("嫩芽计数=%d want 4", st.ShajieBudCut)
	}

	// M0023 自动出土：嫩芽割完后自动回到地面，无需再点海螺。
	if st.ShajieUnderground {
		t.Fatal("出土后 ShajieUnderground 应为 false")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_dhM006" {
		t.Fatalf("出土后应进入 M006，实得 %v ok=%v", q.ID, ok)
	}

	// M006 章鱼头领：点动态实体开战，胜利掉避水珠。
	ids = entIDs("sj_dhM006")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityFight) {
		t.Fatal("点章鱼头领动态实体应开战")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	if st.Items["RW01044"] == 0 {
		t.Fatal("章鱼头领胜利后应掉落避水珠")
	}

	// M003 抵达北边礁石。
	f.flow.OnStageMove(1, scene, 150, 130)
	q, ok := f.flow.currentQuest(1)
	if !ok || q.ID != "sj_dhM004" {
		t.Fatalf("到达礁石后应进入 M004，实得 %v ok=%v", q.ID, ok)
	}

	// M004 水击三千：罩 3 个幻化点 → 直接获得冰晶（原版避水珠口径）。
	st.Items["RW01044"] = 1
	water := instOf("RW01044")
	if water == 0 {
		st.ItemInst = map[string]uint32{"RW01044": 880004}
		water = 880004
	}
	for _, p := range [][2]int32{{110, 60}, {142, 60}, {110, 92}} {
		st.PosX, st.PosY = p[0], p[1]
		f.flow.OnItemUse(a, water)
	}
	if st.Items["RW01045"] == 0 {
		t.Fatalf("集满 3 个幻化点后应自动获得冰晶：done=%v pushed=%d",
			st.ShajieItemDone, len(f.pushed[1]))
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_dhM0041" {
		t.Fatalf("领取冰晶后应推进到 M0041，实得 %v ok=%v", q.ID, ok)
	}

	// M0041 口水怪战斗；M0042 清理堵路黏液潭（interact_all → talk 实体，数据以当前流程表为准）。
	ids = entIDs("sj_dhM0041")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityFight) {
		t.Fatal("sj_dhM0041 口水怪应开战")
	}
	f.flow.FinishStageFight(1, true)
	ids = entIDs("sj_dhM0042")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityTalk) {
		t.Fatal("sj_dhM0042 黏液潭应可清理")
	}

	// M007 敖丙：必须有冰晶才能开战。
	ids = entIDs("sj_dhM007")
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityFight) {
		t.Fatal("持有冰晶时点敖丙动态实体应开战")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	if _, ok := f.flow.currentQuest(1); ok {
		t.Fatal("敖丙战胜利后任务栏应为空")
	}
	if st.ShajieStep != 0 {
		t.Fatalf("整链完成后 ShajieStep=%d want 0", st.ShajieStep)
	}
}
