package fs2server

import (
	"fs2server/internal/config"
	equipcfg "fs2server/internal/equip"
	"math"
)

// equip_legacy_attr.go —— 旧装备属性贡献汇总（输出层叠加，不改存档基础值）。
//
// v1 计入穿戴中的旧装备：
//   - 基础属性：LegacyEquipConfig.BaseAttrs（info_equip_config 中 attack/defence 等
//     经 equip_rules.json attrFields 映射为属性名）；
//   - 熔炼属性：st.EquipProps[key] 的 Fix 条目按 config.PropIDToName(Key) 映射属性名。
//
// 强化次数 → 属性数值的换算公式由客户端实现，服务端复刻存在口径风险，
// 故 v1 只预留扩展点（legacyEquipStrengthenAttr），暂返回零贡献。
// 旧装备贡献只读存档、不写任何字段；同 key 多件按其各自穿戴实例分别计入。

// legacyEquipAttrBonus 返回穿戴中旧装备的属性加成：属性名 → 数值。
func legacyEquipAttrBonus(st *PlayerState) map[string]int64 {
	if st == nil {
		return nil
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return nil
	}
	out := map[string]int64{}
	// 只结算「当前装备组」里穿戴中的旧装备，与新版 EquipGroups[当前组] 同口径：
	// 切组（切门派）后属性随之切换，不会把其它组的旧装备也叠进来。
	for id := range st.LegacyWornByGroup[st.EquipCurrentGroup] {
		inst, ok := st.LegacyEquipInstances[id]
		if !ok {
			continue
		}
		// 耐久归零 → 属性失效（与"耐久 0 仍满属性"的旧口径相反）。
		// 修理只依赖 Last，不受这里影响：修满后属性立即恢复。
		// 首次初始化前 Last 还是 0，此时不判，避免老档读档瞬间属性被打空。
		if st.DurabilityInited && inst.Last <= 0 {
			continue
		}
		cfg, ok := LegacyEquipConfigByKey(inst.Type)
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
		if ps, ok := LegacyPropSetOf(st, inst); ok {
			for _, p := range ps.Fix {
				if name := config.PropIDToName(p.Key); name != "" {
					out[name] += int64(p.Value)
				}
			}
		}
		for name, val := range legacyEquipStrengthenAttr(inst, st) {
			out[name] += val
		}
		// 镶金：原作旧装备没有，按新版同口径补（碎片数 × 满值/总量）。
		if label, val, ok := LegacyOrangeAttr(cfg, inst.Orange); ok {
			if g := EquipGrowthRulesTable(); g != nil {
				if prop, ok2 := g.PropExKeys[label]; ok2 && prop != "" {
					out[prop] += val
				}
			}
		}
		// 宝石：孔位存 inst.Holes，每孔属性存 st.EquipGemAttrs[实例id][孔号]。
		// 与新版 equip2_attr.go:48 完全同构，取不到属性时按颜色前缀固定值兜底。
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
			prop, val, ok := EquipGemAttr(gemType)
			if !ok {
				continue
			}
			out[prop] += val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// legacyEquipStrengthenAttr 旧装备附加/强化属性按比例计入 495。
//
// 口径（与新版 growthPair 同构，equip_growth.go:350）：
//
//	val = round(prop_ex_v_i × 强化次数 / maxCap)，强化次数 clamp 到 [0, maxCap]。
//
// prop_ex_k 标签经 growth.propExKeys 映射为属性名（如"攻击"→"iAttack"）。
// 仅内存计算，不写任何存档字段；基础属性与熔炼属性在 legacyEquipAttrBonus
// 其它段另计，本函数只负责附加段，三来源各计一次、同名属性按叠加。
// 具体数值口径需真机与客户端核对一致。
func legacyEquipStrengthenAttr(inst LegacyEquipInst, st *PlayerState) map[string]int64 {
	if st == nil {
		return nil
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return nil
	}
	maxCap := rules.Legacy.Strengthen.MaxCap
	if maxCap <= 0 {
		return nil
	}
	c := LegacyStrengthenCountOf(st, inst)
	if c < 0 {
		c = 0
	}
	if c > maxCap {
		c = maxCap
	}
	if c <= 0 {
		return nil
	}
	cfg, ok := LegacyEquipConfigByKey(inst.Type)
	if !ok || len(cfg.PropEx) == 0 {
		return nil
	}
	g := EquipGrowthRulesTable()
	if g == nil {
		return nil
	}
	out := map[string]int64{}
	for _, pe := range cfg.PropEx {
		if pe.K == "" || pe.K == "0" || pe.V == 0 {
			continue
		}
		prop, ok := g.PropExKeys[pe.K]
		if !ok || prop == "" {
			continue
		}
		val := int64(math.Round(pe.V * float64(c) / float64(maxCap)))
		if val != 0 {
			out[prop] += val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
