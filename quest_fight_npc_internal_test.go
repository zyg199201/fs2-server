package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// quest_fight_npc_internal_test.go —— 主线战斗「暗雷改实体」的回归守卫。
//
// 2026-12-14 用户口径：接完任务不能自动进战斗，必须在场景里刷出怪物 NPC，
// 玩家走过去点「动手」才开打；打完一只再刷下一只。
// 这里用真实的 jq_newM028（[主线]降服小妖，enemy_count=3、scene=1002）验证。

func questFightSession(t *testing.T, srv *Server, uid uint32, scene int32) (*session, <-chan []byte, *PlayerState) {
	t.Helper()
	st := &PlayerState{UID: uid, Name: "战斗实体测试", Icon: 10001, Level: 10, SceneState: SceneState{SceneID: scene, PosX: 549, PosY: 195}}
	sess, ch, _ := reloginActorSession(t, srv, st)
	st.SetMainQuest("jq_newM028", time.Now().Unix())
	st.MarkQuestStepDone("jq_newM028", 0)
	st.SetQuestStep("jq_newM028", 1)
	return sess, ch, st
}

// drainPackets 丢弃 ch 里已到达的包（登录/静态 NPC 推送），避免干扰断言。
func drainPackets(ch <-chan []byte) {
	for {
		select {
		case <-ch:
		case <-time.After(120 * time.Millisecond):
			return
		}
	}
}

func TestQuestFightSpawnsClickableEntities(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	sess, ch, st := questFightSession(t, srv, 64001, 1002)
	q, ok := QuestByID("jq_newM028")
	if !ok {
		t.Fatal("缺 jq_newM028 配置")
	}
	step := q.Steps[1]
	if step.Kind != "fight" || step.Scene == 0 {
		t.Fatalf("jq_newM028 的第 2 步应为带落点的 fight: %+v", step)
	}
	drainPackets(ch)

	srv.Quest().questFightSpawn(sess, st)

	added, want := 0, int(step.EnemyCount)
	if want <= 0 {
		want = 1
	}
	deadline := time.After(2 * time.Second)
	for added < want {
		select {
		case p := <-ch:
			if payloadPID(p) == 16 { // add_npc
				added++
			}
		case <-deadline:
			t.Fatalf("只收到 %d 个 add_npc，期望 %d 个（怪物实体没刷出来）", added, want)
		}
	}
	if srv.IsInBattle(st.UID) {
		t.Fatal("刷实体时就自动开战了（仍是暗雷）")
	}
	if !questFightIsEntity(questFightEntityBase + 1) {
		t.Fatal("实体 id 段判定错误")
	}
	if _, ok := MenuForNPC(questFightEntityBase + 1); !ok {
		t.Fatal("实体没登记菜单，玩家点不出「动手」")
	}
}

func TestQuestFightMenuClickStartsBattle(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	sess, ch, st := questFightSession(t, srv, 64002, 1002)
	drainPackets(ch)
	srv.Quest().questFightSpawn(sess, st)
	drainPackets(ch)

	srv.NPC().HandleMenuReturn(sess, questFightEntityBase+1, 1) // 1-based：第 1 项「动手」
	if !srv.IsInBattle(st.UID) {
		t.Fatal("点实体的「动手」没有开战")
	}
}

func TestQuestFightSpawnSkipsOtherScene(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	sess, ch, st := questFightSession(t, srv, 64003, 1001) // 任务怪在 1002
	drainPackets(ch)

	srv.Quest().questFightSpawn(sess, st)

	select {
	case p := <-ch:
		if payloadPID(p) == 16 {
			t.Fatal("玩家不在任务场景却刷出了怪物实体")
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func TestQuestFightWinDoesNotAutoRestart(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	sess, ch, st := questFightSession(t, srv, 64004, 1002)
	drainPackets(ch)

	// 打赢一场（3 只里的第 1 只）：计数到 1，剩余实体应重刷，但**不能**自动再开战。
	srv.Quest().QuestOnFightWin(sess, st, true)
	drainPackets(ch)
	time.Sleep(1700 * time.Millisecond) // 旧的暗雷是 1.5s 后自动续战
	if srv.IsInBattle(st.UID) {
		t.Fatal("胜利后自动续战了（旧暗雷行为回归）")
	}
	if got := st.QuestCount("jq_newM028", "jq_newM028"); got != 1 {
		t.Fatalf("胜利计数=%d want 1", got)
	}
}

// TestQuestFightSpawnSpotAvoidsStaticNPC 回归：jq_newM031 的梦魇妖物生成期借用了
// 周公旦的坐标（场景 1002，400,229），运行期刷怪必须避让静态 NPC，不能贴在
// NPC 身上导致玩家点不到；同批多只怪也互不相叠。
func TestQuestFightSpawnSpotAvoidsStaticNPC(t *testing.T) {
	occupied := map[int32]bool{}
	x, y := questFightSpawnSpot(1002, 400, 229, 0, 0, 0, occupied)
	if abs32(x-400) <= 2 && abs32(y-229) <= 2 {
		t.Fatalf("战斗实体仍贴在周公旦身上: (%d,%d)", x, y)
	}
	x2, y2 := questFightSpawnSpot(1002, 400, 229, 1, 0, 0, occupied)
	if packPos(x, y) == packPos(x2, y2) {
		t.Fatalf("两只怪落在同一格: (%d,%d) / (%d,%d)", x, y, x2, y2)
	}
}
