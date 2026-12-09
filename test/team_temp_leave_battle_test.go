package test

// team_temp_leave_battle_test.go —— P2-2：战斗中 364 暂离必须被拒绝。
// 战斗中改 state=-1 会让玩家仍留在 fs.Participants/TurnOps/324 等待集合里，
// 导致回合卡死或被继续结算；要退出战斗必须走 352 逃跑。
// 校验在 handlers/team.go 的 TeamTempLeave.Handle 经 TeamBattleHooks.IsInBattle
// 完成（与 344/356 同款），本用例只从外部包验证行为，不改既有断言。

import (
	"testing"

	"fs2server"
)

// TestTempLeaveRejectedDuringBattle 战斗中 364 被拒：状态不变、无 342/339 广播；
// 非战斗中仍可正常暂离（回归 S1-15）。
func TestTempLeaveRejectedDuringBattle(t *testing.T) {
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	fi := cfg.ByName("rpc_server_temp_leave")
	if fi == nil || fi.ID != 364 {
		t.Fatal("rpc_server_temp_leave 未注册为 364")
	}
	h.inBattle[2] = true
	dispatch[fi.ID].Handle(member, nil)

	if st, ok := tm.MemberStateOf(2); !ok || st != fs2server.TeamMemberNormal {
		t.Fatalf("战斗中 364 应被拒绝，state=%d ok=%v", st, ok)
	}
	for name, a := range map[string]*fs2server.PlayerActor{"member": member, "leader": leader} {
		select {
		case p := <-a.Out:
			t.Errorf("%s 不应收到暂离广播，收到 %x", name, p)
		default:
		}
	}

	// 非战斗状态恢复后 364 仍正常生效。
	h.inBattle[2] = false
	dispatch[fi.ID].Handle(member, nil)
	if st, ok := tm.MemberStateOf(2); !ok || st != fs2server.TeamMemberTempLeave {
		t.Fatalf("非战斗中 364 应生效，state=%d ok=%v", st, ok)
	}
}
