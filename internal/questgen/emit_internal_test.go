package questgen

import (
	"encoding/json"
	"testing"
)

// emit_internal_test.go —— 分片生成与串链（P1 Task 4）。

func TestEmitChainsNodes(t *testing.T) {
	nodes := []Node{
		{Chapter: "【一章一回】商纣无道民生怨", Order: 15, ID: "jq_newM015", Name: "甲", Exp: 45},
		{Chapter: "【一章一回】商纣无道民生怨", Order: 16, ID: "jq_newM016", Name: "乙", Money: 35},
		{Chapter: "【一章三回】轩辕坟子牙焚妖", Order: 1, ID: "jq_newM200", Name: "丙"},
	}
	shards, err := Emit(nodes, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(shards) != 1 {
		t.Fatalf("一章应产出一个分片，实得 %d", len(shards))
	}
	var doc struct {
		Quests []map[string]interface{} `json:"quests"`
	}
	if err := json.Unmarshal(shards["main_ch1.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Quests[0]["next"] != "jq_newM016" || doc.Quests[1]["prev"] != "jq_newM015" {
		t.Fatalf("链未串起来: %+v", doc.Quests)
	}
	if doc.Quests[2]["prev"] != "jq_newM016" {
		t.Fatalf("章回之间应首尾相接: %+v", doc.Quests[2])
	}
	if doc.Quests[0]["client_known"] != true {
		t.Fatalf("主线分片必须 client_known=true")
	}
	if doc.Quests[0]["last"] != nil {
		t.Fatal("不存在字段不应出现")
	}
}

func TestEmitSplitsByChapterAndLinksChapters(t *testing.T) {
	nodes := []Node{
		{Chapter: "【一章一回】商纣无道民生怨", Order: 1, ID: "jq_newM001", Name: "甲"},
		{Chapter: "【二章一回】锄奸反商劫法场", Order: 1, ID: "jq_newM100", Name: "乙"},
		{Chapter: "【四章五回】西岐迎战四天王", Order: 1, ID: "jq_newM400", Name: "丙"},
	}
	shards, err := Emit(nodes, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(shards) != 3 {
		t.Fatalf("应产出 3 个分片，实得 %d", len(shards))
	}
	var ch1 struct {
		Quests []struct{ Next string } `json:"quests"`
	}
	if err := json.Unmarshal(shards["main_ch1.json"], &ch1); err != nil {
		t.Fatal(err)
	}
	if ch1.Quests[0].Next != "jq_newM100" {
		t.Fatalf("章间未串链，实得 %q", ch1.Quests[0].Next)
	}
	var ch4 struct {
		Quests []struct{ Next, Prev string } `json:"quests"`
	}
	if err := json.Unmarshal(shards["main_ch4.json"], &ch4); err != nil {
		t.Fatal(err)
	}
	if ch4.Quests[0].Next != "" {
		t.Fatalf("末章尾 next 必须为空，实得 %q", ch4.Quests[0].Next)
	}
	// 章间必须是双向的：下一章首节点 prev 指向上一章尾节点。
	if ch4.Quests[0].Prev != "jq_newM100" {
		t.Fatalf("章间 prev 未回填，实得 %q", ch4.Quests[0].Prev)
	}
}

func TestEmitStepsUseBoundNPC(t *testing.T) {
	pool := []NPCRef{
		{ID: 4, Scene: 1001, Name: "安阳商人", SubType: "家族任务"},
		{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"},
	}
	nodes := []Node{{Chapter: "【一章一回】商纣无道民生怨", Order: 1, ID: "jq_newM001", Name: "[主线]甲"}}
	shards, err := Emit(nodes, EmitOptions{Pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Quests []struct {
			Steps []Step `json:"steps"`
		} `json:"quests"`
	}
	if err := json.Unmarshal(shards["main_ch1.json"], &doc); err != nil {
		t.Fatal(err)
	}
	steps := doc.Quests[0].Steps
	if len(steps) < 2 || steps[0].Kind != "talk_npc" || steps[0].NPCScene != 1001 {
		t.Fatalf("首步应落在章回锚定场景 1001: %+v", steps)
	}
}
