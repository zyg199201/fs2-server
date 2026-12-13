package fs2server

import (
	"testing"
	"time"
)

// quest_recommend_internal_test.go —— 【升级推荐】「修炼之路」清单（P3）。
//
// 这批任务没有剧情 NPC，条件全部落在「今天做了多少」：
//   - daily_done：当天完成的不同日常条数（可限定族，如 cg_smll = 师门）；
//   - daily_kill：当天普通战斗胜利场次。
// 这里验证计数口径、跨天重置，以及任务确实要等条件达标才能交。

func TestDailyDoneCountByFamily(t *testing.T) {
	st := &PlayerState{UID: 1}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)

	AddDailyQuestDoneAt(st, "cg_smllM003", now)
	AddDailyQuestDoneAt(st, "cg_smllM0031", now)
	AddDailyQuestDoneAt(st, "cg_mrsjM001", now)

	if got := DailyDoneCountAt(st, "", now); got != 3 {
		t.Fatalf("任意日常应数 3 条（按 id 去重），实得 %d", got)
	}
	if got := DailyDoneCountAt(st, "cg_smll", now); got != 2 {
		t.Fatalf("师门族应数 2 条，实得 %d", got)
	}
	if got := DailyDoneCountAt(st, "cg_none", now); got != 0 {
		t.Fatalf("没有该族应数 0，实得 %d", got)
	}

	// 跨天：条数清零。
	next := now.AddDate(0, 0, 1)
	if got := DailyDoneCountAt(st, "", next); got != 0 {
		t.Fatalf("跨天应清零，实得 %d", got)
	}
}

func TestDailyKillCountResetsAcrossDays(t *testing.T) {
	st := &PlayerState{UID: 2}
	// 直接写字段：AddDailyKill 用的是 time.Now()，测试要固定日期。
	st.DailyKillDate = questDayKey(time.Now())
	st.DailyKills = 7
	if got := DailyKillCount(st); got != 7 {
		t.Fatalf("当天应 7 场，实得 %d", got)
	}
	// 换到昨天：读的时候应清成 0。
	st.DailyKillDate = questDayKey(time.Now().AddDate(0, 0, -1))
	if got := DailyKillCount(st); got != 0 {
		t.Fatalf("跨天应清零，实得 %d", got)
	}
	if st.DailyKills != 0 {
		t.Fatalf("清零后字段应为 0，实得 %d", st.DailyKills)
	}
	if got := AddDailyKill(st); got != 1 {
		t.Fatalf("清零后第一场应记 1，实得 %d", got)
	}
}

func TestRecommendQuestNeedsDailyCountsToFinish(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_mrtjM001", `{"id":"cg_mrtjM001","name":"[推荐]每日升级","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"百晓生","hint":"找百晓生接取任务"},{"kind":"daily_done","count":2,"hint":"今天完成任意 2 条日常任务"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"百晓生","hint":"回百晓生领奖"}],"reward":{"exp":100}}`)
	q, ok := QuestByID("cg_mrtjM001")
	if !ok {
		t.Fatal("测试任务没注册上")
	}
	st := &PlayerState{UID: 33, Level: 20, JIngjie: 3}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_mrtjM001", time.Now().Unix())
	st.MarkQuestStepDone("cg_mrtjM001", 0)

	if questReadyToFinish(st, q) {
		t.Fatal("一条日常都没做，不该能交")
	}
	AddDailyQuestDone(st, "cg_smllM003")
	if questReadyToFinish(st, q) {
		t.Fatal("只做 1 条，阈值 2 不该达标")
	}
	AddDailyQuestDone(st, "cg_mrsjM001")
	if !questReadyToFinish(st, q) {
		t.Fatal("做满 2 条日常后应该可以交")
	}
}

func TestPartyKillStepCountsTeamWins(t *testing.T) {
	st := &PlayerState{UID: 3}
	step := QuestStepCfg{Kind: "daily_party_kill", Count: 5}
	if questStepDone(st, "cg_bjzfM001", 1, step) {
		t.Fatal("没组队战斗时不该完成")
	}
	st.DailyTeamKillDate = questDayKey(time.Now())
	st.DailyTeamKills = 4
	if questStepDone(st, "cg_bjzfM001", 1, step) {
		t.Fatal("4/5 不该完成")
	}
	st.DailyTeamKills = 5
	if !questStepDone(st, "cg_bjzfM001", 1, step) {
		t.Fatal("5/5 应完成")
	}
}

func TestRecommendKillQuestNeedsFightWins(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_fs2tjM001", `{"id":"cg_fs2tjM001","name":"[推荐]每日历练","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"百晓生"},{"kind":"daily_kill","count":3},{"kind":"talk_npc","npc_scene":1002,"npc_name":"百晓生"}],"reward":{"exp":100}}`)
	q, ok := QuestByID("cg_fs2tjM001")
	if !ok {
		t.Fatal("测试任务没注册上")
	}
	st := &PlayerState{UID: 34, Level: 20, JIngjie: 3}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_fs2tjM001", time.Now().Unix())
	st.MarkQuestStepDone("cg_fs2tjM001", 0)

	if questReadyToFinish(st, q) {
		t.Fatal("没打过架不该能交")
	}
	for i := 0; i < 3; i++ {
		AddDailyKill(st)
	}
	if !questReadyToFinish(st, q) {
		t.Fatal("打满 3 场后应该可以交")
	}
}
