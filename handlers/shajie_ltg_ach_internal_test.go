package handlers

// shajie_ltg_ach_internal_test.go —— 临潼关 4 条战斗成就的判定守卫：
// 31022 三箭 60 秒内、31023 魂能峰值、31024 殷破败在雷开高血时被击退、31025 双石灵存活。
// 走真实成就数据（临潼关副本），困难难度。

import (
	"testing"

	"fs2server"
)

func ltgAchFixture(t *testing.T) *flowFixture {
	t.Helper()
	return p4FixtureDiff(t, "困难")
}

func ltgGranted(f *flowFixture, id int32) bool {
	_, ok := f.w.ByUID(1).State.AchieveDone[id]
	return ok
}

// 31022：3 支箭的发射时间跨度 ≤ 60 秒才算。
func TestLtgAchieveArrowsWithinWindow(t *testing.T) {
	f := ltgAchFixture(t)
	// 跨度 59 秒 → 达成。
	f.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, ArrowTimes: []int64{100, 130, 159},
	})
	if !ltgGranted(f, 31022) {
		t.Fatal("三箭 59 秒内应达成 31022")
	}

	g := ltgAchFixture(t)
	// 跨度 61 秒 → 不达成。
	g.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, ArrowTimes: []int64{100, 130, 161},
	})
	if ltgGranted(g, 31022) {
		t.Fatal("三箭跨度 61 秒不应达成 31022")
	}

	h := ltgAchFixture(t)
	// 只有 2 支箭 / 或者败局 → 不达成。
	h.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, ArrowTimes: []int64{100, 130},
	})
	if ltgGranted(h, 31022) {
		t.Fatal("少于 3 支箭不应达成 31022")
	}
	i := ltgAchFixture(t)
	i.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: false, ArrowTimes: []int64{100, 120, 140},
	})
	if ltgGranted(i, 31022) {
		t.Fatal("败局不应达成 31022")
	}
}

// 31023：魂能峰值 ≥ 5 且胜利。
func TestLtgAchieveSoulShock(t *testing.T) {
	f := ltgAchFixture(t)
	f.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, SoulEnergyMax: 5,
	})
	if !ltgGranted(f, 31023) {
		t.Fatal("魂能 5 层取胜应达成 31023")
	}

	g := ltgAchFixture(t)
	g.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, SoulEnergyMax: 4,
	})
	if ltgGranted(g, 31023) {
		t.Fatal("魂能 4 层不应达成 31023")
	}

	h := ltgAchFixture(t)
	h.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: false, SoulEnergyMax: 9,
	})
	if ltgGranted(h, 31023) {
		t.Fatal("败局不应达成 31023")
	}
}

// 31024：殷破败逃跑、且逃跑瞬间雷开 >90% 气血。
func TestLtgAchieveFleeHighPeerHP(t *testing.T) {
	f := ltgAchFixture(t)
	f.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, FledNames: []string{"殷破败"}, FleePeerHPPct: 91,
	})
	if !ltgGranted(f, 31024) {
		t.Fatal("雷开 91% 时击退殷破败应达成 31024")
	}

	g := ltgAchFixture(t)
	g.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, FledNames: []string{"殷破败"}, FleePeerHPPct: 90,
	})
	if ltgGranted(g, 31024) {
		t.Fatal("阈值是 >90%，恰好 90% 不应达成 31024")
	}

	h := ltgAchFixture(t)
	h.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true, FledNames: []string{"雷开"}, FleePeerHPPct: 95,
	})
	if ltgGranted(h, 31024) {
		t.Fatal("逃跑者是雷开不应达成 31024")
	}
}

// 31025：两只守城石灵都没死。
func TestLtgAchieveGuardianStonesAlive(t *testing.T) {
	f := ltgAchFixture(t)
	f.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true,
		Enemies: []fs2server.EnemyFightStat{
			{Name: "守城石灵·左"},
			{Name: "守城石灵·右"},
			{Name: "巨神兵", Dead: true},
		},
	})
	if !ltgGranted(f, 31025) {
		t.Fatal("双石灵存活应达成 31025")
	}

	g := ltgAchFixture(t)
	g.flow.judgeFightAchievements(1, "临潼关", "困难", fs2server.FightResult{
		Win: true,
		Enemies: []fs2server.EnemyFightStat{
			{Name: "守城石灵·左"},
			{Name: "守城石灵·右", Dead: true},
			{Name: "巨神兵", Dead: true},
		},
	})
	if ltgGranted(g, 31025) {
		t.Fatal("拆掉一只石灵不应达成 31025")
	}
}
