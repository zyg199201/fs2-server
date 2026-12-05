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
	var got string
	for ct, n := range a.State.Items {
		if strings.HasPrefix(ct, "BE12") && n == 1 {
			got = ct
		}
	}
	if got == "" {
		t.Fatalf("未开出本门派旋照蓝装，Items=%v", a.State.Items)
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
	// 蓝装·套装·缘生（BT11）在表里没有条目，用它构造空池。
	r := fs2server.ItemUseRule{
		ID: "test_empty", Effect: "equip_box", DisplayName: "空池测试",
		Quality: "B", Tier: 1, Class: "T",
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
	for ct, n := range a.State.Items {
		// 全门派并集时门派位不固定，只锁品质 B 与境界 2（key 第 4 位）。
		if len(ct) == 7 && strings.HasPrefix(ct, "BE") && ct[3] == '2' && n == 1 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("School=0 应回退全门派并开出一件，Items=%v", a.State.Items)
	}
}

// TestItemPosSeqNotReused 锁包裹位号只增不减：连续开盒时扣物不能让位号回退。
func TestItemPosSeqNotReused(t *testing.T) {
	a, cfg := newItemUseFixture(t, 1, map[string]uint32{"ZH00137": 1, "ZH00148": 1})
	r1, _ := fs2server.RuleForItem("ZH00137")
	r2, _ := fs2server.RuleForItem("ZH00148")

	equipBoxEffect(a, cfg, r1, "ZH00137")
	first := a.State.ItemPosSeq
	equipBoxEffect(a, cfg, r2, "ZH00148")

	if first == 0 {
		t.Fatal("首次发装备后位号游标仍为 0")
	}
	if a.State.ItemPosSeq != first+1 {
		t.Fatalf("位号游标应递增: first=%d now=%d", first, a.State.ItemPosSeq)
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
	for ct, n := range a.State.Items {
		if strings.HasPrefix(ct, "BE12") && n == 1 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("383 未开出本门派装备，Items=%v", a.State.Items)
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
