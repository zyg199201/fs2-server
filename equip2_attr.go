package fs2server

// equip2_attr.go —— 新版装备的属性汇总（输出层叠加，不改存档基础值）。
//
// P1 汇总装备配置里的基础属性；P2 叠加套装收集奖励；P3-P6 在此基础上
// 叠加强化、镶金与孔位宝石属性，统一在这里合并，CharAttributes 只消费最终结果。
// 属性名到属性 id 的映射由 prop_rule 提供，卡片字段名到属性名的映射
// 由 equip_rules.json 的 attrFields 提供。

import "strconv"

// EquipAttrBonus 返回当前装备组的基础属性加成 + 套装收集加成：属性名 → 数值。
func EquipAttrBonus(st *PlayerState) map[string]int64 {
	if st == nil {
		return nil
	}
	rules := EquipRulesTable()
	if rules == nil {
		return nil
	}
	out := map[string]int64{}
	for id := range st.EquipGroups[st.EquipCurrentGroup] {
		inst, ok := st.EquipInstances[id]
		if !ok {
			continue
		}
		cfg, ok := NewEquipConfigByKey(inst.Type)
		if !ok {
			continue
		}
		for field, val := range cfg.BaseAttrs {
			prop, ok := rules.AttrFields[field]
			if !ok || val == 0 {
				continue
			}
			out[prop] += val
		}
		for _, pair := range EquipStrengthenAttrs(cfg, inst.Strengthen) {
			if name := PropIDToName(pair.Key); name != "" {
				out[name] += pair.Val
			}
		}
		for _, pair := range EquipOrangeAttrs(cfg, inst.Orange) {
			if name := PropIDToName(pair.Key); name != "" {
				out[name] += pair.Val
			}
		}
		for _, gemType := range inst.Holes {
			if gemType == "" {
				continue
			}
			prop, val, ok := EquipGemAttr(gemType)
			if !ok {
				continue
			}
			out[prop] += val
		}
	}
	for name, val := range EquipCollectBonus(st) {
		out[name] += val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EquipCollectBonus 返回套装收集奖励：属性名 → 数值。
//
// 口径与客户端 equip_set_panel 一致：集齐整套后主属性给 reward_v/2，
// 副属性在 reward_v2 大于 secondaryMinValue 时给 reward_v2/2。
// 数值与开关全部来自 equip_rules.json 的 collect 段与 info_equipset_config；
// 旧套装表的属性键存在 iAtt/iSpe/iFangyu 别名，先按 collect.rewardKeyMap 归一。
// 新版套装（100001/100002/100003）不在旧套装表里，奖励由 collect.newSets 配置。
func EquipCollectBonus(st *PlayerState) map[string]int64 {
	if st == nil {
		return nil
	}
	rules := EquipRulesTable()
	if rules == nil || !rules.Collect.Enabled {
		return nil
	}
	resolve := func(key string) string {
		if mapped := rules.Collect.RewardKeyMap[key]; mapped != "" {
			return mapped
		}
		return key
	}
	add := func(out map[string]int64, key string, value, secondaryMin int64) {
		if key == "" {
			return
		}
		if secondaryMin > 0 && value <= secondaryMin {
			return
		}
		if v := int64(float64(value) * rules.Collect.Ratio); v != 0 {
			out[resolve(key)] += v
		}
	}
	out := map[string]int64{}
	for setID, slots := range st.EquipCollected {
		if cfg, ok := EquipSetConfigByID(setID); ok {
			if rules.Collect.RequireFullSet && !equipSetFullyCollected(setID, slots) {
				continue
			}
			add(out, cfg.ServerRewardK, cfg.RewardV, 0)
			add(out, cfg.ServerRewardK2, cfg.RewardV2, rules.Collect.SecondaryMinValue)
			continue
		}
		if set, ok := rules.Collect.NewSets[strconv.Itoa(int(setID))]; ok {
			if rules.Collect.RequireFullSet && int32(len(slots)) < set.SlotCount {
				continue
			}
			add(out, set.RewardK, set.RewardV, 0)
			add(out, set.RewardK2, set.RewardV2, rules.Collect.SecondaryMinValue)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// equipSetFullyCollected 判断套装的每个部位是否都已点亮。
func equipSetFullyCollected(setID int32, slots map[int32]bool) bool {
	keys := EquipKeysBySet(setID)
	if len(keys) == 0 {
		return false
	}
	need := map[int32]bool{}
	for _, key := range keys {
		cfg, ok := NewEquipConfigByKey(key)
		if !ok || cfg.PlaceIndex <= 0 {
			continue
		}
		need[cfg.PlaceIndex] = true
	}
	if len(need) == 0 {
		return false
	}
	for place := range need {
		if !slots[place] {
			return false
		}
	}
	return true
}
