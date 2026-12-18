package fs2server

// 成就静态配置的加载测试。

import (
	questcfg "fs2server/internal/quest"
	"testing"
)

// TestAchievementConfigLoad 校验 501 条成就与关键字段。
func TestAchievementConfigLoad(t *testing.T) {
	all := questcfg.AchievementConfigs()
	if len(all) != 501 {
		t.Fatalf("成就配置应为 501 条，实际 %d", len(all))
	}
	for _, tc := range []struct {
		id    int32
		stats int32
		limit int32
	}{
		{11001, 1002, 1},
		{11002, 1002, 50},
		{11003, 1001, 1},
		{11007, 1001, 1000},
	} {
		c, ok := questcfg.AchievementByID(tc.id)
		if !ok {
			t.Fatalf("缺少成就 %d", tc.id)
		}
		if c.Stats != tc.stats || c.StatsLimit != tc.limit {
			t.Fatalf("成就 %d 的 stats/limit 应为 %d/%d，实际 %d/%d",
				tc.id, tc.stats, tc.limit, c.Stats, c.StatsLimit)
		}
	}
	if c, _ := questcfg.AchievementByID(11003); c.Point <= 0 || c.Name == "" {
		t.Fatalf("11003 的 point/name 未解析：%+v", c)
	}
}
