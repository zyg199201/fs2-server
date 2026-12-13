package fs2server

import "time"

// quest_event.go —— 活动任务（节日 / 周末 / 公测庆典）的投放窗口。
//
// 窗口口径（本项目自定，客户端数据里没有）：
//   - weekend：周六、周日全天开放；
//   - rotate ：按 ISO 周号轮换，`周号 % event_cycle == event_slot` 时开放。
// 目的：让 89 条历史活动任务都能轮到，而不是照原版运营日历永久锁死。

// questRepeatable 判断任务是否可重复（日常/活动：只看次数不写永久完成）。
func questRepeatable(q *QuestConfig) bool {
	if q == nil {
		return false
	}
	return q.Kind == "daily" || q.Kind == "event"
}

// questEventOpenAt 判断活动任务在 now 是否处于开放窗口；非活动任务恒为 true。
func questEventOpenAt(q *QuestConfig, now time.Time) bool {
	if q == nil || q.Kind != "event" {
		return true
	}
	switch q.EventKind {
	case "weekend":
		switch now.Weekday() {
		case time.Saturday, time.Sunday:
			return true
		}
		return false
	case "rotate":
		if q.EventCycle <= 0 {
			return false // 生成器没给轮换表，宁可不开也不要把活动常态摊开
		}
		_, week := now.ISOWeek()
		return int32(week)%q.EventCycle == q.EventSlot
	default:
		return true
	}
}

// questEventOpen 是 questEventOpenAt(now) 的便捷封装。
func questEventOpen(q *QuestConfig) bool { return questEventOpenAt(q, time.Now()) }
