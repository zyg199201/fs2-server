package fs2server

import (
	dungeoncfg "fs2server/internal/dungeon"
	"testing"
)

// TestCompleteLevel100 测试第100层特殊奖励
func TestCompleteLevel100(t *testing.T) {
	rewards := calculateXuanGuanRewards(100)

	// 验证第100层特殊奖励
	if rewards.Exp < 1000000 {
		t.Errorf("第100层经验应>=100万，实际: %d", rewards.Exp)
	}
	if rewards.Cash < 10000000 {
		t.Errorf("第100层金钱应>=1000万，实际: %d", rewards.Cash)
	}
	if len(rewards.Items) == 0 {
		t.Error("第100层应有物品奖励")
	}

	// 第 100 层配置已改为宝盒 + 宝石（2026-12-06 玄关奖励重做）：至少含一颗宝石。
	hasGem := false
	for _, item := range rewards.Items {
		if len(item.Type) >= 2 && item.Type[:2] == "BS" {
			hasGem = true
			break
		}
	}
	if !hasGem {
		t.Error("第100层应包含宝石奖励")
	}
}

// TestCalculateXuanGuanRewards 测试普通层奖励计算
func TestCalculateXuanGuanRewards(t *testing.T) {
	// 测试第1层
	rewards1 := calculateXuanGuanRewards(1)
	lvl1 := dungeoncfg.GetXuanGuanLevel(1)
	if rewards1.Exp != lvl1.ExpReward {
		t.Errorf("第1层经验不匹配，期望%d，实际%d", lvl1.ExpReward, rewards1.Exp)
	}

	// 测试里程碑层（第10层）
	rewards10 := calculateXuanGuanRewards(10)
	lvl10 := dungeoncfg.GetXuanGuanLevel(10)
	if rewards10.Exp != lvl10.ExpReward {
		t.Errorf("第10层经验不匹配，期望%d，实际%d", lvl10.ExpReward, rewards10.Exp)
	}
}

// TestXuanGuanRewardStruct 测试奖励结构
func TestXuanGuanRewardStruct(t *testing.T) {
	rewards := XuanGuanReward{
		Exp:  1000,
		Cash: 10000,
		Items: []dungeoncfg.XuanGuanItemReward{
			{ID: 10001, Count: 1, Name: "经验丹"},
		},
	}

	if rewards.Exp != 1000 {
		t.Errorf("经验不匹配，期望1000，实际%d", rewards.Exp)
	}
	if rewards.Cash != 10000 {
		t.Errorf("金钱不匹配，期望10000，实际%d", rewards.Cash)
	}
	if len(rewards.Items) != 1 {
		t.Errorf("物品数量不匹配，期望1，实际%d", len(rewards.Items))
	}
}
