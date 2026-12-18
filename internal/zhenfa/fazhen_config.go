package zhenfa

// fazhen_config.go —— 法阵（祭炼）静态配置索引。
//
// 数据源：
//   - embed/info/info_fazhen_config.lua.dec：无名数组，1 基下标即客户端 iFazhen；
//   - embed/info/info_fazhen_prop.lua.dec：fazhen_prop_range[境界] = 属性名→基准值。
//
// 1097 fazhen_info_t 的 KeyValuePair 用 fabao_prop_rule 的 1-based 下标，
// 属性名到下标的换算由 FabaoPropNameToID 负责，这里只保留配置原文。

import (
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// ItemCount 一条物品消耗/产出（配置里的 "ZH00103":50）。
type ItemCount struct {
	Item  string
	Count uint32
}

// FazhenCfg 一档法阵配置（对应 info_fazhen_config 的一个无名数组项）。
type FazhenCfg struct {
	Cost      int32  // 每次祭炼消耗的铜钱
	LockCash1 int32  // 锁 1 项时的铜钱
	LockCash2 int32  // 锁 2 项时的铜钱
	Jingjie   int32  // 所属境界
	ItemType  string // 法阵对应的道具 id
	Stuff1    []ItemCount
	Stuff2    []ItemCount
	Stuff3    []ItemCount
	Stuff3_1  []ItemCount // 3 级祭炼 + 锁 1 项
	Stuff3_2  []ItemCount // 3 级祭炼 + 锁 2 项
}

var (
	fazhenCfgOnce   sync.Once
	fazhenCfgList   []FazhenCfg
	fazhenPropRange map[int32]map[string]int32

	// 无名数组项：字段缩进两个 tab，块以 `\n\t},` 收尾。
	fazhenBlockRe = regexp.MustCompile(`(?s)\n\t\{(.*?)\n\t\},?`)
	// 数值字段（cost / jingjie / lock_cash*）。
	fazhenNumFieldRe = regexp.MustCompile(`(?m)^\s*(cost|jingjie|lock_cash1|lock_cash2)\s*=\s*(-?\d+)`)
	// 字符串字段（stuff* / item_type）。值内部含转义引号 \"，需按转义序列匹配。
	fazhenStrFieldRe = regexp.MustCompile(`(?m)^\s*(stuff1|stuff2|stuff3|stuff3_1|stuff3_2|item_type)\s*=\s*"((?:[^"\\]|\\.)*)"`)
	// "ZH00103":50
	itemCountRe = regexp.MustCompile(`"([^"]+)"\s*:\s*(\d+)`)

	// fazhen_prop_range 的 [境界] = { 属性名 = 数值 } 块。
	fazhenPropBlockRe = regexp.MustCompile(`(?s)\n\t\[(\d+)\]\s*=\s*\{(.*?)\n\t\},?`)
	fazhenPropItemRe  = regexp.MustCompile(`(\w+)\s*=\s*(\d+)`)
)

// ParseItemCounts 解析 "ZH00103":50, "ZH00297":15 形式的物品组合。
func ParseItemCounts(s string) []ItemCount {
	out := make([]ItemCount, 0, 3)
	for _, m := range itemCountRe.FindAllStringSubmatch(s, -1) {
		n, err := strconv.ParseUint(m[2], 10, 32)
		if err != nil {
			continue
		}
		out = append(out, ItemCount{Item: m[1], Count: uint32(n)})
	}
	return out
}

func loadFazhenConfigs() {
	fazhenCfgList = nil
	fazhenPropRange = map[int32]map[string]int32{}

	if raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_fazhen_config.lua.dec"); err == nil {
		for _, m := range fazhenBlockRe.FindAllStringSubmatch(string(raw), -1) {
			cfg := FazhenCfg{}
			for _, f := range fazhenNumFieldRe.FindAllStringSubmatch(m[1], -1) {
				n, err := strconv.ParseInt(f[2], 10, 32)
				if err != nil {
					continue
				}
				switch f[1] {
				case "cost":
					cfg.Cost = int32(n)
				case "jingjie":
					cfg.Jingjie = int32(n)
				case "lock_cash1":
					cfg.LockCash1 = int32(n)
				case "lock_cash2":
					cfg.LockCash2 = int32(n)
				}
			}
			for _, f := range fazhenStrFieldRe.FindAllStringSubmatch(m[1], -1) {
				v := strings.ReplaceAll(f[2], `\"`, `"`)
				switch f[1] {
				case "item_type":
					cfg.ItemType = v
				case "stuff1":
					cfg.Stuff1 = ParseItemCounts(v)
				case "stuff2":
					cfg.Stuff2 = ParseItemCounts(v)
				case "stuff3":
					cfg.Stuff3 = ParseItemCounts(v)
				case "stuff3_1":
					cfg.Stuff3_1 = ParseItemCounts(v)
				case "stuff3_2":
					cfg.Stuff3_2 = ParseItemCounts(v)
				}
			}
			// 空块（例如文件尾部杂项）不进入配置表。
			if cfg.Jingjie == 0 && cfg.ItemType == "" {
				continue
			}
			fazhenCfgList = append(fazhenCfgList, cfg)
		}
	}

	if raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_fazhen_prop.lua.dec"); err == nil {
		for _, m := range fazhenPropBlockRe.FindAllStringSubmatch(string(raw), -1) {
			jj, err := strconv.ParseInt(m[1], 10, 32)
			if err != nil {
				continue
			}
			props := map[string]int32{}
			for _, f := range fazhenPropItemRe.FindAllStringSubmatch(m[2], -1) {
				n, err := strconv.ParseInt(f[2], 10, 32)
				if err != nil {
					continue
				}
				props[f[1]] = int32(n)
			}
			if len(props) > 0 {
				fazhenPropRange[int32(jj)] = props
			}
		}
	}
}

// FazhenConfigAt 按 1 基下标取法阵配置（与客户端数组下标一致）；越界返回 ok=false。
func FazhenConfigAt(idx int32) (FazhenCfg, bool) {
	fazhenCfgOnce.Do(loadFazhenConfigs)
	if idx <= 0 || int(idx) > len(fazhenCfgList) {
		return FazhenCfg{}, false
	}
	return fazhenCfgList[idx-1], true
}

// FazhenActivityLoot 杀妖活动（沙界副本、承塔）胜利掉落的祭炼材料。
// 每场：主材料×2，副材料各×1；该境界无配置时返回 nil。
func FazhenActivityLoot(jj int32) []ItemCount {
	stuff := FazhenStuffForJingjie(jj)
	if len(stuff) == 0 {
		return nil
	}
	out := make([]ItemCount, 0, len(stuff))
	for i, it := range stuff {
		n := uint32(1)
		if i == 0 {
			n = 2
		}
		out = append(out, ItemCount{Item: it.Item, Count: n})
	}
	return out
}

// FazhenStuffForJingjie 返回该境界第一条配置的 3 级祭炼材料组合。
// 兑换（1105）用它把 QC{境界}201 换成祭炼材料。
func FazhenStuffForJingjie(jj int32) []ItemCount {
	fazhenCfgOnce.Do(loadFazhenConfigs)
	for i := range fazhenCfgList {
		if fazhenCfgList[i].Jingjie == jj {
			out := make([]ItemCount, len(fazhenCfgList[i].Stuff3))
			copy(out, fazhenCfgList[i].Stuff3)
			return out
		}
	}
	return nil
}

// FazhenPropRange 返回该境界的属性基准值表（属性名→基准值）的副本。
func FazhenPropRange(jj int32) map[string]int32 {
	fazhenCfgOnce.Do(loadFazhenConfigs)
	src := fazhenPropRange[jj]
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]int32, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
