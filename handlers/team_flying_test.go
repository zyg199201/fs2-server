package handlers

import (
	"testing"

	"fs2server"
)

// TestCallBackMemberSkipsFlyingTarget 344 召回遇到飞行中的目标时必须放弃本次召回，
// 改为让客户端先落地，而不是硬切场景把坐标打乱。
//
// 根因（真机 2026-12-07，uid=100003 卡在 549,195）：
// 客户端 return_team_panel 的设计是「飞行不一致 → toggle_fly 落地 →
// on_hero_enter_scene 回调里再发 344」。若服务端在目标仍飞行时直接
// ReenterSceneFor，会把客户端飞行轨迹与 28/17/82 重建序列叠在一起，
// 结果既落不到队长身边、也飞不完，表现为永久卡住。
func TestCallBackMemberSkipsFlyingTarget(t *testing.T) {
	f := newTeamFixture(t)

	// 把 2 号设为暂离（344 只对暂离成员生效）。
	if !f.tm.HandleTempLeave(2) {
		t.Fatal("设置暂离失败")
	}
	// 标记目标正在飞行。
	f.tm.SetFlying(2, true)
	if !f.tm.IsFlying(2) {
		t.Fatal("飞行标记未生效")
	}

	reenterCalled := false
	flewEnded := false
	h := TeamCallBackMember{
		TM:  f.tm,
		Cfg: f.cfg,
		Hooks: TeamBattleHooks{
			IsInBattle: func(uint32) bool { return false },
			ReenterSceneFor: func(uint32, int32, int32, int32) bool {
				reenterCalled = true
				return true
			},
			IsFlying: f.tm.IsFlying,
			SendFlyEnd: func(a *fs2server.PlayerActor) {
				flewEnded = true
			},
		},
	}

	leader := f.tm.World.ByUID(1)
	if leader == nil {
		t.Fatal("队长不在线")
	}
	h.Handle(leader, []interface{}{int32(2)})

	if reenterCalled {
		t.Fatal("目标飞行中时不应 ReenterSceneFor（会把坐标打乱）")
	}
	if !flewEnded {
		t.Fatal("目标飞行中时应下发 784 让其先落地")
	}
	if st, _ := f.tm.MemberStateOf(2); st != fs2server.TeamMemberTempLeave {
		t.Fatalf("飞行中召回应放弃，成员仍应保持暂离状态，实际 state=%d", st)
	}
}

// TestCallBackMemberWorksAfterLanding 落地后 344 恢复正常。
func TestCallBackMemberWorksAfterLanding(t *testing.T) {
	f := newTeamFixture(t)

	if !f.tm.HandleTempLeave(2) {
		t.Fatal("设置暂离失败")
	}
	f.tm.SetFlying(2, true)
	f.tm.SetFlying(2, false) // 落地

	reenterCalled := false
	h := TeamCallBackMember{
		TM:  f.tm,
		Cfg: f.cfg,
		Hooks: TeamBattleHooks{
			IsInBattle: func(uint32) bool { return false },
			ReenterSceneFor: func(uint32, int32, int32, int32) bool {
				reenterCalled = true
				return true
			},
			IsFlying:   f.tm.IsFlying,
			SendFlyEnd: func(*fs2server.PlayerActor) {},
		},
	}
	leader := f.tm.World.ByUID(1)
	if leader == nil {
		t.Fatal("队长不在线")
	}
	h.Handle(leader, []interface{}{int32(2)})

	if !reenterCalled {
		t.Fatal("落地后召回应正常执行 ReenterSceneFor")
	}
}
