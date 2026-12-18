package fs2server

// chengtang.go —— 成汤之乱：三图常驻世界 boss「妲己的妖仆」+ 随机全服播报。
//
// 玩法（设计文档 docs/superpowers/specs/2026-12-07-成汤之乱-design.md）：
//   - 妖仆常驻：首阳山/金鸡岭/黄花山各一只，进图可见、点击即战、战胜不消失；
//   - 随机播报：默认 30~90 分钟全服公告一条，点名妖仆所在地图（纯氛围）；
//   - 强度两档：单人开战用 strength.solo，拉到队友（≥2 玩家）用 strength.party；
//   - 战胜发奖：经验（按等级线性）+ 物品（权重抽池），战报全服广播。
//
// 参照物：斩妖怪 spawnZhanmoMonster（动态刷怪+菜单覆盖）、startFightFromNPC
// （整队拉战）、xuanguan（配置加载与结算钩子）、杀劫 GrantShajieItem（物品入包）。

import (
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
	"strings"
	"time"
)

const (
	// chengtangEntityBase 妖仆专用实体 id 段：按配置 scenes 顺序 299990/91/92…。
	// 与斩妖怪 299999 同段（客户端对未知 id 按服务端包内容渲染的先例已验证）。
	chengtangEntityBase = int32(299990)
	// chengtangFighterID 战斗内妖仆本体 fid（避开玩家 uid、fightEnemyBase=900001、
	// 斩妖怪 299999）。单只 boss，全场景共用。
	chengtangFighterID = int32(299995)
	// chengtangMinionBase 爪牙 fid 段（299980 起，最多 12 只：2×人数 封顶按 6 人队算
	// 还有余量），与本体 299995、斩妖 299999 互不相交。
	chengtangMinionBase = int32(299980)
	// chengtangMaxMinions 爪牙数上限（防御性钳制：count_per_player × 人数，
	// 6 人队 × 2 = 12；配置被改坏时不会刷出上百只拖垮客户端）。
	chengtangMaxMinions = int32(12)
)

// chengtangSpotEntityID 第 index 个刷放点的实体 id。
func chengtangSpotEntityID(index int) int32 { return chengtangEntityBase + int32(index) }

// buildChengtangEnemies 按参考等级与人数构造妖仆敌方阵容（v2）。
//
// 阵容：本体（Order 13）+ 全部爪牙（Order 14 起顺排）**一次性进场**
// （用户拍板：不做波次/死亡补位）。数值公式：
//
//	总血 = 基准输出(锚点插值) × target_rounds
//	本体 HP = 总血 × boss_hp_ratio × 人数；爪牙每只 HP = 总血 × minion_hp_ratio ÷ 2
//	本体攻/防 = 系数×等级；爪牙攻/防 = 系数×等级
//
// 爪牙三类循环（damage/damage/control/support），每只带完整技能组
// （buildEnemySkills 按种族池+定位组合，与玄关敌人同一条驱动路径）。
func buildChengtangEnemies(cfg *ChengtangConfig, refLevel int32, players int32, rng *rand.Rand) []*FightEnemy {
	if cfg == nil || refLevel <= 0 || players <= 0 {
		return buildFightEnemies(false)
	}
	if players > 6 {
		players = 6 // 防御性铔制：队伍上限就是 5，配置被改坏也不会刷出上百只
	}
	sc := &cfg.Scaling
	jj := int32(JingjieByLevel(uint32(refLevel)))
	grade := refLevel

	// 本体
	bossHP := cfg.ChengtangBossHP(refLevel, players)
	boss := &FightEnemy{
		ID: chengtangFighterID, Name: cfg.Boss.Name, Shape: cfg.Boss.Icon,
		HP: bossHP, MaxHP: bossHP, MP: bossHP / 2, MaxMP: bossHP / 2,
		Order: 13,
		// 攻/防必须真的带到 FightEnemy 上，否则 enemyAttrs 不注入（看
		// `if e.Attack > 0`），妖仆按常量出手——v1 就是这个根因（§13.1）。
		Attack:  int32(math.Round(sc.Boss.AttackPerLevel * float64(refLevel))),
		Defence: int32(math.Round(sc.Boss.DefencePerLevel * float64(refLevel))),
		Speed:   int32(math.Round(sc.Boss.SpeedPerLevel * float64(refLevel))),
		Grade:   grade, Jingjie: jj,
		Role: "damage",
	}
	out := []*FightEnemy{boss}

	// 爪牙：2×人数 只，类型循环，一次性全进（Order 14 起顺排）。
	minionCount := sc.Minion.CountPerPlayer * players
	if minionCount > chengtangMaxMinions {
		minionCount = chengtangMaxMinions
	}
	minionHP := cfg.ChengtangMinionHP(refLevel)
	data, _ := skillpkg.LoadSkillData()
	for i := int32(0); i < minionCount; i++ {
		role := sc.Minion.Types[int(i)%len(sc.Minion.Types)]
		name := sc.Minion.Names[role]
		shape := sc.Minion.Icons[role]
		races := sc.Minion.RacePool[role]
		raceClass := races[0]
		if len(races) > 1 && rng != nil {
			raceClass = races[rng.Intn(len(races))]
		}
		// class 数字 → 种族名（SummonRaceSkillIDs 收名字）。
		raceName := chengtangRaceName(raceClass)
		me := &FightEnemy{
			ID: chengtangMinionBase + i, Name: name, Shape: shape,
			HP: minionHP, MaxHP: minionHP, MP: minionHP / 2, MaxMP: minionHP / 2,
			Order:   14 + i,
			Attack:  int32(math.Round(sc.Minion.AttackPerLevel * float64(refLevel))),
			Defence: int32(math.Round(sc.Minion.DefencePerLevel * float64(refLevel))),
			Grade:   grade, Jingjie: jj,
			Role: role,
		}
		// 技能组与玄关敌人同源：种族池 × 定位 → buildEnemySkills 组合
		//（damage 2~3 技 / control 2 控制 1 伤 / support 治疗为主）。
		if data != nil && raceName != "" {
			pool := SummonRaceSkillIDs(raceName, uint32(jj))
			me.Skills = buildEnemySkills(data, pool, role, false, rng, grade)
		}
		out = append(out, me)
	}
	return out
}

// chengtangRaceName class 数字 → 种族名（summonRaceClass 的反转映射）。
func chengtangRaceName(class int32) string {
	for name, c := range summonRaceClass {
		if int32(c) == class {
			return name
		}
	}
	return ""
}

// chengtangLoginTipText 登录提示文案：{scenes} → 全部刷放点场景名（顿号连接）。
// 常驻玩法上线即知，不等第一个随机播报点。
func chengtangLoginTipText(cfg *ChengtangConfig) string {
	names := make([]string, 0, len(cfg.Scenes))
	for _, sc := range cfg.Scenes {
		names = append(names, sc.Name)
	}
	return strings.ReplaceAll(cfg.Broadcast.Templates.Login, "{scenes}", strings.Join(names, "、"))
}

// chengtangSpotText 播报文案：{scene} → 刷放点名。
func chengtangSpotText(cfg *ChengtangConfig, sceneName string) string {
	return strings.ReplaceAll(cfg.Broadcast.Templates.Spot, "{scene}", sceneName)
}

// chengtangVictoryText 战报文案：{team}/{scene} 替换。
func chengtangVictoryText(cfg *ChengtangConfig, team, sceneName string) string {
	return strings.ReplaceAll(strings.ReplaceAll(cfg.Broadcast.Templates.Victory,
		"{team}", team), "{scene}", sceneName)
}

// chengtangIntervalMinutes 随机播报间隔（分钟），[minM, maxM] 均匀取值。
// 独立成纯函数便于离线断言（不依赖真实时间）。
func chengtangIntervalMinutes(minM, maxM int32, r *rand.Rand) int32 {
	if r == nil {
		r = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	if maxM < minM {
		minM, maxM = maxM, minM
	}
	if minM == maxM {
		return minM
	}
	return minM + r.Int31n(maxM-minM+1)
}

// chengtangPickSpot 随机点名一个刷放点（播报只是氛围，不刷怪不撤怪）。
func chengtangPickSpot(cfg *ChengtangConfig, r *rand.Rand) ChengtangScene {
	i := 0
	if len(cfg.Scenes) > 1 {
		i = r.Intn(len(cfg.Scenes))
	}
	return cfg.Scenes[i]
}

// chengtangEligibleItems 过滤出参考等级境界档可用的奖励条目
// （Tier==0 通用 + Tier==refTier）。池必须非空：配置校验保证每个档都有条目。
func chengtangEligibleItems(cfg *ChengtangConfig, refLevel int32) []ChengtangRewardItem {
	refTier := ChengtangTierForLevel(refLevel)
	out := make([]ChengtangRewardItem, 0, len(cfg.Rewards.Items))
	for _, it := range cfg.Rewards.Items {
		if it.Tier != 0 && it.Tier != refTier {
			continue
		}
		// 装备类等级偏移限制（用户口径：不得超过人物等级±8）：
		// 同一 tier 内跨 30 级（61~90），光按 tier 筛会让 61 级玩家
		// 开出 90 级装备穿不上（真机实证）。
		if it.LevelDelta > 0 && cfg.MaxEquipLevelDelta > 0 {
			if it.LevelDelta > refLevel+cfg.MaxEquipLevelDelta {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// chengtangRewardWeightSum 合格条目权重总和（roll 取值范围）。
func chengtangRewardWeightSum(cfg *ChengtangConfig, refLevel int32) int32 {
	total := int32(0)
	for _, it := range chengtangEligibleItems(cfg, refLevel) {
		total += it.Weight
	}
	return total
}

// rollChengtangItem 按权重从合格条目抽一件（roll ∈ [0, totalWeight)）。
func rollChengtangItem(cfg *ChengtangConfig, refLevel int32, roll int32) ChengtangRewardItem {
	items := chengtangEligibleItems(cfg, refLevel)
	total := int32(0)
	for _, it := range items {
		total += it.Weight
	}
	if total <= 0 || len(items) == 0 {
		return ChengtangRewardItem{}
	}
	roll %= total
	for _, it := range items {
		roll -= it.Weight
		if roll < 0 {
			return it
		}
	}
	return items[len(items)-1]
}
