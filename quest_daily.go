package fs2server

import (
	"fmt"
	"strings"
	"time"
)

// quest_daily.go —— 日常/周常任务的次数口径（P2，2026-12-13）。
//
// 为什么不用 CompletedQuests：日常任务是**可重复**的，CompletedQuests 是
// 「永久完成」，写进去玩家第二天就再也接不到。日常只在 DailyDone 里累计次数，
// 次数达上限后当天不再可接，跨天自动清零。
//
// 口径与客户端活动面板（897/882）保持一致：面板显示「今日已完成次数」，
// 我们的计数就是那个数字的来源之一（玩法类由各玩法自己累加，任务类走这里）。

// questDayKey 返回某时刻的日期键（本地时区，YYYY-MM-DD）。
func questDayKey(now time.Time) string { return now.Format("2006-01-02") }

// questWeekKey 返回某时刻的 ISO 周键（2026-W51）。
func questWeekKey(now time.Time) string {
	y, w := now.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w)
}

// NormalizeDailyQuests 惰性建表并在跨天/跨周时清零（幂等）。
func NormalizeDailyQuests(st *PlayerState, now time.Time) {
	if st == nil {
		return
	}
	if st.DailyDone == nil {
		st.DailyDone = map[string]int32{}
	}
	if st.WeeklyDone == nil {
		st.WeeklyDone = map[string]int32{}
	}
	day := questDayKey(now)
	if st.DailyDate != day {
		st.DailyDate = day
		st.DailyDone = map[string]int32{}
	}
	week := questWeekKey(now)
	if st.WeeklyKey != week {
		st.WeeklyKey = week
		st.WeeklyDone = map[string]int32{}
	}
}

// DailyQuestUsedAt 返回某时刻所在日期内该任务的完成次数。
func DailyQuestUsedAt(st *PlayerState, id string, now time.Time) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyQuests(st, now)
	return st.DailyDone[id]
}

// WeeklyQuestUsedAt 返回某时刻所在 ISO 周内该任务的完成次数。
func WeeklyQuestUsedAt(st *PlayerState, id string, now time.Time) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyQuests(st, now)
	return st.WeeklyDone[id]
}

// DailyQuestUsed 返回某任务今日已完成次数（跨天读到 0）。
func DailyQuestUsed(st *PlayerState, id string) int32 {
	return DailyQuestUsedAt(st, id, time.Now())
}

// WeeklyQuestUsed 返回某任务本周已完成次数。
func WeeklyQuestUsed(st *PlayerState, id string) int32 {
	return WeeklyQuestUsedAt(st, id, time.Now())
}

// AddDailyQuestDoneAt 在指定时刻记一次日常完成（同时累加周次数）。
func AddDailyQuestDoneAt(st *PlayerState, id string, now time.Time) {
	if st == nil || id == "" {
		return
	}
	NormalizeDailyQuests(st, now)
	st.DailyDone[id]++
	st.WeeklyDone[id]++
}

// AddDailyQuestDone 记一次日常完成（同时累加周次数）。
func AddDailyQuestDone(st *PlayerState, id string) {
	AddDailyQuestDoneAt(st, id, time.Now())
}

// dailyQuestKindCap 是每天最多完成的日常/活动条数（跨类别共用一份预算）。
//
// 日常 93 条 + 活动 91 条全部 level_req=1、全部「每天 1 次」，不设总量上限时
// 玩家一天能把 184 条全做一遍，按每条 5% 升级经验就是 9 级多——升级节奏会被
// 日常彻底打穿，主线设计的等级曲线失去意义。锁 10 条后日常的日产出约半级，
// 主线仍然是主要升级路径。
const dailyQuestKindCap = 10

// dailyLimitReachedAt 判断该任务在指定时刻是否已到今日/本周上限（0 = 不限）。
func dailyLimitReachedAt(st *PlayerState, q *QuestConfig, now time.Time) bool {
	if st == nil || q == nil {
		return false
	}
	// 活动任务池（赏金/师门/传闻/寻宝/大侠）：可重复上限读活动面板剩余次数
	// （act_acount），不看 quest 自己的 daily_limit=1，也不占 dailyQuestKindCap 的
	// 10 条预算（师门 20 次是同一族任务的重复，不是 20 条不同日常）。
	if isDailyPoolQuest(q) {
		if pool, ok := PoolForQuest(q.ID); ok {
			left := ActivityRemaining(st, PoolActivityID(st, pool))
			return left == 0 // 仅当明确无剩余次数时拦截；-1（不限）不拦
		}
	}
	if q.DailyLimit > 0 && DailyQuestUsedAt(st, q.ID, now) >= q.DailyLimit {
		return true
	}
	if q.WeeklyLimit > 0 && WeeklyQuestUsedAt(st, q.ID, now) >= q.WeeklyLimit {
		return true
	}
	// 日常/活动共用每日总量预算：不管挑哪条，当天做满 dailyQuestKindCap 条就收工。
	if questRepeatable(q) && DailyDoneCountAt(st, "", now) >= dailyQuestKindCap {
		return true
	}
	return false
}

// dailyLimitReached 判断该任务今天/本周是否已到上限（0 = 不限）。
func dailyLimitReached(st *PlayerState, q *QuestConfig) bool {
	return dailyLimitReachedAt(st, q, time.Now())
}

// dailyQuestBonusExp 日常任务的补发经验。
// 客户端任务表里日常的经验普遍是 0（真实奖励由活动面板按场次另发），照抄配置
// 会让「每天做一次」毫无收益。这里按「当前等级升下一级所需经验的 5%」补，
// 随等级自动放大，不写死任何绝对数字。
//
// 为什么是 5% 而不是 10%：日常/活动每天共有 dailyQuestKindCap 条可做，
// 10 条 × 5% ≈ 半级/天，主线仍是主要升级路径；写 10% 时一天就能刷掉 1 级，
// 叠上活动窗口会更快，玩家会直接从门槛以下跳到下一章。
func dailyQuestBonusExp(st *PlayerState) uint32 {
	if st == nil {
		return 0
	}
	need := ExpNextForLevel(st.Level)
	if need == 0 {
		return 0
	}
	return need / 20
}

// DailyDoneCountAt 返回某时刻当天**已完成的不同日常任务条数**。
// family 非空时只数 id 前缀匹配的族（如 "cg_smll" 只数师门日常）。
// 用途：【升级推荐】那批「今天做完 N 条日常」的清单任务。
func DailyDoneCountAt(st *PlayerState, family string, now time.Time) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyQuests(st, now)
	var n int32
	for id, c := range st.DailyDone {
		if c <= 0 {
			continue
		}
		if family != "" && !strings.HasPrefix(id, family) {
			continue
		}
		n++
	}
	return n
}

// DailyDoneCount 是 DailyDoneCountAt 的「现在」薄封装。
func DailyDoneCount(st *PlayerState, family string) int32 {
	return DailyDoneCountAt(st, family, time.Now())
}

// NormalizeDailyKills 跨天清零普通战斗计数（幂等）。
func NormalizeDailyKills(st *PlayerState, now time.Time) {
	if st == nil {
		return
	}
	day := questDayKey(now)
	if st.DailyKillDate != day {
		st.DailyKillDate = day
		st.DailyKills = 0
	}
}

// AddDailyKill 记一场普通战斗胜利，返回当天累计场次。
func AddDailyKill(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyKills(st, time.Now())
	st.DailyKills++
	return st.DailyKills
}

// DailyKillCount 返回当天普通战斗胜利场次。
func DailyKillCount(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyKills(st, time.Now())
	return st.DailyKills
}

// NormalizeDailyTeamKills 跨天清零组队战斗计数（幂等）。
func NormalizeDailyTeamKills(st *PlayerState, now time.Time) {
	if st == nil {
		return
	}
	day := questDayKey(now)
	if st.DailyTeamKillDate != day {
		st.DailyTeamKillDate = day
		st.DailyTeamKills = 0
	}
}

// AddDailyTeamKill 记一场「队伍≥2 人」的普通战斗胜利，返回当天累计。
func AddDailyTeamKill(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyTeamKills(st, time.Now())
	st.DailyTeamKills++
	return st.DailyTeamKills
}

// DailyTeamKillCount 返回当天组队战斗胜利场次。
func DailyTeamKillCount(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	NormalizeDailyTeamKills(st, time.Now())
	return st.DailyTeamKills
}
