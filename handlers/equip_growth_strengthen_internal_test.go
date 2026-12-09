package handlers

import (
	"testing"

	"fs2server"
)

// TestEquip2StrengthenNewEquipFullRange 回归：草莽枪（GEE1113，level_limit=10、
// 强化上限 15）在旧实现里从第 2 次强化起就把 info_strengthen_expend 缺行当成
// 「强化配置缺失」拒掉，玩家点强化必现提示。这里覆盖 1→15 全流程。
func TestEquip2StrengthenNewEquipFullRange(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	dispatch := map[int]Handler{}
	RegisterEquipGrowthHandlers(dispatch, cfg)

	inst, ok := fs2server.GrantEquipInstance(a.State, "GEE1113")
	if !ok {
		t.Fatal("发放 GEE1113 失败")
	}
	maxCount := fs2server.EquipStrengthenMax(10)
	if maxCount != 15 {
		t.Fatalf("GEE1113 强化上限=%d want 15", maxCount)
	}
	a.State.Items["ZH00029"] = uint32(maxCount)

	need := dispatch[cfg.ByName(fnServerEquip2Strengthen).ID]
	do := dispatch[cfg.ByName(fnServerEquip2DoStrengthen).ID]
	if need == nil || do == nil {
		t.Fatal("强化协议未注册")
	}

	for next := int32(1); next <= maxCount; next++ {
		// 1664：查询下一级需求，必须能算出相生石 ×1。
		need.Handle(a, []interface{}{int32(inst.ID)})
		pids := drainPIDs(a)
		if !hasPID(pids, 1645) {
			t.Fatalf("第 %d 级强化查询缺 1645: %v", next, pids)
		}

		// 1656：执行强化。
		do.Handle(a, []interface{}{int32(inst.ID)})
		pids = drainPIDs(a)
		if !hasPID(pids, 1644) {
			t.Fatalf("第 %d 级强化执行缺 1644（可能被拒）: %v", next, pids)
		}

		cur, _ := a.State.EquipInstanceByID(inst.ID)
		if cur.Strengthen != next {
			t.Fatalf("强化次数=%d want %d", cur.Strengthen, next)
		}
	}

	if got := a.State.Items["ZH00029"]; got != 0 {
		t.Fatalf("相生石剩余=%d want 0", got)
	}

	// 满级后再强化：提示达上限，不发 1644。
	do.Handle(a, []interface{}{int32(inst.ID)})
	pids := drainPIDs(a)
	if hasPID(pids, 1644) {
		t.Fatalf("满级仍返回强化结果: %v", pids)
	}
}
