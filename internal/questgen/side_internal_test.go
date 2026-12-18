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

// 日常族：前缀匹配 + 同族同名档位折叠 + 日常互不串链。
func dailyFixture() map[string]ClientTask {
	return map[string]ClientTask{
		"fb_rxys_bhgM001":     {ID: "fb_rxys_bhgM001", Name: "[日行一善]安抚小颜", Category: "【日行一善】当归煲蛇", Background: "西岐小颜病了。"},
		"fb_rxys_bhgM002":     {ID: "fb_rxys_bhgM002", Name: "[日行一善]采摘当归", Category: "【日行一善】当归煲蛇", Background: "西岐城外采当归。"},
		"cg_mrsjM001":         {ID: "cg_mrsjM001", Name: "[随机]大侠风范", Category: "【每日随机】这些怪物都是渣渣", Background: "西岐来了个恶霸。", Exp: 640000},
		"cg_mrsjM002":         {ID: "cg_mrsjM002", Name: "[随机]大侠风范", Category: "【每日随机】这些怪物都是渣渣", Background: "西岐来了个恶霸。", Exp: 640000},
		"cg_smllM001":         {ID: "cg_smllM001", Name: "[常规-师门]降服小妖", Category: "【常规任务】", Background: "小妖跑到西岐城附近。"},
		"cg_smllM003":         {ID: "cg_smllM003", Name: "[常规-师门]拜访友人", Category: "【常规任务】", Background: "代师门去西岐拜访友人。"},
		"cg_smllM0031":        {ID: "cg_smllM0031", Name: "[常规-师门]拜访友人", Category: "【常规任务】", Background: "代师门去西岐拜访友人。"},
		"hd_macall_chefuM001": {ID: "hd_macall_chefuM001", Name: "[传闻任务]", Category: "【常规任务】", Background: "过路费要涨价。"},
	}
}

func TestExtractDailyNodes(t *testing.T) {
	nodes := ExtractSideNodes(dailyFixture())
	byID := map[string]SideNode{}
	for _, n := range nodes {
		if n.Kind != "daily" {
			t.Fatalf("%s 应为 daily，实得 %q", n.ID, n.Kind)
		}
		if n.DailyLimit != 1 {
			t.Fatalf("%s 每日上限应为 1，实得 %d", n.ID, n.DailyLimit)
		}
		byID[n.ID] = n
	}
	// 5 条常规日常 + 1 条传闻日常：当归M001/M002 名字不同不折叠；大侠风范 001/002
	// 折成一条；拜访友人 003/0031 折成一条；传闻任务（{常规任务} + 名字 [传闻任务]）算日常。
	if len(nodes) != 6 {
		t.Fatalf("应抽 6 条日常，实得 %d: %v", len(nodes), byID)
	}
	if _, ok := byID["cg_mrsjM002"]; ok {
		t.Fatal("同族同名档位应折叠成一条")
	}
	if got := byID["cg_mrsjM001"].EquivIDs; len(got) != 1 || got[0] != "cg_mrsjM002" {
		t.Fatalf("折叠后的 equiv 应记录被折叠的 id，实得 %v", got)
	}
	if _, ok := byID["hd_macall_chefuM001"]; !ok {
		t.Fatal("传闻任务应落成日常（【常规任务】+ 名字 [传闻任务]）")
	}
}

func TestEmitSideKeepsDailyIndependent(t *testing.T) {
	nodes := ExtractSideNodes(dailyFixture())
	pool := []NPCRef{{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"}}
	shards, err := EmitSide(nodes, pool)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Quests []struct {
			ID, Prev, Next, Kind string
			DailyLimit           int32 `json:"daily_limit"`
		} `json:"quests"`
	}
	if err := json.Unmarshal(shards["side.json"], &doc); err != nil {
		t.Fatal(err)
	}
	for _, q := range doc.Quests {
		if q.Prev != "" || q.Next != "" {
			t.Fatalf("日常不能串链: %+v", q)
		}
		if q.Kind != "daily" || q.DailyLimit != 1 {
			t.Fatalf("日常字段错误: %+v", q)
		}
	}
}
