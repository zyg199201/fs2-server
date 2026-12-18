package handlers

// gem_items.go —— 宝石独立实例的发放与消耗。
//
// 宝石（info_gem_item.gem == 1）iMaxAmount=1，每颗必须有独立 item id，
// 客户端合成面板才能在同一列表中选中三个不同 id。实例存 PlayerState.GemItems
// （itemId → cType），实例属性存 PlayerState.GemAttrs（itemId → GemAttr）；
// 矿石（gem == 0）仍走 Items 堆叠。
//
// 与普通物品共用 NextItemID / ItemPosSeq，保证 365 的 iItemId 与栏位不冲突。

import (
	"fmt"
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

// IsGemType 判断 cType 是否是可独立成颗的宝石（不是矿石）。
func IsGemType(cType string) bool {
	item, ok := fs2server.EquipGemItem(cType)
	return ok && item.Gem == 1
}

// GemItemByID 按实例 id 查宝石 cType。
func GemItemByID(st *fs2server.PlayerState, itemID uint32) (string, bool) {
	if st == nil || itemID == 0 {
		return "", false
	}
	cType, ok := st.GemItems[itemID]
	return cType, ok && cType != ""
}

// grantGemOne 生成一颗宝石实例并发 365；attr 为空时随机补齐。
func grantGemOne(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, attr fs2server.GemAttr) error {
	st := a.State
	slot, ok := st.AllocateSlot(0)
	if !ok {
		return fmt.Errorf("背包已满，无法发放宝石 %s", cType)
	}
	if attr.AttrID == "" {
		if rolled, ok := fs2server.RandomGemAttr(cType); ok {
			attr = rolled
		}
	}
	instID := st.NewBagInstanceID()
	st.GemItems[instID] = cType
	st.GemSlots[instID] = slot
	if attr.AttrID != "" {
		fs2server.EnsureGemAttrs(st)
		st.GemAttrs[instID] = attr
	}
	st.SlotIndex[slot] = fs2server.BagRef{Kind: fs2server.BagRefGem, CType: cType, InstID: instID}
	bag, pos := st.BagPagePos(slot)
	err := Send(a, cfg, cfg.ByName("rpc_client_item_add").ID, []interface{}{
		map[string]interface{}{
			"posinfo": map[string]interface{}{"iBag": bag, "iPos": pos},
			"iteminfo": map[string]interface{}{
				"iItemId":   int32(instID),
				"cType":     cType,
				"iAmount":   int32(1),
				"iLockType": int32(st.ItemLocks[instID]),
				"iOwner":    int32(st.UID),
			},
		},
	})
	return err
}

// GrantGemItem 生成 count 颗独立宝石实例，每颗随机属性并发一条 365。
// 先整体校验空位，避免发到一半背包满。
func GrantGemItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, count uint32) error {
	if a == nil || a.State == nil || cfg == nil || cType == "" || count == 0 {
		return nil
	}
	st := a.State
	st.NormalizeBag()
	if !st.HasFreeSlots(int32(count)) {
		return fmt.Errorf("背包已满，无法发放宝石 %s x%d", cType, count)
	}
	if cfg.ByName("rpc_client_item_add") == nil {
		return fmt.Errorf("rpc.cfg 缺 rpc_client_item_add")
	}
	for i := uint32(0); i < count; i++ {
		if err := grantGemOne(a, cfg, cType, fs2server.GemAttr{}); err != nil {
			return err
		}
	}
	log.Printf("gem: uid=%d 发放宝石 %s x%d", st.UID, cType, count)
	return nil
}

// GrantGemItemWithAttr 发放一颗带指定属性的宝石（合成锁定继承/摘除回包）。
func GrantGemItemWithAttr(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, attr fs2server.GemAttr) error {
	if a == nil || a.State == nil || cfg == nil || cType == "" {
		return nil
	}
	a.State.NormalizeBag()
	if !a.State.HasFreeSlots(1) {
		return fmt.Errorf("背包已满，无法发放宝石 %s", cType)
	}
	if cfg.ByName("rpc_client_item_add") == nil {
		return fmt.Errorf("rpc.cfg 缺 rpc_client_item_add")
	}
	return grantGemOne(a, cfg, cType, attr)
}

// ConsumeGemItem 删除一颗宝石实例并发 367；返回被删除的 cType。
func ConsumeGemItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, itemID uint32) (string, bool) {
	if a == nil || a.State == nil {
		return "", false
	}
	st := a.State
	cType, ok := st.GemItems[itemID]
	if !ok || cType == "" {
		return "", false
	}
	slot := st.GemSlots[itemID]
	delete(st.GemItems, itemID)
	delete(st.GemSlots, itemID)
	delete(st.GemAttrs, itemID)
	if slot > 0 {
		st.FreeSlot(slot)
	}
	if cfg != nil {
		if fi := cfg.ByName("rpc_client_item_del"); fi != nil {
			_ = Send(a, cfg, fi.ID, []interface{}{int32(itemID)})
		}
	}
	return cType, true
}
