package fs2server

import "testing"

// TestLegacyMigrationFromItems 验证存量迁移：Items 中旧装备堆拆实例、记录保留、幂等。
func TestLegacyMigrationFromItems(t *testing.T) {
	st := &PlayerState{UID: 91001, School: 1, Level: 60}
	st.Items = map[string]uint32{"GE11101": 2, "QC01201": 5}
	st.ItemInst = map[string]uint32{}
	st.EquipStrengthen = map[string]int32{"GE11101": 3}
	st.EquipProps = map[string]EquipPropSet{"GE11101": {Fix: []EquipPropValue{{Key: 1, Value: 10}}}}
	st.Normalize()

	cnt := 0
	for _, inst := range st.LegacyEquipInstances {
		if inst.Type != "GE11101" {
			continue
		}
		cnt++
		if inst.Bag <= 0 || inst.Pos <= 0 {
			t.Fatalf("迁移实例未占合法栏位: %+v", inst)
		}
	}
	if cnt != 2 {
		t.Fatalf("迁移实例数=%d want 2", cnt)
	}
	if st.Items["GE11101"] != 0 {
		t.Fatalf("迁移后旧装备不应残留普通堆: %d", st.Items["GE11101"])
	}
	if st.EquipStrengthen["GE11101"] != 3 {
		t.Fatalf("强化记录丢失: %d", st.EquipStrengthen["GE11101"])
	}
	if got := st.EquipProps["GE11101"].Fix[0].Value; got != 10 {
		t.Fatalf("熔炼记录丢失: %d", got)
	}
	if st.Items["QC01201"] != 5 {
		t.Fatalf("普通物品数量丢失: %d", st.Items["QC01201"])
	}

	// 幂等：再次 Normalize 不翻倍。
	st.Normalize()
	cnt2 := 0
	for _, inst := range st.LegacyEquipInstances {
		if inst.Type == "GE11101" {
			cnt2++
		}
	}
	if cnt2 != 2 {
		t.Fatalf("重复 Normalize 后实例数=%d want 2", cnt2)
	}
}

// TestLegacyOwnedForms 验证持有判定覆盖实例/残余堆两形态。
func TestLegacyOwnedForms(t *testing.T) {
	st := &PlayerState{UID: 1}
	st.Items = map[string]uint32{"GE11101": 1}
	if !st.LegacyEquipOwned("GE11101") {
		t.Fatal("残余堆形态应判定为持有")
	}
	if st.LegacyEquipOwned("PE14106") {
		t.Fatal("未持有的 key 不应判定为持有")
	}
	st2 := &PlayerState{UID: 2}
	st2.LegacyEquipInstances = map[uint32]LegacyEquipInst{5: {ID: 5, Type: "PE14106"}}
	if !st2.LegacyEquipOwned("PE14106") {
		t.Fatal("实例形态应判定为持有")
	}
}

// TestLegacyGrantWieldUnwield 验证发放→穿戴→卸下的单形态不变量。
func TestLegacyGrantWieldUnwield(t *testing.T) {
	st := &PlayerState{UID: 92001, School: 1, Level: 60}
	st.Normalize()

	ids, ok := st.LegacyGrantEquipInstance("GE11101", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放失败 ids=%v ok=%v", ids, ok)
	}
	id := ids[0]
	if inst, _ := st.LegacyEquipInstanceByID(id); inst.Bag <= 0 {
		t.Fatalf("发放后实例应在背包: %+v", inst)
	}

	_, usedGroup, reason := st.LegacyWieldEquip(id, st.EquipCurrentGroup)
	if reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}
	if inst, _ := st.LegacyEquipInstanceByID(id); inst.Bag != 0 || inst.Pos != 0 {
		t.Fatalf("穿戴后实例应离包: %+v", inst)
	}
	if !st.LegacyWornByGroup[usedGroup][id] {
		t.Fatal("穿戴组缺少实例记录")
	}
	if !st.LegacyEquipOwned("GE11101") {
		t.Fatal("穿戴形态应判定为持有")
	}

	if reason := st.LegacyUnwieldEquip(id, usedGroup); reason != "" {
		t.Fatalf("卸下失败: %s", reason)
	}
	if inst, _ := st.LegacyEquipInstanceByID(id); inst.Bag <= 0 {
		t.Fatalf("卸下后实例应回背包: %+v", inst)
	}
}
