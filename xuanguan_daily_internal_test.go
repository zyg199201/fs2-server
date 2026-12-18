package fs2server

import (
	"testing"
	"time"
)

// TestDailyLimit 测试每日 3 次限制（2026-12-12 恢复，修法 A）。
func TestDailyLimit(t *testing.T) {
	st := &PlayerState{UID: 1}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("初始应可挑战")
	}
	if remain != 3 {
		t.Errorf("初始剩余次数应为 3，实际: %d", remain)
	}

	// 用满 3 次后拒绝。
	ConsumeXuanGuanDailyCnt(st)
	ConsumeXuanGuanDailyCnt(st)
	ConsumeXuanGuanDailyCnt(st)
	can, remain = CheckXuanGuanDailyLimit(st)
	if can {
		t.Error("用满 3 次后应拒绝挑战")
	}
	if remain != 0 {
		t.Errorf("用满后剩余次数应为 0，实际: %d", remain)
	}
}

// TestDailyReset 测试跨天重置：昨天用满 3 次，今天应恢复为 3 次可挑战。
func TestDailyReset(t *testing.T) {
	// 模拟昨天
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	st := &PlayerState{
		UID:           1,
		XuanGuanState: XuanGuanState{XuanGuanDailyCnt: 3, XuanGuanLastReset: yesterday},
	}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("跨天应可挑战")
	}
	if remain != 3 {
		t.Errorf("跨天重置后剩余次数应为 3，实际: %d", remain)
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
		UID:           1,
		XuanGuanState: XuanGuanState{XuanGuanDailyCnt: 2, XuanGuanLastReset: today},
	}

	can, remain := CheckXuanGuanDailyLimit(st)
	if !can {
		t.Error("同一天应可挑战")
	}
	if remain != 1 {
		t.Errorf("同一天已用 2 次，剩余次数应为 1，实际: %d", remain)
	}
	if st.XuanGuanDailyCnt != 2 {
		t.Errorf("同一天 DailyCnt 不应改变，实际: %d", st.XuanGuanDailyCnt)
	}
}
