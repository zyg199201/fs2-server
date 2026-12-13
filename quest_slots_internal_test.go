package fs2server

import (
	"testing"
	"time"
)

// quest_slots_internal_test.go —— 接取/交付写任务槽（P0 Task 3/4）。

// hasPID 判断一段时间内收到的帧里有没有指定 pid。
func hasPID(frames [][]byte, pid uint32) bool {
	for _, b := range frames {
		if payloadPID(b) == pid {
			return true
		}
	}
	return false
}

// 接任务必须写槽：槽存在、主线镜像同步、首步 talk_npc 自动完成并推进。
func TestAcceptQuestWritesSlot(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 1, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 1, State: st}
	NormalizeQuest(st)

	srv.AcceptQuest(sess, "jq_newM015")

	rt := st.QuestSlot("jq_newM015")
	if rt == nil {
		t.Fatal("接取后应有槽")
	}
	if st.ActiveQuestID != "jq_newM015" || st.QuestStepIndex != 1 {
		t.Fatalf("镜像不一致: active=%q step=%d", st.ActiveQuestID, st.QuestStepIndex)
	}
	if !rt.Done[0] || rt.Step != 1 {
		t.Fatalf("talk_npc 首步应自动完成并推进: %+v", rt)
	}
	if !hasPID(drainFrames(ch, 50*time.Millisecond), 467) {
		t.Fatal("应下发 467 入栏")
	}
}
