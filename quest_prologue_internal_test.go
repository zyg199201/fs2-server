package fs2server

import (
	"fs2server/internal/config"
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
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 11, Level: 10, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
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
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	// 1 级 1 境界：M001 要 30 级 5 境界、M015 要 10 级 2 境界，全锁；M017 前置未完成。
	st := &PlayerState{UID: 12, Level: 1, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
	sess.actor = &PlayerActor{UID: 12, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "" {
		t.Fatalf("没有可用链头时不应硬接，实得 %q", st.ActiveQuestID)
	}
}

// 序章完成后的自动接取只认主线链头：活动/支线/日常/引导任务的 prev 同样是 ""，
// 不按 kind 过滤就会接到排在前面的活动任务（next=""，交完断链没任务也没引导）。
func TestAfterNewbiePicksMainlineHeadNotEventHead(t *testing.T) {
	resetQuestConfigForTest()
	t.Cleanup(resetQuestConfigForTest)
	questFile = &questConfigFile{
		Quests: []QuestConfig{},
		byID:   map[string]*QuestConfig{},
	}
	// 顺序模仿合并后的真实顺序：活动 / 支线 / 日常 / 引导 都排在主线前面。
	registerTestQuest(t, "hd_event_head", `{"id":"hd_event_head","kind":"event","name":"【不朽的老树根】","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "side_head", `{"id":"side_head","kind":"side","name":"[支线]采集","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "daily_head", `{"id":"daily_head","kind":"daily","name":"[常规]斩妖","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "guide_head", `{"id":"guide_head","kind":"guide","name":"[指引]斩妖除害","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "main_head", `{"id":"main_head","kind":"mainline","name":"[主线]前世之因","level_req":1,"jingjie_req":1,"prev":"","next":"main_2","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1002,"x":10,"y":10}],"reward":{"exp":1}}`)

	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 13, Level: 10, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
	sess.actor = &PlayerActor{UID: 13, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "main_head" {
		t.Fatalf("序章完成应接主线链头 main_head，实得 %q", st.ActiveQuestID)
	}
}

// 没有主线链头可接时，也不能把活动/支线链头当主线硬接。
func TestAfterNewbieNeverAcceptsNonMainline(t *testing.T) {
	resetQuestConfigForTest()
	t.Cleanup(resetQuestConfigForTest)
	questFile = &questConfigFile{
		Quests: []QuestConfig{},
		byID:   map[string]*QuestConfig{},
	}
	registerTestQuest(t, "hd_event_head", `{"id":"hd_event_head","kind":"event","name":"【不朽的老树根】","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "side_head", `{"id":"side_head","kind":"side","name":"[支线]采集","level_req":1,"jingjie_req":1,"prev":"","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)

	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 14, Level: 10, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
	sess.actor = &PlayerActor{UID: 14, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "" {
		t.Fatalf("非主线链头不应被自动接成主线，实得 %q", st.ActiveQuestID)
	}
}

// 真实配置回归：序章完成自动接的是主线唯一链头 jq_fs1nbM001，不是活动任务
// hd_qm2013M013（【不朽的老树根】，三步：找常青→去云齐正所在地→向云齐正复命）。
func TestAfterNewbieRealConfigAcceptsMainlineHead(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 15, Level: 10, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
	sess.actor = &PlayerActor{UID: 15, State: st}
	NormalizeQuest(st)

	QuestAutoAcceptAfterNewbie(srv, sess, st)
	if st.ActiveQuestID != "jq_fs1nbM001" {
		q, _ := QuestByID(st.ActiveQuestID)
		var name, kind, next string
		if q != nil {
			name, kind, next = q.Name, q.Kind, q.Next
		}
		t.Fatalf("序章完成应接主线链头 jq_fs1nbM001，实得 %q（%s kind=%s next=%q）", st.ActiveQuestID, name, kind, next)
	}
	q, _ := QuestByID(st.ActiveQuestID)
	if q == nil || q.Kind != "mainline" || q.Next == "" {
		t.Fatalf("接到的必须是带后续的 mainline 任务: %+v", q)
	}
}
