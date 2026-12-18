package fs2server

import (
	"fmt"
	"testing"
)

// bag_state_internal_test.go —— 背包栏位迁移与栏位操作守卫。

func newTestBagState() *PlayerState {
	return &PlayerState{
		UID: 90001,
		BagState: BagState{
			Items:    map[string]uint32{},
			ItemInst: map[string]uint32{},
			GemItems: map[uint32]string{},
			GemSlots: map[uint32]int32{},
		},
		EquipState: EquipState{
			EquipInstances: map[uint32]EquipInst{},
			EquipGroups:    map[int32]map[uint32]bool{},
		},
	}
}

// TestNormalizeBagMigratesOldItems 老档 Items/ItemInst → BagStacks，不丢不重。
func TestNormalizeBagMigratesOldItems(t *testing.T) {
	st := newTestBagState()
	st.Items = map[string]uint32{"CL01017": 5, "CL01018": 3}
	st.ItemInst = map[string]uint32{"CL01017": 10, "CL01018": 11}
	st.NextItemID = 11

	st.NormalizeBag()

	if len(st.BagStacks) != 2 {
		t.Fatalf("BagStacks=%d want=2: %+v", len(st.BagStacks), st.BagStacks)
	}
	slots := map[int32]bool{}
	for _, stack := range st.BagStacks {
		if stack.Slot < 1 || stack.Slot > st.BagSize {
			t.Fatalf("栏位越界: %+v BagSize=%d", stack, st.BagSize)
		}
		if slots[stack.Slot] {
			t.Fatalf("栏位重复: %d", stack.Slot)
		}
		slots[stack.Slot] = true
	}
	if st.Items["CL01017"] != 5 || st.Items["CL01018"] != 3 {
		t.Fatalf("派生总数不一致: %+v", st.Items)
	}
	if st.ItemInst["CL01017"] != 10 || st.ItemInst["CL01018"] != 11 {
		t.Fatalf("兼容实例 id 不一致: %+v", st.ItemInst)
	}
	if st.BagSize != 36 {
		t.Fatalf("BagSize=%d want=36", st.BagSize)
	}
	if len(st.SlotIndex) != 2 {
		t.Fatalf("SlotIndex=%d want=2", len(st.SlotIndex))
	}
	if st.ItemLocks == nil {
		t.Fatal("ItemLocks 应初始化")
	}
}

// TestNormalizeBagPages 36/72/108/144 边界与超容量明细。
func TestNormalizeBagPages(t *testing.T) {
	cases := []struct {
		count    int
		wantSize int32
		overflow int
	}{
		{36, 36, 0},
		{37, 72, 0},
		{73, 108, 0},
		{144, 144, 0},
		{145, 144, 1},
	}
	for _, tc := range cases {
		st := newTestBagState()
		for i := 0; i < tc.count; i++ {
			st.Items[fmt.Sprintf("TT%05d", i)] = 1
		}
		st.NormalizeBag()
		if st.BagSize != tc.wantSize {
			t.Fatalf("count=%d BagSize=%d want=%d", tc.count, st.BagSize, tc.wantSize)
		}
		used, overflow := st.BagOverflow()
		if used != int32(tc.count) {
			t.Fatalf("count=%d used=%d", tc.count, used)
		}
		if len(overflow) != tc.overflow {
			t.Fatalf("count=%d overflow=%d want=%d: %v", tc.count, len(overflow), tc.overflow, overflow)
		}
	}
}

// TestNormalizeBagKeepsGemAndEquipSlots 宝石/装备已有栏位保持，穿戴装备不占格。
func TestNormalizeBagKeepsGemAndEquipSlots(t *testing.T) {
	st := newTestBagState()
	st.Items["CL01017"] = 2
	st.GemItems[100] = "BS01010"
	st.GemSlots[100] = 7
	st.EquipInstances[200] = EquipInst{ID: 200, Type: "GEA1101", Bag: 2, Pos: 3}
	st.EquipInstances[201] = EquipInst{ID: 201, Type: "GEA1102", Bag: 1, Pos: 1}
	st.EquipGroups[501] = map[uint32]bool{201: true}

	st.NormalizeBag()

	if st.GemSlots[100] != 7 {
		t.Fatalf("宝石栏位被改动: %d", st.GemSlots[100])
	}
	if inst := st.EquipInstances[200]; inst.Bag != 2 || inst.Pos != 3 {
		t.Fatalf("装备栏位被改动: %+v", inst)
	}
	if inst := st.EquipInstances[201]; inst.Bag != 0 || inst.Pos != 0 {
		t.Fatalf("穿戴装备不应占背包: %+v", inst)
	}
	if ref, ok := st.SlotIndex[7]; !ok || ref.Kind != BagRefGem || ref.InstID != 100 {
		t.Fatalf("宝石索引错误: %+v", st.SlotIndex[7])
	}
	if ref, ok := st.SlotIndex[39]; !ok || ref.Kind != BagRefEquip || ref.InstID != 200 {
		t.Fatalf("装备索引错误: %+v", st.SlotIndex[39])
	}
	if ref, ok := st.SlotIndex[1]; !ok || ref.Kind != BagRefStack {
		t.Fatalf("普通堆应补到 1 号格: %+v", st.SlotIndex[1])
	}
}

// TestNormalizeBagIdempotent 重复迁移栏位不变。
func TestNormalizeBagIdempotent(t *testing.T) {
	st := newTestBagState()
	st.Items["CL01017"] = 9
	st.ItemInst["CL01017"] = 3
	st.GemItems[5] = "BS01010"
	st.NormalizeBag()
	first := append([]BagStack(nil), st.BagStacks...)
	gemSlot := st.GemSlots[5]

	st.NormalizeBag()
	if len(st.BagStacks) != len(first) {
		t.Fatalf("重复迁移堆数变化: %d → %d", len(first), len(st.BagStacks))
	}
	for i := range first {
		if st.BagStacks[i].Slot != first[i].Slot || st.BagStacks[i].InstID != first[i].InstID {
			t.Fatalf("重复迁移栏位变化: %+v → %+v", first[i], st.BagStacks[i])
		}
	}
	if st.GemSlots[5] != gemSlot {
		t.Fatalf("重复迁移宝石栏位变化: %d → %d", gemSlot, st.GemSlots[5])
	}
}

// TestBagSlotOperations 分配/移动/交换/释放。
func TestBagSlotOperations(t *testing.T) {
	st := newTestBagState()
	st.Items["CL01017"] = 5
	st.Items["CL01018"] = 3
	st.NormalizeBag()

	slot, ok := st.allocateSlot(0)
	if !ok || slot != 3 {
		t.Fatalf("allocateSlot=%d,%v want=3,true", slot, ok)
	}
	if st.moveSlot(1, 2) {
		t.Fatal("目标已占用时 moveSlot 应失败")
	}
	if !st.moveSlot(1, 5) {
		t.Fatal("moveSlot(1,5) 应成功")
	}
	if st.FindStack(st.SlotIndex[5].InstID) == nil || st.FindStack(st.SlotIndex[5].InstID).Slot != 5 {
		t.Fatal("移动后底层栏位未同步")
	}
	if !st.swapSlot(5, 2) {
		t.Fatal("swapSlot(5,2) 应成功")
	}
	if st.SlotIndex[5].InstID == st.SlotIndex[2].InstID {
		t.Fatal("交换后两栏位仍指向同一实例")
	}
	st.freeSlot(5)
	if _, used := st.SlotIndex[5]; used {
		t.Fatal("freeSlot 后索引未清理")
	}
	if slot, ok := st.allocateSlot(0); !ok || slot != 1 {
		t.Fatalf("释放后应分配最小空位 1，实得 %d,%v", slot, ok)
	}
}

// TestExpandBagLimits 扩容上限校验。
func TestExpandBagLimits(t *testing.T) {
	st := newTestBagState()
	st.NormalizeBag()
	if st.BagSize != 36 {
		t.Fatalf("初始 BagSize=%d", st.BagSize)
	}
	if err := st.ExpandBag(4); err != nil {
		t.Fatalf("ExpandBag(4) 失败: %v", err)
	}
	if st.BagSize != 144 {
		t.Fatalf("ExpandBag(4) 后 BagSize=%d", st.BagSize)
	}
	if err := st.ExpandBag(5); err == nil {
		t.Fatal("ExpandBag(5) 应报错")
	}
	if err := st.ExpandBag(0); err == nil {
		t.Fatal("ExpandBag(0) 应报错")
	}
}

// TestAllocateSlotAutoExpands 满页后自动扩页，达到 144 后失败。
func TestAllocateSlotAutoExpands(t *testing.T) {
	st := newTestBagState()
	for i := 0; i < 36; i++ {
		st.Items[fmt.Sprintf("TT%05d", i)] = 1
	}
	st.NormalizeBag()
	if st.BagSize != 36 {
		t.Fatalf("BagSize=%d", st.BagSize)
	}
	slot, ok := st.allocateSlot(0)
	if !ok || slot != 37 {
		t.Fatalf("满页后分配=%d,%v want=37,true", slot, ok)
	}
	if st.BagSize != 72 {
		t.Fatalf("自动扩页后 BagSize=%d want=72", st.BagSize)
	}
}
