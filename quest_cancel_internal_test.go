package fs2server

import (
	"fs2server/internal/config"
	"strings"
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
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 7, Level: 20}
	sess.actor = &PlayerActor{UID: 7, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM002", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("cg_testM002"))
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
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 8, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 8, State: st}
	NormalizeQuest(st)
	srv.Quest().AcceptQuest(sess, "jq_newM015")

	srv.Quest().HandleCancelMission(sess, cancelPayload("jq_newM015"))
	if st.QuestSlot("jq_newM015") == nil {
		t.Fatal("主线不可放弃")
	}
}

// 同场景目标：回 494 位置（客户端据此自动走位）。
func TestTransToMissionNPCInSameScene(t *testing.T) {
	setupQuestTest(t)
	registerTestQuest(t, "cg_testM003", `{"id":"cg_testM003","name":"测试寻路","steps":[{"kind":"travel","scene":1002,"x":40,"y":50}]}`)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 9, Level: 20, SceneState: SceneState{SceneID: 1002, PosX: 10, PosY: 10}}
	sess.actor = &PlayerActor{UID: 9, State: st}
	NormalizeQuest(st)
	st.EnsureQuestSlot("cg_testM003", 1)
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleTransToMissionNPC(sess, transPayload("cg_testM003", ""))
	frames := drainFrames(ch, 50*time.Millisecond)

	if !hasPID(frames, 494) {
		t.Fatal("同场景应回 494 位置")
	}
}

// hasTip 判断帧流里是否有一条 327 对白包含指定文案。
func hasTip(frames [][]byte, text string) bool {
	for _, f := range frames {
		if payloadPID(f) == 327 && strings.Contains(string(f), text) {
			return true
		}
	}
	return false
}

// 斩妖：放弃清 QuestID/ZhanmoKills/ZhanmoNeed + 469 + 41 移除斩妖怪，不动每日次数。
func TestCancelZhanmoQuestClearsState(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 11, Level: 20, QuestState: QuestState{QuestID: zhanmoTask, ZhanmoKills: 2, ZhanmoNeed: zhanmoNeed}}
	sess.actor = &PlayerActor{UID: 11, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload(zhanmoTask))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestID != "" || st.ZhanmoKills != 0 || st.ZhanmoNeed != 0 {
		t.Fatalf("放弃斩妖后状态未清: QuestID=%q kills=%d need=%d", st.QuestID, st.ZhanmoKills, st.ZhanmoNeed)
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
	if !hasPID(frames, 41) {
		t.Fatal("应下发 41 移除斩妖怪实体")
	}
	if used := ActivityDailyUsed(st, ActivityZhanYaoFinish); used != 0 {
		t.Fatalf("放弃不应计次: used=%d", used)
	}
}

// 护送（每日/星灵同一套）：清字段 + 469 + 41 移除跟随实体，不动 EscortDone。
func TestCancelEscortQuestClearsStateKeepsDone(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 12, Level: 20, SceneState: SceneState{SceneID: 1001}, EscortState: EscortState{
		EscortTaskID: "cg_hsziM001", EscortKind: 1, EscortEndScene: 1002,
		EscortInDest: true, EscortArrived: true, EscortDone: 1,
	}}
	sess.actor = &PlayerActor{UID: 12, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("cg_hsziM001"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.EscortTaskID != "" || st.EscortKind != 0 || st.EscortEndScene != 0 || st.EscortInDest || st.EscortArrived {
		t.Fatalf("放弃护送后状态未清: task=%q kind=%d end=%d inDest=%v arrived=%v",
			st.EscortTaskID, st.EscortKind, st.EscortEndScene, st.EscortInDest, st.EscortArrived)
	}
	if st.EscortDone != 1 {
		t.Fatalf("放弃不应改每日次数: done=%d want 1", st.EscortDone)
	}
	if !hasPID(frames, 469) || !hasPID(frames, 41) {
		t.Fatal("护送放弃应下发 469 + 41")
	}
}

// 万兽鼎：清 WanshouQuestID/WanshouKills + 469。
func TestCancelWanshouQuestClearsState(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 13, Level: 50, QuestState: QuestState{WanshouQuestID: "cg_wszdM002", WanshouKills: 3}}
	sess.actor = &PlayerActor{UID: 13, State: st}
	NormalizeQuest(st)
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("cg_wszdM002"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.WanshouQuestID != "" || st.WanshouKills != 0 {
		t.Fatalf("放弃万兽鼎后状态未清: id=%q kills=%d", st.WanshouQuestID, st.WanshouKills)
	}
	if !hasPID(frames, 469) {
		t.Fatal("应下发 469 移除入栏")
	}
}

// 未知任务 id 仍走原兜底提示。
func TestCancelUnknownQuestTip(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 14}
	sess.actor = &PlayerActor{UID: 14, State: st}
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("cg_nopeM001"))
	frames := drainFrames(ch, 50*time.Millisecond)
	if !hasTip(frames, "你没有这个任务。") {
		t.Fatal("未知任务应提示「你没有这个任务。」")
	}
}

// 序章任务拒绝放弃并给出准确提示，状态不变。
func TestCancelNewbieQuestRejected(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 15, QuestState: QuestState{NewbieStage: 9, NewbieStep: 1}}
	sess.actor = &PlayerActor{UID: 15, State: st}
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("newbie_jqM009"))
	frames := drainFrames(ch, 50*time.Millisecond)
	if st.NewbieStage != 9 || st.NewbieStep != 1 {
		t.Fatalf("序章状态不应变: stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if !hasTip(frames, "序章任务不能放弃。") {
		t.Fatal("应提示「序章任务不能放弃。」")
	}
}

// 杀劫：在副本里放弃 → 调 ShajieAbandon 钩子；483 自己不重复清状态/发 469。
func TestCancelShajieQuestCallsAbandonHook(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 16, QuestState: QuestState{QuestID: "sj_bdqsM001"}, ShajieState: ShajieState{ShajieCopyName: "冰冻岐山"}}
	sess.actor = &PlayerActor{UID: 16, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 1 {
		t.Fatalf("ShajieAbandon 调用次数=%d want 1", called)
	}
	if st.QuestID != "sj_bdqsM001" {
		t.Fatal("483 分支不应自行清 QuestID（由退本链路 ClearActive/QuestFinish 负责）")
	}
	if frames := drainFrames(ch, 50*time.Millisecond); hasPID(frames, 469) {
		t.Fatal("483 分支不应重复下发 469")
	}
}

// 杀劫：钩子拒绝（无权威 ExitPos / 已在退本中）→ 提示，状态不变。
func TestCancelShajieQuestHookFailsKeepsState(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 17, QuestState: QuestState{QuestID: "sj_bdqsM001"}, ShajieState: ShajieState{ShajieCopyName: "冰冻岐山"}}
	sess.actor = &PlayerActor{UID: 17, State: st}
	srv.ShajieAbandon = func(uid uint32) bool { return false }
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if st.QuestID != "sj_bdqsM001" || st.ShajieCopyName != "冰冻岐山" {
		t.Fatalf("钩子拒绝后状态不应变: %+v", st)
	}
	if frames := drainFrames(ch, 50*time.Millisecond); !hasTip(frames, "当前无法退出副本，请稍后再试。") {
		t.Fatal("应提示「当前无法退出副本，请稍后再试。」")
	}
}

// 杀劫脏档：任务在但人已不在副本（ShajieCopyName 空）→ 直接清 QuestID + 469，不调钩子。
func TestCancelShajieQuestStaleClearsWithoutHook(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 18, QuestState: QuestState{QuestID: "sj_bdqsM001"}}
	sess.actor = &PlayerActor{UID: 18, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 0 || st.QuestID != "" {
		t.Fatalf("脏档不应调钩子且应清 QuestID: called=%d QuestID=%q", called, st.QuestID)
	}
	if frames := drainFrames(ch, 50*time.Millisecond); !hasPID(frames, 469) {
		t.Fatal("脏档应下发 469")
	}
}

// 连点两次：第一次钩子清掉 QuestID，第二次只提示「你没有这个任务。」且不再调钩子。
func TestCancelShajieQuestTwiceIsIdempotent(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 19, QuestState: QuestState{QuestID: "sj_bdqsM001"}, ShajieState: ShajieState{ShajieCopyName: "冰冻岐山"}}
	sess.actor = &PlayerActor{UID: 19, State: st}
	called := 0
	srv.ShajieAbandon = func(uid uint32) bool { called++; st.QuestID = ""; return true }
	drainFrames(ch, 20*time.Millisecond)

	srv.Quest().HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	srv.Quest().HandleCancelMission(sess, cancelPayload("sj_bdqsM001"))
	if called != 1 {
		t.Fatalf("连点两次只应调用一次钩子, got %d", called)
	}
	frames := drainFrames(ch, 50*time.Millisecond)
	if !hasTip(frames, "你没有这个任务。") {
		t.Fatal("第二次应提示「你没有这个任务。」")
	}
}
