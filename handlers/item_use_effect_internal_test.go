package handlers

import (
	"strings"
	"testing"

	"fs2server"
	"fs2server/proto"
)

// item_use_effect_internal_test.go —— 装备宝盒效果与扣物的守卫测试。
//
// 重点锁三件事：
//  1. 开出的是本门派前缀的装备，且真正进了 Items；
//  2. 盒子数量扣减/删除与 365/366/367 帧一致；
//  3. 空池不扣盒。

func newItemUseFixture(t *testing.T, school int32, items map[string]uint32) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:        92001,
		School:     school,
		Items:      items,
		ItemInst:   map[string]uint32{},
		NextItemID: 100,
	}
	for ct := range items {
		st.ItemInst[ct] = st.NextItemID
		st.NextItemID++
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 32),
	}
	return a, cfg
}

func drainPIDs(a *fs2server.PlayerActor) []uint32 {
	var pids []uint32
	for {
		select {
		case b := <-a.Out:
			p, err := proto.ParseFPacket(b)
			if err != nil {
				continue
			}
			pids = append(pids, p.PID())
		default:
			return pids
		}
	}
}

func hasPID(pids []uint32, fid int) bool {
	for _, p := range pids {
		if int(p) == fid {
			return true
		}
	}
	return false
}

// TestSummonExpGourdUse 验证经验灵葫：注入升级、存量清零、扣 1 个、发 406。
func TestSummonExpGourdUse(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"RW01130": 1})
	s := fs2server.NewSummonInstance(1, 11011)
	a.State.Summons = []fs2server.SummonInstance{s}
	a.State.FightSummonID = 1
	a.State.GourdExp = map[string]uint64{"RW01130": 10}

	r, ok := fs2server.RuleForItem("RW01130")
	if !ok || r.Effect != "summon_exp_gourd" || r.Confirm {
		t.Fatalf("RW01130 规则错误: ok=%v effect=%q confirm=%v", ok, r.Effect, r.Confirm)
	}
	runItemUseEffect(a, cfg, r, "RW01130")

	// 1 级需 2、2 级需 7：10 点 → 3 级剩 1。
	if a.State.Summons[0].Grade != 3 || a.State.Summons[0].Exp != 1 {
		t.Fatalf("注入结果错误: grade=%d exp=%d", a.State.Summons[0].Grade, a.State.Summons[0].Exp)
	}
	if a.State.GourdExp["RW01130"] != 0 {
		t.Fatalf("葫应清空，实得 %d", a.State.GourdExp["RW01130"])
	}
	if a.State.Items["RW01130"] != 0 {
		t.Fatalf("道具应被消耗，实得 %d", a.State.Items["RW01130"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 406) {
		t.Fatalf("应发 406，实际 %v", pids)
	}
}

// TestSummonQinmiGourdUse 验证亲密灵葫：加亲密、扣 1 个、发 418。
func TestSummonQinmiGourdUse(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"RW01169": 1})
	s := fs2server.NewSummonInstance(1, 11011)
	s.Qinmi = 5
	a.State.Summons = []fs2server.SummonInstance{s}
	a.State.FightSummonID = 1
	a.State.GourdExp = map[string]uint64{"RW01169": 100}

	r, ok := fs2server.RuleForItem("RW01169")
	if !ok || r.Effect != "summon_qinmi_gourd" {
		t.Fatalf("RW01169 规则错误: ok=%v effect=%q", ok, r.Effect)
	}
	runItemUseEffect(a, cfg, r, "RW01169")

	if a.State.Summons[0].Qinmi != 105 {
		t.Fatalf("亲密=%d want 105", a.State.Summons[0].Qinmi)
	}
	if a.State.Items["RW01169"] != 0 || a.State.GourdExp["RW01169"] != 0 {
		t.Fatalf("道具/存量应清空: items=%d gourd=%d",
			a.State.Items["RW01169"], a.State.GourdExp["RW01169"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 418) {
		t.Fatalf("应发 418，实际 %v", pids)
	}
}

// TestSummonGourdNoConsume 验证空葫与满级都不消耗道具。
func TestSummonGourdNoConsume(t *testing.T) {
	r, _ := fs2server.RuleForItem("RW01130")
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"RW01130": 1})
	a.State.GourdExp = map[string]uint64{}
	runItemUseEffect(a, cfg, r, "RW01130")
	if a.State.Items["RW01130"] != 1 {
		t.Fatalf("空葫不应消耗道具，实得 %d", a.State.Items["RW01130"])
	}

	a, cfg = newItemUseFixture(t, 1, map[string]uint32{"RW01130": 1})
	s := fs2server.NewSummonInstance(1, 11011)
	s.Grade = fs2server.SummonGradeMax
	a.State.Summons = []fs2server.SummonInstance{s}
	a.State.FightSummonID = 1
	a.State.GourdExp = map[string]uint64{"RW01130": 100}
	runItemUseEffect(a, cfg, r, "RW01130")
	if a.State.Items["RW01130"] != 1 || a.State.GourdExp["RW01130"] != 100 {
		t.Fatalf("满级不应消耗/清空: items=%d gourd=%d",
			a.State.Items["RW01130"], a.State.GourdExp["RW01130"])
	}
}

func TestEquipBoxGrantsSchoolItem(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1})
	r, ok := fs2server.RuleForItem("ZH00137")
	if !ok {
		t.Fatal("ZH00137 未命中规则")
	}

	equipBoxEffect(a, cfg, r, "ZH00137")

	if a.State.Items["ZH00137"] != 0 {
		t.Fatalf("宝盒应被扣光，实际剩 %d", a.State.Items["ZH00137"])
	}
	// 新版装备不再进 Items 聚合表，改为 EquipInstances 中的独立实例。
	var got string
	for _, inst := range a.State.EquipInstances {
		if strings.HasPrefix(inst.Type, "BEA2") {
			got = inst.Type
		}
	}
	if got == "" {
		t.Fatalf("未开出本门派旋照蓝装，EquipInstances=%v", a.State.EquipInstances)
	}

	fi := cfg.ByName("rpc_client_item_add")
	fd := cfg.ByName("rpc_client_item_del")
	if fi == nil || fd == nil {
		t.Fatal("rpc.cfg 缺 365/367")
	}
	pids := drainPIDs(a)
	if !hasPID(pids, int(fi.ID)) || !hasPID(pids, int(fd.ID)) {
		t.Fatalf("期望同时收到 365 与 367，实际 %v", pids)
	}
}

func TestEquipBoxStackKeepsAmount(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 2})
	r, _ := fs2server.RuleForItem("ZH00137")

	equipBoxEffect(a, cfg, r, "ZH00137")

	if a.State.Items["ZH00137"] != 1 {
		t.Fatalf("盒子应剩 1 个，实际 %d", a.State.Items["ZH00137"])
	}
	amount := cfg.ByName("rpc_client_item_amount")
	del := cfg.ByName("rpc_client_item_del")
	if amount == nil || del == nil {
		t.Fatal("rpc.cfg 缺 366/367")
	}
	pids := drainPIDs(a)
	if !hasPID(pids, int(amount.ID)) {
		t.Fatalf("期望收到 366，实际 %v", pids)
	}
	if hasPID(pids, int(del.ID)) {
		t.Fatalf("还有剩余时不应发 367，实际 %v", pids)
	}
}

func TestEquipBoxEmptyPoolNoConsume(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1})
	// 用非法品质 X 构造空池（B/P 在各境界都有回退）。
	r := fs2server.ItemUseRule{
		ID: "test_empty", Effect: "equip_box", DisplayName: "空池测试",
		Quality: "X", Tier: 2, Class: "E",
	}

	equipBoxEffect(a, cfg, r, "ZH00137")

	if a.State.Items["ZH00137"] != 1 {
		t.Fatalf("空池不应扣盒，实际 %d", a.State.Items["ZH00137"])
	}
	add := cfg.ByName("rpc_client_item_add")
	if add == nil {
		t.Fatal("rpc.cfg 缺 365")
	}
	if hasPID(drainPIDs(a), int(add.ID)) {
		t.Fatalf("空池不应发 365")
	}
}

func TestEquipBoxSchoolFallback(t *testing.T) {
	a, cfg := newItemUseFixture(t, 0, map[string]uint32{"ZH00137": 1})
	r, _ := fs2server.RuleForItem("ZH00137")

	equipBoxEffect(a, cfg, r, "ZH00137")

	found := false
	for _, inst := range a.State.EquipInstances {
		// 全门派并集时门派字母不固定，只锁品质 B 与境界 2（key 第 4 位）。
		if len(inst.Type) == 7 && strings.HasPrefix(inst.Type, "BE") && inst.Type[3] == '2' {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("School=0 应回退全门派并开出一件，EquipInstances=%v", a.State.EquipInstances)
	}
}

// TestEquipBoxSlotsNotReused 连续开盒时两件装备必须占不同栏位。
func TestEquipBoxSlotsNotReused(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1, "ZH00148": 1})
	r1, _ := fs2server.RuleForItem("ZH00137")
	r2, _ := fs2server.RuleForItem("ZH00148")

	equipBoxEffect(a, cfg, r1, "ZH00137")
	equipBoxEffect(a, cfg, r2, "ZH00148")

	slots := map[int32]bool{}
	count := 0
	for _, inst := range a.State.EquipInstances {
		if inst.Bag <= 0 {
			continue
		}
		slot := a.State.BagSlotOfPos(inst.Bag, inst.Pos)
		if slot <= 0 {
			t.Fatalf("装备栏位非法: %+v", inst)
		}
		if slots[slot] {
			t.Fatalf("装备栏位重叠: %d", slot)
		}
		slots[slot] = true
		count++
	}
	if count < 2 {
		t.Fatalf("应开出两件背包装备，实得 %d", count)
	}
}

// TestOnItemUseEquipBox 覆盖 383 入口：命中规则后直接开盒，不走副本节点判定。
func TestOnItemUseEquipBox(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1})
	inst := a.State.ItemInst["ZH00137"]
	flow := &ShajieFlow{Cfg: cfg}

	flow.OnItemUse(a, int32(inst))

	if a.State.Items["ZH00137"] != 0 {
		t.Fatalf("383 开盒后宝盒应被扣光，实际 %d", a.State.Items["ZH00137"])
	}
	found := false
	for _, inst := range a.State.EquipInstances {
		if strings.HasPrefix(inst.Type, "BEA2") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("383 未开出本门派装备，EquipInstances=%v", a.State.EquipInstances)
	}
}

// TestEquipBoxYuanShengFallback 缘生（tier1）没有蓝装，应回退到绿装。
func TestEquipBoxYuanShengFallback(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00136": 1})
	r, _ := fs2server.RuleForItem("ZH00136")

	equipBoxEffect(a, cfg, r, "ZH00136")

	found := false
	for _, inst := range a.State.EquipInstances {
		if strings.HasPrefix(inst.Type, "GEA1") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("缘生宝盒应回退到 GEA1，EquipInstances=%v", a.State.EquipInstances)
	}
}

// TestUseShoulongRejectsBox 覆盖 466：装备宝盒误走确认回调时不能扣物、不能开宠。
func TestUseShoulongRejectsBox(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1})
	d := map[int]Handler{}
	RegisterSummonHandlers(d, cfg)
	fi := cfg.ByName("rpc_server_use_shoulong")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_use_shoulong")
	}
	h := d[int(fi.ID)]
	if h == nil {
		t.Fatal("466 handler 未注册")
	}
	inst := a.State.ItemInst["ZH00137"]

	h.Handle(a, []interface{}{int32(inst)})

	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("466 未向 actor.In 投递状态消息")
	}
	if a.State.Items["ZH00137"] != 1 {
		t.Fatalf("466 不应扣装备宝盒，实际 %d", a.State.Items["ZH00137"])
	}
	if len(a.State.Summons) != 0 {
		t.Fatalf("466 不应开出宠物，实际 %d 只", len(a.State.Summons))
	}
	if !hasPID(drainPIDs(a), int(cfg.ByName(fnClientUseShoulong).ID)) {
		t.Fatalf("466 拒绝时应回空提示")
	}
}
