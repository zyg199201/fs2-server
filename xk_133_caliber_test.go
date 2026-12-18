package fs2server

// xk_133_caliber_test.go —— 2026-12-03 真机反馈口径的守卫（Lead 自测）：
//  1. 固定形状 AOE 点选已死亡/空白格时，按**点选坐标**释放并判定范围内活敌
//     （不得把中心挪到最近活单位）；
//  2. 蚩尤之力吸收上限走 52 状态属性行（客户端 desc_ex %s 填充）；
//  3. 施法者自身扣蓝不下发 5 数字行（只更新 15 法量），由 composer 过滤。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

// jl133CaliberCtx 十字测试阵地：玩家 100001(order3)；敌 900001 在 order13 且**已死亡**；
// 活敌在十字四向 order 8/12/14/18（fanwei1 = 上下左右 4 格 + 中心）。
func jl133CaliberCtx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{},
		hps:   map[int32][2]int32{},
	}
	ctx.RegisterAt(jl133LeadPlayer, UnitHero, 1, 3)
	src.hps[jl133LeadPlayer] = [2]int32{12800, 12800}
	src.attrs[jl133LeadPlayer] = map[string]uint64{"iQiangfeng": 982}
	enemies := map[int32][3]int32{ // id -> {order, hp, max}
		900001: {13, 0, 5000}, // 中心格：已死
		900002: {8, 5000, 5000},
		900003: {12, 5000, 5000},
		900004: {14, 5000, 5000},
		900005: {18, 5000, 5000},
	}
	for id, p := range enemies {
		ctx.RegisterAt(id, UnitEnemy, 2, p[0])
		src.hps[id] = [2]int32{p[1], p[2]}
		src.attrs[id] = map[string]uint64{"iSpeed": 100}
	}
	ctx.SetSource(src)
	return ctx, src
}

// TestJL133AreaCenterOnSelectedDeadCell 点选已死亡单位所在格时，十字 AOE 必须按
// 该格坐标命中四向活敌（用户口径 2026-12-03；旧实现 nearestEligible 挪中心 → 错位）。
func TestJL133AreaCenterOnSelectedDeadCell(t *testing.T) {
	ctx, _ := jl133CaliberCtx()
	spec := &targetSpec{Side: "enemy", Selector: "area", Fanwei: "fanwei1"}
	ids := resolveTargets(ctx, spec, jl133LeadPlayer, 2, 13) // 点选 order13（中心已死）
	want := map[int32]bool{900002: true, 900003: true, 900004: true, 900005: true}
	got := map[int32]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 4 {
		t.Fatalf("点选死亡格应命中十字四向 4 个活敌，实得 %v", ids)
	}
	for id := range want {
		if !got[id] {
			t.Errorf("十字 AOE 应命中 %d，实得 %v", id, ids)
		}
	}
	if got[900001] {
		t.Error("已死亡的中心单位不应进命中集合")
	}
}

// TestJL133AreaCenterOnEmptyCell 点选空白格（无任何单位）时同样按坐标命中范围活敌。
func TestJL133AreaCenterOnEmptyCell(t *testing.T) {
	ctx, _ := jl133CaliberCtx()
	// 点选 order 24（第 5 行第 4 列，空位）：十字四向 = order 19/23/25。
	for i, order := range []int32{19, 23, 25} {
		id := int32(910001 + i)
		ctx.RegisterAt(id, UnitEnemy, 2, order)
		src := ctx.src.(*stubUnitSource)
		src.hps[id] = [2]int32{5000, 5000}
		src.attrs[id] = map[string]uint64{"iSpeed": 100}
	}
	spec := &targetSpec{Side: "enemy", Selector: "area", Fanwei: "fanwei1"}
	ids := resolveTargets(ctx, spec, jl133LeadPlayer, 2, 24)
	want := map[int32]bool{910001: true, 910002: true, 910003: true}
	got := map[int32]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if len(ids) != 3 {
		t.Fatalf("点选空白格应命中十字范围内 3 个活敌，实得 %v", ids)
	}
	for id := range want {
		if !got[id] {
			t.Errorf("空白格十字 AOE 应命中 %d，实得 %v", id, ids)
		}
	}
}

// TestJL133ChiYouShieldAbsorbParam52 蚩尤之力：52 状态属性行带吸收上限
// （客户端 desc_ex「星图效果：免伤上限增加%s」；只发 50 时 %s 为空）。
func TestJL133ChiYouShieldAbsorbParam52(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	defs := data.EffectDefsOf("1331002")
	if len(defs) == 0 {
		t.Fatal("1331002 缺 effect_defs")
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, data.ByID["1331002"].Formulas)
	if err != nil {
		t.Fatalf("公式解析: %v", err)
	}
	ctx, _ := jl133LeadCtx()
	env := &EffectEnv{
		Caster: jl133LeadPlayer, SkillID: "1331002",
		Scope:    map[string]uint64{"iQiangfeng": 982},
		CmdForce: 1, CmdOrder: 3,
	}
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, resolved, env); err != nil {
		t.Fatalf("蚩尤之力效果流失败: %v", err)
	}
	want, err := evalSkillExpr("(#k(iQiangfeng)+982)*3.33", env.Scope)
	if err != nil {
		t.Fatalf("期望值求值失败: %v", err)
	}
	var found bool
	for _, a := range g.Addons {
		if a.Key != "chiyouzhili" || len(a.Params) == 0 {
			continue
		}
		found = true
		if uint64(a.Params[0]) != want {
			t.Errorf("52 吸收上限=%d，期望公式值 %d", a.Params[0], want)
		}
	}
	if !found {
		t.Fatalf("蚩尤之力应发 52 状态属性行带吸收上限，实得 Addons=%+v", g.Addons)
	}
}

// TestJL133HuChiTransferToCaster 护持转移回血必须给**施加者**，而不是受击时的
// 攻击者（真机 2026-12-03 实证 `4,900002,262` 把血回给了攻击的怪）。
func TestJL133HuChiTransferToCaster(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	resolved, err := skillpkg.ResolveEffectFormulas(data.EffectDefsOf("1330702"), data.ByID["1330702"].Formulas)
	if err != nil {
		t.Fatalf("护持公式解析: %v", err)
	}
	ctx := NewTurnCtx()
	player, pet, enemy := int32(100001), int32(10000501), int32(900001)
	ctx.RegisterAt(player, UnitHero, 1, 3)
	ctx.RegisterAt(pet, UnitSummon, 1, 4)
	ctx.RegisterAt(enemy, UnitEnemy, 2, 13)
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{
			player: {"iAttack": 307}, pet: {"iAttack": 100}, enemy: {"iSpeed": 100},
		},
		hps: map[int32][2]int32{
			// 玩家非满血：护持转移回血才有有效落血（满血不产治疗行）。
			player: {5000, 12800}, pet: {5000, 5000}, enemy: {5000, 5000},
		},
	}
	ctx.SetSource(src)
	// ① 玩家对灵兽施加护持（点选 order4 = 灵兽）。生产路径由 resolveSkill 传入
	// 顶层 target（ally/single）；测试同步补齐，否则效果自带 target 缺省按 enemy
	// 解析会命中不了己方灵兽（单体目标阵营校验，2026-12-16）。
	applyEnv := &EffectEnv{Caster: player, SkillID: "1330702",
		Scope: map[string]uint64{}, CmdForce: 1, CmdOrder: 4,
		GroupSpec: scopeTargetSpec(data.ByID["1330702"])}
	if err := runEffectDefs(ctx, &ActionGroup{}, resolved, applyEnv); err != nil {
		t.Fatalf("护持施放失败: %v", err)
	}
	if ctx.FindState(pet, "护持") == nil {
		t.Fatal("护持状态应挂在灵兽身上")
	}
	// ② 敌人攻击灵兽：伤害减半，减少的一半回给玩家（施加者）。
	e := &engine{ctx: ctx, g: &ActionGroup{},
		env: &EffectEnv{Caster: enemy, SkillID: "1000000"}}
	if left := e.emitDamage(pet, 100, true); left != 50 {
		t.Fatalf("护持应减免一半：100 → 50，实得 %d", left)
	}
	var heals []EffectRow
	for _, r := range e.g.Rows {
		if r.Kind == "hp" && r.Value > 0 {
			heals = append(heals, r)
		}
	}
	if len(heals) != 1 {
		t.Fatalf("应恰有 1 条转移回血行，实得 %+v", e.g.Rows)
	}
	if heals[0].Target != player || heals[0].Value != 50 {
		t.Fatalf("转移回血应给施加者 %d +50，实得 target=%d value=%d（不得回给攻击者 %d）",
			player, heals[0].Target, heals[0].Value, enemy)
	}
	if heals[0].Target == enemy {
		t.Fatal("回归：转移回血发给了攻击者（真机 12-03 bug）")
	}
}

func TestJL133NoManaFloatComposer(t *testing.T) {
	plan := &CastPlan{
		CasterID: jl133LeadPlayer, SkillID: "1330301",
		Force: 1, Order: 3,
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: jl133LeadPlayer, Value: -1288, Kind: "mp"}, // 施法扣蓝（应过滤）
				{Target: 900001, Value: -500, Kind: "hp", Hit: true},
				{Target: 900001, Value: 100, Kind: "mp"}, // 对敌吸蓝（保留 5）
			},
			Percents: []PercentRow{{Target: jl133LeadPlayer, Prop: "iMpPercent", Value: 69}},
		}},
	}
	msg := planToMsg(t, plan)
	var sawEnemyMP bool
	for _, c := range DecodeMsgs(msg) {
		d, ok := parseDamageRow(c)
		if !ok || d.Cmd != 5 {
			continue
		}
		if d.Target == jl133LeadPlayer && d.Value < 0 {
			t.Fatalf("施法者自身扣蓝不应下发 5 行，实得 %+v", d)
		}
		if d.Target == 900001 {
			sawEnemyMP = true
		}
	}
	if !sawEnemyMP {
		t.Fatal("对敌方吸蓝的 5 行应保留")
	}
}
