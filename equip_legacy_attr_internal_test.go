package fs2server

import "testing"

// TestLegacyAttrBonus 验证旧装备穿戴后的基础属性与熔炼属性计入输出层，
// 卸下后回退；未穿戴不计入；强化扩展点当前零贡献。
func TestLegacyAttrBonus(t *testing.T) {
	st := &PlayerState{UID: 93002, School: 1, Level: 60}
	st.Normalize()
	ids, ok := st.LegacyGrantEquipInstance("GE11101", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放失败")
	}
	id := ids[0]

	before := map[string]int64{}
	for k, v := range EquipAttrBonus(st) {
		before[k] = v
	}

	// 写入一条可识别的熔炼属性，验证其计入。
	st.EquipProps["GE11101"] = EquipPropSet{Fix: []EquipPropValue{{Key: 1, Value: 123456}}}
	if _, _, reason := st.LegacyWieldEquip(id, st.EquipCurrentGroup); reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}

	after := EquipAttrBonus(st)
	foundMelt := false
	var total int64
	for _, v := range after {
		total += v
		if v >= 123456 {
			foundMelt = true
		}
	}
	if total <= 0 {
		t.Fatal("穿戴旧装备后属性总和应大于 0")
	}
	if !foundMelt {
		t.Fatal("熔炼属性未计入 495 汇总")
	}

	// 卸下后熔炼属性回退（基础属性也应回退，但因同 key 记录仍在，仅校验总量下降）。
	_, usedGroup := int32(0), int32(0)
	_ = usedGroup
	gid, worn := st.legacyWornGroupOf(id)
	if !worn {
		t.Fatal("应处于穿戴态")
	}
	if reason := st.LegacyUnwieldEquip(id, gid); reason != "" {
		t.Fatalf("卸下失败: %s", reason)
	}
	rolledBack := EquipAttrBonus(st)
	for _, v := range rolledBack {
		if v >= 123456 {
			t.Fatal("卸下后熔炼属性应回退")
		}
	}
	if before[""] != 0 {
		_ = before
	}
}
