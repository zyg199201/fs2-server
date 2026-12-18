package fs2server

// activity_daily.go —— 活动任务每日完成次数与赏金结算。
//
// 活动面板（info_fs2_view_activity）的 act_acount 是「每日次数」，所以 897 的
// 完成次数必须按天重置。这里用北京时间日期串做跨天判定，与无极玄关/成汤之乱
// 的每日重置口径一致。
//
// 计数只有一个写入口：ActivityProgress。它做三件事——累加、钳到 acount、
// 满额时按配置的 liliang_point 结算赏金（同一天只结算一次）。各玩法的完成路径
// 一律调它，不要自己改 st.ActivityDaily，也不要自己加 LiliangToday，否则会
// 出现「面板次数」与「真实玩法」两套口径。

import (
	actcfg "fs2server/internal/activity"
	"time"
)

// 已接入真实计数的活动下标（info_fs2_view_activity 的数组位置）。
// 未接入的活动在 897 中如实返回 0 次——服务端确实没有完成记录。
const (
	ActivityNeidanLianhua   int32 = 18 // 炼化内丹：每成功炼化一次计 1 次（act_acount=15）
	ActivityXuanGuanClear   int32 = 19 // 无极玄关：每通关一层计 1 次
	ActivityZhanYaoFinish   int32 = 38 // 斩妖：每交一次任务计 1 次
	ActivityWanshouDing     int32 = 45 // 万兽之鼎：每完成一轮（4 阶段）计 1 次（act_acount=6）
	ActivityEscort          int32 = 67 // 护送任务：每完成一次护送计 1 次（act_acount=2）
	ActivityEquipStrengthen int32 = 77 // 装备强化：每成功强化一次计 1 次
	ActivitySummonLianyao   int32 = 78 // 灵兽炼妖：普通 +1、高级 +30（1 次 = 1 颗炼妖石）
	ActivityFabaoJilian     int32 = 81 // 法宝升级：每成功祭炼一次计 1 次（act_acount=1）
)

// activityCST 固定北京时间：0 点重置不受部署时区影响。
var activityCST = time.FixedZone("CST", 8*3600)

// activityToday 返回北京时间当天日期（YYYY-MM-DD）。
func activityToday() string {
	return time.Now().In(activityCST).Format("2006-01-02")
}

// activityWeekKey 返回本周一（北京时间）的日期键，用于周常活动的跨周重置。
// Monday 记 0、Sunday 记 6，往前推 offset 天就是本周一。
func activityWeekKey() string {
	t := time.Now().In(activityCST)
	offset := (int(t.Weekday()) + 6) % 7
	return t.AddDate(0, 0, -offset).Format("2006-01-02")
}

// isWeeklyActivityID 判断活动下标是否周常（act_type_text=="周常"）。
// 配置加载失败时返回 false，退化按日常处理（宁可多清、不可漏清）。
func isWeeklyActivityID(id int32) bool {
	c, ok := actcfg.ActivityByID(id)
	return ok && c.IsWeekly()
}

// dropDailyActivityEntries 清掉「日常」条目，保留「周常」条目。
func dropDailyActivityEntries(st *PlayerState) {
	for id := range st.ActivityDaily {
		if !isWeeklyActivityID(id) {
			delete(st.ActivityDaily, id)
		}
	}
	for id := range st.ActivitySettled {
		if !isWeeklyActivityID(id) {
			delete(st.ActivitySettled, id)
		}
	}
}

// dropWeeklyActivityEntries 清掉「周常」条目，保留「日常」条目。
func dropWeeklyActivityEntries(st *PlayerState) {
	for id := range st.ActivityDaily {
		if isWeeklyActivityID(id) {
			delete(st.ActivityDaily, id)
		}
	}
	for id := range st.ActivitySettled {
		if isWeeklyActivityID(id) {
			delete(st.ActivitySettled, id)
		}
	}
}

// NormalizeActivityDaily 初始化活动每日计数，并在跨天时清零。
// 满额赏金结算标记（ActivitySettled）与计数同一把日期键，一起清。
func NormalizeActivityDaily(st *PlayerState) {
	if st == nil {
		return
	}
	today := activityToday()
	week := activityWeekKey()
	if st.ActivityDaily == nil {
		st.ActivityDaily = map[int32]int32{}
	}
	if st.ActivitySettled == nil {
		st.ActivitySettled = map[int32]bool{}
	}

	// 跨天：只清「日常」条目，保留「周常」条目（周常跨周才清）。
	if st.ActivityDailyDate != today {
		dropDailyActivityEntries(st)
		st.ActivityDailyDate = today
		st.ActivitySettledDate = today
	} else if st.ActivitySettledDate != today {
		// 老档：计数已是今天、结算日期却为空 → 只补日常结算标记的日期，不清计数。
		for id := range st.ActivitySettled {
			if !isWeeklyActivityID(id) {
				delete(st.ActivitySettled, id)
			}
		}
		st.ActivitySettledDate = today
	}

	// 跨周：清「周常」条目。
	if st.ActivityWeekDate != week {
		dropWeeklyActivityEntries(st)
		st.ActivityWeekDate = week
	}
}

// NormalizeLiliang 归一赏金：跨天清「今日赏金」与「已领档位」，累计不清。
// 登录（state.go 的 Normalize 链经 NormalizeActivityDaily）与每次赏金相关操作都调它。
func NormalizeLiliang(st *PlayerState) {
	if st == nil {
		return
	}
	if st.LiliangDate != activityToday() {
		st.LiliangDate = activityToday()
		st.LiliangToday = 0
		st.LiliangClaimed = nil
	}
	if st.LiliangClaimed == nil {
		st.LiliangClaimed = []int32{}
	}
}

// AddLiliang 增加赏金（今日与累计同步加），并先做跨天归一。
func AddLiliang(st *PlayerState, n uint64) {
	if st == nil || n == 0 {
		return
	}
	NormalizeLiliang(st)
	st.LiliangToday += n
	st.LiliangTotal += n
}

// ActivityDailyUsed 返回某活动当日已用次数（跨天自动清零）。
func ActivityDailyUsed(st *PlayerState, id int32) int32 {
	NormalizeActivityDaily(st)
	if st == nil {
		return 0
	}
	return st.ActivityDaily[id]
}

// AddActivityDaily 累加某活动当日完成次数（跨天自动清零，不钳制、不结算）。
// 只给「只想知道次数、不想发赏金」的旧路径用；玩法完成请用 ActivityProgress。
func AddActivityDaily(st *PlayerState, id int32, delta int32) {
	if st == nil || id <= 0 || delta == 0 {
		return
	}
	NormalizeActivityDaily(st)
	v := st.ActivityDaily[id] + delta
	if v < 0 {
		v = 0
	}
	st.ActivityDaily[id] = v
}

// ActivityProgress 记一次活动完成，返回写后的计数与「本次是否刚结算了赏金」。
//
// 钳制：act_acount 是面板的每日上限，计数一律钳到它（act_unlimit 只表示
// 「做满后仍允许继续做」，不代表计数可以无限增长；超出的部分对面板无意义）。
// 结算：首次达到 act_acount 且 liliang_point>0 时发一次赏金，同一天不重复发。
func ActivityProgress(st *PlayerState, id int32, delta int32) (after int32, settled bool) {
	if st == nil || id <= 0 || delta == 0 {
		return 0, false
	}
	NormalizeActivityDaily(st)
	NormalizeLiliang(st)
	ac, ok := actcfg.ActivityByID(id)
	if !ok || ac == nil {
		AddActivityDaily(st, id, delta)
		return ActivityDailyUsed(st, id), false
	}

	v := st.ActivityDaily[id] + delta
	if v < 0 {
		v = 0
	}
	if ac.ACount > 0 && v > ac.ACount {
		v = ac.ACount
	}
	st.ActivityDaily[id] = v

	if ac.ACount <= 0 || v < ac.ACount || ac.LiliangPoint <= 0 || st.ActivitySettled[id] {
		return v, false
	}
	st.ActivitySettled[id] = true
	AddLiliang(st, uint64(ac.LiliangPoint))
	return v, true
}

// ActivityRemaining 返回当日还能做几次；配置没有上限（ACount<=0）时返回 -1。
// 注意 act_unlimit=1 只影响「做满后游戏是否拦住玩家」，不影响这个剩余值：
// 万兽鼎这类每日限轮数的玩法就是靠它判断要不要拒绝接取。
func ActivityRemaining(st *PlayerState, id int32) int32 {
	ac, ok := actcfg.ActivityByID(id)
	if !ok || ac == nil || ac.ACount <= 0 {
		return -1
	}
	left := ac.ACount - ActivityDailyUsed(st, id)
	if left < 0 {
		return 0
	}
	return left
}

// ActivitySettledToday 返回某活动今日的满额赏金是否已结算。
func ActivitySettledToday(st *PlayerState, id int32) bool {
	if st == nil {
		return false
	}
	NormalizeActivityDaily(st)
	return st.ActivitySettled[id]
}
