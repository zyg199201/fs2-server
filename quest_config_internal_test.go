package fs2server

import (
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// resetQuestConfigForTest 重置单例，让每个测试可以注入自己的 FS。
func resetQuestConfigForTest() {
	questCfgOnce = sync.Once{}
	questFile = nil
	questCfgErr = nil
}

// mustLoadRealQuestConfig 强制加载**真实嵌入配置**（embed/data/quest_config.json
// + 全部任务分片），用完重置单例。
//
// 为什么不能只调 MustLoadQuestConfig：同一包里别的测试会往全局单例塞「两条任务」的
// 内存配置（setupQuestTest / registerTestQuest），一旦残留，按 id 遍历全表的完整性
// 测试就会看到 0 条支线并误报「分片没加载」。
func mustLoadRealQuestConfig(t *testing.T) {
	t.Helper()
	resetQuestConfigForTest()
	MustLoadQuestConfig()
	t.Cleanup(resetQuestConfigForTest)
}

// testNPC 是测试里统一用的真实 NPC（姬发 / 1002 场景 / icon=31005）。
// 必须真实存在于 embed/data/npcs.json，否则启动期校验会拦住。
const (
	testNPCName   = "姬发"
	testNPCScene  = 1002
	testNPCTalk   = `{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}`
	testNPCTalkEx = `{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发","next_scene":2000}`
	testFight     = `{"kind":"fight","enemy_id":"shiguan"}`
	testTravel    = `{"kind":"travel","scene":1003,"x":150,"y":150}`
	testCollect   = `{"kind":"collect","item_id":"RW01","count":3}`
	testReward    = `{"exp":4500,"money":1000,"items":[]}`
)

func TestQuestConfigLoadOK(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{
  "_schema_version": 1,
  "quests": [
    {"id":"jq_newM015","name":"A","level_req":10,"prev":"","next":"jq_newM017","steps":[` + testNPCTalk + `,` + testFight + `],"reward":` + testReward + `},
    {"id":"jq_newM017","name":"B","level_req":12,"prev":"jq_newM015","next":"","steps":[` + testTravel + `],"reward":{"exp":5000,"money":1200,"items":[]}}
  ]
}`),
		},
	}
	if _, err := loadQuestConfigFromFS(fsys); err != nil {
		t.Fatalf("加载不应报错，实得: %v", err)
	}
	q, ok := QuestByID("jq_newM015")
	if !ok || q.Name != "A" || q.Next != "jq_newM017" {
		t.Fatalf("QuestByID 错: ok=%v q=%+v", ok, q)
	}
	if _, ok := QuestByID("nobody"); ok {
		t.Fatalf("不存在的 id 不应查到")
	}
}

func TestQuestConfigBadKind(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[{"id":"x","name":"X","prev":"","next":"","steps":[{"kind":"jump"}],"reward":{}}]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("期望 kind 非法报错，实得: %v", err)
	}
}

func TestQuestConfigTalkMissingNPC(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[{"id":"x","name":"X","prev":"","next":"","steps":[{"kind":"talk_npc"}],"reward":{}}]}`),
		},
	}
	if _, err := loadQuestConfigFromFS(fsys); err == nil {
		t.Fatalf("期望 talk_npc 缺字段报错")
	}
}

func TestQuestConfigTravelAfterTravel(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[{"id":"x","name":"X","prev":"","next":"","steps":[` +
				testTravel + `,` + testNPCTalkEx + `],"reward":{}}]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "next_scene") {
		t.Fatalf("期望 travel 后 talk_npc 禁 next_scene 报错，实得: %v", err)
	}
}

func TestQuestIDsAndChain(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[
  {"id":"a","prev":"","next":"b","steps":[` + testNPCTalk + `],"reward":{}},
  {"id":"b","prev":"a","next":"c","steps":[` + testFight + `],"reward":{}},
  {"id":"c","prev":"b","next":"","steps":[` + testCollect + `],"reward":{}}
]}`),
		},
	}
	if _, err := loadQuestConfigFromFS(fsys); err != nil {
		t.Fatal(err)
	}
	ids := QuestIDs()
	if len(ids) != 3 {
		t.Fatalf("期望 3 个 id，实得 %d", len(ids))
	}
	if chain := QuestsInChain("a"); len(chain) != 3 || chain[2].ID != "c" {
		t.Fatalf("链头出发应遍历全链 a→b→c，实得 %v", chain)
	}
	if chain := QuestsInChain("b"); len(chain) != 3 || chain[0].ID != "a" {
		t.Fatalf("链中出发应追到链头再遍历，实得 %v", chain)
	}
	if chain := QuestsInChain("c"); len(chain) != 3 || chain[1].ID != "b" {
		t.Fatalf("链尾出发应回溯完整，实得 %v", chain)
	}
}

func TestQuestConfigCollectMissingItem(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[{"id":"x","name":"X","prev":"","next":"","steps":[{"kind":"collect","count":2}],"reward":{}}]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "item_id") {
		t.Fatalf("期望 collect 缺 item_id 报错，实得: %v", err)
	}
}

func TestQuestConfigEmptySteps(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[{"id":"x","name":"X","prev":"","next":"","steps":[],"reward":{}}]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "没有 steps") {
		t.Fatalf("期望空 steps 报错，实得: %v", err)
	}
}

func TestQuestConfigDuplicateID(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[
  {"id":"dup","prev":"","next":"","steps":[{"kind":"fight","enemy_id":"a"}],"reward":{}},
  {"id":"dup","prev":"","next":"","steps":[{"kind":"fight","enemy_id":"b"}],"reward":{}}
]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("期望重复 id 报错，实得: %v", err)
	}
}

func TestQuestConfigNPCNotFound(t *testing.T) {
	resetQuestConfigForTest()
	defer resetQuestConfigForTest()

	// 验证：talk_npc 引用不存在的 NPC 会直接报错（启动期硬校验）。
	// 这个测试用来防回归——未来如果有人关掉 NPC 存在性校验，这里会红。
	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[
  {"id":"bad","prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1,"npc_name":"不存在的NPC"}],"reward":{}}
]}`),
		},
	}
	_, err := loadQuestConfigFromFS(fsys)
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("期望 talk_npc 引用不存在 NPC 报错，实得: %v", err)
	}
}
