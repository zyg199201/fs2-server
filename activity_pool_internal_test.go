package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// activity_pool_internal_test.go —— 活动任务池（第 1 批）：前缀映射、门派解析、
// 池上限走活动面板、满额只结算一次。

func TestPoolForQuestPrefixMatch(t *testing.T) {
	cases := []struct {
		id, pool string
	}{
		{"fb_sjrw_bhgM001", "shangjin"},
		{"cg_smllM001", "shimen"},
		{"hd_macall_chefuM001", "chuanwen"},
		{"cg_cbtM001", "wabao"},
		{"cg_mrsjM001", "daxia"},
	}
	for _, c := range cases {
		pool, ok := PoolForQuest(c.id)
		if !ok {
			t.Fatalf("%s 应命中任务池", c.id)
		}
		if pool.PoolID != c.pool {
			t.Fatalf("%s 命中池 %q，期望 %q", c.id, pool.PoolID, c.pool)
		}
	}
	if _, ok := PoolForQuest("fb_rxys_bhgM001"); ok {
		t.Fatal("[日行一善] 前缀 fb_rxys 不应命中赏金池")
	}
	if _, ok := PoolForQuest("jq_newM015"); ok {
		t.Fatal("主线前缀不应命中任务池")
	}
}

func TestPoolActivityIDSchoolResolution(t *testing.T) {
	pool, ok := PoolForQuest("cg_smllM001")
	if !ok || pool.PoolID != "shimen" {
		t.Fatalf("师门前缀应命中 shimen，ok=%v", ok)
	}
	for school, want := range map[int32]int32{1: 21, 2: 22, 3: 23, 4: 24, 5: 25, 6: 26} {
		st := &PlayerState{School: school}
		if got := PoolActivityID(st, pool); got != want {
			t.Fatalf("门派 %d 应映射活动 %d，实得 %d", school, want, got)
		}
	}
	// 门派 0（未选门派）回落到师门族最低下标 21。
	if got := PoolActivityID(&PlayerState{School: 0}, pool); got != 21 {
		t.Fatalf("门派 0 应回落 21，实得 %d", got)
	}
}

// TestShimenPoolCountsToActivityAndSettlesOnce 师门做满 20 次：面板 20/20、赏金 +15 只发一次，
// 第 21 次接取被拒。
func TestShimenPoolCountsToActivityAndSettlesOnce(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_smllM001", `{"id":"cg_smllM001","name":"[常规-师门]拜访友人","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姜子牙"}],"reward":{"exp":0}}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, frames := captureSession(t, srv)
	_ = drainFrames(frames, 20*time.Millisecond)
	st := &PlayerState{UID: 71, Level: 20, JIngjie: 3, School: 3}
	sess.actor = &PlayerActor{UID: 71, State: st}
	NormalizeQuest(st)
	NormalizeActivityDaily(st)

	// 门派 3 → 活动 23，acount=20、liliang=15。
	for i := 0; i < 20; i++ {
		srv.Quest().AcceptQuest(sess, "cg_smllM001")
		if st.QuestSlot("cg_smllM001") == nil {
			t.Fatalf("第 %d 次应能接师门任务", i+1)
		}
		srv.Quest().FinishQuest(sess, "cg_smllM001")
		if st.QuestSlot("cg_smllM001") != nil {
			t.Fatalf("第 %d 次交完应删槽", i+1)
		}
	}
	if got := ActivityDailyUsed(st, 23); got != 20 {
		t.Fatalf("师门面板应 20/20，实得 %d", got)
	}
	if st.LiliangToday != 15 {
		t.Fatalf("师门满额应 +15 赏金，实得 %d", st.LiliangToday)
	}
	// 第 21 次：活动剩余次数为 0，接取被拒。
	srv.Quest().AcceptQuest(sess, "cg_smllM001")
	if st.QuestSlot("cg_smllM001") != nil {
		t.Fatal("师门做满后第 21 次不应再接上")
	}
}

// TestShangjinPoolCountsOnce 赏金任务做 1 次：面板 1/1、赏金 +30。
func TestShangjinPoolCountsOnce(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "fb_sjrw_bhgM001", `{"id":"fb_sjrw_bhgM001","name":"[赏金任务]安抚小颜","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":0}}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, frames := captureSession(t, srv)
	_ = drainFrames(frames, 20*time.Millisecond)
	st := &PlayerState{UID: 72, Level: 40, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 72, State: st}
	NormalizeQuest(st)
	NormalizeActivityDaily(st)

	srv.Quest().AcceptQuest(sess, "fb_sjrw_bhgM001")
	srv.Quest().FinishQuest(sess, "fb_sjrw_bhgM001")
	if got := ActivityDailyUsed(st, 20); got != 1 {
		t.Fatalf("赏金面板应 1/1，实得 %d", got)
	}
	if st.LiliangToday != 30 {
		t.Fatalf("赏金满额应 +30，实得 %d", st.LiliangToday)
	}
	// 第二次：acount=1 已满，接取被拒。
	srv.Quest().AcceptQuest(sess, "fb_sjrw_bhgM001")
	if st.QuestSlot("fb_sjrw_bhgM001") != nil {
		t.Fatal("赏金做满后不应再接上")
	}
}

// TestPoolQuestSkipsDailyBonusExp 池任务不发等级缩放经验（真实奖励是赏金）。
func TestPoolQuestSkipsDailyBonusExp(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_cbtM001", `{"id":"cg_cbtM001","name":"[常规]四方寻宝","kind":"daily","daily_limit":1,"level_req":1,"jingjie_req":1,"steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"西岐告示牌"},{"kind":"talk_npc","npc_scene":1002,"npc_name":"司礼"}],"reward":{"exp":0}}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, frames := captureSession(t, srv)
	_ = drainFrames(frames, 20*time.Millisecond)
	st := &PlayerState{UID: 73, Level: 30, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 73, State: st}
	NormalizeQuest(st)
	NormalizeActivityDaily(st)

	before := st.Exp
	srv.Quest().AcceptQuest(sess, "cg_cbtM001")
	srv.Quest().FinishQuest(sess, "cg_cbtM001")
	if st.Exp != before {
		t.Fatalf("池任务不应补发经验：exp %d -> %d", before, st.Exp)
	}
	if got := ActivityDailyUsed(st, 44); got != 1 {
		t.Fatalf("寻宝面板应 +1，实得 %d", got)
	}
}
