package fs2server

import (
	"testing"
)

// TestSortXuanGuanRanking 测试排行榜排序
func TestSortXuanGuanRanking(t *testing.T) {
	players := []XuanGuanRankInfo{
		{UID: 1, Name: "玩家A", Level: 10, BestLevel: 20},
		{UID: 2, Name: "玩家B", Level: 15, BestLevel: 30},
		{UID: 3, Name: "玩家C", Level: 10, BestLevel: 20},
		{UID: 4, Name: "玩家D", Level: 20, BestLevel: 40},
	}

	sorted := sortXuanGuanRanking(players)

	// 验证排序：按 BestLevel 降序
	if sorted[0].Name != "玩家D" {
		t.Errorf("第一名应为玩家D（BestLevel=40），实际: %s", sorted[0].Name)
	}
	if sorted[1].Name != "玩家B" {
		t.Errorf("第二名应为玩家B（BestLevel=30），实际: %s", sorted[1].Name)
	}
	// 玩家A 和玩家C BestLevel 相同，按 UID 升序
	if sorted[2].Name != "玩家A" {
		t.Errorf("第三名应为玩家A（UID=1），实际: %s", sorted[2].Name)
	}
	if sorted[3].Name != "玩家C" {
		t.Errorf("第四名应为玩家C（UID=3），实际: %s", sorted[3].Name)
	}
}

// TestGetXuanGuanRanking 测试获取排行榜（前N名）
func TestGetXuanGuanRanking(t *testing.T) {
	// 生成100个测试玩家
	players := make([]XuanGuanRankInfo, 0, 100)
	for i := 0; i < 100; i++ {
		players = append(players, XuanGuanRankInfo{
			UID:       uint32(i + 1),
			Name:      string(rune('A'+i%26)) + string(rune('0'+i/26)),
			Level:     int32(i),
			BestLevel: int32(i * 2),
		})
	}

	// 取前10名
	top10 := getTopXuanGuanRanking(players, 10)
	if len(top10) != 10 {
		t.Errorf("应返回10名，实际: %d", len(top10))
	}

	// 验证第一名是 BestLevel 最高的
	if top10[0].BestLevel != 198 {
		t.Errorf("第一名 BestLevel 应为198，实际: %d", top10[0].BestLevel)
	}
}
