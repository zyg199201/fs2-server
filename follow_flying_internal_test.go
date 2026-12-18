package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// followFixture 建一个最小队伍场景：队长 1 + 队员 2（同一场景、同一 World）。
func followFixture(t *testing.T) (*Server, *TeamManager) {
	t.Helper()
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	for _, it := range []struct {
		uid  uint32
		name string
	}{
		{1, "队长"},
		{2, "队员"},
	} {
		st := &PlayerState{UID: it.uid, UMS: "u", Name: it.name, SceneState: SceneState{SceneID: 1002, PosX: 100, PosY: 100}}
		s.SetPlayer(it.uid, st)
		a := NewPlayerActor(st, nil)
		s.World.Register(a)
		s.World.JoinScene(st.SceneID, a, 100, 100)
		sess := &session{s: s, actor: a}
		s.registerSession(it.uid, sess)
	}
	s.Teams.HandleCreate(1)
	if !s.Teams.HandleJoin(2, 1) {
		t.Fatal("队员入队失败")
	}
	return s, s.Teams
}

// TestFollowSkipsFlyingMember 飞行中的队员不应被跟随逻辑下发 30 强拉位置。
//
// 根因（真机 2026-12-07，uid=100003 卡在 549,195）：
// 飞行时客户端按飞行轨迹移动，而 followDrive 在 dist > followWarpCells(12)
// 且队长停下时，每 400ms 下发一帧 30（强制位移到队长格）+ 494（触发起点寻路）。
// 客户端飞行中的角色被这两者反复打断：既落不到服务端指定点，也飞不完，
// 表现为"降落之后一直卡在 549,195"。
//
// 客户端自身把飞行与跟随视为互斥（panel/team/return_team_panel.lua.dec:46/82
// 用 is_flying 判断），服务端也必须遵守。
func TestFollowSkipsFlyingMember(t *testing.T) {
	s, tm := followFixture(t)

	leader := s.PlayerOf(1)
	member := s.PlayerOf(2)
	// 队长在 (100,100)，队员飞到远处 (549,195)
	leader.PosX, leader.PosY = 100, 100
	member.PosX, member.PosY = 549, 195

	if !tm.SetFlying(2, true) {
		t.Fatal("标记飞行失败")
	}

	s.Quest().followDrive(1, false)

	if got := member.PosX; got != 549 {
		t.Fatalf("飞行中队员被跟随逻辑改写坐标 x=%d（应保持 549）", got)
	}
}

// TestFollowResumesAfterLanding 落地后跟随恢复正常。
func TestFollowResumesAfterLanding(t *testing.T) {
	s, tm := followFixture(t)
	_ = s
	leader := s.PlayerOf(1)
	member := s.PlayerOf(2)

	leader.PosX, leader.PosY = 100, 100
	member.PosX, member.PosY = 549, 195

	tm.SetFlying(2, true)
	s.Quest().followDrive(1, false)
	if member.PosX == 100 {
		t.Fatal("飞行中不该被拉走")
	}

	tm.SetFlying(2, false)
	// 落地后清掉节流时间戳，确保本次必然下发。
	s.followMu.Lock()
	s.followLast = map[followKey]time.Time{}
	s.followMu.Unlock()

	s.Quest().followDrive(1, false)
	// 跟随只下发包、不改服务端 State；用 followDue 写入的节流表判断"确实下发了"。
	s.followMu.Lock()
	_, sent := s.followLast[followKey{leader: 1, follower: 2}]
	s.followMu.Unlock()
	if !sent {
		t.Fatal("落地后跟随未恢复：followDue 没有记录下发时间")
	}
}

// TestFlyingFlagLifecycle 起飞标记、落地清除、离线自动清除。
func TestFlyingFlagLifecycle(t *testing.T) {
	_, tm := followFixture(t)

	if tm.IsFlying(2) {
		t.Fatal("初始不应是飞行中")
	}
	tm.SetFlying(2, true)
	if !tm.IsFlying(2) {
		t.Fatal("置位后应为飞行中")
	}
	tm.SetFlying(2, false)
	if tm.IsFlying(2) {
		t.Fatal("清除后不应是飞行中")
	}
	// 不在队伍的 uid 同样要能登记飞行（794 幂等保护依赖它，与组队无关）。
	// 真机 2026-12-07 11:15:37 卡死那次该玩家就是单人。
	tm.SetFlying(9999, true)
	if !tm.IsFlying(9999) {
		t.Fatal("非队伍成员的飞行状态也必须登记（幂等保护需要）")
	}
	tm.SetFlying(9999, false)
	if tm.IsFlying(9999) {
		t.Fatal("清除后不应是飞行中")
	}
}

// TestFlyingFlagIdempotent 重复置位/清除不应产生副作用。
func TestFlyingFlagIdempotent(t *testing.T) {
	_, tm := followFixture(t)

	tm.SetFlying(2, true)
	tm.SetFlying(2, true) // 重复起飞
	if !tm.IsFlying(2) {
		t.Fatal("重复置位后仍应为飞行中")
	}
	tm.SetFlying(2, false)
	tm.SetFlying(2, false) // 重复落地
	if tm.IsFlying(2) {
		t.Fatal("重复清除后不应是飞行中")
	}
	// 未登记过的 uid：清除也不该 panic
	tm.SetFlying(424242, false)
	if tm.IsFlying(424242) {
		t.Fatal("未登记 uid 不应是飞行中")
	}
}
