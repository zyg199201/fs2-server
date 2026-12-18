package fs2server

// ability.go —— 实力值（战力）计算。
//
// 数据源：embed/data/ability_config.json（三套权重：hero / summon / fabao）。
// 设计文档：docs/superpowers/specs/2026-12-08-实力值计算与显示-design.md。
//
// 口径：属性加权求和。原版公式已失传（Python 基线 stub_login.py 写死
// fightpoint=0；客户端无公式表，只负责原样显示；攻略存档无样本），
// 故这是自定口径，权重可调。三套分开是因为人物与灵兽量级不同：
// 实测 60 级 人物 攻击 1200 / 速度 300，灵兽 攻击 1837 / 速度 3101。
//
// 三处消费：
//   - 人物 i_attribute 第 58 位 iAbility（CharAttributes 末尾追加）；
//   - 灵兽 406 summon_t.fightpoint（实时算，含已激活技能增量）；
//   - 法宝 fabao_iprop 第 48 位 iFightPoint（境界基数 + Props 加权）。
//
// 一律实时算、不落库：属性会因换装、激活技能、心法变动，落库必然过期。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	"io/fs"
	"log"
	"math"
	"regexp"
	"strings"
	"sync"
)

// AbilityWeights 是一套属性权重表：属性名 → 系数。
type AbilityWeights map[string]float64

// AbilityTier 是一套口径（英雄/灵兽/法宝）：权重 + 兜底基数。
type AbilityTier struct {
	// LevelBase 结果 ≤0 时的兜底值（防配置全零导致面板显示 0）。
	LevelBase int32          `json:"level_base"`
	Weights   AbilityWeights `json:"weights"`
}

// AbilityConfig 是三套口径的集合。
type AbilityConfig struct {
	Version int            `json:"version"`
	Meta    map[string]any `json:"meta"`
	Hero    AbilityTier    `json:"hero"`
	Summon  AbilityTier    `json:"summon"`
	Fabao   struct {
		// JingjieBase 法宝境界基数：实力 = 境界基数×境界 + Props 加权。
		// 法宝 Props 当前多为空（祭炼系统半成品），靠基数保证不显示 0。
		JingjieBase int32          `json:"jingjie_base"`
		Weights     AbilityWeights `json:"weights"`
	} `json:"fabao"`
}

var (
	abilityConfigOnce sync.Once
	abilityConfig     *AbilityConfig
	abilityConfigErr  error
)

// LoadAbilityConfig 加载实力权重配置（单例）。
func LoadAbilityConfig() *AbilityConfig {
	abilityConfigOnce.Do(func() {
		abilityConfig, abilityConfigErr = loadAbilityConfigFromFS(assets.EmbedAll)
	})
	if abilityConfigErr != nil {
		return nil
	}
	return abilityConfig
}

// MustLoadAbilityConfig 启动时强校验：配置缺失/非法直接退出进程。
// 与 xuanguan_config 同口径——不允许带着零权重跑起来（面板会全 0 且无提示）。
func MustLoadAbilityConfig() {
	if LoadAbilityConfig() == nil {
		log.Fatalf("ability: 配置加载失败: %v", abilityConfigErr)
	}
}

func loadAbilityConfigFromFS(fsys fs.FS) (*AbilityConfig, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/ability_config.json")
	if err != nil {
		return nil, fmt.Errorf("读 ability_config.json: %w", err)
	}
	var cfg AbilityConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 ability_config.json: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// validate 校验三套权重齐全、非负、且至少有一条非零。
func (c *AbilityConfig) validate() error {
	if c == nil {
		return fmt.Errorf("配置为空")
	}
	tiers := map[string]AbilityWeights{
		"hero":   c.Hero.Weights,
		"summon": c.Summon.Weights,
		"fabao":  c.Fabao.Weights,
	}
	for name, w := range tiers {
		if len(w) == 0 {
			return fmt.Errorf("%s 权重表为空", name)
		}
		nonZero := false
		for attr, v := range w {
			if v < 0 {
				return fmt.Errorf("%s 权重 %s=%v 为负（权重必须非负）", name, attr, v)
			}
			if v > 0 {
				nonZero = true
			}
		}
		if !nonZero {
			return fmt.Errorf("%s 权重全为 0", name)
		}
	}
	if c.Fabao.JingjieBase < 0 {
		return fmt.Errorf("fabao.jingjie_base=%d 为负", c.Fabao.JingjieBase)
	}
	return nil
}

// AbilityOf 按权重表对无符号属性求加权和（人物口径）。
// base 是兜底值：结果 ≤0 时返回它（配置全零或属性全空时不显示负数/0）。
// 四舍五入取整，避免“差一点不达标”的观感。
func AbilityOf(weights AbilityWeights, attrs map[string]uint64, base int32) int32 {
	if len(weights) == 0 || len(attrs) == 0 {
		return base
	}
	signed := make(map[string]int64, len(attrs))
	for k, v := range attrs {
		signed[k] = int64(v)
	}
	return AbilityOfSigned(weights, signed, base)
}

// AbilityOfSigned 同 AbilityOf，但属性值可为负（灵兽：基础属性 + 技能增量合并后）。
// 单个属性值为负时按 0 计入——防一个减益被动把整体拉成负数。
func AbilityOfSigned(weights AbilityWeights, attrs map[string]int64, base int32) int32 {
	if len(weights) == 0 || len(attrs) == 0 {
		return base
	}
	var sum float64
	for attr, w := range weights {
		if w == 0 {
			continue
		}
		v := attrs[attr]
		if v <= 0 {
			continue // 缺失或负值：按 0 计
		}
		sum += float64(v) * w
	}
	out := int64(math.Round(sum))
	if out <= 0 {
		return base
	}
	if out > math.MaxInt32 {
		out = math.MaxInt32
	}
	return int32(out)
}

// ---- 属性表 ↔ 命名映射（人物 i_attribute 用） ----

// AbilityAttrsFromValues 把 i_attribute 的 [key,value] 列表按 prop_rule 反解成
// 属性名 → 值，供加权求和用。这样自动包含装备与心法合并后的结果
// （CharAttributes 里 mergeEquipAttrBonus / mergeXinfaAttrBonus 已经写过）。
func AbilityAttrsFromValues(values [][2]int32) map[string]uint64 {
	out := make(map[string]uint64, len(values))
	for _, kv := range values {
		name := config.PropIDToName(kv[0])
		if name == "" {
			continue
		}
		if kv[1] <= 0 {
			continue
		}
		out[name] = uint64(kv[1])
	}
	return out
}

// HeroAbility 返回人物实力值：按 hero 权重对最终属性加权求和。
func HeroAbility(cfg *AbilityConfig, values [][2]int32) int32 {
	if cfg == nil {
		return 0
	}
	return AbilityOf(cfg.Hero.Weights, AbilityAttrsFromValues(values), cfg.Hero.LevelBase)
}

// SummonAbility 返回灵兽实力值：基础属性 + 已激活技能增量（同面板口径）。
// 增量可为负（减属性类被动），int64 合并后单个属性负值按 0 计。
func SummonAbility(cfg *AbilityConfig, base map[string]uint64, delta map[string]int64) int32 {
	if cfg == nil {
		return 0
	}
	merged := make(map[string]int64, len(base))
	for k, v := range base {
		merged[k] = int64(v)
	}
	for k, v := range delta {
		merged[k] += v
	}
	return AbilityOfSigned(cfg.Summon.Weights, merged, cfg.Summon.LevelBase)
}

// summonFightPoint 是 406 fightpoint 的取值：基础属性 + 已激活技能增量。
// mods 就是 BuildSummonStructMap 属性叠加用的同一份（SummonPanelAttrs），
// 保证「属汲显示」与「实力值」永远同源，不会一个变了另一个没变。
func summonFightPoint(s *SummonInstance, mods map[string]int64) int32 {
	return SummonAbility(LoadAbilityConfig(), summonAttrs(s), mods)
}

// FabaoAbility 返回法宝实力值：境界基数×境界 + Props 加权。
// props 是法宝实例的属性表（key 用 fabao_prop_rule 的 1-based 下标）。
func FabaoAbility(cfg *AbilityConfig, props map[int32]int32, jingjie uint32) int32 {
	if cfg == nil {
		return 0
	}
	attrs := make(map[string]uint64, len(props))
	for k, v := range props {
		if v <= 0 {
			continue
		}
		name := FabaoPropIDToName(k)
		if name == "" {
			continue
		}
		attrs[name] = uint64(v)
	}
	base := cfg.Fabao.JingjieBase * int32(jingjie)
	return AbilityOf(cfg.Fabao.Weights, attrs, 0) + base
}

// fabaoPropRuleOnce / fabaoPropIDByName：fabao_prop_rule.lua.dec 的 map_id2name
// （1-based 下标 → 属性名）。只用于实力加权，与战斗侧 fabaoPropNames 子集互不影响。
var (
	fabaoPropRuleOnce sync.Once
	fabaoPropIDByName map[int32]string

	// fabao_prop_rule 与 data_prop_rule 是两份独立文件，正则各管一份。
	fabaoPropMapBlockRe = regexp.MustCompile(`(?s)map_id2name\s*=\s*\{(.*?)\n\}`)
	fabaoPropMapItemRe  = regexp.MustCompile(`"([^"]*)"`)
)

// FabaoPropIDToName 返回法宝属性 key 对应的属性名；未知返回空串。
func FabaoPropIDToName(id int32) string {
	fabaoPropRuleOnce.Do(loadFabaoPropRule)
	return fabaoPropIDByName[id]
}

func loadFabaoPropRule() {
	fabaoPropIDByName = make(map[int32]string)
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/fabao_prop_rule.lua.dec")
	if err != nil {
		log.Printf("ability: 法宝属性映射表读取失败（法宝实力退化为境界基数）: %v", err)
		return
	}
	m := fabaoPropMapBlockRe.FindStringSubmatch(string(raw))
	if m == nil {
		log.Printf("ability: 法宝属性映射表未找到 map_id2name")
		return
	}
	// 按位置编号（nil 占位也占一个下标）——客户端用 `map_id2name[attr.iKey]`
	// 数组索引，与 data_prop_rule 同口径。实测 iFightPoint 在第 45 位。
	idx := int32(0)
	for _, ln := range strings.Split(m[1], "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ln), ","))
		if s == "" {
			continue
		}
		idx++
		if s == "nil" {
			continue
		}
		it := fabaoPropMapItemRe.FindStringSubmatch(s)
		if it == nil || it[1] == "" {
			continue
		}
		fabaoPropIDByName[idx] = it[1]
	}
}

// FabaoPropNameToID 返回法宝属性名对应的 key（1-based，nil 占位也计数）；未知返回 0。
func FabaoPropNameToID(name string) int32 {
	fabaoPropRuleOnce.Do(loadFabaoPropRule)
	for id, n := range fabaoPropIDByName {
		if n == name {
			return id
		}
	}
	return 0
}
