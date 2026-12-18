package handlers

import (
	"testing"

	"fs2server"
)

// TestLegacyEquipGemTarget 旧装备必须能被宝石链路识别：
// ① 孔数按 EquipGemSlotCount（品质档 + 套装额外孔）算，与新版同源；
// ② gemTargetByID 能解析旧实例并写回 LegacyEquipInstances；
// ③ 1639 宝石信息查询对旧装备必须回包，不再让客户端弹「没有这件装备」。
func TestLegacyEquipGemTarget(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State

	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放旧装备失败：%v", ids)
	}
	id := ids[0]

	inst, _ := st.LegacyEquipInstanceByID(id)
	slot := fs2server.LegacyEquipHoleCount("PE44706")
	if slot <= 0 {
		t.Fatalf("旧装备 %s 孔数应 > 0", inst.Type)
	}
	if int32(len(inst.Holes)) != slot {
		t.Fatalf("旧装备孔位数 %d，期望 %d", len(inst.Holes), slot)
	}

	target, ok := gemTargetByID(st, int32(id))
	if !ok {
		t.Fatal("gemTargetByID 未识别旧装备")
	}
	if target.slotCount != slot || target.key != "PE44706" {
		t.Fatalf("target=%+v want key=PE44706 slot=%d", target, slot)
	}

	// 写孔位 → 必须落到 LegacyEquipInstances，不能污染 EquipInstances。
	target.holes[0] = "HS0001"
	target.commit(target.holes)
	after, _ := st.LegacyEquipInstanceByID(id)
	if after.Holes[0] != "HS0001" {
		t.Fatalf("孔位未写回旧实例：%+v", after.Holes)
	}
	if _, polluted := st.EquipInstances[id]; polluted {
		t.Fatal("旧装备孔位写进了新实例表")
	}

	// 1639 宝石信息查询：必须回 fnClientGem2Info。
	drainPIDs(a)
	handleEquipGemInfo(st, a, []interface{}{int32(id)}, cfg)
	infoPID := cfg.ByName(fnClientGem2Info).ID
	if pids := drainPIDs(a); !hasPID(pids, infoPID) {
		t.Fatalf("旧装备 %s(pid=%d) 未回包: %v", fnClientGem2Info, infoPID, pids)
	}
}

// TestLegacyGemInstanceResolve 旧宝石协议（1138/1149）只带 equip key，
// resolveGemEquipInstanceID 必须能解析到旧实例，否则镶嵌直接 equipNotOwned。
func TestLegacyGemInstanceResolve(t *testing.T) {
	st := &fs2server.PlayerState{UID: 93003, School: 4, Level: 76}
	st.Normalize()
	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok || len(ids) != 1 {
		t.Fatalf("发放旧装备失败")
	}

	got, ok := resolveGemEquipInstanceID(st, "PE44706")
	if !ok || got != ids[0] {
		t.Fatalf("背包解析 %d want %d (ok=%v)", got, ids[0], ok)
	}

	if _, _, reason := st.LegacyWieldEquip(ids[0], st.EquipCurrentGroup); reason != "" {
		t.Fatalf("穿戴失败：%s", reason)
	}
	worn, ok := resolveGemEquipInstanceID(st, "PE44706")
	if !ok || worn != ids[0] {
		t.Fatalf("穿戴解析 %d want %d (ok=%v)", worn, ids[0], ok)
	}
}

// TestLegacyEquipStrengthSilent 旧实例走新版强化入口时必须静默，
// 不能下发 equipNotOwned（那是「没有这件装备」红字的来源）。
func TestLegacyEquipStrengthSilent(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	ids, ok := st.LegacyGrantEquipInstance("PE44706", 1)
	if !ok {
		t.Fatal("发放旧装备失败")
	}
	drainPIDs(a)
	if _, _, ok := equipGrowthInstance(st, a, cfg, int32(ids[0])); ok {
		t.Fatal("旧装备不应命中新版强化入口")
	}
	if pids := drainPIDs(a); len(pids) != 0 {
		t.Fatalf("旧装备新版强化入口应静默，实际下发: %v", pids)
	}
}
