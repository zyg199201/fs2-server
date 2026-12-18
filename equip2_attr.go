package fs2server

// equip2_attr.go —— 新版装备的属性汇总（输出层叠加，不改存档基础值）。
//
// P1 汇总装备配置里的基础属性；P2 叠加套装收集奖励；P3-P6 在此基础上
// 叠加强化、镶金与孔位宝石属性，统一在这里合并，CharAttributes 只消费最终结果。
// 属性名到属性 id 的映射由 prop_rule 提供，卡片字段名到属性名的映射
// 由 equip_rules.json 的 attrFields 提供。

import (
	"fs2server/internal/config"
	equipcfg "fs2server/internal/equip"
	"strconv"
)

// EquipAttrBonus 返回当前装备组的基础属性加成 + 套装收集加成：属性名 → 数值。
func EquipAttrBonus(st *PlayerState) map[string]int64 {
	if st == nil {
		return nil
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return nil
	}
	out := map[string]int64{}
	for id := range st.EquipGroups[st.EquipCurrentGroup] {
		inst, ok := st.EquipInstances[id]
		if !ok {
			continue
		}
		// 耐久耗尽 → 该件不提供任何属性（基础/强化/镶金/宝石全失效）。
		// 首次初始化前 Last 还是 0，此时不判，避免老档读档瞬间属性被打空。
		if st.DurabilityInited && inst.Last <= 0 {
			continue
		}
		cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type)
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
			if name := config.PropIDToName(pair.Key); name != "" {
				out[name] += pair.Val
			}
		}
		for _, pair := range EquipOrangeAttrs(cfg, inst.Orange) {
			if name := config.PropIDToName(pair.Key); name != "" {
				out[name] += pair.Val
			}
		}
		for i, gemType := range inst.Holes {
			if gemType == "" {
				continue
			}
			if attr, ok := st.EquipGemAttrs[inst.ID][int32(i+1)]; ok {
				if _, val, keys, ok := GemAttrValue(gemType, attr); ok {
					for _, key := range keys {
						out[key] += val
					}
					continue
				}
			}
			// 旧档兜底：按颜色前缀的固定属性计算，等待 Normalize 补齐后自然切换。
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
	// 旧装备（GE/BE/...）穿戴贡献：基础属性 + 熔炼属性（与新版隔离，各自全量叠加）。
	for name, val := range legacyEquipAttrBonus(st) {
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
	rules := equipcfg.EquipRulesTable()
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
		if cfg, ok := equipcfg.EquipSetConfigByID(setID); ok {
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
// 先按新版 equipSetKeys 取件；取不到再回退到旧套系（info_equip_config），
// 让旧套装（7xxxx 通用系、各门派旧套系）的收集奖励也能结算。
func equipSetFullyCollected(setID int32, slots map[int32]bool) bool {
	need := map[int32]bool{}
	for _, key := range equipcfg.EquipKeysBySet(setID) {
		cfg, ok := equipcfg.NewEquipConfigByKey(key)
		if !ok || cfg.PlaceIndex <= 0 {
			continue
		}
		need[cfg.PlaceIndex] = true
	}
	if len(need) == 0 {
		for _, key := range LegacyEquipKeysBySet(setID) {
			cfg, ok := LegacyEquipConfigByKey(key)
			if !ok || cfg.PlaceIndex <= 0 {
				continue
			}
			need[cfg.PlaceIndex] = true
		}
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
