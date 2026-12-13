package fs2server

import (
	"testing"
)

// quest_prologue_internal_test.go —— 序章与主线的衔接（P1 Task 6）。
//
// 序章（newbie_quest.json，17 环，柏鉴之魂起手）是独立教程；主线链头是安阳城
// 的第一环。序章跑完时自动接上主线链头，玩家不用回城找 NPC 才知道下一步。

func TestPrologueEquivMapsFirstFourteen(t *testing.T) {
	if got := prologueEquiv("jq_newM003"); got != "newbie_jqM003" {
		t.Fatalf("映射错误: %q", got)
	}
	if got := prologueEquiv("jq_newM014"); got != "newbie_jqM014" {
		t.Fatalf("第 14 环应映射: %q", got)
	}
	if got := prologueEquiv("jq_newM015"); got != "" {
		t.Fatalf("15 环之后无映射，实得 %q", got)
	}
	if got := prologueEquiv("jq_nbM003"); got != "" {
		t.Fatalf("非 jq_newM 族不应映射，实得 %q", got)
	}
}

func TestAfterNewbieAcceptsEarliestHead(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "jq_newM001", `{"id":"jq_newM001","name":"[主线]初入西岐","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 11, Level: 10, JIngjie: 1, NewbieStage: 18}
	sess.actor = &PlayerActor{UID: 11, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "jq_newM001" {
		t.Fatalf("序章完成应接最前面的可用链头，实得 %q", st.ActiveQuestID)
	}
	if st.QuestSlot("jq_newM001") == nil {
		t.Fatal("自动接取必须建槽（槽是权威）")
	}
}

func TestAfterNewbieSkipsLockedHead(t *testing.T) {
	setupQuestTest(t) // 内置 M015（需 10 级 / 2 境界）与 M017（前置 M015）
	registerTestQuest(t, "jq_newM001", `{"id":"jq_newM001","name":"[主线]初入西岐","level_req":30,"jingjie_req":5,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	// 1 级 1 境界：M001 要 30 级 5 境界、M015 要 10 级 2 境界，全锁；M017 前置未完成。
	st := &PlayerState{UID: 12, Level: 1, JIngjie: 1, NewbieStage: 18}
	sess.actor = &PlayerActor{UID: 12, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "" {
		t.Fatalf("没有可用链头时不应硬接，实得 %q", st.ActiveQuestID)
	}
}
