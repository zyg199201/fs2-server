package bag

// item_price.go —— 出售价格表（embed/info/info_item_price.lua.dec）。
//
// 客户端用同一张表展示售价；服务端在 858 出售时按同口径计算，避免两边
// 价格不一致。price_type：0=铜钱，1=功勋，2=不可出售。

import (
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"regexp"
	"strconv"
	"sync"
)

// ItemPriceInfo 一件物品的出售价格。
type ItemPriceInfo struct {
	Price     uint32
	PriceType int32
}

var (
	itemPriceOnce sync.Once
	itemPriceByID map[string]ItemPriceInfo
	itemPriceErr  error

	itemPriceBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{2,3}\d{4,5})\s*=\s*\{(.*?)\n\t\},`)
	itemPriceFieldRe = regexp.MustCompile(`(?m)^\s*([a-z_]+)\s*=\s*(-?\d+)\s*,?\s*$`)
)

func loadItemPrices() {
	itemPriceByID = map[string]ItemPriceInfo{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_item_price.lua.dec")
	if err != nil {
		itemPriceErr = fmt.Errorf("读 info_item_price: %w", err)
		return
	}
	for _, m := range itemPriceBlockRe.FindAllStringSubmatch(string(raw), -1) {
		var info ItemPriceInfo
		for _, f := range itemPriceFieldRe.FindAllStringSubmatch(m[2], -1) {
			v, _ := strconv.Atoi(f[2])
			switch f[1] {
			case "price":
				if v > 0 {
					info.Price = uint32(v)
				}
			case "price_type":
				info.PriceType = int32(v)
			}
		}
		itemPriceByID[m[1]] = info
	}
	if len(itemPriceByID) == 0 {
		itemPriceErr = fmt.Errorf("info_item_price 为空")
	}
}

// MustLoadItemPrices 启动强校验：价格表读取失败直接退出。
func MustLoadItemPrices() {
	itemPriceOnce.Do(loadItemPrices)
	if itemPriceErr != nil {
		log.Fatalf("item_price: 加载失败: %v", itemPriceErr)
	}
}

// ItemPrice 查询出售价格；未知物品返回 ok=false。
func ItemPrice(cType string) (uint32, int32, bool) {
	itemPriceOnce.Do(loadItemPrices)
	if itemPriceErr != nil {
		return 0, 0, false
	}
	info, ok := itemPriceByID[cType]
	return info.Price, info.PriceType, ok
}
