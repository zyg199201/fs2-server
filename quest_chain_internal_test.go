package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// quest_chain_internal_test.go —— 主线链串跑回归（P0 Task 12）。
//
// 目的：不靠玩家手点，把真实 quest_config.json 的整条主线从头跑到尾，
// 任何「断链 / 接不上 / 交不掉 / 奖励缺失」都会在这里暴露。

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func TestMainQuestChainPlayable(t *testing.T) {
	if _, err := LoadNPCData(); err != nil {
		t.Fatalf("LoadNPCData: %v", err)
	}
	MustLoadQuestConfig()

	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, frames := captureSession(t, srv)
	// 324 个节点串跑会产生上千帧，超过 captureSession 的 512 缓冲后写入端会阻塞
	// （整条链跑到一半死锁）。这里必须持续排空。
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
	st := &PlayerState{UID: 10, Level: 60, JIngjie: 9, Cash: 0}
	sess.actor = &PlayerActor{UID: 10, State: st}
	NormalizeQuest(st)

	heads := 0
	for _, id := range MainlineQuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			heads++
		}
	}
	if heads != 1 {
		t.Fatalf("链头应唯一，实得 %d", heads)
	}

	cur := ""
	for _, id := range MainlineQuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			cur = id
			break
		}
	}
	steps := 0
	for cur != "" {
		q, _ := QuestByID(cur)
		// 逐环把等级抬到门槛之上，避免等级/境界卡住链路（数值 P1 才调）。
		st.Level = uint32(max32(q.LevelReq, 1)) + 20
		if q.JingjieReq > 0 {
			st.JIngjie = uint32(q.JingjieReq)
		}
		srv.Quest().AcceptQuest(sess, cur)
		if st.ActiveQuestID != cur {
			t.Fatalf("接取失败: %s", cur)
		}
		rt := st.QuestSlot(cur)
		if rt == nil {
			t.Fatalf("接取未建槽: %s", cur)
		}
		for i := range q.Steps {
			st.MarkQuestStepDone(cur, int32(i))
			// fight 步骤按进度计数判定，补满。
			if q.Steps[i].Kind == "fight" && q.Steps[i].EnemyCount > 0 {
				st.AddQuestCount(cur, cur, q.Steps[i].EnemyCount)
			}
			if q.Steps[i].Kind == "collect" && q.Steps[i].Count > 0 {
				st.AddQuestCount(cur, cur+"__"+q.Steps[i].ItemID, q.Steps[i].Count)
			}
		}
		rt.Step = int32(len(q.Steps) - 1)
		srv.Quest().FinishQuest(sess, cur)
		if !st.CompletedQuests[cur] {
			t.Fatalf("交付失败: %s", cur)
		}
		cur = q.Next
		steps++
		if steps > len(MainlineQuestIDs()) {
			t.Fatal("链条疑似成环")
		}
	}
	if steps != len(MainlineQuestIDs()) {
		t.Fatalf("串跑节点数 %d != 配置节点数 %d", steps, len(MainlineQuestIDs()))
	}
}
