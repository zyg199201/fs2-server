package fs2server

import (
	"testing"
	"time"
)

// TestDailyLimit 测试每日次数限制（2026-12-06 已解除：始终可挑战，remain=-1）
func TestDailyLimit(t *testing.T) {
	st := &PlayerState{UID: 1}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("解除限制后应始终可以挑战")
	}
	if remain != -1 {
		t.Errorf("解除限制后剩余次数应为 -1（无限），实际: %d", remain)
	}

	// 消耗次数不再影响可挑战性
	ConsumeXuanGuanDailyCnt(st)
	ConsumeXuanGuanDailyCnt(st)
	ConsumeXuanGuanDailyCnt(st)
	can, remain = CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("消耗多次后仍应可挑战")
	}
	if remain != -1 {
		t.Errorf("消耗多次后剩余次数仍应为 -1，实际: %d", remain)
	}
}

// TestDailyReset 测试跨天重置（限制已解除，但天重置仍维护存档字段）
func TestDailyReset(t *testing.T) {
	// 模拟昨天
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	st := &PlayerState{
		UID:               1,
		XuanGuanDailyCnt:  3,
		XuanGuanLastReset: yesterday,
	}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("跨天应可挑战")
	}
	if remain != -1 {
		t.Errorf("解除限制后剩余次数应为 -1，实际: %d", remain)
	}
	if st.XuanGuanDailyCnt != 0 {
		t.Errorf("重置后 DailyCnt 应为0，实际: %d", st.XuanGuanDailyCnt)
	}
	if st.XuanGuanLastReset == yesterday {
		t.Error("重置后 LastReset 应更新为今天")
	}
}

// TestSameDayNoReset 测试同一天不重置
func TestSameDayNoReset(t *testing.T) {
	today := time.Now().Format("2006-01-02")
	st := &PlayerState{
		UID:               1,
		XuanGuanDailyCnt:  2,
		XuanGuanLastReset: today,
	}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("同一天应可挑战")
	}
	if remain != -1 {
		t.Errorf("解除限制后剩余次数应为 -1，实际: %d", remain)
	}
	if st.XuanGuanDailyCnt != 2 {
		t.Errorf("同一天 DailyCnt 不应改变，实际: %d", st.XuanGuanDailyCnt)
	}
}
