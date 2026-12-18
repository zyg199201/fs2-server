package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// quest_guide_internal_test.go —— 新手引导任务（【新手指引】）一次性可通（P2-4）。

func guideQuestIDs() []string {
	out := []string{}
	for _, id := range QuestIDs() {
		if q, ok := QuestByID(id); ok && q.Kind == "guide" {
			out = append(out, id)
		}
	}
	return out
}

func TestGuideQuestsLoaded(t *testing.T) {
	mustLoadRealQuestConfig(t)
	ids := guideQuestIDs()
	if len(ids) < 35 {
		t.Fatalf("新手引导只有 %d 条，side.json 引导部分可能没加载", len(ids))
	}
	for _, id := range ids {
		q, _ := QuestByID(id)
		if q.Prev != "" {
			t.Fatalf("%s 是引导却带 prev=%q，引导之间不能串链", id, q.Prev)
		}
		if len(q.Steps) < 2 {
			t.Fatalf("%s 只有 %d 步", id, len(q.Steps))
		}
		if q.DailyLimit != 0 {
			t.Fatalf("%s 是一次性引导，不该有每日上限", id)
		}
		if !q.ClientKnown {
			t.Fatalf("%s 客户端表里有，必须 client_known", id)
		}
	}
}

func TestGuideQuestCompletesOnce(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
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

	st := &PlayerState{UID: 61, Level: 5, JIngjie: 1}
	sess.actor = &PlayerActor{UID: 61, State: st}
	NormalizeQuest(st)

	id := guideQuestIDs()[0]
	q, _ := QuestByID(id)
	srv.Quest().AcceptQuest(sess, id)
	if st.QuestSlot(id) == nil {
		t.Fatalf("引导任务接取失败: %s", id)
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
	if !st.CompletedQuests[id] {
		t.Fatal("引导任务交完应写永久完成")
	}
	if st.QuestSlot(id) != nil {
		t.Fatal("引导任务交完应删槽")
	}
	// 已永久完成 → 不能再接。
	srv.Quest().AcceptQuest(sess, id)
	if st.QuestSlot(id) != nil {
		t.Fatal("一次性引导不该能接第二次")
	}
}
