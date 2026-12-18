package handlers

import (
	"encoding/json"
	neidancfg "fs2server/internal/neidan"
	proto "fs2server/internal/protocol"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.In 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对 fid / struct70 / struct237 布局。

func loadNeidanCfg(t *testing.T) *proto.RpcConfig {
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

type neidanFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

// newNeidanFixture 造一个含英雄(-1)与两只灵兽(7/8)的档。
// 灵兽 7 = Grade 21（境界 2、2 格），灵兽 8 = Grade 61（境界 4、4 格）。
func newNeidanFixture(t *testing.T) *neidanFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{
		UID:     92001,
		Name:    "neidan-test",
		Cash:    100000,
		Yuanbao: 10000,
		SummonState: fs2server.SummonState{Summons: []fs2server.SummonInstance{
			{SummonID: 7, TypeID: 11011, Grade: 21, Jingjie: 2, TalentInit: true},
			{SummonID: 8, TypeID: 11012, Grade: 61, Jingjie: 4, TalentInit: true},
		}},
		NeidanState: fs2server.NeidanState{
			NeidanCap: 15,
			NeidanPack: []fs2server.NeidanSlot{
				{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 0, Level: 1, SType: "ND01001"},
				{ID: 1002, TypeID: 1005, OwnerID: 7, Pos: 1, Exp: 0, Level: 1, SType: "ND01005"},
			},
		},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 128),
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

// wantSync 断言一组同步帧：1527(owner, cap) → 1518(owner, 指定 id 列表)。
func (f *neidanFixture) wantSync(t *testing.T, ownerID, wantCap int32, wantIDs ...int32) {
	t.Helper()
	args := f.frameArgs(t, 1527, f.nextFrame(t, 1527))
	if len(args) != 2 {
		t.Fatalf("pack_size 上线值数=%d，期望 2", len(args))
	}
	neidanWantI32(t, args[0], ownerID, "pack_size.owner_id")
	neidanWantI32(t, args[1], wantCap, "pack_size.count")

	args = f.frameArgs(t, 1518, f.nextFrame(t, 1518))
	if len(args) != 2 {
		t.Fatalf("add 上线值数=%d，期望 2", len(args))
	}
	neidanWantI32(t, args[0], ownerID, "add.owner_id")
	list := neidanAsSlice(t, args[1], "add.list")
	if len(list) != len(wantIDs) {
		t.Fatalf("add 列表长度=%d，期望 %d（%v）", len(list), len(wantIDs), list)
	}
	for i, want := range wantIDs {
		m := neidanAsMap(t, list[i], "add.neidan_t")
		neidanWantI32(t, m["id"], want, "neidan_t.id")
	}
}

// wantUp 断言 1530：id 匹配且属性数组可解包。
func (f *neidanFixture) wantUp(t *testing.T, wantID int32) {
	t.Helper()
	args := f.frameArgs(t, 1530, f.nextFrame(t, 1530))
	if len(args) != 2 {
		t.Fatalf("up_info 上线值数=%d，期望 2", len(args))
	}
	neidanWantI32(t, args[0], wantID, "up_info.neidan_id")
	attrs := neidanAsSlice(t, args[1], "up_info.attr_list")
	for _, a := range attrs {
		m := neidanAsMap(t, a, "up_info.attr")
		if _, ok := m["iKey"]; !ok {
			t.Fatalf("attr 缺 iKey：%v", m)
		}
	}
}

func (f *neidanFixture) wantDel(t *testing.T, ownerID int32, wantIDs ...int32) {
	t.Helper()
	args := f.frameArgs(t, 1522, f.nextFrame(t, 1522))
	neidanWantI32(t, args[0], ownerID, "del.owner_id")
	list := neidanAsSlice(t, args[1], "del.list")
	if len(list) != len(wantIDs) {
		t.Fatalf("del 列表长度=%d，期望 %d（%v）", len(list), len(wantIDs), list)
	}
	for i, want := range wantIDs {
		neidanWantI32(t, list[i], want, "del.id")
	}
}

// wantSummonInfo 断言 406 刷新帧：427 的第一个值是 summon_t，summid 必须匹配。
func (f *neidanFixture) wantSummonInfo(t *testing.T, wantSummonID int32) {
	t.Helper()
	args := f.frameArgs(t, 406, f.nextFrame(t, 406))
	if len(args) != 3 {
		t.Fatalf("summon_info 上线值数=%d，期望 3", len(args))
	}
	m := neidanAsMap(t, args[0], "summon_t")
	neidanWantI32(t, m["summid"], wantSummonID, "summon_t.summid")
}

// ---- T2：1541 / 1538 / 1540 / 1536 / 1542 ----

func TestNeidanPackInfoHero(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1541, []interface{}{int32(-1)})
	f.wantSync(t, -1, 15, 1001)
	f.wantUp(t, 1001)
	f.noMoreFrames(t)
}

func TestNeidanPackInfoSummonAndEmpty(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1541, []interface{}{int32(7)})
	f.wantSync(t, 7, 2, 1002)
	f.wantUp(t, 1002)
	f.noMoreFrames(t)

	f = newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1541, []interface{}{int32(-1)})
	f.wantSync(t, -1, 15)
	f.wantUp(t, -1)
	f.noMoreFrames(t)
}

func TestNeidanLianhuaInfo(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1538, []interface{}{})
	// 1519(3 值) → 1524 → 1525 → 1526 → 1520 → 1527 → 1518
	args := f.frameArgs(t, 1519, f.nextFrame(t, 1519))
	if len(args) != 3 {
		t.Fatalf("buy_lianhua_info 上线值数=%d，期望 3", len(args))
	}
	f.frameArgs(t, 1524, f.nextFrame(t, 1524))
	f.frameArgs(t, 1525, f.nextFrame(t, 1525))
	f.frameArgs(t, 1526, f.nextFrame(t, 1526))
	canAuto := f.frameArgs(t, 1520, f.nextFrame(t, 1520))
	neidanWantI32(t, canAuto[0], 1, "can_auto_lianhua")
	f.wantSync(t, -1, 15, 1001)
	f.noMoreFrames(t)
}

func TestNeidanOpenPack(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanCap = 8 // 从 8 格开到 10 格
	f.call(t, 1540, []interface{}{int32(10)})
	if f.st.NeidanCap != 10 {
		t.Fatalf("开格后 NeidanCap=%d，期望 10", f.st.NeidanCap)
	}
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("开格不得造内丹：%+v", f.st.NeidanPack)
	}
	f.wantSync(t, -1, 10, 1001)
	f.noMoreFrames(t)

	f = newNeidanFixture(t)
	f.st.NeidanCap = 8 // 越界开格封顶 NeidanMaxCap
	f.call(t, 1540, []interface{}{int32(30)})
	if f.st.NeidanCap != fs2server.NeidanMaxCap {
		t.Fatalf("越界开格 NeidanCap=%d，期望 %d", f.st.NeidanCap, fs2server.NeidanMaxCap)
	}
}

func TestNeidanDragHeroToSummon(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(2)})
	s := f.st.NeidanPack[0]
	if s.OwnerID != 7 || s.Pos != 2 {
		t.Fatalf("drag 后 owner=%d pos=%d，期望 7/2", s.OwnerID, s.Pos)
	}
	f.wantSync(t, 7, 2, 1002, 1001)
	f.wantSync(t, -1, 15)
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)
}

func TestNeidanDragInvalidResets(t *testing.T) {
	f := newNeidanFixture(t)
	// idx 超灵兽 7 的格子数（2）→ 拒绝并复位源 owner。
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(5)})
	if f.st.NeidanPack[0].OwnerID != -1 || f.st.NeidanPack[0].Pos != 1 {
		t.Fatalf("非法 drag 改了归属：%+v", f.st.NeidanPack[0])
	}
	f.wantSync(t, -1, 15, 1001)
	f.noMoreFrames(t)
}

func TestNeidanRightClick(t *testing.T) {
	// 1542 取回：英雄 Pos1 已占，1002 落到 Pos2。
	f := newNeidanFixture(t)
	f.call(t, 1542, []interface{}{int32(1002)})
	if s := f.st.NeidanPack[1]; s.OwnerID != -1 || s.Pos != 2 {
		t.Fatalf("取回后 owner=%d pos=%d，期望 -1/2", s.OwnerID, s.Pos)
	}
	f.wantSync(t, -1, 15, 1001, 1002)
	f.wantSync(t, 7, 2)
	f.wantUp(t, 1002)
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)

	// 英雄满格：cap=1 且 Pos1 被占 → 拒绝。
	f = newNeidanFixture(t)
	f.st.NeidanCap = 1
	f.call(t, 1542, []interface{}{int32(1002)})
	if f.st.NeidanPack[1].OwnerID != 7 {
		t.Fatalf("满格仍取回了：%+v", f.st.NeidanPack[1])
	}
	f.wantSync(t, -1, 1, 1001)
	f.noMoreFrames(t)
}

func TestNeidanEquipSuccess(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1543, []interface{}{int32(1001), int32(7)})
	s := f.st.NeidanPack[0]
	if s.OwnerID != 7 || s.Pos != 2 {
		t.Fatalf("装备后 owner=%d pos=%d，期望 7/2", s.OwnerID, s.Pos)
	}
	f.wantSync(t, 7, 2, 1002, 1001)
	f.wantSync(t, -1, 15)
	args := f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	neidanWantI32(t, args[0], 1001, "put_on_summ.neidan_id")
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)
}

// ---- T3：炼化 / 召唤 ----

func TestNeidanLianhua(t *testing.T) {
	// 空包：FirstRoll 产出一枚并 +100 经验（ND 1 级需 100 → 直接升 2 级）。
	f := newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1537, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("炼化未产出：%+v", f.st.NeidanPack)
	}
	got := f.st.NeidanPack[0]
	if got.Level != 1 || got.Exp != 0 || got.Pos != 1 || got.OwnerID != -1 {
		t.Fatalf("首次炼化产物不符：%+v（期望 1 级/0 经验/英雄 Pos1）", got)
	}
	args := f.frameArgs(t, 1526, f.nextFrame(t, 1526))
	// 凡火炼化后按概率升 2 档或断火回 1。
	if next := args[0].(int32); next != 1 && next != 2 {
		t.Fatalf("lianhua_step=%d，期望 1 或 2", next)
	}
	f.frameArgs(t, 1524, f.nextFrame(t, 1524))
	args = f.frameArgs(t, 1525, f.nextFrame(t, 1525))
	neidanWantI32(t, args[0], 999, "lianhua_cnt")
	f.wantSync(t, -1, 15, int32(got.ID))
	f.wantUp(t, int32(got.ID))
	f.noMoreFrames(t)
}

// TestNeidanLianhuaProducesNew 已有内丹时，炼化必须产出新的一枚，不能吞掉经验。
func TestNeidanLianhuaProducesNew(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack[0].Exp = 50
	f.call(t, 1537, []interface{}{int32(4)})
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("炼化后内丹数=%d，期望 3（原两枚 + 新产出一枚）", len(f.st.NeidanPack))
	}
	old := f.st.NeidanPack[0]
	if old.Level != 1 || old.Exp != 50 {
		t.Fatalf("原有内丹被改动：%+v", old)
	}
	got := f.st.NeidanPack[2]
	if got.OwnerID != -1 || got.Pos != 2 || got.Level != 1 || got.Exp != 0 {
		t.Fatalf("新产出内丹不符：%+v", got)
	}
	args := f.frameArgs(t, 1526, f.nextFrame(t, 1526))
	// 4 档炼化后按概率升 5 档或断火回 1。
	if next := args[0].(int32); next != 1 && next != 5 {
		t.Fatalf("lianhua_step=%d，期望 1 或 5", next)
	}
}

func TestNeidanLianhuaStepWrap(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1537, []interface{}{int32(5)})
	args := f.frameArgs(t, 1526, f.nextFrame(t, 1526))
	neidanWantI32(t, args[0], 1, "lianhua_step 第 5 阶后回 1")
}

// TestNeidanStepAfter 火焰升档：按概率升一档，失败或到顶回凡火。
func TestNeidanStepAfter(t *testing.T) {
	if got := neidanStepAfter(1, 0); got != 2 {
		t.Fatalf("1 档 roll=0 应升到 2，得到 %d", got)
	}
	if got := neidanStepAfter(1, neidanStepUpChance[1]); got != 1 {
		t.Fatalf("1 档 roll=%d 应断火回 1，得到 %d", neidanStepUpChance[1], got)
	}
	if got := neidanStepAfter(2, neidanStepUpChance[2]-1); got != 3 {
		t.Fatalf("2 档临界 roll 应升到 3，得到 %d", got)
	}
	if got := neidanStepAfter(5, 0); got != 1 {
		t.Fatalf("5 档炼化后应回 1，得到 %d", got)
	}
	if got := neidanStepAfter(0, 0); got != 1 {
		t.Fatalf("非法档位应回 1，得到 %d", got)
	}
}

func TestNeidanLianhuaMaxLevel(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack[0].Level = 12
	f.st.NeidanPack[0].Exp = 0
	f.call(t, 1537, []interface{}{int32(1)})
	if s := f.st.NeidanPack[0]; s.Level != 12 || s.Exp != 0 {
		t.Fatalf("12 级内丹被改动：level=%d exp=%d", s.Level, s.Exp)
	}
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("炼化仍应产出新丹：%+v", f.st.NeidanPack)
	}
}

func TestNeidanAutoLianhua(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = nil
	f.call(t, 1533, []interface{}{})
	got := len(f.st.NeidanPack)
	// 重复「凡火起炼到断火」，生成数量按包裹已开孔位，最多补齐空位。
	if got < 1 || got > int(fs2server.NeidanCapOf(f.st)) {
		t.Fatalf("一键炼化产出=%d 枚，期望 1..%d（包裹孔位）", got, fs2server.NeidanCapOf(f.st))
	}
	for i, s := range f.st.NeidanPack {
		if s.OwnerID != -1 || s.Pos != int32(i+1) || s.Level != 1 || s.Exp != 0 {
			t.Fatalf("第 %d 枚产物不符：%+v", i, s)
		}
	}
	args := f.frameArgs(t, 1526, f.nextFrame(t, 1526))
	neidanWantI32(t, args[0], 1, "lianhua_step 一键炼化结束回凡火")
	f.frameArgs(t, 1524, f.nextFrame(t, 1524))
	f.frameArgs(t, 1525, f.nextFrame(t, 1525))
	ids := make([]int32, 0, len(f.st.NeidanPack))
	for _, s := range f.st.NeidanPack {
		ids = append(ids, int32(s.ID))
	}
	f.wantSync(t, -1, 15, ids...)
	f.wantUp(t, ids[len(ids)-1])
	f.noMoreFrames(t)
}

func TestNeidanZhaohuan(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1544, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("召唤后内丹数=%d，期望 3", len(f.st.NeidanPack))
	}
	if f.st.Yuanbao != 10000-100 {
		t.Fatalf("Yuanbao=%d，期望 %d", f.st.Yuanbao, 10000-100)
	}
	s := f.st.NeidanPack[2]
	if s.OwnerID != -1 || s.Pos != 2 || s.Level != 1 || s.Exp != 0 {
		t.Fatalf("新内丹落库不符：%+v", s)
	}
	got := f.frameArgs(t, 1523, f.nextFrame(t, 1523))
	m := neidanAsMap(t, got[0], "neidan_t")
	neidanWantI32(t, m["id"], int32(s.ID), "neidan_t.id")
	neidanWantI32(t, m["iPos"], 2, "neidan_t.iPos")
	if _, ok := neidancfg.NeidanTypeIDBySType(m["sType"].(string)); !ok {
		t.Fatalf("产出的 sType=%v 不在配置表", m["sType"])
	}
	args := f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, args[0], 1, "zhaohuan_result")
	f.noMoreFrames(t)
}

func TestNeidanZhaohuanFlag2AndFailures(t *testing.T) {
	// flag=2 半价 50。
	f := newNeidanFixture(t)
	f.call(t, 1544, []interface{}{int32(2)})
	if f.st.Yuanbao != 10000-50 {
		t.Fatalf("flag=2 Yuanbao=%d，期望 %d", f.st.Yuanbao, 10000-50)
	}
	f.frameArgs(t, 1523, f.nextFrame(t, 1523))
	f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	f.noMoreFrames(t)

	// 余额不足：不扣费不产出。
	f = newNeidanFixture(t)
	f.st.Yuanbao = 50
	n := len(f.st.NeidanPack)
	f.call(t, 1544, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != n || f.st.Yuanbao != 50 {
		t.Fatalf("余额不足仍产出/扣费：n=%d yuanbao=%d", len(f.st.NeidanPack), f.st.Yuanbao)
	}
	args := f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, args[0], 0, "zhaohuan_result")
	f.noMoreFrames(t)

	// 背包满：cap=1 且英雄已有 1 枚。
	f = newNeidanFixture(t)
	f.st.NeidanCap = 1
	n = len(f.st.NeidanPack)
	f.call(t, 1544, []interface{}{int32(1)})
	if len(f.st.NeidanPack) != n || f.st.Yuanbao != 10000 {
		t.Fatalf("背包满仍产出/扣费：n=%d yuanbao=%d", len(f.st.NeidanPack), f.st.Yuanbao)
	}
	args = f.frameArgs(t, 1531, f.nextFrame(t, 1531))
	neidanWantI32(t, args[0], 0, "zhaohuan_result 背包满")
	f.noMoreFrames(t)
}

// ---- T4：合并 ----

func TestNeidanMergeAll(t *testing.T) {
	f := newNeidanFixture(t)
	// 英雄三枚同类型：1001(L1,E5)、1003(L1,E7)、1004(L2,E3)；灵兽 1002 不参与。
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 1003, TypeID: 1001, OwnerID: -1, Pos: 2, Exp: 7, Level: 1, SType: "ND01001"},
		fs2server.NeidanSlot{ID: 1004, TypeID: 1001, OwnerID: -1, Pos: 3, Exp: 3, Level: 2, SType: "ND01001"},
	)
	f.call(t, 1539, []interface{}{})
	// 主丹 1004（等级最高），两枚副丹各按保底 100：3+100+100=203 → 3 级余 3。
	var main *fs2server.NeidanSlot
	for i := range f.st.NeidanPack {
		if f.st.NeidanPack[i].ID == 1004 {
			main = &f.st.NeidanPack[i]
		}
	}
	if main == nil {
		t.Fatalf("主丹 1004 被误删：%+v", f.st.NeidanPack)
	}
	if main.Level != 3 || main.Exp != 3 {
		t.Fatalf("主丹 level=%d exp=%d，期望 3/3", main.Level, main.Exp)
	}
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("合并后内丹数=%d，期望 2（主丹 + 灵兽）", len(f.st.NeidanPack))
	}
	f.wantDel(t, -1, 1001, 1003)
	f.wantSync(t, -1, 15, 1004)
	f.wantUp(t, 1004)
	f.noMoreFrames(t)
}

func TestNeidanMergeUpgrades(t *testing.T) {
	f := newNeidanFixture(t)
	// 主丹 2002（E200）吸收 2001、2003 各保底 100 → 400 → L3 余 100。
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 2001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 0, Level: 1, SType: "ND01001"},
		{ID: 2002, TypeID: 1001, OwnerID: -1, Pos: 2, Exp: 200, Level: 1, SType: "ND01001"},
		{ID: 2003, TypeID: 1001, OwnerID: -1, Pos: 3, Exp: 100, Level: 1, SType: "ND01001"},
	}
	f.call(t, 1539, []interface{}{})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("合并后应剩 1 枚：%+v", f.st.NeidanPack)
	}
	s := f.st.NeidanPack[0]
	if s.ID != 2002 { // 同级经验最多
		t.Fatalf("主丹 id=%d，期望 2002", s.ID)
	}
	if s.Level != 3 || s.Exp != 100 {
		t.Fatalf("升级后 level=%d exp=%d，期望 3/100", s.Level, s.Exp)
	}
}

func TestNeidanMergeDifferentTypeAndMaxLevel(t *testing.T) {
	f := newNeidanFixture(t)
	// 不同类型不合并；12 级主丹吸收后经验清零。
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 3001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 0, Level: 12, SType: "ND01001"},
		{ID: 3002, TypeID: 1001, OwnerID: -1, Pos: 2, Exp: 999, Level: 3, SType: "ND01001"},
		{ID: 3003, TypeID: 1002, OwnerID: -1, Pos: 3, Exp: 5, Level: 1, SType: "ND01002"},
	}
	f.call(t, 1539, []interface{}{})
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("合并后应剩 2 枚（1001 主丹 + 1002）：%+v", f.st.NeidanPack)
	}
	if s := f.st.NeidanPack[0]; s.ID != 3001 || s.Level != 12 || s.Exp != 0 {
		t.Fatalf("12 级主丹异常：%+v", s)
	}
}

func TestNeidanMergeNothing(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1539, []interface{}{})
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("无可合项却改了包：%+v", f.st.NeidanPack)
	}
	f.wantDel(t, -1)
	f.wantSync(t, -1, 15, 1001)
	f.wantUp(t, -1)
	f.noMoreFrames(t)
}

// ---- T5：装备拒绝 ----

func TestNeidanEquipRejectRealm(t *testing.T) {
	f := newNeidanFixture(t)
	// ND01005 需境界 3，灵兽 7 只有境界 2。
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 4001, TypeID: 1005, OwnerID: -1, Pos: 2, Level: 1, SType: "ND01005"})
	f.call(t, 1543, []interface{}{int32(4001), int32(7)})
	if s := f.st.NeidanPack[2]; s.OwnerID != -1 {
		t.Fatalf("境界不足仍装备：%+v", s)
	}
	f.wantSync(t, 7, 2, 1002)
	f.noMoreFrames(t)
}

func TestNeidanEquipRejectDuplicateType(t *testing.T) {
	f := newNeidanFixture(t)
	// 先把 1001 装到灵兽 8，再装同 typeid 的另一枚。
	f.call(t, 1543, []interface{}{int32(1001), int32(8)})
	f.wantSync(t, 8, 4, 1001)
	f.wantSync(t, -1, 15)
	f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	f.wantSummonInfo(t, 8)

	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 4002, TypeID: 1001, OwnerID: -1, Pos: 2, Level: 1, SType: "ND01001"})
	f.call(t, 1543, []interface{}{int32(4002), int32(8)})
	if s := f.st.NeidanPack[2]; s.OwnerID != -1 {
		t.Fatalf("重复 type 仍装备：%+v", s)
	}
	f.wantSync(t, 8, 4, 1001)
	f.noMoreFrames(t)
}

func TestNeidanEquipRejectConflict(t *testing.T) {
	f := newNeidanFixture(t)
	conflictID, ok := neidancfg.NeidanTypeIDByName("一气三清")
	if !ok {
		t.Fatalf("配置表缺「一气三清」")
	}
	f.call(t, 1543, []interface{}{int32(1001), int32(8)})
	f.wantSync(t, 8, 4, 1001)
	f.wantSync(t, -1, 15)
	f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	f.wantSummonInfo(t, 8)

	f.st.NeidanPack = append(f.st.NeidanPack, fs2server.NeidanSlot{
		ID: 4003, TypeID: conflictID, OwnerID: -1, Pos: 2, Level: 1, SType: "ND01002",
	})
	f.call(t, 1543, []interface{}{int32(4003), int32(8)})
	if s := f.st.NeidanPack[2]; s.OwnerID != -1 {
		t.Fatalf("互斥仍装备：%+v", s)
	}
	f.wantSync(t, 8, 4, 1001)
	f.noMoreFrames(t)
}

func TestNeidanEquipRejectFull(t *testing.T) {
	f := newNeidanFixture(t)
	// 灵兽 7 已有 1002；再装 1003 占满 2 格，第三枚被拒。
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 4004, TypeID: 1002, OwnerID: -1, Pos: 2, Level: 1, SType: "ND01002"},
		fs2server.NeidanSlot{ID: 4005, TypeID: 1003, OwnerID: -1, Pos: 3, Level: 1, SType: "ND01003"})
	f.call(t, 1543, []interface{}{int32(4004), int32(7)})
	f.wantSync(t, 7, 2, 1002, 4004)
	f.wantSync(t, -1, 15, 1001, 4005)
	f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	f.wantSummonInfo(t, 7)

	f.call(t, 1543, []interface{}{int32(4005), int32(7)})
	if s := f.st.NeidanPack[3]; s.OwnerID != -1 {
		t.Fatalf("满格仍装备：%+v", s)
	}
	f.wantSync(t, 7, 2, 1002, 4004)
	f.noMoreFrames(t)
}

// ---- 注册性 + 空档安全 ----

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

// TestNeidanDragForceMergeDifferentType 不同名普通丹拖到一起：主丹吞副丹累计经验。
func TestNeidanDragForceMergeDifferentType(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 0, Level: 1, SType: "ND01001"},  // 气吞山河
		{ID: 1003, TypeID: 1003, OwnerID: -1, Pos: 2, Exp: 50, Level: 1, SType: "ND01003"}, // 仙人指路
	}
	f.call(t, 1536, []interface{}{int32(1003), int32(-1), int32(1)})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("副丹未被合并删除：%+v", f.st.NeidanPack)
	}
	s := f.st.NeidanPack[0]
	// 不同名强制合并：保底 100 后打 8 折 = 80，1 级主丹未升级。
	if s.ID != 1001 || s.TypeID != 1001 || s.Level != 1 || s.Exp != 80 {
		t.Fatalf("主丹异常：%+v", s)
	}
	f.wantDel(t, -1, 1003)
	f.wantSync(t, -1, 15, 1001)
	f.wantUp(t, 1001)
	f.noMoreFrames(t)
}

// TestNeidanDragMerge 拖拽合并：拖拽的为副丹、目标格为主丹，主丹吞经验、副丹删除。
func TestNeidanDragMerge(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 6001, TypeID: 1001, OwnerID: -1, Pos: 2, Exp: 50, Level: 1, SType: "ND01001"})
	f.call(t, 1536, []interface{}{int32(6001), int32(-1), int32(1)})
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("副丹未被删除：%+v", f.st.NeidanPack)
	}
	if s := f.st.NeidanPack[0]; s.ID != 1001 || s.Level != 2 || s.Exp != 0 {
		t.Fatalf("主丹等级/经验=%d/%d，期望 2/0（副丹 50 经验按保底 100 折算）", s.Level, s.Exp)
	}
	f.wantDel(t, -1, 6001)
	f.wantSync(t, -1, 15, 1001)
	f.wantUp(t, 1001)
	f.noMoreFrames(t)
}

// TestNeidanDragMergeHighLevel 副丹已升级，主丹应拿到它升级消耗掉的全部经验。
func TestNeidanDragMergeHighLevel(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 0, Level: 1, SType: "ND01001"},
		{ID: 6002, TypeID: 1001, OwnerID: -1, Pos: 2, Exp: 0, Level: 3, SType: "ND01001"},
	}
	f.call(t, 1536, []interface{}{int32(6002), int32(-1), int32(1)})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("副丹未被删除：%+v", f.st.NeidanPack)
	}
	s := f.st.NeidanPack[0]
	// ND01001 3 级累计经验 = Need(1)+Need(2) = 100+200 = 300 → 主丹升到 3 级。
	if s.ID != 1001 || s.Level != 3 || s.Exp != 0 {
		t.Fatalf("主丹等级/经验=%d/%d，期望 3/0", s.Level, s.Exp)
	}
}

// TestNeidanDragMergeCrossOwner 英雄副丹拖到灵兽身上的同名主丹，跨 owner 合并并刷新 406。
func TestNeidanDragMergeCrossOwner(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Exp: 50, Level: 1, SType: "ND01001"},
		{ID: 1002, TypeID: 1001, OwnerID: 7, Pos: 1, Exp: 0, Level: 1, SType: "ND01001"},
	}
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(1)})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("跨 owner 合并没有删除副丹：%+v", f.st.NeidanPack)
	}
	if s := f.st.NeidanPack[0]; s.ID != 1002 || s.Level != 2 || s.Exp != 0 {
		t.Fatalf("灵兽主丹等级/经验=%d/%d，期望 2/0（同名合并保底 100）：%+v", s.Level, s.Exp, s)
	}
	f.wantDel(t, -1, 1001)
	f.wantSync(t, 7, 2, 1002)
	f.wantSync(t, -1, 15)
	f.wantUp(t, 1002)
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)
}

// TestNeidanMergeSameNameDifferentGrade 同名不同品质档（一气三清 2010/3012/4010）
// 必须视为同一类型合并，优先保留品质最高（grow4）的主丹（用户口径 2026-12-13）。
func TestNeidanMergeSameNameDifferentGrade(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 5001, TypeID: 3012, OwnerID: -1, Pos: 1, Exp: 0, Level: 1, SType: "ND03012"},
		{ID: 5002, TypeID: 2010, OwnerID: -1, Pos: 2, Exp: 50, Level: 1, SType: "ND02010"},
		{ID: 5003, TypeID: 4010, OwnerID: -1, Pos: 3, Exp: 20, Level: 1, SType: "ND04010"},
	}
	f.call(t, 1539, []interface{}{})
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("同名不同品质未合并：%+v", f.st.NeidanPack)
	}
	s := f.st.NeidanPack[0]
	if s.ID != 5003 {
		t.Fatalf("主丹 id=%d，期望品质最高的 5003（grow4）", s.ID)
	}
	f.wantDel(t, -1, 5001, 5002)
	f.wantSync(t, -1, 15, 5003)
	f.wantUp(t, 5003)
	f.noMoreFrames(t)
}

// TestNeidanEquipByTypeID 兼容客户端传灵兽类型 id（typeid）而非实例 id 的情况。
func TestNeidanEquipByTypeID(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1543, []interface{}{int32(1001), int32(11011)})
	s := f.st.NeidanPack[0]
	if s.OwnerID != 7 {
		t.Fatalf("按 typeid 装备后 owner=%d，期望 7", s.OwnerID)
	}
	f.wantSync(t, 7, 2, 1002, 1001)
	f.wantSync(t, -1, 15)
	f.frameArgs(t, 1528, f.nextFrame(t, 1528))
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)
}

// TestNeidanDragIdxZero 兼容格子索引 0 起：idx=0 视作第 1 格。
func TestNeidanDragIdxZero(t *testing.T) {
	f := newNeidanFixture(t)
	f.call(t, 1536, []interface{}{int32(1001), int32(7), int32(0)})
	// idx=0 视作 1；目标格已有普通内丹，按强制合并处理：1002 为主丹吞掉 1001。
	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("合并后应只剩 1 枚：%+v", f.st.NeidanPack)
	}
	if s := f.st.NeidanPack[0]; s.ID != 1002 || s.OwnerID != 7 || s.Pos != 1 {
		t.Fatalf("主丹异常：%+v", s)
	}
	f.wantDel(t, -1, 1001)
	f.wantSync(t, 7, 2, 1002)
	f.wantSync(t, -1, 15)
	f.wantUp(t, 1002)
	f.wantSummonInfo(t, 7)
	f.noMoreFrames(t)
}

func TestNeidanStateJSONRoundTrip(t *testing.T) {
	f := newNeidanFixture(t)
	b, err := json.Marshal(f.st.NeidanPack)
	if err != nil {
		t.Fatalf("json.Marshal NeidanPack: %v", err)
	}
	if len(b) == 0 {
		t.Fatalf("NeidanPack JSON 为空")
	}
}

// TestNeidanDragFeedOrb 经验球作为副丹拖到普通内丹上：主丹加固定经验，副丹删除。
func TestNeidanDragFeedOrb(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 7001, TypeID: 5001, OwnerID: -1, Pos: 2, Level: 1, SType: "ND05001"})
	f.call(t, 1536, []interface{}{int32(7001), int32(-1), int32(1)})
	if len(f.st.NeidanPack) != 2 {
		t.Fatalf("经验球未被删除：%+v", f.st.NeidanPack)
	}
	// ND01001 需求 100/200/400/700：+1200 → L4 余 500。
	s := f.st.NeidanPack[0]
	if s.ID != 1001 || s.Level != 4 || s.Exp != 500 {
		t.Fatalf("主丹 id=%d level=%d exp=%d，期望 1001/4/500", s.ID, s.Level, s.Exp)
	}
	f.wantDel(t, -1, 7001)
	f.wantSync(t, -1, 15, 1001)
	f.wantUp(t, 1001)
	f.noMoreFrames(t)
}

// TestNeidanDragFeedOrbSmall 经验珠（+120 经验）吞噬：1001 升到 2 级余 20。
func TestNeidanDragFeedOrbSmall(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 7002, TypeID: 5002, OwnerID: -1, Pos: 2, Level: 1, SType: "ND05002"})
	f.call(t, 1536, []interface{}{int32(7002), int32(-1), int32(1)})
	s := f.st.NeidanPack[0]
	if s.ID != 1001 || s.Level != 2 || s.Exp != 20 {
		t.Fatalf("主丹 id=%d level=%d exp=%d，期望 1001/2/20", s.ID, s.Level, s.Exp)
	}
}

// TestNeidanDragTwoOrbsSwap 两枚经验球之间不互相吞噬，只交换位置。
func TestNeidanDragTwoOrbsSwap(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Level: 1, SType: "ND01001"},
		{ID: 7005, TypeID: 5002, OwnerID: -1, Pos: 2, Level: 1, SType: "ND05002"},
		{ID: 7006, TypeID: 5001, OwnerID: -1, Pos: 3, Level: 1, SType: "ND05001"},
	}
	f.call(t, 1536, []interface{}{int32(7006), int32(-1), int32(2)})
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("经验球被误删：%+v", f.st.NeidanPack)
	}
	if s := f.st.NeidanPack[2]; s.ID != 7006 || s.Pos != 2 {
		t.Fatalf("7006 未换到 pos=2：%+v", s)
	}
	if s := f.st.NeidanPack[1]; s.ID != 7005 || s.Pos != 3 {
		t.Fatalf("7005 未换到 pos=3：%+v", s)
	}
	f.wantSync(t, -1, 15, 1001, 7006, 7005)
	f.noMoreFrames(t)
}

// TestNeidanEquipOrbReject 经验球/经验珠不能装备到灵兽。
func TestNeidanEquipOrbReject(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = append(f.st.NeidanPack,
		fs2server.NeidanSlot{ID: 7003, TypeID: 5002, OwnerID: -1, Pos: 2, Level: 1, SType: "ND05002"})
	f.call(t, 1543, []interface{}{int32(7003), int32(7)})
	s := f.st.NeidanPack[2]
	if s.ID != 7003 || s.OwnerID != -1 {
		t.Fatalf("经验球被装备了：%+v", s)
	}
	f.wantSync(t, 7, 2, 1002)
	f.noMoreFrames(t)
}

// TestNeidanMergeAllSkipsOrbs 一键合并不得吞噬经验球。
func TestNeidanMergeAllSkipsOrbs(t *testing.T) {
	f := newNeidanFixture(t)
	f.st.NeidanPack = []fs2server.NeidanSlot{
		{ID: 1001, TypeID: 1001, OwnerID: -1, Pos: 1, Level: 1, SType: "ND01001"},
		{ID: 7004, TypeID: 5002, OwnerID: -1, Pos: 2, Level: 1, SType: "ND05002"},
		{ID: 7005, TypeID: 5002, OwnerID: -1, Pos: 3, Level: 1, SType: "ND05002"},
	}
	f.call(t, 1539, []interface{}{})
	if len(f.st.NeidanPack) != 3 {
		t.Fatalf("一键合并误吞经验球：%+v", f.st.NeidanPack)
	}
	f.wantDel(t, -1)
	f.wantSync(t, -1, 15, 1001, 7004, 7005)
	args := f.frameArgs(t, 1530, f.nextFrame(t, 1530))
	neidanWantI32(t, args[0], -1, "up_info.neidan_id")
	f.noMoreFrames(t)
}

// TestNeidanDragMergePrefersHigherGrow 同类型合并时品质高的当主丹（与拖拽方向无关）。
func TestNeidanDragMergePrefersHigherGrow(t *testing.T) {
	f := newNeidanFixture(t)
	// 1001 = grow1（气吞山河）；把第二枚改成 2001 = grow2 同名，放回英雄收纳第 2 格。
	f.st.NeidanPack[1].TypeID = 2001
	f.st.NeidanPack[1].SType = "ND02001"
	f.st.NeidanPack[1].OwnerID = -1
	f.st.NeidanPack[1].Pos = 2

	// 把高品质（2001，第 2 格）拖到低品质（1001，第 1 格）。
	f.call(t, 1536, []interface{}{int32(1002), int32(-1), int32(1)})

	if len(f.st.NeidanPack) != 1 {
		t.Fatalf("合并后应只剩高品质丹：%+v", f.st.NeidanPack)
	}
	kept := f.st.NeidanPack[0]
	if kept.ID != 1002 || kept.TypeID != 2001 {
		t.Fatalf("应保留高品质丹（ID=1002/type=2001），实得 %+v", kept)
	}
	if kept.Exp == 0 {
		t.Fatalf("高品质丹应吸收到经验：%+v", kept)
	}
}

// TestNeidanMergeAllKeepsHigherGrow 一键合并同组内优先保留品质高的（即使等级更低）。
func TestNeidanMergeAllKeepsHigherGrow(t *testing.T) {
	f := newNeidanFixture(t)
	// 1001 grow1 等级 10；追加 2001 grow2 等级 1，同名「气吞山河」。
	f.st.NeidanPack[0].Level = 10
	f.st.NeidanPack = append(f.st.NeidanPack, fs2server.NeidanSlot{
		ID: 2001, TypeID: 2001, OwnerID: -1, Pos: 2, Level: 1, SType: "ND02001",
	})
	f.call(t, 1539, []interface{}{})
	for _, s := range f.st.NeidanPack {
		if s.ID == 1001 {
			t.Fatalf("低品质 1001 应被吸收：%+v", f.st.NeidanPack)
		}
	}
	var kept bool
	for _, s := range f.st.NeidanPack {
		if s.ID == 2001 {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("应保留 grow2 的高品质丹：%+v", f.st.NeidanPack)
	}
}

// TestNeidanAutoOrangeRatio 一键炼化每枚出橙色（grow4）的综合几率约 2%。
func TestNeidanAutoOrangeRatio(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	total, orange := 0, 0
	for round := 0; round < 20000; round++ {
		step := int32(1)
		for {
			id, ok := neidancfg.NeidanRollTypeAtStep(step, rng)
			if !ok {
				break
			}
			total++
			if c, ok := neidancfg.NeidanItem(id); ok && c.FeedExp == 0 && c.Grow == 4 {
				orange++
			}
			step = neidanStepAfter(step, rng.Intn(100))
			if step == 1 {
				break
			}
		}
	}
	ratio := float64(orange) / float64(total)
	if ratio < 0.018 || ratio > 0.022 {
		t.Fatalf("一键橙色综合=%.3f%%，期望约 2%%", ratio*100)
	}
}
