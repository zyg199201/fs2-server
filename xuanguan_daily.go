package fs2server

// xuanguan_daily.go —— 无极玄关每日次数限制和重置。
//
// 规则：
//   - 每日可挑战 3 次（来自配置 DailyChallengeLimit）
//   - 每天北京时间 0 点重置
//   - 跳层不消耗每日次数
//   - 失败也消耗次数

import (
	dungeoncfg "fs2server/internal/dungeon"
	"time"
)

// xuanGuanCST 固定北京时间：服务器部署时区变化不影响 0 点重置。
var xuanGuanCST = time.FixedZone("CST", 8*3600)

// xuanGuanToday 返回北京时间当天日期（YYYY-MM-DD）。
func xuanGuanToday() string {
	return time.Now().In(xuanGuanCST).Format("2006-01-02")
}

// CheckXuanGuanDailyLimit 检查玩家今日是否还能挑战，返回 (是否可挑战, 剩余次数)。
//
// 规则（用户 2026-12-12 确认的修法 A）：每日 3 次（配置 daily_challenge_limit），
// 北京时间 0:00 跨天归零。2026-12-06 曾临时解除限制（恒 true/-1），本次恢复。
// 跨天归零是惰性的（下次检查时触发），调用方拿到 can 后再决定是否放行。
//
// 跨天只重置次数：当前层与最好成绩都不回退（用户 2026-12-12 口径：整点刷新的
// 是挑战次数）。跳层因此按「可跳到最好成绩，或保底跳当前这一层」处理，见
// xuanguan.go 的 maxSkipLevel/canSkipLevel。
func CheckXuanGuanDailyLimit(st *PlayerState) (bool, int32) {
	if st == nil {
		return false, 0
	}

	// 获取今天日期（北京时间）
	today := xuanGuanToday()

	// 如果不是同一天，重置次数
	if st.XuanGuanLastReset != today {
		st.XuanGuanDailyCnt = 0
		st.XuanGuanLastReset = today
	}

	limit := int32(3)
	if cfg := dungeoncfg.LoadXuanGuanConfig(); cfg != nil && cfg.DailyChallengeLimit > 0 {
		limit = cfg.DailyChallengeLimit
	}
	if st.XuanGuanDailyCnt >= limit {
		return false, 0
	}
	return true, limit - st.XuanGuanDailyCnt
}

// ConsumeXuanGuanDailyCnt 消耗一次每日挑战次数。
func ConsumeXuanGuanDailyCnt(st *PlayerState) {
	if st == nil {
		return
	}

	// 确保日期是最新的
	today := xuanGuanToday()
	if st.XuanGuanLastReset != today {
		st.XuanGuanDailyCnt = 0
		st.XuanGuanLastReset = today
	}

	st.XuanGuanDailyCnt++
}
