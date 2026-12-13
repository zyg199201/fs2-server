package questgen

import (
	"encoding/json"
	"testing"
)

// side_internal_test.go —— 支线抽取与族内串链。

func sideFixture() map[string]ClientTask {
	return map[string]ClientTask{
		"zhixian_11M001": {ID: "zhixian_11M001", Name: "[支线]安抚难民", Category: "【支线剧情】",
			Background: "召公在西岐安抚难民，请你去看看他们过得如何。", Exp: 1000},
		"zhixian_11M002": {ID: "zhixian_11M002", Name: "[支线]安抚难民", Category: "【支线剧情】",
			Background: "这位仁兄在西岐靠厨艺谋生，却总被地痞骚扰，替他出头。", Exp: 1000},
		"zhixian_12M001": {ID: "zhixian_12M001", Name: "[支线]遗失的药材", Category: "【支线剧情】",
			Background: "陈塘关的药童丢了药材，去东海边找回来。", Exp: 2000},
		"jq_newM015":   {ID: "jq_newM015", Name: "[主线]除暴安良", Category: "【一章一回】商纣无道民生怨"},
		"tpl_testM001": {ID: "tpl_testM001", Name: "测试", Category: "【支线剧情】"},
	}
}

func TestExtractSideNodesSkipsMainlineAndTestData(t *testing.T) {
	nodes := ExtractSideNodes(sideFixture())
	if len(nodes) != 3 {
		t.Fatalf("应抽 3 条支线（排除主线与 tpl_test），实得 %d", len(nodes))
	}
	for _, n := range nodes {
		if n.Family == "" {
			t.Fatalf("剧情族缺失: %+v", n)
		}
	}
}

func TestExtractSideNodesInfersScene(t *testing.T) {
	nodes := ExtractSideNodes(sideFixture())
	byID := map[string]SideNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	if got := byID["zhixian_11M001"].Scene; got != 1002 {
		t.Fatalf("西岐文案应推 1002，实得 %d", got)
	}
	if got := byID["zhixian_12M001"].Scene; got != 1006 {
		t.Fatalf("陈塘关/东海文案应推 1006，实得 %d", got)
	}
}

func TestEmitSideChainsWithinFamilyOnly(t *testing.T) {
	nodes := ExtractSideNodes(sideFixture())
	pool := []NPCRef{
		{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"},
		{ID: 500, Scene: 1006, Name: "陈塘关药童", SubType: "常规任务"},
	}
	shards, err := EmitSide(nodes, pool)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Quests []struct{ ID, Prev, Next, Kind string } `json:"quests"`
	}
	if err := json.Unmarshal(shards["side.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Quests) != 3 {
		t.Fatalf("应 3 条，实得 %d", len(doc.Quests))
	}
	// 族头 prev 为空、族内相接、族尾 next 为空。
	if doc.Quests[0].Prev != "" || doc.Quests[0].Next != "zhixian_11M002" {
		t.Fatalf("族头/族内链错误: %+v", doc.Quests[0])
	}
	if doc.Quests[1].Prev != "zhixian_11M001" || doc.Quests[1].Next != "" {
		t.Fatalf("族尾应 next 为空: %+v", doc.Quests[1])
	}
	if doc.Quests[2].Prev != "" || doc.Quests[2].Kind != "side" {
		t.Fatalf("第二个族应独立起链且标 side: %+v", doc.Quests[2])
	}
}

func TestInferSceneFallbackZero(t *testing.T) {
	if got := InferScene("某个没有地名的地方"); got != 0 {
		t.Fatalf("推不出时应返回 0，实得 %d", got)
	}
}
