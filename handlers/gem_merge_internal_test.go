package handlers

// gem_merge_internal_test.go —— 宝石合成与镶嵌实例流转。

import (
	"bytes"
	proto "fs2server/internal/protocol"
	"testing"

	"fs2server"
)

func newGemFixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:    94001,
		School: 1,
		Level:  60,
		Cash:   10000,
		BagState: fs2server.BagState{
			GemItems: map[uint32]string{},
			Items:    map[string]uint32{},
			ItemInst: map[string]uint32{},
		},
	}
	st.Normalize()
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 128),
	}
	return a, cfg
}

func TestGemMergeTypeHelpers(t *testing.T) {
	rules := fs2server.EquipGrowthRulesTable()
	if rules == nil {
		t.Fatal("成长规则表未加载")
	}
	m := rules.Gem.Merge
	if got := gemUpgradeType("BS11010", 1); got != "BS11020" {
		t.Fatalf("升级 cType=%s want BS11020", got)
	}
	if got := gemFromOreType("BS01030"); got != "BS11030" {
		t.Fatalf("矿石换宝石 cType=%s want BS11030", got)
	}
	if got := gemMergeNeed(m, 6); got != m.CountAtLevel6 {
		t.Fatalf("6 级需要 %d 颗 want %d", got, m.CountAtLevel6)
	}
	if got := gemMergeNeed(m, 3); got != m.Count {
		t.Fatalf("3 级需要 %d 颗 want %d", got, m.Count)
	}
	if cash, ok := gemMergeCash(m, 1); !ok || cash != m.CashByLevel[0] {
		t.Fatalf("1 级费用=%d/%v", cash, ok)
	}
	if _, ok := gemMergeCash(m, m.MaxLevel); ok {
		t.Fatal("最高等级不应有升级费用")
	}
}

func TestGemMergeSingle(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.Cash = 1000
	a.State.GemItems = map[uint32]string{1: "BS11010", 2: "BS11010", 3: "BS11010"}
	a.State.NextItemID = 10

	if !handleGemMerge(a.State, a, []interface{}{int32(1), int32(2), int32(3), int32(0)}, cfg) {
		t.Fatal("3 颗同级宝石应合成成功")
	}
	if len(a.State.GemItems) != 1 {
		t.Fatalf("合成后宝石实例=%v want 1 颗", a.State.GemItems)
	}
	var gotType string
	var gotID uint32
	for id, cType := range a.State.GemItems {
		gotID, gotType = id, cType
	}
	if gotType != "BS11020" || gotID != 11 {
		t.Fatalf("产物=%d/%s want 11/BS11020", gotID, gotType)
	}
	wantCash := int64(1000) - fs2server.EquipGrowthRulesTable().Gem.Merge.CashByLevel[0]
	if int64(a.State.Cash) != wantCash {
		t.Fatalf("铜钱=%d want %d", a.State.Cash, wantCash)
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 365) || !hasPID(pids, 367) {
		t.Fatalf("合成回包缺 365/367: %v", pids)
	}
}

func TestGemMergeLevel6NeedsTwo(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.Cash = 1000
	a.State.GemItems = map[uint32]string{1: "BS11060", 2: "BS11060"}
	a.State.NextItemID = 10

	if !handleGemMerge(a.State, a, []interface{}{int32(1), int32(2), int32(0), int32(0)}, cfg) {
		t.Fatal("6 级 2 颗应合成 7 级宝石")
	}
	for _, cType := range a.State.GemItems {
		if cType != "BS11070" {
			t.Fatalf("产物=%s want BS11070", cType)
		}
	}
	if len(a.State.GemItems) != 1 {
		t.Fatalf("7 级产物数量=%d want 1", len(a.State.GemItems))
	}
}

func TestGemMergeMaxLevelRejected(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.GemItems = map[uint32]string{1: "BS11070", 2: "BS11070", 3: "BS11070"}
	before := len(a.State.GemItems)
	if handleGemMerge(a.State, a, []interface{}{int32(1), int32(2), int32(3), int32(0)}, cfg) {
		t.Fatal("7 级宝石不应继续合成")
	}
	if len(a.State.GemItems) != before {
		t.Fatalf("失败不应扣宝石: %v", a.State.GemItems)
	}
}

func TestGemMergeAllFromOre(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.Cash = 1000
	a.State.Items["BS01010"] = 9
	a.State.ItemInst["BS01010"] = 100
	a.State.NextItemID = 100

	if !handleGemMergeAll(a.State, a, []interface{}{int32(100), int32(3)}, cfg) {
		t.Fatal("9 颗矿石应批量合成 3 颗宝石")
	}
	if a.State.Items["BS01010"] != 0 {
		t.Fatalf("矿石应扣光，剩 %d", a.State.Items["BS01010"])
	}
	if _, ok := a.State.ItemInst["BS01010"]; ok {
		t.Fatal("矿石实例映射应删除")
	}
	if len(a.State.GemItems) != 3 {
		t.Fatalf("产物数量=%d want 3", len(a.State.GemItems))
	}
	for _, cType := range a.State.GemItems {
		if cType != "BS11010" {
			t.Fatalf("产物=%s want BS11010", cType)
		}
	}
	wantCash := int64(1000) - 3*fs2server.EquipGrowthRulesTable().Gem.Merge.CashByLevel[0]
	if int64(a.State.Cash) != wantCash {
		t.Fatalf("铜钱=%d want %d", a.State.Cash, wantCash)
	}
}

func TestGemMergeAllNotEnough(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.Items["BS01010"] = 8
	a.State.ItemInst["BS01010"] = 100
	if handleGemMergeAll(a.State, a, []interface{}{int32(100), int32(3)}, cfg) {
		t.Fatal("矿石不足不应合成")
	}
	if a.State.Items["BS01010"] != 8 || len(a.State.GemItems) != 0 {
		t.Fatalf("失败不应扣物: items=%v gems=%v", a.State.Items, a.State.GemItems)
	}
}

func TestGemEmbodyConsumesInstance(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 1000
	inst, ok := fs2server.GrantEquipInstance(a.State, "BEE2402")
	if !ok {
		t.Fatal("发放装备失败")
	}
	a.State.GemItems = map[uint32]string{5001: "BS17010"}
	a.State.NextItemID = 6000

	if !handleEquipGemEmbody(a.State, a, []interface{}{int32(inst.ID), int32(5001), int32(1)}, cfg) {
		t.Fatal("按实例 id 镶嵌应成功")
	}
	if _, ok := a.State.GemItems[5001]; ok {
		t.Fatal("镶嵌后宝石实例应删除")
	}
	worn, _ := a.State.EquipInstanceByID(inst.ID)
	if len(worn.Holes) < 1 || worn.Holes[0] != "BS17010" {
		t.Fatalf("孔位=%v want [BS17010]", worn.Holes)
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 367) {
		t.Fatalf("镶嵌应发 367: %v", pids)
	}
	if a.State.Cash != 990 {
		t.Fatalf("镶嵌后铜钱=%d want 990", a.State.Cash)
	}
}

func TestLegacyGemEmbodyTakedownByKey(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 1000
	inst, ok := fs2server.GrantEquipInstance(a.State, "BEE2402")
	if !ok {
		t.Fatal("发放装备失败")
	}
	a.State.GemItems = map[uint32]string{5001: "BS17010"}
	dispatch := map[int]Handler{}
	RegisterEquipGrowthHandlers(dispatch, cfg)

	// 1138 用 equip key 镶嵌。
	h := dispatch[cfg.ByName(fnServerGemEmbody).ID]
	if h == nil {
		t.Fatal("1138 未注册")
	}
	h.Handle(a, []interface{}{"BEE2402", int32(5001), int32(1)})
	if _, ok := a.State.GemItems[5001]; ok {
		t.Fatal("1138 后宝石实例应被消耗")
	}
	worn, _ := a.State.EquipInstanceByID(inst.ID)
	if len(worn.Holes) < 1 || worn.Holes[0] != "BS17010" {
		t.Fatalf("1138 孔位=%v want [BS17010]", worn.Holes)
	}
	holeStat := cfg.ByName(fnClientGem2HoleStat).ID
	if pids := drainPIDs(a); !hasPID(pids, holeStat) {
		t.Fatalf("1138 回包缺 %d: %v", holeStat, pids)
	}

	// 1149 用 equip key 摘除，宝石回背包。
	h = dispatch[cfg.ByName(fnServerGemTakedown).ID]
	if h == nil {
		t.Fatal("1149 未注册")
	}
	before := len(a.State.GemItems)
	h.Handle(a, []interface{}{"BEE2402", int32(1)})
	if len(a.State.GemItems) != before+1 {
		t.Fatalf("1149 后退回宝石=%d want %d", len(a.State.GemItems), before+1)
	}
	worn, _ = a.State.EquipInstanceByID(inst.ID)
	if len(worn.Holes) > 0 && worn.Holes[0] != "" {
		t.Fatalf("1149 孔位应清空: %v", worn.Holes)
	}
}

func TestGemTakedownGrantsInstance(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 1000
	inst, ok := fs2server.GrantEquipInstance(a.State, "BEE2402")
	if !ok {
		t.Fatal("发放装备失败")
	}
	inst.Holes = []string{"BS17010"}
	a.State.EquipInstances[inst.ID] = *inst
	before := len(a.State.GemItems)

	if !handleEquipGemTakedown(a.State, a, []interface{}{int32(inst.ID), int32(1)}, cfg) {
		t.Fatal("摘除应成功")
	}
	if len(a.State.GemItems) != before+1 {
		t.Fatalf("摘除后宝石实例=%v want +1", a.State.GemItems)
	}
	var gotType string
	for _, cType := range a.State.GemItems {
		gotType = cType
	}
	if gotType != "BS17010" {
		t.Fatalf("退回宝石=%s want BS17010", gotType)
	}
	worn, _ := a.State.EquipInstanceByID(inst.ID)
	if len(worn.Holes) > 0 && worn.Holes[0] != "" {
		t.Fatalf("孔位应清空: %v", worn.Holes)
	}
	if pids := drainPIDs(a); !hasPID(pids, 365) {
		t.Fatalf("摘除应发 365: %v", pids)
	}
}

func TestGemMergeLockInheritsAttr(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.Cash = 1000
	a.State.GemItems = map[uint32]string{1: "BS11010", 2: "BS11010", 3: "BS11010"}
	a.State.GemAttrs = map[uint32]fs2server.GemAttr{
		1: {AttrID: "attack", Quality: 100},
		2: {AttrID: "qiangfa", Quality: 100},
		3: {AttrID: "attack", Quality: 100},
	}
	if !handleGemMerge(a.State, a, []interface{}{int32(1), int32(2), int32(3), int32(2)}, cfg) {
		t.Fatal("锁定合成应成功")
	}
	if len(a.State.GemItems) != 1 {
		t.Fatalf("产物数量=%d want 1", len(a.State.GemItems))
	}
	for id, cType := range a.State.GemItems {
		if cType != "BS11020" {
			t.Fatalf("产物=%s want BS11020", cType)
		}
		if got := a.State.GemAttrs[id]; got.AttrID != "qiangfa" {
			t.Fatalf("锁定继承属性=%+v want qiangfa", got)
		}
	}
}

func TestGemDisassemble1137(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.GemItems = map[uint32]string{1: "BS12021"}
	a.State.GemAttrs = map[uint32]fs2server.GemAttr{1: {AttrID: "wubaoji", Quality: 100}}
	a.State.GemSlots = map[uint32]int32{1: 1}
	dispatch := map[int]Handler{}
	RegisterGemMergeHandlers(dispatch, cfg)
	h := dispatch[cfg.ByName("rpc_server_gem_disassemble").ID]
	if h == nil {
		t.Fatal("1137 未注册")
	}
	h.Handle(a, []interface{}{int32(1)})
	if len(a.State.GemItems) != 0 || len(a.State.GemAttrs) != 0 {
		t.Fatalf("拆解后宝石未清空: %v %v", a.State.GemItems, a.State.GemAttrs)
	}
	if got := a.State.Items["ZH00118"]; got != 2 {
		t.Fatalf("拆解符文=%d want 2", got)
	}
}

func TestBagTipsGemShowsAttr(t *testing.T) {
	a, cfg := newGemFixture(t)
	a.State.GemItems = map[uint32]string{5: "BS11010"}
	a.State.GemAttrs = map[uint32]fs2server.GemAttr{5: {AttrID: "attack", Quality: 100}}
	a.State.GemSlots = map[uint32]int32{5: 1}
	h := bagHandler{cfg: cfg, action: bagActTips}
	h.Handle(a, []interface{}{int32(5)})
	raw := <-a.Out
	if !bytes.Contains(raw, []byte("攻击 +20")) {
		t.Fatalf("382 应返回宝石属性文本，实际帧=%q", string(raw))
	}
}

func TestGemEmbedRejectsLevelAndColor(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 100000
	inst, ok := fs2server.GrantEquipInstance(a.State, "BEE2402")
	if !ok {
		t.Fatal("发放装备失败")
	}
	a.State.GemItems = map[uint32]string{1: "BS11071", 2: "BS11010"}
	// 七级宝石要求装备 100 级，BEE2402 为 30 级。
	if handleEquipGemEmbody(a.State, a, []interface{}{int32(inst.ID), int32(1), int32(1)}, cfg) {
		t.Fatal("装备等级不足不应镶嵌成功")
	}
	// 部位 2 孔 1 为黄色，红宝石不匹配。
	if handleEquipGemEmbody(a.State, a, []interface{}{int32(inst.ID), int32(2), int32(1)}, cfg) {
		t.Fatal("孔色不符不应镶嵌成功")
	}
	if len(a.State.GemItems) != 2 {
		t.Fatalf("失败不应消耗宝石: %v", a.State.GemItems)
	}
}
