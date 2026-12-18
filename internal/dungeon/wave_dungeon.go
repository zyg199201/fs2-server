package dungeon

// wave_dungeon.go —— 波次类玩法（周常）的配置与纯逻辑驱动。
//
// 十绝阵(88)单人 10 波、开光地宫(61)组队逐层，本质都是「顺序清波」：
// 这里统一成 stages 列表，只负责配置解析、阶段推进判定与末波/越界判断；
// 真正的接敌、战斗结算、掉落由 fight 引擎完成，进本入口挂在 NPC 菜单（第 2 批 Task 3/4）。
//
// 与活动账本的衔接：打完最后一波才算一次，由调用方在末波结算后
// ActivityProgress(st, d.ActivityID, 1) 记账（失败/中途退出不计数）。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"log"
	"sync"
)

// WaveStage 一波 / 一层：敌人、等级与清波奖励。
type WaveStage struct {
	Stage        int32    `json:"stage"`          // 从 1 开始的阶段号
	Name         string   `json:"name,omitempty"` // 展示名（如「阵主」）
	Monsters     []string `json:"monsters"`       // 敌人名，复用 npcs / 怪物表
	MonsterCount int32    `json:"monster_count"`
	MonsterLevel int32    `json:"monster_level"`
	ExpReward    int64    `json:"exp_reward"`
	CashReward   int64    `json:"cash_reward"`
}

// WaveDungeon 一个波次类玩法配置。
type WaveDungeon struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	ActivityID   int32       `json:"activity_id"`
	SceneID      int32       `json:"scene_id"`
	EntryNPCID   int32       `json:"entry_npc_id"`
	EntryNPCName string      `json:"entry_npc_name"`
	LevelReq     int32       `json:"level_req"`
	TeamMin      int32       `json:"team_min"`
	Reset        string      `json:"reset"` // "weekly"
	Stages       []WaveStage `json:"stages"`
}

type waveDungeonFile struct {
	SchemaVersion int           `json:"_schema_version"`
	Dungeons      []WaveDungeon `json:"dungeons"`
}

var (
	waveDungeonOnce       sync.Once
	waveDungeons          []WaveDungeon
	waveDungeonByID       map[string]*WaveDungeon
	waveDungeonByActivity map[int32]*WaveDungeon
	waveDungeonErr        error
)

// loadWaveDungeons 从 embed/data/wave_dungeon.json 加载波次玩法（单例）。
func loadWaveDungeons() {
	waveDungeonByID = map[string]*WaveDungeon{}
	waveDungeonByActivity = map[int32]*WaveDungeon{}
	raw, err := assets.EmbedAll.ReadFile("embed/data/wave_dungeon.json")
	if err != nil {
		waveDungeonErr = fmt.Errorf("读 wave_dungeon.json: %w", err)
		log.Printf("wave_dungeon: %v", waveDungeonErr)
		return
	}
	var f waveDungeonFile
	if err := json.Unmarshal(raw, &f); err != nil {
		waveDungeonErr = fmt.Errorf("解析 wave_dungeon.json: %w", err)
		log.Printf("wave_dungeon: %v", waveDungeonErr)
		return
	}
	for i := range f.Dungeons {
		d := f.Dungeons[i]
		if d.ID == "" || len(d.Stages) == 0 {
			log.Printf("wave_dungeon: 玩法缺 id 或 stages，跳过 idx=%d", i)
			continue
		}
		waveDungeons = append(waveDungeons, d)
		waveDungeonByID[d.ID] = &waveDungeons[len(waveDungeons)-1]
		if d.ActivityID > 0 {
			waveDungeonByActivity[d.ActivityID] = &waveDungeons[len(waveDungeons)-1]
		}
	}
	log.Printf("wave_dungeon: 载入 %d 个波次玩法", len(waveDungeons))
}

// WaveDungeonForID 按玩法 id 取配置。
func WaveDungeonForID(id string) (*WaveDungeon, bool) {
	waveDungeonOnce.Do(loadWaveDungeons)
	d, ok := waveDungeonByID[id]
	return d, ok
}

// WaveDungeonForActivity 按活动面板下标取配置。
func WaveDungeonForActivity(activityID int32) (*WaveDungeon, bool) {
	waveDungeonOnce.Do(loadWaveDungeons)
	d, ok := waveDungeonByActivity[activityID]
	return d, ok
}

// StageCount 返回阶段总数。
func (d *WaveDungeon) StageCount() int32 {
	if d == nil {
		return 0
	}
	return int32(len(d.Stages))
}

// Stage 返回第 stage 阶段（1 起）；越界返回 nil。
func (d *WaveDungeon) Stage(stage int32) *WaveStage {
	if d == nil || stage < 1 || int(stage) > len(d.Stages) {
		return nil
	}
	return &d.Stages[stage-1]
}

// IsLastStage 判断是否最后一波。
func (d *WaveDungeon) IsLastStage(stage int32) bool {
	if d == nil || stage < 1 {
		return false
	}
	return stage == int32(len(d.Stages))
}
