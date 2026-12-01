package test

import (
	"testing"

	"fs2server"
)

// test/npc_test.go —— NPC 数据加载 / 推送 / 菜单（M3）。

func TestNPCDataLoad(t *testing.T) {
	d, err := fs2server.LoadNPCData()
	if err != nil {
		t.Fatalf("LoadNPCData: %v", err)
	}
	total := 0
	for _, list := range d.Scenes {
		total += len(list)
	}
	if len(d.Scenes) != 40 {
		t.Fatalf("场景数 %d，期望 40", len(d.Scenes))
	}
	if total != 276 {
		t.Fatalf("NPC 总数 %d，期望 276", total)
	}
	if len(fs2server.NPCsInScene(1002)) == 0 {
		t.Fatal("场景 1002 应有 NPC")
	}
}

func TestNPCEntityID(t *testing.T) {
	id := fs2server.NPCEntityID(1002, 3)
	if id != 202003 {
		t.Fatalf("NPCEntityID(1002,3)=%d，期望 202003", id)
	}
	if id <= 100002 {
		t.Fatal("NPC 实体 id 不能与玩家 uid 撞")
	}
}

func TestNPCMenuFor(t *testing.T) {
	// 车夫：传送 + 任务
	m := fs2server.NPCMenuFor(202001, fs2server.NPC{Name: "车夫", Type: "功能"})
	if len(m.Options) < 4 || m.Actions[0].Kind != "teleport" {
		t.Fatalf("车夫菜单不对: %+v", m)
	}
	// 铁匠：斩妖任务
	m = fs2server.NPCMenuFor(202002, fs2server.NPC{Name: "铁匠默风", Type: "功能"})
	found := false
	for _, a := range m.Actions {
		if a.Kind == "quest_accept" && len(a.Args) > 0 && a.Args[0] == "zhixian_zyM001" {
			found = true
		}
	}
	if !found {
		t.Fatalf("铁匠菜单应含领取斩妖任务: %+v", m.Actions)
	}
	// 铁匠菜单应有"切磋一场"战斗入口（不接任务也能打）
	fight := false
	for i, o := range m.Options {
		if o.Text == "切磋一场" && i < len(m.Actions) && m.Actions[i].Kind == "fight" {
			fight = true
		}
	}
	if !fight {
		t.Fatalf("铁匠菜单应含切磋一场(fight)入口: %+v / %+v", m.Options, m.Actions)
	}
	// 普通 NPC：说话
	m = fs2server.NPCMenuFor(202003, fs2server.NPC{Name: "路人", Type: "普通"})
	if m.Actions[0].Kind != "talk" {
		t.Fatalf("普通 NPC 菜单应能说话: %+v", m.Actions)
	}
}

func TestBuildAddNPCAndMenu(t *testing.T) {
	p := fs2server.BuildAddNPC(202001, 31028, "守卫", 78, 104, "称号")
	if len(p) < 4 || uint32(p[0])|uint32(p[1])<<8|uint32(p[2])<<16|uint32(p[3])<<24 != 16 {
		t.Fatalf("add_npc 帧头不是 16: %x", p[:4])
	}
	p = fs2server.BuildMenu(202001, "守卫", "你好", []fs2server.MenuOption{{Type: "text", Text: "算了"}}, 31028)
	if len(p) < 4 || uint32(p[0])|uint32(p[1])<<8|uint32(p[2])<<16|uint32(p[3])<<24 != 326 {
		t.Fatalf("menu 帧头不是 326: %x", p[:4])
	}
}
