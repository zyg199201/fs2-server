package handlers

// equip_legacy_wield.go —— 旧版装备卸下与穿戴（由 equip_legacy.go 拆分，仅文件组织调整，语义不变）。

import (
	proto "fs2server/internal/protocol"
	"log"

	"fs2server"
)

// ---- 632/633 旧版穿戴 ----

// handleLegacyEquipUnwield 632：旧面板按 equip key 卸下当前组装备。
func handleLegacyEquipUnwield(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipUnwield, args, 1, 1) {
		return false
	}
	keys, ok := guardStringList(a, fnServerEquipUnwield, args, 0, 64)
	if !ok {
		return false
	}
	for _, key := range keys {
		if key == "" || len(key) > 64 {
			reject(a, fnServerEquipUnwield, "invalid equip key")
			return false
		}
	}
	gid := st.EquipCurrentGroup
	success := make([]interface{}, 0, len(keys))
	done := make([]uint32, 0, len(keys))
	legacyDone := make([]uint32, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		if _, isLegacy := fs2server.LegacyEquipConfigByKey(key); isLegacy {
			id, ok := st.LegacyEquipWornInstanceIDByType(key)
			if !ok {
				tipEquipLegacy(a, cfg, "notWorn")
				continue
			}
			if reason := st.LegacyUnwieldEquip(id, gid); reason != "" {
				tipEquipLegacy(a, cfg, reason)
				continue
			}
			success = append(success, key)
			legacyDone = append(legacyDone, id)
			continue
		}
		id, ok := equipWornInstanceIDByType(st, key, gid)
		if !ok {
			tipEquipLegacy(a, cfg, "notWorn")
			continue
		}
		if reason := st.UnwieldEquip(id, gid); reason != "" {
			tipEquipLegacy(a, cfg, reason)
			continue
		}
		success = append(success, key)
		done = append(done, id)
	}
	if len(success) == 0 {
		return false
	}
	sendEquip2(a, cfg, fnClientEquipUnwield, []interface{}{success})
	// 旧装备卸下也要让新版装备面板清槽，否则页签里还挂着。
	sendEquip2UnwieldMixed(a, cfg, gid, int32IDs(legacyDone))
	for _, id := range done {
		if inst, ok := st.EquipInstanceByID(id); ok {
			sendEquipInstanceAdd(a, cfg, st, inst)
		}
	}
	// 旧装备卸下后以 365 回填背包栏位。
	itemAddID := 0
	if fi := cfg.ByName("rpc_client_item_add"); fi != nil {
		itemAddID = fi.ID
	}
	for _, id := range legacyDone {
		inst, ok := st.LegacyEquipInstanceByID(id)
		if !ok || inst.Bag <= 0 || inst.Pos <= 0 {
			continue
		}
		slot := st.BagSlotOfPos(inst.Bag, inst.Pos)
		sendBagItemAdd(a, cfg, st, itemAddID, id, inst.Type, 1, slot)
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧协议卸下 keys=%v 组=%d ids=%v legacy=%v", st.UID, success, gid, done, legacyDone)
	return true
}

// handleLegacyEquipWield 633：旧面板按 equip key 穿戴背包中的同 key 最小实例。
func handleLegacyEquipWield(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if !guardArgCount(a, fnServerEquipWield, args, 1, 1) {
		return false
	}
	keys, ok := guardStringList(a, fnServerEquipWield, args, 0, 64)
	if !ok {
		return false
	}
	for _, key := range keys {
		if key == "" || len(key) > 64 {
			reject(a, fnServerEquipWield, "invalid equip key")
			return false
		}
	}
	gid := st.EquipCurrentGroup
	success := make([]interface{}, 0, len(keys))
	worn := make([]uint32, 0, len(keys))
	replaced := make([]uint32, 0)
	legacyWorn := make([]uint32, 0, len(keys))
	legacyReplaced := make([]uint32, 0)
	wornByGroup := map[int32][]uint32{}
	replacedByGroup := map[int32][]uint32{}
	legacyWornByGroup := map[int32][]uint32{}
	legacyReplacedByGroup := map[int32][]uint32{}
	routed := false
	for _, key := range keys {
		if key == "" {
			continue
		}
		if _, isLegacy := fs2server.LegacyEquipConfigByKey(key); isLegacy {
			id, ok := st.LegacyEquipBagInstanceIDByType(key)
			if !ok {
				if st.LegacyEquipOwned(key) {
					tipEquipLegacy(a, cfg, "notInBag")
				} else {
					tipEquipLegacy(a, cfg, "equipNotOwned")
				}
				continue
			}
			oldIDs, usedGid, reason := st.LegacyWieldEquip(id, gid)
			if reason != "" {
				tipEquipLegacy(a, cfg, reason)
				continue
			}
			if usedGid != gid {
				routed = true
			}
			success = append(success, key)
			legacyWorn = append(legacyWorn, id)
			legacyWornByGroup[usedGid] = append(legacyWornByGroup[usedGid], id)
			legacyReplaced = append(legacyReplaced, oldIDs...)
			legacyReplacedByGroup[usedGid] = append(legacyReplacedByGroup[usedGid], oldIDs...)
			continue
		}
		id, ok := equipBagInstanceIDByType(st, key)
		if !ok {
			if _, exists := equipAnyInstanceIDByType(st, key); exists {
				tipEquipLegacy(a, cfg, "notInBag")
			} else {
				tipEquipLegacy(a, cfg, "equipNotOwned")
			}
			continue
		}
		oldIDs, usedGid, reason := st.WearEquipAuto(id, gid)
		if reason != "" {
			tipEquipLegacy(a, cfg, reason)
			continue
		}
		if usedGid != gid {
			routed = true
		}
		success = append(success, key)
		worn = append(worn, id)
		replaced = append(replaced, oldIDs...)
		wornByGroup[usedGid] = append(wornByGroup[usedGid], id)
		replacedByGroup[usedGid] = append(replacedByGroup[usedGid], oldIDs...)
	}
	if len(success) == 0 {
		return false
	}
	// 方案 A：跨系别装备归入对应系别组，当前系别不变，只提示玩家去对应页签查看。
	if routed {
		tipEquipLegacy(a, cfg, "departmentRouted")
	}
	sendEquip2(a, cfg, fnClientEquipWield, []interface{}{success})
	// 穿戴成功后从客户端背包删除对应物品。
	for _, id := range worn {
		sendItemDel(a, cfg, id)
	}
	for _, id := range legacyWorn {
		sendItemDel(a, cfg, id)
	}
	// 同步新版装备组的穿戴/替换数据，保证切换到对应系别页签能直接看到装备。
	for usedGid, ids := range wornByGroup {
		if oldIDs := replacedByGroup[usedGid]; len(oldIDs) > 0 {
			sendEquip2(a, cfg, fnClientEquip2Unwield, []interface{}{int32IDs(oldIDs), usedGid})
		}
		sendEquip2Wield(a, cfg, st, usedGid, int32IDs(ids))
	}
	// 旧装备只发了 612，新版装备面板（equip_data_mgr）不认，必须补 1651 才会进槽位。
	for usedGid, ids := range legacyWornByGroup {
		sendEquip2UnwieldMixed(a, cfg, usedGid, int32IDs(legacyReplacedByGroup[usedGid]))
		sendEquip2WieldMixed(a, cfg, st, usedGid, int32IDs(ids))
	}
	for _, id := range replaced {
		if inst, ok := st.EquipInstanceByID(id); ok {
			sendEquipInstanceAdd(a, cfg, st, inst)
		}
	}
	// 旧装备同部位替换：被替换件以 365 回填背包。
	itemAddID := 0
	if fi := cfg.ByName("rpc_client_item_add"); fi != nil {
		itemAddID = fi.ID
	}
	for _, id := range legacyReplaced {
		inst, ok := st.LegacyEquipInstanceByID(id)
		if !ok || inst.Bag <= 0 || inst.Pos <= 0 {
			continue
		}
		slot := st.BagSlotOfPos(inst.Bag, inst.Pos)
		sendBagItemAdd(a, cfg, st, itemAddID, id, inst.Type, 1, slot)
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧协议穿戴 keys=%v 请求组=%d 分组=%v 替换=%v legacy换=%v",
		st.UID, success, gid, wornByGroup, replaced, legacyReplaced)
	return true
}

// RegisterLegacyEquipHandlers 注册 P7 旧装备协议。
func RegisterLegacyEquipHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("equip_legacy: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}

	reg(fnServerEquipStrengthen, handleEquipStrengthenQuery)
	reg(fnServerEquipStrenghten, handleEquipStrengthen)
	reg(fnServerMaterialDegrade, handleMaterialDegrade)
	reg(fnServerMaterialUpgrade, handleMaterialUpgrade)

	reg(fnServerEquipOpen, handleEquipOpen)
	reg(fnServerEquipSplit, handleEquipSplit)
	reg(fnServerEquipRonglian, handleEquipRonglian)
	reg(fnServerRequireEquipTempPr, handleRequireEquipTempProp)
	reg(fnServerReplaceEquipProp, handleReplaceEquipProp)

	// 632/633 旧版穿脱：仅做 key → 实例 id 翻译，复用新版穿戴/卸下逻辑。
	reg(fnServerEquipUnwield, handleLegacyEquipUnwield)
	reg(fnServerEquipWield, handleLegacyEquipWield)

	// 622 一键穿戴由客户端旧面板自行挑选装备并逐件发 633；
	// 新版面板不展示该按钮，这里保持无操作，避免重复穿戴。
	reg(fnServerAutoEquip, func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		return false
	})
	// 1035-1038 打造炉依赖客户端缺失的打造任务模块，保留关炉空实现。
	reg(fnServerEquipStoveDoAction, closeStove)
}

// TryWieldLegacyEquip 旧装备（GE/BE/PE/OE/BT/PT）在背包里右键「使用」（383）即穿戴。
//
// 为什么单独一条：383 的使用链路先走 TryWieldEquip，它用 EquipInBag 查新版
// EquipInstances；旧装备实例在 LegacyEquipInstances，永远查不到，右键使用恒无反应。
// 这里补一条 legacy 分支，实例不存在/不在背包时返回 false，让调用方继续走后续规则。
func TryWieldLegacyEquip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, itemID uint32) bool {
	if a == nil || a.State == nil || cfg == nil || itemID == 0 {
		return false
	}
	st := a.State
	inst, ok := st.LegacyEquipInstanceByID(itemID)
	if !ok || inst.Bag <= 0 || inst.Pos <= 0 {
		return false
	}
	if _, isLegacy := fs2server.LegacyEquipConfigByKey(inst.Type); !isLegacy {
		return false
	}
	gid := st.EquipCurrentGroup
	oldIDs, usedGid, reason := st.LegacyWieldEquip(itemID, gid)
	if reason != "" {
		itemUseTip(a, cfg, fs2server.EquipMessage(reason))
		return true
	}
	if usedGid != gid {
		itemUseTip(a, cfg, fs2server.EquipMessage("departmentRouted"))
	}

	sendEquip2(a, cfg, fnClientEquipWield, []interface{}{[]interface{}{inst.Type}})
	// 新版装备面板用 equip_data_mgr 填槽，只认 1651，612 不够。
	sendEquip2UnwieldMixed(a, cfg, usedGid, int32IDs(oldIDs))
	sendEquip2WieldMixed(a, cfg, st, usedGid, []int32{int32(itemID)})
	// 穿上后从客户端背包删除该件，否则包裹里仍显示。
	sendItemDel(a, cfg, itemID)
	// 同部位被替换下来的旧装备以 365 回填背包。
	itemAddID := 0
	if fi := cfg.ByName("rpc_client_item_add"); fi != nil {
		itemAddID = fi.ID
	}
	for _, id := range oldIDs {
		old, ok := st.LegacyEquipInstanceByID(id)
		if !ok || old.Bag <= 0 || old.Pos <= 0 {
			continue
		}
		slot := st.BagSlotOfPos(old.Bag, old.Pos)
		sendBagItemAdd(a, cfg, st, itemAddID, id, old.Type, 1, slot)
	}
	sendEquipAttrs(a, st)
	log.Printf("equip2: uid=%d 旧装备右键穿戴 %d(%s) 请求组=%d 实际组=%d 替换=%v",
		st.UID, itemID, inst.Type, gid, usedGid, oldIDs)
	SaveAfter(a)
	return true
}
