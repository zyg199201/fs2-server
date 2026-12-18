package fs2server

import (
	dungeoncfg "fs2server/internal/dungeon"
	"testing"
)

// TestLoadXuanGuanConfig 测试无极玄关配置加载
func TestLoadXuanGuanConfig(t *testing.T) {
	cfg := dungeoncfg.LoadXuanGuanConfig()
	if cfg == nil {
		t.Fatal("配置加载失败")
	}

	if cfg.TotalLevels != 100 {
		t.Errorf("总层数应为100，实际: %d", cfg.TotalLevels)
	}

	if cfg.DailyChallengeLimit != 3 {
		t.Errorf("每日挑战次数应为3，实际: %d", cfg.DailyChallengeLimit)
	}

	// 测试查询第1层
	lvl1 := dungeoncfg.GetXuanGuanLevel(1)
	if lvl1 == nil {
		t.Fatal("第1层配置为空")
	}
	if lvl1.Level != 1 {
		t.Errorf("第1层 Level 应为1，实际: %d", lvl1.Level)
	}
	if lvl1.ExpReward <= 0 {
		t.Error("第1层经验奖励应大于0")
	}
	if lvl1.CashReward <= 0 {
		t.Error("第1层金钱奖励应大于0")
	}

	// 测试里程碑层（第10层）
	lvl10 := dungeoncfg.GetXuanGuanLevel(10)
	if lvl10 == nil {
		t.Fatal("第10层配置为空")
	}
	if !lvl10.IsMilestone {
		t.Error("第10层应为里程碑层")
	}
	if lvl10.ExpReward <= lvl1.ExpReward {
		t.Error("里程碑层经验应大于普通层")
	}

	// 测试第100层
	lvl100 := dungeoncfg.GetXuanGuanLevel(100)
	if lvl100 == nil {
		t.Fatal("第100层配置为空")
	}
	if lvl100.ExpReward < 1000000 {
		t.Errorf("第100层经验应>=100万，实际: %d", lvl100.ExpReward)
	}
	if lvl100.CashReward < 10000000 {
		t.Errorf("第100层金钱应>=1000万，实际: %d", lvl100.CashReward)
	}

	// 测试无效层
	lvl0 := dungeoncfg.GetXuanGuanLevel(0)
	if lvl0 != nil {
		t.Error("第0层应返回nil")
	}
	lvl101 := dungeoncfg.GetXuanGuanLevel(101)
	if lvl101 != nil {
		t.Error("第101层应返回nil")
	}
}
