package questgen

import "testing"

// extract_internal_test.go —— 章回归一与节点去重（P1 Task 1）。

func TestNormalizeChapter(t *testing.T) {
	cases := map[string]string{
		"【一章一回】商纣无道民生怨":  "【一章一回】商纣无道民生怨",
		"【四章二回]】姜子牙一上昆仑": "【四章二回】姜子牙一上昆仑",
		"【常规任务】":         "",
		"新手指引":           "",
		"":               "",
	}
	for in, want := range cases {
		if got := NormalizeChapter(in); got != want {
			t.Fatalf("NormalizeChapter(%q)=%q want %q", in, got, want)
		}
	}
}

func TestExtractNodesDedupesAndOrders(t *testing.T) {
	tasks := map[string]ClientTask{
		"jq_newM005": {ID: "jq_newM005", Name: "[主线]甲", Category: "【一章一回】商纣无道民生怨"},
		"cg_xM0005":  {ID: "cg_xM0005", Name: "[主线]甲", Category: "【一章一回】商纣无道民生怨"},
		"jq_newM015": {ID: "jq_newM015", Name: "[主线]乙", Category: "【一章一回】商纣无道民生怨"},
		"jq_newM016": {ID: "jq_newM016", Name: "[主线]丙", Category: "【一章二回】伯邑考为情赴商"},
		"cg_side":    {ID: "cg_side", Name: "[支线]丁", Category: "【支线剧情】"},
	}
	nodes := ExtractNodes(tasks)
	if len(nodes) != 3 {
		t.Fatalf("应得 3 个节点，实得 %d: %+v", len(nodes), nodes)
	}
	if nodes[0].ID != "jq_newM005" || len(nodes[0].EquivIDs) != 1 || nodes[0].EquivIDs[0] != "cg_xM0005" {
		t.Fatalf("去重应保留 jq_new 基准并按 M 号排序: %+v", nodes[0])
	}
	if nodes[1].ID != "jq_newM015" || nodes[2].Chapter != "【一章二回】伯邑考为情赴商" {
		t.Fatalf("章回划分错误: %+v", nodes)
	}
}

// 章回顺序按（章号,回号）升序，不依赖 map 遍历顺序。
func TestExtractNodesChapterOrder(t *testing.T) {
	tasks := map[string]ClientTask{
		"a": {ID: "a", Name: "甲", Category: "【二章一回】锄奸反商劫法场"},
		"b": {ID: "b", Name: "乙", Category: "【一章三回】轩辕坟子牙焚妖"},
		"c": {ID: "c", Name: "丙", Category: "【一章二回】伯邑考为情赴商"},
	}
	nodes := ExtractNodes(tasks)
	chs := Chapters(nodes)
	want := []string{"【一章二回】伯邑考为情赴商", "【一章三回】轩辕坟子牙焚妖", "【二章一回】锄奸反商劫法场"}
	for i := range want {
		if chs[i] != want[i] {
			t.Fatalf("章回顺序错误: %v", chs)
		}
	}
}

func TestCnNum(t *testing.T) {
	cases := map[string]int{"一": 1, "三": 3, "十": 10, "十二": 12, "二十": 20}
	for in, want := range cases {
		if got := cnNum(in); got != want {
			t.Fatalf("cnNum(%q)=%d want %d", in, got, want)
		}
	}
}
