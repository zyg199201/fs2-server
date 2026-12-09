package fs2server

// xinfa_state.go —— 心法系统的持久化状态与归一化。
//
// 接入方式（只改一处）：在 state.go 的 PlayerState 里加一个字段
//
//	Xinfa XinfaState
//
// msgpack 按字段名编码，老档缺这个字段读出来是零值（Levels == nil），
// 由 Normalize() 里的 normalizeXinfa() 惰性建表，不需要迁移脚本。

import "time"

// XinfaState 是玩家的心法养成数据。
type XinfaState struct {
	// Levels 心法 id(10001..10020) → 等级（0 表示未学习，上限 XinfaMaxLevel
	// 且不超过当前境界上限）。
	Levels map[uint32]uint32 `json:"levels,omitempty"`
	// Exp 当前可用的心法熟练度（升级时扣除，不是累计值）。
	Exp uint32 `json:"exp,omitempty"`
	// ShengWang 声望点（1 点 = 10 点熟练度，见 XinfaShengWangPerExp）。
	ShengWang uint32 `json:"shengwang,omitempty"`
	// AutoUse 心法秘录自动使用开关（客户端 btn_check）。
	AutoUse bool `json:"autoUse,omitempty"`
	// Wing 是否已心法羽化（客户端据此隐藏「羽化」按钮）。
	Wing bool `json:"wing,omitempty"`
	// Cunfang 是否已存方（1462 use_cunfang 的完成标记）。
	Cunfang bool `json:"cunfang,omitempty"`
	// BookDay 上次使用心法秘录的日期（yyyymmdd），用于每日次数重置。
	BookDay int32 `json:"bookDay,omitempty"`
	// BookUsed 当日已使用秘录次数（0..XinfaBookDailyLimit）。
	BookUsed int32 `json:"bookUsed,omitempty"`
}

// todayStamp 返回本地日期 yyyymmdd（与服务端其它每日重置口径一致）。
func todayStamp() int32 {
	t := time.Now()
	return int32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// normalizeXinfa 惰性建表并做越界收敛，可在任意 Normalize 路径重复调用。
//
// 收敛规则：
//   - Levels == nil → 建空表；
//   - 等级 > XinfaMaxLevel → 截到上限；等级为 0 的条目直接删掉（保持表紧凑）；
//   - 未知心法 id（不在 XinfaDefs 里）→ 删除，避免脏档撑大存档；
//   - BookDay 不是今天 → 当日已用次数清零。
func (st *PlayerState) normalizeXinfa() {
	if st == nil {
		return
	}
	if st.Xinfa.Levels == nil {
		st.Xinfa.Levels = map[uint32]uint32{}
	}
	for id, lv := range st.Xinfa.Levels {
		if _, ok := XinfaDefByID(id); !ok || lv == 0 {
			delete(st.Xinfa.Levels, id)
			continue
		}
		if lv > uint32(XinfaMaxLevel) {
			st.Xinfa.Levels[id] = uint32(XinfaMaxLevel)
		}
	}
	if st.Xinfa.Exp > 1<<30 {
		// 脏档防线：熟练度不可能超过 10 亿，超出说明字段错位，直接归零。
		st.Xinfa.Exp = 0
	}
	if st.Xinfa.ShengWang > XinfaMaxShengWang {
		st.Xinfa.ShengWang = XinfaMaxShengWang
	}
	if st.Xinfa.BookDay != todayStamp() {
		st.Xinfa.BookDay = todayStamp()
		st.Xinfa.BookUsed = 0
	}
	if st.Xinfa.BookUsed < 0 || st.Xinfa.BookUsed > XinfaBookDailyLimit {
		st.Xinfa.BookUsed = 0
	}
}

// NormalizeXinfa 是 normalizeXinfa 的导出入口，供 handlers 包在物品使用等
// 非 actor 内部路径上做脏档收敛（每日次数重置、未知 id 清理）。
func (st *PlayerState) NormalizeXinfa() {
	st.normalizeXinfa()
}

// XinfaLevel 返回某心法的当前等级（0 = 未学习）。
func (st *PlayerState) XinfaLevel(id uint32) uint32 {
	if st == nil || st.Xinfa.Levels == nil {
		return 0
	}
	return st.Xinfa.Levels[id]
}

// XinfaJingjie 返回玩家当前境界（1..5，越低等级返回 1）。
func (st *PlayerState) XinfaJingjie() int32 {
	if st == nil {
		return 1
	}
	if jj := LegacyJingjieByLevel(int32(st.Level)); jj > 0 {
		return jj
	}
	return 1
}

// XinfaLevelCap 返回当前境界下心法的等级上限。
func (st *PlayerState) XinfaLevelCap() int32 {
	return XinfaMaxLevelForJingjie(st.XinfaJingjie())
}

// XinfaBookRemain 返回今日还可使用的心法秘录次数。
func (st *PlayerState) XinfaBookRemain() int32 {
	if st == nil {
		return 0
	}
	st.normalizeXinfa()
	remain := XinfaBookDailyLimit - st.Xinfa.BookUsed
	if remain < 0 {
		return 0
	}
	return remain
}

// XinfaQingxinNeedValue 返回重置心法所需的清心丹数量。
func (st *PlayerState) XinfaQingxinNeedValue() int32 {
	if st == nil {
		return 1
	}
	return XinfaQingxinNeed(st.Xinfa.Levels)
}
