package fs2server

// activity_daily_internal_test.go —— 活动每日计数的跨天重置与累加。

import (
	"testing"
	"time"
)

func TestActivityDailyResetAndAdd(t *testing.T) {
	st := &PlayerState{
		ActivityState: ActivityState{
			ActivityDaily:     map[int32]int32{ActivityXuanGuanClear: 5},
			ActivityDailyDate: "2000-01-01",
		},
	}
	if got := ActivityDailyUsed(st, ActivityXuanGuanClear); got != 0 {
		t.Fatalf("跨天应清零，实得 %d", got)
	}
	if st.ActivityDailyDate != activityToday() {
		t.Fatalf("重置日期应更新为今天，实得 %q", st.ActivityDailyDate)
	}

	AddActivityDaily(st, ActivityXuanGuanClear, 1)
	AddActivityDaily(st, ActivityXuanGuanClear, 1)
	if got := ActivityDailyUsed(st, ActivityXuanGuanClear); got != 2 {
		t.Fatalf("同日累加应为 2，实得 %d", got)
	}

	// 同一天再次读取不得清零。
	if got := ActivityDailyUsed(st, ActivityXuanGuanClear); got != 2 {
		t.Fatalf("同日不应清零，实得 %d", got)
	}

	// 非法 delta / 空指针不改变状态、不 panic。
	AddActivityDaily(st, ActivityXuanGuanClear, 0)
	AddActivityDaily(nil, ActivityXuanGuanClear, 1)
	if got := ActivityDailyUsed(st, ActivityXuanGuanClear); got != 2 {
		t.Fatalf("非法写入不应改变计数，实得 %d", got)
	}

	// ActivityDailyDate 为今天时，其它字段为零值也应正常读写。
	st2 := &PlayerState{ActivityState: ActivityState{ActivityDailyDate: time.Now().In(activityCST).Format("2006-01-02")}}
	AddActivityDaily(st2, ActivitySummonLianyao, 3)
	if got := ActivityDailyUsed(st2, ActivitySummonLianyao); got != 3 {
		t.Fatalf("今天应保留累加值 3，实得 %d", got)
	}
}
