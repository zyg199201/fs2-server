package fs2server

import "testing"

// TestGmBagAddRoutesGemToInstance 宝石不能入普通堆：GM add 应生成独立实例并带随机属性。
func TestGmBagAddRoutesGemToInstance(t *testing.T) {
	st := &PlayerState{
		UID: 1,
		BagState: BagState{
			Items:    map[string]uint32{},
			ItemInst: map[string]uint32{},
		},
	}
	st.NormalizeBag()
	if err := gmBagAdd(st, "BS17070", 2); err != nil {
		t.Fatalf("add 失败: %v", err)
	}
	if len(st.BagStacks) != 0 {
		t.Fatalf("宝石不应入普通堆，实得 %d 堆", len(st.BagStacks))
	}
	if len(st.GemItems) != 2 {
		t.Fatalf("应生成 2 颗宝石实例，实得 %d", len(st.GemItems))
	}
	for id, cType := range st.GemItems {
		if cType != "BS17070" {
			t.Fatalf("实例 cType=%s", cType)
		}
		if st.GemSlots[id] <= 0 {
			t.Fatalf("实例 %d 未分配栏位", id)
		}
		if attr := st.GemAttrs[id]; attr.AttrID == "" {
			t.Fatalf("实例 %d 未随机属性", id)
		}
	}
}

// TestNormalizeBagMigratesGemStack 旧数据把宝石写成普通堆时，归一应迁回独立实例。
func TestNormalizeBagMigratesGemStack(t *testing.T) {
	st := &PlayerState{
		UID: 2,
		BagState: BagState{
			Items:     map[string]uint32{},
			ItemInst:  map[string]uint32{},
			BagStacks: []BagStack{{InstID: 10, CType: "BS17070", Amount: 1, Slot: 1}},
		},
	}
	st.NormalizeBag()
	if len(st.BagStacks) != 0 {
		t.Fatalf("宝石堆应被迁移，仍剩 %d 堆", len(st.BagStacks))
	}
	if len(st.GemItems) != 1 {
		t.Fatalf("应迁出 1 颗宝石实例，实得 %d", len(st.GemItems))
	}
	for id, cType := range st.GemItems {
		if cType != "BS17070" {
			t.Fatalf("实例 cType=%s", cType)
		}
		if st.GemSlots[id] <= 0 {
			t.Fatalf("实例 %d 未分配栏位", id)
		}
		if attr := st.GemAttrs[id]; attr.AttrID == "" {
			t.Fatalf("实例 %d 未补属性", id)
		}
	}
}
