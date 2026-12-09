package fs2server

// home_effects.go —— 家园科技的实际效果配置（embed/data/home_effects.json）。
//
// 客户端 info_construct_research 只描述“研究什么”，效果数值写在 desc 文本里。
// 为避免在 Go 里硬编码技能 ID，这里用一份数据表把科技 ID 映射到效果：
//   - build_speed_pct   建造提速百分比（取已学最高档）
//   - breed_speed_pct   妖仆繁衍提速百分比（取已学最高档）
//   - plant_speed_pct   灵材种植提速百分比（取已学最高档）
//   - lingqi_per_day    每日灵气额外产出（已学累加）
//   - servant_cap_bonus 妖仆上限增量（取已学最高档）
//   - visit_lingqi / dianhua_lingqi  访问/点化灵气（玩法未接入，仅保留数据）
//
// 启动时强校验：每条科技必须被分类为“纯解锁”或出现在效果表中，避免漏配。

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"
)

// HomeEffects 科技效果总表。
type HomeEffects struct {
	BuildSpeedPct   map[string]int64 `json:"build_speed_pct"`
	BreedSpeedPct   map[string]int64 `json:"breed_speed_pct"`
	PlantSpeedPct   map[string]int64 `json:"plant_speed_pct"`
	LingqiPerDay    map[string]int64 `json:"lingqi_per_day"`
	ServantCapBonus map[string]int32 `json:"servant_cap_bonus"`
	VisitLingqi     map[string]int64 `json:"visit_lingqi"`
	DianhuaLingqi   map[string]int64 `json:"dianhua_lingqi"`
}

var (
	homeEffOnce sync.Once
	homeEffErr  error
	homeEffects *HomeEffects
)

func loadHomeEffects(fsys fs.FS, research map[string]HomeResearchReq) error {
	raw, err := fs.ReadFile(fsys, "embed/data/home_effects.json")
	if err != nil {
		return fmt.Errorf("读 home_effects.json: %w", err)
	}
	var eff HomeEffects
	if err := json.Unmarshal(raw, &eff); err != nil {
		return fmt.Errorf("解析 home_effects.json: %w", err)
	}

	groups := []map[string]int64{
		eff.BuildSpeedPct, eff.BreedSpeedPct, eff.PlantSpeedPct,
		eff.LingqiPerDay, eff.VisitLingqi, eff.DianhuaLingqi,
	}
	classified := map[string]bool{}
	for _, g := range groups {
		for id, v := range g {
			if _, ok := research[id]; !ok {
				return fmt.Errorf("home_effects: 科技 %s 不存在于 info_construct_research", id)
			}
			if v <= 0 {
				return fmt.Errorf("home_effects: 科技 %s 的数值非法 %d", id, v)
			}
			classified[id] = true
		}
	}
	for id, v := range eff.ServantCapBonus {
		if _, ok := research[id]; !ok {
			return fmt.Errorf("home_effects: 科技 %s 不存在于 info_construct_research", id)
		}
		if v <= 0 {
			return fmt.Errorf("home_effects: 科技 %s 的上限增量非法 %d", id, v)
		}
		classified[id] = true
	}

	for id, req := range research {
		if classified[id] {
			continue
		}
		// 纯解锁类科技没有数值效果：建筑建造科技 / 灵物种植科技。
		if req.Type == "建筑建造科技" || req.Type == "灵物种植科技" {
			continue
		}
		return fmt.Errorf("home_effects: 科技 %s（%s）未配置效果", id, req.Type)
	}

	homeEffects = &eff
	return nil
}

// HomeEffectsTable 返回只读效果表（未加载时为 nil）。
func HomeEffectsTable() *HomeEffects { return homeEffects }

// homeMaxLearnedPct 取已学科技中的最高百分比（链式升级档位不累加）。
func homeMaxLearnedPct(st *PlayerState, table map[string]int64) int64 {
	var max int64
	for id, v := range table {
		if st.HomeLearned(id) && v > max {
			max = v
		}
	}
	return max
}

// HomeBuildSpeedPct 建造提速百分比。
func (st *PlayerState) HomeBuildSpeedPct() int64 {
	if homeEffects == nil {
		return 0
	}
	return homeMaxLearnedPct(st, homeEffects.BuildSpeedPct)
}

// HomeBreedSpeedPct 妖仆繁衍提速百分比。
func (st *PlayerState) HomeBreedSpeedPct() int64 {
	if homeEffects == nil {
		return 0
	}
	return homeMaxLearnedPct(st, homeEffects.BreedSpeedPct)
}

// HomePlantSpeedPct 灵材种植提速百分比。
func (st *PlayerState) HomePlantSpeedPct() int64 {
	if homeEffects == nil {
		return 0
	}
	return homeMaxLearnedPct(st, homeEffects.PlantSpeedPct)
}

// HomeLingqiPerDay 每日额外灵气（已学累加）。
func (st *PlayerState) HomeLingqiPerDay() int64 {
	if homeEffects == nil {
		return 0
	}
	var sum int64
	for id, v := range homeEffects.LingqiPerDay {
		if st.HomeLearned(id) {
			sum += v
		}
	}
	return sum
}

// HomeDianhuaLingqiBonus 点化灵气加成：已学的点化科技（S104/S105/S106/S108）累加。
// 口径同 HomeLingqiPerDay（§12：访问者科技，非被访者）。
func (st *PlayerState) HomeDianhuaLingqiBonus() int64 {
	if homeEffects == nil {
		return 0
	}
	var sum int64
	for id, v := range homeEffects.DianhuaLingqi {
		if st.HomeLearned(id) {
			sum += v
		}
	}
	return sum
}

// HomeServantCapBonus 妖仆上限增量（取已学最高档）。
func (st *PlayerState) HomeServantCapBonus() int32 {
	if homeEffects == nil {
		return 0
	}
	var max int32
	for id, v := range homeEffects.ServantCapBonus {
		if st.HomeLearned(id) && v > max {
			max = v
		}
	}
	return max
}

// HomeEffectiveServantCap 实际妖仆上限 = 基础上限 + 科技增量。
func (st *PlayerState) HomeEffectiveServantCap() int32 {
	base := int32(0)
	if rules := HomeRule(); rules != nil {
		base = rules.ServantCap
	}
	return base + st.HomeServantCapBonus()
}

// homeScaleDuration 按“速度提高 pct%”折算时长：时长 × 100/(100+pct)。
func homeScaleDuration(sec, pct int64) int64 {
	if sec <= 0 || pct <= 0 {
		return sec
	}
	n := sec * 100 / (100 + pct)
	if n < 1 {
		n = 1
	}
	return n
}

// 确保 once 变量不被误用（保留给需要显式重置的测试）。
func resetHomeEffectsForTest() {
	homeEffOnce = sync.Once{}
	homeEffErr = nil
	homeEffects = nil
}
