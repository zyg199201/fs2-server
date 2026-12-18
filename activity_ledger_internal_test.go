package fs2server

// activity_ledger_internal_test.go —— 账本的钳制、满额赏金结算与跨天语义。

import (
	actcfg "fs2server/internal/activity"
	"testing"
)

func TestActivityProgressClampAndSettle(t *testing.T) {
	st := &PlayerState{}
	// 67 护送：acount=2、liliang_point=15。
	if after, settled := ActivityProgress(st, ActivityEscort, 1); after != 1 || settled {
		t.Fatalf("第 1 次：after=%d settled=%v，期望 1/false", after, settled)
	}
	if st.LiliangToday != 0 {
		t.Fatalf("未满额不应发赏金，实得 %d", st.LiliangToday)
	}

	if after, settled := ActivityProgress(st, ActivityEscort, 1); after != 2 || !settled {
		t.Fatalf("第 2 次：after=%d settled=%v，期望 2/true", after, settled)
	}
	if st.LiliangToday != 15 || st.LiliangTotal != 15 {
		t.Fatalf("满额应发 15 赏金，实得 today=%d total=%d", st.LiliangToday, st.LiliangTotal)
	}

	// 超出上限：计数钳在 2，不重复发赏金。
	if after, settled := ActivityProgress(st, ActivityEscort, 1); after != 2 || settled {
		t.Fatalf("超上限：after=%d settled=%v，期望 2/false", after, settled)
	}
	if st.LiliangToday != 15 {
		t.Fatalf("赏金不得重复发，实得 %d", st.LiliangToday)
	}
}

func TestActivityProgressLianyaoSuperClamp(t *testing.T) {
	st := &PlayerState{}
	// 78 灵兽炼妖：acount=10，高级炼妖一次 +30 → 钳到 10 并结算 10 赏金。
	if after, settled := ActivityProgress(st, ActivitySummonLianyao, 30); after != 10 || !settled {
		t.Fatalf("高级炼妖：after=%d settled=%v，期望 10/true", after, settled)
	}
	if st.LiliangToday != 10 {
		t.Fatalf("应发 10 赏金，实得 %d", st.LiliangToday)
	}
}

func TestActivityProgressCrossDayRetainsTotal(t *testing.T) {
	st := &PlayerState{
		ActivityState: ActivityState{
			ActivityDaily:       map[int32]int32{ActivityEscort: 2},
			ActivityDailyDate:   "2000-01-01",
			ActivitySettled:     map[int32]bool{ActivityEscort: true},
			ActivitySettledDate: "2000-01-01",
			LiliangDate:         "2000-01-01",
			LiliangToday:        15,
			LiliangTotal:        40,
		},
	}
	// 跨天：次数与结算标记都清，赏金今日清零、累计保留。
	if after, settled := ActivityProgress(st, ActivityEscort, 1); after != 1 || settled {
		t.Fatalf("跨天后首次：after=%d settled=%v，期望 1/false", after, settled)
	}
	if st.LiliangToday != 0 {
		t.Fatalf("跨天今日赏金应清零，实得 %d", st.LiliangToday)
	}
	if st.LiliangTotal != 40 {
		t.Fatalf("累计赏金应保留 40，实得 %d", st.LiliangTotal)
	}
	// 当天再做满一次，仍能再领 15。
	if _, settled := ActivityProgress(st, ActivityEscort, 1); !settled || st.LiliangToday != 15 {
		t.Fatalf("新的一天应能再结算，settled=%v today=%d", settled, st.LiliangToday)
	}
	if st.LiliangTotal != 55 {
		t.Fatalf("累计应为 55，实得 %d", st.LiliangTotal)
	}
}

func TestActivityRemaining(t *testing.T) {
	st := &PlayerState{}
	if got := ActivityRemaining(st, ActivityWanshouDing); got != 6 {
		t.Fatalf("万兽鼎初始剩余应 6，实得 %d", got)
	}
	for i := 0; i < 6; i++ {
		ActivityProgress(st, ActivityWanshouDing, 1)
	}
	if got := ActivityRemaining(st, ActivityWanshouDing); got != 0 {
		t.Fatalf("做满 6 轮后剩余应 0，实得 %d", got)
	}
	// 无上限配置（acount=0）返回 -1。
	if got := ActivityRemaining(st, 999); got != -1 {
		t.Fatalf("未知活动应返回 -1，实得 %d", got)
	}
}

func TestActivityShopConfig(t *testing.T) {
	goods := actcfg.ActivityGoodsList()
	if len(goods) < 8 {
		t.Fatalf("商品表应至少 8 条，实得 %d", len(goods))
	}
	g, ok := actcfg.ActivityGoodsByCType("ZH00004")
	if !ok || g.Name != "炼妖石" || g.Price != 30 || g.Count != 1 {
		t.Fatalf("炼妖石配置不符：%+v ok=%v", g, ok)
	}
	want := map[int32]uint64{1: 40, 2: 80, 3: 120, 4: 160}
	for j, v := range want {
		if got, ok := actcfg.ActivityFootValueLimit(j); !ok || got != v {
			t.Fatalf("档位 j=%d 应 %d，实得 %d ok=%v", j, v, got, ok)
		}
	}
	var found bool
	for _, it := range actcfg.ActivityFootRewards(2) {
		if it.Type == "ZH00413" {
			found = true
		}
	}
	if !found {
		t.Fatalf("j=2 奖励应含逍遥游 ZH00413，实得 %+v", actcfg.ActivityFootRewards(2))
	}
}

func TestNormalizeLiliangClearClaimed(t *testing.T) {
	st := &PlayerState{ActivityState: ActivityState{LiliangDate: "2000-01-01", LiliangToday: 50, LiliangTotal: 50, LiliangClaimed: []int32{1}}}
	NormalizeLiliang(st)
	if st.LiliangToday != 0 {
		t.Fatalf("跨天今日赏金应清零，实得 %d", st.LiliangToday)
	}
	if len(st.LiliangClaimed) != 0 {
		t.Fatalf("跨天已领档位应清空，实得 %v", st.LiliangClaimed)
	}
	if st.LiliangTotal != 50 {
		t.Fatalf("累计应保留 50，实得 %d", st.LiliangTotal)
	}
}
