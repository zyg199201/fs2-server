package fs2server

// gmsnapshot_internal_test.go —— 在线角色快照（深拷贝）断言。
//
// 为什么必须深拷贝：*PlayerState 的 map/slice 由该玩家 actor goroutine 独占，
// HTTP goroutine 直接读会与 actor 写入并发，Go 的并发 map 读写是 fatal error，
// 整个服务端进程会崩（不是"读到旧值"这么轻）。

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// TestDeepCopyPlayerStateIsIndependent 改副本不能影响原状态（map 与 slice 都要独立）。
func TestDeepCopyPlayerStateIsIndependent(t *testing.T) {
	st := &PlayerState{
		UID:        1,
		Name:       "重明",
		Attrs:      map[string]uint64{"iAttack": 10},
		BagState:   BagState{BagStacks: []BagStack{{CType: "YP01003", Amount: 2}}},
		FabaoState: FabaoState{FabaoList: []FabaoInstance{{FabaoID: 7, Name: "番天印"}}},
		FriendState: FriendState{
			Friends: map[uint32]string{2: "昆仑道友"},
		},
		ShajieState: ShajieState{
			ShajieRepairKilled: []string{"q|k"},
			ShajieCounters:     map[string]int32{"bdqs_civil_saved": 1},
		},
		SceneState: SceneState{SceneID: 1001, PosX: 10, PosY: 20},
	}
	cp := DeepCopyPlayerState(st)
	if cp == nil {
		t.Fatal("DeepCopyPlayerState 返回 nil")
	}
	if len(cp.FabaoList) != 1 || cp.FabaoList[0].FabaoID != 7 ||
		cp.Friends[2] != "昆仑道友" || cp.ShajieCounters["bdqs_civil_saved"] != 1 ||
		cp.SceneID != 1001 || cp.PosX != 10 || cp.PosY != 20 {
		t.Fatalf("子状态字段未随深拷贝保留: %+v", cp)
	}
	cp.Attrs["iAttack"] = 99
	cp.BagStacks[0].Amount = 7
	cp.FabaoList[0].Name = "改"
	cp.Friends[2] = "改"
	cp.ShajieRepairKilled[0] = "改"
	cp.ShajieCounters["bdqs_civil_saved"] = 9
	if st.Attrs["iAttack"] != 10 {
		t.Fatalf("map 共享了底层数据: %v", st.Attrs)
	}
	if st.BagStacks[0].Amount != 2 {
		t.Fatalf("slice 共享了底层数据: %v", st.BagStacks)
	}
	if st.FabaoList[0].Name != "番天印" || st.Friends[2] != "昆仑道友" ||
		st.ShajieRepairKilled[0] != "q|k" || st.ShajieCounters["bdqs_civil_saved"] != 1 {
		t.Fatalf("子状态 map/slice 与原状态共享底层数据: %+v", st)
	}
}

// TestGmSnapshotOfflineLoadsFromDisk 离线角色直接读存档。
func TestGmSnapshotOfflineLoadsFromDisk(t *testing.T) {
	dir := t.TempDir()
	const uid = uint32(100004)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线", Level: 3}); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir},
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	cp, err := s.GM().GmSnapshot(uid, time.Second)
	if err != nil {
		t.Fatalf("快照失败: %v", err)
	}
	if cp.Name != "离线" || cp.Level != 3 {
		t.Fatalf("快照内容不符: %+v", cp)
	}
}

// TestGmSnapshotMissingPlayer 角色不存在时报错（不 panic）。
func TestGmSnapshotMissingPlayer(t *testing.T) {
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: t.TempDir()},
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	if _, err := s.GM().GmSnapshot(999999, time.Second); err == nil {
		t.Fatal("不存在的角色应返回错误")
	}
}

// TestGmSnapshotTimeoutReturnsError actor 不消费消息时超时返回错误，不能永久阻塞。
func TestGmSnapshotTimeoutReturnsError(t *testing.T) {
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir},
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	const uid = uint32(100003)
	st := &PlayerState{UID: uid, Name: "在线但不消费"}
	a := NewPlayerActor(st, nil)
	// 故意不 go a.Run()：消息进缓冲但无人处理 → 必须超时。
	s.registerSession(uid, &session{s: s, actor: a})

	start := time.Now()
	_, err := s.GM().GmSnapshot(uid, 120*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("actor 不消费时应超时返回错误")
	}
	if elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("超时时长异常: %v", elapsed)
	}
}

// TestGmSnapshotOnlineFromActor 在线角色经 actor 取到副本，且副本与 actor 状态隔离。
func TestGmSnapshotOnlineFromActor(t *testing.T) {
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir},
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	const uid = uint32(100003)
	st := &PlayerState{UID: uid, Name: "在线", Level: 9, Attrs: map[string]uint64{"iAttack": 5}}
	a := NewPlayerActor(st, nil)
	go a.Run()
	t.Cleanup(a.Close)
	s.registerSession(uid, &session{s: s, actor: a})

	cp, err := s.GM().GmSnapshot(uid, time.Second)
	if err != nil {
		t.Fatalf("在线快照失败: %v", err)
	}
	if cp.Name != "在线" || cp.Level != 9 {
		t.Fatalf("快照内容不符: %+v", cp)
	}
	cp.Attrs["iAttack"] = 777
	if a.State.Attrs["iAttack"] != 5 {
		t.Fatalf("快照与 actor 状态共享底层数据: %v", a.State.Attrs)
	}
}
