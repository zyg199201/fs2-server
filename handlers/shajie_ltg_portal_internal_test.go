package handlers

// shajie_ltg_portal_internal_test.go —— 临潼关洞口/石梁传送守卫。
//
// 玩家报「洞口无法进出」，实测根因有两条：
//  1. 出洞落点 (95,60) 落在回洞触发区 (95,58) r2 内 → teleportParty 会给回洞点置 latch，
//     玩家落地就站在触发区里，站多久都不回洞（必须先走开再走回来）；
//  2. 出洞触发点 (48,22) 离出生点 (42,20) 有 6 格，洞内只有 708 格，玩家往往踩不到。
// 另外「入关」「退回关外」两个传送点的 from 完全重叠、且同属一个 6921 格连通域：
// 入关永久解锁会把想退回关外的队伍反复送回关内（M011 卡死）。
//
// 本测试按「能真的走完」的口径锁死数据与行为，防止被改回去。

import (
	"testing"
	"time"

	"fs2server"
)

func ltgCheb(ax, ay, bx, by int32) int32 {
	dx, dy := ax-bx, ay-by
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	if dy > dx {
		return dy
	}
	return dx
}

func ltgPortalOf(t *testing.T, f *flowFixture, name string) fs2server.ShajieFlowPortal {
	t.Helper()
	for _, p := range f.flowData.Portals("临潼关") {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("缺传送点 %q", name)
	return fs2server.ShajieFlowPortal{}
}

// 传送点之间不得互相套娃：任何落点都不能落在别的传送点触发区里，
// 否则一落地就被置 latch（原地站多久都不触发），玩家体感就是「门坏了」。
func TestLtgPortal_NoLandingInsideAnotherTrigger(t *testing.T) {
	f := newFlowFixture(t)
	all := f.flowData.Portals("临潼关")
	if len(all) == 0 {
		t.Fatal("临潼关没有任何传送点")
	}
	for _, p := range all {
		for _, q := range all {
			if p.Name == q.Name || q.From == nil || p.To == nil {
				continue
			}
			if q.From.Contains(p.To.X, p.To.Y) {
				t.Fatalf("%q 的落点 (%d,%d) 落在 %q 的触发区内（会被 latch 住）",
					p.Name, p.To.X, p.To.Y, q.Name)
			}
		}
	}
}

// 出洞必须能从出生点走两步就踩到；落点不能压 M001 实体。
func TestLtgPortal_CaveExitReachableFromSpawn(t *testing.T) {
	f := newFlowFixture(t)
	cp := f.flow.Data.CopyByName("临潼关")
	if cp == nil || len(cp.InitPos) < 3 {
		t.Fatal("临潼关缺出生点")
	}
	sx, sy := cp.InitPos[1], cp.InitPos[2]
	p := ltgPortalOf(t, f, "出洞")
	if p.From.Contains(sx, sy) {
		t.Fatal("出生点就在出洞触发区内：进本会被立刻弹出洞，M002 剧情没机会播")
	}
	if ltgCheb(p.From.X, p.From.Y, sx, sy) > 4 {
		t.Fatalf("出洞触发点 (%d,%d) 离出生点 (%d,%d) 太远（洞内只有几百格）",
			p.From.X, p.From.Y, sx, sy)
	}
	// 落点不能压在 M001 实体 (95,60) 的自动开战半径里。
	if ltgCheb(p.To.X, p.To.Y, 95, 60) <= 3 {
		t.Fatalf("出洞落点 (%d,%d) 贴 M001 实体太近（落地即战）", p.To.X, p.To.Y)
	}
}

func ltgStageIDs(t *testing.T, f *flowFixture, quest string) []int32 {
	t.Helper()
	node, _, ok := f.flowData.Node("临潼关", quest)
	if !ok {
		t.Fatalf("阶段配置缺任务 %s", quest)
	}
	scene := f.flow.stageSceneOf("临潼关")
	ids := make([]int32, 0, len(node.Entities))
	for i := range node.Entities {
		ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
	}
	return ids
}

func newLtgPortalFixture(t *testing.T) (*flowFixture, *int64) {
	t.Helper()
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "临潼关")
	f.vm.SetSelection(f.teamID, 1, "普通")
	clock := new(int64)
	*clock = 1700000000
	f.flow.now = func() time.Time { return time.Unix(*clock, 0) }
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("临潼关进本失败（等级/精力/难度门槛）")
	}
	return f, clock
}

// 行为：站出入口 → 传送出洞；完成 M001 后站回洞口 → 传送回洞。
func TestLtgPortal_CaveExitAndReturn(t *testing.T) {
	f, clock := newLtgPortalFixture(t)
	scene := f.flow.stageSceneOf("临潼关")
	if scene == 0 {
		t.Fatal("临潼关没有阶段场景")
	}
	out := ltgPortalOf(t, f, "出洞")

	base := len(f.scenes)
	// 第一次进入触发区只武装计时（stay_sec=1）。
	f.flow.OnStageMove(1, scene, out.From.X, out.From.Y)
	if len(f.scenes) != base {
		t.Fatal("刚踩到传送点就立刻传送：stay_sec 未生效")
	}
	*clock += 2
	f.flow.OnStageMove(1, scene, out.From.X, out.From.Y)
	if len(f.scenes) == base {
		t.Fatal("站在出洞点 2 秒仍未传送出洞（洞口出不去）")
	}
	last := f.scenes[len(f.scenes)-1]
	if int32(last.x) != out.To.X || int32(last.y) != out.To.Y {
		t.Fatalf("出洞落点=(%d,%d) want (%d,%d)", last.x, last.y, out.To.X, out.To.Y)
	}

	// 完成 M001（点洞口守兵 + 胜利）解锁回洞。
	ids := ltgStageIDs(t, f, "sj_ltgM001")
	if len(ids) == 0 {
		t.Fatal("M001 没有实体")
	}
	for _, id := range ids {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("M001 实体 %d 开战失败", id)
		}
		f.flow.FinishStageFight(1, true)
	}

	back := ltgPortalOf(t, f, "回洞")
	base = len(f.scenes)
	f.flow.OnStageMove(1, scene, back.From.X, back.From.Y)
	*clock += 2
	f.flow.OnStageMove(1, scene, back.From.X, back.From.Y)
	if len(f.scenes) == base {
		t.Fatal("站在回洞点 2 秒仍未传送回洞（洞口进不去）")
	}
	last = f.scenes[len(f.scenes)-1]
	if int32(last.x) != back.To.X || int32(last.y) != back.To.Y {
		t.Fatalf("回洞落点=(%d,%d) want (%d,%d)", last.x, last.y, back.To.X, back.To.Y)
	}
}

// 石梁是独立连通域：上去之后必须有回程，否则 M025 永远打不到。
func TestLtgPortal_StoneBeamHasReturn(t *testing.T) {
	f := newFlowFixture(t)
	up := ltgPortalOf(t, f, "上石梁")
	down := ltgPortalOf(t, f, "下石梁")
	if down.To == nil {
		t.Fatal("下石梁缺落点")
	}
	if ltgCheb(down.To.X, down.To.Y, 94, 75) > 12 {
		t.Fatalf("下石梁落点 (%d,%d) 离关外 (94,75) 太远", down.To.X, down.To.Y)
	}
	if up.From.Contains(down.To.X, down.To.Y) {
		t.Fatal("下石梁落点在上石梁触发区内，会来回弹")
	}
	// 上石梁落点不能贴 M023 先锋实体 (26,167)，否则落地即被拉进战斗。
	if ltgCheb(up.To.X, up.To.Y, 26, 167) <= 3 {
		t.Fatalf("上石梁落点 (%d,%d) 贴 M023 实体太近", up.To.X, up.To.Y)
	}
}

// 关外/关内是同一连通域，不该再配坐标传送点（会与走路路径抢位置）。
func TestLtgPortal_NoRedundantGatePortals(t *testing.T) {
	f := newFlowFixture(t)
	for _, p := range f.flowData.Portals("临潼关") {
		if p.Name == "入关" || p.Name == "退回关外" {
			t.Fatalf("关内外同属一个连通域，不应保留传送点 %q（走路即可，传送会反复弹人）", p.Name)
		}
	}
}
