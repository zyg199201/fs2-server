package fs2server

// lineup_state.go —— 玩家阵法养成数据（等级/熟练）。
//
// 客户端 module/fight/lineup 的口径：
//   - 1071 rpc_server_lineup_info → 1070 rpc_client_lineup_info，逐阵回
//     lineup_t{lineup, jingjie, exp, maxExp}，面板显示「等级/熟练/上限」；
//   - 1072 rpc_server_lineup_set_default → 1069 rpc_client_lineup_default，
//     设置玩家默认阵法（0 = 无阵法）。
//
// 等级来源（用户口径 2026-12-13）：**队长该阵的阵法等级**决定全队加成。
// 阵法靠吃「XX秘传阵图」（ZH00087..ZH00092，每个 +5 熟练度）成长：
// 每级满 100 熟练升 1 级，上限 5 级。数值区间见 zhenfa_config.go 的 desc1..5。

import "sort"

const (
	// LineupSkillPerLevel 每级所需熟练度。
	LineupSkillPerLevel = uint32(100)
	// LineupSkillItemGain 每张阵图提供的熟练度（客户端物品说明：5 点）。
	LineupSkillItemGain = uint32(5)
)

// LineupState 玩家在一个阵上的养成进度。
// Level 是阵法等级（1..5，对应 desc1..5 档），Skill 是当前档内熟练（0..99）。
type LineupState struct {
	Level uint32
	Skill uint32
}

// NormalizeLineupID 把多种入参形态收敛成阵法 id：
//   - 0 = 无阵法；
//   - 1..6 = 客户端下拉序号（换算成 1000+n）；
//   - 1001..1006 = 阵法 id。
//
// 其余值返回 -1（非法）。
func NormalizeLineupID(v int32) int32 {
	switch {
	case v == 0:
		return 0
	case v >= 1 && v <= 6:
		return 1000 + v
	case v >= 1001 && v <= 1006:
		return v
	default:
		return -1
	}
}

// normalizeLineup 惰性建表并收敛脏档，可在任意 Normalize 路径重复调用。
//   - Lineups == nil → 为全部已配置阵法建 1 级 0 熟练；
//   - 未知阵 id 删除；等级钳 1..5；熟练钳 0..99（满 100 视为进 1 级）。
func (st *PlayerState) normalizeLineup() {
	if st == nil {
		return
	}
	if st.Lineups == nil {
		st.Lineups = map[int32]LineupState{}
	}
	ids := LineupIDs()
	for _, id := range ids {
		if _, ok := st.Lineups[id]; !ok {
			st.Lineups[id] = LineupState{Level: 1}
		}
	}
	for id, ls := range st.Lineups {
		if _, ok := LineupCfgOf(id); !ok {
			delete(st.Lineups, id)
			continue
		}
		if ls.Level == 0 {
			ls.Level = 1
		}
		if ls.Level > uint32(LineupMaxLevel) {
			ls.Level = uint32(LineupMaxLevel)
			ls.Skill = 0
		}
		if ls.Skill >= LineupSkillPerLevel {
			if ls.Level >= uint32(LineupMaxLevel) {
				// 满级：熟练条保留满值（面板 exp=maxExp 显示「满」），
				// 不能清零，否则每次 Normalize 都会把满级玩家误判成可继续吃阵图。
				ls.Skill = LineupSkillPerLevel
			} else {
				extra := ls.Skill / LineupSkillPerLevel
				ls.Skill %= LineupSkillPerLevel
				if ls.Level+extra >= uint32(LineupMaxLevel) {
					ls.Level = uint32(LineupMaxLevel)
					ls.Skill = LineupSkillPerLevel
				} else {
					ls.Level += extra
				}
			}
		}
		st.Lineups[id] = ls
	}
	if id := NormalizeLineupID(st.LineupDefault); id >= 0 {
		st.LineupDefault = id
	} else {
		st.LineupDefault = 0
	}
}

// NormalizeLineup 是 normalizeLineup 的导出入口，供 handlers 在物品使用等
// 非 actor 内部路径做脏档收敛。
func (st *PlayerState) NormalizeLineup() {
	st.normalizeLineup()
}

// LineupLevel 返回某阵的等级（0 表示未配置/未知；老档缺数据按 1 级）。
func (st *PlayerState) LineupLevel(id int32) int32 {
	if st == nil {
		return 0
	}
	if _, ok := LineupCfgOf(id); !ok {
		return 0
	}
	if st.Lineups == nil {
		return 1
	}
	ls, ok := st.Lineups[id]
	if !ok {
		return 1
	}
	lv := int32(ls.Level)
	if lv < 1 {
		lv = 1
	}
	if lv > LineupMaxLevel {
		lv = LineupMaxLevel
	}
	return lv
}

// LineupSkill 返回某阵当前档内熟练度。
func (st *PlayerState) LineupSkill(id int32) uint32 {
	if st == nil || st.Lineups == nil {
		return 0
	}
	return st.Lineups[id].Skill
}

// SetLineupDefault 设置默认阵法；id 非法返回 false。
func (st *PlayerState) SetLineupDefault(id int32) bool {
	if id = NormalizeLineupID(id); id < 0 {
		return false
	}
	if id != 0 {
		if _, ok := LineupCfgOf(id); !ok {
			return false
		}
	}
	st.normalizeLineup()
	st.LineupDefault = id
	return true
}

// AddLineupSkill 给某阵加熟练并自动升级，返回升级后的等级与是否升级。
// 已达 5 级时熟练钳在上限，不再增长。
func (st *PlayerState) AddLineupSkill(id int32, gain uint32) (level int32, leveledUp bool) {
	if st == nil || gain == 0 {
		return 0, false
	}
	if _, ok := LineupCfgOf(id); !ok {
		return 0, false
	}
	st.normalizeLineup()
	ls := st.Lineups[id]
	before := ls.Level
	ls.Skill += gain
	for ls.Level < uint32(LineupMaxLevel) && ls.Skill >= LineupSkillPerLevel {
		ls.Skill -= LineupSkillPerLevel
		ls.Level++
	}
	if ls.Level >= uint32(LineupMaxLevel) {
		ls.Level = uint32(LineupMaxLevel)
		if ls.Skill > LineupSkillPerLevel {
			ls.Skill = LineupSkillPerLevel
		}
	}
	st.Lineups[id] = ls
	return int32(ls.Level), ls.Level != before
}

// LineupInfoRows 生成 1070 的 lineup_t 数组（按阵 id 升序）：
// lineup / jingjie(等级) / exp(当前熟练) / maxExp(每级上限)。
func LineupInfoRows(st *PlayerState) []interface{} {
	rows := make([]interface{}, 0, len(LineupIDs()))
	if st == nil {
		return rows
	}
	st.normalizeLineup()
	ids := append([]int32(nil), LineupIDs()...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		rows = append(rows, map[string]interface{}{
			"lineup":  int32(id),
			"jingjie": st.LineupLevel(id),
			"exp":     int32(st.LineupSkill(id)),
			"maxExp":  int32(LineupSkillPerLevel),
		})
	}
	return rows
}

// lineupItemToLineupID 阵图物品 → 阵法 id（数据见 info_other_item 的物品说明）。
var lineupItemToLineupID = map[string]int32{
	"ZH00087": 1001, // 山河社稷阵图
	"ZH00088": 1002, // 先天八卦阵图
	"ZH00089": 1003, // 都天烈火阵图
	"ZH00090": 1004, // 周天星斗阵图
	"ZH00091": 1005, // 内景真雷阵图
	"ZH00092": 1006, // 两仪微尘阵图
}

// LineupIDForItem 按阵图物品 cType 返回目标阵法 id。
func LineupIDForItem(cType string) (int32, bool) {
	id, ok := lineupItemToLineupID[cType]
	return id, ok
}
