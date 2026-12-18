package fs2server

// gmapply_internal_test.go —— 统一写路径 gmApply 的骨架断言。
//
// 这一层是所有 GM 写操作的唯一入口，守住四件事：
//   1) 在线写必须发生在 actor goroutine 内（HTTP goroutine 不碰状态）；
//   2) 三条守卫（战斗中 / 危险需离线 / 需在线）在入口统一执行；
//   3) 离线写落盘后内存档案表同步更新（否则登录读旧内存把改动覆盖回去）；
//   4) 成功失败都留审计。

import (
	"errors"
	"fs2server/internal/config"
	"os"
	"testing"
	"time"
)

// newGmApplyFixture 造一个可用的 Server + 存档目录。
func newGmApplyFixture(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir},
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	return s, dir
}

// registerOnline 让 uid 处于"在线"状态（真 actor 跑起来）。
func registerOnline(t *testing.T, s *Server, uid uint32, st *PlayerState) *PlayerActor {
	t.Helper()
	// 模拟登录：内存档案表登记该角色（logout 时内存态会写回，在线期间 actor 独占）。
	s.SetPlayer(uid, st)
	a := NewPlayerActor(st, nil)
	go a.Run()
	t.Cleanup(a.Close)
	s.registerSession(uid, &session{s: s, actor: a})
	return a
}

// TestGmApplyOnlineRunsInActor 在线写：改状态、落盘、返回 mode=online。
func TestGmApplyOnlineRunsInActor(t *testing.T) {
	s, dir := newGmApplyFixture(t)
	const uid = uint32(100001)
	registerOnline(t, s, uid, &PlayerState{UID: uid, Name: "在线", Yuanbao: 10})

	res, err := s.GM().GmApply(gmApply{
		UID: uid,
		Op:  "set_yuanbao",
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			st.Yuanbao = 999
			return nil
		},
		AllowOffline: true,
	})
	if err != nil {
		t.Fatalf("在线写失败: %v", err)
	}
	if res.Mode != "online" {
		t.Fatalf("mode=%q want online", res.Mode)
	}
	// 落盘校验：重新从磁盘读出来应是新值。
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("读存档失败: %v", err)
	}
	if st.Yuanbao != 999 {
		t.Fatalf("磁盘元宝=%d want 999", st.Yuanbao)
	}
}

// TestGmApplyBattleGuard 战斗中一律拒绝，且 Fn 不被调用。
func TestGmApplyBattleGuard(t *testing.T) {
	s, _ := newGmApplyFixture(t)
	const uid = uint32(100001)
	registerOnline(t, s, uid, &PlayerState{UID: uid, Name: "战斗中"})
	s.registerBattle(uid, &BattleState{Active: true})

	called := false
	_, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "set_yuanbao", AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, _ *PlayerState) error { called = true; return nil },
	})
	if !errors.Is(err, errGmInBattle) {
		t.Fatalf("err=%v want errGmInBattle", err)
	}
	if called {
		t.Fatal("被守卫拦下时不应执行 Fn")
	}
}

// TestGmApplyDangerNeedsOffline 危险操作在线 409 语义；离线可执行。
func TestGmApplyDangerNeedsOffline(t *testing.T) {
	s, dir := newGmApplyFixture(t)
	const uid = uint32(100002)
	registerOnline(t, s, uid, &PlayerState{UID: uid, Name: "在线危险"})

	_, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "reset_x", Danger: true, AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, _ *PlayerState) error { return nil },
	})
	if !errors.Is(err, errGmNeedOffline) {
		t.Fatalf("在线危险操作 err=%v want errGmNeedOffline", err)
	}

	// 下线后再来一次：应成功。
	s.unregisterSession(uid, s.lookupSession(uid))
	res, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "reset_x", Danger: true, AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error { st.Name = "已重置"; return nil },
	})
	if err != nil {
		t.Fatalf("离线危险操作应成功: %v", err)
	}
	if res.Mode != "offline" {
		t.Fatalf("mode=%q want offline", res.Mode)
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("读存档失败: %v", err)
	}
	if st.Name != "已重置" {
		t.Fatalf("name=%q", st.Name)
	}
}

// TestGmApplyOfflineWritesAndPersists 离线写：落盘 + 内存档案表同步（防覆盖）。
func TestGmApplyOfflineWritesAndPersists(t *testing.T) {
	s, dir := newGmApplyFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", Level: 1}); err != nil {
		t.Fatal(err)
	}

	res, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "set_level", AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error { st.Level = 50; return nil },
	})
	if err != nil {
		t.Fatalf("离线写失败: %v", err)
	}
	if res.Mode != "offline" {
		t.Fatalf("mode=%q want offline", res.Mode)
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != 50 {
		t.Fatalf("磁盘等级=%d want 50", st.Level)
	}
	// 内存档案表必须同步，否则下次登录读旧内存又把存档覆盖回旧值。
	if mem := s.PlayerOf(uid); mem == nil || mem.Level != 50 {
		t.Fatalf("内存档案表未同步: %+v", s.PlayerOf(uid))
	}
}

// TestGmApplyNeedsOnlineWhenOfflineForbidden 不允许离线时给出中文错误。
func TestGmApplyNeedsOnlineWhenOfflineForbidden(t *testing.T) {
	s, dir := newGmApplyFixture(t)
	const uid = uint32(100004)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "teleport",
		Fn: func(_ *Server, _ *PlayerActor, _ *PlayerState) error { return nil },
	})
	if !errors.Is(err, errGmNeedOnline) {
		t.Fatalf("err=%v want errGmNeedOnline", err)
	}
}

// TestGmApplyTimeout actor 不消费时超时，不永久阻塞。
func TestGmApplyTimeout(t *testing.T) {
	s, _ := newGmApplyFixture(t)
	const uid = uint32(100005)
	// 只登记 session、不 go Run()：消息入队但无人处理。
	a := NewPlayerActor(&PlayerState{UID: uid, Name: "忙"}, nil)
	s.registerSession(uid, &session{s: s, actor: a})

	start := time.Now()
	_, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "slow", AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, _ *PlayerState) error { return nil },
	})
	if !errors.Is(err, errGmBusy) {
		t.Fatalf("err=%v want errGmBusy", err)
	}
	if el := time.Since(start); el > 2*gmApplyTimeout {
		t.Fatalf("超时保护失效: %v", el)
	}
}

// TestGmApplyAuditsFailure 失败也要留审计（谁在什么时候试图改谁）。
func TestGmApplyAuditsFailure(t *testing.T) {
	s, _ := newGmApplyFixture(t)
	const uid = uint32(100006)
	registerOnline(t, s, uid, &PlayerState{UID: uid, Name: "战斗中"})
	s.registerBattle(uid, &BattleState{Active: true})

	_, _ = s.GM().GmApply(gmApply{
		UID: uid, Op: "set_yuanbao", AllowOffline: true,
		Fn: func(_ *Server, _ *PlayerActor, _ *PlayerState) error { return nil },
	})
	list := s.GM().GmAuditList(10)
	if len(list) == 0 {
		t.Fatal("失败操作也应留审计")
	}
	if list[0].OK {
		t.Fatalf("失败审计的 ok 应为 false: %+v", list[0])
	}
	if list[0].Action != "set_yuanbao" {
		t.Fatalf("action=%q", list[0].Action)
	}
}

// TestGmApplyBackup 危险操作写前备份，响应回显路径。
func TestGmApplyBackup(t *testing.T) {
	s, dir := newGmApplyFixture(t)
	const uid = uint32(100007)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "要备份"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "reset_x", Danger: true, AllowOffline: true, Backup: true,
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error { st.Name = "改过了"; return nil },
	})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if res.Backup == "" {
		t.Fatal("Backup=true 时应回显备份路径")
	}
	if _, err := os.Stat(res.Backup); err != nil {
		t.Fatalf("备份文件不存在: %v", err)
	}
}

// TestDiffBag 背包增量比对：新增/变更/删除三类都要分对。
func TestDiffBag(t *testing.T) {
	before := []BagStack{
		{InstID: 1, CType: "A", Amount: 2, Slot: 1},
		{InstID: 2, CType: "B", Amount: 1, Slot: 2},
	}
	after := []BagStack{
		{InstID: 1, CType: "A", Amount: 5, Slot: 1}, // 数量变 → upd
		{InstID: 3, CType: "C", Amount: 1, Slot: 2}, // 新增 → add
	} // 2 消失 → del
	add, upd, del := DiffBag(before, after)
	if len(add) != 1 || add[0].InstID != 3 {
		t.Fatalf("add=%+v", add)
	}
	if len(upd) != 1 || upd[0].InstID != 1 || upd[0].Amount != 5 {
		t.Fatalf("upd=%+v", upd)
	}
	if len(del) != 1 || del[0] != 2 {
		t.Fatalf("del=%+v", del)
	}
}

// TestGmApplyBagPushDelta 写背包时自动算出 delta 并调推送钩子。
func TestGmApplyBagPushDelta(t *testing.T) {
	s, _ := newGmApplyFixture(t)
	const uid = uint32(100008)
	registerOnline(t, s, uid, &PlayerState{UID: uid, Name: "背包", BagState: BagState{BagSize: 36}})

	var got GmBagDelta
	called := 0
	s.GmPushBagFn = func(_ *PlayerActor, d GmBagDelta) { got = d; called++ }

	_, err := s.GM().GmApply(gmApply{
		UID: uid, Op: "bag_add", AllowOffline: true, Push: []string{"bag"},
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			// 背包写口径（与 handlers.GrantItem 一致）：改 BagStacks 后必须
			// SyncItemTotals() 同步权威总量 st.Items，否则 NormalizeBag 的
			// reconcile 会按旧 Items 把新堆清掉。
			st.BagStacks = append(st.BagStacks, BagStack{InstID: 7, CType: "YP01003", Amount: 3, Slot: 1})
			st.SyncItemTotals()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("失败: %v", err)
	}
	if called != 1 {
		t.Fatalf("背包钩子调用 %d 次 want 1", called)
	}
	if len(got.Add) != 1 || got.Add[0].InstID != 7 {
		t.Fatalf("delta.Add=%+v", got.Add)
	}
}
