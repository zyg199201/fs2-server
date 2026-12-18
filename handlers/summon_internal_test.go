package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	proto "fs2server/internal/protocol"
	summonpkg "fs2server/internal/summon"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fs2server"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.In 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对 fid / struct 布局 / 参数个数。

func loadSummonCfg(t *testing.T) *proto.RpcConfig {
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

type summonFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newSummonFixture(t *testing.T) *summonFixture {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:      91001,
		Name:     "summon-test",
		Cash:     100000,
		Yuanbao:  10000,
		BagState: fs2server.BagState{Items: map[string]uint32{}},
		SummonState: fs2server.SummonState{
			PetIcon:       1,
			FightSummonID: 1,
		},
	}
	s1 := fs2server.NewSummonInstance(1, 11011)
	s1.Pos, s1.Name, s1.Grade, s1.Att, s1.Spe, s1.Def = 0, "小灰", 1, 10, 5, 8
	s1.Qinmi = 5
	s1.Skills = []string{"skill_raw_1"}
	s1.SkillLib = []string{"skill_a", "skill_b"} // 原始 id，不能带等级后缀
	s1.TalentSkills = []string{"talent_a"}
	s2 := fs2server.NewSummonInstance(2, 11012)
	s2.Pos, s2.Name, s2.Grade = 1, "小黄", 2
	st.Summons = []fs2server.SummonInstance{s1, s2}

	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterSummonHandlers(d, cfg)
	return &summonFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 从真实 wire 出发解包并投递给 handler，再在测试 goroutine 里执行 Apply。
func (f *summonFixture) call(t *testing.T, fid int, values []interface{}) []interface{} {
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
	// Apply 末尾必须投一条 SaveMsg（SaveAfter 落盘）：这里断言后清掉，
	// 避免下一条 C2S 冒烟时被误当成状态消息。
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

func (f *summonFixture) fidOf(name string) int {
	fi := f.cfg.ByName(name)
	if fi == nil {
		return 0
	}
	return fi.ID
}

func (f *summonFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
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

func (f *summonFixture) noMoreFrames(t *testing.T) {
	t.Helper()
	if len(f.actor.Out) != 0 {
		t.Fatalf("多发了 %d 帧 S2C", len(f.actor.Out))
	}
}

// nextFrameOf 跳过前置通知帧（367/365 等），返回目标 fid 的解包参数。
func (f *summonFixture) nextFrameOf(t *testing.T, wantFID int) []interface{} {
	t.Helper()
	for i := 0; i < 8; i++ {
		select {
		case b := <-f.actor.Out:
			p, err := proto.ParseFPacket(b)
			if err != nil {
				t.Fatalf("解析 S2C: %v", err)
			}
			if int(p.PID()) == wantFID {
				return f.frameArgs(t, wantFID, p)
			}
		default:
			t.Fatalf("未收到 S2C fid=%d", wantFID)
		}
	}
	t.Fatalf("帧过多仍未找到 fid=%d", wantFID)
	return nil
}

func (f *summonFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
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

func summonWantI32(t *testing.T, got interface{}, want int32, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %d", where, got, want)
	}
}

func summonWantString(t *testing.T, got interface{}, want string, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %q", where, got, want)
	}
}

func asMap(t *testing.T, v interface{}, where string) map[string]interface{} {
	t.Helper()
	m, ok := v.(map[string]interface{})
	if !ok {
		t.Fatalf("%s 不是 map：%T", where, v)
	}
	return m
}

func asStrings(t *testing.T, v interface{}, where string) []interface{} {
	t.Helper()
	s, ok := v.([]interface{})
	if !ok {
		t.Fatalf("%s 不是 []interface{}：%T", where, v)
	}
	return s
}

// ifaceJoin 把 S2C 解出来的字符串数组压成 "a,b,c"，便于和 PlayerState 里的
// []string 直接比对（两边元素类型不同，reflect.DeepEqual 会误判）。
func ifaceJoin(v interface{}) string {
	a, ok := v.([]interface{})
	if !ok {
		return fmt.Sprintf("<%T>", v)
	}
	parts := make([]string, 0, len(a))
	for _, x := range a {
		parts = append(parts, fmt.Sprint(x))
	}
	return strings.Join(parts, ",")
}

// ---- 重点 6 条端到端 ----

// TestSummonSetFight 覆盖 432：改 FightSummonID，0=取消出战，各回一帧 395。
func TestSummonSetFight(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_set_summon_fight")
	if fid != 432 {
		t.Fatalf("set_summon_fight fid=%d want=432", fid)
	}
	args := f.call(t, fid, []interface{}{int32(2)})
	if len(args) != 1 {
		t.Fatalf("UnpackCall 产出 %d 参，期望 1", len(args))
	}
	if f.st.FightSummonID != 2 {
		t.Fatalf("FightSummonID=%d，期望 2", f.st.FightSummonID)
	}
	reply := f.frameArgs(t, 395, f.nextFrame(t, 395))
	if len(reply) != 1 {
		t.Fatalf("395 参数数=%d，期望 1", len(reply))
	}
	summonWantI32(t, reply[0], 2, "395 summon_id")

	f.call(t, fid, []interface{}{int32(0)})
	if f.st.FightSummonID != 0 {
		t.Fatalf("取消出战失败：FightSummonID=%d", f.st.FightSummonID)
	}
	reply = f.frameArgs(t, 395, f.nextFrame(t, 395))
	summonWantI32(t, reply[0], 0, "395 取消出战")
	f.noMoreFrames(t)
}

// TestSummonPawnlist 覆盖 447：0 参 → 413 容量帧（不回 414 打开面板——
// 414 会 panel.open，寄存面板被 home_mgr.leave 等路径 get_panel 惰性创建时
// init 发 447，回 414 就把面板凭空打开，体感"战斗开始时弹出灵兽寄存菜单"）。
func TestSummonPawnlist(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_pawnlist")
	if fid != 447 {
		t.Fatalf("summon_pawnlist fid=%d want=447", fid)
	}
	args := f.call(t, fid, []interface{}{})
	if len(args) != 0 {
		t.Fatalf("447 解出 %d 参，期望 0", len(args))
	}
	reply := f.frameArgs(t, 413, f.nextFrame(t, 413))
	if len(reply) != 1 {
		t.Fatalf("413 参数数=%d，期望 1（容量）", len(reply))
	}
	if got, ok := reply[0].(int32); !ok || got != 4 {
		t.Fatalf("413 容量=%v，期望 4", reply[0])
	}
	// noMoreFrames 隐含断言：414（打开面板）不再出现
	f.noMoreFrames(t)
}

// TestSummonSwap 覆盖 461：参数是实例 id，交换两实例 Pos，回两帧 406。
func TestSummonSwap(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_swap")
	if fid != 461 {
		t.Fatalf("summon_swap fid=%d want=461", fid)
	}
	f.call(t, fid, []interface{}{int32(1), int32(2)})
	if got := f.st.Summons[0].Pos; got != 1 {
		t.Fatalf("Summons[0].Pos=%d，期望 1", got)
	}
	if got := f.st.Summons[1].Pos; got != 0 {
		t.Fatalf("Summons[1].Pos=%d，期望 0", got)
	}
	for _, wantID := range []int32{1, 2} {
		reply := f.frameArgs(t, 406, f.nextFrame(t, 406))
		if len(reply) != 3 {
			t.Fatalf("406 参数数=%d，期望 3", len(reply))
		}
		s := asMap(t, reply[0], "406 summon_t")
		summonWantI32(t, s["summid"], wantID, "406 summid")
		summonWantI32(t, s["pos"], 2-wantID, "406 pos")
		skills := asMap(t, reply[1], "406 summon_skill_t")
		lib := asStrings(t, skills["SkillLib"], "406 SkillLib")
		if wantID == 1 && (len(lib) != 2 || lib[0] != "skill_a" || lib[1] != "skill_b") {
			t.Fatalf("406 SkillLib 必须发原始 id（不带等级后缀）：%v", lib)
		}
		if eff := asStrings(t, reply[2], "406 effect_list"); len(eff) != 0 {
			t.Fatalf("406 effect_list 应为空：%v", eff)
		}
	}
	f.noMoreFrames(t)
}

// TestSummonLianyao 覆盖 443（只算草稿）+ 463（确认才写回）。
//
// 客户端确认面板明确提示「关闭会导致新属性无法保存」
// （summon_lianyao_confirm_panel.lua.dec:331），所以 443 不能直接改实例资质：
// 玩家关掉面板时服务端不得留下任何属性变化。
func TestSummonLianyao(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_lianyao")
	if fid != 443 {
		t.Fatalf("summon_lianyao fid=%d want=443", fid)
	}
	// 炼妖石 3 个（普通炼妖消耗 1）。Items 与 BagStacks 同步，避免 NormalizeBag
	// 的差额合并把测试注入的堆清掉。
	f.st.Items = map[string]uint32{"ZH00004": 3}
	f.st.BagStacks = []fs2server.BagStack{{InstID: 9001, CType: "ZH00004", Amount: 3, Slot: 1}}

	before := f.st.Summons[0]
	cfg := summonpkg.SummonProp(before.TypeID)

	f.call(t, fid, []interface{}{int32(1)})
	s := f.st.Summons[0]

	// 等级不变：炼妖不再升级。
	if s.Grade != before.Grade {
		t.Fatalf("炼妖不应改变等级：grade=%d want=%d", s.Grade, before.Grade)
	}
	if s.Lianyao != before.Lianyao+1 {
		t.Fatalf("lianyao=%d want=%d", s.Lianyao, before.Lianyao+1)
	}
	// 确认前实例资质必须原样（关闭面板即等于放弃）。
	if s.ZzHP != before.ZzHP || s.IniAtt != before.IniAtt || s.IniKangfa != before.IniKangfa {
		t.Fatalf("443 不应直接改实例资质：zzHP %d→%d iniAtt %d→%d",
			before.ZzHP, s.ZzHP, before.IniAtt, s.IniAtt)
	}
	draft := f.st.SummonTalentDraft
	if draft == nil || draft.SummonID != s.SummonID {
		t.Fatalf("443 应留下炼妖草稿，实际 %+v", draft)
	}

	// 草稿落在 [ceil(上限×0.8), 上限]。
	checkZZ := func(name string, got, max uint32) {
		t.Helper()
		lo := uint32(math.Ceil(float64(max) * 0.8))
		if max > 0 && (got < lo || got > max) {
			t.Fatalf("%s=%d 超出炼妖区间 [%d, %d]", name, got, lo, max)
		}
	}
	checkZZ("ZzHP", draft.ZzHP, fs2server.SummonZZMax(cfg.Grow.HP, s.Grow))
	checkZZ("ZzMP", draft.ZzMP, fs2server.SummonZZMax(cfg.Grow.MP, s.Grow))
	checkZZ("ZzAtt", draft.ZzAtt, fs2server.SummonZZMax(cfg.Grow.Attack, s.Grow))
	checkZZ("ZzFangyu", draft.ZzFangyu, fs2server.SummonZZMax(cfg.Grow.Def, s.Grow))
	checkZZ("ZzSpe", draft.ZzSpe, fs2server.SummonZZMax(cfg.Grow.Speed, s.Grow))
	checkZZ("ZzQiangfa", draft.ZzQiangfa, fs2server.SummonZZMax(cfg.Grow.Qiang, s.Grow))
	checkZZ("ZzKangfa", draft.ZzKangfa, fs2server.SummonZZMax(cfg.Grow.Kang, s.Grow))
	checkZZ("IniHP", draft.IniHP, cfg.Init.HP)
	checkZZ("IniAtt", draft.IniAtt, cfg.Init.Attack)
	checkZZ("IniKangfa", draft.IniKangfa, cfg.Init.Kang)

	// 炼妖石扣 1 个。
	if got := f.st.BagStacks[0].Amount; got != 2 {
		t.Fatalf("炼妖石应剩 2 个，实际 %d", got)
	}

	// 扣物品会先发 366/367 背包更新帧，跳过它们再取 427（v_talent 预览包）。
	var frame *proto.FPacket
	for i := 0; i < 8 && frame == nil; i++ {
		select {
		case b := <-f.actor.Out:
			fp, err := proto.ParseFPacket(b)
			if err != nil {
				t.Fatalf("解析 S2C 帧: %v", err)
			}
			if int(fp.PID()) == 427 {
				frame = fp
			}
		default:
			i = 8
		}
	}
	if frame == nil {
		t.Fatal("未收到 427 rpc_client_summon_v_talent 帧")
	}
	reply := f.frameArgs(t, 427, frame)
	if len(reply) != 2 {
		t.Fatalf("427 参数数=%d，期望 2", len(reply))
	}
	// 427 下发的是**草稿**值（客户端据此画新旧对比），不是实例现值。
	talent := asMap(t, reply[1], "427 summon_talent_t")
	summonWantI32(t, talent["zz_hp"], int32(draft.ZzHP), "427 zz_hp")
	summonWantI32(t, talent["zz_att"], int32(draft.ZzAtt), "427 zz_att")
	summonWantI32(t, talent["ini_att"], int32(draft.IniAtt), "427 ini_att")
	summonWantI32(t, talent["lianyao"], int32(s.Lianyao), "427 lianyao")
	f.noMoreFrames(t)

	// ---- 463 确认「替换」：草稿写回实例并重算派生属性 ----
	confirmFID := f.fidOf("rpc_server_summon_talent_confirm")
	if confirmFID != 463 {
		t.Fatalf("summon_talent_confirm fid=%d want=463", confirmFID)
	}
	f.call(t, confirmFID, []interface{}{int32(1), int32(0)})
	s = f.st.Summons[0]
	if s.ZzHP != draft.ZzHP || s.IniAtt != draft.IniAtt || s.IniKangfa != draft.IniKangfa {
		t.Fatalf("确认后资质应等于草稿：zzHP=%d want=%d iniAtt=%d want=%d",
			s.ZzHP, draft.ZzHP, s.IniAtt, draft.IniAtt)
	}
	if f.st.SummonTalentDraft != nil {
		t.Fatal("确认后草稿应清空")
	}
	if want := s.IniAtt + s.ZzAtt*(s.Grade-1); s.Att != want {
		t.Fatalf("att=%d want=%d（应按新资质重算）", s.Att, want)
	}
	f.frameArgs(t, 425, f.nextFrame(t, 425))
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.noMoreFrames(t)
}

// TestSummonSuperLianyaoLocks 459：客户端 lock_set 里手动锁定的项不重随，
// 高级炼妖活动次数按 30 计（用户 2026-12-12 口径）。
func TestSummonSuperLianyaoLocks(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_super_lianyao")
	if fid != 459 {
		t.Fatalf("summon_super_lianyao fid=%d want=459", fid)
	}
	f.st.Items = map[string]uint32{"ZH00004": 30}
	f.st.BagStacks = []fs2server.BagStack{{InstID: 9002, CType: "ZH00004", Amount: 30, Slot: 1}}
	before := f.st.Summons[0]

	// 第三参数是 string 数组（rpc.cfg 459 arg_type:1 + array:-1）。
	f.call(t, fid, []interface{}{int32(1), []interface{}{"iZZHP", "iIniAtt"}})

	draft := f.st.SummonTalentDraft
	if draft == nil {
		t.Fatal("459 应留下炼妖草稿")
	}
	if draft.ZzHP != before.ZzHP {
		t.Fatalf("锁定的 iZZHP 不应重随：%d -> %d", before.ZzHP, draft.ZzHP)
	}
	if draft.IniAtt != before.IniAtt {
		t.Fatalf("锁定的 iIniAtt 不应重随：%d -> %d", before.IniAtt, draft.IniAtt)
	}
	// 未锁定的项仍应落在 80% 区间。
	if cfg := summonpkg.SummonProp(before.TypeID); cfg.Grow.MP > 0 {
		if max := fs2server.SummonZZMax(cfg.Grow.MP, before.Grow); draft.ZzMP > max {
			t.Fatalf("未锁定项溢出上限：zzMP=%d max=%d", draft.ZzMP, max)
		}
	}
	if f.st.Summons[0].ZzHP != before.ZzHP || f.st.Summons[0].IniAtt != before.IniAtt {
		t.Fatal("459 不应直接改实例资质（确认 460 才写回）")
	}
	// 30 个全扣完，整堆会被移除（ConsumeItem 归零即删堆）。
	remain := uint32(0)
	if len(f.st.BagStacks) > 0 {
		remain = f.st.BagStacks[0].Amount
	}
	if remain != 0 || f.st.Items["ZH00004"] != 0 {
		t.Fatalf("高级炼妖应扣光 30 个炼妖石，剩余堆=%d items=%d", remain, f.st.Items["ZH00004"])
	}
	// 活动面板按「1 点 = 1 颗炼妖石」记 30 点，但面板上限 act_acount=10，
	// 账本钳到 10（一次高级炼妖即把当日额度打满，属预期）。
	if got := fs2server.ActivityDailyUsed(f.st, fs2server.ActivitySummonLianyao); got != 10 {
		t.Fatalf("高级炼妖活动次数应钳到面板上限 10，实际 %d", got)
	}
}

// TestSummonSuperLianyaoUsesDraftAsBase 连续炼妖时以「面板当前显示值」(草稿) 为基准：
// 锁定项必须保持草稿里的值，不能退回存档旧值——否则玩家把速度刷到上限并锁定后，
// 下一轮"保持"的会是旧值（真机「锁了还随机」）。
func TestSummonSuperLianyaoUsesDraftAsBase(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_super_lianyao")
	if fid != 459 {
		t.Fatalf("summon_super_lianyao fid=%d want=459", fid)
	}
	f.st.Items = map[string]uint32{"ZH00004": 60}
	f.st.BagStacks = []fs2server.BagStack{{InstID: 9003, CType: "ZH00004", Amount: 60, Slot: 1}}

	s := &f.st.Summons[0]
	cfg := summonpkg.SummonProp(s.TypeID)
	capped := fs2server.SummonZZMax(cfg.Grow.Speed, s.Grow)
	if s.ZzSpe == capped {
		t.Skip("fixture 速度已在上限，无法区分基准来源")
	}

	// 模拟面板上已刷到上限但尚未确认的草稿。
	f.st.SummonTalentDraft = &fs2server.SummonTalentDraft{
		SummonID: s.SummonID,
		IniHP:    s.IniHP, IniMP: s.IniMP, IniAtt: s.IniAtt, IniFangyu: s.IniFangyu,
		IniSpe: s.IniSpe, IniQiangfa: s.IniQiangfa, IniKangfa: s.IniKangfa,
		ZzHP: s.ZzHP, ZzMP: s.ZzMP, ZzAtt: s.ZzAtt, ZzFangyu: s.ZzFangyu,
		ZzSpe: capped, ZzQiangfa: s.ZzQiangfa, ZzKangfa: s.ZzKangfa,
	}

	f.call(t, fid, []interface{}{int32(1), []interface{}{"iZZSpeed"}})

	got := f.st.SummonTalentDraft
	if got == nil {
		t.Fatal("应产生新草稿")
	}
	if got.ZzSpe != capped {
		t.Fatalf("锁定的速度应保持面板值 %d，实际 %d（基准退回了存档旧值 %d）",
			capped, got.ZzSpe, s.ZzSpe)
	}
}

// TestSummonStruct063AndInfo 覆盖 406：34 字段顺序 + struct66 原始技能 id。
func TestSummonStruct063AndInfo(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_click_summon")
	if fid != 429 {
		t.Fatalf("click_summon fid=%d want=429", fid)
	}
	// cfg 的 class_index 是 0-based，加载时 +1 成为 1-based 的 StructIndex。
	st := f.cfg.StructByIndex(64)
	if st == nil || st.Name != "summon_t" {
		t.Fatalf("struct63 不是 summon_t：%+v", st)
	}
	wantFields := []string{
		"summid", "typeid", "pos", "lockinfo", "name", "grade", "life", "grow",
		"exp", "hp", "maxhp", "mp", "maxmp", "att", "spe", "def",
		"qiangdi", "qiangshui", "qianghuo", "qiangfeng",
		"kangdi", "kangshui", "kanghuo", "kangfeng",
		"tattooId", "tattooTO", "jingjie", "fightpoint",
		"phy_baoji", "magic_baoji", "resid", "qinmi", "old_type_id", "rarity",
	}
	if len(st.Fields) != len(wantFields) {
		t.Fatalf("summon_t 字段数=%d，期望 %d", len(st.Fields), len(wantFields))
	}
	for i, want := range wantFields {
		if st.Fields[i].FieldName != want {
			t.Fatalf("summon_t 第 %d 字段=%q，期望 %q", i, st.Fields[i].FieldName, want)
		}
	}

	f.call(t, fid, []interface{}{int32(1)})
	reply := f.frameArgs(t, 406, f.nextFrame(t, 406))
	if len(reply) != 3 {
		t.Fatalf("406 参数数=%d，期望 3", len(reply))
	}
	s := asMap(t, reply[0], "406 summon_t")
	for _, key := range wantFields {
		if _, ok := s[key]; !ok {
			t.Fatalf("406 summon_t 缺字段 %s", key)
		}
	}
	summonWantString(t, s["name"], "小灰", "406 name")
	skills := asMap(t, reply[1], "406 summon_skill_t")
	if got := asStrings(t, skills["Skills"], "406 Skills"); len(got) != 1 || got[0] != "skill_raw_1" {
		t.Fatalf("406 Skills=%v", got)
	}
	if got := asStrings(t, skills["TalentSkills"], "406 TalentSkills"); len(got) != 1 || got[0] != "talent_a" {
		t.Fatalf("406 TalentSkills=%v", got)
	}
	if got := asStrings(t, skills["SkillLib"], "406 SkillLib"); len(got) != 2 || got[0] != "skill_a" || got[1] != "skill_b" {
		t.Fatalf("406 原始技能 id 被改写：%v", got)
	}
	f.noMoreFrames(t)
}

// TestSummonSkills 覆盖 423：summon_id + struct66，2 个上线值。
func TestSummonSkills(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_skills")
	if fid != 457 {
		t.Fatalf("summon_skills fid=%d want=457", fid)
	}
	f.call(t, fid, []interface{}{int32(1)})
	reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
	if len(reply) != 2 {
		t.Fatalf("423 参数数=%d，期望 2", len(reply))
	}
	summonWantI32(t, reply[0], 1, "423 summon_id")
	skills := asMap(t, reply[1], "423 summon_skill_t")
	if got := asStrings(t, skills["SkillLib"], "423 SkillLib"); len(got) != 2 || got[0] != "skill_a" {
		t.Fatalf("423 SkillLib=%v", got)
	}
	f.noMoreFrames(t)
}

// TestOtherSummonInfo 覆盖 394：9 个上线值，struct63/64/65/66 + 4 个尾参数。
func TestOtherSummonInfo(t *testing.T) {
	f := newSummonFixture(t)
	f.call(t, 431, []interface{}{int32(777)})
	reply := f.frameArgs(t, 394, f.nextFrame(t, 394))
	if len(reply) != 9 {
		t.Fatalf("394 参数数=%d，期望 9", len(reply))
	}
	summonWantI32(t, reply[4], 777, "394 other_uid")
	asMap(t, reply[0], "394 summon_t")
	asMap(t, reply[1], "394 summon_element_t")
	asMap(t, reply[2], "394 summon_talent_t")
	asMap(t, reply[3], "394 summon_skill_t")
	asStrings(t, reply[5], "394 属性数组")
	asStrings(t, reply[6], "394 内丹数组")
	asStrings(t, reply[7], "394 扩展数组")
	asMap(t, reply[8], "394 niepan_section_t")
	f.noMoreFrames(t)
}

// ---- 全量注册 + 32 条冒烟 ----

// summonC2SNames 是 38 条 C2S 的完整清单（fid 429-466）。
var summonC2SNames = map[string]int{
	"rpc_server_click_summon":                429,
	"rpc_server_drop_summon":                 430,
	"rpc_server_other_summon_info":           431,
	"rpc_server_set_summon_fight":            432,
	"rpc_server_set_summon_show":             433,
	"rpc_server_shoulong_renew":              434,
	"rpc_server_shoulong_skills":             435,
	"rpc_server_summon_change_resid":         436,
	"rpc_server_summon_egg_batch_new":        437,
	"rpc_server_summon_egg_get_summon":       438,
	"rpc_server_summon_egg_open_batch_panel": 439,
	"rpc_server_summon_element":              440,
	"rpc_server_summon_exchange_qinmi":       441,
	"rpc_server_summon_jinhua":               442,
	"rpc_server_summon_lianyao":              443,
	"rpc_server_summon_mythic":               444,
	"rpc_server_summon_niepan_section_info":  445,
	"rpc_server_summon_pawn":                 446,
	"rpc_server_summon_pawnlist":             447,
	"rpc_server_summon_qinmi_info":           448,
	"rpc_server_summon_qinmi_set_wuxing":     449,
	"rpc_server_summon_redeem":               450,
	"rpc_server_summon_rename":               451,
	"rpc_server_summon_renew_egg":            452,
	"rpc_server_summon_ronghe":               453,
	"rpc_server_summon_ronghe_shoulong":      454,
	"rpc_server_summon_shoulong_info":        455,
	"rpc_server_summon_shoulong_skills":      456,
	"rpc_server_summon_skills":               457,
	"rpc_server_summon_start_super_lianyao":  458,
	"rpc_server_summon_super_lianyao":        459,
	"rpc_server_summon_super_talent_confirm": 460,
	"rpc_server_summon_swap":                 461,
	"rpc_server_summon_talent":               462,
	"rpc_server_summon_talent_confirm":       463,
	"rpc_server_summon_wield_skill":          464,
	"rpc_server_summon_yuanbao_active_skill": 465,
	"rpc_server_use_shoulong":                466,
	// 895 属 cmd/task 模块，但语义是灵兽万兽鼎，由本模块统一注册。
	"rpc_server_set_train_summon": 895,
}

// TestRegisterSummonHandlers 检查 39 条 C2S 全挂上，S2C 出口不进 dispatch。
func TestRegisterSummonHandlers(t *testing.T) {
	cfg := loadSummonCfg(t)
	d := map[int]Handler{}
	RegisterSummonHandlers(d, cfg)
	if len(d) != len(summonC2SNames) {
		t.Fatalf("dispatch 有 %d 条，期望 %d", len(d), len(summonC2SNames))
	}
	for name, fid := range summonC2SNames {
		fi := cfg.ByName(name)
		if fi == nil || fi.ID != fid {
			t.Fatalf("%s fid=%v，期望 %d", name, fi, fid)
		}
		if d[fid] == nil {
			t.Fatalf("dispatch 缺 %s(%d)", name, fid)
		}
	}
	for _, name := range []string{
		fnClientSummonInfo, fnClientSummonSkills, fnClientSummonPawnPanel,
		fnClientSetSummonFight, fnClientOtherSummonInfo,
	} {
		if fi := cfg.ByName(name); fi != nil && d[fi.ID] != nil {
			t.Fatalf("S2C %s(%d) 不应进 dispatch", name, fi.ID)
		}
	}
}

// summonSampleArgs 给每条 C2S 一组最小合法 wire 参数（数量 = arg_count-1）。
func summonSampleArgs(fid int) []interface{} {
	switch fid {
	case 436, 444, 460, 463:
		return []interface{}{int32(1), int32(0)}
	case 442:
		// 442 涅槃/进化 kind 只接受 1 或 2（P4 严格参数边界）。
		return []interface{}{int32(1), int32(1)}
	case 438:
		return []interface{}{int32(1), int32(0)}
	case 449:
		return []interface{}{int32(1), []interface{}{int32(1)}}
	case 451:
		return []interface{}{int32(1), "新名字"}
	case 453, 454:
		return []interface{}{int32(1), int32(2), int32(0)}
	case 459:
		return []interface{}{int32(1), []interface{}{"talent_x"}}
	case 461:
		return []interface{}{int32(1), int32(2)}
	case 895:
		return []interface{}{int32(1), int32(1)}
	case 464:
		return []interface{}{int32(1), int32(0), "skill_x", int32(0)}
	case 465:
		return []interface{}{int32(1), "skill_y"}
	case 447:
		return []interface{}{}
	default:
		return []interface{}{int32(1)}
	}
}

// TestSummonAllHandlers 对 39 条逐条冒烟：注册 → Handle 不 panic → 有 S2C 或状态变更。
func TestSummonAllHandlers(t *testing.T) {
	for name, fid := range summonC2SNames {
		t.Run(name, func(t *testing.T) {
			f := newSummonFixture(t)
			if fid == 430 {
				f.st.Level = 20 // 放生要求角色 ≥15 级
			}
			before, err := json.Marshal(f.st)
			if err != nil {
				t.Fatalf("快照 state: %v", err)
			}
			f.call(t, fid, summonSampleArgs(fid))
			after, err := json.Marshal(f.st)
			if err != nil {
				t.Fatalf("快照 state: %v", err)
			}
			if len(f.actor.Out) == 0 && bytes.Equal(before, after) {
				t.Fatalf("fid=%d 既没回 S2C 也没改状态", fid)
			}
		})
	}
}

// TestSummonSwapIsInstanceID 确认 swap 收的是实例 id（1/2），不是栏位号（0/1）。
func TestSummonSwapIsInstanceID(t *testing.T) {
	f := newSummonFixture(t)
	f.call(t, 461, []interface{}{int32(2), int32(1)})
	// 若按栏位解释会把 Pos=2/1 的实例当成栏位而找不到实例，这里必须真的交换。
	if f.st.Summons[0].Pos != 1 || f.st.Summons[1].Pos != 0 {
		t.Fatalf("按实例 id 交换失败：%+v", f.st.Summons)
	}
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.noMoreFrames(t)
}

// TestSummonEmptySummonsNoPanic 是 Critical bug 的针对性回归：
// 430 drop_summon 删掉最后一宠后，5 条直接取 summonOrPrimary 字段的 handler
// 必须不 panic（actor.Run 无 recover），且每条都有 S2C 回包。
func TestSummonEmptySummonsNoPanic(t *testing.T) {
	cases := []struct {
		fid      int
		values   []interface{}
		replyFID int
		wantArgs int
	}{
		{448, []interface{}{int32(1)}, 418, 2},                          // s.Qinmi
		{449, []interface{}{int32(1), []interface{}{int32(1)}}, 418, 2}, // s.Qinmi
		{455, []interface{}{int32(1)}, 421, 3},                          // s.TypeID
		{456, []interface{}{int32(1)}, 422, 2},                          // s.Skills
		{466, []interface{}{int32(1)}, 428, 2},                          // s.Name
	}
	for _, tc := range cases {
		t.Run(summonC2SName(tc.fid), func(t *testing.T) {
			f := newSummonFixture(t)
			f.st.Summons = nil // 模拟删掉最后一宠
			f.st.FightSummonID = 0
			f.call(t, tc.fid, tc.values) // panic 会直接让本测试失败
			reply := f.frameArgs(t, tc.replyFID, f.nextFrame(t, tc.replyFID))
			if len(reply) != tc.wantArgs {
				t.Fatalf("S2C %d 参数数=%d，期望 %d", tc.replyFID, len(reply), tc.wantArgs)
			}
			f.noMoreFrames(t)
			if len(f.st.Summons) != 0 {
				t.Fatalf("只读回包不应创建实例：%d", len(f.st.Summons))
			}
		})
	}
}

// TestSetTrainSummon 覆盖 895/892：正常设置、取消、境界不足、灵兽不存在。
func TestSetTrainSummon(t *testing.T) {
	// 正常设置：境界≥4。
	f := newSummonFixture(t)
	f.st.JIngjie = 4
	f.call(t, 895, []interface{}{int32(2), int32(3)})
	if f.st.TrainSummonID != 2 || f.st.TrainType != 3 {
		t.Fatalf("设置失败: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args := f.frameArgs(t, 892, f.nextFrame(t, 892))
	if len(args) != 2 {
		t.Fatalf("892 参数数=%d want 2", len(args))
	}
	summonWantI32(t, args[0], 2, "892.summon_id")
	summonWantI32(t, args[1], 3, "892.train_type")
	f.noMoreFrames(t)

	// 取消：summon_id=0，保留类型。
	f.call(t, 895, []interface{}{int32(0), int32(2)})
	if f.st.TrainSummonID != 0 || f.st.TrainType != 2 {
		t.Fatalf("取消失败: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args = f.frameArgs(t, 892, f.nextFrame(t, 892))
	summonWantI32(t, args[0], 0, "892.summon_id")
	summonWantI32(t, args[1], 2, "892.train_type")
	f.noMoreFrames(t)

	// 灵兽不存在：不改档，回当前状态。
	f.call(t, 895, []interface{}{int32(9999), int32(1)})
	if f.st.TrainSummonID != 0 {
		t.Fatalf("不存在的灵兽不应写入: %d", f.st.TrainSummonID)
	}
	f.frameArgs(t, 892, f.nextFrame(t, 892))
	f.noMoreFrames(t)
}

func TestSetTrainSummonRejectsLowJingjie(t *testing.T) {
	f := newSummonFixture(t)
	f.st.JIngjie = 3
	f.call(t, 895, []interface{}{int32(1), int32(2)})
	if f.st.TrainSummonID != 0 || f.st.TrainType != 0 {
		t.Fatalf("境界不足不应改档: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args := f.frameArgs(t, 892, f.nextFrame(t, 892))
	summonWantI32(t, args[0], 0, "892.summon_id")
	summonWantI32(t, args[1], 1, "892.train_type")
	f.noMoreFrames(t)
}

// TestOpenShoulongKeepsGrow 锁 P1 修正：兽笼只决定品质档，等级从 1 起，
// 资质在新模型下随机且品级来自 typeid 配置。
func TestOpenShoulongKeepsGrow(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons = nil
	f.st.FightSummonID = 0
	// 开笼要求玩家境界 ≥ 携带境界（2026-12-13），先给足境界再验档位。
	f.st.Level = 100
	f.st.JIngjie = fs2server.JingjieByLevel(f.st.Level)
	f.st.Items["LS00025"] = 1 // grow=3 的兽笼
	if f.st.ItemInst == nil {
		f.st.ItemInst = map[string]uint32{}
	}
	f.st.ItemInst["LS00025"] = 9001
	openShoulong(f.st, f.actor, summonHandler{Cfg: f.cfg}, 9001)
	if len(f.st.Summons) != 1 {
		t.Fatalf("应开出一只灵兽，实得 %d", len(f.st.Summons))
	}
	s := &f.st.Summons[0]
	prop := summonpkg.SummonProp(s.TypeID)
	// 用户口径 2026-12-13：兽笼开出的灵兽初始 1 级；成长档/品级仍按兽笼配置。
	if s.Grow != 3 || s.Grade != 1 || s.Jingjie != 1 {
		t.Fatalf("兽笼档位错误: grow=%d grade=%d(jingjie=%d) 期望 grow=3 grade=1 jingjie=1",
			s.Grow, s.Grade, s.Jingjie)
	}
	cfg := prop
	if s.Rarity != cfg.Rarity {
		t.Fatalf("品级应来自配置 %d，实得 %d", cfg.Rarity, s.Rarity)
	}
	if s.ZzHP < 1 || s.ZzHP > cfg.Grow.HP {
		t.Fatalf("ZzHP=%d 越界 [1,%d]", s.ZzHP, cfg.Grow.HP)
	}
}

func summonC2SName(fid int) string {
	for name, id := range summonC2SNames {
		if id == fid {
			return name
		}
	}
	return "unknown"
}

// TestSummonKeyStateReplies 给改动状态的几条补 fid 与字段断言，
// 避免冒烟测试只验证「有回包」而漏掉 wire 布局错误。
func TestSummonKeyStateReplies(t *testing.T) {
	t.Run("433_set_summon_show", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 433, []interface{}{int32(2)})
		if f.st.PetIcon != 2 {
			t.Fatalf("PetIcon=%d，期望 2", f.st.PetIcon)
		}
		reply := f.frameArgs(t, 396, f.nextFrame(t, 396))
		if len(reply) != 1 {
			t.Fatalf("396 参数数=%d，期望 1", len(reply))
		}
		summonWantI32(t, reply[0], 2, "396 summon_id")
		f.noMoreFrames(t)
	})
	t.Run("451_rename", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 451, []interface{}{int32(1), "大灰"})
		if f.st.Summons[0].Name != "大灰" {
			t.Fatalf("Name=%q，期望 %q", f.st.Summons[0].Name, "大灰")
		}
		reply := f.frameArgs(t, 419, f.nextFrame(t, 419))
		if len(reply) != 2 {
			t.Fatalf("419 参数数=%d，期望 2", len(reply))
		}
		summonWantI32(t, reply[0], 1, "419 summon_id")
		wantString(t, reply[1], "大灰", "419 name")
		f.noMoreFrames(t)
	})
	t.Run("464_wield_skill", func(t *testing.T) {
		f := newSummonFixture(t)
		// 464 是免费的「装备/激活」，但必须已融合学会（在 SkillLib 里）。
		// 这里先把它加进 SkillLib，模拟"融合学到了"。
		f.st.Summons[0].SkillLib = append(f.st.Summons[0].SkillLib, "skill_raw_3")
		// 464 参数顺序：[summon_id, action, name, slot]；action=1 装备，slot=1。
		// slot 是**客户端孔位序号（1-based）**：孔位 1 ↔ Skills[0]
		// （客户端 skill_wnd.idx = i，i 走 1..10；Skills 下发后 Lua 侧也是 1-based）。
		f.call(t, 464, []interface{}{int32(1), int32(1), "skill_raw_3", int32(1)})
		got := f.st.Summons[0].Skills
		if len(got) <= 0 || got[0] != "skill_raw_3" {
			t.Fatalf("Skills=%v，期望下标 0（=客户端孔位 1）为 skill_raw_3", got)
		}
		reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
		if len(reply) != 2 {
			t.Fatalf("423 参数数=%d，期望 2", len(reply))
		}
		summonWantI32(t, reply[0], 1, "423 summon_id")
		skills := asMap(t, reply[1], "423 summon_skill_t")
		// 上线值会跳过空槽，只保留真实技能 id；顺序按栏位。
		lib := asStrings(t, skills["Skills"], "423 Skills")
		if len(lib) == 0 || lib[len(lib)-1] != "skill_raw_3" {
			t.Fatalf("423 技能 id 被改写：%v", lib)
		}
		// 464 成功后补发一帧 406（属性区与实力值刷新）：客户端 423 handler
		// 只更新技能三数组，不会反过来请求 406，灵兽主面板也不请求。
		if p := f.nextFrame(t, 406); p == nil {
			t.Fatal("464 后未收到 406")
		}
		f.noMoreFrames(t)
	})
	t.Run("465_active_skill", func(t *testing.T) {
		// 原版规则（summon_skill_panel_3.lua.dec:449-451）：
		// 技能不在 SkillLib 里 = 灵兽还没融合学会，**不允许激活**。
		// 旧实现把传入的名字直接塞进 SkillLib（花 0 元宝凭空学会），是错的。
		f := newSummonFixture(t)
		f.call(t, 465, []interface{}{int32(1), "skill_new"})
		for _, s := range f.st.Summons[0].SkillLib {
			if s == "skill_new" {
				t.Fatalf("未学会的技能不应被塞进 SkillLib：%v", f.st.Summons[0].SkillLib)
			}
		}
		if f.st.Yuanbao != 10000 {
			t.Fatalf("被拒时不应扣元宝：%d", f.st.Yuanbao)
		}
	})

	t.Run("465_active_skill_learned", func(t *testing.T) {
		// 已学会（在 SkillLib）+ 元宝足够 → 扣 88 并加入 Skills。
		f := newSummonFixture(t)
		f.call(t, 465, []interface{}{int32(1), "skill_a"})
		found := false
		for _, s := range f.st.Summons[0].Skills {
			if s == "skill_a" {
				found = true
			}
		}
		if !found {
			t.Fatalf("已学会的技能应被激活，Skills=%v", f.st.Summons[0].Skills)
		}
		if f.st.Yuanbao != 10000-88 {
			t.Fatalf("应扣 88 元宝，实际 %d", f.st.Yuanbao)
		}
		reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
		if len(reply) != 2 {
			t.Fatalf("423 参数数=%d，期望 2", len(reply))
		}
	})
}

// TestSummonMissingIDStillReplies 覆盖评审建议的 10 条：id 不存在（Summons 已空）
// 时也必须回包，避免客户端面板停在等待应答。
func TestSummonMissingIDStillReplies(t *testing.T) {
	cases := []struct {
		fid      int
		values   []interface{}
		replyFID int
		frames   int
	}{
		{436, []interface{}{int32(1), int32(9)}, 406, 1},
		{441, []interface{}{int32(1)}, 418, 1},
		{442, []interface{}{int32(1), int32(1)}, 408, 1},
		{443, []interface{}{int32(1)}, 406, 1},
		{444, []interface{}{int32(1), int32(0)}, 410, 1},
		{451, []interface{}{int32(1), "新名字"}, 419, 1},
		{459, []interface{}{int32(1), []interface{}{"talent_x"}}, 406, 1},
		{461, []interface{}{int32(1), int32(2)}, 406, 2},
		{464, []interface{}{int32(1), int32(0), "skill_x", int32(0)}, 423, 1},
		{465, []interface{}{int32(1), "skill_y"}, 423, 1},
	}
	for _, tc := range cases {
		t.Run(summonC2SName(tc.fid), func(t *testing.T) {
			f := newSummonFixture(t)
			f.st.Summons = nil
			f.st.FightSummonID = 0
			f.call(t, tc.fid, tc.values)
			for i := 0; i < tc.frames; i++ {
				f.frameArgs(t, tc.replyFID, f.nextFrame(t, tc.replyFID))
			}
			f.noMoreFrames(t)
			if len(f.st.Summons) != 0 {
				t.Fatalf("缺失 id 的回包不应创建实例：%d", len(f.st.Summons))
			}
		})
	}
}

// TestSummonTalentMapRealValues 资质/慧根必须下发实例的真实值，不能恒 0。
//
// 真机 2026-12-07：灵兽面板「资质」「慧根」全部显示 0。
// 根因是 summonTalentMap 把 struct65 的 15 个字段硬编码成 int32(0)，
// 而 SummonInstance 明明有全套 Ini*/Zz* 字段（state.go）。
func TestSummonTalentMapRealValues(t *testing.T) {
	s := &fs2server.SummonInstance{
		ZzHP: 70, ZzMP: 45, ZzAtt: 76, ZzFangyu: 45, ZzSpe: 56, ZzQiangfa: 32, ZzKangfa: 30,
		IniHP: 140, IniMP: 140, IniAtt: 140, IniFangyu: 140, IniSpe: 140,
		IniQiangfa: 140, IniKangfa: 140,
		Lianyao: 7,
	}
	m := summonTalentMap(s)

	want := map[string]int32{
		"zz_hp": 70, "zz_mp": 45, "zz_att": 76, "zz_fangyu": 45, "zz_spe": 56,
		"zz_qiangfa": 32, "zz_kangfa": 30,
		"ini_hp": 140, "ini_mp": 140, "ini_att": 140, "ini_fangyu": 140, "ini_spe": 140,
		"ini_qiangfa": 140, "ini_kangfa": 140,
		"lianyao": 7,
	}
	for k, v := range want {
		got, ok := m[k].(int32)
		if !ok {
			t.Fatalf("字段 %s 缺失或类型错: %T", k, m[k])
		}
		if got != v {
			t.Fatalf("%s = %d，期望 %d（资质/慧根不能恒 0）", k, got, v)
		}
	}
}

// TestSummonTalentMapNilSafe nil 实例不能 panic，且 15 个字段齐全。
func TestSummonTalentMapNilSafe(t *testing.T) {
	m := summonTalentMap(nil)
	if len(m) != 15 {
		t.Fatalf("字段数 = %d，期望 15", len(m))
	}
}

// TestLianyaoRecalculatesAttributes 443 炼妖后属性必须按资质重算，且累计次数。
//
// 真机 2026-12-07「升级不涨属性」：三处提级（443 炼妖 / 452 融合 / 459 超级炼妖）
// 只做 Grade += 1，不调 ApplySummonGrowth，所以 Att/HP 等派生值停在旧等级。
// 而且 443 额外的 `Att += 1` 会与「按资质重算」冲突（下次重算被覆盖）。
func TestLianyaoRecalculatesAttributes(t *testing.T) {
	// 构造一只 10 级、资质明确的灵兽
	s := &fs2server.SummonInstance{
		SummonID: 1, TypeID: 11011, Grade: 10, Grow: 1, Name: "兽", TalentInit: true,
		IniHP: 100, ZzHP: 100, IniMP: 100, ZzMP: 50,
		IniAtt: 10, ZzAtt: 10, IniFangyu: 10, ZzFangyu: 10,
		IniSpe: 10, ZzSpe: 10, IniQiangfa: 10, ZzQiangfa: 10,
		IniKangfa: 10, ZzKangfa: 10,
	}
	fs2server.ApplySummonGrowth(s)
	oldAtt, oldMaxHP := s.Att, s.MaxHP
	oldGrade := s.Grade

	// 模拟 443 的正确行为
	s.Grade++
	s.Lianyao++
	fs2server.ApplySummonGrowth(s)

	if s.Grade != oldGrade+1 {
		t.Fatalf("Grade 应为 %d，实际 %d", oldGrade+1, s.Grade)
	}
	if s.Lianyao != 1 {
		t.Fatalf("Lianyao 应累计为 1，实际 %d", s.Lianyao)
	}
	if s.Att <= oldAtt {
		t.Fatalf("炼妖后攻击应增长：%d -> %d", oldAtt, s.Att)
	}
	if s.MaxHP <= oldMaxHP {
		t.Fatalf("炼妖后血上限应增长：%d -> %d", oldMaxHP, s.MaxHP)
	}
}

// TestSummonNiepanTalents 涅槃：14 项资质各 +10，属性随之重算。
func TestSummonNiepanTalents(t *testing.T) {
	s := &fs2server.SummonInstance{
		SummonID: 2, TypeID: 11011, Grade: 5, Grow: 1, Name: "兽", TalentInit: true,
		IniHP: 100, ZzHP: 50, IniMP: 100, ZzMP: 50,
		IniAtt: 10, ZzAtt: 5, IniFangyu: 10, ZzFangyu: 5,
		IniSpe: 10, ZzSpe: 5, IniQiangfa: 10, ZzQiangfa: 5,
		IniKangfa: 10, ZzKangfa: 5,
	}
	fs2server.ApplySummonGrowth(s)
	oldAtt, oldHP := s.Att, s.MaxHP
	oldIniAtt, oldZzAtt := s.IniAtt, s.ZzAtt

	fs2server.SummonNiepanTalents(s)

	// 用户口径（2026-12-12 修订）：涅槃只加资质上限（Zz*），不加慧根（Ini*）——
	// 慧根面板上限是配置的 max_init_*（140），再往上加只会画出越界条。
	if s.IniAtt != oldIniAtt {
		t.Fatalf("涅槃不应改慧根：IniAtt %d -> %d", oldIniAtt, s.IniAtt)
	}
	if s.ZzAtt != oldZzAtt+10 {
		t.Fatalf("ZzAtt 应 +10：%d -> %d", oldZzAtt, s.ZzAtt)
	}
	if s.Att <= oldAtt {
		t.Fatalf("涅槃后攻击应增长：%d -> %d", oldAtt, s.Att)
	}
	if s.MaxHP <= oldHP {
		t.Fatalf("涅槃后血上限应增长：%d -> %d", oldHP, s.MaxHP)
	}
}

// ---- 技能激活（rpc_server_summon_yuanbao_active_skill / 456） ----

// newSkillFixture 造一只带 SkillLib 的灵兽 + 指定元宝的玩家。
func newSkillFixture(t *testing.T, skillLib []string, yuanbao uint64) (summonHandler, *fs2server.PlayerState, *fs2server.PlayerActor) {
	t.Helper()
	cfg := loadSummonCfg(t)
	h := summonHandler{Cfg: cfg}

	st := &fs2server.PlayerState{UID: 90001, Name: "t", Yuanbao: yuanbao}
	s := &fs2server.SummonInstance{
		SummonID: 1, TypeID: 11011, Grade: 10, Grow: 1, Name: "兽",
		SkillLib: append([]string{}, skillLib...), TalentInit: true,
	}
	st.Summons = []fs2server.SummonInstance{*s}
	a := &fs2server.PlayerActor{UID: st.UID, State: st, In: make(chan fs2server.Msg, 8)}
	return h, st, a
}

// drainOut 取走 actor 已排队的全部下行帧（避免断言被历史帧干扰）。
func drainOut(a *fs2server.PlayerActor) {
	for {
		select {
		case <-a.Out:
		default:
			return
		}
	}
}

// TestActiveSkillRequiresLearned 未在 SkillLib 中的技能不允许激活（对应客户端 lock）。
func TestActiveSkillRequiresLearned(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"1110101"}, 1000)
	before := st.Yuanbao

	h.handleActiveSkill(a, 1, "9999999")

	if st.Yuanbao != before {
		t.Fatalf("未学会的技能不应扣元宝：%d -> %d", before, st.Yuanbao)
	}
	if len(st.Summons[0].Skills) != 0 {
		t.Fatalf("未学会的技能不应被激活，Skills=%v", st.Summons[0].Skills)
	}
}

// TestActiveSkillDeducts88 已学会 + 元宝足够 → 扣 88 并加入 Skills。
func TestActiveSkillDeducts88(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"1110101"}, 100)
	h.handleActiveSkill(a, 1, "1110101")

	if st.Yuanbao != 12 {
		t.Fatalf("应扣 88 元宝：100 -> %d", st.Yuanbao)
	}
	if len(st.Summons[0].Skills) != 1 || st.Summons[0].Skills[0] != "1110101" {
		t.Fatalf("技能未激活：%v", st.Summons[0].Skills)
	}
}

// TestActiveSkillInsufficientYuanbao 元宝不足 → 拒绝，不扣不改。
func TestActiveSkillInsufficientYuanbao(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"1110101"}, 87)
	h.handleActiveSkill(a, 1, "1110101")

	if st.Yuanbao != 87 {
		t.Fatalf("元宝不足不应扣：%d", st.Yuanbao)
	}
	if len(st.Summons[0].Skills) != 0 {
		t.Fatalf("元宝不足不应激活：%v", st.Summons[0].Skills)
	}
}

// TestActiveSkillToggle 已激活再调一次 → 取消激活，元宝不返还。
func TestActiveSkillToggle(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"1110101"}, 100)
	h.handleActiveSkill(a, 1, "1110101") // 激活，元宝 12
	if st.Yuanbao != 12 {
		t.Fatalf("首次激活应扣到 12，实际 %d", st.Yuanbao)
	}
	h.handleActiveSkill(a, 1, "1110101") // 取消激活
	if st.Yuanbao != 12 {
		t.Fatalf("取消激活不应返还元宝：%d", st.Yuanbao)
	}
	// 取消是**栏位置空**，不是删元素（客户端按下标渲染栏位，压缩会让后续技能前移）。
	if len(st.Summons[0].Skills) != 1 || st.Summons[0].Skills[0] != "" {
		t.Fatalf("取消激活后应保留栏位并置空：%v", st.Summons[0].Skills)
	}
}

// TestActiveSkillIgnoresLevelSuffix SkillLib 里存完整 id（带境界后缀）时也能匹配。
func TestActiveSkillIgnoresLevelSuffix(t *testing.T) {
	h, st, a := newSkillFixture(t, []string{"11101011"}, 100) // base=1110101 + 境界 1
	h.handleActiveSkill(a, 1, "1110101")

	if st.Yuanbao != 12 {
		t.Fatalf("带后缀的 SkillLib 应能匹配 base：元宝 %d", st.Yuanbao)
	}
	if len(st.Summons[0].Skills) != 1 {
		t.Fatalf("应激活 1 个技能：%v", st.Summons[0].Skills)
	}
}

// ---- 仓库存取（446 pawn / 450 redeem） ----

// newStorageFixture 造两只灵兽：1 号在携带位 1，2 号在携带位 2。
func newStorageFixture(t *testing.T) (summonHandler, *fs2server.PlayerState, *fs2server.PlayerActor) {
	t.Helper()
	cfg := loadSummonCfg(t)
	h := summonHandler{Cfg: cfg}
	st := &fs2server.PlayerState{UID: 91001, Name: "t", Yuanbao: 1000}
	// 涅槃/重生材料：凤凰之羽、火凤之羽、炎凤之血各备足。
	st.Items = map[string]uint32{"ZH00008": 1000, "ZH00009": 1000, "ZH00318": 1000}
	mk := func(id uint32, pos int32) fs2server.SummonInstance {
		return fs2server.SummonInstance{
			SummonID: id, TypeID: 11011, Pos: pos, Grade: 10, Grow: 1,
			Name: "兽", TalentInit: true,
			IniHP: 100, ZzHP: 10, IniMP: 100, ZzMP: 10, IniAtt: 10, ZzAtt: 1,
			IniFangyu: 10, ZzFangyu: 1, IniSpe: 10, ZzSpe: 1,
			IniQiangfa: 10, ZzQiangfa: 1, IniKangfa: 10, ZzKangfa: 1,
		}
	}
	st.Summons = []fs2server.SummonInstance{mk(1, 1), mk(2, 2)}
	st.FightSummonID = 1
	a := &fs2server.PlayerActor{UID: st.UID, State: st, In: make(chan fs2server.Msg, 8)}
	return h, st, a
}

// invokeSummon 通过公开注册路径拿到 Handler 并直接执行（不走 actor 队列，
// 因为测试里 actor.Run 没起）。走 Handle 时 mutate 会被 enqueue 进 In，
// 所以这里把 In 换成同步执行：先取出消息再 Apply。
func invokeSummon(t *testing.T, h summonHandler, a *fs2server.PlayerActor, name string, args []interface{}) {
	t.Helper()
	dispatch := map[int]Handler{}
	RegisterSummonHandlers(dispatch, h.Cfg)
	fi := h.Cfg.ByName(name)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", name)
	}
	hd, ok := dispatch[fi.ID]
	if !ok {
		t.Fatalf("%s 未注册", name)
	}
	hd.Handle(a, args)
	// 把 enqueue 进 In 的 mutate 同步执行掉（msg 的 Apply 需要 st/a）
	for {
		select {
		case m := <-a.In:
			m.Apply(a.State, a)
			continue
		default:
		}
		break
	}
}

// TestPawnSetsPosZero 446 存入后 Pos 必须变 0，并在出战时清空出战 id。
func TestPawnSetsPosZero(t *testing.T) {
	h, st, a := newStorageFixture(t)
	invokeSummon(t, h, a, "rpc_server_summon_pawn", []interface{}{int32(1)})

	if st.Summons[0].Pos != 0 {
		t.Fatalf("存入后 Pos 应为 0（仓库态），实际 %d", st.Summons[0].Pos)
	}
	if st.FightSummonID != 0 {
		t.Fatalf("存入出战中的灵兽应清空 FightSummonID，实际 %d", st.FightSummonID)
	}
}

// TestRedeemRestoresPos 450 取回后 Pos 必须是空闲正数。
func TestRedeemRestoresPos(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].Pos = 0 // 先假设它在仓库
	invokeSummon(t, h, a, "rpc_server_summon_redeem", []interface{}{int32(1)})

	if st.Summons[0].Pos <= 0 {
		t.Fatalf("取回后 Pos 应为正数，实际 %d", st.Summons[0].Pos)
	}
	// 不能与 2 号冲突（2 号 Pos=2）
	if st.Summons[0].Pos == st.Summons[1].Pos {
		t.Fatalf("取回后栏位与现有灵兽冲突：%d", st.Summons[0].Pos)
	}
}

// TestRedeemPicksFirstHole 取回优先填 1 号空位。
func TestRedeemPicksFirstHole(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].Pos = 0 // 1 号进仓库
	st.Summons[1].Pos = 3 // 2 号占位 3
	invokeSummon(t, h, a, "rpc_server_summon_redeem", []interface{}{int32(1)})

	if st.Summons[0].Pos != 1 {
		t.Fatalf("应填第一个空位 1，实际 %d", st.Summons[0].Pos)
	}
}

// TestNextFreeSummonPos 单元覆盖边界。
func TestNextFreeSummonPos(t *testing.T) {
	st := &fs2server.PlayerState{}
	mk := func(id uint32, pos int32) fs2server.SummonInstance {
		return fs2server.SummonInstance{SummonID: id, Pos: pos}
	}
	// 空表 → 1
	if got := nextFreeSummonPos(st, 0); got != 1 {
		t.Fatalf("空表应为 1，实际 %d", got)
	}
	// 占 1,2 → 3
	st.Summons = []fs2server.SummonInstance{mk(1, 1), mk(2, 2)}
	if got := nextFreeSummonPos(st, 0); got != 3 {
		t.Fatalf("占满 1,2 应为 3，实际 %d", got)
	}
	// 占 1,3 → 2（填空洞）
	st.Summons = []fs2server.SummonInstance{mk(1, 1), mk(2, 3)}
	if got := nextFreeSummonPos(st, 0); got != 2 {
		t.Fatalf("应填空洞 2，实际 %d", got)
	}
	// 仓库态不占位
	st.Summons = []fs2server.SummonInstance{mk(1, 1), mk(2, 0)}
	if got := nextFreeSummonPos(st, 0); got != 2 {
		t.Fatalf("仓库态不占位，应得 2，实际 %d", got)
	}
}

// ---- 涅槃（442 jinhua kind=1） ----

// TestJinhuaKind1ProgressToGrow 涅槃每次 +10 进度，累计 50 才提升品质。
func TestJinhuaKind1ProgressToGrow(t *testing.T) {
	h, st, a := newStorageFixture(t)
	s := &st.Summons[0]
	oldGrow := s.Grow
	oldIniAtt := s.IniAtt

	// 前 4 次只加进度，不升品质。
	for i := 0; i < 4; i++ {
		invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)})
	}
	if s.Grow != oldGrow || s.Usefeather != 40 {
		t.Fatalf("4 次后应 Grow=%d 进度=40，实际 Grow=%d 进度=%d", oldGrow, s.Grow, s.Usefeather)
	}

	// 第 5 次满 50 → 品质 +1、进度归零、资质（Zz*）+10（慧根不动，2026-12-12 口径）。
	oldZzAtt := s.ZzAtt
	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)})
	if s.Grow != oldGrow+1 {
		t.Fatalf("满进度后 Grow 应 +1：%d -> %d", oldGrow, s.Grow)
	}
	if s.Usefeather != 0 {
		t.Fatalf("提升品质后进度应清零，实际 %d", s.Usefeather)
	}
	if s.IniAtt != oldIniAtt {
		t.Fatalf("涅槃不应改慧根 IniAtt：%d -> %d", oldIniAtt, s.IniAtt)
	}
	if s.ZzAtt != oldZzAtt+10 {
		t.Fatalf("涅槃后 ZzAtt 应 +10：%d -> %d", oldZzAtt, s.ZzAtt)
	}
}

// TestJinhuaKind1AtMaxGrowRejected 品质已满时不得再加。
func TestJinhuaKind1AtMaxGrowRejected(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].Grow = fs2server.SummonGrowMax
	oldIniAtt := st.Summons[0].IniAtt

	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)})

	if st.Summons[0].Grow != fs2server.SummonGrowMax {
		t.Fatalf("品质已满不应再增：%d", st.Summons[0].Grow)
	}
	if st.Summons[0].IniAtt != oldIniAtt {
		t.Fatalf("被拒时不应改资质：%d -> %d", oldIniAtt, st.Summons[0].IniAtt)
	}
}

// TestJinhuaKind2DoesNotRaiseGrow kind=2（重生进化）不应改品质。
func TestJinhuaKind2DoesNotRaiseGrow(t *testing.T) {
	h, st, a := newStorageFixture(t)
	oldGrow := st.Summons[0].Grow
	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(2)})
	if st.Summons[0].Grow != oldGrow {
		t.Fatalf("kind=2 不应改品质：%d -> %d", oldGrow, st.Summons[0].Grow)
	}
}

// TestJinhuaKind2ChangesShape kind=2 应进化到同种族同类型的下一档造型。
func TestJinhuaKind2ChangesShape(t *testing.T) {
	h, st, a := newStorageFixture(t)
	s := &st.Summons[0]
	oldType := s.TypeID
	next, ok := summonpkg.NextSummonShape(oldType)
	if !ok {
		t.Fatalf("配置里找不到 %d 的下一档造型", oldType)
	}

	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(2)})

	if s.TypeID != next {
		t.Fatalf("kind=2 应进化到 %d，实际 %d", next, s.TypeID)
	}
	if s.OldTypeID != oldType {
		t.Fatalf("OldTypeID 应记录旧造型 %d，实际 %d", oldType, s.OldTypeID)
	}
	if s.Resid != summonpkg.SummonResid(next) {
		t.Fatalf("Resid 应更新为 %d，实际 %d", summonpkg.SummonResid(next), s.Resid)
	}
}

// TestJinhuaKind1ConsumesFeather 涅槃（普通品质）应扣 10 个凤凰之羽。
func TestJinhuaKind1ConsumesFeather(t *testing.T) {
	h, st, a := newStorageFixture(t)

	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)})

	var got uint32
	for _, stack := range st.BagStacks {
		if stack.CType == "ZH00008" {
			got += stack.Amount
		}
	}
	if got != 990 {
		t.Fatalf("涅槃后凤凰之羽应剩 990，实际 %d", got)
	}
}

// TestJinhuaKind1RejectsWhenNoMaterial 材料不足时涅槃应中止且不掉品质。
func TestJinhuaKind1RejectsWhenNoMaterial(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Items = map[string]uint32{}
	st.BagStacks = nil
	st.NormalizeBag()
	oldGrow := st.Summons[0].Grow

	invokeSummon(t, h, a, "rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)})

	if st.Summons[0].Grow != oldGrow {
		t.Fatalf("材料不足不应涅槃：Grow %d -> %d", oldGrow, st.Summons[0].Grow)
	}
}

// TestNiepanPreviewDiffers 445 的 cur 与 next 必须不同（否则面板显示"可涅槃 0"）。
func TestNiepanPreviewDiffers(t *testing.T) {
	s := &fs2server.SummonInstance{
		SummonID: 1, TypeID: 11011, Grade: 5, Grow: 1, Name: "兽", TalentInit: true,
		IniHP: 100, ZzHP: 50, IniMP: 100, ZzMP: 50,
		IniAtt: 10, ZzAtt: 5, IniFangyu: 10, ZzFangyu: 5,
		IniSpe: 10, ZzSpe: 5, IniQiangfa: 10, ZzQiangfa: 5,
		IniKangfa: 10, ZzKangfa: 5,
	}
	fs2server.ApplySummonGrowth(s)
	cur := summonZZMaxMap(s)
	next := summonZZMaxMapPreview(s)

	if cur["att"] == next["att"] {
		t.Fatalf("涅槃预览的 att 应与当前不同：cur=%v next=%v", cur["att"], next["att"])
	}
	if cur["hp"] == next["hp"] {
		t.Fatalf("涅槃预览的 hp 应与当前不同：cur=%v next=%v", cur["hp"], next["hp"])
	}
	// 原实例不能被改
	if s.Grow != 1 || s.IniAtt != 10 {
		t.Fatalf("预览不应修改原实例：Grow=%d IniAtt=%d", s.Grow, s.IniAtt)
	}
}

// TestSummonNiepanNeed 材料需求与客户端一致。
func TestSummonNiepanNeed(t *testing.T) {
	cases := []struct {
		grow uint32
		want int32
	}{
		{1, 50}, {2, 50}, {3, 100}, {4, 0},
	}
	for _, c := range cases {
		if got := fs2server.SummonNiepanNeed(c.grow); got != c.want {
			t.Fatalf("SummonNiepanNeed(%d) = %d，期望 %d", c.grow, got, c.want)
		}
	}
}

// ---- 技能融合 & 464 装备校验（2026-12-07） ----

// TestSummonFuseLearnable 可领悟集合 = 副宠有、主宠没有。
func TestSummonFuseLearnable(t *testing.T) {
	main := &fs2server.SummonInstance{SkillLib: []string{"a", "b"}}
	material := &fs2server.SummonInstance{SkillLib: []string{"b", "c", "d"}}
	got := summonFuseLearnable(main, material)
	want := map[string]bool{"c": true, "d": true}
	if len(got) != 2 {
		t.Fatalf("可领悟=%v，期望 [c d]", got)
	}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("多出技能 %q：%v", g, got)
		}
	}
}

// TestSummonFuseLearnableEmpty 副宠没有主宠缺的技能 → 空（客户端会置灰该副宠）。
func TestSummonFuseLearnableEmpty(t *testing.T) {
	main := &fs2server.SummonInstance{SkillLib: []string{"a", "b"}}
	material := &fs2server.SummonInstance{SkillLib: []string{"a", "b"}}
	if got := summonFuseLearnable(main, material); len(got) != 0 {
		t.Fatalf("应无可领悟技能，实得 %v", got)
	}
}

// TestRongheMergesSkillLib 融合后主宠 SkillLib 必须增长（逐个掷骰，可能 0 个）。
func TestRongheMergesSkillLib(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Items["ZH00007"] = 1 // 普通融合消耗融合石
	// 主宠 1 号会 a/b；副宠 2 号会 a/c/d/e（c/d/e 可领悟）
	st.Summons[0].SkillLib = []string{"a", "b"}
	st.Summons[1].SkillLib = []string{"a", "c", "d", "e"}

	before := len(st.Summons[0].SkillLib)
	invokeSummon(t, h, a, "rpc_server_summon_ronghe",
		[]interface{}{int32(1), int32(2), int32(0)})

	// 副宠被消耗
	if len(st.Summons) != 1 {
		t.Fatalf("融合后应只剩主宠，实得 %d 只", len(st.Summons))
	}
	if st.Items["ZH00007"] != 0 {
		t.Fatalf("融合石未消耗：%d", st.Items["ZH00007"])
	}
	s := st.Summons[0]
	if len(s.SkillLib) < before {
		t.Fatalf("SkillLib 不应减少：%d -> %d", before, len(s.SkillLib))
	}
	// 新增的必须来自 {c,d,e}，且不超过 3 个
	added := s.SkillLib[before:]
	if len(added) > 3 {
		t.Fatalf("一次融合最多加 3 个技能，实加 %v", added)
	}
	allow := map[string]bool{"c": true, "d": true, "e": true}
	for _, g := range added {
		if !allow[g] {
			t.Fatalf("融合出非可领悟技能 %q：%v", g, added)
		}
	}
}

// TestRongheKeepsSkillLibWhenNoLearnable 副宠没有可领悟技能时拒绝：不删副宠、不扣材料。
func TestRongheKeepsSkillLibWhenNoLearnable(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Items["ZH00007"] = 1
	st.Summons[0].SkillLib = []string{"a", "b"}
	st.Summons[1].SkillLib = []string{"a", "b"}

	invokeSummon(t, h, a, "rpc_server_summon_ronghe",
		[]interface{}{int32(1), int32(2), int32(0)})

	if len(st.Summons) != 2 {
		t.Fatalf("无可领悟技能应拒绝且不消耗副宠，实得 %d 只", len(st.Summons))
	}
	if st.Items["ZH00007"] != 1 {
		t.Fatalf("无可领悟技能不应扣融合石：%d", st.Items["ZH00007"])
	}
	if got := st.Summons[0].SkillLib; len(got) != 2 {
		t.Fatalf("无可领悟技能时 SkillLib 不应变：%v", got)
	}
}

// TestWieldSkillRejectsUnlearned 464 免费装备必须校验「已融合学会」。
func TestWieldSkillRejectsUnlearned(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].SkillLib = []string{"1110101"}

	invokeSummon(t, h, a, "rpc_server_summon_wield_skill",
		[]interface{}{int32(1), int32(1), "9999999", int32(0)})

	for _, v := range st.Summons[0].Skills {
		if v == "9999999" {
			t.Fatalf("未学会的技能不应被装备：%v", st.Summons[0].Skills)
		}
	}
}

// TestWieldSkillAcceptsLearned 已学会的技能可以免费装备。
func TestWieldSkillAcceptsLearned(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].SkillLib = []string{"1110101"}

	invokeSummon(t, h, a, "rpc_server_summon_wield_skill",
		[]interface{}{int32(1), int32(1), "1110101", int32(0)})

	found := false
	for _, v := range st.Summons[0].Skills {
		if v == "1110101" {
			found = true
		}
	}
	if !found {
		t.Fatalf("已学会的技能应能装备，Skills=%v", st.Summons[0].Skills)
	}
}

// TestWieldSkillRejectsDuplicate 同一技能不能占两个栏位。
func TestWieldSkillRejectsDuplicate(t *testing.T) {
	h, st, a := newStorageFixture(t)
	st.Summons[0].SkillLib = []string{"1110101"}
	st.Summons[0].Skills = []string{"1110101", ""}

	invokeSummon(t, h, a, "rpc_server_summon_wield_skill",
		[]interface{}{int32(1), int32(1), "1110101", int32(0)})

	if st.Summons[0].Skills[1] == "1110101" {
		t.Fatalf("同一技能不应占两个栏位：%v", st.Summons[0].Skills)
	}
}

// TestWieldSkillReplacesOccupiedSlot 已激活技能必须能被未激活技能替换。
// 2026-12-14 用户报告「灵兽技能已经激活，就无法用未激活的技能替换」：根因在客户端
// 「激活/替换」按钮固定发 slot=0（只能找空位），服务端 slot>0 路径本来就是覆盖写。
// 这条测试把「目标孔位已占用时直接覆盖、其余孔位不动」钉住，防止以后有人补一个
// 「目标已占用」的拒绝分支把替换功能堵回去。
func TestWieldSkillReplacesOccupiedSlot(t *testing.T) {
	h, st, a := newStorageFixture(t)
	s := &st.Summons[0]
	s.Jingjie = 3
	s.Grow = 4 // 孔位 1..5 已解锁（pos_to_grow: 2→2, 4→3；pos_to_jingjie 5→3）
	s.SkillLib = []string{"1", "10"}
	s.Skills = []string{"11", "12", "13", "14", "15"} // 满 5 孔

	want, ok := fs2server.SummonSkillFullIDAt("10", s.Jingjie)
	if !ok {
		t.Fatal("配置缺 base 10 在当前境界的档位")
	}
	invokeSummon(t, h, a, "rpc_server_summon_wield_skill",
		[]interface{}{int32(1), int32(1), "10", int32(2)})

	if len(s.Skills) != 5 {
		t.Fatalf("替换不应改变栏位数量，实际 %v", s.Skills)
	}
	if s.Skills[1] != want {
		t.Fatalf("第 2 孔应被覆盖为 %s，实际 %v", want, s.Skills)
	}
	if got := indexOfSkillBase(s.Skills, "10"); got != 1 {
		t.Fatalf("新技能应落在第 2 孔，实际下标 %d，Skills=%v", got, s.Skills)
	}
	if s.Skills[0] != "11" || s.Skills[2] != "13" || s.Skills[3] != "14" || s.Skills[4] != "15" {
		t.Fatalf("替换第 2 孔不应动其他孔位：%v", s.Skills)
	}
	if s.Skills[1] == "12" {
		t.Fatalf("被替换掉的旧技能不应残留：%v", s.Skills)
	}
}

// TestSummonMaxCount 灵兽栏上限 = max(3, 3×境界)。
func TestSummonMaxCount(t *testing.T) {
	cases := []struct {
		jingjie uint32
		want    int32
	}{{0, 3}, {1, 3}, {2, 6}, {5, 15}}
	for _, c := range cases {
		st := &fs2server.PlayerState{JIngjie: c.jingjie}
		if got := fs2server.SummonMaxCount(st); got != c.want {
			t.Fatalf("境界 %d 上限=%d want %d", c.jingjie, got, c.want)
		}
	}
	if got := fs2server.SummonMaxCount(nil); got != 3 {
		t.Fatalf("nil 上限=%d want 3", got)
	}
}

// TestDropSummonCompactsPos 430 放生后重排 Pos 并发 417。
func TestDropSummonCompactsPos(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Level = 20
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.FightSummonID = 1

	f.call(t, 430, []interface{}{int32(1)})
	if len(f.st.Summons) != 1 || f.st.Summons[0].SummonID != 2 {
		t.Fatalf("放生后剩余灵兽=%+v", f.st.Summons)
	}
	if f.st.Summons[0].Pos != 1 {
		t.Fatalf("剩余灵兽 Pos=%d want 1", f.st.Summons[0].Pos)
	}
	// 先 400 删除，再 417 重排。
	del := f.frameArgs(t, 400, f.nextFrame(t, 400))
	summonWantI32(t, del[0], 1, "400.summon_id")
	pos := f.frameArgs(t, 417, f.nextFrame(t, 417))
	summonWantI32(t, pos[0], 2, "417.summon_id")
	summonWantI32(t, pos[1], 1, "417.pos")
	f.noMoreFrames(t)
}

// TestDropSummonRejectsLowLevel 430 角色不足 15 级拒绝，不改档不回包。
func TestDropSummonRejectsLowLevel(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Level = 10
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2

	f.call(t, 430, []interface{}{int32(1)})
	if len(f.st.Summons) != 2 {
		t.Fatalf("低等级不应放生：%+v", f.st.Summons)
	}
	f.noMoreFrames(t)
}

// TestSummonRongheResReturnsMerged 453 高级融合：扣高级融合石、420 回实际领悟的技能。
func TestSummonRongheResReturnsMerged(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["ZH00068"] = 1
	f.st.Normalize()
	mainID := f.st.Summons[0].SummonID
	matID := f.st.Summons[1].SummonID
	f.st.Summons[1].SkillLib = []string{"skill_new_1", "skill_new_2", "skill_new_3"}

	f.call(t, 453, []interface{}{int32(mainID), int32(matID), int32(1)})
	if f.st.Items["ZH00068"] != 0 {
		t.Fatalf("高级融合石未消耗：%d", f.st.Items["ZH00068"])
	}
	args := f.nextFrameOf(t, 420)
	if len(args) != 1 {
		t.Fatalf("420 参数数=%d want 1", len(args))
	}
	merged := asStrings(t, args[0], "420.skill_list")
	// 高级融合石保底领悟 1 个，且必须已合并进主宠 SkillLib。
	if len(merged) == 0 {
		t.Fatal("高级融合应保底领悟 1 个技能")
	}
	owned := map[string]bool{}
	for _, id := range f.st.Summons[0].SkillLib {
		owned[id] = true
	}
	for _, v := range merged {
		id, _ := v.(string)
		if !owned[id] {
			t.Fatalf("420 技能 %q 未合并进主宠：%v", id, f.st.Summons[0].SkillLib)
		}
	}
}

// TestSummonRongheRejectsWhenNoStone 无融合石时拒绝：不删副宠、不改档。
func TestSummonRongheRejectsWhenNoStone(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Normalize()
	mainID := f.st.Summons[0].SummonID
	matID := f.st.Summons[1].SummonID
	f.st.Summons[1].SkillLib = []string{"skill_new_1"}
	libBefore := len(f.st.Summons[0].SkillLib)

	f.call(t, 453, []interface{}{int32(mainID), int32(matID), int32(0)})
	if len(f.st.Summons) != 2 {
		t.Fatalf("无融合石不应消耗副宠：%+v", f.st.Summons)
	}
	if len(f.st.Summons[0].SkillLib) != libBefore {
		t.Fatalf("无融合石不应增加技能：%v", f.st.Summons[0].SkillLib)
	}
	args := f.nextFrameOf(t, 420)
	if n := len(asStrings(t, args[0], "420.skill_list")); n != 0 {
		t.Fatalf("拒绝时 420 应为空，实得 %d", n)
	}
}

// TestSummonRongheShoulongConsumesCage 454 消耗兽笼道具、清理实例技能并回 420+406。
func TestSummonRongheShoulongConsumesCage(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["LS00020"] = 1
	f.st.Items["ZH00068"] = 1
	f.st.Normalize()
	if len(f.st.Summons) != 2 {
		t.Fatalf("Normalize 后灵兽=%d：%+v", len(f.st.Summons), f.st.Summons)
	}
	mainID := f.st.Summons[0].SummonID
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "LS00020" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("兽笼实例未生成：%+v", f.st.BagStacks)
	}
	f.call(t, 454, []interface{}{int32(mainID), int32(instID), int32(1)})
	if f.st.Items["LS00020"] != 0 {
		t.Fatalf("兽笼未消耗：%d", f.st.Items["LS00020"])
	}
	if f.st.Items["ZH00068"] != 0 {
		t.Fatalf("高级融合石未消耗：%d", f.st.Items["ZH00068"])
	}
	if _, ok := f.st.ShoulongSkills[instID]; ok {
		t.Fatal("消耗后兽笼技能应清理")
	}
	// 扣融合石/兽笼会先发 367（背包删除），再回 420 + 406；高级融合保底 1 个技能。
	args := f.nextFrameOf(t, 420)
	if len(args) != 1 {
		t.Fatalf("420 参数数=%d want 1", len(args))
	}
	if n := len(asStrings(t, args[0], "420.skill_list")); n == 0 {
		t.Fatal("高级融合应保底领悟 1 个技能")
	}
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.noMoreFrames(t)
}

// TestSummonRongheShoulongRejectsWhenNoLearnedSkill 兽笼技能主宠全会时拒绝融合且不扣道具。
func TestSummonRongheShoulongRejectsWhenNoLearnedSkill(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["LS00020"] = 1
	f.st.Items["ZH00007"] = 1
	f.st.Normalize()
	mainID := f.st.Summons[0].SummonID
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "LS00020" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("兽笼实例未生成：%+v", f.st.BagStacks)
	}
	// 先让主宠学会该兽笼的全部技能（客户端据此把兽笼置灰）。
	for _, sk := range fs2server.ShoulongSkillList(f.st, instID, "LS00020") {
		f.st.Summons[0].SkillLib = append(f.st.Summons[0].SkillLib, sk)
	}

	f.call(t, 454, []interface{}{int32(mainID), int32(instID), int32(0)})
	if f.st.Items["LS00020"] != 1 {
		t.Fatalf("无可学技能不应消耗兽笼：%d", f.st.Items["LS00020"])
	}
	if f.st.Items["ZH00007"] != 1 {
		t.Fatalf("无可学技能不应消耗融合石：%d", f.st.Items["ZH00007"])
	}
	args := f.nextFrameOf(t, 420)
	if n := len(asStrings(t, args[0], "420.skill_list")); n != 0 {
		t.Fatalf("拒绝时 420 应为空数组，实得 %d", n)
	}
	f.noMoreFrames(t)
}

// TestEggBatchAndGet 439 生成 6 只候选，438 取出其中一只并扣蛋。
func TestEggBatchAndGet(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["ZH00436"] = 1 // 精良灵兽蛋（grow=2）
	f.st.Normalize()
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "ZH00436" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("蛋实例未生成：%+v", f.st.BagStacks)
	}

	f.call(t, 439, []interface{}{int32(instID)})
	args := f.nextFrameOf(t, 401)
	if len(args) != 3 {
		t.Fatalf("401 参数数=%d want 3", len(args))
	}
	infos := asStrings(t, args[1], "401.infos")
	if len(infos) != 6 {
		t.Fatalf("批量候选=%d want 6", len(infos))
	}
	first := asMap(t, infos[0], "401.infos[0]")
	typeID, _ := first["iSummonType"].(int32)
	if typeID == 0 {
		t.Fatalf("候选 iSummonType=0：%v", first)
	}

	f.call(t, 438, []interface{}{int32(instID), int32(1)})
	if f.st.Items["ZH00436"] != 0 {
		t.Fatalf("蛋未消耗：%d", f.st.Items["ZH00436"])
	}
	if len(f.st.Summons) != 3 {
		t.Fatalf("取出后灵兽数=%d want 3", len(f.st.Summons))
	}
	if got := int32(f.st.Summons[2].TypeID); got != typeID {
		t.Fatalf("取出灵兽 typeid=%d，与候选 %d 不一致", got, typeID)
	}
	if g := f.st.Summons[2].Grade; g != 1 {
		t.Fatalf("蛋开出灵兽等级=%d，期望 1", g)
	}
	if _, ok := f.st.EggPets[instID]; ok {
		t.Fatal("取出后蛋候选应清理")
	}
}

// TestEggRenewConsumesFeather 452 刷新单蛋候选扣 1 根凤凰之羽并回 412。
func TestEggRenewConsumesFeather(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["ZH00436"] = 1
	f.st.Items["ZH00008"] = 1
	f.st.Normalize()
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "ZH00436" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("蛋实例未生成：%+v", f.st.BagStacks)
	}

	f.call(t, 452, []interface{}{int32(instID)})
	if f.st.Items["ZH00008"] != 0 {
		t.Fatalf("凤凰之羽未消耗：%d", f.st.Items["ZH00008"])
	}
	args := f.nextFrameOf(t, 412)
	if len(args) != 4 {
		t.Fatalf("412 参数数=%d want 4", len(args))
	}
	if n := len(f.st.EggPets[instID]); n != 1 {
		t.Fatalf("单蛋候选=%d want 1", n)
	}
}

// TestShoulongSkillsByItemInstance 435 按兽笼道具实例返回技能（不再回主宠）。
func TestShoulongSkillsByItemInstance(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Items["LS00020"] = 1
	f.st.Normalize()
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "LS00020" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("兽笼实例未生成：%+v", f.st.BagStacks)
	}

	f.call(t, 435, []interface{}{int32(instID)})
	args := f.nextFrameOf(t, 398)
	if len(args) != 3 {
		t.Fatalf("398 参数数=%d want 3", len(args))
	}
	skillInfo := asMap(t, args[2], "398.skill_info")
	lib := asStrings(t, skillInfo["SkillLib"], "398.SkillLib")
	if len(lib) == 0 {
		t.Fatal("兽笼技能不应为空")
	}
}

// TestSummonShoulongPreviewMatchesOpen 455 预览稳定，且 466 开出的灵兽与预览一致。
func TestSummonShoulongPreviewMatchesOpen(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons[0].Pos = 1
	f.st.Summons[1].Pos = 2
	f.st.Items["LS00020"] = 1
	// 开笼/预览要求玩家境界 ≥ 携带境界（2026-12-13）。
	f.st.Level = 100
	f.st.JIngjie = fs2server.JingjieByLevel(f.st.Level)
	f.st.Normalize()
	var instID uint32
	for _, s := range f.st.BagStacks {
		if s.CType == "LS00020" {
			instID = s.InstID
		}
	}
	if instID == 0 {
		t.Fatalf("兽笼实例未生成：%+v", f.st.BagStacks)
	}

	// 预览两次必须一致（同一实例绑定同一只灵兽）。
	f.call(t, 455, []interface{}{int32(instID)})
	first := f.frameArgs(t, 421, f.nextFrame(t, 421))
	if len(first) != 3 {
		t.Fatalf("421 参数数=%d want 3", len(first))
	}
	f.call(t, 455, []interface{}{int32(instID)})
	second := f.frameArgs(t, 421, f.nextFrame(t, 421))
	if second[0] != first[0] || second[1] != first[1] {
		t.Fatalf("重复预览不一致：%v vs %v", first[:2], second[:2])
	}

	// 开笼后的灵兽类型/成长必须与预览一致。
	f.call(t, 466, []interface{}{int32(instID)})
	if len(f.st.Summons) != 3 {
		t.Fatalf("开笼后灵兽数=%d want 3", len(f.st.Summons))
	}
	opened := f.st.Summons[2]
	if int32(opened.TypeID) != first[0].(int32) || int32(opened.Grow) != first[1].(int32) {
		t.Fatalf("开出 %d/%d 与预览 %v 不一致", opened.TypeID, opened.Grow, first[:2])
	}
	if opened.Grade != 1 {
		t.Fatalf("兽笼开出灵兽等级=%d，期望 1", opened.Grade)
	}

	// 用户口径 2026-12-13：预览面板 9 格满配 —— 技能区公共 3 + 专精 3（都从 SkillLib
	// 按种族表拆）、现有技能 3 格（Skills）。三处数字必须与开出的实物逐项相同，
	// 否则玩家会看到「预览 5 个、开出 3 个」。
	pm := asMap(t, first[2], "421.struct66")
	if got, want := ifaceJoin(pm["SkillLib"]), strings.Join(opened.SkillLib, ","); got != want {
		t.Fatalf("预览技能库=%q 与开出 %q 不一致", got, want)
	}
	if got, want := ifaceJoin(pm["Skills"]), strings.Join(opened.Skills, ","); got != want {
		t.Fatalf("预览现有技能=%q 与开出 %q 不一致", got, want)
	}
	if len(opened.SkillLib) > 6 {
		t.Fatalf("点亮技能=%d 超出 6 格（公共 3 + 专精 3）：%v", len(opened.SkillLib), opened.SkillLib)
	}
	if len(opened.Skills) > 3 {
		t.Fatalf("现有技能=%d 超出 3 格：%v", len(opened.Skills), opened.Skills)
	}
}
