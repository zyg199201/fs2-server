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

// 本文件覆盖 P4 交易层：玩家对玩家交易（trade.go）、摆摊（stall.go）
// 与交易行（handlers/stall.go）的 dispatch 注册守卫。
//
// 断言纪律（防假绿）：
//   - 交易的核心验收点是"回滚"与"结算"两条对立语义，因此每个用例都先断言
//     正向状态（挂了物 / 库存真的少了），再断言终态，避免在初始空状态上假绿。
//   - 库存/现金的读回统一走 tradePeek（在 actor goroutine 内读 PlayerState 并
//     channel 回传副本），与 test/friend_test.go 的 friendPeek 同一模式。

const (
	tradeItemA = "ZH00103" // 双方共享的物品 id（客户端 item_info.id 的服务端键）
	tradeItemB = "ZH00104"
	tradeID    = int32(7) // 客户端 trade_id；实测由**服务端**签发（662 的 init_variable 赋值），
	//   handler 原样透传、不校验，测试里只是个占位常量
	tradePeer   = int32(1) // rpc_server_trade_respone(678) 的 decision：1 接受
	tradeRefuse = int32(2) // 2 拒绝（与好友 549 的 1/2 同一惯例）
)

// newTradeActor 构造一个带 In/Out 缓冲的 actor；不启动 Run（由具体测试决定）。
// Out 必须非 nil：交易层要往 Out 推 S2C 帧（662/663/665/669），
// handlers.Send 在 Out 为 nil 时直接报错返回，测试就读不到帧了。
func newTradeActor(t *testing.T, uid uint32, name string) *fs2server.PlayerActor {
	t.Helper()
	return &fs2server.PlayerActor{
		UID:   uid,
		State: &fs2server.PlayerState{UID: uid, Name: name},
		In:    make(chan fs2server.Msg, 64),
		Out:   make(chan []byte, 64),
	}
}

func loadTradeCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	// 这三个是交易层要发的 S2C 出口，rpc.cfg 缺一条即布局对不上，直接失败。
	for _, name := range []string{
		"rpc_client_trade_begin", "rpc_client_trade_close", "rpc_client_trade_offer",
		"rpc_client_trade_takeoff", "rpc_server_trade_respone",
	} {
		if cfg.ByName(name) == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
	}
	return cfg
}

// tradeSnapshot 是 actor goroutine 内读出的库存/现金副本。
type tradeSnapshot struct {
	items map[string]uint32
	cash  uint64
}

type tradePeek struct{ result chan tradeSnapshot }

func (m tradePeek) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	items := make(map[string]uint32, len(st.Items))
	for k, v := range st.Items {
		items[k] = v
	}
	m.result <- tradeSnapshot{items: items, cash: st.Cash}
}

// peekTradeUntil 反复投递 tradePeek 直到快照满足 want。
// 前置 msg 往往由**另一个 goroutine** 投递，测试主 goroutine 直接塞 peek
// 会与它抢顺序，因此必须重试到条件满足。
func peekTradeUntil(t *testing.T, a *fs2server.PlayerActor, want func(tradeSnapshot) bool) tradeSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		ch := make(chan tradeSnapshot, 1)
		a.In <- tradePeek{result: ch}
		snap := <-ch
		if want(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待交易状态超时，最后一次快照 items=%v cash=%d", snap.items, snap.cash)
		}
		time.Sleep(250 * time.Microsecond)
	}
}

// readFrameAny 读一帧并带超时：actor 的 goroutine 是并发投递的，
// chat_test.go 的 readFrame 是非阻塞单次读，在并发用例上会读到空。
func readFrameAny(t *testing.T, a *fs2server.PlayerActor, timeout time.Duration) ([]byte, bool) {
	t.Helper()
	ch := make(chan []byte, 1)
	go func() {
		select {
		case f := <-a.Out:
			ch <- f
		default:
			ch <- nil
		}
	}()
	select {
	case f := <-ch:
		return f, f != nil
	case <-time.After(timeout):
		return nil, false
	}
}

// readFrameFID 从 actor 的 Out 缓冲里扫出指定 fid 的帧，读过的其它帧丢弃。
//
// 交易层现在会在 677 收到时就先发 662 开双方面板（trade.go 的 Request），
// 所以 Out 缓冲里的顺序是 [662, 662, …, 语义帧]。chat_test.go 的 readFrame 是
// 非阻塞单次读，会先读到 662 而漏掉要验的那帧，因此这里循环读直到命中 want。
// 上限 60 次 × 20ms ≈ 1.2s，足够覆盖一个用例的全部帧。
//
// 空轮询（actor goroutine 还没把帧投进 Out）必须 continue 而不是 return：
// readFrameAny 是"抢跑判空"的非阻塞读，帧晚到几百微秒很常见，一次空读就
// 放弃会让整个 1.2s 预算形同虚设（S0 门禁期间实测到的偶发 FAIL 根因）。
func readFrameFID(t *testing.T, a *fs2server.PlayerActor, want int) ([]byte, bool) {
	t.Helper()
	for i := 0; i < 60; i++ {
		f, ok := readFrameAny(t, a, 20*time.Millisecond)
		if !ok {
			continue // 帧未到：继续轮询（循环有界，不会死等）
		}
		if int(framePID(t, f)) == want {
			return f, true
		}
	}
	return nil, false
}

// TestTradeBothAgree 是结算语义的正向用例：
// A 挂 ZH00103×5，B 挂 ZH00104×2，双方 Agree 后**双向**扣/收，
// 且双方各收到一帧 663 rpc_client_trade_close。
func TestTradeBothAgree(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400001, "a")
	b := newTradeActor(t, 400002, "b")
	a.State.Items = map[string]uint32{tradeItemA: 10}
	b.State.Items = map[string]uint32{tradeItemB: 10}
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	if !tm.Request(a.State.UID, b.State.UID) {
		t.Fatal("A 发起交易被拒")
	}
	if !tm.Respond(b.State.UID, a.State.UID, true) {
		t.Fatal("B 接受交易被拒")
	}
	if !tm.OfferItems(a.State.UID, b.State.UID, map[string]uint32{tradeItemA: 5}) {
		t.Fatal("A 挂物被拒")
	}
	if !tm.OfferItems(b.State.UID, a.State.UID, map[string]uint32{tradeItemB: 2}) {
		t.Fatal("B 挂物被拒")
	}

	if !tm.Agree(a.State.UID, b.State.UID) {
		t.Fatal("A 同意被拒")
	}
	if !tm.Agree(b.State.UID, a.State.UID) {
		t.Fatal("B 同意被拒（双方都应能 Agree）")
	}

	// 双方各收到一条 TradeSettleMsg，在自己 goroutine 内结算
	for name, act := range map[string]*fs2server.PlayerActor{"A": a, "B": b} {
		select {
		case m := <-act.In:
			m.Apply(act.State, act)
		default:
			t.Fatalf("%s.In 未收到 TradeSettleMsg", name)
		}
	}

	// A：ZH00103 少 5、ZH00104 多 2
	if got := a.State.Items[tradeItemA]; got != 5 {
		t.Fatalf("A 的 %s=%d want 5（应扣 5）", tradeItemA, got)
	}
	if got := a.State.Items[tradeItemB]; got != 2 {
		t.Fatalf("A 的 %s=%d want 2（应收 2）", tradeItemB, got)
	}
	// B 对称
	if got := b.State.Items[tradeItemB]; got != 8 {
		t.Fatalf("B 的 %s=%d want 8（应扣 2）", tradeItemB, got)
	}
	if got := b.State.Items[tradeItemA]; got != 5 {
		t.Fatalf("B 的 %s=%d want 5（应收 5）", tradeItemA, got)
	}

	// 双方各收到一帧 663
	for name, act := range map[string]*fs2server.PlayerActor{"A": a, "B": b} {
		f, ok := readFrameFID(t, act, 663)
		if !ok {
			t.Fatalf("%s 未收到 663 帧", name)
		}
		if got := framePID(t, f); got != 663 {
			t.Fatalf("%s 帧头 %d，期望 663 (rpc_client_trade_close)", name, got)
		}
	}
}

// TestTradeMoneySettle 覆盖挂钱方向的结算：钱走 PlayerState.Cash，
// 不是 Yuanbao（点券）。
func TestTradeMoneySettle(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400011, "a")
	b := newTradeActor(t, 400012, "b")
	a.State.Cash = 1000
	b.State.Items = map[string]uint32{tradeItemB: 3}
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	tm.Request(a.State.UID, b.State.UID)
	tm.Respond(b.State.UID, a.State.UID, true)
	if !tm.OfferMoney(a.State.UID, b.State.UID, 400) {
		t.Fatal("A 挂钱被拒")
	}
	if !tm.OfferItems(b.State.UID, a.State.UID, map[string]uint32{tradeItemB: 1}) {
		t.Fatal("B 挂物被拒")
	}
	tm.Agree(a.State.UID, b.State.UID)
	tm.Agree(b.State.UID, a.State.UID)

	for name, act := range map[string]*fs2server.PlayerActor{"A": a, "B": b} {
		select {
		case m := <-act.In:
			m.Apply(act.State, act)
		default:
			t.Fatalf("%s.In 未收到 TradeSettleMsg", name)
		}
	}
	if got := a.State.Cash; got != 600 {
		t.Fatalf("A 现金=%d want 600（挂出 400）", got)
	}
	if got := b.State.Cash; got != 400 {
		t.Fatalf("B 现金=%d want 400（收到 400）", got)
	}
	if got := a.State.Items[tradeItemB]; got != 1 {
		t.Fatalf("A 的 %s=%d want 1", tradeItemB, got)
	}
	if got := b.State.Items[tradeItemB]; got != 2 {
		t.Fatalf("B 的 %s=%d want 2", tradeItemB, got)
	}
}

// TestTradeOneBackOut 是"回滚"验收点：任一方 Close，整场回滚，
// 双方库存**全部**保持原状（不能只断言 Close 返回 true）。
func TestTradeOneBackOut(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400021, "a")
	b := newTradeActor(t, 400022, "b")
	a.State.Items = map[string]uint32{tradeItemA: 10, tradeItemB: 4}
	b.State.Items = map[string]uint32{tradeItemB: 10}
	a.State.Cash = 500
	b.State.Cash = 700
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	tm.Request(a.State.UID, b.State.UID)
	tm.Respond(b.State.UID, a.State.UID, true)
	if !tm.OfferItems(a.State.UID, b.State.UID, map[string]uint32{tradeItemA: 3}) {
		t.Fatal("A 挂物被拒")
	}
	if !tm.OfferMoney(a.State.UID, b.State.UID, 200) {
		t.Fatal("A 挂钱被拒")
	}

	if !tm.Close(b.State.UID, a.State.UID) {
		t.Fatal("B 收摊（Close）被拒")
	}

	// 回滚：双方库存与现金都不动
	for name, act := range map[string]*fs2server.PlayerActor{"A": a, "B": b} {
		select {
		case m := <-act.In:
			m.Apply(act.State, act)
		default:
			t.Fatalf("%s.In 未收到回滚消息", name)
		}
	}
	if got := a.State.Items[tradeItemA]; got != 10 {
		t.Fatalf("回滚后 A 的 %s=%d want 10（不应扣）", tradeItemA, got)
	}
	if _, ok := a.State.Items[tradeItemB]; !ok {
		t.Fatal("回滚后 A 的库存表被改写")
	}
	if got := a.State.Cash; got != 500 {
		t.Fatalf("回滚后 A 现金=%d want 500", got)
	}
	if got := b.State.Items[tradeItemB]; got != 10 {
		t.Fatalf("回滚后 B 的 %s=%d want 10", tradeItemB, got)
	}
	if got := b.State.Cash; got != 700 {
		t.Fatalf("回滚后 B 现金=%d want 700", got)
	}
}

// TestTradeOfferItemsInsufficient 挂超库存必须被拒绝，且 session 内**没有**该 offer。
// 返回的 session 里查不到挂出的物品，才算真拒绝（不是"记下了但结算时再失败"）。
func TestTradeOfferItemsInsufficient(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400031, "a")
	b := newTradeActor(t, 400032, "b")
	a.State.Items = map[string]uint32{tradeItemA: 2}
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	tm.Request(a.State.UID, b.State.UID)
	tm.Respond(b.State.UID, a.State.UID, true)
	if tm.OfferItems(a.State.UID, b.State.UID, map[string]uint32{tradeItemA: 9}) {
		t.Fatal("超库存挂物未被拒绝")
	}
	s := tm.SessionOf(a.State.UID)
	if s == nil {
		t.Fatal("拒绝挂物后 session 不应被销毁")
	}
	if got := s.AItems[tradeItemA]; got != 0 {
		t.Fatalf("session 内记了 %s=%d，应为 0（拒绝要整笔丢弃）", tradeItemA, got)
	}
	// 库存本身不受影响
	if got := a.State.Items[tradeItemA]; got != 2 {
		t.Fatalf("拒绝挂物后库存变了：%d want 2", got)
	}
	// 拒绝要给挂单方发 666 rpc_client_trade_offer_failure
	f, ok := readFrameFID(t, a, 666)
	if !ok {
		t.Fatal("A 未收到 666 挂物失败帧")
	}
	if got := framePID(t, f); got != 666 {
		t.Fatalf("A 帧头 %d，期望 666 (rpc_client_trade_offer_failure)", got)
	}
}

// TestTradeSecondSessionRejected 一个 uid 同一时刻只能在一个 session 里。
func TestTradeSecondSessionRejected(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400041, "a")
	b := newTradeActor(t, 400042, "b")
	c := newTradeActor(t, 400043, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	tm := fs2server.NewTradeManager(w, cfg)

	if !tm.Request(a.State.UID, b.State.UID) {
		t.Fatal("A→B 发起被拒")
	}
	if !tm.Respond(b.State.UID, a.State.UID, true) {
		t.Fatal("B 接受被拒")
	}
	// A 已在交易里：不能再发起新的一场
	if tm.Request(a.State.UID, c.State.UID) {
		t.Fatal("A 已在 session 中却发起了第二场")
	}
	// C 也不能加入 A 已在的 session
	if tm.Respond(a.State.UID, c.State.UID, true) {
		t.Fatal("A 已在 session 中却接受了第二场")
	}
}

// TestTradeOfferMoneyAndTakeOff 挂钱后撤回：对方收到 669，且本方 offer 归零。
func TestTradeOfferMoneyAndTakeOff(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400051, "a")
	b := newTradeActor(t, 400052, "b")
	a.State.Cash = 900
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	tm.Request(a.State.UID, b.State.UID)
	tm.Respond(b.State.UID, a.State.UID, true)
	if !tm.OfferMoney(a.State.UID, b.State.UID, 300) {
		t.Fatal("A 挂钱被拒")
	}
	s := tm.SessionOf(a.State.UID)
	if s == nil || s.AMoney != 300 {
		t.Fatalf("挂钱后 session.AMoney=%v want 300", s)
	}
	// 667 rpc_client_trade_offer_money 应推到 B（对方视角"你挂了钱"）
	if f, ok := readFrameFID(t, b, 667); !ok {
		t.Fatal("B 未收到 667 帧")
	} else if got := framePID(t, f); got != 667 {
		t.Fatalf("B 帧头 %d，期望 667 (rpc_client_trade_offer_money)", got)
	}

	if !tm.TakeOff(a.State.UID, b.State.UID, fs2server.TradeMoneyID, 300) {
		t.Fatal("A 撤回挂钱被拒")
	}
	s = tm.SessionOf(a.State.UID)
	if s == nil || s.AMoney != 0 {
		t.Fatalf("撤回后 session.AMoney=%v want 0", s)
	}
	// 对方收到 669 rpc_client_trade_takeoff
	if f, ok := readFrameFID(t, b, 669); !ok {
		t.Fatal("B 未收到 669 帧")
	} else if got := framePID(t, f); got != 669 {
		t.Fatalf("B 帧头 %d，期望 669 (rpc_client_trade_takeoff)", got)
	}
	// 现金未被扣
	if got := a.State.Cash; got != 900 {
		t.Fatalf("撤回后 A 现金=%d want 900", got)
	}
}

// TestTradeRespondReject 拒绝应答：发起方应收到 663（交易结束），不产生 session。
func TestTradeRespondReject(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400061, "a")
	b := newTradeActor(t, 400062, "b")
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	if !tm.Request(a.State.UID, b.State.UID) {
		t.Fatal("A 发起被拒")
	}
	if !tm.Respond(b.State.UID, a.State.UID, false) {
		t.Fatal("B 拒绝应答返回 false（拒绝也是有效应答）")
	}
	if tm.SessionOf(a.State.UID) != nil {
		t.Fatal("被拒绝后不应残留 session")
	}
	// A 的 Out 里先有 662（Request 建会话就开双方面板），必须按 fid 过滤到 663
	f, ok := readFrameFID(t, a, 663)
	if !ok {
		t.Fatal("A 未收到 663（交易结束）")
	}
	if got := framePID(t, f); got != 663 {
		t.Fatalf("A 帧头 %d，期望 663", got)
	}
}

// TestTradeThroughChannels 走真实 actor goroutine 的并发路径：
// 结算必须发生在**各自 actor 的 goroutine** 内（zero-parallel-lock 纪律），
// 这里由 PlayerActor.Run 消费 In，用 tradePeek 回读状态。
func TestTradeThroughChannels(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400071, "a")
	b := newTradeActor(t, 400072, "b")
	a.State.Items = map[string]uint32{tradeItemA: 10}
	b.State.Items = map[string]uint32{tradeItemB: 10}
	w.Register(a)
	w.Register(b)
	tm := fs2server.NewTradeManager(w, cfg)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Run() }()
	go func() { defer wg.Done(); b.Run() }()
	defer func() {
		a.Close()
		b.Close()
		wg.Wait()
	}()

	tm.Request(a.State.UID, b.State.UID)
	tm.Respond(b.State.UID, a.State.UID, true)
	tm.OfferItems(a.State.UID, b.State.UID, map[string]uint32{tradeItemA: 5})
	tm.OfferItems(b.State.UID, a.State.UID, map[string]uint32{tradeItemB: 2})
	tm.Agree(a.State.UID, b.State.UID)
	tm.Agree(b.State.UID, a.State.UID)

	peekTradeUntil(t, a, func(s tradeSnapshot) bool {
		return s.items[tradeItemA] == 5 && s.items[tradeItemB] == 2
	})
	peekTradeUntil(t, b, func(s tradeSnapshot) bool {
		return s.items[tradeItemB] == 8 && s.items[tradeItemA] == 5
	})
}

// TestStallOnBuyOff 摆摊全链路：上架即扣物 → 第三人买走（买家 +1、卖家 +价、
// listing 计数 -1）→ 下架退还剩余数量。
func TestStallOnBuyOff(t *testing.T) {
	// 本用例只覆盖 manager 的业务状态机，不经过 handler，因此不需要 cfg。
	// 834/839 的帧下发由 handlers/stall.go 负责，见 TestRegisterTradeHandlers。
	w := fs2server.NewWorld()
	seller := newTradeActor(t, 400081, "seller")
	buyer := newTradeActor(t, 400082, "buyer")
	seller.State.Items = map[string]uint32{tradeItemA: 10}
	buyer.State.Items = map[string]uint32{tradeItemA: 1}
	w.Register(seller)
	w.Register(buyer)
	sm := fs2server.NewStallManager(w)

	// 扣物/收钱/退款一律走 actor In 通道，必须由 Run 消费才会真的改库存
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); seller.Run() }()
	go func() { defer wg.Done(); buyer.Run() }()
	defer func() {
		seller.Close()
		buyer.Close()
		wg.Wait()
	}()

	if !sm.StallOn(seller.State.UID, tradeItemA, 3, 100) {
		t.Fatal("上架被拒")
	}
	// 上架即扣物：卖家库存 -3
	if got := peekTradeUntil(t, seller, func(s tradeSnapshot) bool {
		return s.items[tradeItemA] == 7
	}).items[tradeItemA]; got != 7 {
		t.Fatalf("上架后卖家库存 %s=%d want 7", tradeItemA, got)
	}

	// 第三人购买 1 件
	if !sm.Buy(buyer.State.UID, seller.State.UID, tradeItemA) {
		t.Fatal("购买被拒")
	}
	peekTradeUntil(t, buyer, func(s tradeSnapshot) bool { return s.items[tradeItemA] == 2 })
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.cash == 100 })
	if got := sm.Remaining(seller.State.UID, tradeItemA); got != 2 {
		t.Fatalf("成交后 listing 剩余=%d want 2", got)
	}

	// 下架：剩余 2 件退还卖家
	if !sm.StallOff(seller.State.UID, tradeItemA) {
		t.Fatal("下架被拒")
	}
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.items[tradeItemA] == 9 })
	if got := sm.Remaining(seller.State.UID, tradeItemA); got != 0 {
		t.Fatalf("下架后 listing 剩余=%d want 0", got)
	}
}

// TestStallConcurrentBuyLastItem 并发购买最后一件：两个买家同时调 Buy，
// 只允许一个返回 true、只结算一次钱。这是"只看 soldOut 会把并发第二次购买
// 也当成成功"那条 bug 的直接守卫。
func TestStallConcurrentBuyLastItem(t *testing.T) {
	w := fs2server.NewWorld()
	seller := newTradeActor(t, 400131, "seller")
	b1 := newTradeActor(t, 400132, "b1")
	b2 := newTradeActor(t, 400133, "b2")
	seller.State.Items = map[string]uint32{tradeItemA: 1}
	w.Register(seller)
	w.Register(b1)
	w.Register(b2)
	sm := fs2server.NewStallManager(w)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); seller.Run() }()
	go func() { defer wg.Done(); b1.Run() }()
	go func() { defer wg.Done(); b2.Run() }()
	defer func() {
		seller.Close()
		b1.Close()
		b2.Close()
		wg.Wait()
	}()

	if !sm.StallOn(seller.State.UID, tradeItemA, 1, 100) {
		t.Fatal("上架被拒")
	}
	// 等上架扣物真正落到 seller 的 goroutine，再开始并发购买
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.items[tradeItemA] == 0 })

	var buyWG sync.WaitGroup
	results := make(chan bool, 2)
	for _, buyer := range []*fs2server.PlayerActor{b1, b2} {
		buyerUID := buyer.State.UID
		buyWG.Add(1)
		go func() {
			defer buyWG.Done()
			results <- sm.Buy(buyerUID, seller.State.UID, tradeItemA)
		}()
	}
	buyWG.Wait()
	close(results)

	sold := 0
	for ok := range results {
		if ok {
			sold++
		}
	}
	if sold != 1 {
		t.Fatalf("并发购买最后一件成功 %d 次 want 1", sold)
	}
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.cash == 100 })
	if got := sm.Remaining(seller.State.UID, tradeItemA); got != 0 {
		t.Fatalf("售罄后 listing 剩余=%d want 0", got)
	}
}

// TestStallSearchAndMyStalls 搜索与"我的摊位"两条读路径。
func TestStallSearchAndMyStalls(t *testing.T) {
	// 搜索/我的摊位是纯读路径，不碰帧，因此不需要 cfg
	w := fs2server.NewWorld()
	s1 := newTradeActor(t, 400091, "s1")
	s2 := newTradeActor(t, 400092, "s2")
	s1.State.Items = map[string]uint32{tradeItemA: 5}
	s2.State.Items = map[string]uint32{tradeItemB: 5}
	w.Register(s1)
	w.Register(s2)
	sm := fs2server.NewStallManager(w)
	sm.StallOn(s1.State.UID, tradeItemA, 2, 50)
	sm.StallOn(s2.State.UID, tradeItemB, 4, 25)

	if got := len(sm.AllListings()); got != 2 {
		t.Fatalf("AllListings=%d want 2", got)
	}
	if got := len(sm.MyStalls(s1.State.UID)); got != 1 {
		t.Fatalf("MyStalls=%d want 1", got)
	}
	hits := sm.Search(0, tradeItemA)
	if len(hits) != 1 || hits[0].ItemID != tradeItemA {
		t.Fatalf("Search(%s)=%v", tradeItemA, hits)
	}
	// 空条件返回全部
	if got := len(sm.Search(0, "")); got != 2 {
		t.Fatalf("空条件 Search=%d want 2", got)
	}
}

// TestStallSellRefundThroughChannels 上架扣物与下架退还是一律走 actor In 通道：
// 由 seller 自己的 goroutine 消费 StallSellMsg / StallRefundMsg。
func TestStallSellRefundThroughChannels(t *testing.T) {
	w := fs2server.NewWorld()
	seller := newTradeActor(t, 400101, "seller")
	seller.State.Items = map[string]uint32{tradeItemA: 10}
	w.Register(seller)
	sm := fs2server.NewStallManager(w)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); seller.Run() }()
	defer func() {
		seller.Close()
		wg.Wait()
	}()

	sm.StallOn(seller.State.UID, tradeItemA, 3, 100)
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.items[tradeItemA] == 7 })
	sm.StallOff(seller.State.UID, tradeItemA)
	peekTradeUntil(t, seller, func(s tradeSnapshot) bool { return s.items[tradeItemA] == 10 })
}

// TestTradeJYHFetchPageRows 1861 必须下发**真行数据**。
//
// 这一条针对之前"只能发空数组"的判断：cfg:7308 的 class_index:284 经 LoadRpcCfg 的
// `StructIndex: ci+1`（proto/rpc_cfg.go:116,124）解引用，正是 cfg:1512 的 **TradePack**
// （class_name 出现顺序第 285 个），不是 gift_skill。断言三件事：
//  1. JYHPage 按 6 条/页切页、总页数正确；
//  2. 行里每个字段（tradeid/itemType/price/count/sellerName/remainTime/dyn_tips）都在，
//     行号互不相同（1866/1867 靠 tradeid 定位条目）；
//  3. 走真实 handler 出口时 Out 里出现 fid 1861 的帧 —— 能封包即证明 values 个数与
//     行结构都对（PackCall 对 values 个数有硬约束）。
func TestTradeJYHFetchPageRows(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	s1 := newTradeActor(t, 400121, "s1")
	s2 := newTradeActor(t, 400122, "s2")
	s1.State.Items = map[string]uint32{tradeItemA: 10}
	s2.State.Items = map[string]uint32{tradeItemB: 10}
	w.Register(s1)
	w.Register(s2)
	sm := fs2server.NewStallManager(w)
	sm.Cfg = cfg
	if !sm.StallOn(s1.State.UID, tradeItemA, 2, 50) {
		t.Fatal("s1 上架被拒")
	}
	if !sm.StallOn(s2.State.UID, tradeItemB, 4, 25) {
		t.Fatal("s2 上架被拒")
	}

	rows, maxPage, total := sm.JYHPage("", 1)
	if maxPage != 1 || total != 2 || len(rows) != 2 {
		t.Fatalf("JYHPage maxPage=%d total=%d rows=%d want 1/2/2", maxPage, total, len(rows))
	}
	byTradeID := map[int32]map[string]interface{}{}
	for _, r := range rows {
		m, ok := r.(map[string]interface{})
		if !ok {
			t.Fatalf("行不是 map：%T", r)
		}
		id, ok := m["tradeid"].(int32)
		if !ok || id <= 0 {
			t.Fatalf("行缺合法 tradeid：%v", m)
		}
		if _, dup := byTradeID[id]; dup {
			t.Fatalf("tradeid 重复：%v", byTradeID)
		}
		byTradeID[id] = m
	}
	first := byTradeID[1]
	if first == nil {
		t.Fatalf("缺 tradeid=1 的行：%v", byTradeID)
	}
	// TradePack 的 8 个字段必须全在（packStruct 按 field_name 取键）
	for _, k := range []string{"tradeid", "itemType", "remainTime", "price", "count", "level", "sellerName", "dyn_tips"} {
		if _, ok := first[k]; !ok {
			t.Fatalf("行缺字段 %s：%v", k, first)
		}
	}
	if first["itemType"] != tradeItemA || first["price"] != int32(50) || first["count"] != int32(2) {
		t.Fatalf("行内容错：%v", first)
	}
	if first["sellerName"] != s1.State.Name {
		t.Fatalf("sellerName=%v want %s", first["sellerName"], s1.State.Name)
	}
	if first["remainTime"] != int32(0) || first["level"] != int32(0) {
		t.Fatalf("remainTime/level 应缺省 0：%v", first)
	}
	// 我的挂单只回自己名下
	if mine, _, mineTotal := sm.MyJYHPage(s2.State.UID, 1); mineTotal != 1 || len(mine) != 1 {
		t.Fatalf("MyJYHPage total=%d rows=%d want 1/1", mineTotal, len(mine))
	}

	// 走真实 handler 出口：1869 fetch_page → 下发 1861
	buyer := newTradeActor(t, 400123, "buyer")
	w.Register(buyer)
	svc := &handlers.TradeService{
		World: w, Cfg: cfg,
		TM: fs2server.NewTradeManager(w, cfg), SM: sm,
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTradeHandlers(dispatch, cfg, svc)
	dispatch[cfg.ByName("rpc_server_jiaoyihang_fetch_page").ID].Handle(buyer, []interface{}{int32(0), int32(1)})
	if _, ok := readFrameFID(t, buyer, 1861); !ok {
		t.Fatal("买家未收到 1861 (rpc_client_jiaoyihang_fetch_page) 帧")
	}
}

// TestRegisterTradeHandlers dispatch 表守卫：三个模块（交易 / 摆摊 / 交易行）
// 的 C2S fid 必须**全部**注册进同一张表；S2C 出口与"只登记不实现"的 fid 不得进表。
func TestRegisterTradeHandlers(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	svc := &handlers.TradeService{
		World: w,
		Cfg:   cfg,
		TM:    fs2server.NewTradeManager(w, cfg),
		SM:    fs2server.NewStallManager(w),
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTradeHandlers(dispatch, cfg, svc)

	// 必须注册的 C2S 入口（fid 与 brief §3 的真值一致）
	must := map[string]int{
		"rpc_server_trade_respone":             678,
		"rpc_server_trade_agree":               672,
		"rpc_server_trade_close":               673,
		"rpc_server_trade_lock":                674,
		"rpc_server_trade_offer":               675,
		"rpc_server_trade_offer_money":         676,
		"rpc_server_trade_request":             677,
		"rpc_server_trade_takeoff":             679,
		"rpc_server_search_stall_buy":          842,
		"rpc_server_search_stall_goods":        843,
		"rpc_server_stall_buy":                 844,
		"rpc_server_stall_close":               845,
		"rpc_server_stall_off":                 848,
		"rpc_server_stall_on":                  849,
		"rpc_server_stall_request":             851,
		"rpc_server_jiaoyihang_add_new_trade":  1865,
		"rpc_server_jiaoyihang_buy_trade":      1866,
		"rpc_server_jiaoyihang_cacel_trade":    1867,
		"rpc_server_jiaoyihang_fetch_my_trade": 1868,
		"rpc_server_jiaoyihang_fetch_page":     1869,
		"rpc_server_jiaoyihang_search":         1871,
	}
	for name, wantID := range must {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		if int(fi.ID) != wantID {
			t.Fatalf("rpc.cfg 里 %s 的 fid=%d，期望 %d（brief §3 真值变了）", name, fi.ID, wantID)
		}
		if _, ok := dispatch[fi.ID]; !ok {
			t.Fatalf("C2S 入口 %s(%d) 未注册", name, fi.ID)
		}
	}

	// 只登记不实现的 C2S：不进表
	for _, name := range []string{
		"rpc_server_accept_qiecuo", "rpc_server_accept_trade",
		"rpc_server_stall_look", "rpc_server_stall_look_end", "rpc_server_stall_rename",
		"rpc_server_jiaoyihang_get_min_price",
	} {
		fi := cfg.ByName(name)
		if fi == nil {
			continue // rpc.cfg 版本差异时不硬失败
		}
		if _, ok := dispatch[fi.ID]; ok {
			t.Fatalf("%s(%d) 只登记不实现，不应注册", name, fi.ID)
		}
	}

	// S2C 出口：服务端发送，不进 dispatch 表
	for _, name := range []string{
		"rpc_client_trade_begin", "rpc_client_trade_close", "rpc_client_trade_lock",
		"rpc_client_trade_offer", "rpc_client_trade_offer_failure",
		"rpc_client_trade_offer_money", "rpc_client_trade_request", "rpc_client_trade_takeoff",
		"rpc_client_search_stall_result", "rpc_client_stall_begin", "rpc_client_stall_close",
		"rpc_client_stall_goods", "rpc_client_stall_off_ok", "rpc_client_stall_on_ok",
		"rpc_client_jiaoyihang_fetch_page", "rpc_client_jiaoyihang_get_min_price",
		"rpc_client_jiaoyihang_open_panel", "rpc_client_jiaoyihang_search_time_out",
	} {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		if _, ok := dispatch[fi.ID]; ok {
			t.Fatalf("S2C 出口 %s(%d) 不应进 dispatch 表", name, fi.ID)
		}
	}

	if len(dispatch) != len(must) {
		t.Fatalf("dispatch 表有 %d 条，期望 %d：%v", len(dispatch), len(must), dispatchIDs(dispatch))
	}
}

// TestTradeHandlersEndToEnd 走真实 handler 入口：dispatch[fid].Handle 解析
// UnpackCall 的 args、经 actor goroutine 串行 Apply，最终双方库存互换。
//
// 库存键用**十进制字符串**（"103"/"104"）而不是 ZH00103：这是本任务记账的缺口 ——
// 客户端 675 传的是数值 typeid，服务端 Items 的键是字符串物品 id，两者之间缺
// "typeid → itemID" 物品表，handler 层按十进制透传（见 trade.go 的 offerItemKey）。
// 这里按透传后的键准备库存，验证的是"handler → session → 结算"这条链路本身。
func TestTradeHandlersEndToEnd(t *testing.T) {
	cfg := loadTradeCfg(t)
	w := fs2server.NewWorld()
	a := newTradeActor(t, 400111, "a")
	b := newTradeActor(t, 400112, "b")
	a.State.Items = map[string]uint32{"103": 10}
	b.State.Items = map[string]uint32{"104": 10}
	w.Register(a)
	w.Register(b)
	svc := &handlers.TradeService{
		World: w,
		Cfg:   cfg,
		TM:    fs2server.NewTradeManager(w, cfg),
		SM:    fs2server.NewStallManager(w),
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTradeHandlers(dispatch, cfg, svc)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.Run() }()
	go func() { defer wg.Done(); b.Run() }()
	defer func() {
		a.Close()
		b.Close()
		wg.Wait()
	}()

	// 677 发起：args = (对方 uid)
	dispatch[cfg.ByName("rpc_server_trade_request").ID].Handle(a, []interface{}{int32(b.State.UID)})
	// 678 应答登记：args = (trade_id, decision)，decision 1 接受 / 2 拒绝。
	// handler 不消费 args[0]（trade_id 由服务端签发），peer 从当前 session 取。
	dispatch[cfg.ByName("rpc_server_trade_respone").ID].Handle(b, []interface{}{tradeID, tradePeer})
	// 675 挂物：args = (trade_id, item_id, pos)
	dispatch[cfg.ByName("rpc_server_trade_offer").ID].Handle(a, []interface{}{tradeID, int32(103), int32(0)})
	dispatch[cfg.ByName("rpc_server_trade_offer").ID].Handle(b, []interface{}{tradeID, int32(104), int32(0)})
	// 672 同意
	dispatch[cfg.ByName("rpc_server_trade_agree").ID].Handle(a, []interface{}{tradeID})
	dispatch[cfg.ByName("rpc_server_trade_agree").ID].Handle(b, []interface{}{tradeID})

	// 675 的调用点一次挂 1 件（逐槽位），所以 A 出 1 件 103、收 1 件 104
	peekTradeUntil(t, a, func(s tradeSnapshot) bool {
		return s.items["103"] == 9 && s.items["104"] == 1
	})
	peekTradeUntil(t, b, func(s tradeSnapshot) bool {
		return s.items["104"] == 9 && s.items["103"] == 1
	})
}
