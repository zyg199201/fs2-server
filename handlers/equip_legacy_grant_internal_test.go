package handlers

import (
	"testing"

	"fs2server"
)

// countLegacyInstances 统计某 key 的旧装备实例数量。
func countLegacyInstances(st *fs2server.PlayerState, key string) int {
	n := 0
	for _, inst := range st.LegacyEquipInstances {
		if inst.Type == key {
			n++
		}
	}
	return n
}

// TestGrantItemLegacy 验证 GrantItem 对旧装备走实例分支（不进普通堆、发 365）。
func TestGrantItemLegacy(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State

	if err := GrantItem(a, cfg, "GE11101", 1); err != nil {
		t.Fatalf("发放失败: %v", err)
	}
	if got := countLegacyInstances(st, "GE11101"); got != 1 {
		t.Fatalf("实例数=%d want 1", got)
	}
	if st.Items["GE11101"] != 0 {
		t.Fatalf("旧装备不应进普通堆: %d", st.Items["GE11101"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 365) {
		t.Fatalf("发放缺 365: %v", pids)
	}

	// 一次发 3 件 → 3 个独立实例占 3 栏位。
	if err := GrantItem(a, cfg, "GE11101", 3); err != nil {
		t.Fatalf("批量发放失败: %v", err)
	}
	if got := countLegacyInstances(st, "GE11101"); got != 4 {
		t.Fatalf("累计实例数=%d want 4", got)
	}
	drainPIDs(a)

	// 旧装备实例不允许通过通用消耗删除。
	var legacyID uint32
	for id, inst := range st.LegacyEquipInstances {
		if inst.Type == "GE11101" {
			legacyID = id
			break
		}
	}
	if legacyID == 0 {
		t.Fatal("未找到旧装备实例")
	}
	if err := ConsumeInst(a, cfg, legacyID, 1); err == nil {
		t.Fatal("旧装备实例应拒绝通用消耗")
	}
	if _, ok := st.LegacyEquipInstanceByID(legacyID); !ok {
		t.Fatal("拒绝消耗后实例不应被删除")
	}
}

// TestLegacyWieldUnwieldHandlers 验证 633/632 走旧装备翻译路径并下发对应协议。
func TestLegacyWieldUnwieldHandlers(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	if err := GrantItem(a, cfg, "GE11101", 1); err != nil {
		t.Fatalf("发放失败: %v", err)
	}
	drainPIDs(a)

	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	wield := dispatch[cfg.ByName(fnServerEquipWield).ID]
	wield.Handle(a, []interface{}{[]string{"GE11101"}})
	pids := drainPIDs(a)
	if !hasPID(pids, 612) || !hasPID(pids, 367) || !hasPID(pids, 495) {
		t.Fatalf("穿戴回包缺 612/367/495: %v", pids)
	}
	worn := 0
	for _, set := range st.LegacyWornByGroup {
		for _, inst := range st.LegacyEquipInstances {
			if inst.Type == "GE11101" && set[inst.ID] {
				worn++
			}
		}
	}
	if worn != 1 {
		t.Fatalf("穿戴实例数=%d want 1", worn)
	}

	unwield := dispatch[cfg.ByName(fnServerEquipUnwield).ID]
	unwield.Handle(a, []interface{}{[]string{"GE11101"}})
	pids = drainPIDs(a)
	if !hasPID(pids, 611) || !hasPID(pids, 365) || !hasPID(pids, 495) {
		t.Fatalf("卸下回包缺 611/365/495: %v", pids)
	}
	if got := countLegacyInstances(st, "GE11101"); got != 1 {
		t.Fatalf("卸下后实例数=%d want 1", got)
	}
}
