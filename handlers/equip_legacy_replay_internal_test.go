package handlers

import (
	"testing"

	"fs2server"
)

// TestReplayLegacyEquipsAndWorn 验证登录回放：背包旧装备 N 件 → N 条 365，
// 已穿戴汇总一次 612；重复回放不翻倍。
func TestReplayLegacyEquipsAndWorn(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	if err := GrantItem(a, cfg, "GE11101", 2); err != nil {
		t.Fatalf("发放失败: %v", err)
	}
	// 穿戴其中一件。
	var wearID uint32
	for _, id := range st.LegacyBagInstances() {
		wearID = id
		break
	}
	if _, _, reason := st.LegacyWieldEquip(wearID, st.EquipCurrentGroup); reason != "" {
		t.Fatalf("穿戴失败: %s", reason)
	}
	drainPIDs(a)

	ReplayLegacyEquips(a, cfg)
	ReplayLegacyWorn(a, cfg)
	pids := drainPIDs(a)
	c365 := 0
	for _, p := range pids {
		if p == 365 {
			c365++
		}
	}
	if c365 != 1 {
		t.Fatalf("背包回放 365 数=%d want 1", c365)
	}
	if !hasPID(pids, 612) {
		t.Fatalf("已穿戴回放缺 612: %v", pids)
	}

	// 重复回放不翻倍。
	ReplayLegacyEquips(a, cfg)
	ReplayLegacyWorn(a, cfg)
	pids = drainPIDs(a)
	c365 = 0
	for _, p := range pids {
		if p == 365 {
			c365++
		}
	}
	if c365 != 1 {
		t.Fatalf("重复回放 365 数=%d want 1", c365)
	}
}

// TestEquipOpenBagFullNoStateChange 验证背包满时 626 拒绝且不改任何状态。
func TestEquipOpenBagFullNoStateChange(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	st.School = 1
	st.Level = 60
	// 填满 144 格（Items 与 BagStacks 同量，避免 NormalizeBag reconcile 删除）。
	st.Items["QC09999"] = 144
	for i := 0; i < 144; i++ {
		st.BagStacks = append(st.BagStacks, fs2server.BagStack{CType: "QC09999", Amount: 1})
	}
	st.NormalizeBag()
	if st.HasFreeSlots(1) {
		t.Fatal("预期背包已满")
	}

	box, ok := fs2server.LegacyBoxConfigByKey("DH00102")
	if !ok {
		t.Fatal("DH00102 配置缺失")
	}
	cands := fs2server.LegacyBoxCandidates(st, box)
	if len(cands) == 0 {
		t.Fatal("无候选装备")
	}
	const boxInst = int32(9002)
	st.Items["DH00102"] = 1
	st.ItemInst["DH00102"] = uint32(boxInst)
	st.Cash = 10000

	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)
	open := dispatch[cfg.ByName(fnServerEquipOpen).ID]
	open.Handle(a, []interface{}{cands[0], boxInst, int32(0)})

	if st.Cash != 10000 {
		t.Fatalf("背包满开盒不应扣费: %d", st.Cash)
	}
	if _, ok := st.EquipBoxOpened[uint32(boxInst)]; ok {
		t.Fatal("背包满不应写已开记录")
	}
	if count := countLegacyInstances(st, cands[0]); count != 0 {
		t.Fatalf("背包满不应发放实例: %d", count)
	}
}
