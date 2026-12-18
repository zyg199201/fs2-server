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
	// 实体 id 优先使用客户端原版 NPC.NpcID（2026-12-07 真机修复：客户端按该 id
	// 查本地 world_npc_list，否则坐标渲染不生效）。场景 1002 第 4 个 NPC 是周公旦，NpcID=7。
	list := fs2server.NPCsInScene(1002)
	if len(list) <= 3 || list[3].NpcID != 7 {
		t.Fatalf("测试前提失效：场景 1002 第 4 个 NPC 应 NpcID=7，实得 %+v", list)
	}
	id := fs2server.NPCEntityID(1002, 3)
	if id != 7 {
		t.Fatalf("NPCEntityID(1002,3)=%d，期望 7（原版 NpcID）", id)
	}
	// 缺省/越界索引退回“场景+序号”派生 id，仍需落在高段避免与常见玩家 uid 撞。
	if fallback := fs2server.NPCEntityID(1002, 9999); fallback <= 100002 {
		t.Fatalf("派生 NPC 实体 id=%d 不能与玩家 uid 撞", fallback)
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
