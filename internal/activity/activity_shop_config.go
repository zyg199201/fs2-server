package activity

// activity_shop_config.go —— 赏金商店（info_view_activity_goods）与
// 赏金足迹档位（info_view_activity_footprint + embed/data/activity_footprint_rewards.json）。
//
// 客户端「宝物店」面板（panel2/main_ui/activity_view_goods_panel）按
// data.info_view_activity_goods 渲染商品：type（物品 cType）、name、count、price
// （price 单位是赏金点）。兑换走 898 rpc_server_task_panel_buy_item(cType, count)。
//
// 足迹 8 档里只有偶数下标可领（20/40/60/80/100/120/140/160），客户端按
// index/2 映射成按钮 btn_get_1..4，899 的入参就是这个 j（1..4）。
// 档位数值（value_limit）从 footprint 表解析；奖励道具没有结构化字段
// （原表只有 item_str_tips 中文文案），所以单独落到 data/activity_footprint_rewards.json。
//
// 文案里的「X 点活力」暂不发：服务端没有活力属性（生活职业未做），
// 只发道具，等生活职业批次再补。

import (
	"encoding/json"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	"log"
	"regexp"
	"strconv"
	"sync"
)

// ActivityGoods 赏金商店一条商品。
type ActivityGoods struct {
	Index int32  // 数组下标（1 起）
	Type  string // 物品 cType
	Name  string // 显示名
	Count int32  // 一次兑换给几个
	Price uint64 // 单价（赏金点）
}

// ActivityRewardItem 一条奖励道具。
type ActivityRewardItem struct {
	Type  string `json:"type"`
	Count int32  `json:"count"`
}

var (
	activityShopOnce sync.Once

	activityGoods       []ActivityGoods
	activityGoodsByType map[string]*ActivityGoods

	// activityFootValue：j（1..4）→ 该档位需要的赏金点数（40/80/120/160）。
	activityFootValue map[int32]uint64
	// activityFootReward：j（1..4）→ 奖励道具。
	activityFootReward map[int32][]ActivityRewardItem
)

var (
	activityGoodsBlockRe = regexp.MustCompile(`(?s)\r?\n\t\{\r?\n(.*?)\r?\n\t\},?`)
	activityGoodsTypeRe  = regexp.MustCompile(`type\s*=\s*"(.*?)"`)
	activityGoodsNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	activityGoodsCntRe   = regexp.MustCompile(`\bcount\s*=\s*(-?\d+)`)
	activityGoodsPriceRe = regexp.MustCompile(`\bprice\s*=\s*(-?\d+)`)
	activityFootLimitRe  = regexp.MustCompile(`\bvalue_limit\s*=\s*(-?\d+)`)
)

// ActivityGoodsList 返回赏金商店全量商品（按 Index 升序，即表内顺序）。
func ActivityGoodsList() []ActivityGoods {
	activityShopOnce.Do(loadActivityShop)
	return activityGoods
}

// ActivityGoodsByCType 按物品 cType 查商品（898 兑换只认这个键）。
func ActivityGoodsByCType(cType string) (ActivityGoods, bool) {
	activityShopOnce.Do(loadActivityShop)
	g, ok := activityGoodsByType[cType]
	if !ok || g == nil {
		return ActivityGoods{}, false
	}
	return *g, true
}

// ActivityFootValueLimit 返回档位 j 需要的赏金点数。
func ActivityFootValueLimit(j int32) (uint64, bool) {
	activityShopOnce.Do(loadActivityShop)
	v, ok := activityFootValue[j]
	return v, ok
}

// ActivityFootRewards 返回档位 j 的奖励道具清单。
func ActivityFootRewards(j int32) []ActivityRewardItem {
	activityShopOnce.Do(loadActivityShop)
	return activityFootReward[j]
}

func loadActivityShop() {
	activityGoodsByType = map[string]*ActivityGoods{}
	activityFootValue = map[int32]uint64{}
	activityFootReward = map[int32][]ActivityRewardItem{}

	if raw, err := assets.EmbedAll.ReadFile("embed/info/info_view_activity_goods.lua.dec"); err != nil {
		log.Printf("activity_shop: 读 info_view_activity_goods 失败: %v", err)
	} else {
		for i, m := range activityGoodsBlockRe.FindAllStringSubmatch(string(raw), -1) {
			body := m[1]
			g := ActivityGoods{Index: int32(i + 1)}
			if v := activityGoodsTypeRe.FindStringSubmatch(body); v != nil {
				g.Type = v[1]
			}
			if v := activityGoodsNameRe.FindStringSubmatch(body); v != nil {
				g.Name = config.DecodeLuaStr(v[1])
			}
			g.Count = int32(activityLuaInt(activityGoodsCntRe, body))
			g.Price = uint64(activityLuaInt(activityGoodsPriceRe, body))
			if g.Type == "" || g.Price == 0 || g.Count <= 0 {
				log.Printf("activity_shop: 商品 %d 配置不完整（type=%q price=%d count=%d），跳过",
					g.Index, g.Type, g.Price, g.Count)
				continue
			}
			activityGoods = append(activityGoods, g)
		}
		for i := range activityGoods {
			activityGoodsByType[activityGoods[i].Type] = &activityGoods[i]
		}
	}

	if raw, err := assets.EmbedAll.ReadFile("embed/info/info_view_activity_footprint.lua.dec"); err != nil {
		log.Printf("activity_shop: 读 info_view_activity_footprint 失败: %v", err)
	} else {
		for i, m := range activityGoodsBlockRe.FindAllStringSubmatch(string(raw), -1) {
			index := int32(i + 1)
			if index%2 != 0 {
				continue // 奇数档只点亮图标，不可领
			}
			limit := uint64(activityLuaInt(activityFootLimitRe, m[1]))
			if limit == 0 {
				continue
			}
			activityFootValue[index/2] = limit
		}
	}

	raw, err := assets.EmbedAll.ReadFile("embed/data/activity_footprint_rewards.json")
	if err != nil {
		log.Printf("activity_shop: 读 activity_footprint_rewards.json 失败: %v", err)
	} else {
		var f struct {
			Tiers []struct {
				J     int32                `json:"j"`
				Items []ActivityRewardItem `json:"items"`
			} `json:"tiers"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			log.Printf("activity_shop: 解析 activity_footprint_rewards.json 失败: %v", err)
		} else {
			for _, t := range f.Tiers {
				if t.J <= 0 {
					continue
				}
				activityFootReward[t.J] = t.Items
			}
		}
	}

	log.Printf("activity_shop: 载入 %d 件商品、%d 个赏金档位、%d 组档位奖励",
		len(activityGoods), len(activityFootValue), len(activityFootReward))
}

// luaInt 取第一个整型捕获组，失败返回 0。
func activityLuaInt(re *regexp.Regexp, body string) int {
	m := re.FindStringSubmatch(body)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[1], 10, 32)
	if err != nil {
		return 0
	}
	return int(n)
}
