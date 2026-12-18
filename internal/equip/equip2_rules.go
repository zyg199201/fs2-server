package equip

// equip2_rules.go —— 新版装备的服务端规则表（embed/data/equip_rules.json）。
//
// 客户端把「装备组 id / 背包布局 / 配置字段到属性名的映射」写在 Lua 代码里，
// 服务端不复制这些常量：一律从本规则表读取，缺项或非法直接返回错误，
// main 启动期调用 LoadEquipRules 失败即退出，避免带着半套规则运行。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	"io/fs"
	"strconv"
	"sync"
)

// EquipGroupRules 装备组规则。
type EquipGroupRules struct {
	StartID        int32  `json:"startId"`          // 内置组起始 id（客户端 501）
	BuiltinCount   int32  `json:"builtinCount"`     // 内置组数量（门派三系）
	DefaultCurrent int32  `json:"defaultCurrentId"` // 登录默认当前组
	MaxCustom      int32  `json:"maxCustom"`        // 允许多少个自定义组
	NamePrefix     string `json:"namePrefix"`       // 内置组默认名（前缀 + 序号）
}

// EquipBagRules 装备背包位号规则。
type EquipBagRules struct {
	FirstBag   int32 `json:"firstBag"`   // 起始背包页（客户端 1）
	BagCount   int32 `json:"bagCount"`   // 可使用页数
	SlotPerBag int32 `json:"slotPerBag"` // 每页格数
}

// EquipCollectSetRule 新版套装的收集奖励（旧套装表 info_equipset_config 里没有 10xxxx）。
type EquipCollectSetRule struct {
	SlotCount int32  `json:"slotCount"` // 需要点亮的部位数；0 表示按装备配置自动统计
	RewardK   string `json:"rewardK"`
	RewardV   int64  `json:"rewardV"`
	RewardK2  string `json:"rewardK2"`
	RewardV2  int64  `json:"rewardV2"`
}

// EquipCollectRules 套装收集加成规则。
//
// 客户端只展示 reward_v/2（主属性）与 reward_v2/2（副属性），
// 且 reward_v2 需大于 secondaryMinValue 才显示；服务端按同一口径合并。
type EquipCollectRules struct {
	Enabled           bool                           `json:"enabled"`
	RequireFullSet    bool                           `json:"requireFullSet"`
	Ratio             float64                        `json:"ratio"`
	SecondaryMinValue int64                          `json:"secondaryMinValue"`
	RewardKeyMap      map[string]string              `json:"rewardKeyMap"` // 旧套装属性键别名 → 服务端属性键
	NewSets           map[string]EquipCollectSetRule `json:"newSets"`      // 新版套装 id → 收集奖励
}

// EquipLegacyJingjieStep 等级 → 境界的换算规则。
type EquipLegacyJingjieStep struct {
	MaxLevel int32 `json:"maxLevel"`
	Divisor  int32 `json:"divisor"` // 大于 0 时按 ceil(level/divisor)
	Value    int32 `json:"value"`   // divisor 为 0 时取固定值
}

// EquipLegacyStrengthenRules 旧装备强化规则（数值来自客户端 UI 常量）。
//
// 强化材料 cType 不在这里配置：客户端把「每个境界 × 五行」的候选材料写在
// info_strengthen_material，把每件装备的五行优先级写在 info_strengthen_prior_s*，
// 服务端按优先级最低的五行查表即可。
type EquipLegacyStrengthenRules struct {
	StoneType     string     `json:"stoneType"` // 相生石
	MaxCap        int32      `json:"maxCap"`
	MaxJingjieCap int32      `json:"maxJingjieCap"`
	MaxGrow       int32      `json:"maxGrow"`
	StoneCount    [][]int64  `json:"stoneCount"`    // [境界-1][品质档-1]
	Cash          [][]int64  `json:"cash"`          // [境界-1][品质档-1]
	RateAddByGrow []int64    `json:"rateAddByGrow"` // [品质档-1]
	FuTypeByGrow  [][]string `json:"fuTypeByGrow"`  // [品质档-1][境界-1]
}

// EquipLegacyMaterialTransformRules 材料降级/升级比例。
type EquipLegacyMaterialTransformRules struct {
	DegradeTo   int64 `json:"degradeTo"`
	UpgradeBase int64 `json:"upgradeBase"`
}

// EquipLegacyBoxReward 宝盒拆解奖励。
type EquipLegacyBoxReward struct {
	Item  string `json:"item"`
	Count int64  `json:"count"`
}

// EquipLegacyBoxRules 旧宝盒开启/拆解规则。
//
// 客户端只负责展示 608 下发的费用与装备列表，费用和拆解产物没有 UI 常量，
// 这里按品质档（宝盒 grow）配置占位值，后续可按真机数据直接调整。
type EquipLegacyBoxRules struct {
	DepartmentOrder    []string                 `json:"departmentOrder"`    // 客户端派系页签顺序
	CostCashByGrow     []int64                  `json:"costCashByGrow"`     // 铜钱，按 grow-1
	CostYuanbaoByGrow  []int64                  `json:"costYuanbaoByGrow"`  // 元宝，-1 表示不可用元宝
	SplitRewardsByGrow [][]EquipLegacyBoxReward `json:"splitRewardsByGrow"` // 拆解奖励，按 grow-1
}

// EquipLegacyRefineAttr 熔炼属性池的一项。
type EquipLegacyRefineAttr struct {
	Key  int32 `json:"key"`  // 客户端 prop_index_to_name 下标（1 基）
	Min  int64 `json:"min"`  // 属性值下限
	Max  int64 `json:"max"`  // 属性值上限
	Grow int32 `json:"grow"` // 品质档（客户端用于染色）
}

// EquipLegacyRefineRules 旧装备熔炼/替换属性规则。
//
// 消耗来自客户端熔炼面板：相生石 ×5、碎片按境界（4→ZH00320/ZH00505，
// 5→ZH00392/ZH00506），锁定 1 个属性多扣 1 个碎片、2 个多扣 3 个。
// 新属性池没有客户端常量，这里配置占位范围供后续调整。
type EquipLegacyRefineRules struct {
	MaxLock           int32                   `json:"maxLock"`
	StoneType         string                  `json:"stoneType"`
	StoneCount        int64                   `json:"stoneCount"`
	LockExtra         []int64                 `json:"lockExtra"`         // [锁数量] → 额外碎片
	FragmentByJingjie map[string][]string     `json:"fragmentByJingjie"` // 境界 → 可用碎片（首个为主）
	AttrCountMin      int32                   `json:"attrCountMin"`
	AttrCountMax      int32                   `json:"attrCountMax"`
	AttrPool          []EquipLegacyRefineAttr `json:"attrPool"`
}

// EquipLegacyJingjieRules 等级 → 境界换算规则集合。
type EquipLegacyJingjieRules struct {
	Steps []EquipLegacyJingjieStep `json:"steps"`
}

// EquipLegacyRules 旧装备系统（P7）规则。
type EquipLegacyRules struct {
	GrowByQuality     map[string]int32                  `json:"growByQuality"`
	Jingjie           EquipLegacyJingjieRules           `json:"jingjie"`
	Strengthen        EquipLegacyStrengthenRules        `json:"strengthen"`
	MaterialTransform EquipLegacyMaterialTransformRules `json:"materialTransform"`
	Box               EquipLegacyBoxRules               `json:"box"`
	Refine            EquipLegacyRefineRules            `json:"refine"`
}

// EquipGrowthMaxCountRules 强化上限：level_limit 为 1/10 时用特例值，其余直接用等级。
type EquipGrowthMaxCountRules struct {
	Level1   int32 `json:"level1"`
	Level10  int32 `json:"level10"`
	UseLevel bool  `json:"useLevel"`
}

// EquipGrowthStrengthenRules P3 强化规则。
type EquipGrowthStrengthenRules struct {
	MaxCount     EquipGrowthMaxCountRules `json:"maxCount"`
	StoneType    string                   `json:"stoneType"`
	CashPerLevel int64                    `json:"cashPerLevel"`
}

// EquipGrowthOrangeRules P4 镶金规则。
type EquipGrowthOrangeRules struct {
	MaxCount      int32   `json:"maxCount"`
	FragmentType  string  `json:"fragmentType"`
	FallbackRatio float64 `json:"fallbackRatio"`
	CashPerLevel  int64   `json:"cashPerLevel"`
}

// EquipGrowthUpgradeRules P5 升阶规则。
type EquipGrowthUpgradeRules struct {
	Cash int64 `json:"cash"`
}

// EquipGrowthGemType 宝石前缀 → 属性映射。
type EquipGrowthGemType struct {
	Key      string `json:"key"`
	PerLevel int64  `json:"perLevel"`
}

// EquipGrowthGemMergeRules 宝石合成规则。
// 客户端合成面板的铜钱公式为 (level+1)^2*10，数值由 cashByLevel 提供；
// 6 级升 7 级只需 2 颗，其余等级 3 颗。
type EquipGrowthGemMergeRules struct {
	MaxLevel      int32   `json:"maxLevel"`
	Count         int32   `json:"count"`
	CountAtLevel6 int32   `json:"countAtLevel6"`
	BatchCount    int32   `json:"batchCount"`
	CashByLevel   []int64 `json:"cashByLevel"`
}

// EquipGemAttrDef 宝石属性池的一项：显示标签 + 实际加成的属性键（可为属性组）。
type EquipGemAttrDef struct {
	Label string   `json:"label"`
	Keys  []string `json:"keys"`
	Scale int64    `json:"scale"` // 0 视为 1；-1 表示负向（如减速度）
}

// EquipGemQualityRules 极品度取值范围；品质参与数值，默认值用于新宝石。
type EquipGemQualityRules struct {
	Default int32 `json:"default"`
	Min     int32 `json:"min"`
	Max     int32 `json:"max"`
}

// EquipGemCostRules 一次宝石操作的消耗（铜钱按等级、道具按固定数或每级数）。
type EquipGemCostRules struct {
	CashPerLevel      int64 `json:"cashPerLevel"`
	ItemCount         int64 `json:"itemCount"`
	ItemCountPerLevel int64 `json:"itemCountPerLevel"`
}

// EquipGemRimeRules 结晶/批量结晶规则。
type EquipGemRimeRules struct {
	ItemType       string            `json:"itemType"`
	Normal         EquipGemCostRules `json:"normal"`
	Pro            EquipGemCostRules `json:"pro"`
	Multi          EquipGemCostRules `json:"multi"`
	MultiPro       EquipGemCostRules `json:"multiPro"`
	CandidateCount int32             `json:"candidateCount"`
	ProRolls       int32             `json:"proRolls"`
	GoodQuality    int32             `json:"goodQuality"`
}

// EquipGemChangeAttrRules 切换属性/高级结晶规则。
type EquipGemChangeAttrRules struct {
	ItemType string            `json:"itemType"`
	NewCost  EquipGemCostRules `json:"newCost"`
	OldCost  EquipGemCostRules `json:"oldCost"`
}

// EquipGemReplaceColorRules 焕彩（改色）规则。
type EquipGemReplaceColorRules struct {
	ItemType string            `json:"itemType"`
	Cost     EquipGemCostRules `json:"cost"`
}

// EquipGrowthGemRules P6 宝石规则。
type EquipGrowthGemRules struct {
	HolesByGrow             []int32                       `json:"holesByGrow"`              // 按品质档 grow-1
	SuitEquipBonusHole      int32                         `json:"suitEquipBonusHole"`       // 套装装备额外孔
	HoleColorsByPlace       [][]int32                     `json:"holeColorsByPlace"`        // 部位 → 孔位颜色
	EmbedCashPerLevelSquare int64                         `json:"embedCashPerLevelSquared"` // 镶嵌铜钱 = 等级² × 该值
	TakedownCash            int64                         `json:"takedownCash"`
	EmbedLevelByGemLevel    []int32                       `json:"embedLevelByGemLevel"` // 宝石等级-1 → 装备等级门槛
	Quality                 EquipGemQualityRules          `json:"quality"`
	Rime                    EquipGemRimeRules             `json:"rime"`
	ChangeAttr              EquipGemChangeAttrRules       `json:"changeAttr"`
	ReplaceColor            EquipGemReplaceColorRules     `json:"replaceColor"`
	AttrDefs                map[string]EquipGemAttrDef    `json:"attrDefs"`
	AttrPools               map[string][]string           `json:"attrPools"` // 颜色前缀 → AttrID 列表
	Types                   map[string]EquipGrowthGemType `json:"types"`
	Merge                   EquipGrowthGemMergeRules      `json:"merge"`
}

// EquipGrowthRules 新版装备成长（P3-P6）规则。
type EquipGrowthRules struct {
	PropExKeys map[string]string          `json:"propExKeys"`
	Strengthen EquipGrowthStrengthenRules `json:"strengthen"`
	Orange     EquipGrowthOrangeRules     `json:"orange"`
	Upgrade    EquipGrowthUpgradeRules    `json:"upgrade"`
	Gem        EquipGrowthGemRules        `json:"gem"`
}

// EquipRules 装备规则总表。
// EquipDurabilityRules 耐久损耗规则（新旧装备共用一套）。
//
// 原版客户端只显示耐久（tips 里的 x/120），损耗由服务端结算；
// 这里把点数做成可配置，默认胜利 1 点、失败 5 点，可随时按体感调整。
type EquipDurabilityRules struct {
	Enabled  bool  `json:"enabled"`
	LossWin  int32 `json:"lossWin"`
	LossLose int32 `json:"lossLose"`
	// RepairCash 每缺 1 点耐久的修理费（金钱），按装备品质首字母分档；
	// 缺省回退到 repairCashPerPoint（5）。旧装备与新版共用这张表。
	RepairCash map[string]int64 `json:"repairCash"`
}

type EquipRules struct {
	Version      int                  `json:"version"`
	EquipVersion int32                `json:"equipVersion"`
	Groups       EquipGroupRules      `json:"groups"`
	Departments  map[string][]string  `json:"departments"` // 门派 id → 三系顺序（与客户端 DEPART_LIST 一致）
	Bag          EquipBagRules        `json:"bag"`
	Messages     map[string]string    `json:"messages"`   // 提示文案（背包满/门派不符等）
	AttrFields   map[string]string    `json:"attrFields"` // 装备配置字段名 → 属性名
	Collect      EquipCollectRules    `json:"collect"`    // 收集/套装加成
	Growth       EquipGrowthRules     `json:"growth"`     // 新版装备成长（P3-P6）
	Legacy       EquipLegacyRules     `json:"legacy"`     // 旧装备强化/材料转化
	Durability   EquipDurabilityRules `json:"durability"` // 耐久损耗（新旧共用）
}

var (
	equipRulesOnce sync.Once
	equipRulesVal  *EquipRules
	equipRulesErr  error
)

func loadEquipRules() error {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/equip_rules.json")
	if err != nil {
		return fmt.Errorf("equip_rules: 读取规则表失败: %w", err)
	}
	var r EquipRules
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("equip_rules: 解析规则表失败: %w", err)
	}
	if err := r.Validate(); err != nil {
		return err
	}
	equipRulesVal = &r
	return nil
}

func (r *EquipRules) Validate() error {
	if r.Version <= 0 {
		return fmt.Errorf("equip_rules: version 非法")
	}
	if r.EquipVersion <= 0 {
		return fmt.Errorf("equip_rules: equipVersion 非法")
	}
	if r.Groups.StartID <= 0 || r.Groups.BuiltinCount <= 0 || r.Groups.MaxCustom < 0 {
		return fmt.Errorf("equip_rules: groups 配置非法")
	}
	if r.Groups.DefaultCurrent < r.Groups.StartID ||
		r.Groups.DefaultCurrent >= r.Groups.StartID+r.Groups.BuiltinCount {
		return fmt.Errorf("equip_rules: groups.defaultCurrentId 不在内置组范围内")
	}
	if r.Groups.NamePrefix == "" {
		return fmt.Errorf("equip_rules: groups.namePrefix 为空")
	}
	// 门派三系顺序（客户端 DEPART_LIST）：每个门派必须恰好配置 builtinCount 个非空系别，
	// 用于把装备按 department 归位到对应的内置装备组。缺失即启动失败。
	if len(r.Departments) == 0 {
		return fmt.Errorf("equip_rules: departments 为空")
	}
	for schoolKey, list := range r.Departments {
		school, err := strconv.Atoi(schoolKey)
		if err != nil || school <= 0 {
			return fmt.Errorf("equip_rules: departments 门派键 %q 非法", schoolKey)
		}
		if int32(len(list)) != r.Groups.BuiltinCount {
			return fmt.Errorf("equip_rules: departments[%s] 系别数量=%d，应为 %d", schoolKey, len(list), r.Groups.BuiltinCount)
		}
		seen := map[string]bool{}
		for _, dep := range list {
			if dep == "" || seen[dep] {
				return fmt.Errorf("equip_rules: departments[%s] 存在空系别或重复系别", schoolKey)
			}
			seen[dep] = true
		}
	}
	if r.Bag.FirstBag <= 0 || r.Bag.BagCount <= 0 || r.Bag.SlotPerBag <= 0 {
		return fmt.Errorf("equip_rules: bag 配置非法")
	}
	if len(r.AttrFields) == 0 {
		return fmt.Errorf("equip_rules: attrFields 为空")
	}
	if r.Collect.Enabled {
		if r.Collect.Ratio <= 0 || r.Collect.Ratio > 1 {
			return fmt.Errorf("equip_rules: collect.ratio 必须在 (0,1] 内")
		}
		if r.Collect.SecondaryMinValue < 0 {
			return fmt.Errorf("equip_rules: collect.secondaryMinValue 非法")
		}
		resolve := func(key string) string {
			if mapped := r.Collect.RewardKeyMap[key]; mapped != "" {
				return mapped
			}
			return key
		}
		for alias, mapped := range r.Collect.RewardKeyMap {
			if alias == "" || mapped == "" {
				return fmt.Errorf("equip_rules: collect.rewardKeyMap 存在空项")
			}
			if _, ok := config.PropNameToID(mapped); !ok {
				return fmt.Errorf("equip_rules: collect.rewardKeyMap[%s]=%s 非法", alias, mapped)
			}
		}
		for id, set := range r.Collect.NewSets {
			if set.SlotCount <= 0 {
				return fmt.Errorf("equip_rules: collect.newSets[%s].slotCount 非法", id)
			}
			if set.RewardK == "" && set.RewardK2 == "" {
				return fmt.Errorf("equip_rules: collect.newSets[%s] 没有奖励属性", id)
			}
			if set.RewardK != "" {
				if _, ok := config.PropNameToID(resolve(set.RewardK)); !ok {
					return fmt.Errorf("equip_rules: collect.newSets[%s].rewardK 非法", id)
				}
			}
			if set.RewardK2 != "" {
				if _, ok := config.PropNameToID(resolve(set.RewardK2)); !ok {
					return fmt.Errorf("equip_rules: collect.newSets[%s].rewardK2 非法", id)
				}
			}
			if set.RewardV < 0 || set.RewardV2 < 0 {
				return fmt.Errorf("equip_rules: collect.newSets[%s] 奖励值非法", id)
			}
		}
	}
	if err := r.Growth.validate(); err != nil {
		return err
	}
	if err := r.Legacy.validate(); err != nil {
		return err
	}
	requiredMessages := []string{"bagFull", "notInBag", "wrongSchool", "levelTooLow", "invalidGroup", "notWorn"}
	for _, key := range requiredMessages {
		if r.Messages[key] == "" {
			return fmt.Errorf("equip_rules: messages.%s 为空", key)
		}
	}
	if err := config.LoadPropRule(); err != nil {
		return err
	}
	for field, prop := range r.AttrFields {
		if field == "" || prop == "" {
			return fmt.Errorf("equip_rules: attrFields 存在空项")
		}
		if _, ok := config.PropNameToID(prop); !ok {
			return fmt.Errorf("equip_rules: attrFields[%q]=%q 在属性映射表中不存在", field, prop)
		}
	}
	return nil
}

// validate 校验新版装备成长规则表完整性。
func (g *EquipGrowthRules) validate() error {
	if len(g.PropExKeys) == 0 {
		return fmt.Errorf("equip_rules: growth.propExKeys 为空")
	}
	for label, prop := range g.PropExKeys {
		if label == "" || prop == "" {
			return fmt.Errorf("equip_rules: growth.propExKeys 存在空项")
		}
		if _, ok := config.PropNameToID(prop); !ok {
			return fmt.Errorf("equip_rules: growth.propExKeys[%s]=%s 非法", label, prop)
		}
	}
	st := g.Strengthen
	if st.MaxCount.Level1 <= 0 || st.MaxCount.Level10 <= 0 {
		return fmt.Errorf("equip_rules: growth.strengthen.maxCount 非法")
	}
	if st.StoneType == "" {
		return fmt.Errorf("equip_rules: growth.strengthen.stoneType 为空")
	}
	if st.CashPerLevel < 0 {
		return fmt.Errorf("equip_rules: growth.strengthen.cashPerLevel 非法")
	}
	o := g.Orange
	if o.MaxCount <= 0 {
		return fmt.Errorf("equip_rules: growth.orange.maxCount 非法")
	}
	if o.FragmentType == "" {
		return fmt.Errorf("equip_rules: growth.orange.fragmentType 为空")
	}
	if o.FallbackRatio < 0 || o.FallbackRatio > 1 {
		return fmt.Errorf("equip_rules: growth.orange.fallbackRatio 必须在 [0,1] 内")
	}
	if o.CashPerLevel < 0 {
		return fmt.Errorf("equip_rules: growth.orange.cashPerLevel 非法")
	}
	if g.Upgrade.Cash < 0 {
		return fmt.Errorf("equip_rules: growth.upgrade.cash 非法")
	}
	gem := g.Gem
	if len(gem.HolesByGrow) < 4 {
		return fmt.Errorf("equip_rules: growth.gem.holesByGrow 至少 4 档")
	}
	for grow, holes := range gem.HolesByGrow {
		if holes < 0 {
			return fmt.Errorf("equip_rules: growth.gem.holesByGrow[%d] 非法", grow)
		}
	}
	if gem.SuitEquipBonusHole < 0 {
		return fmt.Errorf("equip_rules: growth.gem.suitEquipBonusHole 非法")
	}
	if len(gem.HoleColorsByPlace) == 0 {
		return fmt.Errorf("equip_rules: growth.gem.holeColorsByPlace 为空")
	}
	for place, colors := range gem.HoleColorsByPlace {
		if len(colors) < 3 {
			return fmt.Errorf("equip_rules: growth.gem.holeColorsByPlace[%d] 少于 3 个孔色", place)
		}
		for hole, color := range colors {
			if color < 1 || color > 7 {
				return fmt.Errorf("equip_rules: growth.gem.holeColorsByPlace[%d][%d]=%d 非法", place, hole, color)
			}
		}
	}
	if gem.EmbedCashPerLevelSquare < 0 || gem.TakedownCash < 0 {
		return fmt.Errorf("equip_rules: growth.gem 费用非法")
	}
	if len(gem.EmbedLevelByGemLevel) < 7 {
		return fmt.Errorf("equip_rules: growth.gem.embedLevelByGemLevel 至少 7 档")
	}
	for i, lv := range gem.EmbedLevelByGemLevel {
		if lv < 0 {
			return fmt.Errorf("equip_rules: growth.gem.embedLevelByGemLevel[%d] 非法", i)
		}
	}
	if gem.Quality.Min <= 0 || gem.Quality.Default < gem.Quality.Min || gem.Quality.Default > gem.Quality.Max {
		return fmt.Errorf("equip_rules: growth.gem.quality 非法")
	}
	checkCost := func(name string, c EquipGemCostRules) error {
		if c.CashPerLevel < 0 || c.ItemCount < 0 || c.ItemCountPerLevel < 0 {
			return fmt.Errorf("equip_rules: growth.gem.%s 费用非法", name)
		}
		if c.ItemCount == 0 && c.ItemCountPerLevel == 0 {
			return fmt.Errorf("equip_rules: growth.gem.%s 道具消耗为 0", name)
		}
		return nil
	}
	if gem.Rime.ItemType == "" {
		return fmt.Errorf("equip_rules: growth.gem.rime.itemType 为空")
	}
	for name, c := range map[string]EquipGemCostRules{
		"rime.normal": gem.Rime.Normal, "rime.pro": gem.Rime.Pro,
		"rime.multi": gem.Rime.Multi, "rime.multiPro": gem.Rime.MultiPro,
	} {
		if err := checkCost(name, c); err != nil {
			return err
		}
	}
	if gem.Rime.CandidateCount <= 0 || gem.Rime.CandidateCount > 10 {
		return fmt.Errorf("equip_rules: growth.gem.rime.candidateCount 非法")
	}
	if gem.Rime.ProRolls < 1 {
		return fmt.Errorf("equip_rules: growth.gem.rime.proRolls 非法")
	}
	if gem.Rime.GoodQuality < gem.Quality.Min || gem.Rime.GoodQuality > gem.Quality.Max {
		return fmt.Errorf("equip_rules: growth.gem.rime.goodQuality 非法")
	}
	if gem.ChangeAttr.ItemType == "" {
		return fmt.Errorf("equip_rules: growth.gem.changeAttr.itemType 为空")
	}
	for name, c := range map[string]EquipGemCostRules{
		"changeAttr.newCost": gem.ChangeAttr.NewCost, "changeAttr.oldCost": gem.ChangeAttr.OldCost,
	} {
		if err := checkCost(name, c); err != nil {
			return err
		}
	}
	if gem.ReplaceColor.ItemType == "" {
		return fmt.Errorf("equip_rules: growth.gem.replaceColor.itemType 为空")
	}
	if err := checkCost("replaceColor.cost", gem.ReplaceColor.Cost); err != nil {
		return err
	}
	if len(gem.AttrDefs) == 0 {
		return fmt.Errorf("equip_rules: growth.gem.attrDefs 为空")
	}
	for id, def := range gem.AttrDefs {
		if id == "" || def.Label == "" || len(def.Keys) == 0 {
			return fmt.Errorf("equip_rules: growth.gem.attrDefs[%s] 非法", id)
		}
		if def.Scale < -1 || def.Scale > 1 {
			return fmt.Errorf("equip_rules: growth.gem.attrDefs[%s].scale 只能是 -1/0/1", id)
		}
		for _, key := range def.Keys {
			if _, ok := config.PropNameToID(key); !ok {
				return fmt.Errorf("equip_rules: growth.gem.attrDefs[%s].keys 含非法属性 %s", id, key)
			}
		}
	}
	if len(gem.AttrPools) == 0 {
		return fmt.Errorf("equip_rules: growth.gem.attrPools 为空")
	}
	for prefix, pool := range gem.AttrPools {
		if len(prefix) != 4 {
			return fmt.Errorf("equip_rules: growth.gem.attrPools 前缀 %q 必须是 4 个字符", prefix)
		}
		if len(pool) == 0 {
			return fmt.Errorf("equip_rules: growth.gem.attrPools[%s] 为空", prefix)
		}
		for _, id := range pool {
			if _, ok := gem.AttrDefs[id]; !ok {
				return fmt.Errorf("equip_rules: growth.gem.attrPools[%s] 引用未定义属性 %s", prefix, id)
			}
		}
	}
	if len(gem.Types) == 0 {
		return fmt.Errorf("equip_rules: growth.gem.types 为空")
	}
	for prefix, t := range gem.Types {
		if len(prefix) != 4 {
			return fmt.Errorf("equip_rules: growth.gem.types 前缀 %q 必须是 4 个字符", prefix)
		}
		if t.Key == "" {
			return fmt.Errorf("equip_rules: growth.gem.types[%s].key 为空", prefix)
		}
		if _, ok := config.PropNameToID(t.Key); !ok {
			return fmt.Errorf("equip_rules: growth.gem.types[%s].key=%s 非法", prefix, t.Key)
		}
		if t.PerLevel <= 0 {
			return fmt.Errorf("equip_rules: growth.gem.types[%s].perLevel 非法", prefix)
		}
	}
	m := gem.Merge
	if m.MaxLevel <= 1 {
		return fmt.Errorf("equip_rules: growth.gem.merge.maxLevel 非法")
	}
	if m.Count < 2 {
		return fmt.Errorf("equip_rules: growth.gem.merge.count 非法")
	}
	if m.CountAtLevel6 < 2 {
		return fmt.Errorf("equip_rules: growth.gem.merge.countAtLevel6 非法")
	}
	if m.BatchCount < 2 {
		return fmt.Errorf("equip_rules: growth.gem.merge.batchCount 非法")
	}
	if len(m.CashByLevel) < int(m.MaxLevel-1) {
		return fmt.Errorf("equip_rules: growth.gem.merge.cashByLevel 长度不足")
	}
	for i, cash := range m.CashByLevel {
		if cash < 0 {
			return fmt.Errorf("equip_rules: growth.gem.merge.cashByLevel[%d] 非法", i)
		}
	}
	return nil
}

// validate 校验旧装备规则表完整性。
func (l *EquipLegacyRules) validate() error {
	if len(l.GrowByQuality) == 0 {
		return fmt.Errorf("equip_rules: legacy.growByQuality 为空")
	}
	if len(l.Jingjie.Steps) == 0 {
		return fmt.Errorf("equip_rules: legacy.jingjie.steps 为空")
	}
	for _, s := range l.Jingjie.Steps {
		if s.MaxLevel <= 0 || (s.Divisor <= 0 && s.Value <= 0) {
			return fmt.Errorf("equip_rules: legacy.jingjie.steps 存在非法项")
		}
	}
	st := l.Strengthen
	if st.StoneType == "" {
		return fmt.Errorf("equip_rules: legacy.strengthen 材料配置为空")
	}
	if st.MaxCap <= 0 || st.MaxJingjieCap <= 0 || st.MaxGrow <= 0 {
		return fmt.Errorf("equip_rules: legacy.strengthen 上限配置非法")
	}
	// 境界上限按 jingjie.steps 的最多档位（1-5）校验，不再依赖材料表行数。
	const maxJingjieRow = 5
	if len(st.StoneCount) < maxJingjieRow || len(st.Cash) < maxJingjieRow {
		return fmt.Errorf("equip_rules: legacy.strengthen 消耗表行数不足")
	}
	for i := 0; i < maxJingjieRow; i++ {
		if len(st.StoneCount[i]) < int(st.MaxGrow) || len(st.Cash[i]) < int(st.MaxGrow) {
			return fmt.Errorf("equip_rules: legacy.strengthen 第 %d 行消耗列数不足", i+1)
		}
	}
	if len(st.RateAddByGrow) < int(st.MaxGrow) || len(st.FuTypeByGrow) < int(st.MaxGrow) {
		return fmt.Errorf("equip_rules: legacy.strengthen 概率加成配置不足")
	}
	for i := range st.RateAddByGrow {
		if st.RateAddByGrow[i] <= 0 {
			return fmt.Errorf("equip_rules: legacy.strengthen.rateAddByGrow 非法")
		}
	}
	for i := range st.FuTypeByGrow {
		if len(st.FuTypeByGrow[i]) < maxJingjieRow {
			return fmt.Errorf("equip_rules: legacy.strengthen.fuTypeByGrow 第 %d 行列数不足", i+1)
		}
	}
	if l.MaterialTransform.DegradeTo <= 0 || l.MaterialTransform.UpgradeBase <= 0 {
		return fmt.Errorf("equip_rules: legacy.materialTransform 比例非法")
	}
	if err := l.Box.validate(); err != nil {
		return err
	}
	if err := l.Refine.validate(); err != nil {
		return err
	}
	return nil
}

// validate 校验宝盒规则。
func (b *EquipLegacyBoxRules) validate() error {
	const growSlots = 4
	if len(b.DepartmentOrder) == 0 {
		return fmt.Errorf("equip_rules: legacy.box.departmentOrder 为空")
	}
	if len(b.CostCashByGrow) < growSlots || len(b.CostYuanbaoByGrow) < growSlots {
		return fmt.Errorf("equip_rules: legacy.box 费用表不足 %d 档", growSlots)
	}
	if len(b.SplitRewardsByGrow) < growSlots {
		return fmt.Errorf("equip_rules: legacy.box 拆解奖励不足 %d 档", growSlots)
	}
	for i, rewards := range b.SplitRewardsByGrow {
		if len(rewards) == 0 {
			return fmt.Errorf("equip_rules: legacy.box.splitRewardsByGrow[%d] 为空", i)
		}
		for _, r := range rewards {
			if r.Item == "" || r.Count <= 0 {
				return fmt.Errorf("equip_rules: legacy.box.splitRewardsByGrow[%d] 存在非法奖励", i)
			}
		}
	}
	return nil
}

// validate 校验熔炼规则。
func (r *EquipLegacyRefineRules) validate() error {
	if r.MaxLock < 0 {
		return fmt.Errorf("equip_rules: legacy.refine.maxLock 非法")
	}
	if r.StoneType == "" || r.StoneCount <= 0 {
		return fmt.Errorf("equip_rules: legacy.refine 相生石配置非法")
	}
	if len(r.LockExtra) < int(r.MaxLock)+1 {
		return fmt.Errorf("equip_rules: legacy.refine.lockExtra 长度不足")
	}
	if len(r.FragmentByJingjie) == 0 {
		return fmt.Errorf("equip_rules: legacy.refine.fragmentByJingjie 为空")
	}
	for j, list := range r.FragmentByJingjie {
		if len(list) == 0 {
			return fmt.Errorf("equip_rules: legacy.refine.fragmentByJingjie[%s] 为空", j)
		}
		for _, id := range list {
			if id == "" {
				return fmt.Errorf("equip_rules: legacy.refine.fragmentByJingjie[%s] 存在空项", j)
			}
		}
	}
	if r.AttrCountMin <= 0 || r.AttrCountMax < r.AttrCountMin {
		return fmt.Errorf("equip_rules: legacy.refine 属性数量范围非法")
	}
	if len(r.AttrPool) == 0 {
		return fmt.Errorf("equip_rules: legacy.refine.attrPool 为空")
	}
	for _, p := range r.AttrPool {
		if p.Key <= 0 || p.Min < 0 || p.Max < p.Min || p.Grow <= 0 {
			return fmt.Errorf("equip_rules: legacy.refine.attrPool 存在非法项 key=%d", p.Key)
		}
	}
	return nil
}

// LoadEquipRules 解析并缓存装备规则表；失败返回错误（main 启动期校验）。
func LoadEquipRules() error {
	equipRulesOnce.Do(func() { equipRulesErr = loadEquipRules() })
	return equipRulesErr
}

// EquipRulesTable 返回已加载的规则表；未加载时尝试加载，失败返回 nil。
func EquipRulesTable() *EquipRules {
	if err := LoadEquipRules(); err != nil {
		return nil
	}
	return equipRulesVal
}

// EquipVersionValue 返回登录 284 下发的 equip_version（来自规则表）。
func EquipVersionValue() int32 {
	if r := EquipRulesTable(); r != nil {
		return r.EquipVersion
	}
	return 0
}
