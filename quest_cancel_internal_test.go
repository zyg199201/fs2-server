package fs2server

import (
	"testing"
	"time"
)

// quest_cancel_internal_test.go —— 483 放弃任务 / 487 面板寻路（P0 Task 9/10）。

// cancelPayload 构造 483 包：u32 pid + str task_id。
func cancelPayload(id string) []byte {
	p := le32t(483)
	p = append(p, le32t(uint32(len(id)))...)
	return append(p, []byte(id)...)
}

// transPayload 构造 487 包：u32 pid + str task_id + str npc_name。
func transPayload(id, npc string) []byte {
	p := le32t(487)
	p = append(p, le32t(uint32(len(id)))...)
	p = append(p, []byte(id)...)
	p = append(p, le32t(uint32(len(npc)))...)
	return append(p, []byte(npc)...)
}

// 支线可放弃：删槽 + 469 移除入栏。
func TestCancelSideQuestRemovesSlot(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_testM002", `{"id":"cg_testM002","name":"测试支线","cancelable":true,"steps":[{"kind":"travel","scene":1002,"x":10,"y":10}]}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 7, Level: 20}
	sess.actor = &PlayerActor{UID: 7, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM002", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleCancelMission(sess, cancelPayload("cg_testM002"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestSlot("cg_testM002") != nil {
		t.Fatal("放弃后槽应删除")
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
}

// 主线不可放弃（否则玩家会卡在链外）。
func TestCancelMainQuestRejected(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 8, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 8, State: st}
	NormalizeQuest(st)
	srv.AcceptQuest(sess, "jq_newM015")

	srv.HandleCancelMission(sess, cancelPayload("jq_newM015"))
	if st.QuestSlot("jq_newM015") == nil {
		t.Fatal("主线不可放弃")
	}
}

// 同场景目标：回 494 位置（客户端据此自动走位）。
func TestTransToMissionNPCInSameScene(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_testM003", `{"id":"cg_testM003","name":"测试寻路","steps":[{"kind":"travel","scene":1002,"x":40,"y":50}]}`)
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 9, Level: 20, SceneID: 1002, PosX: 10, PosY: 10}
	sess.actor = &PlayerActor{UID: 9, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM003", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.HandleTransToMissionNPC(sess, transPayload("cg_testM003", ""))
	frames := drainFrames(ch, 50*time.Millisecond)

	if !hasPID(frames, 494) {
		t.Fatal("同场景应回 494 位置")
	}
}
