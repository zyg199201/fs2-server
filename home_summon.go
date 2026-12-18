package fs2server

// home_summon.go —— 家园灵兽训练室（B071-B074）。
//
// 与法宝温养同一套惰性结算：训练任务挂在 HomeTask 上（Kind=summon），
// 每小时扣家园灵气，按 award_type 给灵兽加经验或亲密度，然后续期。
// 数值来自 embed/data/home_summon_train.json，全部可调。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// HomeTaskSummon 灵兽训练任务类型。
const HomeTaskSummon = "summon"

// 训练奖励类型（与客户端 1202 的 award_type 一致）。
const (
	SummonAwardExp   = 1 // 加灵兽经验
	SummonAwardQinmi = 2 // 加亲密度
)

// HomeSummonTrainCfg 单座灵兽训练室的每小时数值。
type HomeSummonTrainCfg struct {
	HourExp      int64  `json:"hour_exp"`
	QinmiPerHour int64  `json:"qinmi_per_hour"`
	HourLingqi   int64  `json:"hour_lingqi"`
	GrowthRate   int32  `json:"growth_rate"`
	Research     string `json:"research"`
}

// HomeSummonTrainRules 灵兽训练配置。
type HomeSummonTrainRules struct {
	Buildings map[string]HomeSummonTrainCfg `json:"buildings"`
}

var (
	summonTrainOnce  sync.Once
	summonTrainRules *HomeSummonTrainRules
	summonTrainErr   error
)

// LoadHomeSummonTrainConfig 加载并校验灵兽训练配置。
func LoadHomeSummonTrainConfig() error {
	summonTrainOnce.Do(func() {
		summonTrainErr = loadHomeSummonTrainConfig(assets.EmbedAll, "embed/data/home_summon_train.json")
	})
	return summonTrainErr
}

func loadHomeSummonTrainConfig(fsys fs.FS, path string) error {
	raw, err := fs.ReadFile(fsys, path)
	if err != nil {
		return fmt.Errorf("读 %s: %w", path, err)
	}
	var rules HomeSummonTrainRules
	if err := json.Unmarshal(raw, &rules); err != nil {
		return fmt.Errorf("解析 %s: %w", path, err)
	}
	if len(rules.Buildings) == 0 {
		return fmt.Errorf("灵兽训练配置 buildings 为空")
	}
	for id, b := range rules.Buildings {
		if b.HourExp <= 0 || b.HourLingqi <= 0 || b.QinmiPerHour <= 0 || b.Research == "" {
			return fmt.Errorf("灵兽训练建筑 %s 数值非法: %+v", id, b)
		}
	}
	summonTrainRules = &rules
	return nil
}

// HomeSummonTrainCfgOf 查询某建筑类型的训练数值。
func HomeSummonTrainCfgOf(buildingType string) (HomeSummonTrainCfg, bool) {
	if LoadHomeSummonTrainConfig() != nil || summonTrainRules == nil {
		return HomeSummonTrainCfg{}, false
	}
	c, ok := summonTrainRules.Buildings[buildingType]
	return c, ok
}

// HomeSummonTrainTask 返回某训练室上的训练任务。
func (st *PlayerState) HomeSummonTrainTask(buildingID uint32) *HomeTask {
	if st == nil {
		return nil
	}
	for i := range st.Home.Tasks {
		if st.Home.Tasks[i].Kind == HomeTaskSummon && st.Home.Tasks[i].BuildingID == buildingID {
			return &st.Home.Tasks[i]
		}
	}
	return nil
}

// HomeSummonTrainInfo 返回训练面板数据：进行中的灵兽、每小时经验/灵气/奖励类型/成长率。
func (st *PlayerState) HomeSummonTrainInfo(buildingID uint32) (research string, summonID uint32, hourExp, hourLingqi int64, awardType, growthRate int32, ok bool) {
	if st == nil {
		return "", 0, 0, 0, 0, 0, false
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return "", 0, 0, 0, 0, 0, false
	}
	cfg, ok := HomeSummonTrainCfgOf(b.Type)
	if !ok {
		return "", 0, 0, 0, 0, 0, false
	}
	if t := st.HomeSummonTrainTask(buildingID); t != nil {
		return t.Research, t.TargetID, cfg.HourExp, cfg.HourLingqi, t.AwardType, cfg.GrowthRate, true
	}
	return cfg.Research, 0, cfg.HourExp, cfg.HourLingqi, SummonAwardExp, cfg.GrowthRate, true
}

// HomeStartSummonTrain 开始/切换灵兽训练；返回空串表示成功。
func (st *PlayerState) HomeStartSummonTrain(buildingID, summonID uint32, awardType int32, now int64) string {
	if st == nil {
		return "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return "灵兽训练室不存在"
	}
	cfg, ok := HomeSummonTrainCfgOf(b.Type)
	if !ok {
		return "该建筑不是灵兽训练室"
	}
	if summonID == 0 {
		return "请选择灵兽"
	}
	if findSummonByID(st, summonID) == nil {
		return "灵兽不存在"
	}
	if awardType != SummonAwardQinmi {
		awardType = SummonAwardExp
	}
	if st.Home.Lingqi < cfg.HourLingqi {
		return "灵气不足"
	}
	if t := st.HomeSummonTrainTask(buildingID); t != nil {
		st.HomeStopSummonTrain(buildingID)
	}
	st.Home.Tasks = append(st.Home.Tasks, HomeTask{
		Kind:         HomeTaskSummon,
		BuildingID:   buildingID,
		BuildingType: b.Type,
		Research:     cfg.Research,
		TargetID:     summonID,
		AwardType:    awardType,
		StartAt:      now,
		FinishAt:     now + FabaoWarmCycleSec,
		CycleSec:     FabaoWarmCycleSec,
	})
	return ""
}

// HomeStopSummonTrain 停止训练，返回是否确实移除了任务。
func (st *PlayerState) HomeStopSummonTrain(buildingID uint32) bool {
	if st == nil {
		return false
	}
	kept := st.Home.Tasks[:0]
	removed := false
	for _, t := range st.Home.Tasks {
		if t.Kind == HomeTaskSummon && t.BuildingID == buildingID {
			removed = true
			continue
		}
		kept = append(kept, t)
	}
	st.Home.Tasks = kept
	return removed
}
