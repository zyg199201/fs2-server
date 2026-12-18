package fs2server

// equip_legacy_state.go —— 旧装备（GE/BE/PE/OE/BT/PT）独立实例表与状态机。
//
// 设计要点（见 .codeartsdoer/specs/legacy_equip_fix/design.md D1~D7）：
//   - 旧装备不复用新版 EquipInstances，而用独立实例表 LegacyEquipInstances，
//     穿戴状态记在 LegacyWornByGroup，与新版 EquipGroups 完全隔离；
//   - 实例 id 与普通堆/宝石/新版装备共享同一 id 空间（nextSharedInstanceID）；
//   - 单形态不变量：Bag/Pos>0 ⇔ 不在任何 LegacyWornByGroup 组内；
//   - 强化/熔炼等按 key 记录（EquipStrengthen/EquipProps/EquipTempProps/EquipBoxOpened）
//     保持不变，同 key 多件共享同一份记录。
//
// 前置约定：调用方保证 key 已命中 LegacyEquipConfigByKey；st 经 Normalize
// （惰性建表完成）。

import (
	equipcfg "fs2server/internal/equip"
	"log"
	"sort"
	"strconv"
)

// legacyEquipDurabilityMax 旧装备耐久上限。
// 旧表 info_equip_config 没有 durability 字段，客户端显示口径统一是 120，
// 因此旧装备一律按 120 满值处理，与新版按配置值取上限并存。
const legacyEquipDurabilityMax int32 = 120

// normalizeLegacyEquipDurability 给老档旧装备补满耐久。
// 只在首次初始化（DurabilityInited=false）时补：旧档实例没有耐久记录，Last 一律 0；
// 初始化完成后 Last==0 就是真的打光了，保持 0，属性失效、需要修理。
func (st *PlayerState) normalizeLegacyEquipDurability() {
	if st == nil || len(st.LegacyEquipInstances) == 0 {
		return
	}
	for id, inst := range st.LegacyEquipInstances {
		if inst.Last > legacyEquipDurabilityMax {
			inst.Last = legacyEquipDurabilityMax
			st.LegacyEquipInstances[id] = inst
			continue
		}
		if st.DurabilityInited || inst.Last > 0 {
			continue
		}
		inst.Last = legacyEquipDurabilityMax
		st.LegacyEquipInstances[id] = inst
	}
}

// LegacyEquipDurabilityMax 返回旧装备耐久上限（供 handlers 计算修理费）。
func LegacyEquipDurabilityMax() int32 { return legacyEquipDurabilityMax }

// normalizeLegacyEquipHoles 把旧装备宝石孔切片对齐到应有孔数。
//
// 孔数口径与新版完全一致：EquipGemSlotCount 按 key 首字母品质档（G/B/P/O →
// grow 1..4）取 growth.gem.holesByGrow，套装再 +suitEquipBonusHole。
// 旧装备口径见 info_equip_config 的 quality/equipset_id，与新版同源，
// 所以这里直接复用同一个函数，不需要另立规则。
//
// 只做长度对齐：不足补空串（新增空孔），超出截断（配置降孔），已有宝石不丢。
func (st *PlayerState) normalizeLegacyEquipHoles() {
	if st == nil || len(st.LegacyEquipInstances) == 0 {
		return
	}
	if equipcfg.EquipRulesTable() == nil {
		return
	}
	for id, inst := range st.LegacyEquipInstances {
		holes := int(EquipGemSlotCount(inst.Type))
		if holes <= 0 {
			continue
		}
		if len(inst.Holes) == holes {
			continue
		}
		next := make([]string, holes)
		copy(next, inst.Holes)
		inst.Holes = next
		st.LegacyEquipInstances[id] = inst
	}
}

// LegacyEquipHoleCount 返回旧装备 key 的宝石孔数（供 handlers 校验孔位）。
func LegacyEquipHoleCount(key string) int32 {
	if equipcfg.EquipRulesTable() == nil {
		return 0
	}
	return EquipGemSlotCount(key)
}

// ensureLegacyEquipTables 惰性建表（Normalize 之外的安全兜底）。
func (st *PlayerState) ensureLegacyEquipTables() {
	if st.LegacyEquipInstances == nil {
		st.LegacyEquipInstances = map[uint32]LegacyEquipInst{}
	}
	if st.LegacyWornByGroup == nil {
		st.LegacyWornByGroup = map[int32]map[uint32]bool{}
	}
}

// legacyWornSet 返回某组内已穿戴旧装备集合（不存在返回 nil）。
func (st *PlayerState) legacyWornSet(groupID int32) map[uint32]bool {
	return st.LegacyWornByGroup[groupID]
}

// legacyWornContains 判断实例当前是否被任何组穿戴，返回所在组（找不到返回 0,false）。
func (st *PlayerState) legacyWornGroupOf(id uint32) (int32, bool) {
	for gid, set := range st.LegacyWornByGroup {
		if set[id] {
			return gid, true
		}
	}
	return 0, false
}

// NormalizeLegacyEquipState 存量迁移：把仍以普通物品堆形态存在的旧装备
// （BagStacks 中命中 LegacyEquipConfigByKey 的堆）按 key 原子拆成独立实例。
//
// 位置：在 NormalizeBag 之后调用——此时普通物品已完成 Items→BagStacks 迁移、
// 栏位占用准确（HasFreeSlots 可靠），本函数据此决定能否把"1 堆 N 件"拆成
// "N 个实例"（净增 N-1 个栏位）。
//
//   - 空位足（HasFreeSlots(count-1)）→ 整 key 拆实例并删除原堆，天然幂等；
//   - 空位不足 → 整 key 保留堆形态下次登录重试（原子，不半拆）；
//   - 畸形 key（不命中旧配置表）不动；
//   - 不触碰 EquipStrengthen/EquipProps/EquipTempProps/EquipBoxOpened（记录不丢）。
func (st *PlayerState) NormalizeLegacyEquipState() {
	if st == nil {
		return
	}
	st.ensureLegacyEquipTables()
	st.normalizeLegacyEquipDurability()
	st.normalizeLegacyEquipHoles()
	st.normalizeLegacyEquipCollected()
	// 强化/熔炼记录从「按类型」迁到「按实例」：老档一份记录展开给同型号每件。
	st.migrateLegacyPerInstRecords()
	if len(st.BagStacks) == 0 {
		return
	}

	// 快照候选（避免遍历过程中删除切片元素导致下标错乱）。
	type conv struct {
		cType string
		count uint32
		slot  int32
	}
	var convs []conv
	for i := range st.BagStacks {
		s := st.BagStacks[i]
		if s.Amount == 0 || s.CType == "" {
			continue
		}
		if _, ok := LegacyEquipConfigByKey(s.CType); !ok {
			continue
		}
		convs = append(convs, conv{cType: s.CType, count: s.Amount, slot: s.Slot})
	}
	if len(convs) == 0 {
		return
	}

	for _, c := range convs {
		extra := int32(c.count) - 1
		if extra < 0 {
			extra = 0
		}
		if !st.HasFreeSlots(extra) {
			// 空位不足：整 key 保留堆形态，下次登录重试。
			continue
		}
		// 重新定位该堆（此前转换可能已改动切片）。
		idx := -1
		for j := range st.BagStacks {
			b := st.BagStacks[j]
			if b.CType == c.cType && b.Amount == c.count && b.Slot == c.slot {
				idx = j
				break
			}
		}
		if idx < 0 {
			continue
		}
		origSlot := st.BagStacks[idx].Slot
		st.BagStacks = append(st.BagStacks[:idx], st.BagStacks[idx+1:]...)
		if origSlot > 0 {
			st.FreeSlot(origSlot)
		}

		ids := make([]uint32, 0, c.count)
		ok := true
		for k := uint32(0); k < c.count; k++ {
			var slot int32
			var got bool
			if k == 0 && origSlot > 0 {
				slot, got = origSlot, true
			} else {
				slot, got = st.AllocateSlot(0)
			}
			if !got {
				ok = false
				break
			}
			bag, pos := st.BagPagePos(slot)
			id := st.nextSharedInstanceID()
			st.LegacyEquipInstances[id] = LegacyEquipInst{ID: id, Type: c.cType, Bag: bag, Pos: pos, Last: legacyEquipDurabilityMax, Holes: make([]string, LegacyEquipHoleCount(c.cType))}
			st.SlotIndex[slot] = BagRef{Kind: BagRefLegacyEquip, CType: c.cType, InstID: id}
			ids = append(ids, id)
			st.markLegacyEquipCollected(c.cType, true)
		}
		if !ok {
			// 回滚：删除已建实例、释放栏位，恢复原堆。
			for _, id := range ids {
				inst := st.LegacyEquipInstances[id]
				if s2 := st.BagSlotOfPos(inst.Bag, inst.Pos); s2 > 0 {
					st.FreeSlot(s2)
				}
				delete(st.LegacyEquipInstances, id)
			}
			restoreID := st.NewBagInstanceID()
			st.BagStacks = append(st.BagStacks, BagStack{InstID: restoreID, CType: c.cType, Amount: c.count, Slot: origSlot})
			if origSlot > 0 {
				st.SlotIndex[origSlot] = BagRef{Kind: BagRefStack, CType: c.cType, InstID: restoreID}
			}
			continue
		}
		log.Printf("equip_legacy: uid=%d 迁移存量 %s x%d -> ids=%v", st.UID, c.cType, c.count, ids)
	}
	st.SyncItemTotals()
}

// LegacyGrantEquipInstance 按件创建旧装备实例并分配背包栏位（先算后写）。
// 空位不足整体失败（ok=false），不产生半发放；成功后实例 Bag/Pos 已置、
// 栏位已占用、id 游标已推进。365 下发由调用方（GrantItem 分支）负责。
func (st *PlayerState) LegacyGrantEquipInstance(typeKey string, count int) ([]uint32, bool) {
	if st == nil || count <= 0 {
		return nil, count <= 0
	}
	if _, ok := LegacyEquipConfigByKey(typeKey); !ok {
		return nil, false
	}
	st.ensureLegacyEquipTables()
	if !st.HasFreeSlots(int32(count)) {
		return nil, false
	}
	ids := make([]uint32, 0, count)
	for i := 0; i < count; i++ {
		slot, ok := st.AllocateSlot(0)
		if !ok {
			// 理论上前面已校验；防御性回滚已建实例。
			for _, id := range ids {
				inst := st.LegacyEquipInstances[id]
				if s2 := st.BagSlotOfPos(inst.Bag, inst.Pos); s2 > 0 {
					st.FreeSlot(s2)
				}
				delete(st.LegacyEquipInstances, id)
			}
			return nil, false
		}
		bag, pos := st.BagPagePos(slot)
		id := st.nextSharedInstanceID()
		st.LegacyEquipInstances[id] = LegacyEquipInst{ID: id, Type: typeKey, Bag: bag, Pos: pos, Last: legacyEquipDurabilityMax, Holes: make([]string, LegacyEquipHoleCount(typeKey))}
		st.SlotIndex[slot] = BagRef{Kind: BagRefLegacyEquip, CType: typeKey, InstID: id}
		ids = append(ids, id)
		st.markLegacyEquipCollected(typeKey, true)
	}
	return ids, true
}

// normalizeLegacyEquipCollected 给已拥有但未点亮的旧装备补收集记录（老档迁移）。
// 不排 621 通知，避免上线瞬间刷屏。
func (st *PlayerState) normalizeLegacyEquipCollected() {
	if st == nil || len(st.LegacyEquipInstances) == 0 {
		return
	}
	for _, inst := range st.LegacyEquipInstances {
		st.markLegacyEquipCollected(inst.Type, false)
	}
}

// markLegacyEquipCollected 旧装备获得即点亮收集（与新版同语义：永久点亮）。
// 旧套系的收集奖励由 EquipCollectBonus 按 info_equipset_config 结算。
func (st *PlayerState) markLegacyEquipCollected(typeKey string, notify bool) bool {
	if st == nil {
		return false
	}
	cfg, ok := LegacyEquipConfigByKey(typeKey)
	if !ok || cfg.EquipSetID == 0 || cfg.PlaceIndex == 0 {
		return false
	}
	if st.EquipCollected == nil {
		st.EquipCollected = map[int32]map[int32]bool{}
	}
	m := st.EquipCollected[cfg.EquipSetID]
	if m == nil {
		m = map[int32]bool{}
		st.EquipCollected[cfg.EquipSetID] = m
	}
	if m[cfg.PlaceIndex] {
		return false
	}
	m[cfg.PlaceIndex] = true
	if notify {
		st.PendingEquipCollect = append(st.PendingEquipCollect, EquipCollectNotice{
			SetID: cfg.EquipSetID,
			Slot:  cfg.PlaceIndex,
			Dept:  LegacyEquipsetDepartment(cfg.EquipSetID),
		})
	}
	return true
}

// LegacyEquipBagInstanceIDByType 返回背包中该 key 的最小实例 id。
func (st *PlayerState) LegacyEquipBagInstanceIDByType(key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	for id, inst := range st.LegacyEquipInstances {
		if inst.Type != key || inst.Bag <= 0 {
			continue
		}
		if !found || id < best {
			best, found = id, true
		}
	}
	return best, found
}

// LegacyEquipWornInstanceIDByType 返回全部穿戴容器中该 key 的最小实例 id。
// 当前组优先，找不到再全组扫描兜底（旧面板"卸下当前组"语义）。
func (st *PlayerState) LegacyEquipWornInstanceIDByType(key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	consider := func(set map[uint32]bool) {
		for id := range set {
			inst, ok := st.LegacyEquipInstances[id]
			if !ok || inst.Type != key {
				continue
			}
			if !found || id < best {
				best, found = id, true
			}
		}
	}
	consider(st.LegacyWornByGroup[st.EquipCurrentGroup])
	if !found {
		for _, set := range st.LegacyWornByGroup {
			consider(set)
		}
	}
	return best, found
}

// LegacyEquipAnyInstanceIDByType 返回任意形态（背包或穿戴）下该 key 的最小实例 id。
func (st *PlayerState) LegacyEquipAnyInstanceIDByType(key string) (uint32, bool) {
	if st == nil || key == "" {
		return 0, false
	}
	var best uint32
	found := false
	for id, inst := range st.LegacyEquipInstances {
		if inst.Type != key {
			continue
		}
		if !found || id < best {
			best, found = id, true
		}
	}
	return best, found
}

// LegacyEquipOwned 判断玩家是否持有该 key（背包形态、穿戴形态，或 st.Items 残余堆兜底）。
// 残余堆兜底用于存量迁移受阻（背包满整 key 保留堆形态）时强化/熔炼仍可用。
func (st *PlayerState) LegacyEquipOwned(key string) bool {
	if st == nil || key == "" {
		return false
	}
	for _, inst := range st.LegacyEquipInstances {
		if inst.Type == key {
			return true
		}
	}
	if st.Items != nil && st.Items[key] > 0 {
		return true
	}
	return false
}

// LegacyWieldEquip 旧装备穿戴状态机：校验并完成背包→穿戴的形态流转。
//   - 等级不足 → levelTooLow；不在背包 → notInBag；门派不符 → wrongSchool；
//   - 同部位已被其它旧装备（任意组）占用 → 旧件回背包（空位不足 bagFull）；
//   - 派系路由：非"通用"装备归入对应系别组，返回 usedGroup 供 departmentRouted 提示；
//   - 只做旧替换旧（D7），不影响新版 EquipGroups、不产生 1634/1635。
func (st *PlayerState) LegacyWieldEquip(id uint32, requestedGroup int32) (replaced []uint32, usedGroup int32, reason string) {
	usedGroup = requestedGroup
	if st == nil {
		return nil, requestedGroup, "notInBag"
	}
	st.ensureLegacyEquipTables()
	inst, ok := st.LegacyEquipInstances[id]
	if !ok || inst.Bag <= 0 {
		return nil, requestedGroup, "notInBag"
	}
	cfg, ok := LegacyEquipConfigByKey(inst.Type)
	if !ok {
		return nil, requestedGroup, "notInBag"
	}
	if cfg.SchoolLimit != 0 && cfg.SchoolLimit != st.School {
		return nil, requestedGroup, "wrongSchool"
	}
	if cfg.LevelLimit > 0 && cfg.LevelLimit > int32(st.Level) {
		return nil, requestedGroup, "levelTooLow"
	}

	// 派系路由：非"通用"装备归入对应系别组（与新版同口径，不切换当前组）。
	if dept := LegacyEquipsetDepartment(cfg.EquipSetID); dept != "" && dept != "通用" {
		if gid, ok := st.EquipGroupForDepartment(dept); ok {
			usedGroup = gid
		}
	}

	// 同部位旧装备（任意组）替换回背包。
	for gid, set := range st.LegacyWornByGroup {
		var oldID uint32
		foundOld := false
		for wornID := range set {
			old, ok := st.LegacyEquipInstances[wornID]
			if !ok {
				delete(set, wornID)
				continue
			}
			oldCfg, ok := LegacyEquipConfigByKey(old.Type)
			if !ok || oldCfg.PlaceIndex != cfg.PlaceIndex {
				continue
			}
			if !foundOld || wornID < oldID {
				oldID, foundOld = wornID, true
			}
		}
		if !foundOld {
			continue
		}
		old := st.LegacyEquipInstances[oldID]
		slot, ok := st.AllocateSlot(0)
		if !ok {
			return nil, requestedGroup, "bagFull"
		}
		bag, pos := st.BagPagePos(slot)
		old.Bag, old.Pos = bag, pos
		st.LegacyEquipInstances[oldID] = old
		st.SlotIndex[slot] = BagRef{Kind: BagRefLegacyEquip, CType: old.Type, InstID: oldID}
		delete(set, oldID)
		replaced = append(replaced, oldID)
		_ = gid
		break
	}

	if st.LegacyWornByGroup[usedGroup] == nil {
		st.LegacyWornByGroup[usedGroup] = map[uint32]bool{}
	}
	inst.Bag, inst.Pos = 0, 0
	st.LegacyEquipInstances[id] = inst
	st.LegacyWornByGroup[usedGroup][id] = true
	return replaced, usedGroup, ""
}

// LegacyUnwieldEquip 旧装备卸下状态机：从穿戴容器移除并分配背包空栏位回填。
// 空位不足返回 bagFull（状态不变）。
func (st *PlayerState) LegacyUnwieldEquip(id uint32, groupID int32) (reason string) {
	if st == nil {
		return "notWorn"
	}
	st.ensureLegacyEquipTables()
	inst, ok := st.LegacyEquipInstances[id]
	if !ok {
		return "notWorn"
	}
	gid, worn := st.legacyWornGroupOf(id)
	if !worn {
		return "notWorn"
	}
	slot, ok := st.AllocateSlot(0)
	if !ok {
		return "bagFull"
	}
	bag, pos := st.BagPagePos(slot)
	inst.Bag, inst.Pos = bag, pos
	st.LegacyEquipInstances[id] = inst
	st.SlotIndex[slot] = BagRef{Kind: BagRefLegacyEquip, CType: inst.Type, InstID: id}
	if set := st.LegacyWornByGroup[gid]; set != nil {
		delete(set, id)
		if len(set) == 0 {
			delete(st.LegacyWornByGroup, gid)
		}
	}
	_ = groupID
	return ""
}

// LegacyEquipInstanceByID 返回实例副本。
func (st *PlayerState) LegacyEquipInstanceByID(id uint32) (LegacyEquipInst, bool) {
	if st == nil || id == 0 {
		return LegacyEquipInst{}, false
	}
	inst, ok := st.LegacyEquipInstances[id]
	return inst, ok
}

// LegacyBagInstances 返回背包中旧装备实例 id（按实例 id 升序，供登录回放）。
func (st *PlayerState) LegacyBagInstances() []uint32 {
	ids := make([]uint32, 0, len(st.LegacyEquipInstances))
	for id, inst := range st.LegacyEquipInstances {
		if inst.Bag > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ---- 实例级记录（强化次数 / 熔炼属性）--------------------------------------
//
// 历史口径：EquipStrengthen / EquipProps / EquipTempProps 的键是「装备类型 key」
// （如 PE44706），同型号两件装备共用同一份记录。这里改成按实例 id 存：
//   - 新写入统一用 LegacyInstKey(实例 id)："i191"；
//   - 读取时先取实例键，取不到再回退类型键（兼容未迁移的老存档与旧逻辑）；
//   - Normalize 里的 migrateLegacyPerInstRecords 把类型键的值展开到同型号每件实例，
//     一份旧记录复制给每一件，不丢失、也不再多件互串。

// LegacyInstKey 返回旧装备实例级记录的键。
func LegacyInstKey(instID uint32) string {
	return "i" + strconv.FormatUint(uint64(instID), 10)
}

// LegacyStrengthenCountOf 取某件实例的强化次数（实例键优先，回退类型键）。
func LegacyStrengthenCountOf(st *PlayerState, inst LegacyEquipInst) int32 {
	if st == nil {
		return 0
	}
	if v, ok := st.EquipStrengthen[LegacyInstKey(inst.ID)]; ok {
		return v
	}
	return st.EquipStrengthen[inst.Type]
}

// LegacyPropSetOf 取某件实例的熔炼属性（实例键优先，回退类型键）。
func LegacyPropSetOf(st *PlayerState, inst LegacyEquipInst) (EquipPropSet, bool) {
	if st == nil {
		return EquipPropSet{}, false
	}
	if ps, ok := st.EquipProps[LegacyInstKey(inst.ID)]; ok {
		return ps, true
	}
	ps, ok := st.EquipProps[inst.Type]
	return ps, ok
}

// LegacyPickInstByType 按类型挑一件实例作为操作目标：
// 当前组穿戴中 > 其它组穿戴中 > 背包里格子号最小的。
func LegacyPickInstByType(st *PlayerState, equipID string) (LegacyEquipInst, bool) {
	if st == nil || equipID == "" {
		return LegacyEquipInst{}, false
	}
	if m, ok := st.LegacyWornByGroup[st.EquipCurrentGroup]; ok {
		for id := range m {
			if inst, ok := st.LegacyEquipInstances[id]; ok && inst.Type == equipID {
				return inst, true
			}
		}
	}
	for _, m := range st.LegacyWornByGroup {
		for id := range m {
			if inst, ok := st.LegacyEquipInstances[id]; ok && inst.Type == equipID {
				return inst, true
			}
		}
	}
	var best LegacyEquipInst
	found := false
	for _, inst := range st.LegacyEquipInstances {
		if inst.Type != equipID {
			continue
		}
		if !found || (inst.Bag > 0 && (best.Bag == 0 || inst.Pos < best.Pos)) {
			best, found = inst, true
		}
	}
	return best, found
}

// migrateLegacyPerInstRecords 把按类型存的强化/熔炼记录展开到每件实例。
// 只补实例键，不删类型键：类型键继续作为回退值，避免二次迁移时重复搬运。
func (st *PlayerState) migrateLegacyPerInstRecords() {
	if st == nil || len(st.LegacyEquipInstances) == 0 {
		return
	}
	for id, inst := range st.LegacyEquipInstances {
		key := LegacyInstKey(id)
		if _, ok := st.EquipStrengthen[key]; !ok {
			if v, ok := st.EquipStrengthen[inst.Type]; ok && v != 0 {
				st.EquipStrengthen[key] = v
			}
		}
		if _, ok := st.EquipProps[key]; !ok {
			if ps, ok := st.EquipProps[inst.Type]; ok && len(ps.Fix) > 0 {
				st.EquipProps[key] = ps
			}
		}
		if _, ok := st.EquipTempProps[key]; !ok {
			if ps, ok := st.EquipTempProps[inst.Type]; ok && len(ps.Fix) > 0 {
				st.EquipTempProps[key] = ps
			}
		}
	}
}

// EnsureEquipBoxOpened 惰性初始化旧装备箱开启记录。
func EnsureEquipBoxOpened(st *PlayerState) {
	if st == nil || st.EquipBoxOpened != nil {
		return
	}
	st.EquipBoxOpened = map[uint32]map[string]bool{}
}

// EnsureEquipProps 惰性初始化旧装备熔炼属性表。
func EnsureEquipProps(st *PlayerState) {
	if st == nil || st.EquipProps != nil {
		return
	}
	st.EquipProps = map[string]EquipPropSet{}
}

// EnsureEquipTempProps 惰性初始化旧装备临时熔炼属性表。
func EnsureEquipTempProps(st *PlayerState) {
	if st == nil || st.EquipTempProps != nil {
		return
	}
	st.EquipTempProps = map[string]EquipPropSet{}
}
