package handlers

// handlers/equipset.go —— 装备收集（套装面板）634 → 613。
//
// 客户端 equip_data.query_equipset_active_info 懒请求 634，传入
// array<int32> setid 列表；服务端回 613：
//
//	rpc_client_equipset_data(list<equipset_t{setid, active_slot:array<int32>}>)
//
// active_slot 以部位 place_index 为下标写 1，客户端收到后只做展示；
// 已收集部位来自 PlayerState.EquipCollected（穿戴/获得新版装备时点亮）。

import (
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"sort"

	"fs2server"
)

const (
	fnClientEquipsetData = "rpc_client_equipset_data"
	fnServerEquipsetData = "rpc_server_equipset_data"
)

// equipsetActiveSlots 返回某套装已收集的部位（place_index 升序）。
// setID 可以是真实 setid（返回所有门派并集），也可以是 equip2_collect.go
// 约定的虚拟 setid：带等级档的只返回「该档 + 该门派」的部位，
// 不带等级档的旧编码返回「该门派所有档并集」。
func equipsetActiveSlots(st *fs2server.PlayerState, setID int32) []int32 {
	if st == nil {
		return []int32{}
	}
	realID, dept, levelIdx, virtual := equipcfg.ParseCollectSetID(setID)
	var collected map[int32]bool
	switch {
	case virtual && levelIdx > 0:
		collected = st.EquipCollectedByLevel[equipcfg.EquipCollectedLevelKey(realID, levelIdx)][dept]
	case virtual:
		collected = st.EquipCollectedByDept[realID][dept]
	default:
		collected = st.EquipCollected[setID]
	}
	if len(collected) == 0 {
		return []int32{}
	}
	slots := make([]int32, 0, len(collected))
	for place := range collected {
		if place > 0 {
			slots = append(slots, place)
		}
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	return slots
}

// RegisterEquipsetHandlers 注册 634（收集数据查询）。
func RegisterEquipsetHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	fi := cfg.ByName(fnServerEquipsetData)
	if fi == nil {
		log.Printf("equipset: rpc.cfg 缺 %s", fnServerEquipsetData)
		return
	}
	dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
		if !guardArgCount(a, fnServerEquipsetData, args, 1, 1) {
			return false
		}
		setIDs, ok := guardInt32List(a, fnServerEquipsetData, args, 0, 256)
		if !ok {
			return false
		}
		for _, setID := range setIDs {
			if setID <= 0 {
				reject(a, fnServerEquipsetData, "non-positive setid")
				return false
			}
		}
		list := make([]interface{}, 0, len(setIDs))
		for _, setID := range setIDs {
			list = append(list, map[string]interface{}{
				"setid":       setID,
				"active_slot": equipsetActiveSlots(st, setID),
			})
		}
		sendEquip2(a, cfg, fnClientEquipsetData, []interface{}{list})
		return false
	}}
}
