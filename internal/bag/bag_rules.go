package bag

// bag_rules.go —— 背包规则表（embed/data/bag_rules.json）。
//
// 背包页大小、初始/最大页数、默认叠加上限、出售价格类型、锁定限制与宝石拆解
// 数量全部来自这份配置，Go 里不写死。启动时强校验，非法直接退出，避免运行期
// 出现 374 下发错误的格数或拆解数量对不上客户端。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"sync"
)

// BagSellRules NPC 商店出售相关规则。
type BagSellRules struct {
	PriceTable          string            `json:"priceTable"`
	RequireKnownSection bool              `json:"requireKnownSection"`
	PriceTypeCurrency   map[string]string `json:"priceTypeCurrency"`
}

// BagLockRules 锁定物品的限制开关。
type BagLockRules struct {
	BlockDrop  bool `json:"blockDrop"`
	BlockSell  bool `json:"blockSell"`
	BlockSplit bool `json:"blockSplit"`
	BlockTrade bool `json:"blockTrade"`
}

// BagGemDecomposeRules 宝石丢弃时的拆解规则。
type BagGemDecomposeRules struct {
	ResultCType  string  `json:"resultCType"`
	CountByLevel []int32 `json:"countByLevel"`
}

// BagRules 背包规则总表。
type BagRules struct {
	PageSize        int32                `json:"pageSize"`
	InitialPages    int32                `json:"initialPages"`
	MaxPages        int32                `json:"maxPages"`
	DefaultStackMax uint32               `json:"defaultStackMax"`
	Sell            BagSellRules         `json:"sell"`
	Lock            BagLockRules         `json:"lock"`
	GemDecompose    BagGemDecomposeRules `json:"gemDecompose"`
}

var (
	bagRuleOnce sync.Once
	bagRules    *BagRules
	bagRuleErr  error
)

// LoadBagRules 加载并校验背包规则（单例）。
func LoadBagRules() (*BagRules, error) {
	bagRuleOnce.Do(func() {
		bagRules, bagRuleErr = loadBagRulesFromFS(assets.EmbedAll)
	})
	return bagRules, bagRuleErr
}

// MustLoadBagRules 启动强校验：配置缺失/非法直接退出。
func MustLoadBagRules() {
	if _, err := LoadBagRules(); err != nil {
		log.Fatalf("bag_rules: 配置加载失败: %v", err)
	}
}

// BagRule 返回全局只读规则表；加载失败时返回 nil。
func BagRule() *BagRules {
	rules, err := LoadBagRules()
	if err != nil {
		return nil
	}
	return rules
}

func loadBagRulesFromFS(fsys fs.FS) (*BagRules, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/bag_rules.json")
	if err != nil {
		return nil, fmt.Errorf("读 bag_rules.json: %w", err)
	}
	var rules BagRules
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, fmt.Errorf("解析 bag_rules.json: %w", err)
	}
	if rules.PageSize != 36 {
		return nil, fmt.Errorf("pageSize 必须为 36，实得 %d", rules.PageSize)
	}
	if rules.InitialPages < 1 || rules.MaxPages > 4 || rules.InitialPages > rules.MaxPages {
		return nil, fmt.Errorf("页数非法 initialPages=%d maxPages=%d", rules.InitialPages, rules.MaxPages)
	}
	if rules.DefaultStackMax < 1 {
		return nil, fmt.Errorf("defaultStackMax 非法: %d", rules.DefaultStackMax)
	}
	if len(rules.GemDecompose.CountByLevel) < 7 {
		return nil, fmt.Errorf("gemDecompose.countByLevel 至少 7 档，实得 %d", len(rules.GemDecompose.CountByLevel))
	}
	if rules.GemDecompose.ResultCType == "" {
		return nil, fmt.Errorf("gemDecompose.resultCType 不能为空")
	}
	if len(rules.Sell.PriceTypeCurrency) == 0 {
		return nil, fmt.Errorf("sell.priceTypeCurrency 不能为空")
	}
	return &rules, nil
}
