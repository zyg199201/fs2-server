package test

import (
	"runtime"
	"sync"
	"testing"
	"time"

	"fs2server"
	"fs2server/handlers"
)

// actorOf 已在 test/team_test.go 定义，这里复用（同一 package test）。

// TestVoteRequiresTeam 覆盖 brief Step 1 的核心链路：
// 无队伍起票失败 → 组队后起票成功 → 逐人确认后才算全员确认。
//
// 签名以测试调用点为准（brief 缺陷 A）：StartVote(teamID, team) 两个参数，
// teamID 用来索引 vm.Sessions，cfgID 占位参数已删。
func TestVoteRequiresTeam(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)

	// 未组队时投票应失败
	if vm.StartVote(0, nil) {
		t.Fatal("start vote without team should fail")
	}

	// 组队后（2 人）应能起票
	tm := fs2server.NewTeamManager(w, nil)
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "a"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	a2 := &fs2server.PlayerActor{UID: 2, State: &fs2server.PlayerState{UID: 2, Name: "b"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	w.Register(a1)
	w.Register(a2)
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)

	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	if !vm.StartVote(team.ID, team) {
		t.Fatal("start vote with team failed")
	}
	if !vm.Active(team.ID) {
		t.Fatal("vote should be active after StartVote")
	}

	// 1 人确认不足，2 人确认后才全部确认
	if !vm.Confirm(1, team.ID) {
		t.Fatal("confirm 1 should succeed")
	}
	if vm.AllConfirmed(team.ID) {
		t.Fatal("1 confirm should not be all")
	}
	vm.Confirm(2, team.ID)
	if !vm.AllConfirmed(team.ID) {
		t.Fatal("2 confirms should be all")
	}

	// 全员确认后状态进入 VoteConfirmed（brief 缺陷 D 补的第四态）
	if st := vm.State(team.ID); st != fs2server.VoteConfirmed {
		t.Fatalf("state=%d want VoteConfirmed", st)
	}
}

// TestVoteCancel 队长取消后该队不再处于投票中。
func TestVoteCancel(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "a"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	a2 := &fs2server.PlayerActor{UID: 2, State: &fs2server.PlayerState{UID: 2, Name: "b"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	w.Register(a1)
	w.Register(a2)
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)
	team := tm.ByUID(1)
	if !vm.StartVote(team.ID, team) {
		t.Fatal("start vote failed")
	}
	vm.Cancel(1, team.ID)
	if vm.Active(team.ID) {
		t.Fatal("vote should be cancelled")
	}
	if st := vm.State(team.ID); st != fs2server.VoteNotStarted {
		t.Fatalf("state=%d want VoteNotStarted", st)
	}
}

// TestVoteConfirmRejectedAfterAllConfirmed 钉住评审 finding I2（选项 B）：
// VoteConfirmed 是终态，全员确认之后成员再 Confirm 必须被拒，且不得推进状态。
//
// 回归链路：客户端点"非 agree/refuse 的 confirm"会发 vote=0（撤票），
// MemberConfirm 忽略 vote<=0 之外，VoteManager 本身也必须拒绝 VoteConfirmed
// 下的再次确认 —— 否则二次确认会被静默接受，已表示撤回的成员投票照样推进。
func TestVoteConfirmRejectedAfterAllConfirmed(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	if !vm.StartVote(team.ID, team) {
		t.Fatal("start vote failed")
	}
	if !vm.Confirm(1, team.ID) || !vm.Confirm(2, team.ID) {
		t.Fatal("both members should confirm")
	}
	if st := vm.State(team.ID); st != fs2server.VoteConfirmed {
		t.Fatalf("state=%d want VoteConfirmed", st)
	}
	// 已确认成员在终态下再次确认（客户端 vote=0 的撤回路径）：必须被拒
	if vm.Confirm(1, team.ID) {
		t.Fatal("confirm after all-confirmed must be rejected")
	}
	if vm.Confirm(2, team.ID) {
		t.Fatal("member 2 re-confirm after all-confirmed must be rejected")
	}
	if !vm.AllConfirmed(team.ID) {
		t.Fatal("rejection must not roll back the all-confirmed record")
	}
	// 队长收票依然放行：拒绝二次确认只是堵状态回退，不是废掉这一轮投票
	if !vm.Finish(1, team.ID) {
		t.Fatal("finish after all-confirmed should still succeed")
	}
	if st := vm.State(team.ID); st != fs2server.VoteFinished {
		t.Fatalf("state=%d want VoteFinished", st)
	}
}

// TestVoteConfirmIsolatedPerTeam 钉住 brief 缺陷 B：Confirm 必须按 teamID 定位 session。
//
// brief 原始实现遍历所有 session、只要 Confirmed != nil 就写入 —— 而 StartVote
// 初始化时 Confirmed 一律非 nil，于是 Confirm(uid=1) 会把 uid=1 投进**每一个**
// 队伍的投票里。两支队伍各只有 2 人时，互投会立刻造成"对方队伍全员确认"，
// 且 allConfirmedLocked 的 >=2 判定会把另一队也放行。这里直接断言不串台。
func TestVoteConfirmIsolatedPerTeam(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)

	for _, uid := range []uint32{1, 2, 3, 4} {
		w.Register(actorOf(uid, string(rune('a'+uid))))
	}
	tm.HandleCreate(1) // team1: 1(队长) + 2
	tm.HandleCreate(3) // team2: 3(队长) + 4
	tm.HandleJoin(2, 1)
	tm.HandleJoin(4, 3)

	team1 := tm.ByUID(1)
	team2 := tm.ByUID(3)
	if team1 == nil || team2 == nil || team1.ID == team2.ID {
		t.Fatalf("teams: %v %v", team1, team2)
	}
	if !vm.StartVote(team1.ID, team1) || !vm.StartVote(team2.ID, team2) {
		t.Fatal("start votes failed")
	}

	vm.Confirm(1, team1.ID)

	if vm.AllConfirmed(team2.ID) {
		t.Fatal("confirm on team1 leaked into team2")
	}
	if vm.AllConfirmed(team1.ID) {
		t.Fatal("team1 should not be all-confirmed with only 1 confirm")
	}

	// team1 补齐第二人 → 只 team1 全员确认
	vm.Confirm(2, team1.ID)
	if !vm.AllConfirmed(team1.ID) {
		t.Fatal("team1 should be all-confirmed")
	}
	if vm.AllConfirmed(team2.ID) {
		t.Fatal("team2 must stay unconfirmed")
	}

	// 非成员对 team2 投票：不应污染，team2 依然未全员确认
	vm.Confirm(99, team2.ID)
	if vm.AllConfirmed(team2.ID) {
		t.Fatal("stranger confirm must not count toward all-confirm")
	}
}

// TestVoteEnterCopyNoDeadlock 钉住 brief 缺陷 C：EnterCopy 不得在持有 vm.mu 时
// 再调 AllConfirmed（后者内部又 vm.mu.Lock() → sync.Mutex 不可重入 → 死锁）。
//
// 用 goroutine + 超时兜底：即便真的死锁，测试也只是失败而不是挂死整个包。
func TestVoteEnterCopyNoDeadlock(t *testing.T) {
	done := make(chan bool, 1)
	go func() {
		w := fs2server.NewWorld()
		vm := fs2server.NewVoteManager(w, nil)
		tm := fs2server.NewTeamManager(w, nil)
		w.Register(actorOf(1, "a"))
		w.Register(actorOf(2, "b"))
		tm.HandleCreate(1)
		tm.HandleJoin(2, 1)
		team := tm.ByUID(1)
		if !vm.StartVote(team.ID, team) {
			t.Error("start vote failed")
			return
		}
		vm.Confirm(1, team.ID)
		vm.Confirm(2, team.ID)

		// 全员确认后进入 VoteConfirmed：此时队长即可进本（客户端 btn_enter
		// 点亮与 finish_vote 可能并发到达，见 vote.go EnterCopy 注释）
		if st := vm.State(team.ID); st != fs2server.VoteConfirmed {
			t.Errorf("state=%d want VoteConfirmed", st)
		}
		if !vm.EnterCopy(1, team.ID) {
			t.Error("leader should be able to enter at VoteConfirmed")
		}
		// 非队长不能进本
		if vm.EnterCopy(2, team.ID) {
			t.Error("member should not enter copy")
		}
		vm.Finish(1, team.ID)
		if !vm.EnterCopy(1, team.ID) {
			t.Error("enter after Finish should succeed")
		}
		done <- true
	}()

	select {
	case ok := <-done:
		if !ok {
			t.Fatal("vote flow reported failure")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout: EnterCopy deadlocked (holding vm.mu while calling AllConfirmed)")
	}
}

// TestVoteMinMembers 单人队不能起票（all_confirm 规则：1 人不可进）。
func TestVoteMinMembers(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "a"))
	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	if vm.StartVote(team.ID, team) {
		t.Fatal("solo team should not start a vote")
	}
	// 不存在的队伍：任何投票查询都应安全返回
	if vm.AllConfirmed(0xdead) || vm.Active(0xdead) {
		t.Fatal("unknown team must not report active/confirmed")
	}
	if st := vm.State(0xdead); st != fs2server.VoteNotStarted {
		t.Fatalf("state=%d want VoteNotStarted for unknown team", st)
	}
	// 没有任何投票 session 时，Finish / Cancel 都得安全地返回 false
	if vm.Finish(1, team.ID) || vm.Cancel(1, team.ID) {
		t.Fatal("finish/cancel without a vote must fail")
	}
	// 非成员投票也不成立（需要另一支有投票的队）
	if vm.Confirm(1, 0xdead) {
		t.Fatal("confirm on unknown team must fail")
	}
}

// 并发起票/确认不得死锁、不得互相污染。
func TestVoteConcurrentConfirm(t *testing.T) {
	if n := runtime.NumCPU(); n > 1 {
		runtime.GOMAXPROCS(n)
	}
	for r := 0; r < 200; r++ {
		w := fs2server.NewWorld()
		vm := fs2server.NewVoteManager(w, nil)
		tm := fs2server.NewTeamManager(w, nil)
		w.Register(actorOf(1, "a"))
		w.Register(actorOf(2, "b"))
		w.Register(actorOf(3, "c"))
		tm.HandleCreate(1)
		tm.HandleJoin(2, 1)
		team := tm.ByUID(1)
		if !vm.StartVote(team.ID, team) {
			t.Fatal("start vote failed")
		}
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(k int) {
				defer wg.Done()
				vm.Confirm(1, team.ID)
				vm.Confirm(2, team.ID)
				_ = k
			}(i)
		}
		wg.Wait()
		if !vm.AllConfirmed(team.ID) {
			t.Fatalf("round %d: concurrent confirms did not all confirm", r)
		}
		if vm.Active(team.ID) {
			t.Fatalf("round %d: state should have moved past VoteInProgress", r)
		}
	}
}

// RegisterVoteHandlers 应把 5 条 copy/vote 协议全部登记进 dispatch 表，
// 并且经 handler 入口走一遍"队长设置 → 成员确认 → 收票 → 进本"。
func TestVoteHandlersRegister(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, cfg)
	tm := fs2server.NewTeamManager(w, cfg)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))
	w.Register(actorOf(3, "c"))
	w.Register(actorOf(4, "d"))

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterVoteHandlers(dispatch, cfg, vm, tm)
	if len(dispatch) != 5 {
		t.Fatalf("dispatch=%d want=5", len(dispatch))
	}

	// 核对 fid：与 embed/rpc.cfg module:copy/vote 一致
	setting := cfg.ByName("rpc_server_shajie_leader_setting")
	confirm := cfg.ByName("rpc_server_shajie_member_confirm")
	finish := cfg.ByName("rpc_server_shajie_finish_vote")
	cancel := cfg.ByName("rpc_server_shajie_cancel_vote")
	enter := cfg.ByName("rpc_client_enter_copy")
	if setting == nil || confirm == nil || finish == nil || cancel == nil || enter == nil {
		t.Fatalf("missing fid: setting=%v confirm=%v finish=%v cancel=%v enter=%v",
			setting, confirm, finish, cancel, enter)
	}
	if setting.ID != 999 || confirm.ID != 1000 || finish.ID != 998 || cancel.ID != 997 || enter.ID != 991 {
		t.Fatalf("fid mismatch: %d %d %d %d %d",
			setting.ID, confirm.ID, finish.ID, cancel.ID, enter.ID)
	}

	// 经 fid 分派跑完整链路。组队先建（走 Task 14 的 create/join），
	// 杀劫起票只发生在已有队伍之上。
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)
	dispatch[setting.ID].Handle(w.ByUID(1), []interface{}{int32(1), nil})
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil after leader_setting")
	}
	if !vm.Active(team.ID) {
		t.Fatal("leader_setting handler did not start the vote")
	}
	if vm.CopyID(team.ID) != 1 {
		t.Fatalf("copyid=%d want=1", vm.CopyID(team.ID))
	}
	// fid 1000 线上只有 (is_use_item, is_confirm) 两参（UnpackCall 从 ArgList
	// 第 2 项起解），vote 在 args[1]——别再按 arg_count=3 送三参。
	dispatch[confirm.ID].Handle(w.ByUID(1), []interface{}{int32(0), int32(1)})
	dispatch[confirm.ID].Handle(w.ByUID(2), []interface{}{int32(0), int32(1)})
	if !vm.AllConfirmed(team.ID) {
		t.Fatal("member_confirm handler did not confirm")
	}
	dispatch[finish.ID].Handle(w.ByUID(1), nil)
	if st := vm.State(team.ID); st != fs2server.VoteFinished {
		t.Fatalf("state=%d want VoteFinished", st)
	}
	if !vm.EnterCopy(1, team.ID) {
		t.Fatal("finish_vote handler left vote non-enterable")
	}

	// 取消链路：另一支队起票后由队长取消，Active 应翻回 false
	tm.HandleCreate(3)
	tm.HandleJoin(4, 3)
	team2 := tm.ByUID(3)
	if team2 == nil {
		t.Fatal("team2 nil")
	}
	if !vm.StartVote(team2.ID, team2) {
		t.Fatal("start vote for team2 failed")
	}
	dispatch[cancel.ID].Handle(w.ByUID(3), nil)
	if vm.Active(team2.ID) {
		t.Fatal("cancel_vote handler did not cancel the vote")
	}
	if vm.EnterCopy(9999, 9999) {
		t.Fatal("unknown leader must not enter copy")
	}
}

// TestVoteRejectNotConfirm 钉住 S0-2：rpc_server_shajie_member_confirm(1000) 的
// arg_count 虽写 3，UnpackCall 从 ArgList 第 2 项起解，线上只产出
// (is_use_item, is_confirm) 两参，vote 在 args[1]。
//
// 旧实现读 args[2] 恒越界，拿到 ok=false 却不 return，继续落到 Confirm ——
// 成员点"拒绝"(-1) 会把投票推进成"同意"。这里用两人队反证：uid1 拒绝后若被
// 误记成确认，uid2 一确认就会出现"全员通过"。
func TestVoteRejectNotConfirm(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))
	w.Register(actorOf(3, "c"))
	w.Register(actorOf(4, "d"))
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	if !vm.StartVote(team.ID, team) {
		t.Fatal("start vote failed")
	}
	h := handlers.MemberConfirm{VM: vm, TM: tm}

	// 拒绝(-1)：不得进入 Confirm，状态仍停在 VoteInProgress
	h.Handle(w.ByUID(1), []interface{}{int32(0), int32(-1)})
	if st := vm.State(team.ID); st != fs2server.VoteInProgress {
		t.Fatalf("reject must not advance vote, state=%d want VoteInProgress", st)
	}

	// 反证：uid2 确认后仍非全员 → uid1 的拒绝没被当成确认
	if !vm.Confirm(2, team.ID) {
		t.Fatal("member 2 confirm should succeed")
	}
	if vm.AllConfirmed(team.ID) {
		t.Fatal("reject(-1) was treated as confirm: uid 1 must not count")
	}

	// 正向：uid1 送 +1 才真正确认，两人齐 → VoteConfirmed
	h.Handle(w.ByUID(1), []interface{}{int32(0), int32(1)})
	if !vm.AllConfirmed(team.ID) {
		t.Fatal("confirm(+1) should complete the vote")
	}
	if st := vm.State(team.ID); st != fs2server.VoteConfirmed {
		t.Fatalf("state=%d want VoteConfirmed", st)
	}

	// 缺参包（线上异常/旧客户端）同样只忽略、不误确认：新建队伍再验一次
	tm.HandleCreate(3)
	tm.HandleJoin(4, 3)
	team2 := tm.ByUID(3)
	if team2 == nil || !vm.StartVote(team2.ID, team2) {
		t.Fatal("team2 start vote failed")
	}
	h.Handle(w.ByUID(3), []interface{}{int32(0)})
	if vm.AllConfirmed(team2.ID) {
		t.Fatal("missing vote arg must not confirm")
	}
}
