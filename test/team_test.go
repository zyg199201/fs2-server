package test

import (
	"sync"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// actorOf 构造一个已注册格式的 actor。
// 显式同时填 PlayerActor.UID 与 State.UID，保证 a.UID == a.State.UID
// （World 的权威键是 State.UID，见 Task 12 I1 修复）。
func actorOf(uid uint32, name string) *fs2server.PlayerActor {
	return &fs2server.PlayerActor{
		UID:   uid,
		State: &fs2server.PlayerState{UID: uid, Name: name},
		In:    make(chan fs2server.Msg, 10),
		Out:   make(chan []byte, 10),
	}
}

func TestTeamCreateAndJoin(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a1 := actorOf(1, "a")
	a2 := actorOf(2, "b")
	w.Register(a1)
	w.Register(a2)

	// 队长
	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("no team")
	}
	if team.LeaderUID != 1 {
		t.Fatalf("leader=%d", team.LeaderUID)
	}
	if len(team.Members) != 1 {
		t.Fatalf("members=%d", len(team.Members))
	}

	// 加入
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}
	if len(team.Members) != 2 {
		t.Fatalf("members=%d want=2", len(team.Members))
	}

	// 凑满 5 人
	w.Register(actorOf(3, "c"))
	w.Register(actorOf(4, "d"))
	w.Register(actorOf(5, "e"))
	tm.HandleJoin(3, 1)
	tm.HandleJoin(4, 1)
	tm.HandleJoin(5, 1)
	if len(team.Members) != 5 {
		t.Fatalf("members=%d want=5", len(team.Members))
	}

	// 第 6 人应被拒
	w.Register(actorOf(6, "f"))
	if tm.HandleJoin(6, 1) {
		t.Fatal("over-cap join should be refused")
	}
}

func TestTeamLeaveAndRefuse(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join")
	}
	tm.HandleLeave(2)
	team := tm.ByUID(1)
	if _, exists := team.Members[2]; exists {
		t.Fatal("member 2 still in team")
	}

	// 拒绝一个不存在的邀请：不应 panic，也不应改动队伍
	tm.HandleRefuse(1, 2)
	if len(team.Members) != 1 {
		t.Fatalf("members=%d want=1", len(team.Members))
	}

	// 接受一个无邀请记录的目标：HandleJoin 目标 uid 不在队伍，走正常流程
	if tm.HandleAccept(1, 99) {
		t.Fatal("accept for unknown target should not join")
	}
}

// 并发：多个客户端同时加入，不应丢失或死锁。
// 断言只查上限（哪 4 个成功在并发下不确定），不断言精确成功集合。
func TestTeamConcurrentJoin(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	tm.HandleCreate(1)

	var wg sync.WaitGroup
	for i := 2; i <= 10; i++ {
		wg.Add(1)
		go func(uid uint32) {
			defer wg.Done()
			w.Register(actorOf(uid, string(rune('a'+uid))))
			tm.HandleJoin(uid, 1)
		}(uint32(i))
	}
	wg.Wait()

	// 只有前 4 个（加上 leader 共 5 人）应成功
	team := tm.ByUID(1)
	if len(team.Members) > 5 {
		t.Fatalf("members=%d want<=5", len(team.Members))
	}
}

// HandleAccept 与 HandleJoin 之间不能嵌套 team.mu（brief 的原始写法会死锁）。
// 这里显式并发压一遍：leader 反复 accept，申请者并发 join。
func TestTeamAcceptJoinNoDeadlock(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	tm.HandleCreate(1)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tm.HandleAccept(1, 2)
			tm.HandleRefuse(1, 3)
		}()
	}
	wg.Wait()

	team := tm.ByUID(1)
	if team == nil || team.LeaderUID != 1 {
		t.Fatal("team vanished or leader changed")
	}
	if len(team.Members) != 1 {
		t.Fatalf("members=%d want=1", len(team.Members))
	}
}

// RegisterTeamHandlers 应把 5 条组队协议全部登记进 dispatch 表；
// 并且经 handler 入口调一次 join，确认 fid→业务链是通的。
func TestTeamHandlersRegister(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm)
	if len(dispatch) != 5 {
		t.Fatalf("dispatch=%d want=5", len(dispatch))
	}

	// rpc_server_join_team fid=351
	join := cfg.ByName("rpc_server_join_team")
	if join == nil || join.ID != 351 {
		t.Fatalf("join_team fid=%v", join)
	}
	create := cfg.ByName("rpc_server_create_team")
	if create == nil {
		t.Fatal("create_team missing")
	}
	// create_team 无有效参数
	dispatch[create.ID].Handle(w.ByUID(1), nil)
	if tm.ByUID(1) == nil {
		t.Fatal("create handler did not create team")
	}
	// join_team 带 target_uid
	dispatch[join.ID].Handle(w.ByUID(2), []interface{}{int32(1)})
	team := tm.ByUID(2)
	if team == nil || team.ID != tm.ByUID(1).ID {
		t.Fatal("join handler did not join team")
	}
}
