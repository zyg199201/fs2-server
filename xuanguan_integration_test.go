package fs2server

import (
	"testing"
)

// TestXuanGuanFullFlow 测试无极玄关完整流程
func TestXuanGuanFullFlow(t *testing.T) {
	// 1. 创建测试服务器和玩家
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	st := &PlayerState{
		UID:     1,
		Name:    "测试玩家",
		Yuanbao: 1000,
	}
	sess.actor = &PlayerActor{UID: 1, State: st}

	// 2. 初始状态验证
	if st.XuanGuanLevel != 0 {
		t.Errorf("初始层应为0，实际: %d", st.XuanGuanLevel)
	}

	// 3. 显示面板
	srv.XuanGuan().sendXuanGuanPanel(sess)

	// 4. 开始挑战（第1层）
	srv.XuanGuan().startXuanGuanFight(sess)
	if st.XuanGuanDailyCnt != 1 {
		t.Errorf("应消耗1次机会，实际: %d", st.XuanGuanDailyCnt)
	}

	// 5. 模拟战斗胜利（直接更新状态，绕过 lookupSession）
	st.XuanGuanLevel = 1
	st.XuanGuanBestLevel = 1

	// 6. 验证奖励计算
	rewards := calculateXuanGuanRewards(1)
	if rewards.Exp <= 0 {
		t.Error("第1层应有经验奖励")
	}

	// 7. 继续挑战（第2层）
	srv.XuanGuan().startXuanGuanFight(sess)
	st.XuanGuanLevel = 2
	st.XuanGuanBestLevel = 2

	// 8. 测试跳层（从第2层跳到第5层，需要先设置 BestLevel）
	st.XuanGuanBestLevel = 10 // 设置较高最好成绩
	initialYuanbao := st.Yuanbao
	err := doSkipLevel(sess, 5)
	if err != nil {
		t.Fatalf("跳层失败: %v", err)
	}
	if st.XuanGuanLevel != 5 {
		t.Errorf("跳层后应为第5层，实际: %d", st.XuanGuanLevel)
	}
	if st.Yuanbao >= initialYuanbao {
		t.Error("跳层应消耗元宝")
	}

	// 9. 每日 3 次限制（2026-12-12 恢复）：补足 3 次后应被拒绝
	for st.XuanGuanDailyCnt < 3 {
		ConsumeXuanGuanDailyCnt(st)
	}
	can, remain := CheckXuanGuanDailyLimit(st)
	if can {
		t.Error("用满 3 次后应被拒绝")
	}
	if remain != 0 {
		t.Errorf("用满后剩余次数应为 0，实际: %d", remain)
	}

	// 10. 测试排行榜
	ranking := []XuanGuanRankInfo{
		{UID: 1, Name: "测试玩家", Level: st.XuanGuanLevel, BestLevel: st.XuanGuanBestLevel},
		{UID: 2, Name: "其他玩家", Level: 10, BestLevel: 20},
	}
	sorted := sortXuanGuanRanking(ranking)
	if sorted[0].Name != "其他玩家" {
		t.Error("其他玩家（BestLevel=20）应排第一")
	}

	t.Logf("完整流程测试通过！当前层=%d 最好成绩=%d 元宝=%d", st.XuanGuanLevel, st.XuanGuanBestLevel, st.Yuanbao)
}

// TestXuanGuanDailyResetFlow 测试每日重置流程
func TestXuanGuanDailyResetFlow(t *testing.T) {
	st := &PlayerState{
		UID: 1,
		XuanGuanState: XuanGuanState{
			XuanGuanLevel:     10,
			XuanGuanBestLevel: 15,
			XuanGuanDailyCnt:  3,
			XuanGuanLastReset: "2020-01-01", // 昨天或更早
		},
	}

	// 检查每日限制（每日 3 次，跨天重置）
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

	// 验证进度未丢失
	if st.XuanGuanLevel != 10 {
		t.Errorf("层数应保持10，实际: %d", st.XuanGuanLevel)
	}
	if st.XuanGuanBestLevel != 15 {
		t.Errorf("最好成绩应保持15，实际: %d", st.XuanGuanBestLevel)
	}
}
