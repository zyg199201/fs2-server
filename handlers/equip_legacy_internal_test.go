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
	if st.Items[candidates[0]] != 1 {
		t.Fatalf("开盒未发放 %s: %d", candidates[0], st.Items[candidates[0]])
	}
	if !st.EquipBoxOpened[uint32(boxInst)][candidates[0]] {
		t.Fatal("开盒记录未写入")
	}
	if st.Cash != 5000 {
		t.Fatalf("开盒铜钱=%d want 5000", st.Cash)
	}

	// 同一件装备重复开启应被拒绝。
	open.Handle(a, []interface{}{candidates[0], boxInst, int32(0)})
	if st.Items[candidates[0]] != 1 {
		t.Fatalf("重复开启不应再发放: %d", st.Items[candidates[0]])
	}
	drainPIDs(a)

	// 2026-12-08 用户口径：拆解已停用，629 应拒绝且不消耗宝盒、不发材料。
	split := dispatch[cfg.ByName(fnServerEquipSplit).ID]
	split.Handle(a, []interface{}{boxInst})
	if st.Items["DH00102"] != 1 {
		t.Fatalf("拆解停用后宝盒不应被消耗: %d", st.Items["DH00102"])
	}
	if st.Items["QC02201"] != 0 {
		t.Fatalf("拆解停用后不应发材料 QC02201=%d", st.Items["QC02201"])
	}
	if _, ok := st.EquipBoxOpened[uint32(boxInst)]; !ok {
		t.Fatal("拆解停用后开盒记录不应被清理")
	}
	drainPIDs(a)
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
