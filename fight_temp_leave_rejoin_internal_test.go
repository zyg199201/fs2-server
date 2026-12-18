package fs2server

import (
	"testing"
	"time"
)

// fight_temp_leave_rejoin_internal_test.go —— 参战即归队（2026-12-14 11:26 真机）。
//
// 现场：100003 在 11:20 那场点了逃跑，settleEscape → SetTempLeave(uid,true) 把队长
// 置成「队伍暂离」；11:26 它自己又发起下一场战斗，开着的时候：
//   - 服务端日志「325 op=100003 不在本回合操作者列表，忽略」——它下的指令全被丢；
//   - 100003 客户端钉在「第 1 回合」，全程不放技能；
//   - 队友 100008 那边正常推到第 5 回合。
// 根因：activeParticipantUIDs 会把队伍暂离者过滤掉，于是本回合 66 里没有它的
// 英雄/灵兽，客户端进不了操作、回合号也不推进。
//
// 修复：StartPartyFight 登记每名参战者时把它拨回 TeamMemberNormal（能进
// participants 的人必然在场并被拉进了战斗）。

// TestStartPartyFightClearsStaleTempLeave 上一场遗留的暂离，开战时必须复位。
func TestStartPartyFightClearsStaleTempLeave(t *testing.T) {
	srv := newFinalServer()
	sessA, chA, stA := newFinalSession(t, srv, 300401)
	sessB, chB, stB := newFinalSession(t, srv, 300402)

	srv.World = NewWorld()
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil {
		t.Fatal("建队失败")
	}
	if !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("入队失败")
	}
	// 模拟上一场两人都逃跑/掉线退出后留下的暂离。
	if !srv.Teams.SetTempLeave(stA.UID, true) || !srv.Teams.SetTempLeave(stB.UID, true) {
		t.Fatal("置暂离失败")
	}

	parts := []int32{int32(stA.UID), int32(stB.UID)}
	fs := srv.Fight().StartPartyFight(sessA, parts, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("双人开战失败")
	}
	t.Cleanup(func() { fs.killTurnTimer() })
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)

	for _, uid := range []uint32{stA.UID, stB.UID} {
		if ms, ok := srv.Teams.MemberStateOf(uid); !ok || ms != TeamMemberNormal {
			t.Fatalf("uid=%d 参战后应复位为正常，实得 state=%d ok=%v", uid, ms, ok)
		}
	}
	if act := fs.activeParticipantUIDs(); len(act) != 2 {
		t.Fatalf("两名参战者都应算作 active（暂离标志必须已清），实得 %v", act)
	}
	ops := fs.turnOperators()
	seenA, seenB := false, false
	for _, op := range ops {
		if op == int32(stA.UID) {
			seenA = true
		}
		if op == int32(stB.UID) {
			seenB = true
		}
	}
	if !seenA || !seenB {
		t.Fatalf("两名英雄都应进本回合可操作队列，实得 %v", ops)
	}
}
