package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// quest_daily_internal_test.go —— 日常/周常次数口径（P2）。
//
// 设计验收：连续 3 天模拟跨天，次数正确重置；每类每日上限生效；
// 日常与主线可以并行接。

func TestDailyQuestCountsResetAcrossDays(t *testing.T) {
	st := &PlayerState{UID: 1}
	// 2026-12-14 是周一，连测三天都落在同一 ISO 周（W51），才能区分日/周两级重置。
	d1 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)
	d2 := d1.AddDate(0, 0, 1)
	d3 := d1.AddDate(0, 0, 2)

	AddDailyQuestDoneAt(st, "fb_rxys_bhgM001", d1)
	AddDailyQuestDoneAt(st, "fb_rxys_bhgM001", d1)
	if got := DailyQuestUsedAt(st, "fb_rxys_bhgM001", d1); got != 2 {
		t.Fatalf("当天应记 2 次，实得 %d", got)
	}
	// 跨天：当天计数清零，但周计数保留。
	if got := DailyQuestUsedAt(st, "fb_rxys_bhgM001", d2); got != 0 {
		t.Fatalf("跨天应清零，实得 %d", got)
	}
	if got := WeeklyQuestUsedAt(st, "fb_rxys_bhgM001", d2); got != 2 {
		t.Fatalf("同周应保留 2 次，实得 %d", got)
	}
	// 再跨到第三天仍为 0，说明重置是「按日键」而不是一次性。
	if got := DailyQuestUsedAt(st, "fb_rxys_bhgM001", d3); got != 0 {
		t.Fatalf("第三天应仍为 0，实得 %d", got)
	}
}

func TestDailyLimitBlocksSecondAccept(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "fb_rxys_bhgM001", `{"id":"fb_rxys_bhgM001","name":"[日行一善]安抚小颜","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":10}}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, frames := captureSession(t, srv)
	_ = drainFrames(frames, 20*time.Millisecond)
	st := &PlayerState{UID: 31, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 31, State: st}
	NormalizeQuest(st)
	NormalizeDailyQuests(st, time.Now())

	srv.Quest().AcceptQuest(sess, "fb_rxys_bhgM001")
	if st.QuestSlot("fb_rxys_bhgM001") == nil {
		t.Fatal("第一次应能接")
	}
	// 直接交掉（两步都是对话）。
	st.MarkQuestStepDone("fb_rxys_bhgM001", 0)
	srv.Quest().FinishQuest(sess, "fb_rxys_bhgM001")
	if !st.CompletedQuests["fb_rxys_bhgM001"] && st.DailyDone["fb_rxys_bhgM001"] != 1 {
		t.Fatalf("日常完成应记次数，实得 done=%v count=%d", st.CompletedQuests, st.DailyDone["fb_rxys_bhgM001"])
	}
	if st.CompletedQuests["fb_rxys_bhgM001"] {
		t.Fatal("日常不能写永久完成，否则第二天接不到")
	}
	// 同日第二次：被上限挡住。
	srv.Quest().AcceptQuest(sess, "fb_rxys_bhgM001")
	if st.QuestSlot("fb_rxys_bhgM001") != nil {
		t.Fatal("超过每日上限后不应再接上")
	}
}

func TestDailyAndMainlineRunInParallel(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "fb_rxys_jsmtM001", `{"id":"fb_rxys_jsmtM001","name":"[日行一善]询问伤兵","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"}],"reward":{"exp":10}}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, frames := captureSession(t, srv)
	_ = drainFrames(frames, 20*time.Millisecond)
	st := &PlayerState{UID: 32, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 32, State: st}
	NormalizeQuest(st)

	// 先接主线 M015（10 级 / 2 境界可接）。
	srv.Quest().AcceptQuest(sess, "jq_newM015")
	if st.ActiveQuestID != "jq_newM015" {
		t.Fatalf("主线应接上，实得 %q", st.ActiveQuestID)
	}
	// 主线进行中仍能接日常。
	srv.Quest().AcceptQuest(sess, "fb_rxys_jsmtM001")
	if st.QuestSlot("fb_rxys_jsmtM001") == nil {
		t.Fatal("主线进行中应能并行接日常")
	}
	if st.ActiveQuestID != "jq_newM015" {
		t.Fatalf("并行任务不能抢主线镜像，实得 %q", st.ActiveQuestID)
	}
	// 交日常：只删自己的槽，主线不受影响。
	st.MarkQuestStepDone("fb_rxys_jsmtM001", 0)
	srv.Quest().FinishQuest(sess, "fb_rxys_jsmtM001")
	if st.QuestSlot("fb_rxys_jsmtM001") != nil {
		t.Fatal("日常交完应删槽")
	}
	if st.ActiveQuestID != "jq_newM015" || st.QuestSlot("jq_newM015") == nil {
		t.Fatalf("交日常不能清掉主线: active=%q slot=%v", st.ActiveQuestID, st.QuestSlot("jq_newM015") != nil)
	}
}

func TestDailyChainUnlocksWithTodaysProgress(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "fb_rxys_xqltM001", `{"id":"fb_rxys_xqltM001","name":"[日行一善]了解前情","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":10}}`)
	registerTestQuest(t, "fb_rxys_xqltM002", `{"id":"fb_rxys_xqltM002","name":"[日行一善]接引游魂","kind":"daily","daily_limit":1,"prev":"fb_rxys_xqltM001","level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":10}}`)
	st := &PlayerState{UID: 33, Level: 20, JIngjie: 3}
	NormalizeQuest(st)

	if IsQuestUnlocked(st, "fb_rxys_xqltM002") {
		t.Fatal("前置没做过，第二环不该解锁")
	}
	AddDailyQuestDone(st, "fb_rxys_xqltM001")
	if !IsQuestUnlocked(st, "fb_rxys_xqltM002") {
		t.Fatal("今天做过前置，第二环当天应能接")
	}
	// 第二天：前置的「今天做过」失效，第二环重新锁上（整条日常隔天重做）。
	tomorrow := time.Now().AddDate(0, 0, 1)
	NormalizeDailyQuests(st, tomorrow)
	if IsQuestUnlocked(st, "fb_rxys_xqltM002") {
		t.Fatal("跨天后前置记录失效，第二环应重新上锁")
	}
}

func dailyQuestIDs() []string {
	out := []string{}
	for _, id := range QuestIDs() {
		if q, ok := QuestByID(id); ok && q.Kind == "daily" {
			out = append(out, id)
		}
	}
	return out
}

func TestDailyQuestsLoaded(t *testing.T) {
	mustLoadRealQuestConfig(t)
	ids := dailyQuestIDs()
	if len(ids) < 25 {
		t.Fatalf("日常节点只有 %d 条，side.json 日常部分可能没加载", len(ids))
	}
	for _, id := range ids {
		q, _ := QuestByID(id)
		if q.DailyLimit != 1 {
			t.Fatalf("%s daily_limit=%d，日常必须限 1 次/天", id, q.DailyLimit)
		}
		if q.Prev != "" {
			t.Fatalf("%s 是日常却带 prev=%q，日常之间不能串链", id, q.Prev)
		}
		if len(q.Steps) < 2 {
			t.Fatalf("%s 只有 %d 步", id, len(q.Steps))
		}
	}
}

func TestDailyQuestPlayableAndRepeatableNextDay(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, frames := captureSession(t, srv)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-frames:
			case <-done:
				return
			}
		}
	}()
	t.Cleanup(func() { close(done) })

	st := &PlayerState{UID: 41, Level: 60, JIngjie: 5}
	sess.actor = &PlayerActor{UID: 41, State: st}
	NormalizeQuest(st)
	// 选一条非任务池的日常（池任务的重复上限走活动面板，语义不同，另测）。
	id := ""
	for _, candidate := range dailyQuestIDs() {
		if q, ok := QuestByID(candidate); ok && !isDailyPoolQuest(q) {
			id = candidate
			break
		}
	}
	if id == "" {
		t.Skip("配置里没有非任务池的日常任务")
	}
	q, _ := QuestByID(id)

	srv.Quest().AcceptQuest(sess, id)
	if st.QuestSlot(id) == nil {
		t.Fatalf("日常接取失败: %s", id)
	}
	for i := range q.Steps {
		st.MarkQuestStepDone(id, int32(i))
		if q.Steps[i].Kind == "fight" && q.Steps[i].EnemyCount > 0 {
			st.AddQuestCount(id, id, q.Steps[i].EnemyCount)
		}
		if q.Steps[i].Kind == "collect" && q.Steps[i].Count > 0 {
			st.AddQuestCount(id, id+"__"+q.Steps[i].ItemID, q.Steps[i].Count)
		}
	}
	srv.Quest().FinishQuest(sess, id)
	if got := st.DailyDone[id]; got != 1 {
		t.Fatalf("日常完成应记 1 次，实得 %d", got)
	}
	if st.QuestSlot(id) != nil {
		t.Fatalf("日常交完应删槽: %s", id)
	}
	// 同日再接：应被每日上限挡住。
	srv.Quest().AcceptQuest(sess, id)
	if st.QuestSlot(id) != nil {
		t.Fatal("同日第二次不该再接上")
	}
	if !dailyLimitReachedAt(st, q, time.Now()) {
		t.Fatal("dailyLimitReached 应判定已达上限")
	}
	// 跨天：次数归零，能再接。
	tomorrow := time.Now().AddDate(0, 0, 1)
	NormalizeDailyQuests(st, tomorrow)
	if dailyLimitReachedAt(st, q, tomorrow) {
		t.Fatal("跨天后不该再判上限")
	}
	if !IsQuestUnlocked(st, id) {
		t.Fatalf("跨天后 %s 应重新解锁", id)
	}
}

func TestQuestMenuPrefersMainlineOverDaily(t *testing.T) {
	qs := []*QuestConfig{
		{ID: "fb_rxys_xqltM001", Kind: "daily", LevelReq: 1},
		{ID: "jq_newM018", Kind: "mainline", LevelReq: 5},
		{ID: "zj_testM001", Kind: "side", LevelReq: 1},
	}
	sortQuestByLevel(qs)
	want := []string{"jq_newM018", "zj_testM001", "fb_rxys_xqltM001"}
	for i, id := range want {
		if qs[i].ID != id {
			t.Fatalf("第 %d 位应为 %s，实得 %s（主线不能被日常挤出菜单）", i, id, qs[i].ID)
		}
	}
}

// TestDailyQuestKindCapBlocksExtraDailies 日常/活动共用每日 10 条预算（P3，2026-12-13）：
// 93 条日常 + 91 条活动全部 level_req=1、全部「每天 1 次」，不设总量上限时
// 一天能把 184 条全刷一遍，升级节奏会被日常打穿；做满 10 条后第 11 条必须接不到。
func TestDailyQuestKindCapBlocksExtraDailies(t *testing.T) {
	mustLoadRealQuestConfig(t)
	var daily *QuestConfig
	for _, id := range QuestIDs() {
		if q, ok := QuestByID(id); ok && q.Kind == "daily" && !isDailyPoolQuest(q) {
			daily = q
			break
		}
	}
	if daily == nil {
		t.Skip("配置里没有非任务池的日常任务")
	}
	now := time.Now()
	// 做满 dailyQuestKindCap 条：第 11 条判上限。
	st := &PlayerState{Level: 30, JIngjie: 1}
	for i := 0; i < dailyQuestKindCap; i++ {
		AddDailyQuestDoneAt(st, "cap_probe_"+itoaI32(int32(i)), now)
	}
	if !dailyLimitReachedAt(st, daily, now) {
		t.Fatalf("做满 %d 条日常后 %s 应判上限", dailyQuestKindCap, daily.ID)
	}
	// 差一条时仍可接。
	st2 := &PlayerState{Level: 30, JIngjie: 1}
	for i := 0; i < dailyQuestKindCap-1; i++ {
		AddDailyQuestDoneAt(st2, "cap_probe_"+itoaI32(int32(i)), now)
	}
	if dailyLimitReachedAt(st2, daily, now) {
		t.Fatalf("%d 条时 %s 不该判上限", dailyQuestKindCap-1, daily.ID)
	}
	// 跨天清零后重新可接。
	if dailyLimitReachedAt(st, daily, now.AddDate(0, 0, 1)) {
		t.Fatal("跨天后应重新可接")
	}
}

// TestDailyBonusExpIsOneTwentiethOfLevel 日常/活动补发经验 = 当前级升级需求的 5%。
func TestDailyBonusExpIsOneTwentiethOfLevel(t *testing.T) {
	for _, lv := range []uint32{1, 10, 37, 50} {
		st := &PlayerState{Level: lv}
		want := ExpNextForLevel(lv) / 20
		if got := dailyQuestBonusExp(st); got != want {
			t.Fatalf("lv=%d 日常补发=%d want %d", lv, got, want)
		}
	}
}
