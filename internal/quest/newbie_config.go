package quest

// newbie_config.go —— 序章任务链的逐环配置（数据驱动）。
//
// 配置源：embed/data/newbie_quest.json（P1：M001–M006；P2/P3 只改 JSON）。
// 任务名/经验/描述/对白文本仍从 embed/mission/newbie_jq.lua.dec 解析
//（NewbieTaskByNo / NewbieDialog），本文件只描述每一步做什么。
//
// 每环由若干步骤组成：
//   - talk   ：点目标 NPC，播对白后推进（可选 next_scene 传送）；
//   - fight  ：触发一场序章战斗，胜利后推进；
//   - travel ：走到目标坐标（服务端判定距离）；
//   - count  ：击败/抓住 count 个目标（P1 用于抓 5 条蛇）。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// NewbieStepCfg 是一环里的一个子步骤。
type NewbieStepCfg struct {
	Kind      string `json:"kind"` // talk / fight / travel / count
	NPC       string `json:"npc"`
	Scene     int32  `json:"scene"`
	X         int32  `json:"x"`
	Y         int32  `json:"y"`
	Dialog    []int  `json:"dialog"`
	Count     int32  `json:"count"`
	FightName string `json:"fight_name"`
	FightHP   int32  `json:"fight_hp"`
	// FightShape 战斗内敌人形象（角色模型 id，如蛇妖 32033）；0 = 用旧默认 24001。
	FightShape int32 `json:"fight_shape"`
	// FightKillCount 每场战斗胜利计入的进度数（0/1 = 打一场算一个）。
	// M010 忍怒捡石暗雷：每场 5 只石精、共采 10 颗玉石 → 5，打两场完成。
	FightKillCount int32 `json:"fight_kill_count"`
	// FightAttack 敌人普攻强度快照（0 = 引擎默认 fightEnemyATK=500）。
	// 序章 6 级角色只有 1200 血，5 只石精按 500 攻击力一回合就打空——
	// 暗雷多怪必须显式压到低攻（M010 用 30，5 只合计约 150/回合）。
	FightAttack int32 `json:"fight_attack"`
	// FightExp 该步骤每场战斗胜利发放的经验（0 = 不发）；count 步骤每胜一场发一次。
	// 序章任务经验合计 20310：M005 前强制 6 级后，6→10 级需 23400，
	// 任务经验之外必须靠战斗经验补足（真机升级验收口径）：
	// 抓蛇 300×3、暗雷 2000×2、石官 3000、御官 590、小蛇 300 = 8790。
	FightExp uint32 `json:"fight_exp"`
	// Ambush 暗雷步骤（M010 忍怒捡石）：不点 NPC，玩家在暗雷区（Scene 内以
	// X/Y 为圆心、AmbushRadius 为半径）走动，累计走 AmbushStep 格触发一场战斗。
	// 触发后计数清零，必须再走够步数才会遇到下一场（不会原地连开）。
	Ambush       bool   `json:"ambush"`
	AmbushRadius int32  `json:"ambush_radius"` // 暗雷区半径（切比雪夫距离，格）；0 = 默认 24
	AmbushStep   int32  `json:"ambush_step"`   // 触发一场战斗需在区内累计走动的格数；0 = 默认 12
	NextScene    int32  `json:"next_scene"`
	NextX        int32  `json:"next_x"`
	NextY        int32  `json:"next_y"`
	Hint         string `json:"hint"`
	// FightLoseAdvance：剧情战失败也推进（M012 御官战）。
	FightLoseAdvance bool `json:"fight_lose_advance"`
	// Quiz：talk 之后要答对几题才推进（M013 宋异人教诲）。
	Quiz int32 `json:"quiz"`
}

// NewbieStageCfg 是一环序章任务。
type NewbieStageCfg struct {
	No    int32           `json:"no"`
	Steps []NewbieStepCfg `json:"steps"`
}

// NewbieSpawnNPC 是序章动态 NPC 的生成配置。
type NewbieSpawnNPC struct {
	Name  string `json:"name"`
	Scene int32  `json:"scene"`
	X     int32  `json:"x"`
	Y     int32  `json:"y"`
	Icon  int32  `json:"icon"`
	Stage int32  `json:"stage"` // 该 NPC 在哪些环出现
	Step  int32  `json:"step"`  // -1 = 整环
	// Slot >0 时实体 id 固定为 newbieNPCEntityBase+Slot，且 NewbieKillMask
	// 按 bit(Slot-1) 记录击杀状态——已击杀的不再重生成（抓蛇环逐条打死）。
	// Slot=0 走自动编号、无击杀记录（talk 类目标）。
	Slot int32 `json:"slot"`
}

// newbieQuestFile 是 JSON 的顶层结构。
type newbieQuestFile struct {
	SnakeCount int32            `json:"snake_count"`
	Stages     []NewbieStageCfg `json:"stages"`
	SpawnNPCs  []NewbieSpawnNPC `json:"spawn_npcs"`
}

var (
	newbieCfgOnce sync.Once

	newbieStages    []NewbieStageCfg
	newbieSpawnNPCs []NewbieSpawnNPC
	// NewbieSnakeCount 抓蛇环的蛇数量（JSON 可调）。
	NewbieSnakeCount int32 = 5
	newbieCfgErr     error

	// newbieStagesDefault 是 JSON 缺失时的最小回退（P1 6 环），保证测试可跑。
	newbieStagesDefault = []NewbieStageCfg{
		{No: 1, Steps: []NewbieStepCfg{{Kind: "talk", NPC: "柏鉴之魂", Scene: 1001, X: 145, Y: 208, Dialog: []int{1, 2, 3, 4, 5, 6, 7}, Hint: "与柏鉴之魂交谈"}}},
		{No: 2, Steps: []NewbieStepCfg{{Kind: "talk", NPC: "轩辕", Scene: 1001, X: 147, Y: 211, Dialog: []int{8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}, Hint: "拔出轩辕古剑"}}},
		{No: 3, Steps: []NewbieStepCfg{
			{Kind: "talk", NPC: "柏鉴之魂", Scene: 1001, X: 145, Y: 208, Dialog: []int{20, 21, 22, 23, 24, 25}, Hint: "与柏鉴之魂交谈"},
			{Kind: "talk", NPC: "银月", Scene: 1001, X: 179, Y: 217, Dialog: []int{26, 27}, NextScene: 1001, NextX: 128, NextY: 116, Hint: "让银月带你下山"},
			{Kind: "talk", NPC: "村长", Scene: 1001, X: 128, Y: 110, Dialog: []int{28, 29, 30, 31, 32, 33}, Hint: "找村长问清真相"},
		}},
		{No: 4, Steps: []NewbieStepCfg{
			{Kind: "talk", NPC: "小颜", Scene: 1001, X: 176, Y: 167, Dialog: []int{34, 35, 36, 37, 38, 39}, Hint: "问问小颜发生了什么事"},
			{Kind: "talk", NPC: "小猫", Scene: 1001, X: 186, Y: 165, Dialog: []int{40, 41, 42, 43}, NextScene: 1001, NextX: 136, NextY: 155, Hint: "跟着小猫走"},
			{Kind: "talk", NPC: "汉文", Scene: 1001, X: 136, Y: 155, Dialog: []int{}, Hint: "找到汉文"},
		}},
		{No: 5, Steps: []NewbieStepCfg{
			{Kind: "talk", NPC: "汉文", Scene: 1001, X: 136, Y: 155, Dialog: []int{44, 45, 46, 47, 48, 49, 50, 51}, Hint: "跟汉文学习抓蛇"},
			{Kind: "fight", FightName: "小灵宠", FightHP: 120, Dialog: []int{52, 53, 54, 55, 56, 57}, Hint: "收服一只灵宠"},
			{Kind: "travel", Scene: 1001, X: 120, Y: 190, Dialog: []int{58, 59}, Hint: "到村外去抓蛇"},
		}},
		{No: 6, Steps: []NewbieStepCfg{
			{Kind: "count", Count: 5, FightName: "小蛇", FightHP: 100, Dialog: []int{60, 61, 62, 63}, Hint: "抓 5 条蛇帮颜母交差"},
		}},
	}
)

// LoadNewbieConfig 从 embed/data/newbie_quest.json 加载逐环配置（单例）。
func LoadNewbieConfig() error {
	newbieCfgOnce.Do(func() {
		newbieStages = newbieStagesDefault
		newbieSpawnNPCs = nil
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/newbie_quest.json")
		if err != nil {
			newbieCfgErr = fmt.Errorf("读 newbie_quest.json: %w", err)
			return
		}
		var f newbieQuestFile
		if err := json.Unmarshal(raw, &f); err != nil {
			newbieCfgErr = fmt.Errorf("解析 newbie_quest.json: %w", err)
			return
		}
		if len(f.Stages) == 0 {
			newbieCfgErr = fmt.Errorf("newbie_quest.json 没有 stages")
			return
		}
		for i := range f.Stages {
			if f.Stages[i].No <= 0 || len(f.Stages[i].Steps) == 0 {
				newbieCfgErr = fmt.Errorf("newbie_quest.json 第 %d 条环配置非法", i)
				return
			}
		}
		if f.SnakeCount > 0 {
			NewbieSnakeCount = f.SnakeCount
		}
		newbieStages = f.Stages
		newbieSpawnNPCs = f.SpawnNPCs
	})
	return newbieCfgErr
}

// MustLoadNewbieConfig 启动时强校验（配置错误直接失败，不带着空表跑）。
func MustLoadNewbieConfig() {
	if err := LoadNewbieConfig(); err != nil {
		panic(err)
	}
}

// NewbieStageCfgByNo 按环号取配置。
func NewbieStageCfgByNo(no int32) *NewbieStageCfg {
	_ = LoadNewbieConfig()
	for i := range newbieStages {
		if newbieStages[i].No == no {
			return &newbieStages[i]
		}
	}
	return nil
}

// NewbieSpawnIconByName 按名字查动态 NPC 的头像 icon（全表查找，不限环/步骤）。
// 查不到返回 0，调用方自行兜底。
func NewbieSpawnIconByName(name string) int32 {
	_ = LoadNewbieConfig()
	for _, n := range newbieSpawnNPCs {
		if n.Name == name {
			return n.Icon
		}
	}
	return 0
}

// NewbieSpawnForStep 返回当前环/步骤需要生成的动态 NPC。
func NewbieSpawnForStep(stage, step int32) []NewbieSpawnNPC {
	_ = LoadNewbieConfig()
	out := make([]NewbieSpawnNPC, 0, 5)
	for _, n := range newbieSpawnNPCs {
		if n.Stage != stage {
			continue
		}
		if n.Step >= 0 && n.Step != step {
			continue
		}
		out = append(out, n)
	}
	// 抓蛇环的蛇改为 JSON spawn_npcs 数据驱动（slot 1..3，击杀位图记账），
	// 不再硬编码生成——2026-12-10 改版：村西 (45,125) 附近 30 格内刷 3 条蛇。
	return out
}

// 暗雷步骤（M010 忍怒捡石）的默认参数：JSON 未填时生效。
const (
	NewbieAmbushRadiusDefault int32 = 24 // 暗雷区半径（切比雪夫距离，格）
	NewbieAmbushStepDefault   int32 = 12 // 触发一场暗雷需累计走动的格数
)

// NewbieAmbushRadius 返回暗雷步骤的暗雷区半径（0 = 用默认 24 格）。
func NewbieAmbushRadius(step *NewbieStepCfg) int32 {
	if step != nil && step.AmbushRadius > 0 {
		return step.AmbushRadius
	}
	return NewbieAmbushRadiusDefault
}

// NewbieAmbushStepLen 返回触发一场暗雷战斗所需的累计走动格数（0 = 默认 12）。
func NewbieAmbushStepLen(step *NewbieStepCfg) int32 {
	if step != nil && step.AmbushStep > 0 {
		return step.AmbushStep
	}
	return NewbieAmbushStepDefault
}
