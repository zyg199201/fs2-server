// npc_shop.go —— NPC 商店（药店）配置与 804 商品列表下发。
//
// 数据源：embed/data/npc_shops.json（由 tmp/generate_npc_shop_config.py 生成）
// 协议：
//   - 804 rpc_client_goods_list(npc_id, aPages, cCurpage, goods_list, section_id)
//     其中 goods_list 元素为 shop_goods_t：cType/pos/amount/price_type/price
//   - 806 rpc_server_buy 的购买校验由 handlers/npc_shop.go 完成

package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"strings"
	"sync"
)

// NPCShopGood 一件商店商品（对应客户端 shop_goods_t 的展示字段）。
type NPCShopGood struct {
	CType     string `json:"cType"`
	Name      string `json:"name"`
	Price     int64  `json:"price"`
	Tab       int32  `json:"tab"`
	Pos       int32  `json:"pos"`
	Amount    int32  `json:"amount"`     // -1 = 无限库存
	PriceType int32  `json:"price_type"` // 0 = 金钱，1 = 功德
}

// NPCShop 一个 NPC 的商店配置。
type NPCShop struct {
	NPCName   string        `json:"npc_name"`
	Title     string        `json:"title"`
	SectionID int32         `json:"section_id"`
	Tabs      []string      `json:"tabs"`
	Goods     []NPCShopGood `json:"goods"`
}

type npcShopFile struct {
	Meta struct {
		Version string `json:"version"`
		Note    string `json:"note"`
	} `json:"meta"`
	Shops []*NPCShop `json:"shops"`
}

var (
	npcShopOnce sync.Once
	npcShopData *npcShopFile
	npcShopErr  error
)

// LoadNPCShops 加载商店配置（单例）。
func LoadNPCShops() *npcShopFile {
	npcShopOnce.Do(func() {
		npcShopData, npcShopErr = loadNPCShopsFromFS(assets.EmbedAll)
	})
	if npcShopErr != nil {
		return nil
	}
	return npcShopData
}

// MustLoadNPCShops 启动强校验：配置缺失/非法直接退出，避免玩家点药店无反应。
func MustLoadNPCShops() {
	if LoadNPCShops() == nil {
		log.Fatalf("npc_shop: 配置加载失败: %v", npcShopErr)
	}
}

func loadNPCShopsFromFS(fsys fs.FS) (*npcShopFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/npc_shops.json")
	if err != nil {
		return nil, fmt.Errorf("读 npc_shops.json: %w", err)
	}
	var cfg npcShopFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 npc_shops.json: %w", err)
	}
	if len(cfg.Shops) == 0 {
		return nil, fmt.Errorf("npc_shop: shops 不能为空")
	}
	for _, shop := range cfg.Shops {
		if shop == nil || shop.NPCName == "" {
			return nil, fmt.Errorf("npc_shop: 存在空 shop 或 npc_name 为空")
		}
		if len(shop.Tabs) == 0 {
			return nil, fmt.Errorf("npc_shop: %s 缺少页签", shop.NPCName)
		}
		if len(shop.Goods) == 0 {
			return nil, fmt.Errorf("npc_shop: %s 商品为空", shop.NPCName)
		}
		for _, g := range shop.Goods {
			if g.CType == "" || g.Price <= 0 || g.Pos <= 0 {
				return nil, fmt.Errorf("npc_shop: %s 商品非法 cType=%q price=%d pos=%d",
					shop.NPCName, g.CType, g.Price, g.Pos)
			}
		}
	}
	return &cfg, nil
}

// NPCShopForName 按 NPC 名字（去掉首尾空格后包含匹配）找商店。
func NPCShopForName(name string) *NPCShop {
	cfg := LoadNPCShops()
	if cfg == nil {
		return nil
	}
	n := strings.TrimSpace(name)
	if n == "" {
		return nil
	}
	for _, shop := range cfg.Shops {
		if shop.NPCName != "" && (n == shop.NPCName || strings.Contains(n, shop.NPCName)) {
			return shop
		}
	}
	return nil
}

// NPCShopSectionExists 判断 section_id 是否对应一个已配置的商店分店。
func NPCShopSectionExists(sectionID int32) bool {
	cfg := LoadNPCShops()
	if cfg == nil || sectionID <= 0 {
		return false
	}
	for _, shop := range cfg.Shops {
		if shop.SectionID == sectionID {
			return true
		}
	}
	return false
}

// FindNPCShopGood 按 section_id + cType 找商品；sectionID 为 0 时忽略该条件。
func FindNPCShopGood(sectionID int32, cType string) (*NPCShop, *NPCShopGood, bool) {
	cfg := LoadNPCShops()
	if cfg == nil || cType == "" {
		return nil, nil, false
	}
	for _, shop := range cfg.Shops {
		if sectionID != 0 && shop.SectionID != sectionID {
			continue
		}
		for i := range shop.Goods {
			if shop.Goods[i].CType == cType {
				return shop, &shop.Goods[i], true
			}
		}
	}
	return nil, nil, false
}

// BuildNPCGoodsList 构造 804 rpc_client_goods_list。
// 客户端字段顺序：npc_id、页签数组、当前页、商品数组、section_id。
// 每个商品按 shop_goods_t：cType、pos、amount、price_type、price。
func BuildNPCGoodsList(npcID int32, shop *NPCShop) []byte {
	p := u32LE(804)
	p = append(p, i32LE(npcID)...)
	p = append(p, u32LE(uint32(len(shop.Tabs)))...)
	for _, tab := range shop.Tabs {
		p = append(p, strLE(tab)...)
	}
	p = append(p, i32LE(1)...) // cCurpage
	p = append(p, u32LE(uint32(len(shop.Goods)))...)
	for _, g := range shop.Goods {
		p = append(p, strLE(g.CType)...)
		p = append(p, i32LE(g.Pos)...)
		p = append(p, i32LE(g.Amount)...)
		p = append(p, i32LE(g.PriceType)...)
		p = append(p, i32LE(int32(g.Price))...)
	}
	return append(p, i32LE(shop.SectionID)...)
}
