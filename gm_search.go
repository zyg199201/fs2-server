package fs2server

import (
	itembag "fs2server/internal/bag"
	"sort"
	"strconv"
	"strings"
)

// gm_search.go —— GM 控制台的物品搜索。
//
// 数据源是 item_meta.go 启动时从客户端 info_*_item.lua.dec（16 张表）解析进内存的
// 全表 itemMetaByType，不另建索引，保证与背包/发放口径一致（同源，不漂移）。
//
// 搜索口径（2026-12-11 扩展）：
//   - q：按空白切词，**每个词都要命中**（AND）；词对 cType/Name/Desc 做不区分大小写子串匹配；
//   - 功能词别名：记不住物品名时搜「回血」「蓝药」「礼包」等，直接落到对应分类；
//   - cat：功能分类（Cat* 常量），支持 "equip:PE" 这种「大类:前缀」二级键；
//   - quality：品质档（"0".."4"，对应 grow）；
//   - limit/offset：分页，返回 total（过滤后总数）供前端翻页。

// gmSearchDefaultLimit 是未指定 limit 时的返回上限。
const gmSearchDefaultLimit = 50

// gmSearchAliases 是"记不住物品名"时的功能词别名 → 分类键。
// 只在整个关键字与别名完全相等时生效（避免把「内丹」当普通关键词搜时行为怪异）。
//
// 注意别放单字词（如「药」「任务」）：整串命中会把分类直接劫持，GM 搜「药王鼎」
// 时只会看到药品列表，反而找不到东西。别名一律 ≥2 字且不是高频物品名。
var gmSearchAliases = map[string]string{
	"回血": itembag.CatDrug, "加血": itembag.CatDrug, "血药": itembag.CatDrug, "补血": itembag.CatDrug,
	"回蓝": itembag.CatDrug, "加蓝": itembag.CatDrug, "蓝药": itembag.CatDrug, "补蓝": itembag.CatDrug,
	"礼包": itembag.CatGift, "首充": itembag.CatGift,
	"内丹":  itembag.CatNeidan,
	"飞行器": itembag.CatFly, "坐骑": itembag.CatFly,
	"图饰":   itembag.CatTattoo,
	"升级材料": itembag.CatUpgrade, "制作图纸": itembag.CatUpgrade,
	"灵材":   itembag.CatMaterial,
	"任务物品": itembag.CatTask,
	"宝石":   itembag.CatGem,
}

// GmItem 是搜索结果里一件物品的展示字段。
type GmItem struct {
	CType     string `json:"cType"`
	Name      string `json:"name"`
	Desc      string `json:"desc"`
	Kind      uint8  `json:"kind"`
	Grow      int32  `json:"grow"`
	MaxAmount uint32 `json:"maxAmount"`
	Cat       string `json:"cat"`
	Quality   string `json:"quality"` // 中文品质名（无/精良/稀有/紫色/橙色）
	Source    string `json:"source"`  // 来源表，排障用
	// Usable 表示该物品"右键使用"在服务端有没有落地；false 时界面要提示，
	// 避免 GM 发出去才发现玩家点了没反应。
	Usable     bool   `json:"usable"`
	UsableNote string `json:"usableNote"`
}

// GmItemQuery 是一次物品查询的参数。
type GmItemQuery struct {
	Q       string
	Cat     string // 大类键，或 "equip:PE" 形式的二级键
	Quality string // "0".."4"，空 = 全部
	Limit   int
	Offset  int
	// OnlyUsable 只返回服务端右键有落地的物品（GM 发放前排查用）。
	OnlyUsable bool
}

// gmItemOf 把内存元数据转成展示结构。
func gmItemOf(m itembag.ItemMeta) GmItem {
	usable, note := ItemUsable(m.CType)
	return GmItem{
		CType:      m.CType,
		Name:       m.Name,
		Desc:       m.Desc,
		Kind:       m.Kind,
		Grow:       m.Grow,
		MaxAmount:  m.MaxAmount,
		Cat:        m.Cat,
		Quality:    ItemQualityName(m.Grow),
		Source:     m.Source,
		Usable:     usable,
		UsableNote: note,
	}
}

// SearchItemsQuery 按分类/品质/关键字过滤全物品表，返回当页结果与过滤后总数。
//
// 与旧 SearchItems 的区别：先收集全部命中再排序分页（因为要报 total），
// 10719 条规模下开销可忽略。offset 越界返回空切片但 total 正确。
func SearchItemsQuery(q GmItemQuery) ([]GmItem, int) {
	if err := itembag.EnsureItemMeta(); err != nil {
		return []GmItem{}, 0
	}

	// 别名：整个关键字命中别名时，把意图翻译成分类，关键字不再参与词面匹配。
	needleRaw := strings.TrimSpace(q.Q)
	catFilter, prefixFilter := gmSplitCatKey(q.Cat)
	if len(needleRaw) > 0 {
		if aliasCat, ok := gmSearchAliases[needleRaw]; ok && catFilter == "" {
			catFilter = aliasCat
			needleRaw = ""
		}
	}
	needles := strings.Fields(strings.ToLower(needleRaw))

	out := make([]GmItem, 0, 128)
	for cType, m := range itembag.ItemMetaMap() {
		if catFilter != "" && m.Cat != catFilter {
			continue
		}
		if prefixFilter != "" && !strings.HasPrefix(cType, prefixFilter) {
			continue
		}
		if q.Quality != "" && strconv.Itoa(int(m.Grow)) != q.Quality {
			continue
		}
		if q.OnlyUsable {
			if usable, _ := ItemUsable(cType); !usable {
				continue
			}
		}
		if len(needles) > 0 && !gmMatchAll(needles, cType, m) {
			continue
		}
		out = append(out, gmItemOf(m))
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].CType < out[j].CType
	})

	total := len(out)
	limit := q.Limit
	if limit <= 0 {
		limit = gmSearchDefaultLimit
	}
	if q.Offset >= total {
		return []GmItem{}, total
	}
	end := q.Offset + limit
	if end > total {
		end = total
	}
	return out[q.Offset:end], total
}

// gmSplitCatKey 把 "equip:PE" 拆成 ("equip","PE")；无冒号时前缀为空。
func gmSplitCatKey(cat string) (kind, prefix string) {
	if i := strings.IndexByte(cat, ':'); i >= 0 {
		return cat[:i], cat[i+1:]
	}
	return cat, ""
}

// gmMatchAll 判断物品是否同时命中所有关键词（AND）。
func gmMatchAll(needles []string, cType string, m itembag.ItemMeta) bool {
	blob := strings.ToLower(cType + "\x00" + m.Name + "\x00" + m.Desc)
	for _, n := range needles {
		if !strings.Contains(blob, n) {
			return false
		}
	}
	return true
}

// SearchItems 是旧接口的兼容包装（无分类/品质过滤，按 limit 截断）。
func SearchItems(q string, limit int) []GmItem {
	items, _ := SearchItemsQuery(GmItemQuery{Q: q, Limit: limit})
	return items
}

// GmCategory 是分类树的一个节点。
type GmCategory struct {
	Key      string       `json:"key"`
	Name     string       `json:"name"`
	Count    int          `json:"count"`
	Children []GmCategory `json:"children,omitempty"`
}

// 装备二级分类的 cType 前缀（旧版装备按前缀分系；新版装备不细分）。
var gmEquipPrefixes = []struct {
	key  string
	name string
}{
	{"GE", "通用装备 GE"},
	{"PE", "PE 系列"},
	{"BE", "BE 系列"},
	{"PT", "PT 系列"},
	{"BT", "BT 系列"},
	{"OE", "OE 系列"},
}

// GmCategories 返回分类树：14 个顶层大类，装备带 6 个前缀子项。
// 计数按 itemMetaByType 实时统计；顶层合计等于物品总数（子项只是装备内部的再切分，
// 不重复计入合计）。
func GmCategories() []GmCategory {
	if err := itembag.EnsureItemMeta(); err != nil {
		return []GmCategory{}
	}
	byCat := map[string]int{}
	byPrefix := map[string]int{}
	for cType, m := range itembag.ItemMetaMap() {
		byCat[m.Cat]++
		if m.Cat == itembag.CatEquip {
			if len(cType) >= 2 {
				byPrefix[cType[:2]]++
			}
		}
	}

	equipChildren := make([]GmCategory, 0, len(gmEquipPrefixes))
	for _, p := range gmEquipPrefixes {
		equipChildren = append(equipChildren, GmCategory{
			Key:   itembag.CatEquip + ":" + p.key,
			Name:  p.name,
			Count: byPrefix[p.key],
		})
	}

	// 顺序固定（前端按此顺序渲染）。
	return []GmCategory{
		{Key: itembag.CatEquip, Name: "装备", Count: byCat[itembag.CatEquip], Children: equipChildren},
		{Key: itembag.CatNormal, Name: "普通物品", Count: byCat[itembag.CatNormal]},
		{Key: itembag.CatTreasure, Name: "宝物", Count: byCat[itembag.CatTreasure]},
		{Key: itembag.CatGem, Name: "宝石", Count: byCat[itembag.CatGem]},
		{Key: itembag.CatTask, Name: "任务物品", Count: byCat[itembag.CatTask]},
		{Key: itembag.CatDrug, Name: "药品", Count: byCat[itembag.CatDrug]},
		{Key: itembag.CatGift, Name: "礼包", Count: byCat[itembag.CatGift]},
		{Key: itembag.CatNeidan, Name: "内丹", Count: byCat[itembag.CatNeidan]},
		{Key: itembag.CatBuff, Name: "修行增益", Count: byCat[itembag.CatBuff]},
		{Key: itembag.CatFly, Name: "飞行器", Count: byCat[itembag.CatFly]},
		{Key: itembag.CatTattoo, Name: "图饰", Count: byCat[itembag.CatTattoo]},
		{Key: itembag.CatUpgrade, Name: "升级材料", Count: byCat[itembag.CatUpgrade]},
		{Key: itembag.CatExchange, Name: "兑换材料", Count: byCat[itembag.CatExchange]},
		{Key: itembag.CatMaterial, Name: "灵材", Count: byCat[itembag.CatMaterial]},
	}
}
