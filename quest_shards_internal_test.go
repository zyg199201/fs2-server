package fs2server

import (
	"testing"
	"testing/fstest"
)

func TestMainlineShardsMergeAndChain(t *testing.T) {
	MustLoadQuestConfig()
	ids := MainlineQuestIDs()
	heads := 0
	headID := ""
	for _, id := range ids {
		if q, _ := QuestByID(id); q.Prev == "" {
			heads++
			headID = id
		}
	}
	if heads != 1 {
		t.Fatalf("合并分片后主线链头应唯一，实得 %d", heads)
	}
	n := 0
	for cur := headID; cur != ""; {
		q, ok := QuestByID(cur)
		if !ok {
			t.Fatalf("链上节点 %q 不存在", cur)
		}
		n++
		cur = q.Next
		if n > len(ids) {
			t.Fatal("链条成环")
		}
	}
	if n != len(ids) {
		t.Fatalf("链长 %d != 配置节点数 %d（有节点在链外）", n, len(ids))
	}
	if len(ids) < 300 {
		t.Fatalf("主线节点数 %d，分片疑似没加载", len(ids))
	}
}

func TestMainlineShardGeneratedNodeIsPlayable(t *testing.T) {
	MustLoadQuestConfig()
	// 生成节点（不在人工配置里）必须有 client_known + 可执行步骤 + 非零奖励。
	q, ok := QuestByID("jq_xinshouM001")
	if !ok {
		t.Skip("客户端表版本不同，跳过")
	}
	if !q.ClientKnown {
		t.Fatal("生成节点必须 client_known=true，否则 471 会把奖励显示清 0")
	}
	if len(q.Steps) < 2 {
		t.Fatalf("步骤太少: %+v", q.Steps)
	}
	if q.Steps[0].Kind != "talk_npc" || q.Steps[len(q.Steps)-1].Kind != "talk_npc" {
		t.Fatalf("首末步应是对话: %+v", q.Steps)
	}
	if q.LevelReq < 1 {
		t.Fatalf("等级门槛未设置: %d", q.LevelReq)
	}
}

func TestShardOverridesBaseAndDropsEquiv(t *testing.T) {
	base := `{"quests":[
		{"id":"a","name":"旧A","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1,"money":2,"items":[]}},
		{"id":"old","name":"旧版本","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1,"money":2,"items":[]}}
	]}`
	shard := `{"quests":[
		{"id":"a","name":"新A","client_known":true,"prev":"","next":"b","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":9,"money":9,"items":[]},"equiv":["old"]},
		{"id":"b","name":"新B","client_known":true,"prev":"a","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":9,"money":9,"items":[]}}
	]}`
	fsys := fstest.MapFS{
		"embed/data/quest_config.json":    {Data: []byte(base)},
		"embed/data/quests/main_ch1.json": {Data: []byte(shard)},
	}
	f, err := loadQuestConfigFromFS(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Quests) != 2 {
		t.Fatalf("分片应覆盖 a、追加 b、丢掉等价旧节点 old，实得 %d: %+v", len(f.Quests), f.Quests)
	}
	if q, _ := f.byID["a"]; q == nil || q.Name != "新A" || q.Reward.Exp != 9 {
		t.Fatalf("同 id 应以分片为准: %+v", q)
	}
	if _, ok := f.byID["old"]; ok {
		t.Fatal("等价旧节点必须被剔除")
	}
}

