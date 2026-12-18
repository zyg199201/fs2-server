package fs2server

import "testing"

// shajie_protect_internal_test.go —— P2 保护单位（杀劫副本「殿下」）与数据驱动
// BOSS 编成的守卫测试。
//
// 规则口径（设计方案 §9 A6 + 用户 2026-12-05 拍板）：
//   - 玩家单体 / 全体 / 随机 / 排序目标不可选中保护单位；
//   - 只有按格子结算的范围技（area）能波及保护单位；
//   - 保护单位不出手、敌方 AI 不以其为目标；
//   - 胜利判定不把保护单位计入「敌方全灭」；保护单位死亡即判负。

// TestBuildShajieFightEnemiesFromData：编成与数值全部来自 shajie_flow_data.json，
// 难度切换只改 HP；无配置的副本/任务返回 ok=false（调用方回退通用模板）。
func TestBuildShajieFightEnemiesFromData(t *testing.T) {
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	// 无编成配置：不臆造。
	if _, ok := BuildShajieFightEnemies(flow, "不存在的副本", "sj_wmfcM005", "普通"); ok {
		t.Fatal("无配置副本应返回 ok=false")
	}
	if _, ok := BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM001", "普通"); ok {
		t.Fatal("无编成的任务节点应返回 ok=false")
	}
	// 难度缺 HP 配置：解析不出就不给编成（不猜数值）。
	if _, ok := BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM005", "不存在的难度"); ok {
		t.Fatal("难度缺 HP 配置应返回 ok=false")
	}

	for _, tc := range []struct {
		diff      string
		bossHP    int32
		dabaoHP   int32
		wantN     int
		wantDabao int
	}{
		{"普通", 99999, 12000, 2, 1},
		{"困难", 99999, 9000, 3, 2},
		{"神话", 99999, 12000, 3, 2},
	} {
		// 官方 2011-05 玩法口径：白眼娘是服输型主怪（清光所有宝后服输，不要求击杀），
		// 大宝死亡爆炸（扣全体玩家 10%）并分裂出 2 个小宝（40 即时添加战士入场）。
		// 普通 1 只大宝；困难 / 神话 2 只大宝（第二只用 difficulties 门槛）。
		enemies, ok := BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM005", tc.diff)
		if !ok || len(enemies) != tc.wantN {
			t.Fatalf("%s 白眼娘战编成=%v ok=%v want %d 个单位", tc.diff, enemies, ok, tc.wantN)
		}
		if enemies[0].Name != "白眼娘" || enemies[0].HP != tc.bossHP || enemies[0].MaxHP != tc.bossHP {
			t.Fatalf("%s 白眼娘=%+v want HP %d", tc.diff, enemies[0], tc.bossHP)
		}
		if !enemies[0].Surrender {
			t.Fatalf("%s 白眼娘应为服输型主怪（surrender）", tc.diff)
		}
		dabaoCount := 0
		var db *FightEnemy
		for _, e := range enemies[1:] {
			if e.Name != "大宝" {
				continue
			}
			dabaoCount++
			if db == nil {
				db = e
			}
		}
		if dabaoCount != tc.wantDabao {
			t.Fatalf("%s 大宝数=%d want %d", tc.diff, dabaoCount, tc.wantDabao)
		}
		if db.Name != "大宝" || db.HP != tc.dabaoHP || db.MaxHP != tc.dabaoHP {
			t.Fatalf("%s 大宝=%+v want HP %d", tc.diff, db, tc.dabaoHP)
		}
		if db.SplitBoomRatio != 0.1 || len(db.SplitInto) != 2 {
			t.Fatalf("%s 大宝爆炸/分裂配置错误: boom=%v split=%d", tc.diff, db.SplitBoomRatio, len(db.SplitInto))
		}
		for _, sp := range db.SplitInto {
			if sp.Name != "小宝" || sp.HP <= 0 {
				t.Fatalf("%s 分裂小宝配置错误: %+v", tc.diff, sp)
			}
		}
		// 单位 id 落在敌方编码段，站位不重复。
		orders := map[int32]bool{}
		for _, e := range enemies {
			if e.ID < fightEnemyBase {
				t.Fatalf("单位 id=%d 不在敌方编码段", e.ID)
			}
			if orders[e.Order] {
				t.Fatalf("站位 order=%d 重复", e.Order)
			}
			orders[e.Order] = true
		}
	}

	// 监斩官战：监斩官服输（不用打，最后逃跑）；刽子手 2 只（普通档 HP 6000）；两位殿下是保护单位（外形 32005）。
	enemies, ok := BuildShajieFightEnemies(flow, "午门法场", "sj_wmfcM008", "普通")
	if !ok || len(enemies) != 10 {
		t.Fatalf("监斩官战编成=%v ok=%v want 10 个单位", enemies, ok)
	}
	if !enemies[0].Surrender {
		t.Fatal("监斩官应为服输型主怪（surrender，官方口径：不用打，最后逃跑）")
	}
	executioners := 0
	for _, e := range enemies {
		if e.Name != "刽子手" {
			continue
		}
		executioners++
		if e.HP != 6000 {
			t.Fatalf("刽子手=%+v want HP 6000（普通）", e)
		}
	}
	if executioners != 2 {
		t.Fatalf("刽子手数=%d want 2", executioners)
	}
	protected := 0
	for _, e := range enemies {
		if e.Protected {
			protected++
			if e.Shape != 32005 {
				t.Fatalf("殿下外形=%d want 32005", e.Shape)
			}
		}
	}
	if protected != 2 {
		t.Fatalf("保护单位数=%d want 2", protected)
	}

	// 守卫战（M006 倒计时超时触发）：12 名守卫，Order 拉高（敏捷超高的速度代理）。
	guards, ok := BuildShajieFightEnemies(flow, "午门法场", "sj_wmfc_guard", "普通")
	if !ok || len(guards) != 12 {
		t.Fatalf("守卫战编成=%v ok=%v want 12 名守卫", guards, ok)
	}
	for _, g := range guards {
		if g.Name != "守卫" || g.HP != 2200 || g.Protected || g.Order < 7 {
			t.Fatalf("守卫配置错误: %+v", g)
		}
	}
}

// TestProtectedUnitTargeting：单体点选打不到保护单位（回落最近可击杀单位），
// 范围技按格子能波及。
func TestProtectedUnitTargeting(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)     // 敌方单位（可击杀）
	ctx.RegisterAt(900003, UnitProtected, 2, 18) // 保护单位（殿下）
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			900001: {"iSpeed": 10}, 900003: {"iSpeed": 20},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800}, 900001: {5000, 5000}, 900003: {5000, 5000},
		},
	})

	// 单体：点保护单位 → 不可选中，回落最近的可击杀敌方单位。
	single := &targetSpec{Side: "enemy", Selector: "single"}
	ids := resolveTargets(ctx, single, 100001, 2, 18)
	if len(ids) != 1 || ids[0] != 900001 {
		t.Fatalf("单体点保护单位应回落到可击杀单位 900001，实得 %v", ids)
	}
	// 全体：保护单位不进列表。
	all := &targetSpec{Side: "enemy", Selector: "all"}
	if ids := resolveTargets(ctx, all, 100001, 2, 13); len(ids) != 1 || ids[0] != 900001 {
		t.Fatalf("全体目标不应含保护单位，实得 %v", ids)
	}
	// 随机：保护单位不进候选池。
	rnd := &targetSpec{Side: "enemy", Selector: "random", Count: 2}
	if ids := resolveTargets(ctx, rnd, 100001, 2, 13); len(ids) != 1 || ids[0] != 900001 {
		t.Fatalf("随机目标不应含保护单位，实得 %v", ids)
	}
	// 范围：以保护单位所在格为中心，3×3 去中心 → 波及保护单位与相邻敌方单位。
	area := &targetSpec{Side: "enemy", Selector: "area"}
	ids = resolveTargets(ctx, area, 100001, 2, 18)
	if !hasI32(ids, 900003) {
		t.Fatalf("范围技应能波及保护单位，实得 %v", ids)
	}
	if !hasI32(ids, 900001) {
		t.Fatalf("范围技应同时命中相邻敌方单位，实得 %v", ids)
	}
}

// TestProtectedWinLose：保护单位不计入「敌方全灭」；保护单位死亡即判负。
func TestProtectedWinLose(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 900001, HP: 5000, MaxHP: 5000, Order: 13},
		{ID: 900003, HP: 5000, MaxHP: 5000, Order: 18, Protected: true},
	}}
	if got := fs.aliveEnemies(); got != 1 {
		t.Fatalf("aliveEnemies=%d want 1（保护单位不计入）", got)
	}
	if fs.protectedDead() {
		t.Fatal("保护单位满血时不应判死")
	}
	// 敌方全灭但保护单位存活：仍有一只可击杀目标未清 → 不算胜利。
	fs.Enemies[0].HP = 0
	if got := fs.aliveEnemies(); got != 0 {
		t.Fatalf("可击杀单位全灭后 aliveEnemies=%d want 0", got)
	}
	// 保护单位死亡：判负条件成立。
	fs.Enemies[1].HP = 0
	if !fs.protectedDead() {
		t.Fatal("保护单位 HP<=0 应触发判负条件")
	}
}
