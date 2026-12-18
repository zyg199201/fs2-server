package fs2server

import (
	"testing"
	"testing/fstest"
)

func setupQuestTest(t *testing.T) {
	t.Helper()
	resetQuestConfigForTest()
	fsys := fstest.MapFS{
		"embed/data/quest_config.json": &fstest.MapFile{
			Data: []byte(`{"_schema_version":1,"quests":[
  {"id":"jq_newM015","name":"除暴安良","level_req":10,"jingjie_req":2,"prev":"","next":"jq_newM017","steps":[
    {"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"},
    {"kind":"fight","enemy_id":"shiguan","enemy_count":3},
    {"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"}
  ],"reward":{"exp":4500,"money":1000,"items":[]}},
  {"id":"jq_newM017","name":"初入轩辕坟","level_req":12,"jingjie_req":2,"prev":"jq_newM015","next":"","steps":[
    {"kind":"travel","scene":1003,"x":150,"y":150},
    {"kind":"collect","item_id":"RW01","count":2}
  ],"reward":{"exp":5000,"money":1200,"items":[]}}
]}`),
		},
	}
	if _, err := loadQuestConfigFromFS(fsys); err != nil {
		t.Fatal(err)
	}
}

func newTestState(level, jingjie uint32) *PlayerState {
	return &PlayerState{Level: level, JIngjie: jingjie}
}

// NormalizeQuest 惰性建表测试。
func TestNormalizeQuestInitMaps(t *testing.T) {
	setupQuestTest(t)
	st := &PlayerState{}
	if st.QuestProgress != nil || st.QuestDoneFlags != nil || st.CompletedQuests != nil {
		t.Fatalf("初始应为 nil")
	}
	NormalizeQuest(st)
	if st.QuestProgress == nil || st.QuestDoneFlags == nil || st.CompletedQuests == nil {
		t.Fatalf("NormalizeQuest 应惰性建表")
	}
}

// NormalizeQuest 清理非法 active quest。
func TestNormalizeQuestClearBadActive(t *testing.T) {
	setupQuestTest(t)
	st := &PlayerState{QuestState: QuestState{ActiveQuestID: "不存在的id", QuestStepIndex: 2}}
	NormalizeQuest(st)
	if st.ActiveQuestID != "" {
		t.Fatalf("非法 active 应清空，实得: %q", st.ActiveQuestID)
	}
}

// IsQuestUnlocked 基本门禁：等级、境界、前置。
func TestIsQuestUnlocked(t *testing.T) {
	setupQuestTest(t)

	// 等级不够
	st := newTestState(5, 2)
	if IsQuestUnlocked(st, "jq_newM015") {
		t.Fatalf("等级不够不应解锁")
	}

	// 境界不够
	st = newTestState(10, 1)
	if IsQuestUnlocked(st, "jq_newM015") {
		t.Fatalf("境界不够不应解锁")
	}

	// 正好达标
	st = newTestState(10, 2)
	if !IsQuestUnlocked(st, "jq_newM015") {
		t.Fatalf("等级境界达标应解锁")
	}

	// 前置未完成 → M017 不应解锁
	st = newTestState(20, 5)
	if IsQuestUnlocked(st, "jq_newM017") {
		t.Fatalf("前置未完成不应解锁 M017")
	}

	// 前置完成 → M017 解锁
	st.CompletedQuests = map[string]bool{"jq_newM015": true}
	if !IsQuestUnlocked(st, "jq_newM017") {
		t.Fatalf("前置完成应解锁 M017")
	}

	// 重复接 → 已完成的任务不应再解锁
	if IsQuestUnlocked(st, "jq_newM015") {
		t.Fatalf("已完成的不应再解锁")
	}

	// 激活中 → 正在进行的不应解锁
	st.ActiveQuestID = "jq_newM017"
	if IsQuestUnlocked(st, "jq_newM017") {
		t.Fatalf("激活中的不应再解锁")
	}
}

// IsQuestComplete：fight 进度 + collect 进度 + doneFlag。
func TestIsQuestComplete(t *testing.T) {
	setupQuestTest(t)

	// 空状态 → 未完成
	st := newTestState(20, 5)
	if IsQuestComplete(st, "jq_newM015") {
		t.Fatalf("空状态不应 complete")
	}

	// M015: 3 fight + 两端 talk_npc → 每个 step 独立判 doneFlag
	// steps = [talk_npc, fight, talk_npc]
	st.ActiveQuestID = "jq_newM015"
	st.QuestProgress = map[string]int32{"jq_newM015": 2}
	st.QuestDoneFlags = map[string]bool{
		"jq_newM015__0": true, // step 0 talk_npc done
		"jq_newM015__2": true, // step 2 talk_npc done
	}
	if IsQuestComplete(st, "jq_newM015") {
		t.Fatalf("fight 进度 2 不足不应 complete")
	}
	st.QuestProgress["jq_newM015"] = 3
	if !IsQuestComplete(st, "jq_newM015") {
		t.Fatalf("fight 进度 3 + step0/2 done 应 complete")
	}

	// M017: travel + collect RW01 x2
	// steps = [travel, collect]
	st2 := newTestState(20, 5)
	st2.ActiveQuestID = "jq_newM017"
	st2.QuestDoneFlags = map[string]bool{
		"jq_newM017__0": true, // step 0 travel done
	}
	st2.QuestProgress = map[string]int32{}
	if IsQuestComplete(st2, "jq_newM017") {
		t.Fatalf("collect 进度未加不应 complete")
	}
	st2.QuestProgress["jq_newM017__RW01"] = 2
	if !IsQuestComplete(st2, "jq_newM017") {
		t.Fatalf("collect 进度达标应 complete")
	}
}

// CurrentQuest：激活/未激活两种情况。
func TestCurrentQuest(t *testing.T) {
	setupQuestTest(t)
	st := newTestState(20, 5)
	if q, idx, ok := CurrentQuest(st); ok {
		t.Fatalf("空 active 不应返回 ok: q=%+v idx=%d", q, idx)
	}
	st.ActiveQuestID = "jq_newM015"
	st.QuestStepIndex = 1
	q, idx, ok := CurrentQuest(st)
	if !ok {
		t.Fatalf("有 active 应 ok")
	}
	if q.ID != "jq_newM015" || idx != 1 {
		t.Fatalf("CurrentQuest 返回错: q=%s idx=%d", q.ID, idx)
	}
}

// MatchNPC：匹配接/交 NPC。
func TestMatchNPC(t *testing.T) {
	setupQuestTest(t)
	st := &PlayerState{QuestState: QuestState{ActiveQuestID: "jq_newM015", QuestStepIndex: 0}}
	NormalizeQuest(st)

	q, isAccept, isFinish, ok := MatchNPC(st, 1002, "姜子牙")
	if !ok || !isAccept || !isFinish {
		// M015 3 steps: talk_npc(接) → fight → talk_npc(交)
		// 第一步和最后一步都是 姜子牙/1002，所以 isAccept && isFinish 应该同时为 true
		t.Fatalf("预期姜子牙/1002 是接+交 NPC，实得 ok=%v accept=%v finish=%v q_id=%s",
			ok, isAccept, isFinish, func() string {
				if q != nil {
					return q.ID
				}
				return ""
			}())
	}

	// 不匹配的 NPC
	_, isAccept, isFinish, ok = MatchNPC(st, 1003, "申公豹")
	if ok || isAccept || isFinish {
		t.Fatalf("不匹配的 NPC 不应 ok")
	}

	// 无激活任务时不应匹配
	st.ActiveQuestID = ""
	_, _, _, ok = MatchNPC(st, 1002, "姜子牙")
	if ok {
		t.Fatalf("无 active 不应匹配任何 NPC")
	}
}

// UnlockedQuests：返回所有可接的。
func TestUnlockedQuests(t *testing.T) {
	setupQuestTest(t)
	st := newTestState(20, 5) // M015/M017 都满足等级境界
	st.CompletedQuests = map[string]bool{"jq_newM015": true}

	ids := UnlockedQuests(st)
	if len(ids) != 1 || ids[0].ID != "jq_newM017" {
		t.Fatalf("前置未完成的 M017 不应解锁；已完成 M015 不应再解锁；实际: %d 个", len(ids))
	}
}
