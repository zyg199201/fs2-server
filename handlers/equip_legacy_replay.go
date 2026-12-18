package handlers

// equip_legacy_replay.go —— 旧装备登录回放（与新版装备回放同构、数据源隔离）。
//
// 客户端 item_mgr 不读存档，只认 365/366/367/611/612；因此登录时必须把
// 背包中的旧装备实例按栏位回放（365、iAmount=1），并把已穿戴的旧装备 key
// 一次性 612 下发，让旧面板重建穿戴状态。
//
// 与 ReplayBag / ReplayEquipInstances 天然互斥：旧装备实例绝不进入 BagStacks，
// 也不进入新版 EquipInstances，三处按存储不相交，不会重复下发同一 item id。

import (
	"sort"

	"fs2server"
	"fs2server/internal/protocol"
)

// ReplayLegacyEquips 把背包中的旧装备实例按栏位升序以 365 回放。
func ReplayLegacyEquips(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	fi := cfg.ByName("rpc_client_item_add")
	if fi == nil {
		return
	}
	ids := st.LegacyBagInstances()
	sort.Slice(ids, func(i, j int) bool {
		a1, okA := st.LegacyEquipInstanceByID(ids[i])
		b1, okB := st.LegacyEquipInstanceByID(ids[j])
		if !okA || !okB {
			return ids[i] < ids[j]
		}
		if a1.Bag != b1.Bag {
			return a1.Bag < b1.Bag
		}
		if a1.Pos != b1.Pos {
			return a1.Pos < b1.Pos
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		inst, ok := st.LegacyEquipInstanceByID(id)
		if !ok || inst.Bag <= 0 || inst.Pos <= 0 {
			continue
		}
		slot := st.BagSlotOfPos(inst.Bag, inst.Pos)
		sendBagItemAdd(a, cfg, st, fi.ID, id, inst.Type, 1, slot)
	}
}

// ReplayLegacyWorn 汇总全部穿戴中的旧装备 key，一次性 612（equip_wield）下发。
func ReplayLegacyWorn(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	seen := map[string]bool{}
	keys := make([]string, 0)
	for _, set := range st.LegacyWornByGroup {
		for id := range set {
			inst, ok := st.LegacyEquipInstanceByID(id)
			if !ok || inst.Type == "" {
				continue
			}
			if seen[inst.Type] {
				continue
			}
			seen[inst.Type] = true
			keys = append(keys, inst.Type)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	out := make([]interface{}, 0, len(keys))
	for _, k := range keys {
		out = append(out, k)
	}
	sendEquip2(a, cfg, fnClientEquipWield, []interface{}{out})
}
