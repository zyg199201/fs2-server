package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.In 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对 fid / 4 个 int32 的顺序。

const (
	longyuFIDGain    = 1789
	longyuFIDInfo    = 1790
	longyuFIDQuicken = 1791
	longyuFIDStart   = 1792

	// 这两个是 S2C，绝不进 dispatch；1787 是 info，1788 是开面板纯 fid 帧。
	longyuFIDClientInfo = 1787
	longyuFIDOpenPanel  = 1788
	itemCDResetFID      = 868 // 旧稿误把龙玉 info 写成这个 fid，这里显式守住回归

	longyuQuickStepWant = 300 // 待真机调的加速步长（与 longyu.go 对齐）
)

func loadLongyuCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

type longyuFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newLongyuFixture(t *testing.T) *longyuFixture {
	t.Helper()
	cfg := loadLongyuCfg(t)
	st := &fs2server.PlayerState{
		UID:      93001,
		Name:     "longyu-test",
		BagState: fs2server.BagState{Items: map[string]uint32{}},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterLongyuHandlers(d, cfg)
	return &longyuFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 从真实 wire 出发解包并投递给 handler，再在测试 goroutine 里执行 Apply。
func (f *longyuFixture) call(t *testing.T, fid int) {
	t.Helper()
	h := f.dispatch[fid]
	if h == nil {
		t.Fatalf("dispatch 表缺 fid %d", fid)
	}
	// 4 条 C2S 都是 0 wire 参数：PackCall 要求 len(values)==arg_count-1==0。
	pak, err := proto.PackCall(f.cfg, fid, nil)
	if err != nil {
		t.Fatalf("PackCall(%d): %v", fid, err)
	}
	p, err := proto.ParseFPacket(pak.Bytes())
	if err != nil {
		t.Fatalf("ParseFPacket(%d): %v", fid, err)
	}
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall(%d): %v", fid, err)
	}
	if len(args) != 0 {
		t.Fatalf("C2S %d wire 参数数=%d，期望 0", fid, len(args))
	}
	if p.Pos() != p.Len() {
		t.Fatalf("UnpackCall(%d) 未读完 wire: pos=%d len=%d", fid, p.Pos(), p.Len())
	}

	h.Handle(f.actor, args)
	select {
	case m := <-f.actor.In:
		m.Apply(f.st, f.actor)
	default:
		t.Fatalf("handler(%d) 未向 actor.In 投递状态消息", fid)
	}
	// Apply 末尾必须投一条 SaveMsg（SaveAfter 落盘）：断言后清掉。
	select {
	case m := <-f.actor.In:
		save, ok := m.(fs2server.SaveMsg)
		if !ok {
			t.Fatalf("handler(%d) 投递的第二条消息不是 SaveMsg：%T", fid, m)
		}
		if save.UID != f.actor.UID {
			t.Fatalf("SaveMsg.UID=%d，期望 %d", save.UID, f.actor.UID)
		}
	default:
		t.Fatalf("handler(%d) 未投递 SaveMsg（SaveAfter 未生效）", fid)
	}
}

func (f *longyuFixture) fidOf(name string) int {
	fi := f.cfg.ByName(name)
	if fi == nil {
		return 0
	}
	return fi.ID
}

func (f *longyuFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C 帧: %v", err)
		}
		if int(p.PID()) != wantFID {
			t.Fatalf("S2C 帧 fid=%d，期望 %d（旧稿误用 %d=item_cd_reset）", p.PID(), wantFID, itemCDResetFID)
		}
		return p
	default:
		t.Fatalf("未收到 S2C 帧（期望 fid=%d）", wantFID)
		return nil
	}
}

func (f *longyuFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
	t.Helper()
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall S2C %d: %v", fid, err)
	}
	if p.Pos() != p.Len() {
		t.Fatalf("S2C %d 解包未读完: pos=%d len=%d", fid, p.Pos(), p.Len())
	}
	return args
}

// wantInfo 断言 1787 的 4 个 int32 严格按 total_time, time_past, jinghua_need, money_need 顺序。
func (f *longyuFixture) wantInfo(t *testing.T, total, past, jinghua, money int32) {
	t.Helper()
	args := f.frameArgs(t, longyuFIDClientInfo, f.nextFrame(t, longyuFIDClientInfo))
	if len(args) != 4 {
		t.Fatalf("1787 info 上线值数=%d，期望 4", len(args))
	}
	want := []int32{total, past, jinghua, money}
	names := []string{"total_time", "time_past", "jinghua_need", "money_need"}
	for i, w := range want {
		got, ok := args[i].(int32)
		if !ok {
			t.Fatalf("info.%s 不是 int32：%T(%v)", names[i], args[i], args[i])
		}
		if got != w {
			t.Fatalf("info.%s=%d（第 %d 个值），期望 %d", names[i], got, i, w)
		}
	}
}

func (f *longyuFixture) noMoreFrames(t *testing.T) {
	t.Helper()
	if len(f.actor.Out) != 0 {
		t.Fatalf("多发了 %d 帧 S2C", len(f.actor.Out))
	}
}

// ---- 注册与 fid 防回归 ----

func TestLongyuS2CFIDsAndRegistration(t *testing.T) {
	f := newLongyuFixture(t)
	// 名字 → fid 必须来自 rpc.cfg，且不是旧稿误写的 868。
	if got := f.fidOf("rpc_client_longyu_cuilian_info"); got != longyuFIDClientInfo {
		t.Fatalf("rpc_client_longyu_cuilian_info fid=%d，期望 %d", got, longyuFIDClientInfo)
	}
	if got := f.fidOf("rpc_client_open_cuilian_panel"); got != longyuFIDOpenPanel {
		t.Fatalf("rpc_client_open_cuilian_panel fid=%d，期望 %d", got, longyuFIDOpenPanel)
	}
	if got := f.fidOf("rpc_client_item_cd_reset"); got != itemCDResetFID {
		t.Fatalf("rpc_client_item_cd_reset fid=%d，期望 %d（与龙玉无关）", got, itemCDResetFID)
	}
	for _, fid := range []int{longyuFIDGain, longyuFIDInfo, longyuFIDQuicken, longyuFIDStart} {
		if f.dispatch[fid] == nil {
			t.Fatalf("dispatch 缺 C2S fid %d", fid)
		}
	}
	for _, fid := range []int{longyuFIDClientInfo, longyuFIDOpenPanel, itemCDResetFID} {
		if f.dispatch[fid] != nil {
			t.Fatalf("S2C fid %d 不应进 dispatch", fid)
		}
	}
}

// ---- 4 条 C2S 各一个端到端 ----

// 1789 gain：老档自动补 total_time=3600，进度 +60，精华入账，回 1787。
func TestLongyuGain(t *testing.T) {
	f := newLongyuFixture(t)
	if f.st.LongyuTotalTime != 0 || f.st.LongyuTimePast != 0 {
		t.Fatalf("初始状态非零：total=%d past=%d", f.st.LongyuTotalTime, f.st.LongyuTimePast)
	}
	f.call(t, longyuFIDGain)
	if f.st.LongyuTotalTime != fs2server.LongyuTotalTimeDefault {
		t.Fatalf("gain 后 total=%d，期望 %d", f.st.LongyuTotalTime, fs2server.LongyuTotalTimeDefault)
	}
	if f.st.LongyuTimePast != fs2server.LongyuGainStep {
		t.Fatalf("gain 后 past=%d，期望 %d", f.st.LongyuTimePast, fs2server.LongyuGainStep)
	}
	if got := f.st.Items[fs2server.LongyuJinghuaItemKey]; got != fs2server.LongyuJinghuaGain {
		t.Fatalf("gain 后精华=%d，期望 %d", got, fs2server.LongyuJinghuaGain)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), int32(fs2server.LongyuGainStep), longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1789 gain 再领一次：进度累加且封顶，不会越过 total_time。
func TestLongyuGainCapsAtTotal(t *testing.T) {
	f := newLongyuFixture(t)
	f.st.LongyuTotalTime = fs2server.LongyuTotalTimeDefault
	f.st.LongyuTimePast = fs2server.LongyuTotalTimeDefault - 10 // 剩 10 秒，+60 应夹到 3600
	f.call(t, longyuFIDGain)
	if f.st.LongyuTimePast != fs2server.LongyuTotalTimeDefault {
		t.Fatalf("gain 封顶后 past=%d，期望 %d", f.st.LongyuTimePast, fs2server.LongyuTotalTimeDefault)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), int32(fs2server.LongyuTotalTimeDefault), longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1790 info：只读查询，回 1787，状态一字不改。
func TestLongyuInfo(t *testing.T) {
	f := newLongyuFixture(t)
	f.st.LongyuTotalTime = fs2server.LongyuTotalTimeDefault
	f.st.LongyuTimePast = 1200
	f.call(t, longyuFIDInfo)
	if f.st.LongyuTotalTime != fs2server.LongyuTotalTimeDefault || f.st.LongyuTimePast != 1200 {
		t.Fatalf("info 不应改状态：total=%d past=%d", f.st.LongyuTotalTime, f.st.LongyuTimePast)
	}
	if len(f.st.Items) != 0 {
		t.Fatalf("info 不应改 Items：%+v", f.st.Items)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), 1200, longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1791 quicken：加速推进 300 秒，回 1787。
func TestLongyuQuicken(t *testing.T) {
	f := newLongyuFixture(t)
	f.st.LongyuTotalTime = fs2server.LongyuTotalTimeDefault
	f.st.LongyuTimePast = 1200
	f.call(t, longyuFIDQuicken)
	if f.st.LongyuTimePast != 1200+longyuQuickStepWant {
		t.Fatalf("quicken 后 past=%d，期望 %d", f.st.LongyuTimePast, 1200+longyuQuickStepWant)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), 1200+longyuQuickStepWant, longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1791 quicken 在老档（total=0）与接近终点时都安全。
func TestLongyuQuickenOldSaveAndCap(t *testing.T) {
	f := newLongyuFixture(t)
	f.call(t, longyuFIDQuicken)
	if f.st.LongyuTotalTime != fs2server.LongyuTotalTimeDefault || f.st.LongyuTimePast != longyuQuickStepWant {
		t.Fatalf("老档 quicken 后 total=%d past=%d", f.st.LongyuTotalTime, f.st.LongyuTimePast)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), longyuQuickStepWant, longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)

	f = newLongyuFixture(t)
	f.st.LongyuTotalTime = fs2server.LongyuTotalTimeDefault
	f.st.LongyuTimePast = fs2server.LongyuTotalTimeDefault - 1
	f.call(t, longyuFIDQuicken)
	if f.st.LongyuTimePast != fs2server.LongyuTotalTimeDefault {
		t.Fatalf("quicken 封顶后 past=%d，期望 %d", f.st.LongyuTimePast, fs2server.LongyuTotalTimeDefault)
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), int32(fs2server.LongyuTotalTimeDefault), longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1792 start：设置 total_time；先发 1788 纯 fid 帧开面板，再发 1787 信息。
func TestLongyuStart(t *testing.T) {
	f := newLongyuFixture(t)
	f.call(t, longyuFIDStart)
	if f.st.LongyuTotalTime != fs2server.LongyuTotalTimeDefault {
		t.Fatalf("start 后 total=%d，期望 %d", f.st.LongyuTotalTime, fs2server.LongyuTotalTimeDefault)
	}
	if f.st.LongyuTimePast != 0 {
		t.Fatalf("start 不应清/改 past：past=%d", f.st.LongyuTimePast)
	}
	// 1788 arg_count=1 → 0 值：解包应得到空 slice 且 wire 正好读完。
	panel := f.nextFrame(t, longyuFIDOpenPanel)
	if args := f.frameArgs(t, longyuFIDOpenPanel, panel); len(args) != 0 {
		t.Fatalf("open_cuilian_panel 上线值数=%d，期望 0", len(args))
	}
	f.wantInfo(t, int32(fs2server.LongyuTotalTimeDefault), 0, longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}

// 1792 start 幂等：已开启的档不回退 total_time。
func TestLongyuStartIdempotent(t *testing.T) {
	f := newLongyuFixture(t)
	f.st.LongyuTotalTime = 7200
	f.st.LongyuTimePast = 600
	f.call(t, longyuFIDStart)
	if f.st.LongyuTotalTime != 7200 || f.st.LongyuTimePast != 600 {
		t.Fatalf("start 不应重置进行中的轮次：total=%d past=%d", f.st.LongyuTotalTime, f.st.LongyuTimePast)
	}
	f.nextFrame(t, longyuFIDOpenPanel)
	f.wantInfo(t, 7200, 600, longyuJinghuaNeed, longyuMoneyNeed)
	f.noMoreFrames(t)
}
