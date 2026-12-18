package equip

// equip_item.go —— 旧版装备物品表（info_equip_item.lua.dec）的 key 索引。
//
// 装备宝盒开出的装备不是新装备系统的 newequip_*，而是旧版 GE/BE/PE/OE（非套装）
// 与 BT/PT（套装）。key 规则（7 位）：
//
//	[品质 G/B/P/O][类型 E=非套装 / T=套装][门派 1-6][境界 1-5][三位部位编号]
//	例：BE12101 = 蓝装·非套装·门派1·旋照境
//
// 这里只建索引，不解析属性；属性由客户端读 info_equip_config_s1..s6 自行展示。

import (
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"sort"
	"sync"
)

var (
	equipItemOnce   sync.Once
	equipItemNames  map[string]string
	equipItemPrefix map[string][]string

	// 装备物品牌块：key = 两位字母 + 五位数字。
	equipItemBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5})\s*=\s*\{(.*?)\n\t\},`)
	equipItemNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
)

var (
	newEquipItemOnce   sync.Once
	newEquipItemNames  map[string]string
	newEquipItemPrefix map[string][]string

	// 新装备物品牌块：key = 三位字母（品质+E+门派）+四位数字（境界+部位）。
	newEquipItemBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{3}\d{4})\s*=\s*\{(.*?)\n\t\},`)
)

func loadEquipItems() {
	equipItemNames = map[string]string{}
	equipItemPrefix = map[string][]string{}

	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_equip_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range equipItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
		key := m[1]
		name := ""
		if nm := equipItemNameRe.FindStringSubmatch(m[2]); nm != nil {
			name = nm[1]
		}
		equipItemNames[key] = name
		p := key[:4] // 品质 + 类型 + 门派 + 境界
		equipItemPrefix[p] = append(equipItemPrefix[p], key)
	}
	for p := range equipItemPrefix {
		sort.Strings(equipItemPrefix[p])
	}
}

// EquipItemKeysByPrefix 返回 key 前 4 位等于 prefix 的全部装备 key（升序）。
// 返回值是副本，调用方可安全修改。
func EquipItemKeysByPrefix(prefix string) []string {
	equipItemOnce.Do(loadEquipItems)
	keys := equipItemPrefix[prefix]
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// EquipItemName 返回装备物品表里的名称；未知 key 返回空串。
func EquipItemName(cType string) string {
	equipItemOnce.Do(loadEquipItems)
	return equipItemNames[cType]
}

// ---- 新装备系统（封神2 客户端「装备包裹」只认这一套） ----

func loadNewEquipItems() {
	newEquipItemNames = map[string]string{}
	newEquipItemPrefix = map[string][]string{}

	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_newequip_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range newEquipItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
		key := m[1]
		name := ""
		if nm := equipItemNameRe.FindStringSubmatch(m[2]); nm != nil {
			name = nm[1]
		}
		newEquipItemNames[key] = name
		p := key[:4] // 品质 + E + 门派字母 + 境界
		newEquipItemPrefix[p] = append(newEquipItemPrefix[p], key)
	}
	for p := range newEquipItemPrefix {
		sort.Strings(newEquipItemPrefix[p])
	}
}

// NewEquipItemKeysByPrefix 返回新装备 key 前 4 位等于 prefix 的全部 key（升序）。
func NewEquipItemKeysByPrefix(prefix string) []string {
	newEquipItemOnce.Do(loadNewEquipItems)
	keys := newEquipItemPrefix[prefix]
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// NewEquipItemName 返回新装备物品表里的名称；未知 key 返回空串。
func NewEquipItemName(cType string) string {
	newEquipItemOnce.Do(loadNewEquipItems)
	return newEquipItemNames[cType]
}
