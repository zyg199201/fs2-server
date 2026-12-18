package handlers

import (
	"testing"

	"fs2server"
)

// TestLegacyEquipInfoAndLastReply 旧装备必须能回 1633/1635：
// 不回 1633 客户端就认定「没有这件装备」，不回 1635 tips 耐久恒显示 0/120。
func TestLegacyEquipInfoAndLastReply(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State

	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放旧装备失败：%v", ids)
	}
	id := int32(ids[0])

	if inst, ok := st.LegacyEquipInstanceByID(uint32(id)); !ok || inst.Last != fs2server.LegacyEquipDurabilityMax() {
		t.Fatalf("旧装备耐久应为 %d，实际 %+v", fs2server.LegacyEquipDurabilityMax(), inst)
	}
	st.EquipStrengthen["PE44706"] = 3

	drainPIDs(a)
	sendEquip2Last(a, cfg, st, []int32{id})
	lastPID := cfg.ByName(fnClientEquip2Last).ID
	if pids := drainPIDs(a); !hasPID(pids, lastPID) {
		t.Fatalf("旧装备 %s(pid=%d) 未回包: %v", fnClientEquip2Last, lastPID, pids)
	}

	sendEquip2Info(a, cfg, st, []int32{id})
	infoPID := cfg.ByName(fnClientEquip2Info).ID
	if pids := drainPIDs(a); !hasPID(pids, infoPID) {
		t.Fatalf("旧装备 %s(pid=%d) 未回包: %v", fnClientEquip2Info, infoPID, pids)
	}
}

// TestEquip2LegacyMapFields 1652 条目要带 last/strengthen，客户端 tips 直接用。
func TestEquip2LegacyMapFields(t *testing.T) {
	st := &fs2server.PlayerState{UID: 93002, School: 1, Level: 60}
	st.Normalize()
	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放旧装备失败")
	}
	inst, _ := st.LegacyEquipInstanceByID(ids[0])
	st.EquipStrengthen["PE44706"] = 2

	m := equip2LegacyMap(st, inst)
	if m["last"] != fs2server.LegacyEquipDurabilityMax() {
		t.Fatalf("last=%v want %d", m["last"], fs2server.LegacyEquipDurabilityMax())
	}
	if m["strengthen"] != int32(2) {
		t.Fatalf("strengthen=%v want 2", m["strengthen"])
	}
}
