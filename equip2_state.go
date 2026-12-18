package fs2server

// equip2_state.go —— 新版装备的运行期状态：实例、装备组、当前组、收集点亮。
//
// 口径（见 docs/superpowers/specs/2026-12-05-装备系统-design.md §3.3-0）：
//   - 新版装备不进 Items 聚合表，每件一个 EquipInst；背包中的 item id 直接
//     复用实例 ID，保证 1660/1661 能按 id 反查；
//   - 穿戴中的实例 Bag/Pos=0，背包中的实例 Bag/Pos 指向客户端栏位；
//   - 装备组 id 与默认组、背包布局全部来自 equip_rules.json，Go 不写死。

import (
	"fmt"
	equipcfg "fs2server/internal/equip"
	"log"
	"sort"
	"strconv"
)

// EquipInst 一件新版装备实例。背包与穿戴共用同一实例。
type EquipInst struct {
	ID         uint32   // 实例 id（同时作为背包物品 id）
	Type       string   // newequip key，如 GEA1101
	Strengthen int32    // 强化次数
	Orange     int32    // 镶金次数
	Last       int32    // 耐久
	Holes      []string // 孔位宝石 cType（P6 使用；空串表示空孔）
	Bag        int32    // 背包页；穿戴中为 0
	Pos        int32    // 背包格；穿戴中为 0
}

// normalizeEquipState 由 PlayerState.Normalize 调用：惰性建表、补默认组、
// 校正实例 id 与组内引用，保证老档零值可直接进入新装备流程。
func (st *PlayerState) normalizeEquipState() {
	if st == nil {
		return
	}
	if st.EquipInstances == nil {
		st.EquipInstances = map[uint32]EquipInst{}
	}
	if st.EquipGroups == nil {
		st.EquipGroups = map[int32]map[uint32]bool{}
	}
	if st.EquipGroupNames == nil {
		st.EquipGroupNames = map[int32]string{}
	}
	if st.EquipCollected == nil {
		st.EquipCollected = map[int32]map[int32]bool{}
	}
	if st.EquipCollectedByDept == nil {
		st.EquipCollectedByDept = map[int32]map[string]map[int32]bool{}
	}
	if st.EquipCollectedByLevel == nil {
		st.EquipCollectedByLevel = map[int32]map[string]map[int32]bool{}
	}
	if st.EquipStrengthen == nil {
		st.EquipStrengthen = map[string]int32{}
	}
	if st.EquipBoxOpened == nil {
		st.EquipBoxOpened = map[uint32]map[string]bool{}
	}
	if st.EquipProps == nil {
		st.EquipProps = map[string]EquipPropSet{}
	}
	if st.EquipTempProps == nil {
		st.EquipTempProps = map[string]EquipPropSet{}
	}

	rules := equipcfg.EquipRulesTable()
	if rules != nil {
		for i := int32(0); i < rules.Groups.BuiltinCount; i++ {
			gid := rules.Groups.StartID + i
			if st.EquipGroups[gid] == nil {
				st.EquipGroups[gid] = map[uint32]bool{}
			}
			if st.EquipGroupNames[gid] == "" {
				st.EquipGroupNames[gid] = fmt.Sprintf("%s%d", rules.Groups.NamePrefix, i+1)
			}
		}
		if !st.equipGroupExists(rules, st.EquipCurrentGroup) {
			st.EquipCurrentGroup = rules.Groups.DefaultCurrent
		}
	}

	var maxID uint32
	for id, inst := range st.EquipInstances {
		if inst.ID == 0 {
			inst.ID = id
		}
		if inst.ID > maxID {
			maxID = inst.ID
		}
		if !st.DurabilityInited && inst.Last == 0 {
			if cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type); ok {
				inst.Last = cfg.Durability
			}
		}
		if inst.Holes == nil {
			inst.Holes = []string{}
		}
		// 镶金口径迁移：早期 Orange 存的是「次数」（上限 equip_rules 的 10），
		// 客户端界面却按 suipian_info[type].Cnt（250）显示碎片，导致 10 次就满
		// 却看不出原因。现统一为碎片数，老档按 step 还原（10 次 → 250 碎片，属性不变）。
		if step := EquipOrangeStep(inst.Type); step > 1 {
			if maxCnt := EquipOrangeMax(); maxCnt > 0 && inst.Orange > 0 && inst.Orange <= maxCnt {
				inst.Orange *= step
				if capCnt := EquipOrangeCap(inst.Type); capCnt > 0 && inst.Orange > capCnt {
					inst.Orange = capCnt
				}
			}
		}
		st.EquipInstances[id] = inst
		// 老档只有并集 EquipCollected，按当前实例补一份门派归属，
		// 让面板升级后立刻能按门派展示已有收集。
		if cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type); ok {
			st.recordCollectedDept(cfg)
			st.recordCollectedLevel(cfg)
		}
	}
	if st.NextEquipID < maxID {
		st.NextEquipID = maxID
	}

	st.migrateNewEquipItems()
	// 组内引用校正：实例不存在、重复穿戴、同部位冲突的一律从组里移除；
	// 同部位冲突保留 id 较小的一件（旧档迁移结果稳定），其余回背包。
	placed := map[uint32]bool{}
	for gid, set := range st.EquipGroups {
		ids := make([]uint32, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		usedPlace := map[int32]uint32{}
		for _, id := range ids {
			inst, ok := st.EquipInstances[id]
			if !ok || placed[id] {
				delete(set, id)
				continue
			}
			cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
			if !ok {
				delete(set, id)
				continue
			}
			if _, dup := usedPlace[cfg.PlaceIndex]; dup {
				delete(set, id)
				inst.Bag, inst.Pos = 0, 0
				bag, pos, ok := allocateEquipBagSlot(st)
				if !ok {
					log.Printf("equip2: uid=%d 背包已满，组 %d 重复部位实例 %d 暂不可见", st.UID, gid, id)
					continue
				}
				inst.Bag, inst.Pos = bag, pos
				st.EquipInstances[id] = inst
				continue
			}
			usedPlace[cfg.PlaceIndex] = id
			placed[id] = true
			inst.Bag, inst.Pos = 0, 0
			st.EquipInstances[id] = inst
		}
	}

	// 既不在组内、又不在背包（Bag=0）的实例：重新分配背包位，避免登录后不可见。
	for id, inst := range st.EquipInstances {
		if placed[id] || inst.Bag > 0 {
			continue
		}
		bag, pos, ok := allocateEquipBagSlot(st)
		if !ok {
			log.Printf("equip2: uid=%d 背包已满，实例 %d(%s) 暂不可见", st.UID, id, inst.Type)
			continue
		}
		inst.Bag, inst.Pos = bag, pos
		st.EquipInstances[id] = inst
	}
}

// equipGroupExists 判断组 id 是否已建（内置组或自定义组）。
func (st *PlayerState) equipGroupExists(rules *equipcfg.EquipRules, gid int32) bool {
	if gid <= 0 {
		return false
	}
	if _, ok := st.EquipGroups[gid]; ok {
		return true
	}
	if rules != nil {
		if gid >= rules.Groups.StartID && gid < rules.Groups.StartID+rules.Groups.BuiltinCount {
			return true
		}
	}
	return false
}

// allocateEquipBagSlot 通过统一栏位模型分配一个空位，并在 SlotIndex 里预留，
// 防止同一次流程内连续分配拿到同一个格。
func allocateEquipBagSlot(st *PlayerState) (int32, int32, bool) {
	if st == nil {
		return 0, 0, false
	}
	slot, ok := st.allocateSlot(0)
	if !ok {
		return 0, 0, false
	}
	// 占位：调用方写入实例后由 syncEquipSlot 覆盖成真实引用。
	st.SlotIndex[slot] = BagRef{Kind: BagRefEquip}
	bag, pos := st.slotToPagePos(slot)
	return bag, pos, true
}

// syncEquipSlot 把实例的 Bag/Pos 同步到 SlotIndex；Bag/Pos=0 视为移出背包。
func (st *PlayerState) syncEquipSlot(id uint32) {
	inst, ok := st.EquipInstances[id]
	if !ok {
		return
	}
	st.ensureSlotIndex()
	if inst.Bag <= 0 || inst.Pos <= 0 {
		for slot, ref := range st.SlotIndex {
			if ref.Kind == BagRefEquip && ref.InstID == id {
				delete(st.SlotIndex, slot)
			}
		}
		return
	}
	slot := st.pagePosToSlot(inst.Bag, inst.Pos)
	if slot <= 0 {
		return
	}
	st.SlotIndex[slot] = BagRef{Kind: BagRefEquip, CType: inst.Type, InstID: id}
}

// NewEquipInstance 按配置创建一件新实例（不分配 id、不入背包）。
func NewEquipInstance(typeKey string) (*EquipInst, bool) {
	cfg, ok := equipcfg.NewEquipConfigByKey(typeKey)
	if !ok {
		return nil, false
	}
	return &EquipInst{
		Type:  typeKey,
		Last:  cfg.Durability,
		Holes: []string{},
	}, true
}

// nextSharedInstanceID 让装备与普通物品共享同一实例 id 空间。
// 客户端 item_mgr 以 iItemId 为全局唯一键（net/item.lua.dec:17），
// 两套独立计数器会撞号，导致 365 的 add_item 被拒绝或覆盖。
func (st *PlayerState) nextSharedInstanceID() uint32 {
	if st.NextItemID < st.NextEquipID {
		st.NextItemID = st.NextEquipID
	}
	st.NextItemID++
	st.NextEquipID = st.NextItemID
	return st.NextItemID
}

// migrateNewEquipItems 把老档写在 Items 聚合表里的新版装备拆成实例。
// 早期版本把 newequip key 当普通物品发进 Items，导致 383/强化/镶嵌按实例 id
// 查不到装备而静默失败。这里按 count 拆实例并删除聚合记录，重复执行幂等。
func (st *PlayerState) migrateNewEquipItems() {
	for cType, count := range st.Items {
		if _, isNew := equipcfg.NewEquipConfigByKey(cType); !isNew {
			continue
		}
		if count == 0 {
			delete(st.Items, cType)
			delete(st.ItemInst, cType)
			continue
		}
		base, ok := NewEquipInstance(cType)
		if !ok {
			log.Printf("equip2: uid=%d 迁移装备 %s 失败：配置缺失，保留原数据", st.UID, cType)
			continue
		}
		ids := make([]uint32, 0, count)
		for i := uint32(0); i < count; i++ {
			inst := *base
			inst.Holes = append([]string{}, base.Holes...)
			inst.ID = st.nextSharedInstanceID()
			st.EquipInstances[inst.ID] = inst
			st.markEquipCollectedQuiet(cType)
			ids = append(ids, inst.ID)
		}
		delete(st.Items, cType)
		delete(st.ItemInst, cType)
		log.Printf("equip2: uid=%d 迁移老档装备 %s x%d -> ids=%v", st.UID, cType, count, ids)
	}
}

// GrantEquipInstance 创建实例并放入背包，同时点亮收集。
// 背包满或配置不存在时返回 ok=false。
func GrantEquipInstance(st *PlayerState, typeKey string) (*EquipInst, bool) {
	if st == nil {
		return nil, false
	}
	if st.EquipInstances == nil {
		st.EquipInstances = map[uint32]EquipInst{}
	}
	if st.EquipCollected == nil {
		st.EquipCollected = map[int32]map[int32]bool{}
	}
	inst, ok := NewEquipInstance(typeKey)
	if !ok {
		return nil, false
	}
	bag, pos, ok := allocateEquipBagSlot(st)
	if !ok {
		return nil, false
	}
	inst.ID = st.nextSharedInstanceID()
	inst.Bag, inst.Pos = bag, pos
	st.EquipInstances[inst.ID] = *inst
	st.syncEquipSlot(inst.ID)
	st.markEquipCollected(typeKey)
	out := *inst
	return &out, true
}

// EquipInstanceByID 返回实例副本。
func (st *PlayerState) EquipInstanceByID(id uint32) (EquipInst, bool) {
	if st == nil || id == 0 {
		return EquipInst{}, false
	}
	inst, ok := st.EquipInstances[id]
	return inst, ok
}

// EquipInBag 判断实例是否在背包中。
func (st *PlayerState) EquipInBag(id uint32) bool {
	inst, ok := st.EquipInstances[id]
	return ok && inst.Bag > 0
}

// markEquipCollected 记录某件装备所属套装的部位已收集（永久），并在首次点亮时
// 排入 621 通知队列（由 actor 在本轮 handler 结束后统一下发）。
func (st *PlayerState) markEquipCollected(typeKey string) bool {
	return st.markEquipCollectedInternal(typeKey, true)
}

// markEquipCollectedQuiet 与 markEquipCollected 相同，但不排队 621。
// 仅用于登录迁移等"补历史数据"场景，避免每次登录都弹收集面板。
func (st *PlayerState) markEquipCollectedQuiet(typeKey string) {
	st.markEquipCollectedInternal(typeKey, false)
}

func (st *PlayerState) markEquipCollectedInternal(typeKey string, notify bool) bool {
	cfg, ok := equipcfg.NewEquipConfigByKey(typeKey)
	if !ok || cfg.SetID == 0 || cfg.PlaceIndex == 0 {
		return false
	}
	m := st.EquipCollected[cfg.SetID]
	if m == nil {
		m = map[int32]bool{}
		st.EquipCollected[cfg.SetID] = m
	}
	if m[cfg.PlaceIndex] {
		return false
	}
	m[cfg.PlaceIndex] = true
	st.recordCollectedDept(cfg)
	st.recordCollectedLevel(cfg)
	if notify {
		st.PendingEquipCollect = append(st.PendingEquipCollect, EquipCollectNotice{
			SetID: cfg.SetID,
			Slot:  cfg.PlaceIndex,
			Dept:  cfg.Department,
		})
	}
	return true
}

// recordCollectedDept 记录某件装备在「门派」维度的收集点亮。
// 门派为空（旧装备/未配置）时跳过，不影响并集 EquipCollected。
func (st *PlayerState) recordCollectedDept(cfg *equipcfg.NewEquipConfig) {
	if st == nil || cfg == nil || cfg.SetID == 0 || cfg.PlaceIndex == 0 || cfg.Department == "" {
		return
	}
	if st.EquipCollectedByDept == nil {
		st.EquipCollectedByDept = map[int32]map[string]map[int32]bool{}
	}
	byDept := st.EquipCollectedByDept[cfg.SetID]
	if byDept == nil {
		byDept = map[string]map[int32]bool{}
		st.EquipCollectedByDept[cfg.SetID] = byDept
	}
	places := byDept[cfg.Department]
	if places == nil {
		places = map[int32]bool{}
		byDept[cfg.Department] = places
	}
	places[cfg.PlaceIndex] = true
}

// recordCollectedLevel 记录某件装备在「等级档」维度的收集点亮。
// 新版套装 100002/100003 各自覆盖 30~110 全部等级，不按等级档分开记的话，
// 70 级收一件就会把 30 级同部位一起点亮。
func (st *PlayerState) recordCollectedLevel(cfg *equipcfg.NewEquipConfig) {
	if st == nil || cfg == nil || cfg.SetID == 0 || cfg.PlaceIndex == 0 {
		return
	}
	lidx := equipcfg.CollectLevelIndex(cfg.LevelLimit)
	if lidx == 0 {
		return
	}
	if st.EquipCollectedByLevel == nil {
		st.EquipCollectedByLevel = map[int32]map[string]map[int32]bool{}
	}
	key := equipcfg.EquipCollectedLevelKey(cfg.SetID, lidx)
	byDept := st.EquipCollectedByLevel[key]
	if byDept == nil {
		byDept = map[string]map[int32]bool{}
		st.EquipCollectedByLevel[key] = byDept
	}
	dept := cfg.Department
	if dept == "" {
		dept = "通用"
	}
	places := byDept[dept]
	if places == nil {
		places = map[int32]bool{}
		byDept[dept] = places
	}
	places[cfg.PlaceIndex] = true
}

// WearEquip 把背包中的实例穿到指定组，返回被替换下来的实例 id。
// reason 是规则表里的提示文案 key（空串表示成功）。
func (st *PlayerState) WearEquip(id uint32, groupID int32) (replaced []uint32, reason string) {
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return nil, "invalidGroup"
	}
	if !st.equipGroupExists(rules, groupID) {
		return nil, "invalidGroup"
	}
	inst, ok := st.EquipInstances[id]
	if !ok || inst.Bag <= 0 {
		return nil, "notInBag"
	}
	cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
	if !ok {
		return nil, "notInBag"
	}
	if cfg.SchoolLimit != 0 && cfg.SchoolLimit != st.School {
		return nil, "wrongSchool"
	}
	if cfg.LevelLimit > 0 && uint32(cfg.LevelLimit) > st.Level {
		return nil, "levelTooLow"
	}
	if st.EquipGroups[groupID] == nil {
		st.EquipGroups[groupID] = map[uint32]bool{}
	}

	// 同部位旧装备回背包。
	for wornID := range st.EquipGroups[groupID] {
		old, ok := st.EquipInstances[wornID]
		if !ok {
			delete(st.EquipGroups[groupID], wornID)
			continue
		}
		oldCfg, ok := equipcfg.NewEquipConfigByKey(old.Type)
		if !ok || oldCfg.PlaceIndex != cfg.PlaceIndex {
			continue
		}
		bag, pos, ok := allocateEquipBagSlot(st)
		if !ok {
			return nil, "bagFull"
		}
		old.Bag, old.Pos = bag, pos
		st.EquipInstances[wornID] = old
		st.syncEquipSlot(wornID)
		delete(st.EquipGroups[groupID], wornID)
		replaced = append(replaced, wornID)
		break
	}

	inst.Bag, inst.Pos = 0, 0
	st.EquipInstances[id] = inst
	st.syncEquipSlot(id)
	st.EquipGroups[groupID][id] = true
	st.markEquipCollected(inst.Type)
	return replaced, ""
}

// isBuiltinEquipGroup 判断组 id 是否属于门派三系内置组。
func isBuiltinEquipGroup(rules *equipcfg.EquipRules, gid int32) bool {
	if rules == nil {
		return false
	}
	return gid >= rules.Groups.StartID && gid < rules.Groups.StartID+rules.Groups.BuiltinCount
}

// EquipGroupForDepartment 返回当前门派下某系别对应的内置装备组 id。
// 系别顺序以规则表 departments[门派] 为准（与客户端 DEPART_LIST 一致）；
// 空系别、"通用" 或不属于本门派三系时返回 false。
func (st *PlayerState) EquipGroupForDepartment(department string) (int32, bool) {
	if st == nil || department == "" || department == "通用" {
		return 0, false
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil || rules.Groups.BuiltinCount <= 0 {
		return 0, false
	}
	list := rules.Departments[strconv.Itoa(int(st.School))]
	for i, dep := range list {
		if dep == department {
			return rules.Groups.StartID + int32(i), true
		}
	}
	return 0, false
}

// WearEquipAuto 按装备系别穿戴：
//   - 请求组是内置三系组时，按装备 department 找到对应系别组并放入该组，
//     忽略请求组（不自动切换当前系别，方案 A）；
//   - "通用"/无系别装备、或请求的是自定义方案组时，按请求组穿戴（方案组允许混搭）。
//
// 返回实际使用的组 id，供 1651/1647 回包使用。
func (st *PlayerState) WearEquipAuto(id uint32, requestedGroup int32) (replaced []uint32, usedGroup int32, reason string) {
	usedGroup = requestedGroup
	rules := equipcfg.EquipRulesTable()
	if st == nil || rules == nil {
		return nil, requestedGroup, "invalidGroup"
	}
	if isBuiltinEquipGroup(rules, requestedGroup) {
		inst, ok := st.EquipInstances[id]
		if !ok {
			return nil, requestedGroup, "notInBag"
		}
		if cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type); ok {
			if dep := cfg.Department; dep != "" && dep != "通用" {
				gid, ok := st.EquipGroupForDepartment(dep)
				if !ok {
					return nil, requestedGroup, "wrongDepartment"
				}
				usedGroup = gid
			}
		}
	}
	replaced, reason = st.WearEquip(id, usedGroup)
	return replaced, usedGroup, reason
}

// ReconcileEquipDepartments 把内置三系组里穿错系别的装备归位（幂等）。
//
// 规则：
//   - 只处理内置组；自定义方案组允许混搭，保持原样；
//   - 已经在本系别组的装备优先保留；
//   - 归位后同部位冲突的装备回背包（背包满则记日志并尽量放回原组）。
//
// 返回是否发生了变更（调用方据此决定落盘）。
func (st *PlayerState) ReconcileEquipDepartments() bool {
	rules := equipcfg.EquipRulesTable()
	if st == nil || rules == nil || rules.Groups.BuiltinCount <= 0 {
		return false
	}
	type wornItem struct {
		id        uint32
		fromGid   int32
		targetGid int32
		correct   bool
	}
	var items []wornItem
	for i := int32(0); i < rules.Groups.BuiltinCount; i++ {
		gid := rules.Groups.StartID + i
		for _, id := range st.EquipGroupInstances(gid) {
			inst, ok := st.EquipInstances[id]
			if !ok {
				delete(st.EquipGroups[gid], id)
				continue
			}
			target, correct := gid, true
			if cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type); ok {
				if dep := cfg.Department; dep != "" && dep != "通用" {
					if tg, ok := st.EquipGroupForDepartment(dep); ok {
						target = tg
						correct = tg == gid
					}
				}
			}
			items = append(items, wornItem{id: id, fromGid: gid, targetGid: target, correct: correct})
		}
	}
	changed := false
	for _, it := range items {
		if !it.correct {
			changed = true
			break
		}
	}
	if !changed {
		return false
	}

	// 清空内置组后按「已在本组 → 目标组 → 实例 id」的稳定顺序重新放置。
	for i := int32(0); i < rules.Groups.BuiltinCount; i++ {
		gid := rules.Groups.StartID + i
		if st.EquipGroups[gid] == nil {
			st.EquipGroups[gid] = map[uint32]bool{}
			continue
		}
		for id := range st.EquipGroups[gid] {
			delete(st.EquipGroups[gid], id)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].correct != items[j].correct {
			return items[i].correct
		}
		if items[i].targetGid != items[j].targetGid {
			return items[i].targetGid < items[j].targetGid
		}
		return items[i].id < items[j].id
	})
	usedPlace := map[int32]map[int32]bool{}
	for _, it := range items {
		inst, ok := st.EquipInstances[it.id]
		if !ok {
			continue
		}
		cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
		if !ok {
			continue
		}
		if usedPlace[it.targetGid] == nil {
			usedPlace[it.targetGid] = map[int32]bool{}
		}
		if usedPlace[it.targetGid][cfg.PlaceIndex] {
			// 同组同部位冲突：后放的回背包。
			if bag, pos, ok := allocateEquipBagSlot(st); ok {
				inst.Bag, inst.Pos = bag, pos
				st.EquipInstances[it.id] = inst
				continue
			}
			log.Printf("equip2: uid=%d 背包已满，系别归位冲突实例 %d 暂放回原组", st.UID, it.id)
			inst.Bag, inst.Pos = 0, 0
			st.EquipInstances[it.id] = inst
			if st.EquipGroups[it.fromGid] == nil {
				st.EquipGroups[it.fromGid] = map[uint32]bool{}
			}
			st.EquipGroups[it.fromGid][it.id] = true
			continue
		}
		inst.Bag, inst.Pos = 0, 0
		st.EquipInstances[it.id] = inst
		if st.EquipGroups[it.targetGid] == nil {
			st.EquipGroups[it.targetGid] = map[uint32]bool{}
		}
		st.EquipGroups[it.targetGid][it.id] = true
		usedPlace[it.targetGid][cfg.PlaceIndex] = true
	}
	return true
}

// UnwieldEquip 从指定组卸下实例并放回背包。
func (st *PlayerState) UnwieldEquip(id uint32, groupID int32) (reason string) {
	if st == nil {
		return "notWorn"
	}
	set, ok := st.EquipGroups[groupID]
	if !ok || !set[id] {
		return "notWorn"
	}
	inst, ok := st.EquipInstances[id]
	if !ok {
		delete(set, id)
		return "notWorn"
	}
	bag, pos, ok := allocateEquipBagSlot(st)
	if !ok {
		return "bagFull"
	}
	inst.Bag, inst.Pos = bag, pos
	st.EquipInstances[id] = inst
	st.syncEquipSlot(id)
	delete(set, id)
	return ""
}

// EquipGroupInstances 返回组内实例 id（升序）。
func (st *PlayerState) EquipGroupInstances(groupID int32) []uint32 {
	set := st.EquipGroups[groupID]
	if len(set) == 0 {
		return nil
	}
	ids := make([]uint32, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// EquipBagInstances 返回背包中的实例 id（按实例 id 升序）。
func (st *PlayerState) EquipBagInstances() []uint32 {
	ids := make([]uint32, 0, len(st.EquipInstances))
	for id, inst := range st.EquipInstances {
		if inst.Bag > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// EquipGroupName 返回组名；未知组返回空串。
func (st *PlayerState) EquipGroupName(groupID int32) string {
	return st.EquipGroupNames[groupID]
}

// SetEquipGroupName 改组名（空名忽略）。
func (st *PlayerState) SetEquipGroupName(groupID int32, name string) bool {
	if st == nil || groupID <= 0 || name == "" {
		return false
	}
	if !st.equipGroupExists(equipcfg.EquipRulesTable(), groupID) {
		return false
	}
	if st.EquipGroupNames == nil {
		st.EquipGroupNames = map[int32]string{}
	}
	st.EquipGroupNames[groupID] = name
	return true
}

// SetEquipCurrentGroup 切换当前装备组。
func (st *PlayerState) SetEquipCurrentGroup(groupID int32) bool {
	if !st.equipGroupExists(equipcfg.EquipRulesTable(), groupID) {
		return false
	}
	st.EquipCurrentGroup = groupID
	return true
}

// EquipGroupsSorted 返回已建组 id（升序），供 1635 下发。
func (st *PlayerState) EquipGroupsSorted() []int32 {
	ids := make([]int32, 0, len(st.EquipGroups))
	for id := range st.EquipGroups {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// EquipMessage 返回规则表提示文案；未知 key 返回空串。
func EquipMessage(key string) string {
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return ""
	}
	return rules.Messages[key]
}

// EnsureEquipGemAttrs 惰性初始化装备宝石属性表。
func EnsureEquipGemAttrs(st *PlayerState) {
	if st == nil || st.EquipGemAttrs != nil {
		return
	}
	st.EquipGemAttrs = map[uint32]map[int32]GemAttr{}
}
