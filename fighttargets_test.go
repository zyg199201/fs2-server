package fs2server

// fighttargets_test.go —— 目标解析器几何专测（M5 评审补测）：站位坐标、AOE
// 偏移表、area 三条铁律（中心必占名额/点空地取曼哈顿最近/(距离,order) 补足）、
// count_resource 资源展开（回魂咒）、random 随机口径（睥睨天下）。

import "testing"

// TestFightRowCol 站位坐标：每行 5 列，col=(order-1)%5、row=(order-1)/5。
func TestFightRowCol(t *testing.T) {
	cases := []struct {
		order int32
		r, c  int32
	}{
		{1, 0, 0},
		{5, 0, 4},
		{6, 1, 0},
		{8, 1, 2},
		{13, 2, 2},
	}
	for _, tc := range cases {
		r, c := fightRowCol(tc.order)
		if int32(r) != tc.r || int32(c) != tc.c {
			t.Fatalf("fightRowCol(%d) = (%d,%d)，应 (%d,%d)", tc.order, r, c, tc.r, tc.c)
		}
	}
}

// TestAoeOffsets 偏移表：around=3x3 去中心八格、cross=上下左右四格、
// rect=W×H 去中心、line 按轴分列。
func TestAoeOffsets(t *testing.T) {
	around := aoeOffsets(&targetSpec{Shape: "around", W: 3, H: 3})
	if len(around) != 8 {
		t.Fatalf("around 应 8 格（去中心），实得 %d", len(around))
	}
	if around[[2]int{0, 0}] {
		t.Fatal("around 不应含中心 (0,0)")
	}
	cross := aoeOffsets(&targetSpec{Shape: "cross"})
	if len(cross) != 4 || !cross[[2]int{1, 0}] || !cross[[2]int{-1, 0}] ||
		!cross[[2]int{0, 1}] || !cross[[2]int{0, -1}] {
		t.Fatalf("cross 应为上下左右四格，实得 %v", cross)
	}
	rect := aoeOffsets(&targetSpec{Shape: "rect", W: 3, H: 1})
	if len(rect) != 2 || !rect[[2]int{0, -1}] || !rect[[2]int{0, 1}] {
		t.Fatalf("rect 3x1 应为左右两格，实得 %v", rect)
	}
	lineRow := aoeOffsets(&targetSpec{Shape: "line", Axis: "row"})
	lineCol := aoeOffsets(&targetSpec{Shape: "line", Axis: "col"})
	if len(lineRow) != 2 || lineRow[[2]int{1, 0}] || lineRow[[2]int{-1, 0}] {
		t.Fatalf("line row 轴只取水平两格，实得 %v", lineRow)
	}
	if len(lineCol) != 2 || lineCol[[2]int{0, 1}] || lineCol[[2]int{0, -1}] {
		t.Fatalf("line col 轴只取竖直两格，实得 %v", lineCol)
	}
}

// TestResolveTargetsAreaPick area 三条铁律（基线 _aoe_pick）：
//   - 中心必占 1 名额；
//   - 点空地取曼哈顿最近合格单位当中心；
//   - 其余按 (距离, order) 升序补足到 count。
func TestResolveTargetsAreaPick(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	// 敌方 900001(order13 → (2,2))、900002(order8 → (1,2))
	// cross 中心 13：四格中 (1,2)=order8 命中 → [900001, 900002]
	ids := resolveTargets(ctx, &targetSpec{Side: "enemy", Selector: "area", Shape: "cross", Count: 5}, 100001, 2, 13)
	if len(ids) != 2 || ids[0] != 900001 || ids[1] != 900002 {
		t.Fatalf("cross 中心 13 应 [900001,900002]，实得 %v", ids)
	}
	// 点空地 order7=(1,1)：无敌方，取最近——900002((1,2)) 距 1 < 900001((2,2)) 距 2
	ids = resolveTargets(ctx, &targetSpec{Side: "enemy", Selector: "area", Shape: "around", W: 3, H: 3, Count: 2}, 100001, 2, 7)
	if len(ids) == 0 || ids[0] != 900002 {
		t.Fatalf("点空地 7 中心应取最近 900002，实得 %v", ids)
	}
}

// TestResolveTargetsCountResource count_resource（回魂咒 132100）：数量由
// 施法者灵魂数决定——max(min, 持有量)，cap 钳制；无资源时至少 min。
func TestResolveTargetsCountResource(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	// 三个敌方尸体（include_dead 选尸）
	src := ctx.src.(*stubUnitSource)
	for i, order := range []int32{11, 12, 13} {
		id := int32(900010 + i)
		ctx.RegisterAt(id, UnitEnemy, 2, order)
		src.hps[id] = [2]int32{0, 5000} // 尸体
	}
	spec := func() *targetSpec {
		return &targetSpec{Side: "enemy", Selector: "sort", By: "hp_percent", Order: "asc", IncludeDead: true,
			CountResourceSet: true, CountResource: "soul", CountResMin: 1, CountResMax: 10}
	}
	// soul=0 → 至少 1
	ids := resolveTargets(ctx, spec(), 100001, 2, 13)
	if len(ids) != 1 {
		t.Fatalf("无灵魂应至少复活 1 个，实得 %v", ids)
	}
	// soul=2 → 复活 2
	ctx.AddResource(100001, "soul", 2)
	ids = resolveTargets(ctx, spec(), 100001, 2, 13)
	if len(ids) != 2 {
		t.Fatalf("2 灵魂应复活 2 个，实得 %v", ids)
	}
	// soul=5 → cap 无钳时持有量 5 但只有 3 尸体 → 3
	ctx.AddResource(100001, "soul", 3)
	ids = resolveTargets(ctx, spec(), 100001, 2, 13)
	if len(ids) != 3 {
		t.Fatalf("5 灵魂只有 3 尸体应复活 3 个，实得 %v", ids)
	}
}

// TestResolveTargetsRandom 随机口径（睥睨天下 113030）：中心保留，其余随机
// 取 count-1——返回数恰 count 且含中心。
func TestResolveTargetsRandom(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	// 中心 order13=(2,2)，周围 5 个单位：8(1,2)/12(2,1)/14(2,3)/18(3,2)/7(1,1)
	for i, order := range []int32{8, 12, 14, 18, 7} {
		id := int32(900020 + i)
		ctx.RegisterAt(id, UnitEnemy, 2, order)
		src.hps[id] = [2]int32{5000, 5000}
	}
	spec := &targetSpec{Side: "enemy", Selector: "area", Shape: "around", W: 3, H: 3,
		Count: 4, Random: true}
	seen := map[int32]bool{}
	for i := 0; i < 20; i++ { // 多轮随机：中心恒在、数量恒 4
		ids := resolveTargets(ctx, spec, 100001, 2, 13)
		if len(ids) != 4 {
			t.Fatalf("random count=4 应恰 4 目标，实得 %v", ids)
		}
		if ids[0] != 900001 {
			t.Fatalf("中心 900001 必占名额，实得 %v", ids)
		}
		for _, id := range ids[1:] {
			if id == 900001 {
				t.Fatalf("中心不应重复: %v", ids)
			}
			seen[id] = true
		}
	}
	if len(seen) < 2 {
		t.Fatalf("20 轮随机只出现过 %d 个非中心目标——随机失效（恒定同批）", len(seen))
	}
}
