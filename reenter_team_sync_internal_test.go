package fs2server

import (
	"fs2server/internal/config"
	"strconv"
	"testing"
	"time"
)

// reenter_team_sync_internal_test.go —— S4 前置顺手卡：场景迁移入口补队伍坐标回写。
//
// 缺口（fullstack-dev 核实）：UpdateMemberPos 原本只有 quest.go 移动落点两个调用点，
// 战斗回城（fightflow.go FinishFight → reenterScene）与召唤切场景
//（ReenterSceneFor → reenterSceneMsg.Apply）都不回写 → 回场成员的 341 蓝点停在
// 进战斗前坐标、TeamMember.SceneID 不更新导致 362 同场景过滤失真。
// 修复：reenterScene 本体与 reenterSceneMsg.Apply 各补一次回写（两条链路不收敛，
// 前者直调 reenterScene，后者经 Apply；召唤路径同值双写，幂等）。

func newTeamSyncServer(t *testing.T) (*Server, *TeamManager) {
	t.Helper()
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	w := NewWorld()
	s.World = w
	tm := NewTeamManager(w, nil)
	s.Teams = tm
	return s, tm
}

func newSyncActorState(uid uint32, scene, x, y int32) *PlayerState {
	st := &PlayerState{UID: uid, Name: "m", Icon: 10001, Level: 1, SceneState: SceneState{SceneID: scene, PosX: x, PosY: y}, SummonState: SummonState{Summons: []SummonInstance{}}, FabaoState: FabaoState{FabaoList: []FabaoInstance{}}}
	st.Normalize()
	return st
}

// waitForTeamPos 轮询等待队伍成员快照同步到目标值（Apply 是异步的，reenterScene
// 内含 600ms 收场等待，轮询预算给足但不无限）。
func waitForTeamPos(t *testing.T, tm *TeamManager, uid uint32, wantScene int32, wantX, wantY float32) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		team := tm.ByUID(uid)
		if team != nil {
			team.mu.Lock()
			m := team.Members[uid]
			ok := m != nil && m.SceneID == wantScene && m.X == wantX && m.Y == wantY
			team.mu.Unlock()
			if ok {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	team := tm.ByUID(uid)
	detail := "队伍/成员不存在"
	if team != nil {
		team.mu.Lock()
		if m := team.Members[uid]; m != nil {
			detail = strconv.FormatInt(int64(m.SceneID), 10) + "/(" +
				strconv.FormatFloat(float64(m.X), 'f', -1, 32) + "," +
				strconv.FormatFloat(float64(m.Y), 'f', -1, 32) + ")"
		}
		team.mu.Unlock()
	}
	t.Fatalf("队伍快照未同步到 scene=%d pos=(%v,%v)，实得 %s", wantScene, wantX, wantY, detail)
}

// TestReenterSceneSyncsTeamMemberPos 战斗回城链路：reenterScene 后队伍快照同步
// 为回城点坐标（此前停在进战斗前/旧值）。
func TestReenterSceneSyncsTeamMemberPos(t *testing.T) {
	s, tm := newTeamSyncServer(t)
	st := newSyncActorState(8001, 1002, 10, 10)
	sess := newTestSessionWithConn(s, 1, newFlagConn())
	s.Login().spawnActor(sess, st)

	if tm.HandleCreate(8001) == nil {
		t.Fatal("建队失败")
	}
	// 制造"旧快照"：移动落点写入的旧坐标（模拟进战斗前的状态）
	tm.UpdateMemberPos(8001, 1002, 5, 5)
	if team := tm.ByUID(8001); team != nil {
		team.mu.Lock()
		m := team.Members[8001]
		if m == nil || m.SceneID != 1002 || m.X != 5 || m.Y != 5 {
			team.mu.Unlock()
			t.Fatalf("前置旧快照不符: %+v", m)
		}
		team.mu.Unlock()
	}

	// 战斗回城：权威坐标回到回城点 1002/(77,88)
	st.SceneID, st.PosX, st.PosY = 1002, 77, 88
	s.Login().reenterScene(sess, st)

	waitForTeamPos(t, tm, 8001, 1002, 77, 88)
}

// TestReenterSceneForSyncsTeamMemberPos 召唤链路：ReenterSceneFor（经 Apply 异步）
// 后队伍快照同步为队长侧坐标，且跨场景迁移（SceneID 变化）也同步。
func TestReenterSceneForSyncsTeamMemberPos(t *testing.T) {
	s, tm := newTeamSyncServer(t)
	st := newSyncActorState(8100, 1001, 3, 3)
	sess := newTestSessionWithConn(s, 1, newFlagConn())
	s.Login().spawnActor(sess, st)

	if tm.HandleCreate(8100) == nil {
		t.Fatal("建队失败")
	}
	// 旧快照：旧场景 1001/(30,30)——召唤前的状态
	tm.UpdateMemberPos(8100, 1001, 30, 30)

	if !s.Login().ReenterSceneFor(8100, 1002, 300, 300) {
		t.Fatal("ReenterSceneFor 应成功（session/actor 均在）")
	}
	waitForTeamPos(t, tm, 8100, 1002, 300, 300)
}
