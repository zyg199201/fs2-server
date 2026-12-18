package questgen

import "testing"

// steps_internal_test.go —— 步骤合成与 NPC 三级挂载（P1 Task 2）。

func TestSynthesizeStepsFightTemplate(t *testing.T) {
	giver := NPCRef{ID: 4, Scene: 1002, Name: "姬发"}
	target := NPCRef{ID: 321, Scene: 1002, Name: "西岐告示牌"}
	n := Node{ID: "jq_newM020", Name: "[主线]斩妖除魔", Background: "去杀了那只作乱的妖怪，再回来复命。"}
	steps := SynthesizeSteps(n, giver, target, 1002)
	if len(steps) != 3 {
		t.Fatalf("应得 3 步，实得 %d: %+v", len(steps), steps)
	}
	if steps[0].Kind != "talk_npc" || steps[0].NPCName != "姬发" {
		t.Fatalf("首步应找接取人: %+v", steps[0])
	}
	if steps[1].Kind != "fight" || steps[1].EnemyCount < 1 {
		t.Fatalf("中间应是 fight: %+v", steps[1])
	}
	if steps[2].Kind != "talk_npc" || steps[2].NPCName != "西岐告示牌" {
		t.Fatalf("末步应找交付人: %+v", steps[2])
	}
}

func TestSynthesizeStepsCollectTemplate(t *testing.T) {
	giver := NPCRef{ID: 4, Scene: 1002, Name: "姬发"}
	n := Node{ID: "jq_newM021", Name: "[主线]采集", Background: "去找两株灵芝带回来。"}
	steps := SynthesizeSteps(n, giver, giver, 1002)
	if len(steps) != 3 || steps[1].Kind != "collect" {
		t.Fatalf("应合成 collect 中间步: %+v", steps)
	}
}

func TestBindNPCFallsBackToAnchorNPC(t *testing.T) {
	pool := []NPCRef{
		{ID: 4, Scene: 1002, Name: "姬发"},
		{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"},
	}
	n := Node{ID: "jq_newM030", Name: "[主线]去昆仑", Background: "姜子牙让你去昆仑走一趟。"}
	giver, _ := BindNPC(n, pool, 1002)
	if giver.Name != "西岐告示牌" {
		t.Fatalf("点名 NPC 不在锚定场景时应降级到任务使者，实得 %q", giver.Name)
	}
}

func TestBindNPCPicksNamedNPCInScene(t *testing.T) {
	pool := []NPCRef{
		{ID: 4, Scene: 1002, Name: "姬发"},
		{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"},
	}
	n := Node{ID: "jq_newM031", Name: "[主线]汇报", Background: "姬发请你去茶楼打听消息。"}
	giver, _ := BindNPC(n, pool, 1002)
	if giver.Name != "姬发" {
		t.Fatalf("文案点名且在场时应用点名 NPC，实得 %q", giver.Name)
	}
}

func TestAnchorMessengerEmptySceneFallsBackToBoard(t *testing.T) {
	g := anchorMessenger(nil, 9999, "jq_newM032")
	if g.Name != "西岐告示牌" || g.Scene != 1002 {
		t.Fatalf("空场景应回落到西岐告示牌: %+v", g)
	}
}
