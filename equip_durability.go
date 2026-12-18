package fs2server

import equipcfg "fs2server/internal/equip"

// equip_durability.go —— 耐久损耗（新版 EquipInstances 与旧版 LegacyEquipInstances 共用）。
//
// 口径：
//   - 只结算「当前装备组」里穿戴中的装备（与属性结算同源，切组即换）；
//   - 每场战斗结束按胜负各扣一份点数，点数来自 equip_rules.json durability 段；
//   - 耐久不因磨损而降低属性（原版无此设定），只影响修理费用与 tips 显示。

// ApplyFightDurabilityLoss 战斗结束扣耐久，返回被扣减的件数。
func ApplyFightDurabilityLoss(st *PlayerState, win bool) int32 {
	if st == nil {
		return 0
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil || !rules.Durability.Enabled {
		return 0
	}
	loss := rules.Durability.LossLose
	if win {
		loss = rules.Durability.LossWin
	}
	if loss <= 0 {
		return 0
	}
	gid := st.EquipCurrentGroup
	var changed int32
	for id := range st.EquipGroups[gid] {
		inst, ok := st.EquipInstances[id]
		if !ok || inst.Last <= 0 {
			continue
		}
		inst.Last -= loss
		if inst.Last < 0 {
			inst.Last = 0
		}
		st.EquipInstances[id] = inst
		changed++
	}
	for id := range st.LegacyWornByGroup[gid] {
		inst, ok := st.LegacyEquipInstances[id]
		if !ok || inst.Last <= 0 {
			continue
		}
		inst.Last -= loss
		if inst.Last < 0 {
			inst.Last = 0
		}
		st.LegacyEquipInstances[id] = inst
		changed++
	}
	return changed
}
