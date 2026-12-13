package fs2server

import (
	"strings"
	"testing"
)

// quest_giver_internal_test.go —— 任务使者菜单聚合（P1 Task 5）。
//
// 324 个主线节点只用得到 276 个 NPC，且第一章 148 个节点大部分落在同一座城。
// 一个 NPC 必须能同时挂多条「可接/可交」，否则玩家点开 NPC 只看得到一条，
// 其余任务无处接取。

func TestQuestsOnNPCShowsMultipleAccepts(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "jq_newM901", `{"id":"jq_newM901","name":"[主线]丁","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1001,"x":10,"y":10}],"reward":{"exp":1}}`)
	registerTestQuest(t, "jq_newM902", `{"id":"jq_newM902","name":"[主线]戊","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1001,"x":20,"y":20}],"reward":{"exp":1}}`)
	st := &PlayerState{Level: 20, JIngjie: 3}
	NormalizeQuest(st)

	qs := questsOnNPC(st, 1002, "姬发")
	if len(qs) < 2 {
		t.Fatalf("同一 NPC 应能挂多条可接任务，实得 %d", len(qs))
	}
	m := questEngineNPCMenuMulti(st, 4, NPC{NpcID: 4, Scene: 1002, Name: "姬发"}, qs)
	accepts := 0
	for _, o := range m.Options {
		if strings.HasPrefix(o.Text, "接受【") {
			accepts++
		}
	}
	if accepts < 2 {
		t.Fatalf("菜单应列出多条接受项，实得 %d: %+v", accepts, m.Options)
	}
	// 选项与动作必须一一对齐，否则客户端点第 N 项会触发别人的任务。
	if len(m.Options) != len(m.Actions) {
		t.Fatalf("选项数 %d != 动作数 %d", len(m.Options), len(m.Actions))
	}
}

func TestQuestsOnNPCListsFinishForActiveQuest(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "jq_newM903", `{"id":"jq_newM903","name":"[主线]己","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1001,"x":10,"y":10},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	st := &PlayerState{Level: 20, JIngjie: 3}
	NormalizeQuest(st)
	st.EnsureQuestSlot("jq_newM903", 1)
	st.SetMainQuest("jq_newM903", 1)
	// 前两步做完，停在最后一步（交付动作本身），此时才该显示「完成」。
	st.MarkQuestStepDone("jq_newM903", 0)
	st.MarkQuestStepDone("jq_newM903", 1)
	st.SetQuestStep("jq_newM903", 2)

	qs := questsOnNPC(st, 1002, "姬发")
	if len(qs) != 1 || qs[0].ID != "jq_newM903" {
		t.Fatalf("进行中的任务应出现在交付人身上: %+v", idsOf(qs))
	}
	m := questEngineNPCMenuMulti(st, 4, NPC{NpcID: 4, Scene: 1002, Name: "姬发"}, qs)
	finishes := 0
	for _, o := range m.Options {
		if strings.HasPrefix(o.Text, "完成【") {
			finishes++
		}
	}
	if finishes != 1 {
		t.Fatalf("应列出 1 条完成项，实得 %d: %+v", finishes, m.Options)
	}
}

func TestQuestsOnNPCSkipsLockedAndCapsAtMenuMax(t *testing.T) {
	setupQuestTest(t)
	// 6 条可接 + 1 条等级不够。
	for i := 0; i < 6; i++ {
		id := "jq_newM91" + string(rune('0'+i))
		registerTestQuest(t, id, `{"id":"`+id+`","name":"[主线]批量`+string(rune('0'+i))+`","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	}
	registerTestQuest(t, "jq_newM919", `{"id":"jq_newM919","name":"[主线]高等级","level_req":99,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	st := &PlayerState{Level: 20, JIngjie: 3}
	NormalizeQuest(st)

	qs := questsOnNPC(st, 1002, "姬发")
	// 菜单上限从 5 放宽到 questMenuMax（12）：日常铺开后 1002 的百晓生挂 10 条传闻、
	// 轩辕挂 9 条师门，5 条会把后面的任务永久吞掉。
	if len(qs) > questMenuMax {
		t.Fatalf("单 NPC 最多 %d 条，实得 %d", questMenuMax, len(qs))
	}
	for _, q := range qs {
		if q.ID == "jq_newM919" {
			t.Fatal("等级不够的任务不应出现在菜单里")
		}
	}
}

func idsOf(qs []*QuestConfig) []string {
	out := make([]string, 0, len(qs))
	for _, q := range qs {
		out = append(out, q.ID)
	}
	return out
}

