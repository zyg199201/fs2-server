package fs2server

import (
	actcfg "fs2server/internal/activity"
	"testing"
)

// activity_weekly_internal_test.go —— 第 2 批：周常活动（61/62/88）按周重置，
// 日常活动仍按天重置。

func TestWeeklyActivityParsing(t *testing.T) {
	for _, id := range []int32{61, 62, 88} {
		c, ok := actcfg.ActivityByID(id)
		if !ok || c == nil {
			t.Fatalf("活动 %d 应有配置", id)
		}
		if !c.IsWeekly() {
			t.Fatalf("活动 %d（%s）应识别为周常，type_text=%q", id, c.Name, c.TypeText)
		}
	}
	// 日常活动不应被识别为周常。
	for _, id := range []int32{20, 42, 44} {
		c, ok := actcfg.ActivityByID(id)
		if !ok || c == nil {
			t.Fatalf("活动 %d 应有配置", id)
		}
		if c.IsWeekly() {
			t.Fatalf("活动 %d（%s）不应是周常，type_text=%q", id, c.Name, c.TypeText)
		}
	}
}

// TestWeeklyCountSurvivesDailyReset 跨天时日常清、周常保留（还在同一周）。
func TestWeeklyCountSurvivesDailyReset(t *testing.T) {
	st := &PlayerState{
		ActivityState: ActivityState{
			ActivityDaily:     map[int32]int32{20: 1, 88: 1},
			ActivitySettled:   map[int32]bool{20: true, 88: true},
			ActivityDailyDate: "2000-01-01", // 伪造跨天
			ActivityWeekDate:  activityWeekKey(),
		},
	}
	NormalizeActivityDaily(st)

	if _, ok := st.ActivityDaily[20]; ok {
		t.Fatal("日常活动 20 跨天应清零")
	}
	if st.ActivityDaily[88] != 1 {
		t.Fatalf("周常活动 88 同周跨天应保留，实得 %d", st.ActivityDaily[88])
	}
	if _, ok := st.ActivitySettled[20]; ok {
		t.Fatal("日常结算标记 20 跨天应清零")
	}
	if !st.ActivitySettled[88] {
		t.Fatal("周常结算标记 88 同周应保留")
	}
	if st.ActivityWeekDate != activityWeekKey() {
		t.Fatalf("周键应为本周一，实得 %q", st.ActivityWeekDate)
	}
}

// TestWeeklyCountResetsOnWeekChange 跨周时周常清零。
func TestWeeklyCountResetsOnWeekChange(t *testing.T) {
	st := &PlayerState{
		ActivityState: ActivityState{
			ActivityDaily:       map[int32]int32{88: 1, 20: 3},
			ActivitySettled:     map[int32]bool{88: true},
			ActivityDailyDate:   activityToday(),
			ActivitySettledDate: activityToday(),
			ActivityWeekDate:    "2000-01-01", // 伪造跨周
		},
	}
	NormalizeActivityDaily(st)

	if _, ok := st.ActivityDaily[88]; ok {
		t.Fatal("周常活动 88 跨周应清零")
	}
	if _, ok := st.ActivitySettled[88]; ok {
		t.Fatal("周常结算标记 88 跨周应清零")
	}
	// 日常不受影响（当天还没跨天）。
	if st.ActivityDaily[20] != 3 {
		t.Fatalf("日常活动 20 当天不应被清，实得 %d", st.ActivityDaily[20])
	}
	if st.ActivityWeekDate != activityWeekKey() {
		t.Fatalf("周键应更新为本周一，实得 %q", st.ActivityWeekDate)
	}
}
