package fs2server

import (
	"testing"
	"time"
)

// TestTeamPendingLazyExpiry（S1 队伍列表/申请流）：349 PendingList 的惰性过期
// 清理——超过 TeamInviteTimeout 的申请在拉取时被顺带清掉，accept/refuse 不会
// 误接过期申请。内部测试：直接改 Pending 时间戳（test 包摸不到 team.mu）。
func TestTeamPendingLazyExpiry(t *testing.T) {
	w := NewWorld()
	tm := NewTeamManager(w, nil)
	w.Register(&PlayerActor{UID: 1, State: &PlayerState{UID: 1, Name: "leader"},
		In: make(chan Msg, 10), Out: make(chan []byte, 10)})
	w.Register(&PlayerActor{UID: 2, State: &PlayerState{UID: 2, Name: "b"},
		In: make(chan Msg, 10), Out: make(chan []byte, 10)})
	tm.HandleCreateWithInfo(1, "过期测试队", 0, 0)
	if !tm.AddPending(1, 2) {
		t.Fatal("AddPending 失败")
	}

	// 把申请时间戳拨到 40s 前（TeamInviteTimeout=30s）
	team := tm.TeamByID(1)
	team.mu.Lock()
	team.Pending[2] = time.Now().Add(-40 * time.Second)
	team.mu.Unlock()

	if reqs := tm.PendingList(1); len(reqs) != 0 {
		t.Fatalf("过期申请应被惰性清理，实得 %v", reqs)
	}
	// 清理后 accept 不得误接
	if tm.HandleAccept(1, 2) {
		t.Fatal("过期申请不应被 accept 接入")
	}
	if tm.ByUID(2) != nil {
		t.Fatal("过期申请者不应入队")
	}
}
