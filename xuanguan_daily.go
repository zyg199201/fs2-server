package fs2server

// xuanguan_daily.go —— 无极玄关每日次数限制和重置。
//
// 规则：
//   - 每日可挑战 3 次（来自配置 DailyChallengeLimit）
//   - 每天北京时间 0 点重置
//   - 跳层不消耗每日次数
//   - 失败也消耗次数

import (
	"time"
)

// xuanGuanCST 固定北京时间：服务器部署时区变化不影响 0 点重置。
var xuanGuanCST = time.FixedZone("CST", 8*3600)

// xuanGuanToday 返回北京时间当天日期（YYYY-MM-DD）。
func xuanGuanToday() string {
	return time.Now().In(xuanGuanCST).Format("2006-01-02")
}

// CheckXuanGuanDailyLimit 检查玩家今日是否还能挑战。
// 返回 (是否可挑战, 剩余次数)。
// 2026-12-06 用户要求解除每日次数限制：始终可挑战，剩余次数返回 -1（无限）。
// 仍保留跨天重置，便于旧存档的 XuanGuanDailyCnt 字段继续维护。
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

	return true, -1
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
