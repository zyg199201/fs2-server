package test

import (
	"testing"

	"fs2server"
)

// TestSoloVoteAllowsSingleMember 验证单人杀劫（梦境朝歌）1 人队伍即可起票并进本：
// 副本是否单人由 shajie_data.json 的 solo 标记决定，Go 侧不写死副本名。
func TestSoloVoteAllowsSingleMember(t *testing.T) {
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	if !data.SoloCopy("梦境朝歌") {
		t.Fatal("梦境朝歌应标记 solo=true")
	}
	if data.SoloCopy("东海") || data.SoloCopy("午门法场") {
		t.Fatal("多人副本不应被当成单人杀劫")
	}
	if data.SoloCopy("不存在的副本") {
		t.Fatal("未知副本名必须返回 false（否则任意队伍都能单人起票）")
	}

	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	// 官方口径：单人杀劫也要先组队（一人成队），所以这里只放一个玩家。
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "solo"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	w.Register(a1)
	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("单人成队失败")
	}

	// 旧口径（2 人下限）必须拒绝 1 人队；带 min=1 才放行。
	if vm.StartVoteWithMin(team.ID, team, 2) {
		t.Fatal("2 人下限不应放行单队伍")
	}
	if !vm.StartVoteWithMin(team.ID, team, 1) {
		t.Fatal("solo 副本应放行 1 人队")
	}
	if !vm.Active(team.ID) {
		t.Fatal("起票后应处于投票中")
	}
	if vm.AllConfirmed(team.ID) {
		t.Fatal("还没确认就不算全员确认")
	}
	if !vm.Confirm(1, team.ID) {
		t.Fatal("唯一成员确认应成功")
	}
	if !vm.AllConfirmed(team.ID) {
		t.Fatal("单人副本 1 人确认即视为全员确认")
	}
	if st := vm.State(team.ID); st != fs2server.VoteConfirmed {
		t.Fatalf("状态=%d want VoteConfirmed", st)
	}
}

// TestSoloVoteDefaultsToTwo 零值兼容：没标 min 的旧会话仍按 2 人下限。
func TestSoloVoteDefaultsToTwo(t *testing.T) {
	w := fs2server.NewWorld()
	vm := fs2server.NewVoteManager(w, nil)
	tm := fs2server.NewTeamManager(w, nil)
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "a"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10)}
	w.Register(a1)
	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if vm.StartVote(team.ID, team) {
		t.Fatal("StartVote 必须保持 2 人下限")
	}
	if vm.AllConfirmed(team.ID) {
		t.Fatal("没有会话时不应算作全员确认")
	}
}
