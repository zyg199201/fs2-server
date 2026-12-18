package handlers

// 装备修理（504/506）与快捷栏持久化（642/643）的协议级测试。

import (
	"encoding/binary"
	"encoding/json"
	equipcfg "fs2server/internal/equip"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

type repairFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newRepairFixture(t *testing.T, cash uint64) *repairFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{
		UID:        93001,
		Name:       "repair-test",
		Cash:       cash,
		EquipState: fs2server.EquipState{EquipInstances: map[uint32]fs2server.EquipInst{}},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterRepairHandlers(d, cfg)
	RegisterShortcutHandlers(d, cfg)
	return &repairFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// invoke 投递 handler 并执行 In 里的状态消息（SaveMsg 只消费不落盘）。
func (f *repairFixture) invoke(t *testing.T, fid int, values []interface{}) {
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
	h.Handle(f.actor, args)
	for {
		select {
		case m := <-f.actor.In:
			if _, ok := m.(fs2server.SaveMsg); ok {
				continue
			}
			m.Apply(f.st, f.actor)
		default:
			return
		}
	}
}

// drain 收集 handler 发出的 S2C 帧：pid → 参数。
func (f *repairFixture) drain() map[int][]interface{} {
	res := map[int][]interface{}{}
	for {
		select {
		case raw := <-f.actor.Out:
			if len(raw) < 4 {
				continue
			}
			pid := int(binary.LittleEndian.Uint32(raw[:4]))
			p, err := proto.ParseFPacket(raw)
			if err != nil {
				continue
			}
			vals, err := proto.UnpackCall(f.cfg, pid, p)
			if err != nil {
				continue
			}
			res[pid] = vals
		default:
			return res
		}
	}
}

// TestRepairCashAndFastRepair 504 计算费用、506 扣费并修满。
func TestRepairCashAndFastRepair(t *testing.T) {
	f := newRepairFixture(t, 1000)
	cfg, ok := equipcfg.NewEquipConfigByKey("GEE1401")
	if !ok || cfg.Durability < 60 {
		t.Fatalf("GEE1401 配置不可用或耐久不足：%+v", cfg)
	}
	f.st.EquipInstances[1] = fs2server.EquipInst{ID: 1, Type: "GEE1401", Last: cfg.Durability - 30}
	f.st.EquipInstances[2] = fs2server.EquipInst{ID: 2, Type: "GEE1401", Last: cfg.Durability - 50}

	calcID := f.cfg.ByName(fnServerCalcRepairCash).ID
	f.invoke(t, calcID, nil)
	frames := f.drain()
	got, ok := frames[f.cfg.ByName(fnClientCalcRepairCash).ID]
	if !ok || len(got) == 0 {
		t.Fatalf("504 未回 500：%v", frames)
	}
	if cash, _ := got[0].(int32); cash != 400 {
		t.Fatalf("修理费用应为 400，实际 %d", cash)
	}

	fixID := f.cfg.ByName(fnServerFastRepair).ID
	f.invoke(t, fixID, nil)
	if f.st.Cash != 600 {
		t.Fatalf("快速修理后现金应剩 600，实际 %d", f.st.Cash)
	}
	for id, inst := range f.st.EquipInstances {
		if inst.Last != cfg.Durability {
			t.Fatalf("实例 %d 耐久未修满：%d/%d", id, inst.Last, cfg.Durability)
		}
	}
	frames = f.drain()
	got = frames[f.cfg.ByName(fnClientCalcRepairCash).ID]
	if len(got) == 0 {
		t.Fatalf("506 未回 500 刷新费用")
	}
	if cash, _ := got[0].(int32); cash != 0 {
		t.Fatalf("修满后费用应为 0，实际 %d", cash)
	}
}

// TestFastRepairNoCash 金钱不足时不扣费、不改耐久。
func TestFastRepairNoCash(t *testing.T) {
	f := newRepairFixture(t, 10)
	cfg, ok := equipcfg.NewEquipConfigByKey("GEE1401")
	if !ok || cfg.Durability < 60 {
		t.Fatalf("GEE1401 配置不可用或耐久不足：%+v", cfg)
	}
	f.st.EquipInstances[1] = fs2server.EquipInst{ID: 1, Type: "GEE1401", Last: cfg.Durability - 30}

	f.invoke(t, f.cfg.ByName(fnServerFastRepair).ID, nil)
	f.drain()
	if f.st.Cash != 10 {
		t.Fatalf("金钱不足不应扣费，实际 %d", f.st.Cash)
	}
	if f.st.EquipInstances[1].Last != cfg.Durability-30 {
		t.Fatalf("金钱不足不应改耐久，实际 %d", f.st.EquipInstances[1].Last)
	}
}

// TestShortcutSaveRoundTrip 642/643 写入后 JSON 可解析且内容一致。
func TestShortcutSaveRoundTrip(t *testing.T) {
	f := newRepairFixture(t, 0)
	normalID := f.cfg.ByName(fnServerShortcutNormalSave).ID
	fightID := f.cfg.ByName(fnServerShortcutSave).ID

	f.invoke(t, normalID, []interface{}{[]interface{}{int32(1), int32(3)}, []interface{}{"skill_a", "item_b"}})
	f.invoke(t, fightID, []interface{}{[]interface{}{int32(2)}, []interface{}{"skill_c"}})

	var raw fs2server.ShortcutData
	if err := json.Unmarshal([]byte(f.st.Shortcuts), &raw); err != nil {
		t.Fatalf("Shortcuts 不是合法 JSON：%q err=%v", f.st.Shortcuts, err)
	}
	if len(raw.Normal) != 2 || raw.Normal[0].Index != 1 || raw.Normal[1].Link != "item_b" {
		t.Fatalf("普通栏内容不符：%+v", raw.Normal)
	}
	if len(raw.Fight) != 1 || raw.Fight[0].Index != 2 || raw.Fight[0].Link != "skill_c" {
		t.Fatalf("战斗栏内容不符：%+v", raw.Fight)
	}

	d := fs2server.ParseShortcuts(f.st.Shortcuts)
	if len(d.Normal) != 2 || len(d.Fight) != 1 {
		t.Fatalf("ParseShortcuts 读回不一致：%+v", d)
	}

	// 620 帧：index=1 战斗栏（index=0 是普通栏）。
	frame := fs2server.BuildFightShortcutPacket(d.Fight)
	if len(frame) < 8 || binary.LittleEndian.Uint32(frame[:4]) != 620 {
		t.Fatalf("620 帧头错误：%x", frame[:8])
	}
}
