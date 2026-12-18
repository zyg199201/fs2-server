package handlers

// lookup_item_type_internal_test.go —— 383 实例 id 反查的覆盖度断言。
//
// 2026-12-08 用户实测（ID 100008）：两个装备宝盒只有一格能右键，另一格点了
// 没反应，开了别格之后才开得动。根因是 lookupItemType 走 st.ItemInst 反查——
// 它是 cType→单个 InstID 的兼容映射（recomputeItemTotals 只记 slot 最小的堆），
// 同 cType 占多格时其余格的实例 id 反查失败 → OnItemUse 静默 return。
// 修复后必须走 bagCurrentRef 全量反查（普通堆/宝石/装备实例三层）。

import (
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// lookupFixture 造一只带 rpc.cfg 的 actor；args 为可选预置（比如 Items 直写）。
func lookupFixture(t *testing.T) (*proto.RpcConfig, *fs2server.PlayerState, *fs2server.PlayerActor) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID: 1, Name: "t", School: 2,
		BagState: fs2server.BagState{Items: map[string]uint32{}, ItemInst: map[string]uint32{}},
	}
	a := &fs2server.PlayerActor{
		UID: st.UID, State: st,
		In:  make(chan fs2server.Msg, 8),
		Out: make(chan []byte, 64),
	}
	return cfg, st, a
}

// 断言 1：同 cType 两个堆（各自 InstID），两个 id 都必须能反查到 cType。
// 旧实现只认 ItemInst 里 slot 最小的那个，另一格右键静默失败。
func TestLookupItemTypeMultiStacks(t *testing.T) {
	_, st, _ := lookupFixture(t)
	st.BagStacks = []fs2server.BagStack{
		{InstID: 40, CType: "ZH00136", Amount: 1, Slot: 1},
		{InstID: 41, CType: "ZH00136", Amount: 1, Slot: 2},
		{InstID: 42, CType: "ZH00029", Amount: 22, Slot: 3},
	}
	st.SyncItemTotals() // ItemInst["ZH00136"]=40（slot 最小）、["ZH00029"]=42

	if got := lookupItemType(st, 40); got != "ZH00136" {
		t.Errorf("inst=40 应反查 ZH00136，实得 %q", got)
	}
	if got := lookupItemType(st, 42); got != "ZH00029" {
		t.Errorf("inst=42 应反查 ZH00029，实得 %q", got)
	}
	if got := lookupItemType(st, 41); got != "ZH00136" {
		// 这条就是用户报的「另一格点不动」：旧实现在这里返回 ""。
		t.Errorf("第二格 inst=41 应反查 ZH00136，实得 %q —— 多堆物品每格都必须可反查", got)
	}
	// 不存在的 id 仍返回 ""（不能乱命中）
	if got := lookupItemType(st, 99); got != "" {
		t.Errorf("inst=99 应反查失败，实得 %q", got)
	}
}

// 断言 2：宝石、背包中的新装备实例也能反查；穿戴中的装备（Bag=0）不算背包物品。
func TestLookupItemTypeCoversGemAndEquip(t *testing.T) {
	_, st, _ := lookupFixture(t)
	st.GemItems = map[uint32]string{50: "GM01001"}
	st.GemSlots = map[uint32]int32{50: 5}
	st.EquipInstances = map[uint32]fs2server.EquipInst{
		60: {ID: 60, Type: "GED1102", Bag: 1, Pos: 9}, // 背包中
		61: {ID: 61, Type: "GED1103", Bag: 0, Pos: 0}, // 穿戴中
	}
	if got := lookupItemType(st, 50); got != "GM01001" {
		t.Errorf("宝石 inst=50 应反查，实得 %q", got)
	}
	if got := lookupItemType(st, 60); got != "GED1102" {
		t.Errorf("背包装备 inst=60 应反查，实得 %q", got)
	}
	if got := lookupItemType(st, 61); got != "" {
		t.Errorf("穿戴中装备 inst=61 不应按背包物品反查（383 走 TryWieldEquip 卸下），实得 %q", got)
	}
}

// 断言 3：端到端 —— 两堆 ZH00136，右键**第二堆**的格子（inst=41）必须真的开盒。
// 旧实现在这里静默 return：不扣盒、不发装备、无提示（用户报的原始现象）。
func TestOnItemUseOpensSecondStackBox(t *testing.T) {
	cfg, st, a := lookupFixture(t)
	st.BagStacks = []fs2server.BagStack{
		{InstID: 40, CType: "ZH00136", Amount: 1, Slot: 1},
		{InstID: 41, CType: "ZH00136", Amount: 1, Slot: 2},
	}
	st.SyncItemTotals()

	flow := &ShajieFlow{Cfg: cfg}
	flow.OnItemUse(a, 41) // 第二堆 —— 旧实现静默

	// 盒子被扣：ZH00136 总数 2 → 1（SyncItemTotals 由 consumeOneItem 触发）。
	if st.Items["ZH00136"] != 1 {
		t.Fatalf("右键第二堆应扣一个 ZH00136，现存 %d（旧实现会静默不动）", st.Items["ZH00136"])
	}
	// 装备实例 +1，且其 id 与普通堆 InstID 不撞号（共享计数器语义）。
	if len(st.EquipInstances) != 1 {
		t.Fatalf("开盒应产出 1 件新装备实例，实得 %d", len(st.EquipInstances))
	}
	for id := range st.EquipInstances {
		for _, stack := range st.BagStacks {
			if id == stack.InstID {
				t.Fatalf("装备实例 id=%d 与普通堆 InstID 撞号（客户端 item_mgr 以 id 为全局键）", id)
			}
		}
	}
	// 剩下那格（inst=40）仍可反查 —— 玩家还能继续开。
	if got := lookupItemType(st, 40); got != "ZH00136" {
		t.Errorf("开完第二堆后第一格 inst=40 仍应可反查，实得 %q", got)
	}
}
