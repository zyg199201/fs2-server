package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// quest_event_internal_test.go —— 活动任务（节日/周末/公测庆典）窗口与接交（P2-3）。

func eventQuestIDs() []string {
	out := []string{}
	for _, id := range QuestIDs() {
		if q, ok := QuestByID(id); ok && q.Kind == "event" {
			out = append(out, id)
		}
	}
	return out
}

func TestEventQuestsLoaded(t *testing.T) {
	mustLoadRealQuestConfig(t)
	ids := eventQuestIDs()
	if len(ids) < 80 {
		t.Fatalf("活动任务只有 %d 条，event.json 可能没加载", len(ids))
	}
	weekend, rotate := 0, 0
	for _, id := range ids {
		q, _ := QuestByID(id)
		if len(q.Steps) < 2 {
			t.Fatalf("%s 只有 %d 步", id, len(q.Steps))
		}
		if q.Prev != "" {
			t.Fatalf("%s 是活动却带 prev=%q，活动之间不能串链", id, q.Prev)
		}
		switch q.EventKind {
		case "weekend":
			weekend++
		case "rotate":
			rotate++
			if q.EventCycle <= 0 {
				t.Fatalf("%s 是轮换活动但没有 event_cycle", id)
			}
			if q.EventSlot < 0 || q.EventSlot >= q.EventCycle {
				t.Fatalf("%s slot=%d 越界（cycle=%d）", id, q.EventSlot, q.EventCycle)
			}
		default:
			t.Fatalf("%s 缺 event_kind", id)
		}
	}
	if weekend == 0 || rotate == 0 {
		t.Fatalf("周末/轮换两类都要有，实得 weekend=%d rotate=%d", weekend, rotate)
	}
}

func TestWeekendEventWindow(t *testing.T) {
	q := &QuestConfig{ID: "hd_test", Kind: "event", EventKind: "weekend"}
	sat := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local) // 周六
	wed := time.Date(2026, 12, 16, 12, 0, 0, 0, time.Local) // 周三
	if !questEventOpenAt(q, sat) {
		t.Fatal("周六应开放")
	}
	if questEventOpenAt(q, wed) {
		t.Fatal("周三不该开放")
	}
}

func TestRotateEventWindow(t *testing.T) {
	q := &QuestConfig{ID: "hd_rot", Kind: "event", EventKind: "rotate", EventSlot: 2, EventCycle: 10}
	now := time.Now()
	opened, closed := 0, 0
	for i := 0; i < 30; i++ {
		d := now.AddDate(0, 0, 7*i)
		if questEventOpenAt(q, d) {
			opened++
			if _, week := d.ISOWeek(); int32(week)%10 != 2 {
				t.Fatalf("第 %d 周不该开放", week)
			}
		} else {
			closed++
		}
	}
	if opened == 0 || closed == 0 {
		t.Fatalf("30 周内应既开到也关到，实得 open=%d closed=%d", opened, closed)
	}
}

func TestEventQuestAcceptRespectsWindow(t *testing.T) {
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

	st := &PlayerState{UID: 51, Level: 60, JIngjie: 5}
	sess.actor = &PlayerActor{UID: 51, State: st}
	NormalizeQuest(st)

	var openID, closedID string
	for _, id := range eventQuestIDs() {
		q, _ := QuestByID(id)
		if questEventOpen(q) && openID == "" {
			openID = id
		}
		if !questEventOpen(q) && closedID == "" {
			closedID = id
		}
	}
	if closedID != "" {
		srv.Quest().AcceptQuest(sess, closedID)
		if st.QuestSlot(closedID) != nil {
			t.Fatalf("未开放的活动不该接下: %s", closedID)
		}
	}
	if openID == "" {
		t.Skip("当前没有开放中的活动，跳过接取验证")
	}
	srv.Quest().AcceptQuest(sess, openID)
	if st.QuestSlot(openID) == nil {
		t.Fatalf("开放中的活动应能接: %s", openID)
	}
	// 交掉：只记次数，不写永久完成（下个窗口还要能接）。
	q, _ := QuestByID(openID)
	for i := range q.Steps {
		st.MarkQuestStepDone(openID, int32(i))
		if q.Steps[i].Kind == "fight" && q.Steps[i].EnemyCount > 0 {
			st.AddQuestCount(openID, openID, q.Steps[i].EnemyCount)
		}
		if q.Steps[i].Kind == "collect" && q.Steps[i].Count > 0 {
			st.AddQuestCount(openID, openID+"__"+q.Steps[i].ItemID, q.Steps[i].Count)
		}
	}
	srv.Quest().FinishQuest(sess, openID)
	if st.QuestSlot(openID) != nil {
		t.Fatal("活动交完应删槽")
	}
	if st.CompletedQuests[openID] {
		t.Fatal("活动不能写永久完成，否则下个窗口接不到")
	}
	if st.DailyDone[openID] != 1 {
		t.Fatalf("活动完成应记 1 次，实得 %d", st.DailyDone[openID])
	}
}
