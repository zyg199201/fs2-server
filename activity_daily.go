package fs2server

// activity_daily.go —— 活动任务每日完成次数。
//
// 活动面板（info_fs2_view_activity）的 act_acount 是「每日次数」，所以 897 的
// 完成次数必须按天重置。这里用北京时间日期串做跨天判定，与无极玄关/成汤之乱
// 的每日重置口径一致。
//
// 计数的写入方是各玩法自己的完成路径（见下方 Activity* 常量）；897 handler
// 只读取，不再自行推算，避免出现「面板次数」与「真实玩法」两套口径。

import "time"

// 已接入真实计数的活动下标（info_fs2_view_activity 的数组位置）。
// 未接入的活动在 897 中如实返回 0 次——服务端确实没有完成记录。
const (
	ActivityXuanGuanClear   int32 = 19 // 无极玄关：每通关一层计 1 次
	ActivityZhanYaoFinish   int32 = 38 // 斩妖：每交一次任务计 1 次
	ActivityEscort          int32 = 67 // 护送任务：每完成一次护送计 1 次（act_acount=2）
	ActivityEquipStrengthen int32 = 77 // 装备强化：每成功强化一次计 1 次
	ActivitySummonLianyao   int32 = 78 // 灵兽炼妖：每炼妖一次计 1 次
)

// activityCST 固定北京时间：0 点重置不受部署时区影响。
var activityCST = time.FixedZone("CST", 8*3600)

// activityToday 返回北京时间当天日期（YYYY-MM-DD）。
func activityToday() string {
	return time.Now().In(activityCST).Format("2006-01-02")
}

// NormalizeActivityDaily 初始化活动每日计数，并在跨天时清零。
func NormalizeActivityDaily(st *PlayerState) {
	if st == nil {
		return
	}
	if st.ActivityDaily == nil {
		st.ActivityDaily = map[int32]int32{}
	}
	if today := activityToday(); st.ActivityDailyDate != today {
		st.ActivityDaily = map[int32]int32{}
		st.ActivityDailyDate = today
	}
}

// ActivityDailyUsed 返回某活动当日已用次数（跨天自动清零）。
func ActivityDailyUsed(st *PlayerState, id int32) int32 {
	NormalizeActivityDaily(st)
	if st == nil {
		return 0
	}
	return st.ActivityDaily[id]
}

// AddActivityDaily 累加某活动当日完成次数（跨天自动清零）。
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
