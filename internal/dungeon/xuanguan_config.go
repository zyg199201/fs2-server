package dungeon

// xuanguan_config.go —— 无极玄关 100 层配置。
//
// 数据源：embed/data/xuanguan_config.json
// 每 10 层为里程碑（奖励加倍），第 100 层为特殊层（史诗奖励）。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"sync"
)

// XuanGuanItemReward 物品奖励配置
type XuanGuanItemReward struct {
	// Type 是客户端物品 cType（365 的 cType，也是 1115 reward_t.type /
	// set_item_image 的资源键，如 ZH00137）。空串 = 奖励数据待补，不入包也不上预览。
	Type        string  `json:"type"`
	ID          int32   `json:"id"` // 旧数字 id，仅兼容旧配置，不再用于下发
	Count       int32   `json:"count"`
	Probability float64 `json:"probability"`
	Grade       int32   `json:"grade"` // 1115 奖励预览的品级提示（0 = 不显示）
	Name        string  `json:"name"`
}

// XuanGuanEnemyConfig 敌方数值（数据驱动，禁止在 Go 里硬编码公式）
type XuanGuanEnemyConfig struct {
	HPPerLevel int32    `json:"hp_per_level"`
	MPPerLevel int32    `json:"mp_per_level"`
	Shapes     []int32  `json:"shapes"`
	SkillIDs   []string `json:"skill_ids"`
}

// XuanGuanLevelConfig 单层配置
type XuanGuanLevelConfig struct {
	Level        int32                `json:"level"`
	Monsters     []string             `json:"monsters"`
	MonsterCount int32                `json:"monster_count"`
	MonsterLevel int32                `json:"monster_level"`
	ExpReward    int32                `json:"exp_reward"`
	CashReward   int32                `json:"cash_reward"`
	ItemRewards  []XuanGuanItemReward `json:"item_rewards"`
	IsMilestone  bool                 `json:"is_milestone"`
}

// XuanGuanSkipCost 跳层费用配置。
// 权威口径是 YuanbaoPerLevel（与客户端 challenge_jump_panel 的
// (max-min+1)*yuanbao_level 一致）；旧的分组字段仅用于兼容旧配置。
type XuanGuanSkipCost struct {
	YuanbaoPerLevel int32 `json:"yuanbao_per_level"`
	LevelsPerGroup  int32 `json:"levels_per_group"`
	YuanbaoPerGroup int32 `json:"yuanbao_per_group"`
}

// XuanGuanConfig 顶层配置
type XuanGuanConfig struct {
	Meta struct {
		Version string `json:"version"`
		Note    string `json:"note"`
	} `json:"meta"`
	TotalLevels         int32 `json:"total_levels"`
	DailyChallengeLimit int32 `json:"daily_challenge_limit"`
	// ItemPickCount 每层从 item_rewards 中必得的物品数量（2026-12-06「6 选 4」）。
	// 0 = 默认 4。
	ItemPickCount int32                  `json:"item_pick_count"`
	Enemy         XuanGuanEnemyConfig    `json:"enemy"`
	SkipCost      XuanGuanSkipCost       `json:"skip_cost"`
	Levels        []*XuanGuanLevelConfig `json:"levels"`

	// 内部索引
	levelsByNum map[int32]*XuanGuanLevelConfig
}

var (
	xuanGuanConfigOnce sync.Once
	xuanGuanConfig     *XuanGuanConfig
	xuanGuanConfigErr  error
)

// LoadXuanGuanConfig 加载无极玄关配置（单例）
func LoadXuanGuanConfig() *XuanGuanConfig {
	xuanGuanConfigOnce.Do(func() {
		xuanGuanConfig, xuanGuanConfigErr = loadXuanGuanConfigFromFS(assets.EmbedAll)
	})
	if xuanGuanConfigErr != nil {
		return nil
	}
	return xuanGuanConfig
}

// MustLoadXuanGuanConfig 启动时强校验：配置缺失/非法直接退出进程，
// 不允许带着零值配置跑起来（玩家会看到无法挑战且无任何提示）。
func MustLoadXuanGuanConfig() {
	if LoadXuanGuanConfig() == nil {
		log.Fatalf("xuanguan: 配置加载失败: %v", xuanGuanConfigErr)
	}
}

func loadXuanGuanConfigFromFS(fsys fs.FS) (*XuanGuanConfig, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/xuanguan_config.json")
	if err != nil {
		return nil, fmt.Errorf("读 xuanguan_config.json: %w", err)
	}
	var cfg XuanGuanConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 xuanguan_config.json: %w", err)
	}
	// 构建索引
	cfg.levelsByNum = make(map[int32]*XuanGuanLevelConfig, len(cfg.Levels))
	for _, lvl := range cfg.Levels {
		cfg.levelsByNum[lvl.Level] = lvl
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// validate 校验配置合法性。缺字段/层号断档/数值非法一律拒绝加载，
// 避免运行期用零值配置生成不可玩的关卡（项目要求配置非法必须启动报错）。
func (c *XuanGuanConfig) validate() error {
	if c.TotalLevels <= 0 {
		return fmt.Errorf("xuanguan: total_levels 必须 > 0，实际 %d", c.TotalLevels)
	}
	if c.DailyChallengeLimit <= 0 {
		return fmt.Errorf("xuanguan: daily_challenge_limit 必须 > 0，实际 %d", c.DailyChallengeLimit)
	}
	// 每层必得物品数：缺省 4（6 选 4）。
	if c.ItemPickCount <= 0 {
		c.ItemPickCount = 4
	}
	if len(c.Levels) != int(c.TotalLevels) {
		return fmt.Errorf("xuanguan: levels 数量 %d 与 total_levels %d 不一致", len(c.Levels), c.TotalLevels)
	}
	seen := make(map[int32]bool, len(c.Levels))
	for _, lvl := range c.Levels {
		if lvl == nil {
			return fmt.Errorf("xuanguan: levels 中存在空层配置")
		}
		if lvl.Level < 1 || lvl.Level > c.TotalLevels {
			return fmt.Errorf("xuanguan: 层号 %d 越界（1-%d）", lvl.Level, c.TotalLevels)
		}
		if seen[lvl.Level] {
			return fmt.Errorf("xuanguan: 层号 %d 重复", lvl.Level)
		}
		seen[lvl.Level] = true
		if lvl.MonsterCount <= 0 || len(lvl.Monsters) == 0 {
			return fmt.Errorf("xuanguan: 第%d层怪物配置为空（monster_count=%d, monsters=%d）",
				lvl.Level, lvl.MonsterCount, len(lvl.Monsters))
		}
		if lvl.ExpReward < 0 || lvl.CashReward < 0 {
			return fmt.Errorf("xuanguan: 第%d层奖励为负", lvl.Level)
		}
		for i, it := range lvl.ItemRewards {
			if it.Count <= 0 {
				return fmt.Errorf("xuanguan: 第%d层第%d个物品 count 必须 > 0", lvl.Level, i+1)
			}
			if it.Probability < 0 || it.Probability > 1 {
				return fmt.Errorf("xuanguan: 第%d层第%d个物品 probability=%v 越界", lvl.Level, i+1, it.Probability)
			}
		}
	}
	for lv := int32(1); lv <= c.TotalLevels; lv++ {
		if !seen[lv] {
			return fmt.Errorf("xuanguan: 缺少第%d层配置", lv)
		}
	}
	if c.Enemy.HPPerLevel <= 0 || c.Enemy.MPPerLevel <= 0 {
		return fmt.Errorf("xuanguan: enemy.hp_per_level/mp_per_level 必须 > 0")
	}
	if len(c.Enemy.Shapes) == 0 {
		return fmt.Errorf("xuanguan: enemy.shapes 不能为空")
	}
	// 兼容旧的分组计费：换算成「每层单价」，与客户端 UI 公式一致。
	if c.SkipCost.YuanbaoPerLevel <= 0 {
		if c.SkipCost.LevelsPerGroup > 0 && c.SkipCost.YuanbaoPerGroup > 0 {
			c.SkipCost.YuanbaoPerLevel = (c.SkipCost.YuanbaoPerGroup + c.SkipCost.LevelsPerGroup - 1) / c.SkipCost.LevelsPerGroup
		}
	}
	if c.SkipCost.YuanbaoPerLevel <= 0 {
		return fmt.Errorf("xuanguan: skip_cost.yuanbao_per_level 必须 > 0")
	}
	return nil
}

// GetXuanGuanLevel 查询指定层配置，无效层返回 nil
func GetXuanGuanLevel(level int32) *XuanGuanLevelConfig {
	cfg := LoadXuanGuanConfig()
	if cfg == nil {
		return nil
	}
	return cfg.levelsByNum[level]
}
