package handlers

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/proto"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.In 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对 fid / struct70 / struct237 布局。

func loadNeidanCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

type neidanFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

// newNeidanFixture 造一个含英雄(-1)与灵兽(7)各一枚内丹的档。
func newNeidanFixture(t *testing.T) *neidanFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{
		UID:     92001,
		Name:    "neidan-test",
		Cash:    100000,
		Yuanbao: 10000,
		Items:   map[string]uint32{},
		NeidanPack: []fs2server.NeidanSlot{
			{ID: 1001, TypeID: 1, OwnerID: -1, Pos: 0, Exp: 5, Level: 1, SType: "ND01001"},
			{ID: 1002, TypeID: 1, OwnerID: 7, Pos: 0, Exp: 3, Level: 1, SType: "ND01001"},
		},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterNeidanHandlers(d, cfg)
	return &neidanFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 从真实 wire 出发解包并投递给 handler，再在测试 goroutine 里执行 Apply。
func (f *neidanFixture) call(t *testing.T, fid int, values []interface{}) []interface{} {
	t.Helper()
	h := f.dispatch[fid]
	if h == nil {
		t.Fatalf("dispatch 表缺 fid %d", fid)
	}
	pak, err := proto.PackCall(f.cfg, fid, values)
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
	// Apply 末尾必须投一条 SaveMsg（SaveAfter 落盘）：这里断言后清掉。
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
	return args
}

func (f *neidanFixture) fidOf(name string) int {
	fi := f.cfg.ByName(name)
	if fi == nil {
		return 0
	}
	return fi.ID
}

func (f *neidanFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C 帧: %v", err)
		}
		if int(p.PID()) != wantFID {
			t.Fatalf("S2C 帧 fid=%d，期望 %d", p.PID(), wantFID)
		}
		return p
	default:
		t.Fatalf("未收到 S2C 帧（期望 fid=%d）", wantFID)
		return nil
	}
}

func (f *neidanFixture) noMoreFrames(t *testing.T) {
	t.Helper()
	if len(f.actor.Out) != 0 {
		t.Fatalf("多发了 %d 帧 S2C", len(f.actor.Out))
	}
}

func (f *neidanFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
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

func neidanWantI32(t *testing.T, got interface{}, want int32, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %d", where, got, want)
	}
}

func neidanAsMap(t *testing.T, v interface{}, where string) map[string]interface{} {
	t.Helper()
	m, ok := v.(map[string]interface{})
	if !ok {
		t.Fatalf("%s 不是 map：%T", where, v)
	}
	return m
}

func neidanAsSlice(t *testing.T, v interface{}, where string) []interface{} {
	t.Helper()
	s, ok := v.([]interface{})
	if !ok {
		t.Fatalf("%s 不是 []interface{}：%T", where, v)
	}
	return s
}

// 断言 1530 up_info：neidan_id:int32 + struct237 neidan_attr_t 数组（2 值）。
func (f *neidanFixture) wantUpInfo(t *testing.T, wantID int32) {
	t.Helper()
	args := f.frameArgs(t, 1530, f.nextFrame(t, 1530))
	if len(args) != 2 {
		t.Fatalf("up_info 上线值数=%d，期望 2", len(args))
	}
	neidanWantI32(t, args[0], wantID, "up_info.neidan_id")
	attrs := neidanAsSlice(t, args[1], "up_info.attr_list")
	if len(attrs) != 1 {
		t.Fatalf("up_info attr_list 长度=%d，期望 1", len(attrs))
	}
	m := neidanAsMap(t, attrs[0], "up_info.attr")
	neidanWantI32(t, m["iKey"], 1, "attr.iKey")
	neidanWantI32(t, m["iValue"], 10, "attr.iValue")
}

// ---- 重点 3 条端到端 ----

// TestNeidanPackInfo 覆盖 1541：owner_id=-1 取英雄内丹，回 1530 up_info。
func TestNeidanPackInfo(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1541, []interface{}{int32(-1)})
	// 查询类不改 state。
	if len(f.st.NeidanPack) != 2 || f.st.NeidanPack[0].ID != 1001 {
		t.Fatalf("pack_info 不应改 NeidanPack：%+v", f.st.NeidanPack)
	}
	f.wantUpInfo(t, 1001)
	f.noMoreFrames(t)
}

func TestNeidanPackInfoSummonAndEmpty(t *testing.T) {
	// 灵兽 owner=7 命中第二枚内丹。
	f := newNeidanFixture(t)
	f.call(t, 1541, []interface{}{int32(7)})
	f.wantUpInfo(t, 1002)
	f.noMoreFrames(t)

	// 老档空包：回 owner_id 本身，绝不能 panic。
	f = newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1541, []interface{}{int32(-1)})
	f.wantUpInfo(t, -1)
	f.noMoreFrames(t)
}

// TestNeidanDrag 覆盖 1536：[内丹id, owner_id, idx] 改 OwnerID/Pos，回 1530。
func TestNeidanDrag(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(3)})
	s := f.st.NeidanPack[0]
	if s.OwnerID != 7 || s.Pos != 3 {
		t.Fatalf("drag 后内丹 1001 owner=%d pos=%d，期望 7/3", s.OwnerID, s.Pos)
	}
	f.wantUpInfo(t, 1001)
	f.noMoreFrames(t)
}

func TestNeidanDragSwapAndMissing(t *testing.T) {
	// 目标栏位已占用时交换，避免内丹重叠。
	f := newNeidanFixture(t)
	f.st.NeidanPack[1].Pos = 3 // 1002 位于 (7,3)
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(3)})
	if f.st.NeidanPack[0].OwnerID != 7 || f.st.NeidanPack[0].Pos != 3 {
		t.Fatalf("drag 源未落位：%+v", f.st.NeidanPack[0])
	}
	if f.st.NeidanPack[1].OwnerID != -1 || f.st.NeidanPack[1].Pos != 0 {
		t.Fatalf("drag 目标未交换回源位：%+v", f.st.NeidanPack[1])
	}
	f.wantUpInfo(t, 1001)
	f.noMoreFrames(t)

	// 不存在的 id / 空包也只回一份只读快照，不 panic。
	f = newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1536, []interface{}{int32(9999), int32(7), int32(1)})
	f.wantUpInfo(t, 9999)
	f.noMoreFrames(t)
}

// TestNeidanZhaohuan 覆盖 1544：[flag] 生成新实例，回 1523 struct70 标量（1 值）。
func TestNeidanZhaohuan(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1544, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("zhaohuan 后内丹数=%d，期望 3", len(f.st.NeidanPack))
	}
	if f.st.Yuanbao != 10000-100 {
		t.Fatalf("Yuanbao=%d，期望 %d", f.st.Yuanbao, 10000-100)
	}
	got := f.frameArgs(t, 1523, f.nextFrame(t, 1523))
	if len(got) != 1 {
		t.Fatalf("get_new_neidan 上线值数=%d，期望 1", len(got))
	}
	m := neidanAsMap(t, got[0], "neidan_t")
	neidanWantI32(t, m["id"], 1003, "neidan_t.id")
	neidanWantI32(t, m["iPos"], 1, "neidan_t.iPos")
	if m["sType"] != "ND01001" {
		t.Fatalf("neidan_t.sType=%v，期望 ND01001", m["sType"])
	}
	neidanWantI32(t, m["iExp"], 0, "neidan_t.iExp")
	neidanWantI32(t, m["iLevel"], 1, "neidan_t.iLevel")
	// struct70 逐字段必须与 state 中新实例一致。
	s := f.st.NeidanPack[2]
	if s.ID != 1003 || s.OwnerID != -1 || s.Pos != 1 || s.Level != 1 {
		t.Fatalf("新内丹落库不符：%+v", s)
	}
	// 体感修复（#71）：成功后追加 1531 zhaohuan_result=1。
	gotR := f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, gotR[0], 1, "zhaohuan_result")
	f.noMoreFrames(t)
}

func TestNeidanZhaohuanFlag2AndEmptyPack(t *testing.T) {
	// flag=2 召唤符半价；老档空包也能召唤。
	f := newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1544, []interface{}{int32(2)})
	if len(f.st.NeidanPack) != 1 || f.st.NeidanPack[0].ID != 1 || f.st.NeidanPack[0].Pos != 0 {
		t.Fatalf("空包召唤落库不符：%+v", f.st.NeidanPack)
	}
	if f.st.Yuanbao != 10000-50 {
		t.Fatalf("flag=2 Yuanbao=%d，期望 %d", f.st.Yuanbao, 10000-50)
	}
	got := f.frameArgs(t, 1523, f.nextFrame(t, 1523))
	neidanWantI32(t, neidanAsMap(t, got[0], "neidan_t")["id"], 1, "neidan_t.id")
	gotR := f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, gotR[0], 1, "zhaohuan_result")
	f.noMoreFrames(t)
}

// TestNeidanZhaohuanInsufficient 余额不足拒绝（体感修复 #71）：旧实现白嫖
// （不扣费仍产出），现在不扣费不产出，回 1531 zhaohuan_result=0。
func TestNeidanZhaohuanInsufficient(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.Yuanbao = 50 // 不足 100
	n := len(f.st.NeidanPack)
	f.call(t, 1544, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != n {
		t.Fatalf("余额不足不得产出内丹：%d -> %d", n, len(f.st.NeidanPack))
	}
	if f.st.Yuanbao != 50 {
		t.Fatalf("余额不足不得扣费：Yuanbao=%d", f.st.Yuanbao)
	}
	got := f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, got[0], 0, "zhaohuan_result 失败标记")
	f.noMoreFrames(t)
}

// ---- 其余 9 条：注册性 + 不 panic（全部经 wire→Unpack→Handle→Apply→SaveAfter） ----

// neidanAllC2S 列出 12 条 C2S 的名字、期望 fid 与合法 wire 参数。
func neidanAllC2S() []struct {
	name   string
	fid    int
	values []interface{}
} {
	return []struct {
		name   string
		fid    int
		values []interface{}
	}{
		{"rpc_server_neidan_auto_lianhua", 1533, []interface{}{}},
		{"rpc_server_neidan_buy_lianhua", 1534, []interface{}{}},
		{"rpc_server_neidan_can_auto_lianhua", 1535, []interface{}{}},
		{"rpc_server_neidan_drag", 1536, []interface{}{int32(1001), int32(7), int32(2)}},
		{"rpc_server_neidan_lianhua", 1537, []interface{}{int32(2)}},
		{"rpc_server_neidan_lianhua_info", 1538, []interface{}{}},
		{"rpc_server_neidan_merge_all", 1539, []interface{}{}},
		{"rpc_server_neidan_open_pack", 1540, []interface{}{int32(2)}},
		{"rpc_server_neidan_pack_info", 1541, []interface{}{int32(-1)}},
		{"rpc_server_neidan_right_click_summ_neidan", 1542, []interface{}{int32(1002)}},
		{"rpc_server_neidan_right_click_user_neidan", 1543, []interface{}{int32(1001), int32(7)}},
		{"rpc_server_neidan_zhaohuan", 1544, []interface{}{int32(1)}},
	}
}

// TestNeidanAllHandlers 断言 12 条全部按名字注册到正确 fid，且每条都能走完
// wire→state→SaveMsg 不 panic（含 out 帧可解包）。
func TestNeidanAllHandlers(t *testing.T) {
	for _, tc := range neidanAllC2S() {
		t.Run(tc.name, func(t *testing.T) {
			f := newNeidanFixture(t)
			if got := f.fidOf(tc.name); got != tc.fid {
				t.Fatalf("rpc.cfg 中 %s fid=%d，期望 %d", tc.name, got, tc.fid)
			}
			if f.dispatch[tc.fid] == nil {
				t.Fatalf("dispatch 缺 fid %d (%s)", tc.fid, tc.name)
			}
			f.call(t, tc.fid, tc.values)
			// 所有回包都必须能被 UnpackCall 解开（帧长度与 arg_count-1 对齐）。
			for len(f.actor.Out) > 0 {
				b := <-f.actor.Out
				p, err := proto.ParseFPacket(b)
				if err != nil {
					t.Fatalf("S2C 帧解析失败: %v", err)
				}
				if _, err := proto.UnpackCall(f.cfg, int(p.PID()), p); err != nil {
					t.Fatalf("S2C %d 解包失败: %v", p.PID(), err)
				}
				if p.Pos() != p.Len() {
					t.Fatalf("S2C %d 未读完: pos=%d len=%d", p.PID(), p.Pos(), p.Len())
				}
			}
		})
	}
}

// TestNeidanMergeAll 覆盖 1539：3 枚同 typeid+level 合并成 1 枚，经验累加，回 1522+1530。
func TestNeidanMergeAll(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack[1].Level = 2 // 灵兽那枚不同阶，不应被合并
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 1003, TypeID: 1, OwnerID: -1, Pos: 1, Exp: 7, Level: 1, SType: "ND01001"},
		fs2server.NeidanSlot{ID: 1004, TypeID: 1, OwnerID: -1, Pos: 2, Exp: 9, Level: 1, SType: "ND01001"},
	)
	f.call(t, 1539, []interface{}{})

	if len(f.st.NeidanPack) != 2 { // 英雄 1 枚 + 灵兽 1 枚（不同阶）
		t.Fatalf("merge_all 后内丹数=%d，期望 2：%+v", len(f.st.NeidanPack), f.st.NeidanPack)
	}
	if f.st.NeidanPack[0].ID != 1001 || f.st.NeidanPack[0].Exp != 5+7+9 {
		t.Fatalf("保留者不符：%+v", f.st.NeidanPack[0])
	}

	args := f.frameArgs(t, 1522, f.nextFrame(t, 1522))
	if len(args) != 2 {
		t.Fatalf("neidan_del 上线值数=%d，期望 2", len(args))
	}
	neidanWantI32(t, args[0], -1, "del.owner_id")
	ids := neidanAsSlice(t, args[1], "del.neidan_id_list")
	if len(ids) != 2 || ids[0] != int32(1003) || ids[1] != int32(1004) {
		t.Fatalf("被合并 id 列表=%v，期望 [1003 1004]", ids)
	}
	f.wantUpInfo(t, 1001)
	f.noMoreFrames(t)
}

// TestNeidanRightClick 覆盖 1542/1543：源内丹先算空位再改 OwnerID，避免自占用。
func TestNeidanRightClick(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack[1].Pos = 4 // 灵兽内丹占 (7,4)
	f.call(t, 1542, []interface{}{int32(1002)})
	s := f.st.NeidanPack[1]
	if s.OwnerID != -1 || s.Pos != 1 {
		t.Fatalf("1542 取回后 owner=%d pos=%d，期望 -1/1", s.OwnerID, s.Pos)
	}
	f.wantUpInfo(t, 1002)
	f.noMoreFrames(t)

	f = newNeidanFixture(t)
	f.call(t, 1543, []interface{}{int32(1001), int32(7)})
	s = f.st.NeidanPack[0]
	if s.OwnerID != 7 || s.Pos != 1 {
		t.Fatalf("1543 装备后 owner=%d pos=%d，期望 7/1", s.OwnerID, s.Pos)
	}
	args := f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	if len(args) != 1 {
		t.Fatalf("put_on_summ 上线值数=%d，期望 1", len(args))
	}
	neidanWantI32(t, args[0], 1001, "put_on_summ.neidan_id")
	f.noMoreFrames(t)
}

// TestNeidanNilPackSafe 老档 NeidanPack 为空时 12 条全部不 panic，状态消息照常落盘。
func TestNeidanNilPackSafe(t *testing.T) {
	for _, tc := range neidanAllC2S() {
		t.Run(tc.name, func(t *testing.T) {
			f := newNeidanFixture(t)
			f.st.NeidanPack = nil
			f.call(t, tc.fid, tc.values)
			for len(f.actor.Out) > 0 {
				<-f.actor.Out
			}
		})
	}
}

// TestNeidanStateJSONRoundTrip 落盘后的 NeidanPack 字段可直接 JSON 序列化（存档兼容）。
func TestNeidanStateJSONRoundTrip(t *testing.T) {
	f := newNeidanFixture(t)
	b, err := json.Marshal(f.st.NeidanPack)
	if err != nil {
		t.Fatalf("json.Marshal NeidanPack: %v", err)
	}
	if !bytes.Contains(b, []byte(`"ID":1001`)) {
		t.Fatalf("NeidanPack JSON 缺字段：%s", b)
	}
}
