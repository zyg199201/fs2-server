package fs2server

// fighttargets_test.go —— 目标解析器几何专测（M5 评审补测）：站位坐标、AOE
// 偏移表、area 三条铁律（中心必占名额/点空地取曼哈顿最近/(距离,order) 补足）、
// count_resource 资源展开（回魂咒）、random 随机口径（睥睨天下）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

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

// TestFanweiOffsets 表完整性：scope 兜底数据与客户端 range_type.lua.dec 逐值
// 对齐（真机修复回归：15/16 门派 legacy 技无审核 target，全靠这张表）。
func TestFanweiOffsets(t *testing.T) {
	// fanwei1 = 十字四格（火海无涯：中心+上下左右共 5 目标）
	f1 := fanweiOffsets["fanwei1"]
	if len(f1) != 4 {
		t.Fatalf("fanwei1 应 4 格偏移（十字），实得 %d", len(f1))
	}
	// fanwei10 = 对角四格（万里长焚）
	f10 := fanweiOffsets["fanwei10"]
	if len(f10) != 4 || !containsOffset(f10, [2]int{-1, -1}) || !containsOffset(f10, [2]int{1, 1}) {
		t.Fatalf("fanwei10 应为对角四格，实得 %v", f10)
	}
	// fanwei7 = 2×2 去中心三格（徐缓无常）
	f7 := fanweiOffsets["fanwei7"]
	if len(f7) != 3 || !containsOffset(f7, [2]int{-1, 1}) {
		t.Fatalf("fanwei7 应为 2x2 去中心三格，实得 %v", f7)
	}
	// teshu1 = 同列 1..5（一线斩，fight_select_mgr 硬编码）
	fT := fanweiOffsets["teshu1"]
	if len(fT) != 5 || !containsOffset(fT, [2]int{5, 0}) {
		t.Fatalf("teshu1 应为同列五格，实得 %v", fT)
	}
}

func containsOffset(offs [][2]int, want [2]int) bool {
	for _, o := range offs {
		if o == want {
			return true
		}
	}
	return false
}

// TestScopeTargetSpec scope 兜底声明（真机修复回归：火海无涯这类「对敌方
// 范围目标」技 desc 正则抓不到、审核 target 缺失，旧行为回退单体只打 1 个）。
func TestScopeTargetSpec(t *testing.T) {
	// 火海无涯 1510103：scope=fanwei1 → enemy/area/count5
	spec := scopeTargetSpec(&skillpkg.SkillData{Scope: "fanwei1", Desc: "对敌方范围目标造成伤害"})
	if spec == nil || spec.Selector != "area" || spec.Side != "enemy" ||
		spec.Count != 5 || spec.Fanwei != "fanwei1" {
		t.Fatalf("1510103 应得 enemy/area/count5/fanwei1，实得 %+v", spec)
	}
	// 金仙阵 1531302：desc「为己方范围目标」→ ally
	spec = scopeTargetSpec(&skillpkg.SkillData{Scope: "fanwei1", Desc: "为己方范围目标增加防御"})
	if spec == nil || spec.Side != "ally" || spec.Count != 5 {
		t.Fatalf("1531302 应得 ally/area/count5，实得 %+v", spec)
	}
	// 审核 target 优先于 scope 兜底（1110103 有 audited single 声明）
	audited := map[string]any{"side": "enemy", "selector": "single"}
	spec = scopeTargetSpec(&skillpkg.SkillData{Scope: "fanwei2", Desc: "对敌方范围目标", Target: audited})
	if spec == nil || spec.Selector != "single" {
		t.Fatalf("有审核 target 时应优先审核声明，实得 %+v", spec)
	}
	// scope 不认识（TARGET_SIDE_ENEMY/0）→ nil，维持点选单体旧口径
	if spec := scopeTargetSpec(&skillpkg.SkillData{Scope: "TARGET_SIDE_ENEMY", Desc: "x"}); spec != nil {
		t.Fatalf("非 fanwei scope 应返回 nil，实得 %+v", spec)
	}
	if spec := scopeTargetSpec(&skillpkg.SkillData{Scope: "0", Desc: "x"}); spec != nil {
		t.Fatalf("scope=0 应返回 nil，实得 %+v", spec)
	}
}

// TestParseTargetSpecEnemySortIncludeSelected 块 A 归一化（全门派硬规则）：
// 敌方 sort + count>0 一律强制 IncludeSelected；己方 sort（星落治疗排序）、
// area/all/single、无 count 的 sort（回魂咒）、选尸 sort 都不归一化。
func TestParseTargetSpecEnemySortIncludeSelected(t *testing.T) {
	spec := parseTargetSpec(map[string]any{
		"side": "enemy", "selector": "sort", "by": "speed", "order": "desc", "count": float64(4),
	})
	if spec == nil || !spec.IncludeSelected {
		t.Fatalf("敌方 sort(count=4) 应强制 IncludeSelected，实得 %+v", spec)
	}
	// side 缺省等价 enemy（resolveTargets 内缺省口径），同样归一化
	if spec := parseTargetSpec(map[string]any{
		"selector": "sort", "by": "hp_percent", "order": "asc", "count": float64(3),
	}); spec == nil || !spec.IncludeSelected {
		t.Fatalf("缺省 side 的 sort(count=3) 应强制 IncludeSelected，实得 %+v", spec)
	}
	for _, m := range []map[string]any{
		// 己方 sort：星落 heal 只按血量排序，点选目标不占席
		{"side": "ally", "selector": "sort", "by": "hp_percent", "order": "asc", "count": float64(1)},
		// area 已以点选为中心（不归一化）
		{"side": "enemy", "selector": "area", "shape": "around", "count": float64(9)},
		// all 全选（不归一化）
		{"side": "enemy", "selector": "all"},
		// single 点选单体
		{"side": "enemy", "selector": "single"},
		// 无 count 的 sort：回魂咒 132100 由资源决定数量，不截断
		{"side": "enemy", "selector": "sort", "by": "hp_percent", "order": "asc"},
		// 选尸 sort：点选目标可能已死，不能占席
		{"side": "enemy", "selector": "sort", "by": "hp_percent", "order": "asc",
			"count": float64(3), "include_dead": true},
	} {
		if s := parseTargetSpec(m); s == nil || s.IncludeSelected {
			t.Fatalf("声明 %v 不应归一化 IncludeSelected，实得 %+v", m, s)
		}
	}
}

// TestAoEFirstTargetSelectedUnit 块 A 单测（与 test-guard 的验收测试
// TestAoEFirstTargetSelected 同口径；本函数额外覆盖 count=1 与"误点己方"
// 安全边界，两者不重名以免整包 redeclared 编译失败）。5 敌、点选最慢目标：
// 结果首位=点选目标、数量=count=4、其余按 by/order 补 3 个。
func TestAoEFirstTargetSelectedUnit(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	// 敌方 5 个：点选 900001(order13) 速度最低，其余按 50/40/30/20 递减。
	speeds := []struct {
		id    int32
		order int32
		speed uint64
	}{
		{900001, 13, 10}, // 点选目标（最慢，纯排序会掉出前 4）
		{900002, 18, 50},
		{900003, 14, 40},
		{900004, 12, 30},
		{900005, 7, 20},
	}
	attrs := map[int32]map[string]uint64{}
	hps := map[int32][2]int32{100001: {12800, 12800}}
	for _, e := range speeds {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		attrs[e.id] = map[string]uint64{"iSpeed": e.speed}
		hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
	}
	ctx.SetSource(&stubUnitSource{attrs: attrs, hps: hps})

	spec := parseTargetSpec(map[string]any{
		"side": "enemy", "selector": "sort", "by": "speed", "order": "desc", "count": float64(4),
	})
	ids := resolveTargets(ctx, spec, 100001, 2, 13)
	if len(ids) != 4 {
		t.Fatalf("sort count=4 应返回 4 个目标，实得 %v", ids)
	}
	if ids[0] != 900001 {
		t.Fatalf("点选目标必须首位（块 A 硬规则），实得 %v", ids)
	}
	// 点选占 1 席，其余按速度降序补 3 个：900002(50)/900003(40)/900004(30)
	want := []int32{900001, 900002, 900003, 900004}
	for i, id := range want {
		if ids[i] != id {
			t.Fatalf("sort 目标序 %v 不符，期望 %v（点选占 1 席 + 其余按 by/order 补 count-1）", ids, want)
		}
	}
	// 点选目标速度最低 → 纯排序会把它挤出，归一化后 900005 被挤出。
	for _, id := range ids {
		if id == 900005 {
			t.Fatalf("900005 应被点选目标挤出 count 名单，实得 %v", ids)
		}
	}
	// count=1：只返回点选目标（必中）
	single := &targetSpec{Side: "enemy", Selector: "sort", By: "speed", Order: "desc", Count: 1, IncludeSelected: true}
	if ids := resolveTargets(ctx, single, 100001, 2, 13); len(ids) != 1 || ids[0] != 900001 {
		t.Fatalf("count=1 应只返回点选目标 900001，实得 %v", ids)
	}
	// 误点己方单位（force=1/order=8 是玩家自己）：不能把己方塞进敌方目标列表，
	// 退回纯排序口径（旧行为的安全边界）。
	ids = resolveTargets(ctx, spec, 100001, 1, 8)
	if len(ids) != 4 {
		t.Fatalf("误点己方时应返回排序前 4 敌，实得 %v", ids)
	}
	for _, id := range ids {
		if id == 100001 {
			t.Fatalf("己方单位不得进入敌方目标列表，实得 %v", ids)
		}
	}
	if ids[0] != 900002 {
		t.Fatalf("无合法点选目标时应按速度降序，首目标 900002，实得 %v", ids)
	}
}

// TestStarHealSingleLowestTarget 星落 heal（块 C，数据 count:1）：sort +
// by=hp_percent asc + count=1 只返回血量百分比最低的 1 个己方单位，点选目标
// 不占席（己方 sort 不归一化）。
func TestStarHealSingleLowestTarget(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(100002, UnitSummon, 1, 7)
	ctx.RegisterAt(100003, UnitSummon, 1, 6)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iAttack": testIAttack},
			100002: {"iAttack": 100},
			100003: {"iAttack": 100},
		},
		hps: map[int32][2]int32{
			100001: {6400, 12800}, // 50%
			100002: {100, 100},    // 满血陪跑（法宝/灵兽）
			100003: {640, 6400},   // 10% → 最低
		},
	})
	spec := parseTargetSpec(map[string]any{
		"side": "ally", "selector": "sort", "by": "hp_percent", "order": "asc", "count": float64(1),
	})
	// 点选位故意指向满血单位（100002）：己方 sort 不归一化，结果仍按血量最低
	ids := resolveTargets(ctx, spec, 100001, 1, 7)
	if len(ids) != 1 {
		t.Fatalf("星落 heal count=1 应只返回 1 个目标，实得 %v", ids)
	}
	if ids[0] != 100003 {
		t.Fatalf("星落 heal 目标应为血量百分比最低的 100003，实得 %v", ids)
	}
}
