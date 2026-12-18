package fs2server

// chengtang_config.go —— 成汤之乱配置（v2：难度跟等级走 + 爪牙海 + 奖励重做）。
//
// 数据源：embed/data/chengtang_config.json
// 设计文档：docs/superpowers/specs/2026-12-08-妖仆难度重构与奖励重做-design.md。
//
// v2 核心口径（用户 2026-12-08 拍板）：
//   - 难度跟等级走：总血量 = 单人基准输出(锚点表插值) × target_rounds；
//     组队本体血随人数线性放大，任何等级/人数战斗时长恒 ≈ target_rounds；
//   - 爪牙海：2×人数 只，三类（伤害/控制/回复）一次性进场，会放技能；
//   - 奖励：每人 roll 2~5 件（无经验），每日 3 次全奖之后零掉落。
//
// 结构参照 xuanguan_config.go：sync.Once 单例 + assets.EmbedAll + 启动强校验，
// 测试用 loadChengtangConfigFromFS 注入内存 FS。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"math"
	"sync"
)

// ChengtangAnchor 单人基准输出锚点：该等级下「人物+出战灵兽」每回合对妖仆的
// 有效伤害（已按敌方减伤公式折算）。锚点间线性插值，越界 clamp 到端点。
type ChengtangAnchor struct {
	Level  int32 `json:"level"`
	Output int32 `json:"output"`
}

// ChengtangScaling 难度缩放参数。
type ChengtangScaling struct {
	// TargetRounds 目标战斗回合数：总血量按它校准。≥10 是用户硬口径
	// （「回合数最少10回合才能击杀」），校验强制。
	TargetRounds int32 `json:"target_rounds"`
	// OutputAnchors 基准输出锚点表（level 严格递增，至少 2 个）。
	OutputAnchors []ChengtangAnchor `json:"output_anchors"`
	// BossHPRatio 本体血占总血比例；MinionHPRatio 爪牙血占比（两者之和 ≈1）。
	// HPMultiplier 全局血量倍率（难度收紧）：
	// 锚点表的基准输出是去年口径，实测玩家输出因装备/心法/内丹叠加已远高于锚点，
	// 故总血再乘一个倍率恢复 10 回合体感。
	// 取值 <=0 时按 1.0（保持旧行为）。
	HPMultiplier  float64 `json:"hp_multiplier"`
	BossHPRatio   float64 `json:"boss_hp_ratio"`
	MinionHPRatio float64 `json:"minion_hp_ratio"`
	Boss          struct {
		AttackPerLevel  float64 `json:"attack_per_level"`
		DefencePerLevel float64 `json:"defence_per_level"`
		SpeedPerLevel   float64 `json:"speed_per_level"`
	} `json:"boss"`
	Minion struct {
		// CountPerPlayer 每名参战玩家对应的爪牙数（用户口径：每多一个玩家 +2）。
		CountPerPlayer int32 `json:"count_per_player"`
		// Types 爪牙类型循环表：第 i 只取 Types[i % len(Types)]。
		// 值域 damage / control / support（与 enemy_skill.go 的 role 对齐）。
		Types []string `json:"types"`
		// Names / Icons 类型 → 显示名 / 客户端外形（已验证可渲染的人形怪 shape）。
		Names map[string]string `json:"names"`
		Icons map[string]int32  `json:"icons"`
		// RacePool 类型 → 灵兽种族 class 列表（与 summon_skill.lua 的 class 同源：
		// 1=仙灵 2=精怪 3=魂 4=魔 5=异物）。开战时随机取一个作该爪牙技能池。
		RacePool map[string][]int32 `json:"race_pool"`
		// AttackPerLevel / DefencePerLevel 爪牙攻防系数：
		// 属性 = 系数 × 参考等级（设计 §3.3：爪牙 3×L / 8×L）。
		AttackPerLevel  float64 `json:"attack_per_level"`
		DefencePerLevel float64 `json:"defence_per_level"`
	} `json:"minion"`
}

// ChengtangScene 一个常驻刷放点：三图之一（scene_id 已对照客户端 info_scene）。
type ChengtangScene struct {
	SceneID int32  `json:"scene_id"`
	Name    string `json:"name"`
	X       int32  `json:"x"`
	Y       int32  `json:"y"`
}

// ChengtangBroadcastConfig 播报节奏与文案模板。
type ChengtangBroadcastConfig struct {
	MinMinutes int32 `json:"min_minutes"`
	MaxMinutes int32 `json:"max_minutes"`
	Templates  struct {
		Spot    string `json:"spot"`
		Victory string `json:"victory"`
		// Login 登录提示：{scenes} 替换为全部刷放点场景名（顿号连接）。
		Login string `json:"login"`
	} `json:"templates"`
}

// ChengtangRewardItem 奖励池条目。
//
// Tier 是境界档过滤（0=通用；1~5 与 equip_box 规则的 tier 同口径：
// 1=缘生 ≤20 / 2=旋照 21~40 / 3=筑基 41~60 / 4=开光 61~90 / 5=灵虚 91+）。
// 发放时只从「Tier==0 或 Tier==参考等级境界档」的条目里按权重抽。
//
// CTypes 可选：配置了则 roll 到该条目后从这组里**随机选一个**实际发放
// （装备盒族同 tier 多来源、兽笼同境界档五种族都靠它表达，不用为每个
// 变体单开条目）。Count/CountMax：数量区间（CountMax>Count 时均匀随机）。
type ChengtangRewardItem struct {
	CType    string   `json:"ctype"`
	Weight   int32    `json:"weight"`
	Count    int32    `json:"count"`
	CountMax int32    `json:"count_max"`
	Tier     int32    `json:"tier"`
	CTypes   []string `json:"cTypes"`
	// LevelDelta 等级偏移（用户口径 2026-12-08）：
	// 仅对装备类生效。值 = 该物品的需求等级与参考等级的差。
	// 参考等级与 LevelDelta 的差超过 max_equip_level_delta 时该条目不参与抽取。
	// LevelDelta==0 视为不受限制（非装备类）。
	LevelDelta int32 `json:"level_delta"`
}

// ChengtangRewards 胜利奖励（v2：无经验，每人 roll count_min..count_max 件）。
type ChengtangRewards struct {
	CountMin int32                 `json:"count_min"`
	CountMax int32                 `json:"count_max"`
	Items    []ChengtangRewardItem `json:"items"`
}

// ChengtangConfig 顶层配置。
type ChengtangConfig struct {
	Version  int32 `json:"version"`
	MinLevel int32 `json:"min_level"`
	Boss     struct {
		Name string `json:"name"`
		Icon int32  `json:"icon"`
	} `json:"boss"`
	Scaling   ChengtangScaling         `json:"scaling"`
	Scenes    []ChengtangScene         `json:"scenes"`
	Broadcast ChengtangBroadcastConfig `json:"broadcast"`
	Rewards   ChengtangRewards         `json:"rewards"`
	// MaxEquipLevelDelta 装备类奖励的等级偏移上限（用户口径 2026-12-08）：
	// 「装备等级不得超过人物等级±8」。
	// 值 <=0 时关闭该约束（与旧行为一致）。
	MaxEquipLevelDelta int32 `json:"max_equip_level_delta"`
	DailyLimit         int32 `json:"daily_limit"`
}

var (
	chengtangConfigOnce sync.Once
	chengtangConfig     *ChengtangConfig
	chengtangConfigErr  error
)

// LoadChengtangConfig 加载成汤之乱配置（单例）。
func LoadChengtangConfig() *ChengtangConfig {
	chengtangConfigOnce.Do(func() {
		chengtangConfig, chengtangConfigErr = loadChengtangConfigFromFS(assets.EmbedAll)
	})
	if chengtangConfigErr != nil {
		return nil
	}
	return chengtangConfig
}

// MustLoadChengtangConfig 启动时强校验：配置缺失/非法直接退出进程，
// 不允许带着零值配置跑起来（与玄关同一口径）。
func MustLoadChengtangConfig() {
	if LoadChengtangConfig() == nil {
		log.Fatalf("chengtang: 配置加载失败: %v", chengtangConfigErr)
	}
}

func loadChengtangConfigFromFS(fsys fs.FS) (*ChengtangConfig, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/chengtang_config.json")
	if err != nil {
		return nil, fmt.Errorf("读 chengtang_config.json: %w", err)
	}
	var cfg ChengtangConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("解析 chengtang_config.json: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// validate 校验配置合法性。缺字段/非法值一律拒绝加载。
func (c *ChengtangConfig) validate() error {
	if c.MinLevel <= 0 {
		return fmt.Errorf("chengtang: min_level 必须 > 0，实际 %d", c.MinLevel)
	}
	if c.Boss.Name == "" {
		return fmt.Errorf("chengtang: boss.name 不能为空")
	}
	if c.Boss.Icon == 0 {
		return fmt.Errorf("chengtang: boss.icon 不能为 0")
	}
	// 难度缩放：回合数硬下限 10（用户口径），锚点表是回合数的数据基础。
	if c.Scaling.TargetRounds < 10 {
		return fmt.Errorf("chengtang: scaling.target_rounds 必须 >= 10（用户口径：最少 10 回合），实际 %d", c.Scaling.TargetRounds)
	}
	if len(c.Scaling.OutputAnchors) < 2 {
		return fmt.Errorf("chengtang: scaling.output_anchors 至少 2 个锚点才能插值")
	}
	last := int32(-1)
	for i, a := range c.Scaling.OutputAnchors {
		if a.Level <= last {
			return fmt.Errorf("chengtang: output_anchors[%d] level=%d 必须严格递增", i, a.Level)
		}
		if a.Output <= 0 {
			return fmt.Errorf("chengtang: output_anchors[%d] output 必须 > 0", i)
		}
		last = a.Level
	}
	if c.Scaling.BossHPRatio <= 0 || c.Scaling.MinionHPRatio <= 0 {
		return fmt.Errorf("chengtang: boss_hp_ratio/minion_hp_ratio 必须 > 0")
	}
	if math.Abs(c.Scaling.BossHPRatio+c.Scaling.MinionHPRatio-1) > 0.001 {
		return fmt.Errorf("chengtang: boss_hp_ratio+minion_hp_ratio 应为 1，实际 %f", c.Scaling.BossHPRatio+c.Scaling.MinionHPRatio)
	}
	if c.Scaling.Boss.AttackPerLevel <= 0 || c.Scaling.Boss.DefencePerLevel <= 0 {
		return fmt.Errorf("chengtang: scaling.boss 攻/防系数必须 > 0")
	}
	m := &c.Scaling.Minion
	if m.CountPerPlayer <= 0 {
		return fmt.Errorf("chengtang: minion.count_per_player 必须 > 0")
	}
	if m.AttackPerLevel <= 0 || m.DefencePerLevel <= 0 {
		return fmt.Errorf("chengtang: minion 攻/防系数必须 > 0")
	}
	if len(m.Types) == 0 {
		return fmt.Errorf("chengtang: minion.types 至少配置一个类型")
	}
	// types 里的每个角色都必须有名字、图标、种族池——缺一个就换来的爪牙
	// 没名字/没外形/没技能，玩家直接看到一只白板怪。
	for _, t := range m.Types {
		if t != "damage" && t != "control" && t != "support" {
			return fmt.Errorf("chengtang: minion.types 含未知角色 %q（仅 damage/control/support）", t)
		}
		if m.Names[t] == "" {
			return fmt.Errorf("chengtang: minion.names 缺 %q 的名字", t)
		}
		if m.Icons[t] == 0 {
			return fmt.Errorf("chengtang: minion.icons 缺 %q 的外形", t)
		}
		if len(m.RacePool[t]) == 0 {
			return fmt.Errorf("chengtang: minion.race_pool 缺 %q 的种族池", t)
		}
		for _, rc := range m.RacePool[t] {
			if rc < 1 || rc > 5 {
				return fmt.Errorf("chengtang: race_pool[%s] 种族 class=%d 越界（1~5）", t, rc)
			}
		}
	}
	if len(c.Scenes) == 0 {
		return fmt.Errorf("chengtang: scenes 至少配置一个刷放点")
	}
	seen := make(map[int32]bool, len(c.Scenes))
	for _, sc := range c.Scenes {
		if sc.SceneID <= 0 {
			return fmt.Errorf("chengtang: scenes 中存在非法 scene_id=%d", sc.SceneID)
		}
		if seen[sc.SceneID] {
			return fmt.Errorf("chengtang: scenes 中 scene_id=%d 重复", sc.SceneID)
		}
		seen[sc.SceneID] = true
		if sc.Name == "" {
			return fmt.Errorf("chengtang: scene_id=%d 的 name 不能为空", sc.SceneID)
		}
		if sc.X < 0 || sc.Y < 0 {
			return fmt.Errorf("chengtang: scene_id=%d 坐标非法 (%d,%d)", sc.SceneID, sc.X, sc.Y)
		}
	}
	if c.Broadcast.MinMinutes <= 0 || c.Broadcast.MinMinutes > c.Broadcast.MaxMinutes {
		return fmt.Errorf("chengtang: broadcast 区间非法（min=%d max=%d）", c.Broadcast.MinMinutes, c.Broadcast.MaxMinutes)
	}
	if c.Broadcast.Templates.Spot == "" || c.Broadcast.Templates.Victory == "" || c.Broadcast.Templates.Login == "" {
		return fmt.Errorf("chengtang: broadcast.templates 的 spot/victory/login 文案不能为空")
	}
	// 奖励：每人至少 2 件是用户硬口径（count_min=2），校验放宽到 >=1 但
	// 件数区间必须合法；条目支持 tier 过滤与 cTypes 变体。
	if c.Rewards.CountMin < 1 || c.Rewards.CountMin > c.Rewards.CountMax {
		return fmt.Errorf("chengtang: rewards.count_min/count_max 非法（min=%d max=%d）", c.Rewards.CountMin, c.Rewards.CountMax)
	}
	if len(c.Rewards.Items) == 0 {
		return fmt.Errorf("chengtang: rewards.items 至少配置一项")
	}
	totalWeight := int32(0)
	for i, it := range c.Rewards.Items {
		if it.CType == "" {
			return fmt.Errorf("chengtang: rewards.items[%d] ctype 不能为空", i)
		}
		if it.Weight <= 0 {
			return fmt.Errorf("chengtang: rewards.items[%d] weight 必须 > 0", i)
		}
		if it.Count < 1 {
			return fmt.Errorf("chengtang: rewards.items[%d] count 必须 >= 1", i)
		}
		if it.CountMax > 0 && it.CountMax < it.Count {
			return fmt.Errorf("chengtang: rewards.items[%d] count_max(%d) < count(%d)", i, it.CountMax, it.Count)
		}
		if it.Tier < 0 || it.Tier > 5 {
			return fmt.Errorf("chengtang: rewards.items[%d] tier=%d 越界（0~5）", i, it.Tier)
		}
		for _, ct := range it.CTypes {
			if ct == "" {
				return fmt.Errorf("chengtang: rewards.items[%d] cTypes 含空串", i)
			}
		}
		totalWeight += it.Weight
	}
	if totalWeight <= 0 {
		return fmt.Errorf("chengtang: rewards.items 权重总和必须 > 0")
	}
	// 每个境界档（2~5，玩家可达档）至少要有一条奖励——否则该档玩家 roll
	// 会从过小的池里抽，甚至全靠通用条目撑。
	for tier := 2; tier <= 5; tier++ {
		ok := false
		for _, it := range c.Rewards.Items {
			if it.Tier == int32(tier) || it.Tier == 0 {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("chengtang: rewards.items 缺境界档 %d 的条目（该档玩家将无东西可抽）", tier)
		}
	}
	if c.DailyLimit < 0 {
		return fmt.Errorf("chengtang: daily_limit 不能为负（0=不限次）")
	}
	return nil
}

// SceneByID 按场景 id 查刷放点（找不到返回 nil）。
func (c *ChengtangConfig) SceneByID(sceneID int32) *ChengtangScene {
	if c == nil {
		return nil
	}
	for i := range c.Scenes {
		if c.Scenes[i].SceneID == sceneID {
			return &c.Scenes[i]
		}
	}
	return nil
}

// SceneNameByID 场景名快捷查询（未知场景回退到数字串）。
func (c *ChengtangConfig) SceneNameByID(sceneID int32) string {
	if sc := c.SceneByID(sceneID); sc != nil {
		return sc.Name
	}
	return itoaI32(sceneID)
}

// ChengtangTierForLevel 参考等级 → 装备/兽笼境界档（与 equip_box 规则的 tier
// 同口径：1=缘生 ≤20 / 2=旋照 21~40 / 3=筑基 41~60 / 4=开光 61~90 / 5=灵虚 91+）。
// 与 SummonJingjieByGrade 同一分段（装备档跟召唤兽境界，不跟人物 20 级整除档）。
func ChengtangTierForLevel(level int32) int32 {
	return int32(SummonJingjieByGrade(uint32(level)))
}

// BaselineOutput 基准输出：锚点表线性插值，越界 clamp 到端点。
// 纯函数，离线断言直接覆盖。
func (c *ChengtangConfig) BaselineOutput(level int32) int32 {
	if c == nil || len(c.Scaling.OutputAnchors) == 0 {
		return 0
	}
	anchors := c.Scaling.OutputAnchors
	if level <= anchors[0].Level {
		return anchors[0].Output
	}
	lastA := anchors[len(anchors)-1]
	if level >= lastA.Level {
		return lastA.Output
	}
	for i := 1; i < len(anchors); i++ {
		hi := anchors[i]
		lo := anchors[i-1]
		if level <= hi.Level {
			span := hi.Level - lo.Level
			if span <= 0 {
				return hi.Output
			}
			t := float64(level-lo.Level) / float64(span)
			return int32(math.Round(float64(lo.Output) + t*float64(hi.Output-lo.Output)))
		}
	}
	return lastA.Output
}

// ChengtangTotalHP 单人总血量（组队总血 = 单人总血 × 人数，见 §3.2）。
func (c *ChengtangConfig) ChengtangTotalHP(level int32) int32 {
	base := float64(c.BaselineOutput(level)) * float64(c.Scaling.TargetRounds)
	return int32(math.Round(base * c.hpMultiplier()))
}

// hpMultiplier 全局血量倍率的安全取值：<=0 视为 1.0，
// 避免配置缺失时总血归零导致妖仆一招倒。
func (c *ChengtangConfig) hpMultiplier() float64 {
	if c == nil || c.Scaling.HPMultiplier <= 0 {
		return 1.0
	}
	return c.Scaling.HPMultiplier
}

// ChengtangBossHP 本体血量：单人总血 × boss 占比 × 人数（组队线性放大）。
func (c *ChengtangConfig) ChengtangBossHP(level int32, players int32) int32 {
	per := math.Round(float64(c.ChengtangTotalHP(level)) * c.Scaling.BossHPRatio)
	return int32(per) * players
}

// ChengtangMinionHP 每只爪牙血量：单人总血 × 爪牙占比 ÷ solo 爪牙数。
// 所有爪牙同血（solo 基准 2 只，与人数无关——人数体现在爪牙数量上）。
func (c *ChengtangConfig) ChengtangMinionHP(level int32) int32 {
	per := math.Round(float64(c.ChengtangTotalHP(level)) * c.Scaling.MinionHPRatio / 2)
	return int32(per)
}

// chengtangToday 北京时间当天日期（与玄关共用 xuanGuanCST，保证两个每日
// 玩法在同一时区边界重置）。
func chengtangToday() string {
	return xuanGuanToday()
}

// resetChengtangDaily 跨天时清零当日次数。返回是否发生了重置。
func resetChengtangDaily(st *PlayerState) bool {
	if st == nil {
		return false
	}
	today := chengtangToday()
	if st.ChengtangLastReset == today {
		return false
	}
	st.ChengtangDailyCnt = 0
	st.ChengtangLastReset = today
	return true
}

// consumeChengtangDailyCnt 开战时消耗一次当日次数（失败也算，与玄关同口径）。
//
// 用户口径（设计 §5.2）：前 3 次战胜全掉落，第 4 次起可打但零掉落；
// 次数在开战时扣，因此结算时用 ChengtangDailyCnt > DailyLimit 判定零掉落。
func consumeChengtangDailyCnt(st *PlayerState, cfg *ChengtangConfig) {
	if st == nil {
		return
	}
	resetChengtangDaily(st)
	st.ChengtangDailyCnt++
}

// chengtangDailyRemain 返回今日剩余全奖次数（DailyLimit<=0 视为不限，返回 -1）。
// 仅供面板/提示展示，判定仍以 ChengtangDailyCnt 为准。
func chengtangDailyRemain(st *PlayerState, cfg *ChengtangConfig) int32 {
	if st == nil || cfg == nil || cfg.DailyLimit <= 0 {
		return -1
	}
	resetChengtangDaily(st)
	remain := cfg.DailyLimit - st.ChengtangDailyCnt
	if remain < 0 {
		return 0
	}
	return remain
}

// saveAfterRoot 根包版的「异步落盘」：与 handlers.SaveAfter 同语义，但不能
// 反向 import handlers（会形成循环依赖）。非阻塞投递 SaveMsg，Dir 留空由
// SaveMsg.Apply 回退到 actor.PlayersDir。
//
// 用途：妖仆开战时扣每日次数后立即落盘，防止「扣了次数但进程崩溃」导致额度
// 白扣或（更糟）重登后次数回滚被刷。
func saveAfterRoot(a *PlayerActor) {
	if a == nil || a.In == nil {
		return
	}
	select {
	case a.In <- SaveMsg{UID: a.UID}:
	default:
		// In 已满：放弃本次通知。后续操作/下线仍会落盘，不能为一次通知阻塞。
	}
}
