package fs2server

import (
	"sort"
	"strings"
)

// gm_search.go —— GM 控制台的物品搜索。
//
// 数据源是 item_meta.go 启动时从客户端 info_*_item.lua.dec（普通/其它/任务/
// 旧装备/新装备/宝石六类）解析进内存的全表 itemMetaByType，不另建索引，
// 保证与背包/发放口径一致（同源，不漂移）。
//
// 搜索口径：对 cType / Name / Desc 做不区分大小写的子串匹配；空关键字返回
// 前 limit 条（按 Kind 再 CType 稳定排序），供 GM 浏览。limit<=0 用默认 50。

// gmSearchDefaultLimit 是空关键字/未指定 limit 时的返回上限。
const gmSearchDefaultLimit = 50

// GmItem 是搜索结果里一件物品的展示字段。
type GmItem struct {
	CType     string `json:"cType"`
	Name      string `json:"name"`
	Desc      string `json:"desc"`
	Kind      uint8  `json:"kind"`
	Grow      int32  `json:"grow"`
	MaxAmount uint32 `json:"maxAmount"`
}

// SearchItems 按关键字模糊搜索全物品表。
// q 匹配 cType / Name / Desc（不区分大小写子串）；空 q 返回前 limit 条。
// 结果按 Kind 升序、再 CType 升序稳定排序；最多返回 limit 条。
func SearchItems(q string, limit int) []GmItem {
	itemMetaOnce.Do(loadItemMeta)
	if itemMetaErr != nil || len(itemMetaByType) == 0 {
		return []GmItem{}
	}
	if limit <= 0 {
		limit = gmSearchDefaultLimit
	}

	needle := strings.ToLower(strings.TrimSpace(q))
	out := make([]GmItem, 0, limit)
	for cType, m := range itemMetaByType {
		if needle != "" && !gmMatchItem(needle, cType, m) {
			continue
		}
		out = append(out, GmItem{
			CType:     m.CType,
			Name:      m.Name,
			Desc:      m.Desc,
			Kind:      m.Kind,
			Grow:      m.Grow,
			MaxAmount: m.MaxAmount,
		})
		if len(out) >= limit && needle == "" {
			// 空关键字时尽早截断，避免遍历全表再排（数据量小，但保持稳定行为）。
			break
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].CType < out[j].CType
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// gmMatchItem 判断一件物品是否命中关键字（cType/Name/Desc 子串，忽略大小写）。
func gmMatchItem(needle, cType string, m ItemMeta) bool {
	if strings.Contains(strings.ToLower(cType), needle) {
		return true
	}
	if strings.Contains(strings.ToLower(m.Name), needle) {
		return true
	}
	if strings.Contains(strings.ToLower(m.Desc), needle) {
		return true
	}
	return false
}
