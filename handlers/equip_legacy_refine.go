package handlers

// equip_legacy_refine.go —— 旧装备熔炼属性/替换/宝盒相关协议（由 equip_legacy.go 按声明边界拆分，语义不变）。

import (
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"math/rand"
	"strconv"

	"fs2server"
)

// ---- 628/640/641 熔炼属性 ----

func equipPropToWire(set fs2server.EquipPropSet) ([]interface{}, []interface{}) {
	fix := make([]interface{}, 0, len(set.Fix))
	for _, p := range set.Fix {
		fix = append(fix, map[string]interface{}{
			"key":   p.Key,
			"value": p.Value,
			"grow":  p.Grow,
		})
	}
	add := make([]interface{}, 0, len(set.Add))
	for _, s := range set.Add {
		add = append(add, s)
	}
	return fix, add
}

func sendEquipTempPropSet(a *fs2server.PlayerActor, cfg *proto.RpcConfig, equipID string, set fs2server.EquipPropSet, isOrg int32) {
	fix, add := equipPropToWire(set)
	sendEquip2(a, cfg, fnClientEquipTempProp, []interface{}{equipID, fix, add, isOrg})
}

func sendEquipPropSet(a *fs2server.PlayerActor, cfg *proto.RpcConfig, equipID string, set fs2server.EquipPropSet) {
	fix, add := equipPropToWire(set)
	sendEquip2(a, cfg, fnClientEquipProp, []interface{}{equipID, fix, add})
}

func ensureLegacyRefineMaps(st *fs2server.PlayerState) {
	fs2server.EnsureEquipProps(st)
	fs2server.EnsureEquipTempProps(st)
}

func generateRefineSet(rules *equipcfg.EquipRules, prev fs2server.EquipPropSet, lock1, lock2 int32) fs2server.EquipPropSet {
	ref := rules.Legacy.Refine
	locked := map[int32]fs2server.EquipPropValue{}
	for _, idx := range []int32{lock1, lock2} {
		if idx > 0 && int(idx) <= len(prev.Fix) {
			locked[idx] = prev.Fix[idx-1]
		}
	}
	n := int(ref.AttrCountMin)
	if ref.AttrCountMax > ref.AttrCountMin {
		n += rand.Intn(int(ref.AttrCountMax-ref.AttrCountMin) + 1)
	}

	perm := rand.Perm(len(ref.AttrPool))
	poolPos := 0
	used := map[int32]bool{}
	out := make([]fs2server.EquipPropValue, 0, n)
	for pos := 1; pos <= n; pos++ {
		if v, ok := locked[int32(pos)]; ok {
			out = append(out, v)
			used[v.Key] = true
			continue
		}
		var pick *equipcfg.EquipLegacyRefineAttr
		for poolPos < len(perm) {
			p := &ref.AttrPool[perm[poolPos]]
			poolPos++
			if !used[p.Key] {
				pick = p
				break
			}
		}
		if pick == nil {
			pick = &ref.AttrPool[perm[pos%len(perm)]]
		}
		used[pick.Key] = true
		value := pick.Min
		if pick.Max > pick.Min {
			value += rand.Int63n(pick.Max - pick.Min + 1)
		}
		out = append(out, fs2server.EquipPropValue{Key: pick.Key, Value: int32(value), Grow: pick.Grow})
	}
	// 锁定位置超出本次生成数量时补回，避免锁定属性被吞掉。
	for pos := len(out) + 1; pos <= len(prev.Fix); pos++ {
		if v, ok := locked[int32(pos)]; ok {
			out = append(out, v)
		}
	}
	return fs2server.EquipPropSet{Fix: out, Add: []string{}}
}

// equipPropKeyFor 返回该型号装备当前操作实例的熔炼记录键：
// 有实例就用实例键（i<id>），找不到实例才回退类型键（老档兼容）。
func equipPropKeyFor(st *fs2server.PlayerState, equipID string) string {
	if inst, ok := fs2server.LegacyPickInstByType(st, equipID); ok {
		return fs2server.LegacyInstKey(inst.ID)
	}
	return equipID
}

func ensureEquipProps(st *fs2server.PlayerState, equipID string, rules *equipcfg.EquipRules) (fs2server.EquipPropSet, string) {
	ensureLegacyRefineMaps(st)
	key := equipPropKeyFor(st, equipID)
	if set, ok := st.EquipProps[key]; ok && len(set.Fix) > 0 {
		return set, key
	}
	// 老档把记录挂在类型键上，先原样搬一份到实例键，避免重铸丢属性。
	if inst, ok := fs2server.LegacyPickInstByType(st, equipID); ok {
		if old, ok := st.EquipProps[inst.Type]; ok && len(old.Fix) > 0 {
			st.EquipProps[key] = old
			return old, key
		}
	}
	set := generateRefineSet(rules, fs2server.EquipPropSet{}, -1, -1)
	st.EquipProps[key] = set
	return set, key
}

func handleRequireEquipTempProp(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerRequireEquipTempPr, args, 1, 1) {
		return false
	}
	equipID, ok := guardString(a, fnServerRequireEquipTempPr, args, 0, 64, false)
	if !ok {
		return false
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return false
	}
	if !st.LegacyEquipOwned(equipID) {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	set, _ := ensureEquipProps(st, equipID, rules)
	sendEquipTempPropSet(a, cfg, equipID, set, 1)
	return true
}

func handleEquipRonglian(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipRonglian, args, 3, 3) {
		return false
	}
	equipID, ok := guardString(a, fnServerEquipRonglian, args, 0, 64, false)
	if !ok {
		return false
	}
	lock1, ok := guardInt32(a, fnServerEquipRonglian, args, 1, -1, 64)
	if !ok {
		return false
	}
	lock2, ok := guardInt32(a, fnServerEquipRonglian, args, 2, -1, 64)
	if !ok {
		return false
	}
	equipCfg, ok := fs2server.LegacyEquipConfigByKey(equipID)
	if !ok || !st.LegacyEquipOwned(equipID) {
		tipEquipLegacy(a, cfg, "equipNotOwned")
		return false
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return false
	}
	if !allowDebounce(a, "equip.ronglian") {
		return true
	}
	ref := rules.Legacy.Refine
	locks := int32(0)
	for _, idx := range []int32{lock1, lock2} {
		if idx > 0 {
			locks++
		}
	}
	if locks > ref.MaxLock {
		tipEquipLegacy(a, cfg, "refineLockTooMany")
		return false
	}
	jingjie := fs2server.LegacyJingjieByLevel(equipCfg.LevelLimit)
	fragments := ref.FragmentByJingjie[strconv.Itoa(int(jingjie))]
	if len(fragments) == 0 {
		tipEquipLegacy(a, cfg, "legacyNotConfigured")
		return false
	}
	fragNeed := int64(1)
	if int(locks) < len(ref.LockExtra) {
		fragNeed += ref.LockExtra[locks]
	}
	fragID := ""
	for _, id := range fragments {
		if st.Items[id] >= uint32(fragNeed) {
			fragID = id
			break
		}
	}
	if fragID == "" {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		sendMaterialCount(a, cfg, st, append(fragments, ref.StoneType))
		return false
	}
	if ref.StoneCount > 0 && st.Items[ref.StoneType] < uint32(ref.StoneCount) {
		tipEquipLegacy(a, cfg, "materialNotEnough")
		sendMaterialCount(a, cfg, st, []string{ref.StoneType})
		return false
	}
	if !consumeItemCount(a, cfg, fragID, uint32(fragNeed)) {
		return false
	}
	if ref.StoneCount > 0 && !consumeItemCount(a, cfg, ref.StoneType, uint32(ref.StoneCount)) {
		return false
	}

	prev, propKey := ensureEquipProps(st, equipID, rules)
	next := generateRefineSet(rules, prev, lock1, lock2)
	st.EquipTempProps[propKey] = next
	sendEquipTempPropSet(a, cfg, equipID, next, 0)
	sendMaterialCount(a, cfg, st, []string{fragID, ref.StoneType})
	tipEquipLegacy(a, cfg, "refineDone")
	log.Printf("equip_legacy: uid=%d 熔炼 equip=%s locks=%d frag=%s x%d stone=%d",
		st.UID, equipID, locks, fragID, fragNeed, ref.StoneCount)
	return true
}

func handleReplaceEquipProp(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerReplaceEquipProp, args, 1, 1) {
		return false
	}
	equipID, ok := guardString(a, fnServerReplaceEquipProp, args, 0, 64, false)
	if !ok {
		return false
	}
	ensureLegacyRefineMaps(st)
	propKey := equipPropKeyFor(st, equipID)
	temp, ok := st.EquipTempProps[propKey]
	if !ok || len(temp.Fix) == 0 {
		// 老档兜底：临时属性还挂在类型键上。
		temp, ok = st.EquipTempProps[equipID]
	}
	if !ok || len(temp.Fix) == 0 {
		tipEquipLegacy(a, cfg, "refineNoTemp")
		return false
	}
	st.EquipProps[propKey] = temp
	delete(st.EquipTempProps, propKey)
	delete(st.EquipTempProps, equipID)
	sendEquipPropSet(a, cfg, equipID, temp)
	tipEquipLegacy(a, cfg, "refineSuccess")
	return true
}

func closeStove(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	sendEquip2(a, cfg, fnClientEquipCloseStove, []interface{}{})
	return false
}
