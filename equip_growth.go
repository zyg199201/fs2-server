package fs2server

// equip_growth.go —— 新版装备成长（P3 强化 / P4 镶金 / P5 升阶 / P6 宝石）。
//
// 本文件只做「读表 + 计算」：
//   - 数值上限、材料、费用、宝石前缀映射全部来自 equip_rules.json 的 growth 段；
//   - 强化消耗来自 info_strengthen_expend，材料种类来自 info_strengthen_material 与
//     info_strengthen_prior_s*；新版装备 key（GEA1101）先映射成旧 key（GE11101）再查；
//   - 镶金总需求来自 info_suipian；
//   - 升阶图纸来自 info_equip_upgrade_item；
//   - 宝石等级/颜色来自 info_gem_item。
//
// 属性 key 统一输出为 prop_rule 的属性 id，供 1644/1640/1648 与属性汇总复用。

import (
	"fmt"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	equipcfg "fs2server/internal/equip"
	"io/fs"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// EquipAttrPair 一条成长属性：属性 id + 数值。
type EquipAttrPair struct {
	Key int32
	Val int64
}

// GemItemConfig info_gem_item 的一行。
type GemItemConfig struct {
	Type  string
	Gem   int32
	Level int32
	Color int32
	Name  string
}

// EquipUpgradeItemConfig info_equip_upgrade_item 的一行。
type EquipUpgradeItemConfig struct {
	Type   string
	Place  int32
	Grow   int32
	Lv     int32
	NextLv int32
}

// EquipUpgradePlan 一次升阶的推导结果。
type EquipUpgradePlan struct {
	TargetType string   // 目标装备 key
	NextLevel  int32    // 目标 level_limit
	Blueprints []string // 可接受的图纸 cType（同等级可能多张）
}

var (
	gemItemOnce       sync.Once
	gemItemByType     map[string]GemItemConfig
	suipianOnce       sync.Once
	suipianByType     map[string]int32
	upgradeItemOnce   sync.Once
	upgradeItemByType map[string]EquipUpgradeItemConfig

	gemItemBlockRe     = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5}) = \{(.*?)\n\t\},`)
	suipianBlockRe     = regexp.MustCompile(`(?s)\n\t([A-Z]{2,3}\d{4,5}) = \{(.*?)\n\t\},`)
	suipianCntRe       = regexp.MustCompile(`Cnt\s*=\s*(\d+)`)
	upgradeItemBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5}) = \{(.*?)\n\t\},`)
)

// EquipGrowthRulesTable 返回成长规则；规则表未加载时返回 nil。
func EquipGrowthRulesTable() *equipcfg.EquipGrowthRules {
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return nil
	}
	return &rules.Growth
}

// ---- P3 强化 ----

// EquipStrengthenMax 按客户端 get_equip_max_strenghten_count 的口径计算上限。
func EquipStrengthenMax(levelLimit int32) int32 {
	g := EquipGrowthRulesTable()
	if g == nil {
		return 0
	}
	switch levelLimit {
	case 1:
		return g.Strengthen.MaxCount.Level1
	case 10:
		return g.Strengthen.MaxCount.Level10
	}
	if levelLimit > 0 && g.Strengthen.MaxCount.UseLevel {
		return levelLimit
	}
	return 0
}

// EquipStrengthenCost 计算下一级强化消耗：相生石 cType → 数量。
// 客户端强化面板只有一个需求槽且文案固定为「所需相生石」，无法展示多种材料，
// 因此新版装备强化只消耗相生石，每次 1 个；QC 材料仅旧版装备强化（630）使用。
//
// 等级合法性只由 EquipStrengthenMax 决定（level_limit 1→10、10→15、其他→level_limit）。
// 不能用 info_strengthen_expend 校验：那是旧版 630 强化表，键为
// 「品质_境界_部位_等级」，每件装备只覆盖「境界+成长档-1」级（G 品质境界 1 只有
// 1 级、最多 5 级），而新版上限是 10/15 级，拿它校验会从第 2 次强化起就误报
// 「强化配置缺失」（草莽枪 GEE1113 1/15 → 2 级必现）。
func EquipStrengthenCost(cfg *equipcfg.NewEquipConfig, _ int32, next int32) (map[string]int64, bool) {
	g := EquipGrowthRulesTable()
	if g == nil || cfg == nil || len(cfg.Key) == 0 || next <= 0 || g.Strengthen.StoneType == "" {
		return nil, false
	}
	maxCount := EquipStrengthenMax(cfg.LevelLimit)
	if maxCount <= 0 || next > maxCount {
		return nil, false
	}
	return map[string]int64{g.Strengthen.StoneType: 1}, true
}

// EquipStrengthenAttrs 计算强化 count 次时的属性。
func EquipStrengthenAttrs(cfg *equipcfg.NewEquipConfig, count int32) []EquipAttrPair {
	if cfg == nil {
		return nil
	}
	maxCount := EquipStrengthenMax(cfg.LevelLimit)
	if maxCount <= 0 || count <= 0 {
		return nil
	}
	if count > maxCount {
		count = maxCount
	}
	out := make([]EquipAttrPair, 0, 2)
	if pair, ok := growthPair(cfg.PropExK1, cfg.PropExV1, count, maxCount); ok {
		out = append(out, pair)
	}
	if pair, ok := growthPair(cfg.PropExK2, cfg.PropExV2, count, maxCount); ok {
		out = append(out, pair)
	}
	return out
}

// ---- P4 镶金 ----

// EquipOrangeCap 返回某件装备的镶金碎片总量，即客户端界面上的分母。
// 客户端 tips 与进度条都取 suipian_info[equip_type].Cnt（PEA5125 等 = 250），
// inst.Orange 存的也是「已镶碎片数」而不是「已镶次数」，两端必须同一口径。
func EquipOrangeCap(typeKey string) int32 {
	loadSuipianInfos()
	if n, ok := suipianByType[typeKey]; ok && n > 0 {
		return n
	}
	return 0
}

// EquipOrangeStep 每次镶嵌推进的碎片数 = ceil(碎片总量 / 次数档)。
// 次数档来自 equip_rules.json 的 growth.orange.maxCount（=10），
// 所以 250 碎片的装备每点一次 +25，共 10 次镶满。
func EquipOrangeStep(typeKey string) int32 {
	total := EquipOrangeCap(typeKey)
	g := EquipGrowthRulesTable()
	if total <= 0 || g == nil || g.Orange.MaxCount <= 0 {
		return 0
	}
	per := int32(math.Ceil(float64(total) / float64(g.Orange.MaxCount)))
	if per <= 0 {
		per = 1
	}
	return per
}

// EquipOrangeMax 返回镶金次数档（仅作配置校验用，不再当作碎片上限）。
func EquipOrangeMax() int32 {
	g := EquipGrowthRulesTable()
	if g == nil {
		return 0
	}
	return g.Orange.MaxCount
}

// EquipOrangeBase 返回镶金属性的属性名与满值；v2 为 0 时按 v1*回退比例。
func EquipOrangeBase(cfg *equipcfg.NewEquipConfig) (string, float64, bool) {
	g := EquipGrowthRulesTable()
	if g == nil || cfg == nil {
		return "", 0, false
	}
	if cfg.PropExV2 > 0 && cfg.PropExK2 != "" && cfg.PropExK2 != "0" {
		return cfg.PropExK2, cfg.PropExV2, true
	}
	if cfg.PropExV1 > 0 && cfg.PropExK1 != "" && cfg.PropExK1 != "0" {
		return cfg.PropExK1, cfg.PropExV1 * g.Orange.FallbackRatio, true
	}
	return "", 0, false
}

// EquipOrangeAttrs 计算镶金 count 个碎片时的属性（count 是碎片数，不是次数）。
func EquipOrangeAttrs(cfg *equipcfg.NewEquipConfig, count int32) []EquipAttrPair {
	if cfg == nil {
		return nil
	}
	maxCount := EquipOrangeCap(cfg.Key)
	if maxCount <= 0 || count <= 0 {
		return nil
	}
	if count > maxCount {
		count = maxCount
	}
	label, base, ok := EquipOrangeBase(cfg)
	if !ok {
		return nil
	}
	if pair, ok := growthPair(label, base, count, maxCount); ok {
		return []EquipAttrPair{pair}
	}
	return nil
}

// EquipOrangeFragmentTotal 返回一件装备镶金所需的碎片总数。
func EquipOrangeFragmentTotal(typeKey string) (int32, bool) {
	loadSuipianInfos()
	total, ok := suipianByType[typeKey]
	return total, ok
}

// EquipOrangeFragmentNeed 返回下一次镶嵌需要的碎片数量。
// next 参数保留兼容：碎片是按 step 累加的，不随档位变化。
func EquipOrangeFragmentNeed(typeKey string, next int32) (int32, bool) {
	total, ok := EquipOrangeFragmentTotal(typeKey)
	step := EquipOrangeStep(typeKey)
	if !ok || total <= 0 || step <= 0 || next <= 0 {
		return 0, false
	}
	return step, true
}

// ---- P5 升阶 ----

// EquipUpgradePlanFor 推导一件装备的升阶目标与可用图纸。
// 返回的第二个值是提示 key，为空表示成功。
func EquipUpgradePlanFor(cfg *equipcfg.NewEquipConfig) (*EquipUpgradePlan, string) {
	if cfg == nil || len(cfg.Key) == 0 || cfg.PlaceIndex <= 0 || cfg.LevelLimit <= 0 {
		return nil, "upgradeNoTarget"
	}
	quality := cfg.Key[:1]
	grow := legacyQualityGrow(quality)
	if grow <= 0 {
		return nil, "upgradeNoTarget"
	}
	loadUpgradeItems()
	nextLv := int32(0)
	blueprints := make([]string, 0, 2)
	for typ, item := range upgradeItemByType {
		if item.Place != cfg.PlaceIndex || item.Grow != grow || item.Lv != cfg.LevelLimit {
			continue
		}
		if item.NextLv <= cfg.LevelLimit {
			continue
		}
		blueprints = append(blueprints, typ)
		if nextLv == 0 || item.NextLv < nextLv {
			nextLv = item.NextLv
		}
	}
	if len(blueprints) == 0 || nextLv == 0 {
		return nil, "upgradeNoTarget"
	}
	keep := blueprints[:0]
	for _, typ := range blueprints {
		if upgradeItemByType[typ].NextLv == nextLv {
			keep = append(keep, typ)
		}
	}
	sort.Strings(keep)

	candidates := make([]string, 0, 2)
	for _, key := range equipcfg.NewEquipKeys() {
		if key == cfg.Key || len(key) == 0 || key[:1] != quality {
			continue
		}
		c, ok := equipcfg.NewEquipConfigByKey(key)
		if !ok {
			continue
		}
		if c.SchoolLimit != cfg.SchoolLimit || c.PlaceIndex != cfg.PlaceIndex || c.LevelLimit != nextLv {
			continue
		}
		candidates = append(candidates, key)
	}
	if len(candidates) == 0 {
		return nil, "upgradeNoTarget"
	}
	if len(candidates) > 1 {
		matched := candidates[:0]
		for _, key := range candidates {
			if c, ok := equipcfg.NewEquipConfigByKey(key); ok && c.Department == cfg.Department {
				matched = append(matched, key)
			}
		}
		if len(matched) > 0 {
			candidates = matched
		}
	}
	sort.Strings(candidates)
	return &EquipUpgradePlan{
		TargetType: candidates[0],
		NextLevel:  nextLv,
		Blueprints: keep,
	}, ""
}

// ---- P6 宝石 ----

// EquipGemHoles 返回一件装备的可镶嵌孔数；口径与客户端一致：
// 品质档（key 首字母 G/B/P/O → grow 1..4）孔数 + 套装额外孔。
func EquipGemHoles(cfg *equipcfg.NewEquipConfig) int32 {
	if cfg == nil || cfg.Key == "" {
		return 0
	}
	return EquipGemSlotCount(cfg.Key)
}

// EquipGemItem 查询宝石/矿石配置；非宝石（gem=0）也返回配置。
func EquipGemItem(cType string) (GemItemConfig, bool) {
	loadGemItems()
	item, ok := gemItemByType[cType]
	return item, ok
}

// EquipGemRule 返回宝石前缀对应的属性规则。
func EquipGemRule(cType string) (equipcfg.EquipGrowthGemType, bool) {
	g := EquipGrowthRulesTable()
	if g == nil || len(cType) < 4 {
		return equipcfg.EquipGrowthGemType{}, false
	}
	rule, ok := g.Gem.Types[cType[:4]]
	return rule, ok
}

// EquipGemAttr 计算一颗宝石的属性；不是可镶嵌宝石或前缀未配置时返回 false。
func EquipGemAttr(cType string) (string, int64, bool) {
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 || item.Level <= 0 {
		return "", 0, false
	}
	rule, ok := EquipGemRule(cType)
	if !ok {
		return "", 0, false
	}
	val := int64(item.Level) * rule.PerLevel
	if val == 0 {
		return "", 0, false
	}
	return rule.Key, val, true
}

// EquipGemAttrLabel 把属性名换成中文标签（用于 attr_tips）。
func EquipGemAttrLabel(prop string) string {
	g := EquipGrowthRulesTable()
	if g != nil {
		for label, key := range g.PropExKeys {
			if key == prop {
				return label
			}
		}
	}
	return prop
}

// ---- 内部：属性换算 ----

// growthPair 把「配置里的中文属性名 + 满值」按 count/maxCount 换算成属性 id。
func growthPair(label string, value float64, count, maxCount int32) (EquipAttrPair, bool) {
	g := EquipGrowthRulesTable()
	if g == nil || label == "" || label == "0" || value == 0 || maxCount <= 0 {
		return EquipAttrPair{}, false
	}
	prop, ok := g.PropExKeys[label]
	if !ok {
		return EquipAttrPair{}, false
	}
	id, ok := config.PropNameToID(prop)
	if !ok {
		return EquipAttrPair{}, false
	}
	val := int64(math.Round(value * float64(count) / float64(maxCount)))
	if val == 0 {
		return EquipAttrPair{}, false
	}
	return EquipAttrPair{Key: id, Val: val}, true
}

// legacyQualityGrow 品质字母 → 品质档（复用旧装备规则表）。
func legacyQualityGrow(quality string) int32 {
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return 0
	}
	return rules.Legacy.GrowByQuality[quality]
}

// ---- 内部：配置解析 ----

func loadGemItems() {
	gemItemOnce.Do(func() {
		gemItemByType = map[string]GemItemConfig{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_gem_item.lua.dec")
		if err != nil {
			return
		}
		for _, m := range gemItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
			item := GemItemConfig{Type: m[1]}
			for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
				switch f[1] {
				case "gem":
					item.Gem = parseSmallInt(f[2])
				case "level":
					item.Level = parseSmallInt(f[2])
				case "color":
					item.Color = parseSmallInt(f[2])
				case "name":
					item.Name = equipcfg.LuaTextValue(f[2])
				}
			}
			gemItemByType[item.Type] = item
		}
	})
}

func loadSuipianInfos() {
	suipianOnce.Do(func() {
		suipianByType = map[string]int32{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_suipian.lua.dec")
		if err != nil {
			return
		}
		for _, m := range suipianBlockRe.FindAllStringSubmatch(string(raw), -1) {
			if f := suipianCntRe.FindStringSubmatch(m[2]); f != nil {
				suipianByType[m[1]] = parseSmallInt(f[1])
			}
		}
	})
}

func loadUpgradeItems() {
	upgradeItemOnce.Do(func() {
		upgradeItemByType = map[string]EquipUpgradeItemConfig{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_equip_upgrade_item.lua.dec")
		if err != nil {
			return
		}
		for _, m := range upgradeItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
			item := EquipUpgradeItemConfig{Type: m[1]}
			for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
				switch f[1] {
				case "location":
					item.Place = parseSmallInt(f[2])
				case "grow":
					item.Grow = parseSmallInt(f[2])
				case "lv":
					item.Lv = parseSmallInt(f[2])
				case "next_lv":
					item.NextLv = parseSmallInt(f[2])
				}
			}
			upgradeItemByType[item.Type] = item
		}
	})
}

// parseSmallInt 解析表内的小整数；失败返回 0。
func parseSmallInt(raw string) int32 {
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0
	}
	return int32(v)
}

// EquipGrowthFormatNeed 把材料表转成稳定顺序的 (cType,count) 列表，供协议层打包。
func EquipGrowthFormatNeed(need map[string]int64) [][2]interface{} {
	if len(need) == 0 {
		return nil
	}
	types := make([]string, 0, len(need))
	for t, n := range need {
		if t == "" || n <= 0 {
			continue
		}
		types = append(types, t)
	}
	sort.Strings(types)
	out := make([][2]interface{}, 0, len(types))
	for _, t := range types {
		out = append(out, [2]interface{}{t, need[t]})
	}
	return out
}

// EquipGrowthDebug 用于日志：把属性对转成可读文本。
func EquipGrowthDebug(pairs []EquipAttrPair) string {
	if len(pairs) == 0 {
		return "[]"
	}
	s := "["
	for i, p := range pairs {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprintf("%d=%d", p.Key, p.Val)
	}
	return s + "]"
}
