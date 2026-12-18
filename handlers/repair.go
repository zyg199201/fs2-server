package handlers

// handlers/repair.go —— 装备修理：504 计算费用 → 500，506 快速修理。
//
// 客户端「装备修理提示」面板打开时请求 504，服务端回 500(cash) 显示费用；
// 点「快速修理」发 506，服务端扣金钱并把全身装备耐久恢复到配置上限。

import (
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"

	"fs2server"
)

const (
	fnClientCalcRepairCash = "rpc_client_calc_repair_equip_cash"
	fnServerCalcRepairCash = "rpc_server_calc_repair_equip_cash"
	fnServerFastRepair     = "rpc_server_fast_repair"

	// repairCashPerPoint 每缺 1 点耐久的修理费用（金钱）。
	repairCashPerPoint int64 = 5
)

// repairPricePerPoint 返回某件装备每缺 1 点耐久的修理费。
// 按品质首字母（G/B/P/O）查 equip_rules.json 的 durability.repairCash，
// 橙装 > 紫装 > 蓝装 > 绿装；缺配置时回退统一单价。
func repairPricePerPoint(equipType string) int64 {
	if len(equipType) == 0 {
		return repairCashPerPoint
	}
	if rules := equipcfg.EquipRulesTable(); rules != nil {
		if v, ok := rules.Durability.RepairCash[equipType[:1]]; ok && v > 0 {
			return v
		}
	}
	return repairCashPerPoint
}

// repairCash 统计全身装备修满所需金钱与可修件数。
// 新版按配置 durability 取上限，旧装备按统一 120 上限，单价按品质分档。
func repairCash(st *fs2server.PlayerState) (int64, int) {
	if st == nil || (len(st.EquipInstances) == 0 && len(st.LegacyEquipInstances) == 0) {
		return 0, 0
	}
	var cash int64
	broken := 0
	for _, inst := range st.EquipInstances {
		cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
		if !ok || cfg.Durability <= 0 {
			continue
		}
		lack := cfg.Durability - inst.Last
		if lack <= 0 {
			continue
		}
		cash += int64(lack) * repairPricePerPoint(inst.Type)
		broken++
	}
	legacyMax := fs2server.LegacyEquipDurabilityMax()
	for _, inst := range st.LegacyEquipInstances {
		lack := legacyMax - inst.Last
		if lack <= 0 {
			continue
		}
		cash += int64(lack) * repairPricePerPoint(inst.Type)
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
			if !guardArgCount(a, fnServerCalcRepairCash, args, 0, 0) {
				return false
			}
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
			if !guardArgCount(a, fnServerFastRepair, args, 0, 0) {
				return false
			}
			cash, broken := repairCash(st)
			if broken == 0 {
				sendEquip2(a, cfg, fnClientCalcRepairCash, []interface{}{int32(0)})
				return false
			}
			if st.Cash < uint64(cash) {
				SendSystemTip(a, cfg, "金钱不足，无法修理。")
				return false
			}
			fs2server.DeductCash(st, uint64(cash))
			for id, inst := range st.EquipInstances {
				ec, ok := equipcfg.NewEquipConfigByKey(inst.Type)
				if !ok || ec.Durability <= 0 {
					continue
				}
				inst.Last = ec.Durability
				st.EquipInstances[id] = inst
			}
			legacyMax := fs2server.LegacyEquipDurabilityMax()
			for id, inst := range st.LegacyEquipInstances {
				if inst.Last >= legacyMax {
					continue
				}
				inst.Last = legacyMax
				st.LegacyEquipInstances[id] = inst
			}
			SaveAfter(a)
			// 费用清零，同时让客户端刷新面板。
			sendEquip2(a, cfg, fnClientCalcRepairCash, []interface{}{int32(0)})
			return false
		}}
	}
}
