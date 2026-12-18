package fs2server

// quest_chain_continuity_internal_test.go —— 主线「交完这一环不会断链」的兜底：
//   - 下一环因等级/境界门槛还没到时，交任务要明确告诉玩家差什么（不能静默清空任务栏）；
//   - 升级跨过门槛后自动把主线下一环接回来，不让玩家升完级还在空等。

import (
	"bytes"
	"fs2server/internal/config"
	"testing"
	"time"
)

func setupGateTestConfig(t *testing.T) {
	t.Helper()
	resetQuestConfigForTest()
	t.Cleanup(resetQuestConfigForTest)
	questFile = &questConfigFile{Quests: []QuestConfig{}, byID: map[string]*QuestConfig{}}
	registerTestQuest(t, "q_gate_a", `{"id":"q_gate_a","kind":"mainline","name":"[主线]甲","level_req":1,"jingjie_req":1,"prev":"","next":"q_gate_b","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"},{"kind":"travel","scene":1002,"x":10,"y":10},{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
	registerTestQuest(t, "q_gate_b", `{"id":"q_gate_b","kind":"mainline","name":"[主线]乙","level_req":30,"jingjie_req":1,"prev":"q_gate_a","next":"","steps":[{"kind":"talk_npc","npc_scene":1002,"npc_name":"姬发"}],"reward":{"exp":1}}`)
}

// 下一环等级不够时交任务：不接下一环，但必须弹提示说明差什么。
func TestFinishQuestGuidesWhenNextGateLocked(t *testing.T) {
	setupGateTestConfig(t)
	st := &PlayerState{UID: 21, Level: 10, JIngjie: 1, QuestState: QuestState{NewbieStage: 18}}
	NormalizeQuest(st)
	st.SetMainQuest("q_gate_a", time.Now().Unix())
	st.MarkQuestStepDone("q_gate_a", 0)
	st.MarkQuestStepDone("q_gate_a", 1)
	st.SetQuestStep("q_gate_a", 2)

	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 21, State: st}

	srv.Quest().FinishQuest(sess, "q_gate_a")
	if st.ActiveQuestID != "" {
		t.Fatalf("30 级门槛未到不应接 q_gate_b，实得 %q", st.ActiveQuestID)
	}
	found := false
	for _, p := range drainFrames(ch, 100*time.Millisecond) {
		if payloadPID(p) == 327 && bytes.Contains(p, []byte("等级30级")) && bytes.Contains(p, []byte("[主线]乙")) {
			found = true
		}
	}
	if !found {
		t.Fatal("下一环门槛未到时，交任务应弹提示说明需要等级30级")
	}
}

// 升级跨过门槛后自动接回主线下一环（玩家不必重登或自己找 NPC）。
func TestLevelUpAutoAcceptsGatedNextMainline(t *testing.T) {
	setupGateTestConfig(t)
	st := &PlayerState{UID: 22, Level: 29, JIngjie: 1,
		QuestState: QuestState{NewbieStage: 18, CompletedQuests: map[string]bool{"q_gate_a": true}}}
	NormalizeQuest(st)

	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 22, State: st}

	GrantExp(sess, ExpNextForLevel(29))
	if st.Level != 30 {
		t.Fatalf("应升到 30 级，实得 %d", st.Level)
	}
	if st.ActiveQuestID != "q_gate_b" {
		t.Fatalf("升级跨过门槛后应自动接 q_gate_b，实得 %q", st.ActiveQuestID)
	}
}
