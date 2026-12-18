package test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// TestFriendApplyAndAccept 覆盖申请 → 接受的全链路状态变更，并验收
// "确认成功后必须双向写入"这一设计决策：B 接受 A 之后，A 和 B 的 Friends
// 必须**互相**包含对方，否则 A 下次登录读档后好友表缺 B，关系不对称。
//
// 这里直接调 msg.Apply（不走 goroutine）—— 与 brief Step 1 的骨架一致，
// 避免测试主 goroutine 与 actor goroutine 之间做同步等待。"经 channel 投递"
// 的路径由 TestFriendApplyAcceptDelThroughChannels 与 TestFriendHandlersEndToEnd 覆盖。
// 生产路径是 rpc_server_add_friend(548) → FriendApplyOutMsg（投到申请者自己）
// → FriendApplyMsg（投到被申请者），FromName 由申请者在自己 goroutine 里填。
func TestFriendApplyAndAccept(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300001, "a")
	b := newFriendActor(t, 300002, "b")
	w.Register(a)
	w.Register(b)

	// A 申请 B：直接在被申请者 B 的视角 Apply
	am := handlers.FriendApplyMsg{FromUID: a.State.UID, FromName: "a", Message: "hi", World: w, Cfg: cfg}
	am.Apply(b.State, b)

	if got := b.State.FriendRequests[a.State.UID]; got != "a" {
		t.Fatalf("B.FriendRequests[A]=%q want %q", got, "a")
	}
	if _, ok := b.State.Friends[a.State.UID]; ok {
		t.Fatal("申请阶段不应建立好友关系")
	}
	// B 客户端应收到 rpc_client_add_friend_confirm(527) 弹窗
	f, ok := readFrame(t, b)
	if !ok {
		t.Fatal("B 未收到 527 弹窗帧")
	}
	if got := framePID(t, f); got != 527 {
		t.Fatalf("B 帧头 %d，期望 527 (rpc_client_add_friend_confirm)", got)
	}
	// 527 负载必须是 (int32 from_id, string from_name, string msg) —— 验证 PackCall
	// 从 ArgList 下标 2 起打包确实跳过了框架注入的前置槽位，而不是错位。
	pak, err := proto.ParseFPacket(f)
	if err != nil {
		t.Fatalf("解析 527 帧: %v", err)
	}
	if id, _ := pak.ReadInt32(); id != int32(a.State.UID) {
		t.Fatalf("527 from_id=%d want %d", id, a.State.UID)
	}
	if name, _ := pak.ReadString(); name != "a" {
		t.Fatalf("527 from_name=%q want %q", name, "a")
	}
	if msg, _ := pak.ReadString(); msg != "hi" {
		t.Fatalf("527 msg=%q want %q", msg, "hi")
	}
	if left := pak.Len() - pak.Pos(); left != 0 {
		t.Fatalf("527 帧有 %d 字节未消费（槽位错位）", left)
	}

	// B 接受 A
	handlers.FriendAcceptMsg{FromUID: a.State.UID, World: w, Cfg: cfg}.Apply(b.State, b)

	if got := b.State.Friends[a.State.UID]; got != "a" {
		t.Fatalf("B.Friends[A]=%q want %q", got, "a")
	}
	if len(b.State.FriendRequests) != 0 {
		t.Fatalf("接受后 B.FriendRequests 未清空：%v", b.State.FriendRequests)
	}

	// 双向写入的验收点：A 侧的 FriendAddedMsg 是**经 A 的 In channel** 投递的。
	// 这里排空 A 的 In 并 Apply，模拟 A 自己的 actor goroutine 处理它。
	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("A.In 未收到 FriendAddedMsg（双向写入缺失）")
	}
	if got := a.State.Friends[b.State.UID]; got != "b" {
		t.Fatalf("A.Friends[B]=%q want %q（双向写入失败）", got, "b")
	}

	// 双方客户端都应收到 rpc_client_friend_info(537) 好友列表新增行
	if f, ok := readFrame(t, b); !ok {
		t.Fatal("B 未收到 537 好友列表帧")
	} else if got := framePID(t, f); got != 537 {
		t.Fatalf("B 帧头 %d，期望 537 (rpc_client_friend_info)", got)
	} else {
		assertFriendInfoFrame(t, cfg, f, a.State.UID, "a")
	}
	if f, ok := readFrame(t, a); !ok {
		t.Fatal("A 未收到 537 好友列表帧")
	} else if got := framePID(t, f); got != 537 {
		t.Fatalf("A 帧头 %d，期望 537 (rpc_client_friend_info)", got)
	} else {
		assertFriendInfoFrame(t, cfg, f, b.State.UID, "b")
	}
}

// assertFriendInfoFrame 用 proto.UnpackCall 把 537 帧解包回 friend_t，
// 证明 PackCall 的 struct 打包（friend_t 10 字段，含 array:-1 的 relations）与解包对称。
func assertFriendInfoFrame(t *testing.T, cfg *proto.RpcConfig, frame []byte, uid uint32, name string) {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("解析 537 帧: %v", err)
	}
	args, err := proto.UnpackCall(cfg, 537, pak)
	if err != nil {
		t.Fatalf("UnpackCall 537: %v", err)
	}
	if len(args) != 1 {
		t.Fatalf("537 解包出 %d 个参数，期望 1（friend_t）", len(args))
	}
	info, ok := args[0].(map[string]interface{})
	if !ok {
		t.Fatalf("537 首个参数不是 friend_t map：%T", args[0])
	}
	if got := info["uid"]; got != int32(uid) {
		t.Fatalf("537 friend_t.uid=%v want %d", got, uid)
	}
	if got := info["name"]; got != name {
		t.Fatalf("537 friend_t.name=%v want %q", got, name)
	}
}

// TestFriendAcceptWithoutApply 覆盖"B 没收到 A 的申请也接受了"。
// 语义：**仍然建立好友关系**。理由见 handlers/friend.go 文件头 —— 客户端不止有
// "有人申请我"这一条入口，玩家列表 / 摊位 / 排行榜的"加好友"按钮（panel/friend/
// friend_info_panel.lua.dec:23、panel/stall/stall_buy_panel.lua.dec:94）直接调
// rpc_server_add_friend，服务端无法保证 FriendRequests 里一定有记录。
func TestFriendAcceptWithoutApply(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300011, "a")
	b := newFriendActor(t, 300012, "b")
	w.Register(a)
	w.Register(b)

	handlers.FriendAcceptMsg{FromUID: a.State.UID, World: w, Cfg: cfg}.Apply(b.State, b)

	if got := b.State.Friends[a.State.UID]; got != "a" {
		t.Fatalf("B.Friends[A]=%q want %q（无申请记录也应建立关系）", got, "a")
	}
	if len(b.State.FriendRequests) != 0 {
		t.Fatalf("B.FriendRequests 应为空：%v", b.State.FriendRequests)
	}
	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("A.In 未收到 FriendAddedMsg")
	}
	if got := a.State.Friends[b.State.UID]; got != "b" {
		t.Fatalf("A.Friends[B]=%q want %q", got, "b")
	}
}

// TestFriendDelMutual 覆盖删除的双向性：B 删 A 之后，**双方**的 Friends 都必须
// 不含对方，且双方客户端都收到 rpc_client_del_friend(529)。
func TestFriendDelMutual(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300021, "a")
	b := newFriendActor(t, 300022, "b")
	w.Register(a)
	w.Register(b)

	// 先建立双向好友
	handlers.FriendAcceptMsg{FromUID: a.State.UID, World: w, Cfg: cfg}.Apply(b.State, b)
	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("A.In 未收到 FriendAddedMsg")
	}
	if _, ok := b.State.Friends[a.State.UID]; !ok {
		t.Fatal("前置：B.Friends 缺 A")
	}
	if _, ok := a.State.Friends[b.State.UID]; !ok {
		t.Fatal("前置：A.Friends 缺 B")
	}
	// 吃掉接受阶段产生的两帧 537（B 自己的 + A 的），否则下面读到的不是 529
	if f, ok := readFrame(t, b); !ok {
		t.Fatal("B 未收到接受阶段的 537")
	} else if got := framePID(t, f); got != 537 {
		t.Fatalf("B 帧头 %d，期望 537", got)
	}
	if f, ok := readFrame(t, a); !ok {
		t.Fatal("A 未收到接受阶段的 537")
	} else if got := framePID(t, f); got != 537 {
		t.Fatalf("A 帧头 %d，期望 537", got)
	}

	// B 删除 A
	handlers.FriendDelMsg{TargetUID: a.State.UID, World: w, Cfg: cfg}.Apply(b.State, b)

	if _, ok := b.State.Friends[a.State.UID]; ok {
		t.Fatal("B 删除后 Friends 仍含 A")
	}
	if f, ok := readFrame(t, b); !ok {
		t.Fatal("B 未收到 529 删除推送")
	} else if got := framePID(t, f); got != 529 {
		t.Fatalf("B 帧头 %d，期望 529 (rpc_client_del_friend)", got)
	}

	// A 侧经 FriendDeletedMsg 补齐
	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("A.In 未收到 FriendDeletedMsg（删除单向化）")
	}
	if _, ok := a.State.Friends[b.State.UID]; ok {
		t.Fatalf("A 侧未同步删除，Friends=%v", a.State.Friends)
	}
	if f, ok := readFrame(t, a); !ok {
		t.Fatal("A 未收到 529 删除推送")
	} else if got := framePID(t, f); got != 529 {
		t.Fatalf("A 帧头 %d，期望 529 (rpc_client_del_friend)", got)
	}
}

// TestFriendRejectClearsRequest 覆盖拒绝路径：清除待答复申请，且**不**建立好友关系。
func TestFriendRejectClearsRequest(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300031, "a")
	b := newFriendActor(t, 300032, "b")
	w.Register(a)
	w.Register(b)

	handlers.FriendApplyMsg{FromUID: a.State.UID, FromName: "a", Message: "m", World: w, Cfg: cfg}.Apply(b.State, b)
	_, ok := readFrame(t, b) // 吃掉 527 弹窗
	if !ok {
		t.Fatal("B 未收到 527 弹窗帧")
	}
	handlers.FriendRejectMsg{FromUID: a.State.UID, World: w, Cfg: cfg}.Apply(b.State, b)

	if len(b.State.FriendRequests) != 0 {
		t.Fatalf("拒绝后 B.FriendRequests 未清空：%v", b.State.FriendRequests)
	}
	if len(b.State.Friends) != 0 {
		t.Fatalf("拒绝不应建立好友关系：%v", b.State.Friends)
	}
	if _, ok := a.State.Friends[b.State.UID]; ok {
		t.Fatalf("拒绝不应让 A 侧出现 B：%v", a.State.Friends)
	}
	select {
	case m := <-a.In:
		t.Fatalf("拒绝不应给 A 投递任何 msg，却收到 %T", m)
	default:
	}
}

// TestFriendApplyAcceptDelThroughChannels 覆盖**真实 channel 投递**路径：
// msg 由 handler 塞进 actor 的 In，由 PlayerActor.Run 在自己的 goroutine 里
// 串行 Apply。状态回读用 friendPeek（在 actor goroutine 内读 State，channel 回传
// 建立 happens-before），避免测试主 goroutine 直读共享 map 触发 -race。
func TestFriendApplyAcceptDelThroughChannels(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300041, "a")
	b := newFriendActor(t, 300042, "b")
	w.Register(a)
	w.Register(b)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Run() }()
	go func() { defer wg.Done(); b.Run() }()
	defer func() {
		a.Close()
		b.Close()
		wg.Wait()
	}()

	// 阶段 1：申请 → B 的 FriendRequests 出现 A（正向断言，先证明 msg 真的被处理过）
	b.In <- handlers.FriendApplyMsg{FromUID: a.State.UID, FromName: "a", Message: "m", World: w, Cfg: cfg}
	if s := peekUntil(t, b, func(s friendSnapshot) bool { return s.requests[a.State.UID] != "" }); s.requests[a.State.UID] != "a" {
		t.Fatalf("B.FriendRequests[A]=%q want %q", s.requests[a.State.UID], "a")
	}

	// 阶段 2：接受 → 双方 Friends 互相出现（双向写入都经各自 goroutine）
	b.In <- handlers.FriendAcceptMsg{FromUID: a.State.UID, World: w, Cfg: cfg}
	peekUntil(t, b, func(s friendSnapshot) bool { return s.friends[a.State.UID] == "a" })
	peekUntil(t, a, func(s friendSnapshot) bool { return s.friends[b.State.UID] == "b" })

	// 阶段 3：删除 → 双方 Friends 都清空（阶段 2 已证明非空，这里不是空断言假绿）
	b.In <- handlers.FriendDelMsg{TargetUID: a.State.UID, World: w, Cfg: cfg}
	peekUntil(t, b, func(s friendSnapshot) bool { return len(s.friends) == 0 && len(s.requests) == 0 })
	peekUntil(t, a, func(s friendSnapshot) bool { return len(s.friends) == 0 && len(s.requests) == 0 })
}

// TestFriendHandlersEndToEnd 走真实 handler 入口：dispatch[fid].Handle 解析 UnpackCall
// 的 args、post 到自己的 In，再由 actor goroutine 串行 Apply。
// args 形状与 proto.UnpackCall 的输出一致（548/551 各 1 个 int32，549 两个 int32）。
func TestFriendHandlersEndToEnd(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := newFriendActor(t, 300051, "a")
	b := newFriendActor(t, 300052, "b")
	w.Register(a)
	w.Register(b)
	fs := &handlers.FriendService{World: w, Cfg: cfg}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, fs)

	fidAdd := cfg.ByName("rpc_server_add_friend").ID
	fidConfirm := cfg.ByName("rpc_server_add_friend_confirm").ID
	fidDel := cfg.ByName("rpc_server_del_friend").ID
	if _, ok := dispatch[fidAdd]; !ok {
		t.Fatal("dispatch 缺 rpc_server_add_friend")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Run() }()
	go func() { defer wg.Done(); b.Run() }()
	defer func() {
		a.Close()
		b.Close()
		wg.Wait()
	}()

	// A 申请 B（548：args[0] = 目标 uid）
	dispatch[fidAdd].Handle(a, []interface{}{int32(b.State.UID)})
	if s := peekUntil(t, b, func(s friendSnapshot) bool { return s.requests[a.State.UID] != "" }); s.requests[a.State.UID] != "a" {
		t.Fatalf("handler 路径：B.FriendRequests[A]=%q want %q", s.requests[a.State.UID], "a")
	}

	// B 接受（549：decision=1）→ 双方 Friends 互相出现
	dispatch[fidConfirm].Handle(b, []interface{}{int32(a.State.UID), int32(1)})
	peekUntil(t, b, func(s friendSnapshot) bool { return s.friends[a.State.UID] == "a" })
	peekUntil(t, a, func(s friendSnapshot) bool { return s.friends[b.State.UID] == "b" })

	// B 删除 A（551：args[0] = 被删好友 uid）→ 双方 Friends 都清空
	dispatch[fidDel].Handle(b, []interface{}{int32(a.State.UID)})
	peekUntil(t, b, func(s friendSnapshot) bool { return len(s.friends) == 0 && len(s.requests) == 0 })
	peekUntil(t, a, func(s friendSnapshot) bool { return len(s.friends) == 0 && len(s.requests) == 0 })
}

// TestRegisterFriendHandlers 锁定 dispatch 表的绑定：十七条 C2S 入口必须在，
// S2C 出口不得进表。
func TestRegisterFriendHandlers(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{World: fs2server.NewWorld(), Cfg: cfg})

	if len(dispatch) != 17 {
		t.Fatalf("dispatch 表有 %d 条，期望 17：%v", len(dispatch), dispatchIDs(dispatch))
	}
	for _, name := range []string{
		"rpc_server_add_friend", "rpc_server_add_friend_confirm", "rpc_server_del_friend",
		"rpc_server_query_friend", "rpc_server_friend_query_info",
		"rpc_server_friend_message", "rpc_server_msg_fetch", "rpc_server_friend_comment",
		"rpc_server_new_section", "rpc_server_change_section_name",
		"rpc_server_del_section", "rpc_server_move_friend",
		"rpc_server_friend_profile", "rpc_server_friend_config_set",
		"rpc_server_friend_auth_confirm", "rpc_server_friend_forbidmsg",
		"rpc_server_friend_state",
	} {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		if _, ok := dispatch[fi.ID]; !ok {
			t.Fatalf("C2S 入口 %s(%d) 未注册", name, fi.ID)
		}
	}
	// S2C 出口：服务端发送，不进 dispatch 表
	for _, name := range []string{"rpc_client_add_friend_confirm", "rpc_client_del_friend", "rpc_client_friend_info", "rpc_client_friend_detail_info"} {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		if _, ok := dispatch[fi.ID]; ok {
			t.Fatalf("S2C 出口 %s(%d) 不应进 dispatch 表", name, fi.ID)
		}
	}
	// rpc_server_query_friend(565) 已实现：队伍面板点昵称（logic.show_info）
	// 走的就是它，只登记不实现 = 点昵称无反应（真机问题）。
	if fi := cfg.ByName("rpc_server_query_friend"); fi != nil {
		if _, ok := dispatch[fi.ID]; !ok {
			t.Fatalf("rpc_server_query_friend(%d) 已实现，必须注册", fi.ID)
		}
	}
}

// newFriendActor 构造一个带 In/Out 缓冲的 actor；不启动 Run（由具体测试决定）。
func newFriendActor(t *testing.T, uid uint32, name string) *fs2server.PlayerActor {
	t.Helper()
	return &fs2server.PlayerActor{
		UID:   uid,
		State: &fs2server.PlayerState{UID: uid, Name: name},
		In:    make(chan fs2server.Msg, 10),
		Out:   make(chan []byte, 10),
	}
}

func loadFriendCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	for _, name := range []string{
		"rpc_server_add_friend", "rpc_server_add_friend_confirm", "rpc_server_del_friend",
		"rpc_client_add_friend_confirm", "rpc_client_del_friend", "rpc_client_friend_info",
	} {
		if cfg.ByName(name) == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
	}
	return cfg
}

// friendSnapshot 是 actor goroutine 内读出的好友状态副本。
type friendSnapshot struct {
	friends  map[uint32]string
	requests map[uint32]string
}

// friendPeek 在 actor goroutine 内读 Friends/FriendRequests 并回传副本。
// 与 actor_test.go 的 peekMsg 同一模式：channel 回传建立 happens-before。
type friendPeek struct{ result chan friendSnapshot }

func (m friendPeek) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	m.result <- friendSnapshot{friends: copyFriendMap(st.Friends), requests: copyFriendMap(st.FriendRequests)}
}

func copyFriendMap(in map[uint32]string) map[uint32]string {
	out := make(map[uint32]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// peekUntil 反复投递 friendPeek 直到快照满足 want。
// 前置 msg 往往由**另一个 actor 的 goroutine** 投递，测试主 goroutine 直接塞 peek
// 会与它抢顺序，因此必须重试到条件满足（每次重试都是 actor goroutine 的真实一趟）。
// 断言条件请写成正向（如 friends[A]=="a"），否则会在初始空状态上假绿。
func peekUntil(t *testing.T, a *fs2server.PlayerActor, want func(friendSnapshot) bool) friendSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		ch := make(chan friendSnapshot, 1)
		a.In <- friendPeek{result: ch}
		snap := <-ch
		if want(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待好友状态超时，最后一次快照 friends=%v requests=%v", snap.friends, snap.requests)
		}
		time.Sleep(250 * time.Microsecond)
	}
}

func dispatchIDs(hs map[int]handlers.Handler) []int {
	out := make([]int, 0, len(hs))
	for id := range hs {
		out = append(out, id)
	}
	return out
}
