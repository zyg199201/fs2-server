package fs2server

// quest_finish_flow_internal_test.go —— 主线交任务链路（2026-12-11 用户反馈
// “点击武王完成不了任务”）。锁定四个此前断裂的点：
//   1. 进行中的主线在同名 NPC 处只显示“完成”，不再被“接受”抢先；
//   2. “完成”判定跳过最后一步 talk_npc（交付动作本身）；
//   3. 488/489 分派到 QuestEngine（AcceptQuest/FinishQuest）；
//   4. 菜单注入后 331 回查使用本次快照。

import (
	"bytes"
	"testing"
	"time"
)

func questFinishReadyState() *PlayerState {
	st := newEscortTestState(1)
	st.JIngjie = 1
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{
		"jq_newM015__0": true, // 接任务（talk_npc 姬发）
		"jq_newM015__1": true, // 前往安阳城（travel）
	}
	st.CompletedQuests = map[string]bool{}
	st.ActiveQuestID = "jq_newM015"
	st.QuestStepIndex = 2 // 向武王汇报（最后一步 talk_npc，尚未 done）
	st.SceneID = 1002
	return st
}

func questFinishPayload(taskID string) []byte {
	p := le32t(489)
	p = append(p, le32t(uint32(len(taskID)))...)
	p = append(p, []byte(taskID)...)
	return append(p, le32t(0)...)
}

func questAcceptPayload(taskID string) []byte {
	p := le32t(488)
	p = append(p, le32t(uint32(len(taskID)))...)
	p = append(p, []byte(taskID)...)
	return append(p, le32t(0)...)
}

func menuHasOption(m NPCMenu, want string) bool {
	for _, o := range m.Options {
		if o.Text == want {
			return true
		}
	}
	return false
}

// 最后一步 talk_npc 未 done 也应允许交付（它是交付动作本身）。
func TestQuestReadyToFinishSkipsLastTalkStep(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questFinishReadyState()
	q, _ := QuestByID("jq_newM015")
	if !questReadyToFinish(st, q) {
		t.Fatal("前两步已完成时应允许交付")
	}
	st.QuestDoneFlags["jq_newM015__1"] = false
	if questReadyToFinish(st, q) {
		t.Fatal("travel 未完成时不应允许交付")
	}
}

// 进行中的主线在姬发处只给“完成”，不能出现“接受”。
func TestQuestEngineMenuShowsFinishNotAccept(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questFinishReadyState()
	q, _ := QuestByID("jq_newM015")
	n := NPC{NpcID: 301, Scene: 1002, Name: "姬发", Title: "武王"}
	m := questEngineNPCMenu(st, 301, n, q, true, true) // 姬发同时是接/交 NPC
	if !menuHasOption(m, "完成【[主线]除暴安良】") {
		t.Fatalf("菜单应有完成项，实得 %+v", m.Options)
	}
	for _, o := range m.Options {
		if o.Text == "接受【[主线]除暴安良】" {
			t.Fatal("进行中不应再显示接受项")
		}
	}
}

// 488/489 必须分派到 QuestEngine，否则面板点“完成”只走通用逻辑。
func TestHandleFinishMissionDispatchesQuestEngine(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questFinishReadyState()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.Quest().HandleFinishMission(sess, questFinishPayload("jq_newM015"))

	if !st.CompletedQuests["jq_newM015"] {
		t.Fatal("jq_newM015 应标记完成")
	}
	if st.ActiveQuestID != "jq_newM016" {
		t.Fatalf("交完后应自动接 jq_newM016，实得 %q", st.ActiveQuestID)
	}
}

func TestHandleAcceptMissionDispatchesQuestEngine(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(1)
	st.JIngjie = 1
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{}
	st.CompletedQuests = map[string]bool{"jq_newM015": true} // 前置已完成
	st.ActiveQuestID = ""
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.Quest().HandleAcceptMission(sess, questAcceptPayload("jq_newM016"))

	if st.ActiveQuestID != "jq_newM016" {
		t.Fatalf("接取后 ActiveQuestID = %q, want jq_newM016", st.ActiveQuestID)
	}
}

// 331 点击"完成【…】"应弹 474 面板（客户端面板按钮再发 489）。
func TestHandleMenuReturnQuestFinishShowsPanel(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questFinishReadyState()
	q, _ := QuestByID("jq_newM015")
	n := NPC{NpcID: 301, Scene: 1002, Name: "姬发", Title: "武王"}
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	sess.menuSnapshot = questEngineNPCMenu(st, 301, n, q, true, true)
	sess.menuSnapshotNPC = 301

	srv.NPC().HandleMenuReturn(sess, 301, 1) // 第 1 项 = 完成【主线】除暴安良

	frames := drainFrames(ch, 100*time.Millisecond)
	found := false
	for _, p := range frames {
		if payloadPID(p) == 474 && bytes.Contains(p, []byte("jq_newM015")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("点击完成应发 474 面板（task=jq_newM015），实收 %d 帧", len(frames))
	}
}

// TestFinishQuestDoesNotSendRewardPanel 回归：本服任务奖励一次性发放，没有
// 「任选其一」语义。交任务不再弹 477 选择奖励面板——该面板要求先点中一个物品
// 图标才放行完成按钮，纯经验/金钱任务没有可点图标，点「完成」只会被
// 「请选择一样奖励」卡住。
func TestFinishQuestDoesNotSendRewardPanel(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questFinishReadyState()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.Quest().FinishQuest(sess, "jq_newM015")

	for _, p := range drainFrames(ch, 100*time.Millisecond) {
		if payloadPID(p) == 477 {
			t.Fatal("交任务仍弹 477 选择奖励面板")
		}
	}
}
