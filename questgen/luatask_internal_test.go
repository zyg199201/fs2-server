package questgen

import (
	"os"
	"path/filepath"
	"testing"
)

// luatask_internal_test.go —— 任务脚本（info/mission/*.lua.dec）解析与合并。

const luaFixture = `
local const_task_table = {}
local const_string_table = {}

table.merge(const_string_table, {
	zj_demo1 = "你好",
})

table.merge(const_task_table, {
	zj_demoM001 = {
		任务类别 = "【传记】 西岐八俊",
		任务名 = "八政",
		任务金钱奖励 = 120,
		任务经验奖励 = 3000,
		任务背景 = "西岐素有贤臣良将。",
		任务歌词 = {},
		任务描述 = {
			"",
			"前往#R西岐城#n向#R岐老#n打听八俊。",
			"找#R毛公遂#n帮忙。"
		},
		任务区域 = {},
		任务物品奖励 = {"RW01", "RW02"}
	},
	tz_demoM001 = {
		任务类别 = TEXT("【挑战任务】缘生"),
		任务名 = TEXT("[挑战]噩梦连连"),
		任务金钱奖励 = 0,
		任务经验奖励 = 1000,
		任务背景 = TEXT("散宜生被噩梦困扰，去问周公。"),
		任务描述 = {
			"",
			"",
			TEXT("问问#R周公旦#n这是怎么回事。")
		},
		任务物品奖励 = {}
	},
	tpl_none = {},
})
`

func TestParseLuaTasks(t *testing.T) {
	tasks := ParseLuaTasks(luaFixture)
	if len(tasks) != 3 {
		t.Fatalf("应解析 3 条，实得 %d", len(tasks))
	}
	m1 := tasks["zj_demoM001"]
	if m1.Name != "八政" || m1.Category != "【传记】 西岐八俊" {
		t.Fatalf("名字/类别解析错: %+v", m1)
	}
	if m1.Exp != 3000 || m1.Money != 120 {
		t.Fatalf("奖励解析错: %+v", m1)
	}
	if len(m1.Items) != 2 || m1.Items[0] != "RW01" {
		t.Fatalf("物品解析错: %v", m1.Items)
	}
	// 描述要洗掉 #R/#n，并丢掉空行。
	if len(m1.Desc) != 2 {
		t.Fatalf("描述应 2 行（去空行），实得 %v", m1.Desc)
	}
	if m1.Desc[0] != "前往西岐城向岐老打听八俊。" {
		t.Fatalf("描述清洗错: %q", m1.Desc[0])
	}
	// TEXT("…") 包裹的字段也要认。
	t1 := tasks["tz_demoM001"]
	if t1.Category != "【挑战任务】缘生" || t1.Name != "[挑战]噩梦连连" || t1.Exp != 1000 {
		t.Fatalf("TEXT() 包裹解析错: %+v", t1)
	}
	if len(t1.Desc) != 1 {
		t.Fatalf("描述应 1 行，实得 %v", t1.Desc)
	}
}

func TestMergeLuaTasksFillsClientTable(t *testing.T) {
	tasks := map[string]ClientTask{
		"zj_demoM001": {ID: "zj_demoM001"},                                // tasks.json 里是空壳
		"jq_newM001":  {ID: "jq_newM001", Name: "隐者出世", Background: "已有"}, // 不该被覆盖
	}
	lua := ParseLuaTasks(luaFixture)
	added, filled := MergeLuaTasks(tasks, lua)
	if added != 1 { // tz_demoM001 客户端表里没有
		t.Fatalf("应新增 1 条，实得 %d", added)
	}
	if filled != 1 { // zj_demoM001 被补全
		t.Fatalf("应补全 1 条，实得 %d", filled)
	}
	if tasks["zj_demoM001"].Name != "八政" || len(tasks["zj_demoM001"].Desc) != 2 {
		t.Fatalf("空壳任务没被补全: %+v", tasks["zj_demoM001"])
	}
	if tasks["jq_newM001"].Name != "隐者出世" || tasks["jq_newM001"].Background != "已有" {
		t.Fatal("已有内容不该被脚本覆盖")
	}
	if _, ok := tasks["zj_demoM001"]; !ok {
		t.Fatal("补全后 id 应保留")
	}
}

func TestParseLuaTaskDirRealData(t *testing.T) {
	dir := filepath.Join("..", "_offline", "exported", "data", "info", "mission")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("没有任务脚本目录，跳过: %v", err)
	}
	tasks, err := ParseLuaTaskDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) < 1600 {
		t.Fatalf("全量脚本应 ≥1600 条，实得 %d", len(tasks))
	}
	// 传记应带名字与描述（tasks.json 里这两列是空的）。
	q, ok := tasks["zj_bajunM001"]
	if !ok {
		t.Fatal("缺 zj_bajunM001")
	}
	if q.Name == "" || len(q.Desc) == 0 || q.Category == "" {
		t.Fatalf("传记任务文本不全: %+v", q)
	}
}

func TestTaskTextPrefersDesc(t *testing.T) {
	tk := ClientTask{Background: "背景", Desc: []string{"去西岐找岐老。", "回报毛公遂。"}}
	if got := TaskText(tk); got != "去西岐找岐老。回报毛公遂。" {
		t.Fatalf("应优先用任务描述，实得 %q", got)
	}
	if got := TaskText(ClientTask{Background: "背景"}); got != "背景" {
		t.Fatalf("没有描述时用背景，实得 %q", got)
	}
}
