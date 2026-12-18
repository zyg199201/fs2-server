package fs2server

// state_gem_internal_test.go —— 旧档宝石堆叠拆分为独立实例。

import "testing"

func TestNormalizeSplitsGemStacks(t *testing.T) {
	st := &PlayerState{
		UID: 1,
		BagState: BagState{
			Items: map[string]uint32{
				"BS11010": 2,
				"BS01010": 5,
			},
			ItemInst: map[string]uint32{
				"BS11010": 7,
				"BS01010": 8,
			},
			NextItemID: 7,
		},
	}
	st.Normalize()

	if len(st.GemItems) != 2 {
		t.Fatalf("宝石实例=%v want 2 颗", st.GemItems)
	}
	for id, cType := range st.GemItems {
		if cType != "BS11010" || id <= 8 {
			t.Fatalf("宝石实例=%d/%s 非法", id, cType)
		}
	}
	if st.Items["BS11010"] != 0 {
		t.Fatalf("宝石不应留在 Items: %v", st.Items)
	}
	if _, ok := st.ItemInst["BS11010"]; ok {
		t.Fatal("宝石实例映射应删除")
	}
	if st.Items["BS01010"] != 5 || st.ItemInst["BS01010"] != 8 {
		t.Fatalf("矿石应保持堆叠: items=%v inst=%v", st.Items, st.ItemInst)
	}
	if st.NextItemID != 10 {
		t.Fatalf("NextItemID=%d want 10", st.NextItemID)
	}

	// 幂等：再次 Normalize 不应重复拆分或改 id。
	st.Normalize()
	if len(st.GemItems) != 2 || st.NextItemID != 10 {
		t.Fatalf("重复 Normalize 不幂等: gems=%v next=%d", st.GemItems, st.NextItemID)
	}
}
