package fs2server

import (
	"testing"
)

// TestXuanGuanStateFields 测试 PlayerState 中的无极玄关字段
func TestXuanGuanStateFields(t *testing.T) {
	st := &PlayerState{UID: 1}

	// 初始值应为零值
	if st.XuanGuanLevel != 0 {
		t.Errorf("初始层应为0，实际: %d", st.XuanGuanLevel)
	}
	if st.XuanGuanBestLevel != 0 {
		t.Errorf("初始最好成绩应为0，实际: %d", st.XuanGuanBestLevel)
	}
	if st.XuanGuanDailyCnt != 0 {
		t.Errorf("初始每日次数应为0，实际: %d", st.XuanGuanDailyCnt)
	}
	if st.XuanGuanLastReset != "" {
		t.Errorf("初始重置日期应为空，实际: %s", st.XuanGuanLastReset)
	}

	// 赋值测试
	st.XuanGuanLevel = 5
	st.XuanGuanBestLevel = 10
	st.XuanGuanDailyCnt = 2
	st.XuanGuanLastReset = "2026-12-06"

	if st.XuanGuanLevel != 5 {
		t.Errorf("XuanGuanLevel 赋值失败，期望5，实际: %d", st.XuanGuanLevel)
	}
	if st.XuanGuanBestLevel != 10 {
		t.Errorf("XuanGuanBestLevel 赋值失败，期望10，实际: %d", st.XuanGuanBestLevel)
	}
	if st.XuanGuanDailyCnt != 2 {
		t.Errorf("XuanGuanDailyCnt 赋值失败，期望2，实际: %d", st.XuanGuanDailyCnt)
	}
	if st.XuanGuanLastReset != "2026-12-06" {
		t.Errorf("XuanGuanLastReset 赋值失败，期望'2026-12-06'，实际: %s", st.XuanGuanLastReset)
	}
}
