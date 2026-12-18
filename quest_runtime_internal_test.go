package fs2server

import "testing"

// quest_runtime_internal_test.go —— 任务槽（QuestRuntime）与老档迁移。
// P0 Task 1/2：Quests 成为任务状态权威，ActiveQuestID 降级为主线镜像。

// 老档（只有旧字段）迁移后，步号/进度/done 位必须一致，且迁移幂等。
func TestMigrateQuestStateFromLegacy(t *testing.T) {
	st := &PlayerState{
		QuestState: QuestState{
			ActiveQuestID:  "jq_newM015",
			QuestStepIndex: 2,
			QuestProgress:  map[string]int32{"jq_newM015": 2, "jq_newM015__RW01": 1},
			QuestDoneFlags: map[string]bool{"jq_newM015__0": true, "jq_newM015__1": true},
		},
	}
	MigrateQuestState(st, 1700000000)
	rt := st.QuestSlot("jq_newM015")
	if rt == nil {
		t.Fatal("迁移后应该有条目")
	}
	if rt.Step != 2 || rt.Progress["jq_newM015"] != 2 || rt.Progress["jq_newM015__RW01"] != 1 {
		t.Fatalf("步号/进度不一致: %+v", rt)
	}
	if !rt.Done[0] || !rt.Done[1] || rt.Done[2] {
		t.Fatalf("done 位不一致: %+v", rt.Done)
	}
	if !st.QuestMigrated {
		t.Fatal("应标记 QuestMigrated")
	}
	MigrateQuestState(st, 1700000099)
	if got := st.QuestSlot("jq_newM015").Accepted; got != 1700000000 {
		t.Fatalf("重复迁移不应覆盖 Accepted: %d", got)
	}
}

// 迁移只搬本任务的进度键，不能把别的任务的进度带过来。
func TestMigrateQuestStateKeepsOnlyOwnProgress(t *testing.T) {
	st := &PlayerState{
		QuestState: QuestState{
			ActiveQuestID:  "jq_newM015",
			QuestStepIndex: 1,
			QuestProgress:  map[string]int32{"jq_newM015": 1, "cg_otherM001": 9},
			QuestDoneFlags: map[string]bool{"cg_otherM001__0": true},
		},
	}
	MigrateQuestState(st, 1)
	rt := st.QuestSlot("jq_newM015")
	if rt == nil {
		t.Fatal("应有槽")
	}
	if _, ok := rt.Progress["cg_otherM001"]; ok {
		t.Fatal("不得搬运其他任务的进度键")
	}
	if rt.Done[0] {
		t.Fatal("不得搬运其他任务的 done 位")
	}
}

// 计数不得为负。
func TestAddQuestCountStopsAtZero(t *testing.T) {
	st := &PlayerState{}
	rt := st.EnsureQuestSlot("cg_xM001", 1)
	if rt == nil {
		t.Fatal("EnsureQuestSlot 应建槽")
	}
	st.AddQuestCount("cg_xM001", "k", 3)
	if got := st.AddQuestCount("cg_xM001", "k", -5); got != 0 {
		t.Fatalf("计数不应为负: %d", got)
	}
}

// NormalizeQuest 登录时应把老档单任务字段搬进槽，CurrentQuest 读槽。
func TestNormalizeQuestMigratesLegacySlot(t *testing.T) {
	setupQuestTest(t)
	st := &PlayerState{
		Level: 20, JIngjie: 3,
		QuestState: QuestState{
			ActiveQuestID:  "jq_newM015",
			QuestStepIndex: 1,
			QuestProgress:  map[string]int32{"jq_newM015": 0},
			QuestDoneFlags: map[string]bool{"jq_newM015__0": true},
		},
	}
	NormalizeQuest(st)
	if st.QuestSlot("jq_newM015") == nil {
		t.Fatal("NormalizeQuest 应触发迁移")
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || qID(q) != "jq_newM015" || idx != 1 {
		t.Fatalf("CurrentQuest 应读槽: ok=%v id=%q idx=%d", ok, qID(q), idx)
	}
}

func qID(q *QuestConfig) string {
	if q == nil {
		return ""
	}
	return q.ID
}
