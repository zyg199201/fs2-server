package fs2server

// quest_travel_internal_test.go —— 主线 travel 步骤到达判定（2026-12-11 用户
// “走到安阳城以后任务也没完成”）。根因是 QuestOnMove/QuestOnSceneEnter 只定义
// 未挂载；本文件锁定挂载后的行为：到达坐标/场景推进 step 并刷新 482。

import (
	"bytes"
	"testing"
	"time"
)

func questTravelState() *PlayerState {
	st := newEscortTestState(10)
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{}
	st.CompletedQuests = map[string]bool{}
	st.ActiveQuestID = "jq_newM015" // [主线]除暴安良
	st.QuestStepIndex = 1           // step1 = travel 前往安阳城 (1001,180,90)
	st.SceneID = 1001
	st.PosX, st.PosY = 180, 90
	return st
}

// 走到安阳城坐标 → travel step 完成、推进到 step2，并重发 482 带 LookNpc 链接。
func TestQuestOnMoveAdvancesTravelStep(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questTravelState()
	sess, ch := newEscortSession(t, st)

	sess.s.Quest().QuestOnMove(sess, st)

	if st.QuestStepIndex != 2 {
		t.Fatalf("到达坐标后 step = %d, want 2", st.QuestStepIndex)
	}
	if !st.QuestDoneFlags["jq_newM015__1"] {
		t.Fatal("travel step1 应标记 done")
	}
	found := false
	for _, b := range drainFrames(ch, 100*time.Millisecond) {
		if payloadPID(b) == 482 && bytes.Contains(b, []byte("LookNpc")) {
			found = true
		}
	}
	if !found {
		t.Fatal("step 推进后应重发 482 且下一步（向武王汇报）带 LookNpc 链接")
	}
}

// 进入目标场景 → travel step 完成（坐标还没走到也判定，避免玩家卡在城里）。
func TestQuestOnSceneEnterAdvancesTravel(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questTravelState()
	st.PosX, st.PosY = 0, 0 // 未到坐标，只切了场景
	sess, _ := newEscortSession(t, st)

	sess.s.Quest().QuestOnSceneEnter(sess, st)

	if st.QuestStepIndex != 2 {
		t.Fatalf("进入目标场景后 step = %d, want 2", st.QuestStepIndex)
	}
}

// 坐标离目标太远（>10 格）不推进，防止路过判定。
func TestQuestOnMoveIgnoresFarCoord(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := questTravelState()
	st.PosX, st.PosY = 500, 500
	sess, _ := newEscortSession(t, st)

	sess.s.Quest().QuestOnMove(sess, st)

	if st.QuestStepIndex != 1 {
		t.Fatalf("远坐标不应推进，step = %d, want 1", st.QuestStepIndex)
	}
}

// 1 级角色也应能连续接完 M015→M016→M017（测试服口径，2026-12-11 存档 Level=1）。
func TestMainQuestChainUnlockedForLowLevel(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(1)
	st.JIngjie = 1
	st.CompletedQuests = map[string]bool{}
	// 主线链头不再固定是 jq_newM015（P1 把 324 节点连成一条链），
	// 按真实链头往后走两环，验证「低等级能起链、环环相接」。
	head := ""
	for _, id := range QuestIDs() {
		q, _ := QuestByID(id)
		// 只认主线链头：支线/日常/活动也有 prev=="" 的条目，且活动还受开放
		// 窗口限制（按字典序取第一个会取到 hd_up_*，换个周就误报）。
		if q == nil || q.Prev != "" || q.Kind != "mainline" {
			continue
		}
		head = id
		break
	}
	if head == "" {
		t.Fatal("找不到主线链头")
	}
	prev := ""
	cur := head
	for i := 0; i < 3; i++ {
		if prev != "" {
			st.CompletedQuests[prev] = true
		}
		if !IsQuestUnlocked(st, cur) {
			t.Fatalf("1 级角色应可解锁 %s（prev=%q）", cur, prev)
		}
		q, _ := QuestByID(cur)
		if q == nil || q.Next == "" {
			break
		}
		prev = cur
		cur = q.Next
	}
}

// 主线 fight 步骤：多场战斗按 EnemyCount 累计，未达标不推进、达标后推进。
func TestQuestFightStepProgress(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(15)
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{"jq_newM028__0": true}
	st.CompletedQuests = map[string]bool{"jq_newM027": true}
	st.ActiveQuestID = "jq_newM028"
	st.QuestStepIndex = 1 // fight: 作乱小妖×3
	sess, _ := newEscortSession(t, st)

	sess.s.Quest().QuestOnFightWin(sess, st, true)
	if st.QuestProgress["jq_newM028"] != 1 || st.QuestStepIndex != 1 {
		t.Fatalf("第 1 场后 progress=%d step=%d，want 1/1", st.QuestProgress["jq_newM028"], st.QuestStepIndex)
	}
	sess.s.Quest().QuestOnFightWin(sess, st, true)
	sess.s.Quest().QuestOnFightWin(sess, st, true)
	if st.QuestStepIndex != 2 {
		t.Fatalf("3 场全胜后应推进到 step2，实得 %d", st.QuestStepIndex)
	}
	if !st.QuestDoneFlags["jq_newM028__1"] {
		t.Fatal("fight step1 应标记 done")
	}
}

// 战斗失败不推进进度。
func TestQuestFightStepLoseIgnored(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(15)
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{"jq_newM028__0": true}
	st.CompletedQuests = map[string]bool{}
	st.ActiveQuestID = "jq_newM028"
	st.QuestStepIndex = 1
	sess, _ := newEscortSession(t, st)
	sess.s.Quest().QuestOnFightWin(sess, st, false)
	if st.QuestProgress["jq_newM028"] != 0 || st.QuestStepIndex != 1 {
		t.Fatalf("失败不应推进：progress=%d step=%d", st.QuestProgress["jq_newM028"], st.QuestStepIndex)
	}
}

// 主线对话/战斗步骤的 482 行都应带 LookNpc 链接（点击可寻路）。
func TestQuestTrackLinksForRealPlaySteps(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	cases := []struct {
		quest string
		step  int32
	}{
		{"jq_newM027", 1}, // talk 姬发
		{"jq_newM028", 1}, // fight 小妖（带坐标）
	}
	for _, c := range cases {
		st := newEscortTestState(15)
		st.QuestProgress = map[string]int32{}
		st.QuestDoneFlags = map[string]bool{}
		st.CompletedQuests = map[string]bool{}
		st.ActiveQuestID = c.quest
		st.QuestStepIndex = c.step
		st.SceneID = 1002
		sess, ch := newEscortSession(t, st)
		sess.s.Quest().refreshQuestTrack(sess, st)
		found := false
		for _, b := range drainFrames(ch, 150*time.Millisecond) {
			if payloadPID(b) == 482 && bytes.Contains(b, []byte("#c(LookNpc,")) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s step%d 的 482 应带 LookNpc 链接", c.quest, c.step)
		}
	}
}

// 登录恢复主线（restoreMainQuest）的 482 必须带 LookNpc 链接。
func TestRestoreMainQuestSendsLink(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(15)
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{}
	st.CompletedQuests = map[string]bool{"jq_newM027": true}
	st.ActiveQuestID = "jq_newM028"
	st.QuestStepIndex = 0 // talk 姬发：领受降妖之命
	st.SceneID = 1002
	sess, ch := newEscortSession(t, st)

	sess.s.Quest().restoreMainQuest(sess, st)

	found := false
	for _, b := range drainFrames(ch, 150*time.Millisecond) {
		if payloadPID(b) == 482 && bytes.Contains(b, []byte("#c(LookNpc,")) {
			found = true
			t.Logf("482 payload: %q", string(b))
		}
	}
	if !found {
		t.Fatal("restoreMainQuest 的 482 应带 LookNpc 链接")
	}
}

// 配置从单步改成多步后，存档停在已完成的 step：NormalizeQuest 应自动跳过。
func TestNormalizeQuestSkipsDoneSteps(t *testing.T) {
	if err := LoadQuestConfig(); err != nil {
		t.Fatalf("加载 quest_config 失败: %v", err)
	}
	st := newEscortTestState(15)
	st.QuestProgress = map[string]int32{}
	st.QuestDoneFlags = map[string]bool{"jq_newM028__0": true}
	st.CompletedQuests = map[string]bool{"jq_newM027": true}
	st.ActiveQuestID = "jq_newM028"
	st.QuestStepIndex = 0
	NormalizeQuest(st)
	if st.QuestStepIndex != 1 {
		t.Fatalf("应跳过已完成的 step0，实得 StepIndex=%d", st.QuestStepIndex)
	}
	// 已完成到最后一步时不再往后跳（交给交任务流程）。
	st.QuestStepIndex = int32(2)
	st.QuestDoneFlags["jq_newM028__2"] = true
	NormalizeQuest(st)
	if st.QuestStepIndex != 2 {
		t.Fatalf("最后一步已完成不应继续推进，实得 %d", st.QuestStepIndex)
	}
}
