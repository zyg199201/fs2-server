package fs2server

import (
	"encoding/json"
	"fs2server/internal/config"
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
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 1, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 1, State: st}
	NormalizeQuest(st)

	srv.Quest().AcceptQuest(sess, "jq_newM015")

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

// 交任务：写完成记录 + 自动接下一环；重复交付不得再结算（幂等）。
func TestFinishQuestIsIdempotent(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 2, Level: 20, JIngjie: 3, Exp: 0}
	sess.actor = &PlayerActor{UID: 2, State: st}
	NormalizeQuest(st)

	srv.Quest().AcceptQuest(sess, "jq_newM015")
	rt := st.QuestSlot("jq_newM015")
	rt.Step = 2
	st.MarkQuestStepDone("jq_newM015", 1)
	st.MarkQuestStepDone("jq_newM015", 2)
	expBefore := st.Exp

	srv.Quest().FinishQuest(sess, "jq_newM015")
	expOnce := st.Exp
	if expOnce <= expBefore {
		t.Fatalf("应交任务发经验: %d -> %d", expBefore, expOnce)
	}
	if !st.CompletedQuests["jq_newM015"] {
		t.Fatal("应写 CompletedQuests")
	}
	if st.QuestLog["jq_newM015"] == 0 {
		t.Fatal("应写 QuestLog 完成时间")
	}
	if st.ActiveQuestID != "jq_newM017" {
		t.Fatalf("应自动接下一环，实得 %q", st.ActiveQuestID)
	}

	srv.Quest().FinishQuest(sess, "jq_newM015")
	if st.Exp != expOnce {
		t.Fatalf("重复交付不得再发奖励: %d -> %d", expOnce, st.Exp)
	}
}

// registerTestQuest 往全局任务表里插一条配置（测试用，直接操作包内变量）。
func registerTestQuest(t *testing.T, id, raw string) {
	t.Helper()
	var q QuestConfig
	if err := json.Unmarshal([]byte(raw), &q); err != nil {
		t.Fatalf("测试任务配置非法: %v", err)
	}
	if questFile == nil {
		questFile = &questConfigFile{byID: map[string]*QuestConfig{}}
	}
	if questFile.byID == nil {
		questFile.byID = map[string]*QuestConfig{}
	}
	questFile.byID[id] = &q
	// QuestIDs() 读的是 Quests 切片，只塞 byID 会让「按 id 遍历」的代码看不见
	// 测试任务（任务使者菜单就是这样漏掉的）。
	replaced := false
	for i := range questFile.Quests {
		if questFile.Quests[i].ID == id {
			questFile.Quests[i] = q
			questFile.byID[id] = &questFile.Quests[i]
			replaced = true
			break
		}
	}
	if !replaced {
		questFile.Quests = append(questFile.Quests, q)
		questFile.byID[id] = &questFile.Quests[len(questFile.Quests)-1]
	}
}

// 事件钩子要遍历所有槽：主线与支线同时推进，互不阻塞。
func TestHooksAdvanceAllSlots(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 3, Level: 20, JIngjie: 3}
	sess.actor = &PlayerActor{UID: 3, State: st}
	NormalizeQuest(st)

	// 主线（fight 第 1 步）+ 支线（同怪 fight 第 0 步）并行。
	srv.Quest().AcceptQuest(sess, "jq_newM015")
	side := NewQuestRuntime("cg_testM001", 1)
	side.Step = 0
	st.Quests["cg_testM001"] = side
	registerTestQuest(t, "cg_testM001", `{"id":"cg_testM001","name":"测试支线","steps":[{"kind":"fight","enemy_id":"shiguan","enemy_count":1}]}`)

	srv.Quest().QuestOnFightWin(sess, st, true)

	if !st.QuestStepIsDone("cg_testM001", 0) {
		t.Fatal("支线 fight 步应完成")
	}
	if st.QuestCount("jq_newM015", "jq_newM015") == 0 && !st.QuestStepIsDone("jq_newM015", 1) {
		t.Fatal("主线 fight 步也应推进")
	}
	if st.QuestStepOf("jq_newM015") != 1 && st.QuestStepOf("jq_newM015") != 2 {
		t.Fatalf("主线步号异常: %d", st.QuestStepOf("jq_newM015"))
	}
}

// acceptPayload 构造 488 接任务包：u32 pid + str task_id + i32 npcid。
func acceptPayload(id string) []byte {
	p := le32t(488)
	p = append(p, le32t(uint32(len(id)))...)
	p = append(p, []byte(id)...)
	return append(p, le32t(0)...)
}

// 未配置的任务不得"假接取"（旧行为只记 QuestID + 发假追踪，永远做不完也交不掉）。
func TestAcceptUnimplementedQuestIsRejected(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 4, Level: 20}
	sess.actor = &PlayerActor{UID: 4, State: st}

	srv.Quest().HandleAcceptMission(sess, acceptPayload("cg_ncjsM0045"))
	frames := drainFrames(ch, 50*time.Millisecond)

	if st.QuestID != "" {
		t.Fatalf("不得写入假任务 QuestID: %q", st.QuestID)
	}
	if st.QuestSlot("cg_ncjsM0045") != nil {
		t.Fatal("不得建槽")
	}
	if hasPID(frames, 467) {
		t.Fatal("不得下发 467")
	}
}

// client_known=true 的任务客户端本地表已有定义，不得再发 471（否则整表覆盖、奖励清 0）。
func TestRefreshTrackSkipsMissionInfoForKnownQuest(t *testing.T) {
	setupQuestTest(t) // 测试配置里 jq_newM015 默认 client_known=false
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 5, Level: 20, JIngjie: 3, SceneState: SceneState{SceneID: 1002, PosX: 10, PosY: 10}}
	sess.actor = &PlayerActor{UID: 5, State: st}
	NormalizeQuest(st)
	srv.Quest().AcceptQuest(sess, "jq_newM015")
	drainFrames(ch, 50*time.Millisecond)

	q, _ := QuestByID("jq_newM015")
	q.ClientKnown = true
	srv.Quest().refreshQuestTrack(sess, st)
	frames := drainFrames(ch, 50*time.Millisecond)

	if hasPID(frames, 471) {
		t.Fatal("client_known=true 时不得发 471")
	}
	if !hasPID(frames, 482) {
		t.Fatal("仍应发 482 追踪")
	}
}

// 任务奖励必须真到账：经验 + 金钱（旧实现跳过 money，玩家交完任务钱不涨）。
func TestQuestRewardGrantsCashAndExp(t *testing.T) {
	setupQuestTest(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, _ := captureSession(t, srv)
	st := &PlayerState{UID: 6, Level: 20, JIngjie: 3, Cash: 100, Exp: 0}
	sess.actor = &PlayerActor{UID: 6, State: st}

	q, _ := QuestByID("jq_newM015")
	srv.Quest().grantQuestReward(sess, q)

	if st.Cash != 100+uint64(q.Reward.Money) {
		t.Fatalf("金钱未到账: got %d want %d", st.Cash, 100+q.Reward.Money)
	}
	if st.Exp == 0 {
		t.Fatal("经验未到账")
	}
}
