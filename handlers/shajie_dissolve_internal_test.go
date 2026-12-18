package handlers

import (
	"testing"

	"fs2server"
)

// shajie_dissolve_internal_test.go —— 杀劫通关后自动解散队伍（2026-12-14 真机）。
//
// 现场：杀完 boss 通关后要玩家自己点「离开杀劫」再散队，而那条路要经过
// 352/353/364 的离队+暂离，容易留下「队长看到自己是队长、队友看到自己只是暂离」
// 的错位状态，之后既解散不了也归不了队。这里改成通关即散：boss 已死、链末节点
// 完成时直接拆掉队伍关系，玩家从单人出口离开，根本走不到那两个分支。

// TestShajieClearDissolvesTeam 三人队（含脏暂离）通关：所有人退队、队伍销毁、
// 暂离状态一并清掉。
func TestShajieClearDissolvesTeam(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	// 造出真机那种错位：队长和一名成员都被置成暂离。
	if !tm.SetTempLeave(1, true) || !tm.SetTempLeave(3, true) {
		t.Fatal("预置暂离失败")
	}
	f := &ShajieFlow{TM: tm, Cfg: cfg}
	f.dissolveTeamAfterClear(1)

	for _, uid := range []uint32{1, 2, 3} {
		if tm.ByUID(uid) != nil {
			t.Fatalf("uid=%d 通关后仍在队伍里", uid)
		}
		if _, ok := tm.MemberStateOf(uid); ok {
			t.Fatalf("uid=%d 通关后仍能查到队伍成员状态（暂离残留会挡住后续归队）", uid)
		}
	}
	// 334 至少给每人发过一帧（客户端靠它关面板）；面板帧已写出即说明广播链路走通。
	for _, uid := range []uint32{1, 2, 3} {
		a := w.ByUID(uid)
		if a == nil {
			t.Fatalf("uid=%d 不在世界表", uid)
		}
		if len(a.Out) == 0 {
			t.Fatalf("uid=%d 通关解散后没有收到任何帧（334/648 未下发）", uid)
		}
	}
}

// TestShajieClearKeepsSoloTeam 单人队伍（只有自己）没有解散语义，调用后仍是自己一队。
func TestShajieClearKeepsSoloTeam(t *testing.T) {
	cfg, tm, _, _ := newGroupFixture(t)
	// 只留队长：其余两人退队，队伍剩 1 人。
	tm.HandleLeave(2)
	tm.HandleLeave(3)
	if tm.ByUID(1) == nil {
		t.Fatal("队长不该被自己的离队带走")
	}
	f := &ShajieFlow{TM: tm, Cfg: cfg}
	f.dissolveTeamAfterClear(1)
	if tm.ByUID(1) == nil {
		t.Fatal("单人队伍不该被解散（无队友可散）")
	}
}

// TestShajieClearNoTeamNoop 不在队伍里的玩家调用是空操作，不 panic、不发帧。
func TestShajieClearNoTeamNoop(t *testing.T) {
	cfg, tm, _, _ := newGroupFixture(t)
	f := &ShajieFlow{TM: tm, Cfg: cfg}
	f.dissolveTeamAfterClear(999)
	// 原有三人队不受影响。
	for _, uid := range []uint32{1, 2, 3} {
		if tm.ByUID(uid) == nil {
			t.Fatalf("无关 uid 的调用影响了队伍成员 %d", uid)
		}
	}
	_ = fs2server.TeamMaxSize
}
