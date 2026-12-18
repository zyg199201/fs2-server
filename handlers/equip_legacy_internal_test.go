package handlers

import (
	"testing"

	"fs2server"
)

func TestLegacyStrengthenAndMaterialHandlers(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	// 631 查询：返回 609。
	q := dispatch[cfg.ByName(fnServerEquipStrengthen).ID]
	q.Handle(a, []interface{}{[]string{"GE11101"}})
	if pids := drainPIDs(a); !hasPID(pids, 609) {
		t.Fatalf("强化查询缺 609: %v", pids)
	}

	// 630 强化：GE11101 基础成功率 100，消耗 3 个 QC01201 + 1 铜钱。
	st.Items["GE11101"] = 1
	st.Items["QC01201"] = 3
	st.Cash = 1
	h := dispatch[cfg.ByName(fnServerEquipStrenghten).ID]
	h.Handle(a, []interface{}{"GE11101", int32(0), int32(0)})
	if st.EquipStrengthen["GE11101"] != 1 {
		t.Fatalf("强化次数=%d want 1", st.EquipStrengthen["GE11101"])
	}
	if st.Items["QC01201"] != 0 {
		t.Fatalf("强化材料未扣完: %d", st.Items["QC01201"])
	}
	if st.Cash != 0 {
		t.Fatalf("铜钱未扣: %d", st.Cash)
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 609) || !hasPID(pids, 618) {
		t.Fatalf("强化回包缺 609/618: %v", pids)
	}

	// 638 降级：QC01203 x1 → QC01103 x10。
	st.Items["QC01203"] = 1
	dg := dispatch[cfg.ByName(fnServerMaterialDegrade).ID]
	dg.Handle(a, []interface{}{"QC01203", int32(1)})
	if st.Items["QC01103"] != 10 {
		t.Fatalf("降级产出=%d want 10", st.Items["QC01103"])
	}
	if st.Items["QC01203"] != 0 {
		t.Fatalf("降级材料未扣: %d", st.Items["QC01203"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 618) {
		t.Fatalf("降级回包缺 618: %v", pids)
	}

	// 639 升级：QC01103 x10 → QC02103 x1。
	up := dispatch[cfg.ByName(fnServerMaterialUpgrade).ID]
	up.Handle(a, []interface{}{"QC01103", int32(10), int32(2)})
	if st.Items["QC02103"] != 1 {
		t.Fatalf("升级产出=%d want 1", st.Items["QC02103"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 618) {
		t.Fatalf("升级回包缺 618: %v", pids)
	}
}

func TestLegacyBoxOpenAndSplit(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	st.School = 1
	st.Level = 60
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	box, ok := fs2server.LegacyBoxConfigByKey("DH00102")
	if !ok {
		t.Fatal("DH00102 宝盒配置缺失")
	}
	candidates := fs2server.LegacyBoxCandidates(st, box)
	if len(candidates) == 0 {
		t.Fatal("DH00102 在 60 级时没有候选装备")
	}

	const boxInst = int32(9002)
	st.Items["DH00102"] = 1
	st.ItemInst["DH00102"] = uint32(boxInst)
	st.Cash = 10000

	if !TryEquipBoxSelect(a, cfg, boxInst) {
		t.Fatal("TryEquipBoxSelect 未命中宝盒")
	}
	if pids := drainPIDs(a); !hasPID(pids, 608) {
		t.Fatalf("宝盒选择界面缺 608: %v", pids)
	}

	open := dispatch[cfg.ByName(fnServerEquipOpen).ID]
	open.Handle(a, []interface{}{candidates[0], boxInst, int32(0)})
	if count := countLegacyInstances(st, candidates[0]); count != 1 {
		t.Fatalf("开盒未发放实例 %s: count=%d", candidates[0], count)
	}
	if st.Items[candidates[0]] != 0 {
		t.Fatalf("开盒后旧装备不应进普通堆: %d", st.Items[candidates[0]])
	}
	// 宝盒是消耗品（iMaxAmount=1，一盒一件）：开出一件必须扣掉一个盒子。
	if used := st.Items["DH00102"]; used != 0 {
		t.Fatalf("开盒后宝盒应被消耗，剩余 %d", used)
	}
	if st.Cash != 5000 {
		t.Fatalf("开盒铜钱=%d want 5000", st.Cash)
	}

	// 盒子已消耗，再开同一件应被拒绝（不再发放第二件）。
	open.Handle(a, []interface{}{candidates[0], boxInst, int32(0)})
	if count := countLegacyInstances(st, candidates[0]); count != 1 {
		t.Fatalf("重复开启不应再发放: count=%d", count)
	}
	drainPIDs(a)

	// 2026-12-08 用户口径：拆解已停用，629 应拒绝且不消耗宝盒、不发材料。
	st.Items["DH00102"] = 1
	st.ItemInst["DH00102"] = uint32(boxInst)
	split := dispatch[cfg.ByName(fnServerEquipSplit).ID]
	split.Handle(a, []interface{}{boxInst})
	if st.Items["DH00102"] != 1 {
		t.Fatalf("拆解停用后宝盒不应被消耗: %d", st.Items["DH00102"])
	}
	if st.Items["QC02201"] != 0 {
		t.Fatalf("拆解停用后不应发材料 QC02201=%d", st.Items["QC02201"])
	}
	drainPIDs(a)
}

// TestLegacySetBoxOpenFallback 套装兑换宝盒（DT00104 珍稀套装武器）在该部位没有
// 套装武器时应回退到同品质非套装（PE*），并且 383→608→开盒 整条链路要能走通。
func TestLegacySetBoxOpenFallback(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	st.School = 1
	st.Level = 60
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	box, ok := fs2server.LegacyBoxConfigByKey("DT00104")
	if !ok {
		t.Fatal("DT00104 宝盒配置缺失")
	}
	candidates := fs2server.LegacyBoxCandidates(st, box)
	if len(candidates) == 0 {
		t.Fatal("DT00104 没有候选装备（套装缺武器应回退非套装）")
	}
	for _, key := range candidates {
		if len(key) < 2 || key[:2] != "PE" {
			t.Fatalf("DT00104 回退候选 %s 不是 PE*", key)
		}
	}

	const boxInst = int32(9014)
	st.Items["DT00104"] = 1
	st.ItemInst["DT00104"] = uint32(boxInst)
	st.Cash = 100000 // grow=3 珍稀套装开盒需要 20000 铜钱

	if !TryEquipBoxSelect(a, cfg, boxInst) {
		t.Fatal("TryEquipBoxSelect 未命中 DT 套装宝盒")
	}
	if pids := drainPIDs(a); !hasPID(pids, 608) {
		t.Fatalf("套装宝盒选择界面缺 608: %v", pids)
	}

	open := dispatch[cfg.ByName(fnServerEquipOpen).ID]
	open.Handle(a, []interface{}{candidates[0], boxInst, int32(0)})
	if count := countLegacyInstances(st, candidates[0]); count != 1 {
		t.Fatalf("套装宝盒开盒未发放实例 %s: count=%d", candidates[0], count)
	}
	if used := st.Items["DT00104"]; used != 0 {
		t.Fatalf("开盒后宝盒应被消耗，剩余 %d", used)
	}
}

func TestLegacyRefineHandlers(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	st := a.State
	dispatch := map[int]Handler{}
	RegisterLegacyEquipHandlers(dispatch, cfg)

	// PE14106 等级 64 → 境界 4，对应碎片 ZH00320 / ZH00505。
	const equipID = "PE14106"
	if _, ok := fs2server.LegacyEquipConfigByKey(equipID); !ok {
		t.Fatalf("%s 配置缺失", equipID)
	}
	st.Items[equipID] = 1
	st.Items["ZH00320"] = 1
	st.Items["ZH00029"] = 5

	req := dispatch[cfg.ByName(fnServerRequireEquipTempPr).ID]
	req.Handle(a, []interface{}{equipID})
	if pids := drainPIDs(a); !hasPID(pids, 610) {
		t.Fatalf("查询原始属性缺 610: %v", pids)
	}
	if set := st.EquipProps[equipID]; len(set.Fix) == 0 {
		t.Fatal("原始熔炼属性未生成")
	}

	rl := dispatch[cfg.ByName(fnServerEquipRonglian).ID]
	rl.Handle(a, []interface{}{equipID, int32(-1), int32(-1)})
	if _, ok := st.EquipTempProps[equipID]; !ok {
		t.Fatal("熔炼未生成临时属性")
	}
	if st.Items["ZH00320"] != 0 || st.Items["ZH00029"] != 0 {
		t.Fatalf("熔炼材料未扣完: frag=%d stone=%d", st.Items["ZH00320"], st.Items["ZH00029"])
	}
	if pids := drainPIDs(a); !hasPID(pids, 610) || !hasPID(pids, 618) {
		t.Fatalf("熔炼回包缺 610/618: %v", pids)
	}

	rep := dispatch[cfg.ByName(fnServerReplaceEquipProp).ID]
	rep.Handle(a, []interface{}{equipID})
	if _, ok := st.EquipTempProps[equipID]; ok {
		t.Fatal("替换后临时属性未清理")
	}
	if set := st.EquipProps[equipID]; len(set.Fix) == 0 {
		t.Fatal("替换后永久属性为空")
	}
	if pids := drainPIDs(a); !hasPID(pids, 607) {
		t.Fatalf("替换回包缺 607: %v", pids)
	}
}
