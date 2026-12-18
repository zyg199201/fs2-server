package fs2server

// ranking_data.go —— 排行榜的数据口径与静态数据。
//
// 设计：docs/superpowers/specs/2026-12-08-排行榜修复-design.md
// 实施：docs/superpowers/plans/2026-12-08-排行榜修复-plan.md
//
// 本文件只放「榜单类型、行结构、分系定位」这类静态/纯函数口径；
// 扫描、排序、分页、快照在 ranking.go。

import (
	"encoding/json"
	"fs2server/internal/assets"
	equipcfg "fs2server/internal/equip"
	"io/fs"
	"log"
	"strconv"
	"sync"
)

// 榜单类型，数值与客户端 panel/ranking/ranking_data.lua.dec 的 RANK_TYPE_USER_* 一致。
const (
	RankTypeGradeAll         int32 = 1  // 等级总榜
	RankTypeGradeSchool      int32 = 2  // 等级门派榜
	RankTypeAchieve          int32 = 3  // 修行榜
	RankTypeAbilityAll       int32 = 4  // 实力总榜
	RankTypeAbilitySchool    int32 = 5  // 实力门派榜
	RankTypeSummonSingle     int32 = 6  // 单灵兽榜
	RankTypeCash             int32 = 7  // 财富榜
	RankTypeJingjieAbility   int32 = 8  // 境界实力榜
	RankTypeWar              int32 = 9  // 战记榜（无数据源）
	RankTypeZhanbao          int32 = 10 // 战报榜（无数据源）
	RankTypeXuanGuan         int32 = 11 // 玄关榜
	RankTypeRenqiAll         int32 = 12 // 人气总榜（无数据源）
	RankTypeRenqiToday       int32 = 13 // 人气今日（无数据源）
	RankTypeStrengthKindOut  int32 = 14 // 输出分榜
	RankTypeStrengthKindHeal int32 = 15 // 治疗分榜
	RankTypeStrengthKindCtrl int32 = 16 // 控制分榜
	RankTypeStrengthKindDef  int32 = 17 // 防护分榜
	RankTypeShajie           int32 = 20 // 杀劫榜（无数据源）
	RankTypeSummonAll        int32 = 21 // 灵兽总榜
	RankTypeFamily           int32 = 22 // 家族榜（无数据源）
	RankTypeFabaoAttack      int32 = 23 // 法宝攻击榜
	RankTypeFabaoAssist      int32 = 24 // 法宝辅助榜
	RankTypeHome             int32 = 25 // 家园榜（无数据源）
	RankTypeDigong           int32 = 26 // 地宫榜（无数据源）
	RankTypeDouShou          int32 = 27 // 斗兽场榜（无数据源）
	RankTypeRenqiWeek        int32 = 28 // 人气周榜（无数据源）
	RankTypeKuafu            int32 = 29 // 英雄会/跨服榜（无数据源）
	RankTypeShijuezhen       int32 = 30 // 十绝阵榜（无数据源）
)

// RankRow 是内部统一行。handlers 按协议结构体字段名映射成 map。
// key 与 tiebreak 只在包内使用：key 用于快照对齐，tiebreak 用于等级同分看经验。
type RankRow struct {
	Rank    int32
	ModRank int32
	UID     uint32
	Name    string
	Org     string
	School  int32
	Score   int64
	// Type 在灵兽榜是灵兽配置 id，在法宝榜是法宝配置 id。
	Type int32
	// SummonID / Grow 仅单灵兽榜使用。
	SummonID uint32
	Grow     int32
	// Online 仅法宝榜使用（1 在线 / 0 离线）。
	Online int32
	// SchoolDepartment 仅分系榜使用（系别名）。
	SchoolDepartment string

	key      string
	tiebreak int64
}

// rankHasData 判断该榜是否有真实数据源；空榜统一返回 total_page=1 与空数组。
func rankHasData(typ int32) bool {
	switch typ {
	case RankTypeGradeAll, RankTypeGradeSchool, RankTypeAchieve, RankTypeAbilityAll,
		RankTypeAbilitySchool, RankTypeSummonSingle, RankTypeCash, RankTypeJingjieAbility,
		RankTypeXuanGuan, RankTypeStrengthKindOut, RankTypeStrengthKindHeal,
		RankTypeStrengthKindCtrl, RankTypeStrengthKindDef, RankTypeSummonAll,
		RankTypeFabaoAttack, RankTypeFabaoAssist:
		return true
	}
	return false
}

// ---- 分系定位（客户端 logic_const.lua.dec 的 DEPART_TO_LOCATION） ----

type departLocationFile struct {
	Version     int               `json:"version"`
	Departments map[string]string `json:"departments"`
}

var (
	departLocationOnce sync.Once
	departLocations    map[string]string
)

// DepartLocations 返回系名 → 战斗定位（物理输出/法术输出/治疗/控制/防护）。
func DepartLocations() map[string]string {
	departLocationOnce.Do(func() {
		departLocations = map[string]string{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/depart_location.json")
		if err != nil {
			log.Printf("rank: 读取 depart_location.json 失败（分系榜将为空）: %v", err)
			return
		}
		var f departLocationFile
		if err := json.Unmarshal(raw, &f); err != nil {
			log.Printf("rank: 解析 depart_location.json 失败: %v", err)
			return
		}
		for name, loc := range f.Departments {
			departLocations[name] = loc
		}
	})
	return departLocations
}

// departmentNameOf 用 School + Depart 反查系名；解析不到返回空串。
// 不写死系号：系名来自 equipcfg.EquipRulesTable().Departments，系号经
// departGroupIndexOfName 对齐（西昆仑的列表顺序与真实系号相反）。
func departmentNameOf(st *PlayerState) string {
	if st == nil {
		return ""
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return ""
	}
	for _, name := range rules.Departments[strconv.Itoa(int(st.School))] {
		if departGroupIndexOfName[name] == st.Depart {
			return name
		}
	}
	return ""
}

// locationKindOf 把玩家所属系别映射到 14/15/16/17；无法定位返回 0。
func locationKindOf(st *PlayerState) int32 {
	switch DepartLocations()[departmentNameOf(st)] {
	case "物理输出", "法术输出":
		return RankTypeStrengthKindOut
	case "治疗":
		return RankTypeStrengthKindHeal
	case "控制":
		return RankTypeStrengthKindCtrl
	case "防护":
		return RankTypeStrengthKindDef
	}
	return 0
}
