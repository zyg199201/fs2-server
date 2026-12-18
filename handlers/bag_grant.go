package handlers

// bag_grant.go —— 统一物品发放/消耗入口。
//
// 所有发放先校验空位再写入，避免“扣了钱没发货”或“发了一半”；所有消耗按
// 栏位顺序扣减，逐堆回 366、清零回 367。宝石/新版装备自动分流到各自的
// 实例存储，普通物品进入 BagStacks。

import (
	"fmt"
	itembag "fs2server/internal/bag"
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"sort"

	"fs2server"
)

// GrantItem 发放物品：普通物品优先并入未满同类堆，其次新建堆；
// 宝石按颗建实例，新版装备按件建实例。空位不足时整体失败，不产生半发放。
func GrantItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, amount uint32) error {
	if a == nil || a.State == nil || cfg == nil || cType == "" || amount == 0 {
		return nil
	}
	st := a.State
	// 新版装备：不进普通堆叠。
	if _, isEquip := equipcfg.NewEquipConfigByKey(cType); isEquip {
		inst, ok := fs2server.GrantEquipInstance(st, cType)
		if !ok {
			return fmt.Errorf("装备背包已满或配置缺失: %s", cType)
		}
		sendEquipInstanceAdd(a, cfg, st, *inst)
		return nil
	}
	// 宝石独立实例。
	if IsGemType(cType) {
		return GrantGemItem(a, cfg, cType, amount)
	}
	// 旧装备（GE/BE/PE/OE/BT/PT）：按件建独立实例，不进普通堆叠。
	if _, isLegacy := fs2server.LegacyEquipConfigByKey(cType); isLegacy {
		ids, ok := st.LegacyGrantEquipInstance(cType, int(amount))
		if !ok {
			return fmt.Errorf("装备背包已满或配置缺失: %s", cType)
		}
		fi := cfg.ByName("rpc_client_item_add")
		if fi == nil {
			return fmt.Errorf("rpc.cfg 缺 rpc_client_item_add")
		}
		for _, id := range ids {
			inst, ok := st.LegacyEquipInstanceByID(id)
			if !ok || inst.Bag <= 0 || inst.Pos <= 0 {
				continue
			}
			slot := st.BagSlotOfPos(inst.Bag, inst.Pos)
			sendBagItemAdd(a, cfg, st, fi.ID, id, cType, 1, slot)
		}
		return nil
	}

	st.NormalizeBag()
	max := itembag.ItemMaxStack(cType)
	if max == 0 {
		max = 1
	}

	// 先算需要的新堆数量，空位不足时直接失败，不修改任何状态。
	mergeCap := uint32(0)
	for i := range st.BagStacks {
		stack := &st.BagStacks[i]
		if stack.CType != cType || stack.Amount >= max {
			continue
		}
		mergeCap += max - stack.Amount
	}
	var newStacks int32
	if amount > mergeCap {
		left := amount - mergeCap
		newStacks = int32((left + max - 1) / max)
	}
	if newStacks > 0 && !st.HasFreeSlots(newStacks) {
		return fmt.Errorf("背包已满，无法发放 %s x%d", cType, amount)
	}

	fi365 := cfg.ByName("rpc_client_item_add")
	if fi365 == nil {
		return fmt.Errorf("rpc.cfg 缺 rpc_client_item_add")
	}
	remaining := amount
	// 并入未满堆：按栏位顺序，便于客户端看到稳定的数量变化。
	order := make([]int, 0, len(st.BagStacks))
	for i := range st.BagStacks {
		order = append(order, i)
	}
	sort.Slice(order, func(i, j int) bool {
		return st.BagStacks[order[i]].Slot < st.BagStacks[order[j]].Slot
	})
	for _, i := range order {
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
		sendItemAmount(a, cfg, stack.InstID, stack.Amount)
	}
	// 新建堆。
	for remaining > 0 {
		slot, ok := st.AllocateSlot(0)
		if !ok {
			// 理论上前面已校验；兜底回滚已发数量不做，只记录并返回错误。
			log.Printf("bag: uid=%d 发放 %s 时分配栏位失败", st.UID, cType)
			st.SyncItemTotals()
			return fmt.Errorf("背包已满，无法发放 %s", cType)
		}
		n := remaining
		if n > max {
			n = max
		}
		instID := st.NewBagInstanceID()
		fs2server.AppendBagStack(st, fs2server.BagStack{
			InstID: instID,
			CType:  cType,
			Amount: n,
			Slot:   slot,
		})
		st.SlotIndex[slot] = fs2server.BagRef{Kind: fs2server.BagRefStack, CType: cType, InstID: instID}
		bag, pos := st.BagPagePos(slot)
		_ = Send(a, cfg, fi365.ID, []interface{}{
			map[string]interface{}{
				"posinfo": map[string]interface{}{"iBag": bag, "iPos": pos},
				"iteminfo": map[string]interface{}{
					"iItemId":   int32(instID),
					"cType":     cType,
					"iAmount":   int32(n),
					"iLockType": int32(st.ItemLocks[instID]),
					"iOwner":    int32(st.UID),
				},
			},
		})
		remaining -= n
	}
	st.SyncItemTotals()
	return nil
}

// ConsumeItem 按 cType 扣减普通物品；数量不足返回错误且不修改状态。
// 扣减顺序：slot 最小的堆优先。需要「扣玩家点的那格」时用 ConsumeItemPrefer。
func ConsumeItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, amount uint32) error {
	return ConsumeItemPrefer(a, cfg, cType, amount, 0)
}

// ConsumeItemPrefer 同 ConsumeItem，但 preferInstID>0 且对应堆属于 cType 时
// **优先扣玩家点的那格**：383 的 instID 就是玩家右键的格子，扣别格会让客户端
// 收到的 367/366 与玩家操作错位（点 A 格却删 B 格，加重「卡卡的、点不动」的体感）。
// prefer 堆不够扣时余量回退按 slot 顺序；preferInstID 无效则行为与 ConsumeItem 一致。
func ConsumeItemPrefer(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, amount uint32, preferInstID uint32) error {
	if a == nil || a.State == nil || cType == "" || amount == 0 {
		return nil
	}
	st := a.State
	st.NormalizeBag()
	var total uint32
	for _, stack := range st.BagStacks {
		if stack.CType == cType {
			total += stack.Amount
		}
	}
	if total < amount {
		return fmt.Errorf("物品不足: %s 需要 %d 现有 %d", cType, amount, total)
	}
	remaining := amount
	for remaining > 0 {
		idx := -1
		// 优先玩家点的那格（只对 cType 匹配且有余量的堆生效，只优一次——
		// prefer 堆扣完后回到 slot 顺序，避免同一堆被重复优先）。
		if preferInstID > 0 {
			for i := range st.BagStacks {
				stack := st.BagStacks[i]
				if stack.InstID == preferInstID && stack.CType == cType && stack.Amount > 0 {
					idx = i
					break
				}
			}
			preferInstID = 0 // 只优先一次
		}
		if idx == -1 {
			for i := range st.BagStacks {
				stack := st.BagStacks[i]
				if stack.CType != cType || stack.Amount == 0 {
					continue
				}
				if idx == -1 || stack.Slot < st.BagStacks[idx].Slot {
					idx = i
				}
			}
		}
		if idx == -1 {
			break
		}
		stack := &st.BagStacks[idx]
		if stack.Amount <= remaining {
			remaining -= stack.Amount
			sendItemDel(a, cfg, stack.InstID)
			st.FreeSlot(stack.Slot)
			fs2server.RemoveBagStackAt(st, idx)
			continue
		}
		stack.Amount -= remaining
		remaining = 0
		sendItemAmount(a, cfg, stack.InstID, stack.Amount)
	}
	st.SyncItemTotals()
	return nil
}

// ConsumeInst 按实例 id 扣减（普通堆 / 宝石 / 背包中的新版装备）。
func ConsumeInst(a *fs2server.PlayerActor, cfg *proto.RpcConfig, instID uint32, amount uint32) error {
	if a == nil || a.State == nil || instID == 0 || amount == 0 {
		return nil
	}
	st := a.State
	st.NormalizeBag()
	if stack := st.FindStack(instID); stack != nil {
		if stack.Amount < amount {
			return fmt.Errorf("物品数量不足: inst=%d 需要 %d 现有 %d", instID, amount, stack.Amount)
		}
		stack.Amount -= amount
		if stack.Amount == 0 {
			slot := stack.Slot
			sendItemDel(a, cfg, instID)
			st.FreeSlot(slot)
			for i := range st.BagStacks {
				if st.BagStacks[i].InstID == instID {
					fs2server.RemoveBagStackAt(st, i)
					break
				}
			}
		} else {
			sendItemAmount(a, cfg, instID, stack.Amount)
		}
		st.SyncItemTotals()
		return nil
	}
	if cType, ok := st.GemItems[instID]; ok && cType != "" {
		if amount != 1 {
			return fmt.Errorf("宝石实例不可拆分扣减: inst=%d amount=%d", instID, amount)
		}
		slot := st.GemSlots[instID]
		delete(st.GemItems, instID)
		delete(st.GemSlots, instID)
		if slot > 0 {
			st.FreeSlot(slot)
		}
		sendItemDel(a, cfg, instID)
		return nil
	}
	if inst, ok := st.EquipInstances[instID]; ok {
		if inst.Bag <= 0 {
			return fmt.Errorf("装备不在背包中: inst=%d", instID)
		}
		slot := st.BagSlotOfPos(inst.Bag, inst.Pos)
		delete(st.EquipInstances, instID)
		if slot > 0 {
			st.FreeSlot(slot)
		}
		sendItemDel(a, cfg, instID)
		return nil
	}
	if _, ok := st.LegacyEquipInstances[instID]; ok {
		// v1 无销毁路径：旧装备实例不允许通过通用消耗删除（丢弃/出售防御性拒绝）。
		return fmt.Errorf("旧装备实例不可通过通用消耗删除: inst=%d", instID)
	}
	return fmt.Errorf("物品不存在: inst=%d", instID)
}

// sendItemAmount 以 366 刷新客户端某实例的数量。
func sendItemAmount(a *fs2server.PlayerActor, cfg *proto.RpcConfig, instID uint32, amount uint32) {
	if cfg == nil || instID == 0 {
		return
	}
	if fi := cfg.ByName("rpc_client_item_amount"); fi != nil {
		_ = Send(a, cfg, fi.ID, []interface{}{int32(instID), int32(amount)})
	}
}
