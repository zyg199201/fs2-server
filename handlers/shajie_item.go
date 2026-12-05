package handlers

import (
	"fmt"
	"log"

	"fs2server"
	"fs2server/proto"
)

// shajie_item.go —— 杀劫奖励真正进客户端物品栏（365/366）。
//
// 权威口径（客户端 net/item.lua.dec:3-20 / 75-84）：
//   365 rpc_client_item_add wire 1 值 item_add_t{posinfo:item_pos_t{iBag,iPos},
//       iteminfo:item_info_t{iItemId,cType,iAmount,iLockType,iOwner}}
//       → char.item_mgr:add_item({id,type,count,frame,pos})
//   366 rpc_client_item_amount wire 2 值 (iItemId, amount)
//       → item_mgr:update_item(id, {count=amount})
//
//服务端 PlayerState.Items 只是存档权威；客户端 item_mgr 不读存档，只认这两个包。
//cType（如 ZH00137/LS01021）是配置键，iItemId 必须另给数值实例 id；同一 cType
//再次获得时走 366 增加数量，避免 add_item 拒绝重复 id。

// GrantShajieItem 给玩家加一个物品并下发客户端刷新包。
func GrantShajieItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, amount uint32) error {
	if a == nil || a.State == nil || cfg == nil || cType == "" || amount == 0 {
		return nil
	}
	st := a.State
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	instID, exists := st.ItemInst[cType]
	if !exists || instID == 0 {
		st.NextItemID++
		instID = st.NextItemID
		st.ItemInst[cType] = instID
	}
	st.Items[cType] += amount

	// 已有实例用 366 改数量；新实例用 365 建栏位。
	if exists {
		fi := cfg.ByName("rpc_client_item_amount")
		if fi == nil {
			return fmt.Errorf("rpc.cfg 缺 rpc_client_item_amount")
		}
		return Send(a, cfg, fi.ID, []interface{}{int32(instID), int32(st.Items[cType])})
	}
	fi := cfg.ByName("rpc_client_item_add")
	if fi == nil {
		return fmt.Errorf("rpc.cfg 缺 rpc_client_item_add")
	}
	posInfo := map[string]interface{}{
		"iBag": int32(1),
		"iPos": nextItemPos(st),
	}
	log.Printf("item: uid=%d 365 add cType=%s inst=%d pos=%v", st.UID, cType, instID, posInfo["iPos"])
	itemInfo := map[string]interface{}{
		"iItemId":   int32(instID),
		"cType":     cType,
		"iAmount":   int32(st.Items[cType]),
		"iLockType": int32(0),
		"iOwner":    int32(st.UID),
	}
	// item_add_t 是一个结构（posinfo+iteminfo 两个字段），wire 只有 1 个值。
	return Send(a, cfg, fi.ID, []interface{}{
		map[string]interface{}{"posinfo": posInfo, "iteminfo": itemInfo},
	})
}

// ReplayShajieItems 登录回放：把存档里的物品以 365 重建到客户端 item_mgr。
// 新实例分配与 Normalize 同源；已分配过 id 的沿用原 id，避免 add_item 重复拒绝。
func ReplayShajieItems(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil || len(a.State.Items) == 0 {
		return
	}
	st := a.State
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	fi := cfg.ByName("rpc_client_item_add")
	if fi == nil {
		return
	}
	pos := int32(0)
	for cType, count := range st.Items {
		instID, ok := st.ItemInst[cType]
		if !ok || instID == 0 {
			st.NextItemID++
			instID = st.NextItemID
			st.ItemInst[cType] = instID
		}
		if count == 0 {
			continue
		}
		pos++
		_ = Send(a, cfg, fi.ID, []interface{}{
			map[string]interface{}{
				"posinfo": map[string]interface{}{"iBag": int32(1), "iPos": pos},
				"iteminfo": map[string]interface{}{
					"iItemId":   int32(instID),
					"cType":     cType,
					"iAmount":   int32(count),
					"iLockType": int32(0),
					"iOwner":    int32(st.UID),
				},
			},
		})
	}
	// 回放结束后，后续在线发放从回放数量之后继续分配位号，避免与已有栏位重叠。
	st.ItemPosSeq = uint32(pos)
}

// nextItemPos 分配下一个客户端包裹位号（1 起，只增不减）。
// 登录回放会把游标重置为当前物品数量；运行期扣物不回退，防止新物品覆盖旧栏位。
func nextItemPos(st *fs2server.PlayerState) int32 {
	if st.ItemPosSeq == 0 {
		st.ItemPosSeq = uint32(len(st.Items))
	}
	st.ItemPosSeq++
	return int32(st.ItemPosSeq)
}
