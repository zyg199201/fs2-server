package handlers

// bag_replay.go —— 登录背包回放（374 + 365）。
//
// 客户端 item_mgr 不读存档，只认 365/366/367；栏位模型上线后还依赖 374 决定
// 背包显示几页。回放顺序固定为：
//   374 格数 → 普通堆叠（按栏位升序）→ 宝石（按栏位升序）→ 新版装备（由
//   ReplayEquipInstances 紧随其后按栏位升序回放，并补 1634/1635）。
// 同一账号重复登录栏位必须稳定，因此这里一律使用 NormalizeBag 分配的 Slot，
// 不再自行递增位号。

import (
	"sort"

	"fs2server"
	"fs2server/proto"
)

// ReplayBag 登录回放背包：先下发 374，再按栏位升序回放普通堆与宝石。
// 新版装备由 ReplayEquipInstances 回放，避免两处重复下发同一 item id。
func ReplayBag(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	// 幂等：登录链路可能已 Normalize 过，这里再保证一次栏位完整。
	st.NormalizeBag()
	sendBagSize(a, cfg, st)

	fi := cfg.ByName("rpc_client_item_add")
	if fi == nil {
		return
	}

	stacks := make([]fs2server.BagStack, len(st.BagStacks))
	copy(stacks, st.BagStacks)
	sort.Slice(stacks, func(i, j int) bool { return stacks[i].Slot < stacks[j].Slot })
	for _, stack := range stacks {
		if stack.Slot <= 0 || stack.Amount == 0 {
			continue
		}
		sendBagItemAdd(a, cfg, st, fi.ID, stack.InstID, stack.CType, stack.Amount, stack.Slot)
	}

	gemIDs := make([]uint32, 0, len(st.GemItems))
	for id := range st.GemItems {
		gemIDs = append(gemIDs, id)
	}
	sort.Slice(gemIDs, func(i, j int) bool {
		return st.GemSlots[gemIDs[i]] < st.GemSlots[gemIDs[j]]
	})
	for _, id := range gemIDs {
		cType := st.GemItems[id]
		slot := st.GemSlots[id]
		if cType == "" || slot <= 0 {
			continue
		}
		sendBagItemAdd(a, cfg, st, fi.ID, id, cType, 1, slot)
	}

	// 后续在线发放沿用旧游标；抬到当前最大栏位，避免与回放栏位重叠。
	maxSlot := int32(0)
	for slot := range st.SlotIndex {
		if slot > maxSlot {
			maxSlot = slot
		}
	}
	if int32(st.ItemPosSeq) < maxSlot {
		st.ItemPosSeq = uint32(maxSlot)
	}
}

// sendBagSize 下发 374 rpc_client_itembag_size(iBag=1, iSize=BagSize)。
func sendBagSize(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	if cfg == nil || st == nil {
		return
	}
	fi := cfg.ByName("rpc_client_itembag_size")
	if fi == nil {
		return
	}
	_ = Send(a, cfg, fi.ID, []interface{}{int32(1), st.BagSize})
}

// sendBagItemAdd 以 365 把一件物品放到指定栏位。
func sendBagItemAdd(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState,
	fnID int, instID uint32, cType string, amount uint32, slot int32) {
	if cfg == nil || st == nil || instID == 0 || cType == "" || slot <= 0 {
		return
	}
	bag, pos := st.BagPagePos(slot)
	if bag <= 0 || pos <= 0 {
		return
	}
	_ = Send(a, cfg, fnID, []interface{}{
		map[string]interface{}{
			"posinfo": map[string]interface{}{"iBag": bag, "iPos": pos},
			"iteminfo": map[string]interface{}{
				"iItemId":   int32(instID),
				"cType":     cType,
				"iAmount":   int32(amount),
				"iLockType": int32(st.ItemLocks[instID]),
				"iOwner":    int32(st.UID),
			},
		},
	})
}
