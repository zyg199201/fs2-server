package fs2server

// fabao_warm.go —— 法宝温养炉（家园）与法宝等级/经验。
//
// 数值全部来自 embed/data/home_fabao_warm.json：
//   - max_grade / exp_per_level_base：升到下一级所需经验 = base × 当前等级；
//   - buildings：B051-B054 每小时提供的法宝经验与消耗的家园灵气。
//
// 温养状态挂在家园任务上（HomeTask.Kind=fabao, TargetID=法宝实例 id），
// 与建造/研究/种植共用惰性结算与 5 分钟扫描，不额外维护定时器。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// HomeTaskFabao 法宝温养任务类型。
const HomeTaskFabao = "fabao"

// FabaoWarmCycleSec 温养结算周期：1 小时。
const FabaoWarmCycleSec int64 = 3600

// HomeFabaoWarmBuilding 单座温养炉的每小时数值。
type HomeFabaoWarmBuilding struct {
	HourExp    int64  `json:"hour_exp"`
	HourLingqi int64  `json:"hour_lingqi"`
	Research   string `json:"research"`
}

// HomeFabaoWarmRules 温养炉总规则。
type HomeFabaoWarmRules struct {
	MaxGrade        uint32                           `json:"max_grade"`
	ExpPerLevelBase int64                            `json:"exp_per_level_base"`
	Buildings       map[string]HomeFabaoWarmBuilding `json:"buildings"`
}

var (
	fabaoWarmOnce  sync.Once
	fabaoWarmRules *HomeFabaoWarmRules
	fabaoWarmErr   error
)

// LoadFabaoWarmConfig 加载并校验温养配置（单例，启动时调用）。
func LoadFabaoWarmConfig() error {
	fabaoWarmOnce.Do(func() {
		fabaoWarmErr = loadFabaoWarmConfig(assets.EmbedAll, "embed/data/home_fabao_warm.json")
	})
	return fabaoWarmErr
}

func loadFabaoWarmConfig(fsys fs.FS, path string) error {
	raw, err := fs.ReadFile(fsys, path)
	if err != nil {
		return fmt.Errorf("读 %s: %w", path, err)
	}
	var rules HomeFabaoWarmRules
	if err := json.Unmarshal(raw, &rules); err != nil {
		return fmt.Errorf("解析 %s: %w", path, err)
	}
	if rules.MaxGrade == 0 || rules.ExpPerLevelBase <= 0 {
		return fmt.Errorf("温养配置 max_grade/exp_per_level_base 非法")
	}
	if len(rules.Buildings) == 0 {
		return fmt.Errorf("温养配置 buildings 为空")
	}
	for id, b := range rules.Buildings {
		if b.HourExp <= 0 || b.HourLingqi <= 0 || b.Research == "" {
			return fmt.Errorf("温养建筑 %s 数值非法: %+v", id, b)
		}
	}
	fabaoWarmRules = &rules
	return nil
}

// FabaoWarmRule 返回温养规则；未加载返回 nil。
func FabaoWarmRule() *HomeFabaoWarmRules {
	if LoadFabaoWarmConfig() != nil {
		return nil
	}
	return fabaoWarmRules
}

// FabaoMaxGrade 法宝等级上限。
func FabaoMaxGrade() uint32 {
	if r := FabaoWarmRule(); r != nil {
		return r.MaxGrade
	}
	return 0
}

// FabaoNeedExp 返回某等级升到下一级所需经验。
func FabaoNeedExp(grade uint32) int64 {
	r := FabaoWarmRule()
	if r == nil || grade == 0 {
		return 0
	}
	return r.ExpPerLevelBase * int64(grade)
}

// FabaoAddExp 给法宝加经验并连续升级；满级后清空剩余经验。
func FabaoAddExp(f *FabaoInstance, exp int64) {
	if f == nil || exp <= 0 {
		return
	}
	if f.Grade == 0 {
		f.Grade = 1
	}
	max := FabaoMaxGrade()
	cur := int64(f.Exp)
	for exp > 0 && (max == 0 || f.Grade < max) {
		need := FabaoNeedExp(f.Grade)
		if need <= 0 {
			break
		}
		if cur+exp < need {
			cur += exp
			exp = 0
			break
		}
		exp -= need - cur
		cur = 0
		f.Grade++
	}
	if max > 0 && f.Grade >= max {
		cur = 0
	}
	f.Exp = uint32(cur)
}

// HomeFabaoWarmBuildingOf 查询某建筑类型的温养数值。
func HomeFabaoWarmBuildingOf(buildingType string) (HomeFabaoWarmBuilding, bool) {
	r := FabaoWarmRule()
	if r == nil {
		return HomeFabaoWarmBuilding{}, false
	}
	b, ok := r.Buildings[buildingType]
	return b, ok
}

// HomeHasBuiltFabaoJilian 家园是否已建成法宝祭炼阵（B061-B064，State=0）。
// 祭炼（1108）以此作为前置条件：没有祭炼阵时不允许祭炼法宝。
func (st *PlayerState) HomeHasBuiltFabaoJilian() bool {
	if st == nil {
		return false
	}
	for i := range st.Home.Buildings {
		b := &st.Home.Buildings[i]
		if b.State != 0 {
			continue
		}
		switch b.Type {
		case "B061", "B062", "B063", "B064":
			return true
		}
	}
	return false
}

// HomeFabaoWarmTask 返回某温养炉上的温养任务。
func (st *PlayerState) HomeFabaoWarmTask(buildingID uint32) *HomeTask {
	if st == nil {
		return nil
	}
	for i := range st.Home.Tasks {
		if st.Home.Tasks[i].Kind == HomeTaskFabao && st.Home.Tasks[i].BuildingID == buildingID {
			return &st.Home.Tasks[i]
		}
	}
	return nil
}

// HomeFabaoWarmInfo 返回温养炉面板数据：进行中的法宝、每小时经验与灵气消耗。
func (st *PlayerState) HomeFabaoWarmInfo(buildingID uint32) (research string, fabaoID uint32, hourExp, hourLingqi int64, ok bool) {
	if st == nil {
		return "", 0, 0, 0, false
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return "", 0, 0, 0, false
	}
	cfg, ok := HomeFabaoWarmBuildingOf(b.Type)
	if !ok {
		return "", 0, 0, 0, false
	}
	if t := st.HomeFabaoWarmTask(buildingID); t != nil {
		return t.Research, t.TargetID, cfg.HourExp, cfg.HourLingqi, true
	}
	return cfg.Research, 0, cfg.HourExp, cfg.HourLingqi, true
}

// HomeStartFabaoWarm 开始/切换温养：校验建筑、法宝与灵气，生成温养任务。
// 返回空串表示成功，否则为提示文本。
func (st *PlayerState) HomeStartFabaoWarm(buildingID, fabaoID uint32, now int64) string {
	if st == nil {
		return "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return "温养炉不存在"
	}
	cfg, ok := HomeFabaoWarmBuildingOf(b.Type)
	if !ok {
		return "该建筑不是法宝温养炉"
	}
	var fabao *FabaoInstance
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == fabaoID {
			fabao = &st.FabaoList[i]
			break
		}
	}
	if fabao == nil {
		return "法宝不存在"
	}
	if max := FabaoMaxGrade(); max > 0 && fabao.Grade >= max {
		return "法宝已达到最高等级"
	}
	if st.Home.Lingqi < cfg.HourLingqi {
		return "灵气不足"
	}
	// 同一温养炉只保留一个任务：切换法宝时先移除旧任务。
	if t := st.HomeFabaoWarmTask(buildingID); t != nil {
		st.HomeStopFabaoWarm(buildingID)
	}
	st.Home.Tasks = append(st.Home.Tasks, HomeTask{
		Kind:         HomeTaskFabao,
		BuildingID:   buildingID,
		BuildingType: b.Type,
		Research:     cfg.Research,
		TargetID:     fabaoID,
		StartAt:      now,
		FinishAt:     now + FabaoWarmCycleSec,
		CycleSec:     FabaoWarmCycleSec,
	})
	return ""
}

// HomeFabaoInfuse 法宝灌注（1189）：一次性消耗 1 小时灵气、给法宝加 1 小时经验。
// 复用温养炉 B051-B054 的 hour_exp/hour_lingqi 与 FabaoAddExp 口径，但不创建
// 温养任务——灌注是即时操作，温养（1192）才是持续 1 小时的挂机。
// 返回空串表示成功，否则为提示文本；拒绝路径不改动任何状态。
func (st *PlayerState) HomeFabaoInfuse(buildingID, fabaoID uint32) string {
	if st == nil {
		return "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil || b.State != 0 {
		return "温养炉不存在"
	}
	cfg, ok := HomeFabaoWarmBuildingOf(b.Type)
	if !ok {
		return "该建筑不是法宝温养炉"
	}
	var fabao *FabaoInstance
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == fabaoID {
			fabao = &st.FabaoList[i]
			break
		}
	}
	if fabao == nil {
		return "法宝不存在"
	}
	if max := FabaoMaxGrade(); max > 0 && fabao.Grade >= max {
		return "法宝已达到最高等级"
	}
	if st.Home.Lingqi < cfg.HourLingqi {
		return "灵气不足"
	}
	st.Home.Lingqi -= cfg.HourLingqi
	FabaoAddExp(fabao, cfg.HourExp)
	return ""
}

// HomeStopFabaoWarm 停止温养，返回是否确实移除了任务。
func (st *PlayerState) HomeStopFabaoWarm(buildingID uint32) bool {
	if st == nil {
		return false
	}
	kept := st.Home.Tasks[:0]
	removed := false
	for _, t := range st.Home.Tasks {
		if t.Kind == HomeTaskFabao && t.BuildingID == buildingID {
			removed = true
			continue
		}
		kept = append(kept, t)
	}
	st.Home.Tasks = kept
	return removed
}
