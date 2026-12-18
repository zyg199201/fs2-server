package handlers

// bag_legacy_move_internal_test.go —— 旧装备实例参与整理/移动的回归测试。
//
// 2026-12-13 真机现象：背包里 8 件旧装备（BE/PE 系）在客户端看得见，点「整理」
// 只排好普通物品与宝石，这几件周围始终留着空格。根因是 379/376/377 的
// bagCurrentRef 只认 BagStacks / GemItems / EquipInstances，没有
// LegacyEquipInstances 分支 —— 旧装备在服务端等于"查不到"，移动全被拒。

import (
	"testing"

	"fs2server"
)

// TestBag379MovesLegacyEquip 旧装备实例能被 379 正常移动，并回 369。
func TestBag379MovesLegacyEquip(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = nil
	st.GemItems = nil
	st.EquipInstances = nil
	st.LegacyEquipInstances = map[uint32]fs2server.LegacyEquipInst{
		200: {ID: 200, Type: "BE44706", Bag: 1, Pos: 5},
	}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActMove}.Handle(a, []interface{}{int32(200), map[string]interface{}{
		"iItemId":  int32(200),
		"pos_from": map[string]interface{}{"iBag": int32(1), "iPos": int32(5)},
		"pos_to":   map[string]interface{}{"iBag": int32(1), "iPos": int32(1)},
	}})

	inst := st.LegacyEquipInstances[200]
	if inst.Bag != 1 || inst.Pos != 1 {
		t.Fatalf("旧装备未移动：bag=%d pos=%d（want 1/1）", inst.Bag, inst.Pos)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 1 {
		t.Fatalf("应回 1 次 369，实得 %d", n)
	}
}

// TestBag379SwapsLegacyEquipWithStack 旧装备与普通堆互换位置。
func TestBag379SwapsLegacyEquipWithStack(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 2}}
	st.Items = map[string]uint32{"CL01017": 2}
	st.GemItems = nil
	st.EquipInstances = nil
	st.LegacyEquipInstances = map[uint32]fs2server.LegacyEquipInst{
		200: {ID: 200, Type: "BE44706", Bag: 1, Pos: 1},
	}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActMove}.Handle(a, []interface{}{int32(200), map[string]interface{}{
		"iItemId":  int32(200),
		"pos_from": map[string]interface{}{"iBag": int32(1), "iPos": int32(1)},
		"pos_to":   map[string]interface{}{"iBag": int32(1), "iPos": int32(2)},
	}})

	inst := st.LegacyEquipInstances[200]
	if inst.Bag != 1 || inst.Pos != 2 {
		t.Fatalf("旧装备未换到 pos=2：bag=%d pos=%d", inst.Bag, inst.Pos)
	}
	if got := st.FindStack(10).Slot; got != 1 {
		t.Fatalf("普通堆应被换到 slot 1，实得 %d", got)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 2 {
		t.Fatalf("交换应回 2 次 369（双方各一条），实得 %d", n)
	}
}

// TestBag377DropsLegacyEquip 旧装备能被 377 丢弃，栏位释放、实例删除。
func TestBag377DropsLegacyEquip(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = nil
	st.GemItems = nil
	st.EquipInstances = nil
	st.LegacyEquipInstances = map[uint32]fs2server.LegacyEquipInst{
		200: {ID: 200, Type: "BE44706", Bag: 1, Pos: 1},
	}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActDel}.Handle(a, []interface{}{int32(200)})

	if _, ok := st.LegacyEquipInstances[200]; ok {
		t.Fatal("旧装备未被删除")
	}
	if _, used := st.SlotIndex[1]; used {
		t.Fatal("栏位未释放")
	}
	if n := countBagPID(drainBagPIDs(a), 367); n != 1 {
		t.Fatalf("应回 1 次 367，实得 %d", n)
	}
}
