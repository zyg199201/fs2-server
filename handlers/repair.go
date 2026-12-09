package handlers

// handlers/repair.go —— 装备修理：504 计算费用 → 500，506 快速修理。
//
// 客户端「装备修理提示」面板打开时请求 504，服务端回 500(cash) 显示费用；
// 点「快速修理」发 506，服务端扣金钱并把全身装备耐久恢复到配置上限。

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

const (
	fnClientCalcRepairCash = "rpc_client_calc_repair_equip_cash"
	fnServerCalcRepairCash = "rpc_server_calc_repair_equip_cash"
	fnServerFastRepair     = "rpc_server_fast_repair"

	// repairCashPerPoint 每缺 1 点耐久的修理费用（金钱）。
	repairCashPerPoint int64 = 5
)

// repairCash 统计全身装备修满所需金钱与可修件数。
func repairCash(st *fs2server.PlayerState) (int64, int) {
	if st == nil || len(st.EquipInstances) == 0 {
		return 0, 0
	}
	var cash int64
	broken := 0
	for _, inst := range st.EquipInstances {
		cfg, ok := fs2server.NewEquipConfigByKey(inst.Type)
		if !ok || cfg.Durability <= 0 {
			continue
		}
		lack := cfg.Durability - inst.Last
		if lack <= 0 {
			continue
		}
		cash += int64(lack) * repairCashPerPoint
		broken++
	}
	return cash, broken
}

// RegisterRepairHandlers 注册 504（计算费用）与 506（快速修理）。
func RegisterRepairHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}

	if fi := cfg.ByName(fnServerCalcRepairCash); fi == nil {
		log.Printf("repair: rpc.cfg 缺 %s", fnServerCalcRepairCash)
	} else {
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
			cash, _ := repairCash(st)
			sendEquip2(a, cfg, fnClientCalcRepairCash, []interface{}{int32(cash)})
			return false
		}}
	}

	if fi := cfg.ByName(fnServerFastRepair); fi == nil {
		log.Printf("repair: rpc.cfg 缺 %s", fnServerFastRepair)
		return
	} else {
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
			cash, broken := repairCash(st)
			if broken == 0 {
				sendEquip2(a, cfg, fnClientCalcRepairCash, []interface{}{int32(0)})
				return false
			}
			if st.Cash < uint64(cash) {
				SendSystemTip(a, cfg, "金钱不足，无法修理。")
				return false
			}
			st.Cash -= uint64(cash)
			for id, inst := range st.EquipInstances {
				ec, ok := fs2server.NewEquipConfigByKey(inst.Type)
				if !ok || ec.Durability <= 0 {
					continue
				}
				inst.Last = ec.Durability
				st.EquipInstances[id] = inst
			}
			SaveAfter(a)
			// 费用清零，同时让客户端刷新面板。
			sendEquip2(a, cfg, fnClientCalcRepairCash, []interface{}{int32(0)})
			return false
		}}
	}
}
