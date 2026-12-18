package fs2server

// bag_state.go —— 背包栏位模型的迁移与维护。
//
// 权威数据分三处存放，统一用 1..BagSize 的全局栏位编号（第 1 页 1..36、
// 第 2 页 37..72，依此类推）：
//   - 普通可叠加物品：BagStacks（同一 cType 允许多堆）
//   - 宝石：GemItems（实例 id → cType）+ GemSlots（实例 id → 栏位）
//   - 新版装备：EquipInstances[].Bag/Pos（页, 格）
//
// SlotIndex 是运行期索引，登录/发放/移动后重建，不落盘。
// 老档只有 Items/ItemInst/GemItems/装备 Bag/Pos，NormalizeBag 负责迁移成上述结构；
// 迁移只补栏位，不删除、不合并玩家数据，超过 144 格时交给登录链路拒绝并产出 GM 清单。

import (
	"fmt"
	itembag "fs2server/internal/bag"
	equipcfg "fs2server/internal/equip"
	"sort"
)

const (
	defaultBagPageSize     = int32(36)
	defaultBagInitialPages = int32(1)
	defaultBagMaxPages     = int32(4)
)

func bagPageSize() int32 {
	if rules := itembag.BagRule(); rules != nil && rules.PageSize > 0 {
		return rules.PageSize
	}
	return defaultBagPageSize
}

func bagInitialPages() int32 {
	if rules := itembag.BagRule(); rules != nil && rules.InitialPages > 0 {
		return rules.InitialPages
	}
	return defaultBagInitialPages
}

func bagMaxPages() int32 {
	if rules := itembag.BagRule(); rules != nil && rules.MaxPages > 0 {
		return rules.MaxPages
	}
	return defaultBagMaxPages
}

func bagMaxSlots() int32 { return bagMaxPages() * bagPageSize() }

// slotToPagePos 把全局栏位换算成 (页, 格)；非法栏位返回 (0, 0)。
func (st *PlayerState) slotToPagePos(slot int32) (int32, int32) {
	pageSize := bagPageSize()
	if slot < 1 || slot > bagMaxSlots() {
		return 0, 0
	}
	idx := slot - 1
	return idx/pageSize + 1, idx%pageSize + 1
}

// BagPagePos 把全局栏位换算成 (页, 格)，供 handlers 打包 365 的 posinfo。
func (st *PlayerState) BagPagePos(slot int32) (int32, int32) {
	return st.slotToPagePos(slot)
}

// BagSlotOfPos 把 (页, 格) 换算成全局栏位，供 handlers 清理索引。
func (st *PlayerState) BagSlotOfPos(bag, pos int32) int32 {
	return st.pagePosToSlot(bag, pos)
}

// pagePosToSlot 把 (页, 格) 换算成全局栏位；非法坐标返回 0。
func (st *PlayerState) pagePosToSlot(bag, pos int32) int32 {
	pageSize := bagPageSize()
	if bag < 1 || bag > bagMaxPages() || pos < 1 || pos > pageSize {
		return 0
	}
	return (bag-1)*pageSize + pos
}

// NormalizeBag 是背包栏位迁移与校正入口，由 PlayerState.Normalize 在装备迁移
// 之后调用，必须幂等（登录链路会调用两次 Normalize）。
func (st *PlayerState) NormalizeBag() {
	if st == nil {
		return
	}
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	if st.GemItems == nil {
		st.GemItems = map[uint32]string{}
	}
	if st.EquipInstances == nil {
		st.EquipInstances = map[uint32]EquipInst{}
	}
	if st.BagStacks == nil {
		st.BagStacks = []BagStack{}
	}
	if st.ItemLocks == nil {
		st.ItemLocks = map[uint32]int32{}
	}
	if st.GemSlots == nil {
		st.GemSlots = map[uint32]int32{}
	}
	st.ensureLegacyEquipTables()

	st.bumpNextItemID()
	occupied := map[int32]bool{}

	// 1) 装备实例：先占住合法栏位；穿戴中（Bag/Pos=0）不占背包。
	worn := map[uint32]bool{}
	for _, set := range st.EquipGroups {
		for id := range set {
			worn[id] = true
		}
	}
	equipIDs := make([]uint32, 0, len(st.EquipInstances))
	for id := range st.EquipInstances {
		equipIDs = append(equipIDs, id)
	}
	sort.Slice(equipIDs, func(i, j int) bool { return equipIDs[i] < equipIDs[j] })
	for _, id := range equipIDs {
		inst := st.EquipInstances[id]
		if inst.ID == 0 {
			inst.ID = id
		}
		if worn[id] {
			inst.Bag, inst.Pos = 0, 0
			st.EquipInstances[id] = inst
			continue
		}
		slot := st.pagePosToSlot(inst.Bag, inst.Pos)
		if slot > 0 && !occupied[slot] {
			occupied[slot] = true
			st.EquipInstances[id] = inst
			continue
		}
		inst.Bag, inst.Pos = 0, 0
		st.EquipInstances[id] = inst
	}

	// 1b) 旧装备实例：穿戴中（在 LegacyWornByGroup 内）不占背包；背包中的
	//     占住合法栏位，非法/冲突栏位清零待第 5 步补位。
	legacyWorn := map[uint32]bool{}
	for _, set := range st.LegacyWornByGroup {
		for id := range set {
			legacyWorn[id] = true
		}
	}
	legacyIDs := make([]uint32, 0, len(st.LegacyEquipInstances))
	for id := range st.LegacyEquipInstances {
		legacyIDs = append(legacyIDs, id)
	}
	sort.Slice(legacyIDs, func(i, j int) bool { return legacyIDs[i] < legacyIDs[j] })
	for _, id := range legacyIDs {
		inst := st.LegacyEquipInstances[id]
		if inst.ID == 0 {
			inst.ID = id
		}
		if legacyWorn[id] {
			inst.Bag, inst.Pos = 0, 0
			st.LegacyEquipInstances[id] = inst
			continue
		}
		slot := st.pagePosToSlot(inst.Bag, inst.Pos)
		if slot > 0 && !occupied[slot] {
			occupied[slot] = true
			st.LegacyEquipInstances[id] = inst
			continue
		}
		inst.Bag, inst.Pos = 0, 0
		st.LegacyEquipInstances[id] = inst
	}

	// 1.5) 宝石是实例型物品：把误入普通堆的宝石 cType 迁回实例表（旧 GM 直发
	// 背包曾把宝石当普通堆写入，导致物品栏 382 走静态描述、看不到具体属性）。
	// 按数量拆成单颗实例，属性用稳定种子补齐，与 normalizeGemAttrs 同口径；
	// 必须在第 2 步收集 gemIDs 之前完成，迁出的实例才能拿到栏位。
	{
		kept := st.BagStacks[:0]
		for _, stack := range st.BagStacks {
			if stack.Amount == 0 || stack.CType == "" {
				continue
			}
			if item, ok := EquipGemItem(stack.CType); ok && item.Gem == 1 {
				if st.GemItems == nil {
					st.GemItems = map[uint32]string{}
				}
				if st.GemSlots == nil {
					st.GemSlots = map[uint32]int32{}
				}
				if st.GemAttrs == nil {
					st.GemAttrs = map[uint32]GemAttr{}
				}
				for i := uint32(0); i < stack.Amount; i++ {
					instID := st.nextBagInstID()
					st.GemItems[instID] = stack.CType
					st.GemSlots[instID] = 0
					if rolled, ok := rollGemAttrBySeed(stack.CType, gemAttrSeed(instID, stack.CType)); ok {
						st.GemAttrs[instID] = normalizeGemAttrValue(stack.CType, rolled)
					}
				}
				delete(st.Items, stack.CType)
				delete(st.ItemInst, stack.CType)
				continue
			}
			kept = append(kept, stack)
		}
		st.BagStacks = kept
	}

	// 2) 宝石实例：保留已有合法栏位，其余稍后按实例 id 升序补位。
	gemIDs := make([]uint32, 0, len(st.GemItems))
	for id := range st.GemItems {
		gemIDs = append(gemIDs, id)
	}
	sort.Slice(gemIDs, func(i, j int) bool { return gemIDs[i] < gemIDs[j] })
	for _, id := range gemIDs {
		slot := st.GemSlots[id]
		if slot > 0 && slot <= bagMaxSlots() && !occupied[slot] {
			occupied[slot] = true
			continue
		}
		st.GemSlots[id] = 0
	}

	// 3) 普通堆叠：老档 Items → BagStacks（每种 cType 一堆）。
	// 迁移期仍有少数入口直接写 Items（法宝/龙玉/旧装备材料等），已有堆时按
	// 差值把 Items 的变化并入 BagStacks，保证这些入口下一次登录不丢数据；
	// 全部入口切到 GrantItem/ConsumeItem 后这段差额合并即为零。
	if len(st.BagStacks) == 0 {
		ctypes := make([]string, 0, len(st.Items))
		for cType, amount := range st.Items {
			if amount > 0 {
				ctypes = append(ctypes, cType)
			}
		}
		sort.Strings(ctypes)
		for _, cType := range ctypes {
			amount := st.Items[cType]
			if amount == 0 {
				continue
			}
			// 宝石按独立实例迁移，与 Normalize 同口径。
			if gem, ok := EquipGemItem(cType); ok && gem.Gem == 1 {
				for i := uint32(0); i < amount; i++ {
					st.GemItems[st.nextBagInstID()] = cType
				}
				delete(st.Items, cType)
				delete(st.ItemInst, cType)
				continue
			}
			// 新版装备按实例迁移，与 migrateNewEquipItems 同口径。
			if _, isNew := equipcfg.NewEquipConfigByKey(cType); isNew {
				if base, ok := NewEquipInstance(cType); ok {
					for i := uint32(0); i < amount; i++ {
						inst := *base
						inst.Holes = append([]string{}, base.Holes...)
						inst.ID = st.nextBagInstID()
						st.EquipInstances[inst.ID] = inst
					}
				}
				delete(st.Items, cType)
				delete(st.ItemInst, cType)
				continue
			}
			instID := st.ItemInst[cType]
			if instID == 0 {
				instID = st.nextBagInstID()
			}
			st.BagStacks = append(st.BagStacks, BagStack{
				InstID: instID,
				CType:  cType,
				Amount: amount,
			})
		}
	} else {
		st.reconcileBagStacksWithItems()
	}

	// 4) 清理空堆/重复实例 id/非法栏位，并占住已有栏位。
	cleaned := st.BagStacks[:0]
	seenInst := map[uint32]bool{}
	for _, stack := range st.BagStacks {
		if stack.Amount == 0 || stack.CType == "" {
			continue
		}
		if stack.InstID == 0 || seenInst[stack.InstID] {
			stack.InstID = st.nextBagInstID()
		}
		seenInst[stack.InstID] = true
		if stack.Slot > 0 && stack.Slot <= bagMaxSlots() && !occupied[stack.Slot] {
			occupied[stack.Slot] = true
		} else {
			stack.Slot = 0
		}
		cleaned = append(cleaned, stack)
	}
	st.BagStacks = cleaned

	// 5) 未分配栏位的对象按稳定顺序补位：普通堆（cType/实例）→ 宝石（实例）→ 装备（实例）。
	sort.SliceStable(st.BagStacks, func(i, j int) bool {
		a, b := st.BagStacks[i], st.BagStacks[j]
		hasA, hasB := a.Slot > 0, b.Slot > 0
		if hasA != hasB {
			return hasA
		}
		if hasA {
			return a.Slot < b.Slot
		}
		if a.CType != b.CType {
			return a.CType < b.CType
		}
		return a.InstID < b.InstID
	})
	next := int32(1)
	assign := func() int32 {
		for occupied[next] {
			next++
		}
		slot := next
		occupied[slot] = true
		next++
		return slot
	}
	for i := range st.BagStacks {
		if st.BagStacks[i].Slot == 0 {
			st.BagStacks[i].Slot = assign()
		}
	}
	for _, id := range gemIDs {
		if st.GemSlots[id] <= 0 {
			st.GemSlots[id] = assign()
		}
	}
	for _, id := range equipIDs {
		if worn[id] {
			continue
		}
		inst := st.EquipInstances[id]
		if inst.Bag > 0 && inst.Pos > 0 {
			continue
		}
		bag, pos := st.slotToPagePos(assign())
		inst.Bag, inst.Pos = bag, pos
		st.EquipInstances[id] = inst
	}
	for _, id := range legacyIDs {
		if legacyWorn[id] {
			continue
		}
		inst := st.LegacyEquipInstances[id]
		if inst.Bag > 0 && inst.Pos > 0 {
			continue
		}
		bag, pos := st.slotToPagePos(assign())
		inst.Bag, inst.Pos = bag, pos
		st.LegacyEquipInstances[id] = inst
	}

	// 6) 页数按**最高占用栏位**推导（不能按物品个数：格子分散时个数会低估页数，
	//    导致 37 格以后的宝石/装备落在未解锁页，客户端整理背包时位置对不上、留空）。
	maxSlot := int32(0)
	for slot := range occupied {
		if slot > maxSlot {
			maxSlot = slot
		}
	}
	pages := (maxSlot + bagPageSize() - 1) / bagPageSize()
	if pages < bagInitialPages() {
		pages = bagInitialPages()
	}
	if pages > bagMaxPages() {
		pages = bagMaxPages()
	}
	st.BagSize = pages * bagPageSize()

	st.rebuildSlotIndex()
	st.recomputeItemTotals()
}

// bumpNextItemID 把 NextItemID/NextEquipID 抬到所有已用实例 id 之上。
func (st *PlayerState) bumpNextItemID() {
	maxID := st.NextItemID
	for _, id := range st.ItemInst {
		if id > maxID {
			maxID = id
		}
	}
	for id := range st.GemItems {
		if id > maxID {
			maxID = id
		}
	}
	for id := range st.EquipInstances {
		if id > maxID {
			maxID = id
		}
	}
	for _, stack := range st.BagStacks {
		if stack.InstID > maxID {
			maxID = stack.InstID
		}
	}
	for id := range st.LegacyEquipInstances {
		if id > maxID {
			maxID = id
		}
	}
	st.NextItemID = maxID
	if st.NextEquipID < maxID {
		st.NextEquipID = maxID
	}
}

// nextBagInstID 分配一个新的背包实例 id（与装备共用 id 空间）。
func (st *PlayerState) nextBagInstID() uint32 {
	st.NextItemID++
	if st.NextEquipID < st.NextItemID {
		st.NextEquipID = st.NextItemID
	}
	return st.NextItemID
}

// recomputeItemTotals 由 BagStacks 重算 Items/ItemInst 兼容字段。
func (st *PlayerState) recomputeItemTotals() {
	totals := make(map[string]uint32, len(st.BagStacks))
	first := make(map[string]uint32, len(st.BagStacks))
	firstSlot := make(map[string]int32, len(st.BagStacks))
	for _, stack := range st.BagStacks {
		totals[stack.CType] += stack.Amount
		if cur, ok := first[stack.CType]; !ok || stack.Slot < firstSlot[stack.CType] ||
			(stack.Slot == firstSlot[stack.CType] && stack.InstID < cur) {
			first[stack.CType] = stack.InstID
			firstSlot[stack.CType] = stack.Slot
		}
	}
	st.Items = totals
	st.ItemInst = first
}

// rebuildSlotIndex 按当前三处存储重建栏位索引。
func (st *PlayerState) rebuildSlotIndex() {
	index := make(map[int32]BagRef, len(st.BagStacks)+len(st.GemSlots)+len(st.EquipInstances))
	for _, stack := range st.BagStacks {
		if stack.Slot > 0 {
			index[stack.Slot] = BagRef{Kind: BagRefStack, CType: stack.CType, InstID: stack.InstID}
		}
	}
	for id, slot := range st.GemSlots {
		if slot <= 0 {
			continue
		}
		if cType, ok := st.GemItems[id]; ok {
			index[slot] = BagRef{Kind: BagRefGem, CType: cType, InstID: id}
		}
	}
	for id, inst := range st.EquipInstances {
		if slot := st.pagePosToSlot(inst.Bag, inst.Pos); slot > 0 {
			index[slot] = BagRef{Kind: BagRefEquip, CType: inst.Type, InstID: id}
		}
	}
	for id, inst := range st.LegacyEquipInstances {
		if slot := st.pagePosToSlot(inst.Bag, inst.Pos); slot > 0 {
			index[slot] = BagRef{Kind: BagRefLegacyEquip, CType: inst.Type, InstID: id}
		}
	}
	st.SlotIndex = index
}

// ensureSlotIndex 在索引缺失时按存储重建（测试与懒初始化场景）。
func (st *PlayerState) ensureSlotIndex() {
	if st == nil {
		return
	}
	if st.SlotIndex == nil {
		st.rebuildSlotIndex()
	}
	if st.BagSize <= 0 {
		st.BagSize = bagInitialPages() * bagPageSize()
	}
}

// bagSlotRefs 在不修改状态的前提下收集当前占用的栏位。
func (st *PlayerState) bagSlotRefs() map[int32]BagRef {
	refs := make(map[int32]BagRef, len(st.BagStacks)+len(st.GemSlots)+len(st.EquipInstances))
	for _, stack := range st.BagStacks {
		if stack.Slot > 0 {
			refs[stack.Slot] = BagRef{Kind: BagRefStack, CType: stack.CType, InstID: stack.InstID}
		}
	}
	for id, slot := range st.GemSlots {
		if slot > 0 {
			refs[slot] = BagRef{Kind: BagRefGem, CType: st.GemItems[id], InstID: id}
		}
	}
	for id, inst := range st.EquipInstances {
		if slot := st.pagePosToSlot(inst.Bag, inst.Pos); slot > 0 {
			refs[slot] = BagRef{Kind: BagRefEquip, CType: inst.Type, InstID: id}
		}
	}
	for id, inst := range st.LegacyEquipInstances {
		if slot := st.pagePosToSlot(inst.Bag, inst.Pos); slot > 0 {
			refs[slot] = BagRef{Kind: BagRefLegacyEquip, CType: inst.Type, InstID: id}
		}
	}
	return refs
}

// BagOverflow 返回占用格数与超出 144 格的明细；不修改任何数据。
// 调用方（登录链路）据此拒绝登录并产出 GM 清单，禁止自动删除或移动物品。
func (st *PlayerState) BagOverflow() (int32, []string) {
	if st == nil {
		return 0, nil
	}
	refs := st.bagSlotRefs()
	limit := bagMaxSlots()
	used := int32(len(refs))
	if used <= limit {
		return used, nil
	}
	slots := make([]int32, 0, len(refs))
	for slot := range refs {
		if slot > limit {
			slots = append(slots, slot)
		}
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	overflow := make([]string, 0, len(slots))
	for _, slot := range slots {
		ref := refs[slot]
		amount := uint32(1)
		if stack := st.FindStack(ref.InstID); stack != nil {
			amount = stack.Amount
		}
		overflow = append(overflow, fmt.Sprintf("slot=%d kind=%d cType=%s inst=%d amount=%d",
			slot, ref.Kind, ref.CType, ref.InstID, amount))
	}
	return used, overflow
}

// HasFreeSlots 判断是否还能放下 n 个新栏位（可自动扩页到 144）。
func (st *PlayerState) HasFreeSlots(n int32) bool {
	if st == nil || n <= 0 {
		return true
	}
	return st.bagUsedSlots()+n <= bagMaxSlots()
}

// bagUsedSlots 返回当前占用的栏位数（按栏位去重）。
func (st *PlayerState) bagUsedSlots() int32 {
	if st == nil {
		return 0
	}
	return int32(len(st.bagSlotRefs()))
}

// firstFreeSlot 在 [lo, hi] 内找最小空位；没有返回 0。
func (st *PlayerState) firstFreeSlot(lo, hi int32) int32 {
	if lo < 1 {
		lo = 1
	}
	if max := bagMaxSlots(); hi > max {
		hi = max
	}
	for slot := lo; slot <= hi; slot++ {
		if _, used := st.SlotIndex[slot]; !used {
			return slot
		}
	}
	return 0
}

// allocateSlot 分配一个空栏位。page=0 表示全背包，page>0 限定在该页。
// 当前页已满但未达 144 格时自动扩页；达到上限返回 false。
func (st *PlayerState) allocateSlot(page int32) (int32, bool) {
	if st == nil {
		return 0, false
	}
	st.ensureSlotIndex()
	pageSize := bagPageSize()
	if page > 0 {
		if page > bagMaxPages() {
			return 0, false
		}
		start := (page-1)*pageSize + 1
		end := page * pageSize
		if slot := st.firstFreeSlot(start, end); slot > 0 {
			if end > st.BagSize {
				st.BagSize = end
			}
			return slot, true
		}
		return 0, false
	}
	if slot := st.firstFreeSlot(1, st.BagSize); slot > 0 {
		return slot, true
	}
	for st.BagSize < bagMaxSlots() {
		st.BagSize += pageSize
		if st.BagSize > bagMaxSlots() {
			st.BagSize = bagMaxSlots()
		}
		start := st.BagSize - pageSize + 1
		if slot := st.firstFreeSlot(start, st.BagSize); slot > 0 {
			return slot, true
		}
	}
	return 0, false
}

// freeSlot 从索引中移除栏位；底层数据由调用方负责删除。
func (st *PlayerState) freeSlot(slot int32) {
	if st == nil {
		return
	}
	st.ensureSlotIndex()
	delete(st.SlotIndex, slot)
}

// writeSlot 把引用同步到对应存储的栏位字段。
func (st *PlayerState) writeSlot(ref BagRef, slot int32) {
	switch ref.Kind {
	case BagRefStack:
		for i := range st.BagStacks {
			if st.BagStacks[i].InstID == ref.InstID {
				st.BagStacks[i].Slot = slot
				return
			}
		}
	case BagRefGem:
		st.GemSlots[ref.InstID] = slot
	case BagRefEquip:
		inst := st.EquipInstances[ref.InstID]
		inst.Bag, inst.Pos = st.slotToPagePos(slot)
		st.EquipInstances[ref.InstID] = inst
	case BagRefLegacyEquip:
		inst := st.LegacyEquipInstances[ref.InstID]
		inst.Bag, inst.Pos = st.slotToPagePos(slot)
		st.LegacyEquipInstances[ref.InstID] = inst
	}
}

// moveSlot 把 from 的物品移动到空栏位 to；from 不存在或 to 已占用返回 false。
func (st *PlayerState) moveSlot(from, to int32) bool {
	if st == nil {
		return false
	}
	st.ensureSlotIndex()
	if to < 1 || to > bagMaxSlots() {
		return false
	}
	ref, ok := st.SlotIndex[from]
	if !ok {
		return false
	}
	if from == to {
		return true
	}
	if _, used := st.SlotIndex[to]; used {
		return false
	}
	delete(st.SlotIndex, from)
	st.SlotIndex[to] = ref
	st.writeSlot(ref, to)
	if to > st.BagSize {
		pages := (to + bagPageSize() - 1) / bagPageSize()
		if pages > bagMaxPages() {
			pages = bagMaxPages()
		}
		st.BagSize = pages * bagPageSize()
	}
	return true
}

// swapSlot 交换两个栏位上的物品。
func (st *PlayerState) swapSlot(a, b int32) bool {
	if st == nil || a == b {
		return false
	}
	st.ensureSlotIndex()
	refA, okA := st.SlotIndex[a]
	refB, okB := st.SlotIndex[b]
	if !okA || !okB {
		return false
	}
	st.writeSlot(refA, b)
	st.writeSlot(refB, a)
	st.SlotIndex[a], st.SlotIndex[b] = refB, refA
	return true
}

// FindStack 按实例 id 查找普通堆；找不到返回 nil。
func (st *PlayerState) FindStack(instID uint32) *BagStack {
	if st == nil {
		return nil
	}
	for i := range st.BagStacks {
		if st.BagStacks[i].InstID == instID {
			return &st.BagStacks[i]
		}
	}
	return nil
}

// reconcileBagStacksWithItems 把 Items 相对 BagStacks 的差额并入堆数据。
// 仅用于迁移期兼容仍直接写 Items 的旧入口；正常统一入口下差额恒为 0。
func (st *PlayerState) reconcileBagStacksWithItems() {
	totals := make(map[string]uint32, len(st.BagStacks))
	seen := map[string]bool{}
	for _, stack := range st.BagStacks {
		totals[stack.CType] += stack.Amount
		seen[stack.CType] = true
	}
	ctypes := make([]string, 0, len(totals)+len(st.Items))
	for cType := range totals {
		ctypes = append(ctypes, cType)
	}
	for cType := range st.Items {
		if !seen[cType] {
			ctypes = append(ctypes, cType)
		}
	}
	sort.Strings(ctypes)

	for _, cType := range ctypes {
		if gem, ok := EquipGemItem(cType); ok && gem.Gem == 1 {
			continue
		}
		if _, isNew := equipcfg.NewEquipConfigByKey(cType); isNew {
			continue
		}
		want := st.Items[cType]
		have := totals[cType]
		if want == have {
			continue
		}
		if want > have {
			remaining := want - have
			max := itembag.ItemMaxStack(cType)
			for i := range st.BagStacks {
				if remaining == 0 {
					break
				}
				stack := &st.BagStacks[i]
				if stack.CType != cType || stack.Amount >= max {
					continue
				}
				add := max - stack.Amount
				if add > remaining {
					add = remaining
				}
				stack.Amount += add
				remaining -= add
			}
			for remaining > 0 {
				n := remaining
				if n > max {
					n = max
				}
				st.BagStacks = append(st.BagStacks, BagStack{
					InstID: st.nextBagInstID(),
					CType:  cType,
					Amount: n,
				})
				remaining -= n
			}
			continue
		}
		need := have - want
		for i := 0; i < len(st.BagStacks) && need > 0; {
			stack := st.BagStacks[i]
			if stack.CType != cType {
				i++
				continue
			}
			if stack.Amount <= need {
				need -= stack.Amount
				st.BagStacks = append(st.BagStacks[:i], st.BagStacks[i+1:]...)
				continue
			}
			st.BagStacks[i].Amount -= need
			need = 0
		}
	}
}

// ---- handlers 层使用的导出包装（栏位模型细节不外泄） ----

// AllocateSlot 分配一个空栏位（page=0 全背包）。
func (st *PlayerState) AllocateSlot(page int32) (int32, bool) { return st.allocateSlot(page) }

// FreeSlot 从索引移除栏位，底层数据由调用方删除。
func (st *PlayerState) FreeSlot(slot int32) { st.freeSlot(slot) }

// MoveSlot 把 from 的物品移动到空栏位 to。
func (st *PlayerState) MoveSlot(from, to int32) bool { return st.moveSlot(from, to) }

// SwapSlot 交换两个栏位上的物品。
func (st *PlayerState) SwapSlot(a, b int32) bool { return st.swapSlot(a, b) }

// NewBagInstanceID 分配一个新的背包实例 id（与装备共用 id 空间）。
func (st *PlayerState) NewBagInstanceID() uint32 { return st.nextBagInstID() }

// SyncItemTotals 由 BagStacks 重算 Items/ItemInst 兼容字段。
func (st *PlayerState) SyncItemTotals() { st.recomputeItemTotals() }

// RebuildSlotIndex 按当前存储重建栏位索引。
func (st *PlayerState) RebuildSlotIndex() { st.rebuildSlotIndex() }

// ExpandBag 扩容到指定页数（GM 指令/活动脚本用）；不允许超过 maxPages。
// 注意：BagSize 会在下次登录由 NormalizeBag 按占用格数重新推导。
func (st *PlayerState) ExpandBag(pages int32) error {
	if st == nil {
		return fmt.Errorf("背包状态为空")
	}
	if pages < bagInitialPages() || pages > bagMaxPages() {
		return fmt.Errorf("背包页数 %d 超出范围 %d..%d", pages, bagInitialPages(), bagMaxPages())
	}
	if size := pages * bagPageSize(); size > st.BagSize {
		st.BagSize = size
	}
	return nil
}

// AdvanceItemPosSeq 保证物品实例序号水位不低于当前最大栏位。
func AdvanceItemPosSeq(st *PlayerState, maxSlot int32) {
	if st == nil || int32(st.ItemPosSeq) >= maxSlot {
		return
	}
	st.ItemPosSeq = uint32(maxSlot)
}

// AppendBagStack 追加一堆普通物品到背包。
func AppendBagStack(st *PlayerState, stack BagStack) {
	if st == nil {
		return
	}
	st.BagStacks = append(st.BagStacks, stack)
}

// RemoveBagStackAt 删除指定下标的普通物品堆。
func RemoveBagStackAt(st *PlayerState, idx int) {
	if st == nil || idx < 0 || idx >= len(st.BagStacks) {
		return
	}
	st.BagStacks = append(st.BagStacks[:idx], st.BagStacks[idx+1:]...)
}

// EnsureGemAttrs 惰性初始化宝石基础属性表。
func EnsureGemAttrs(st *PlayerState) {
	if st == nil || st.GemAttrs != nil {
		return
	}
	st.GemAttrs = map[uint32]GemAttr{}
}

// EnsureItems 惰性初始化老档物品计数表。
func EnsureItems(st *PlayerState) {
	if st == nil || st.Items != nil {
		return
	}
	st.Items = map[string]uint32{}
}

// EnsureItemInst 惰性初始化老档物品实例 id 表。
func EnsureItemInst(st *PlayerState) {
	if st == nil || st.ItemInst != nil {
		return
	}
	st.ItemInst = map[string]uint32{}
}
