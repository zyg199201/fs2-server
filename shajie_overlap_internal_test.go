package fs2server

import (
	"os"
	"path/filepath"
	"testing"
)

// shajie_overlap_internal_test.go —— 副本内刷新坐标重叠守卫（2026-12-15）。
//
// 背景：玩家反馈副本里 NPC 叠在一起。根因有两类，本文件把它们变成可回归的断言：
//  1. 同一节点内两个实体落在同一格（模型互相遮挡，点选只命中一个）；
//  2. 实体/巡逻路径落在传送触发区内（玩家去点它，站着不动就被传走，
//     临潼关「出洞」(46,21) 覆盖噬魂傀儡 (44,20) 就是这个坑）。
//
// 跨节点同坐标不算重叠：syncNode 先 despawn 再 enterNode，两个节点不会同屏。

func shajieCheb(ax, ay, bx, by int32) int32 {
	dx := ax - bx
	if dx < 0 {
		dx = -dx
	}
	dy := ay - by
	if dy < 0 {
		dy = -dy
	}
	if dy > dx {
		return dy
	}
	return dx
}

func TestShajieFlowData_NoSpawnOverlap(t *testing.T) {
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	for _, c := range flow.Copies {
		cp := data.CopyByName(c.Name)
		if cp == nil || len(cp.InitPos) < 3 {
			continue
		}
		for _, n := range c.Nodes {
			type pt struct {
				label string
				x, y  int32
			}
			var cells []pt
			for i, e := range n.Entities {
				cells = append(cells, pt{label: "实体[" + e.Key + "]" + e.Name, x: e.X, y: e.Y})
				if e.X == 0 && e.Y == 0 {
					t.Fatalf("副本 %q 节点 %q 实体 %q 坐标为原点（多半是漏填）", c.Name, n.Quest, e.Key)
				}
				_ = i
			}
			for i, p := range n.Patrols {
				for j, w := range p.Path {
					cells = append(cells, pt{label: "巡逻" + p.Name + "路径点", x: w.X, y: w.Y})
					for k := j + 1; k < len(p.Path); k++ {
						if w.X == p.Path[k].X && w.Y == p.Path[k].Y {
							t.Fatalf("副本 %q 节点 %q 巡逻 %q 路径第 %d/%d 点重复 (%d,%d)",
								c.Name, n.Quest, p.Name, j, k, w.X, w.Y)
						}
					}
				}
				// 巡逻怪自身的出生点就是路径首点，已包含。
				_ = i
			}
			// 同节点内任意两个刷新点不得同格，也不得紧邻（相邻会互相挡点击）。
			for i := 0; i < len(cells); i++ {
				for j := i + 1; j < len(cells); j++ {
					a, b := cells[i], cells[j]
					if d := shajieCheb(a.x, a.y, b.x, b.y); d <= 1 {
						t.Fatalf("副本 %q 节点 %q 刷新坐标重叠：%s(%d,%d) 与 %s(%d,%d) 相距 %d 格",
							c.Name, n.Quest, a.label, a.x, a.y, b.label, b.x, b.y, d)
					}
				}
			}
		}
		// 实体/巡逻点不得落在本副本任一传送触发区内——否则玩家明明在打怪，
		// 站满 stay_sec 就被传走（临潼关出洞区的原始 bug）。
		for _, portal := range c.Portals {
			r := portal.From.Radius
			if r <= 0 {
				continue
			}
			for _, n := range c.Nodes {
				for _, e := range n.Entities {
					if shajieCheb(e.X, e.Y, portal.From.X, portal.From.Y) <= r {
						t.Fatalf("副本 %q 节点 %q 实体 %q(%d,%d) 落在传送点 %q 的触发区内（中心 %d,%d r=%d）",
							c.Name, n.Quest, e.Key, e.X, e.Y, portal.Name, portal.From.X, portal.From.Y, r)
					}
				}
				for _, p := range n.Patrols {
					for _, w := range p.Path {
						if shajieCheb(w.X, w.Y, portal.From.X, portal.From.Y) <= r {
							t.Fatalf("副本 %q 节点 %q 巡逻 %q 路径点(%d,%d) 落在传送点 %q 的触发区内",
								c.Name, n.Quest, p.Name, w.X, w.Y, portal.Name)
						}
					}
				}
			}
		}
	}
}

// testSceneWalkable 按游戏坐标口径读出某一场景的可走判定。
//
// 口径：`<scene>.fsm.block` 的行序与游戏 y 轴相反，取 data[(h-1-y)*w+x]=='0'。
// 依据：6 个杀劫副本的 InitPos（进本落点，玩家出生必站得住）在这个口径下全部可走；
// 而 walkgrid.go 的 Walkable 没做翻转，会把东海 (15,14)、玲珑塔 (170,32) 两个出生点
// 判成墙。本测试只断言坐标数据，不动运行时移动判定，避免引入移动回归。
func testSceneWalkable(t *testing.T, scene int32) (func(x, y int32) bool, bool) {
	t.Helper()
	p := filepath.Join(WalkGridDir(), itoaI32(scene)+".fsm.block")
	b, err := os.ReadFile(p)
	if err != nil || len(b) < 12 {
		return nil, false
	}
	w := int32(b[4]) | int32(b[5])<<8 | int32(b[6])<<16 | int32(b[7])<<24
	h := int32(b[8]) | int32(b[9])<<8 | int32(b[10])<<16 | int32(b[11])<<24
	if w <= 0 || h <= 0 || len(b) < 12+int(w)*int(h) {
		return nil, false
	}
	data := b[12:]
	return func(x, y int32) bool {
		if x < 0 || y < 0 || x >= w || y >= h {
			return false
		}
		return data[int(h-1-y)*int(w)+int(x)] == '0'
	}, true
}

// TestShajieStageOccupiedCoords 锁定"静态 NPC 与动态实体同格"的处置口径：
// 已被流程动态实体接管的静态副本 BOSS 不再下发（否则两个模型叠在一格），
// 而没有被接管的静态 BOSS（梦境朝歌/玲珑塔）必须保留，否则玩家点不到 BOSS。
func TestShajieStageOccupiedCoords(t *testing.T) {
	cases := []struct {
		scene int32
		x, y  int32
		want  bool
		note  string
	}{
		{2202, 125, 156, true, "午门 白眼娘（M005/M006 动态实体同格）"},
		{2202, 98, 82, true, "午门 监斩官（M008 动态实体同格）"},
		{2301, 169, 52, true, "东海 李艮（M002 动态实体同格）"},
		{2301, 28, 76, true, "东海 章鱼头领（M006 动态实体同格）"},
		{2301, 168, 115, true, "东海 敖丙（M007 动态实体同格）"},
		{2203, 107, 107, true, "临潼 噬魂魔（M005 动态实体同格）"},
		{2203, 77, 153, true, "临潼 巨神兵（M010 动态实体同格）"},
		{2203, 94, 75, true, "临潼 雷开殷破败（M025 动态实体同格，名字不同）"},
		{2201, 121, 197, false, "梦境朝歌 妲己化身：无动态实体，必须保留"},
		{2201, 57, 132, false, "梦境朝歌 缎带：无动态实体，必须保留"},
		{2302, 117, 59, false, "玲珑塔 鲜于恒：无动态实体，必须保留"},
		{2302, 50, 198, false, "玲珑塔 金吒木吒：无动态实体，必须保留"},
		{2302, 114, 330, false, "玲珑塔 李靖：无动态实体，必须保留"},
	}
	for _, c := range cases {
		got := ShajieStageOccupiedCoords(c.scene)[[2]int32{c.x, c.y}]
		if got != c.want {
			t.Fatalf("场景 %d (%d,%d) 占位=%v want %v —— %s", c.scene, c.x, c.y, got, c.want, c.note)
		}
	}
}

// TestShajiePortal_CoordsWalkable 校验传送点的触发中心与落点都落在可走格上，
// 且落点不会立刻落回任何触发区（否则玩家踩点 → 传送 → 落地又踩点，来回弹）。
//
// 2026-12-15 实证过的失败项（本测试上线前）：午门「登上城门」落点与「走下城门」
// 触发区完全重合（d=0）、「走下城门」落点 (200,84) 埋在城墙里；玲珑塔两个塔缝、
// 冰冻岐山「撞开营门」的落点同样埋在障碍里。
func TestShajiePortal_CoordsWalkable(t *testing.T) {
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	for _, c := range flow.Copies {
		cp := data.CopyByName(c.Name)
		if cp == nil || len(cp.InitPos) < 3 || len(c.Portals) == 0 {
			continue
		}
		scene := cp.InitPos[0]
		walk, ok := testSceneWalkable(t, scene)
		if !ok {
			t.Logf("场景 %d 缺阻挡图，跳过传送点校验", scene)
			continue
		}
		for _, p := range c.Portals {
			if !walk(p.From.X, p.From.Y) {
				t.Fatalf("副本 %q 传送点 %q 触发中心 (%d,%d) 不可走——玩家踩不到",
					c.Name, p.Name, p.From.X, p.From.Y)
			}
			if !walk(p.To.X, p.To.Y) {
				t.Fatalf("副本 %q 传送点 %q 落点 (%d,%d) 不可走——玩家会被送进障碍里",
					c.Name, p.Name, p.To.X, p.To.Y)
			}
			for _, q := range c.Portals {
				r := q.From.Radius
				if r <= 0 {
					continue
				}
				if d := shajieCheb(p.To.X, p.To.Y, q.From.X, q.From.Y); d <= r {
					t.Fatalf("副本 %q 传送点 %q 的落点 (%d,%d) 落在 %q 的触发区内（d=%d r=%d）——来回弹",
						c.Name, p.Name, p.To.X, p.To.Y, q.Name, d, r)
				}
			}
		}
	}
}
