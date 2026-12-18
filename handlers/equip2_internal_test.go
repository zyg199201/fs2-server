package handlers

import (
	"encoding/binary"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// drainPIDs 取出 Out 里所有帧的 pid（与 bag_replay_internal_test.go 的
// drainBagPIDs 同款口径）。补回缺失定义：本文件被改写时丢了这两个辅助函数，
// 导致整个 handlers 测试包编译失败。
func drainPIDs(a *fs2server.PlayerActor) []uint32 {
	pids := make([]uint32, 0, len(a.Out))
	for len(a.Out) > 0 {
		raw := <-a.Out
		if len(raw) < 4 {
			continue
		}
		pids = append(pids, binary.LittleEndian.Uint32(raw))
	}
	return pids
}

// hasPID 判断 pid 是否出现在帧列表里（入参用 int，兼容字面量与 int 循环变量）。
func hasPID(pids []uint32, pid int) bool {
	for _, id := range pids {
		if id == uint32(pid) {
			return true
		}
	}
	return false
}

func newEquip2Fixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{UID: 93001, School: 1, Level: 60}
	st.Normalize()
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 64),
	}
	return a, cfg
}

func TestTryWieldEquip(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	inst, ok := fs2server.GrantEquipInstance(a.State, "GEA1101")
	if !ok {
		t.Fatal("发放装备失败")
	}

	if !TryWieldEquip(a, cfg, inst.ID) {
		t.Fatal("TryWieldEquip 未命中装备")
	}
	worn, _ := a.State.EquipInstanceByID(inst.ID)
	if worn.Bag != 0 {
		t.Fatalf("穿戴后仍在背包: %+v", worn)
	}
	if !a.State.EquipGroups[501][inst.ID] {
		t.Fatal("组 501 缺少实例")
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 1651) || !hasPID(pids, 495) {
		t.Fatalf("穿戴回包缺 1651/495: %v", pids)
	}
	if !hasPID(pids, 367) {
		t.Fatalf("穿戴后应从背包删除物品（367）: %v", pids)
	}
	if hasPID(pids, 1647) {
		t.Fatalf("首次穿戴不应发 1647: %v", pids)
	}
}

func TestUnwieldHandler(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	inst, ok := fs2server.GrantEquipInstance(a.State, "GEA1101")
	if !ok {
		t.Fatal("发放装备失败")
	}
	if _, reason := a.State.WearEquip(inst.ID, 501); reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}

	dispatch := map[int]Handler{}
	RegisterEquip2Handlers(dispatch, cfg)
	fi := cfg.ByName(fnServerEquip2Unwield)
	h := dispatch[fi.ID]
	h.Handle(a, []interface{}{[]int32{int32(inst.ID)}, int32(501)})

	if len(a.State.EquipGroups[501]) != 0 {
		t.Fatal("卸下后组内仍有装备")
	}
	back, _ := a.State.EquipInstanceByID(inst.ID)
	if back.Bag <= 0 {
		t.Fatalf("卸下后未回背包: %+v", back)
	}
	pids := drainPIDs(a)
	for _, want := range []int{1647, 365, 495} {
		if !hasPID(pids, want) {
			t.Fatalf("卸下回包缺 %d: %v", want, pids)
		}
	}
}

func TestLegacyEquipWieldUnwield(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	if _, ok := fs2server.GrantEquipInstance(a.State, "GEA1101"); !ok {
		t.Fatal("发放装备失败")
	}
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	// 633 穿戴：回 612 + 495。
	h := dispatch[cfg.ByName(fnServerEquipWield).ID]
	if h == nil {
		t.Fatal("633 未注册")
	}
	h.Handle(a, []interface{}{[]interface{}{"GEA1101"}})
	if len(a.State.EquipGroups[501]) != 1 {
		t.Fatalf("633 未穿上: %v", a.State.EquipGroups[501])
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 612) || !hasPID(pids, 495) {
		t.Fatalf("633 回包缺 612/495: %v", pids)
	}
	if !hasPID(pids, 367) {
		t.Fatalf("633 穿戴后应从背包删除物品（367）: %v", pids)
	}

	// 第二件同 key：替换穿戴并回 365。
	if _, ok := fs2server.GrantEquipInstance(a.State, "GEA1101"); !ok {
		t.Fatal("发放第二件失败")
	}
	h.Handle(a, []interface{}{[]interface{}{"GEA1101"}})
	pids = drainPIDs(a)
	if !hasPID(pids, 612) || !hasPID(pids, 365) {
		t.Fatalf("替换穿戴回包缺 612/365: %v", pids)
	}

	// 632 卸下：回 611 + 365 + 495。
	h = dispatch[cfg.ByName(fnServerEquipUnwield).ID]
	if h == nil {
		t.Fatal("632 未注册")
	}
	h.Handle(a, []interface{}{[]interface{}{"GEA1101"}})
	if len(a.State.EquipGroups[501]) != 0 {
		t.Fatal("632 卸下后组内仍有装备")
	}
	pids = drainPIDs(a)
	for _, want := range []int{611, 365, 495} {
		if !hasPID(pids, want) {
			t.Fatalf("632 回包缺 %d: %v", want, pids)
		}
	}
}

func TestLegacyEquipWieldNoInstance(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)
	h := dispatch[cfg.ByName(fnServerEquipWield).ID]
	h.Handle(a, []interface{}{[]interface{}{"GEA1101"}})
	if len(a.State.EquipGroups[501]) != 0 {
		t.Fatal("无实例时不应穿戴")
	}
	if pids := drainPIDs(a); hasPID(pids, 612) {
		t.Fatalf("失败不应回 612: %v", pids)
	}
}

func TestGroupCurrentAndListHandlers(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	dispatch := map[int]Handler{}
	RegisterEquip2Handlers(dispatch, cfg)

	// 1658 切到 502 → 回 1634。
	h := dispatch[cfg.ByName(fnServerEquip2GroupCurrent).ID]
	h.Handle(a, []interface{}{int32(502)})
	if a.State.EquipCurrentGroup != 502 {
		t.Fatalf("当前组=%d want 502", a.State.EquipCurrentGroup)
	}
	if pids := drainPIDs(a); !hasPID(pids, 1634) {
		t.Fatalf("切组后缺 1634: %v", pids)
	}

	// 1659 改名 → 回 1636。
	h = dispatch[cfg.ByName(fnServerEquip2GroupRename).ID]
	h.Handle(a, []interface{}{int32(502), "打宝套装"})
	if a.State.EquipGroupName(502) != "打宝套装" {
		t.Fatalf("改名未落盘: %q", a.State.EquipGroupName(502))
	}
	if pids := drainPIDs(a); !hasPID(pids, 1636) {
		t.Fatalf("改名后缺 1636: %v", pids)
	}
}

func TestEquipInfoAndLastHandlers(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	inst, _ := fs2server.GrantEquipInstance(a.State, "GEA1101")
	dispatch := map[int]Handler{}
	RegisterEquip2Handlers(dispatch, cfg)

	h := dispatch[cfg.ByName(fnServerEquip2Info).ID]
	h.Handle(a, []interface{}{[]int32{int32(inst.ID)}})
	if pids := drainPIDs(a); !hasPID(pids, 1637) {
		t.Fatalf("详情请求缺 1637: %v", pids)
	}

	h = dispatch[cfg.ByName(fnServerEquip2Last).ID]
	h.Handle(a, []interface{}{[]int32{int32(inst.ID)}})
	if pids := drainPIDs(a); !hasPID(pids, 1638) {
		t.Fatalf("耐久请求缺 1638: %v", pids)
	}
}
