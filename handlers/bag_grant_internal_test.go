package handlers

// bag_grant_internal_test.go —— 统一发放/消耗的空位校验与跨堆扣减。

import (
	"fmt"
	itembag "fs2server/internal/bag"
	proto "fs2server/internal/protocol"
	"testing"

	"fs2server"
)

func newBagGrantFixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID: 95001,
		BagState: fs2server.BagState{
			Items:    map[string]uint32{},
			ItemInst: map[string]uint32{},
			GemItems: map[uint32]string{},
			GemSlots: map[uint32]int32{},
		},
		EquipState: fs2server.EquipState{
			EquipInstances: map[uint32]fs2server.EquipInst{},
			EquipGroups:    map[int32]map[uint32]bool{},
		},
	}
	st.NormalizeBag()
	a := &fs2server.PlayerActor{UID: st.UID, State: st, Out: make(chan []byte, 256)}
	return a, cfg
}

// TestGrantItemRespectsMaxStack 超过单堆上限时拆成多堆。
func TestGrantItemRespectsMaxStack(t *testing.T) {
	a, cfg := newBagGrantFixture(t)
	// RW01001 任务物品 iMaxAmount=10。
	if got := itembag.ItemMaxStack("RW01001"); got != 10 {
		t.Fatalf("RW01001 叠加上限=%d want=10", got)
	}
	if err := GrantItem(a, cfg, "RW01001", 12); err != nil {
		t.Fatalf("发放失败: %v", err)
	}
	if len(a.State.BagStacks) != 2 {
		t.Fatalf("应拆成 2 堆，实得 %d: %+v", len(a.State.BagStacks), a.State.BagStacks)
	}
	if a.State.Items["RW01001"] != 12 {
		t.Fatalf("总数=%d want=12", a.State.Items["RW01001"])
	}
	// 再发 5 个：第二堆 2+5=7。
	if err := GrantItem(a, cfg, "RW01001", 5); err != nil {
		t.Fatalf("二次发放失败: %v", err)
	}
	if len(a.State.BagStacks) != 2 {
		t.Fatalf("二次发放不应新建堆，实得 %d", len(a.State.BagStacks))
	}
	if a.State.Items["RW01001"] != 17 {
		t.Fatalf("总数=%d want=17", a.State.Items["RW01001"])
	}
}

// TestGrantItemBagFull 背包满时发放失败且不产生半发放。
func TestGrantItemBagFull(t *testing.T) {
	a, cfg := newBagGrantFixture(t)
	for i := 0; i < 144; i++ {
		a.State.Items[fmt.Sprintf("TT%05d", i)] = 1
	}
	a.State.NormalizeBag()
	if a.State.BagSize != 144 {
		t.Fatalf("BagSize=%d want=144", a.State.BagSize)
	}
	before := len(a.State.BagStacks)
	if err := GrantItem(a, cfg, "CL01017", 1); err == nil {
		t.Fatal("背包满时应发放失败")
	}
	if len(a.State.BagStacks) != before {
		t.Fatalf("失败后堆数变化: %d → %d", before, len(a.State.BagStacks))
	}
	if _, ok := a.State.Items["CL01017"]; ok {
		t.Fatal("失败后不应写入 Items")
	}
}

// TestConsumeItemAcrossStacks 跨堆扣减：先扣低栏位，清零回 367，剩余回 366。
func TestConsumeItemAcrossStacks(t *testing.T) {
	a, cfg := newBagGrantFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{
		{InstID: 11, CType: "CL01017", Amount: 3, Slot: 1},
		{InstID: 12, CType: "CL01017", Amount: 5, Slot: 2},
	}
	st.SlotIndex = map[int32]fs2server.BagRef{
		1: {Kind: fs2server.BagRefStack, CType: "CL01017", InstID: 11},
		2: {Kind: fs2server.BagRefStack, CType: "CL01017", InstID: 12},
	}
	st.Items = map[string]uint32{"CL01017": 8}
	if err := ConsumeItem(a, cfg, "CL01017", 4); err != nil {
		t.Fatalf("扣减失败: %v", err)
	}
	if st.Items["CL01017"] != 4 {
		t.Fatalf("剩余=%d want=4", st.Items["CL01017"])
	}
	if len(st.BagStacks) != 1 || st.BagStacks[0].InstID != 12 || st.BagStacks[0].Amount != 4 {
		t.Fatalf("剩余堆错误: %+v", st.BagStacks)
	}
	if _, ok := st.SlotIndex[1]; ok {
		t.Fatal("清零堆的栏位未释放")
	}
	pids := drainBagPIDs(a)
	if countBagPID(pids, 367) != 1 {
		t.Fatalf("应发 1 次 367: %v", pids)
	}
	if countBagPID(pids, 366) != 1 {
		t.Fatalf("应发 1 次 366: %v", pids)
	}
}

// TestConsumeInstGem 宝石实例扣减后同步清理栏位索引。
func TestConsumeInstGem(t *testing.T) {
	a, cfg := newBagGrantFixture(t)
	st := a.State
	st.GemItems[9] = "BS01010"
	st.GemSlots[9] = 3
	st.NormalizeBag()
	if err := ConsumeInst(a, cfg, 9, 1); err != nil {
		t.Fatalf("扣宝石失败: %v", err)
	}
	if _, ok := st.GemItems[9]; ok {
		t.Fatal("宝石未删除")
	}
	if _, ok := st.GemSlots[9]; ok {
		t.Fatal("宝石栏位未清理")
	}
	if _, ok := st.SlotIndex[3]; ok {
		t.Fatal("SlotIndex 未释放宝石栏位")
	}
	// 不存在的实例必须报错。
	if err := ConsumeInst(a, cfg, 9999, 1); err == nil {
		t.Fatal("不存在实例应报错")
	}
}
