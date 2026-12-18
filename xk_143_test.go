package fs2server

// xk_143_test.go —— 雷翼系 143 守卫测试（task-9）。
//
// 依据：
//   - 设计：docs/superpowers/specs/2026-12-02-xikunlun-combat-fidelity-design.md
//   - 现状取证：tmp/xk_team/03_range_142_143.md（143 系逐组实现状态与偏差）
//   - 141 写法参考：fs2_server/xk_fidelity_test.go、fs2_server/charge_internal_test.go
//
// 七项守卫与任务对应：
//  1. Test143FormulaIndexInBounds  —— 143 系全部 by_group defs 公式索引越界扫描（143070 P0 不回归）；
//  2. Test143090LevelFormula       —— 143090 各级公式 = 百步穿杨 2/3/4/5 级常数（340/982/2182/3273）；
//  3. Test143LineAndCrossShape     —— 143020 line(row) / 143030 cross 形状解析 + 点选目标首选；
//  4. Test143FireArrowExplode      —— 143040 伏火：主伤害不被放大、周围受 explode_formula、火箭消耗；
//  5. Test143CrossbowExtraHits     —— 143050 聚劲给连弩、143060 连弩额外攻击 2-4 次（未接线则 Skip 标注待实现）；
//  6. Test143HoushiCharge          —— 143080 后羿射日 xuli=1 蓄力姿势/回合末释放；
//  7. Test143DotStackRefresh       —— 143060 毒箭叠层封顶 5 层 + 每次施放刷新回合数。
//
// 数据/机制断言尽量走真实引擎路径（skillHandler.Resolve / resolveTargets / compose），
// 测试只读数据、不改产品代码。

import (
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
	"time"
)

// ---------- 1. Test143FormulaIndexInBounds ----------

// Test143FormulaIndexInBounds 守卫 143 系公式索引越界（03 报告 P0：143070 落星
// 的 dot.formula=1 曾越界导致 4 个等级全部施放失败；Lead 已补各级第 2 条公式）。
// 按 resolveSkill 真实路径（by_id 的 per-level formulas 优先，空则回退组级）扫描。
func Test143FormulaIndexInBounds(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	groups, checked := 0, 0
	for gid, grp := range data.ByGroup {
		if len(gid) < 3 || gid[:3] != "143" || grp == nil {
			continue
		}
		groups++
		if len(grp.EffectDefs) == 0 {
			t.Errorf("143 组 %s（%s）缺 effect_defs", gid, grp.Name)
			continue
		}
		var refs []xkFormulaRef
		xkCollectFormulaRefs(grp.EffectDefs, &refs)
		if len(refs) == 0 {
			continue
		}
		for sid, info := range data.ByID {
			if info == nil || len(sid) < 6 || sid[:6] != gid {
				continue
			}
			checked++
			formulas := info.Formulas
			if len(formulas) == 0 {
				formulas = grp.Formulas
			}
			for _, r := range refs {
				if r.idx < 0 || r.idx >= len(formulas) {
					t.Errorf("143 技能 %s（组 %s）%q 公式索引 %d 越界：per-level 公式共 %d 条",
						sid, gid, r.key, r.idx, len(formulas))
				}
			}
		}
	}
	if groups < 9 {
		t.Fatalf("143 系应有 9 组（143010~143090），实得 %d 组", groups)
	}
	if checked == 0 {
		t.Fatalf("143 系扫描覆盖为空（组=%d 技能=%d）", groups, checked)
	}
	// 143070 落星专项：dot.formula=1 必须有第 2 条 per-level 公式承载（P0 回退守卫）。
	for _, sid := range []string{"1430701", "1430702", "1430703", "1430704"} {
		info := data.ByID[sid]
		n := 0
		if info != nil {
			n = len(info.Formulas)
		}
		if n < 2 {
			t.Errorf("143070 落星 %s 需要 damage+dot 两条 per-level 公式（dot.formula=1），实得 %d 条", sid, n)
		}
	}
	// 143090 凝血箭专项：damage+dot 两条公式（见 Test143090LevelFormula 的数值断言）。
	for _, sid := range []string{"1430901", "1430902", "1430903", "1430904"} {
		info := data.ByID[sid]
		n := 0
		if info != nil {
			n = len(info.Formulas)
		}
		if n < 2 {
			t.Errorf("143090 凝血箭 %s 需要 damage+dot 两条 per-level 公式，实得 %d 条", sid, n)
		}
	}
}

// ---------- 2. Test143090LevelFormula ----------

// Test143090LevelFormula 守卫 143090 凝血箭的等级公式（03 报告 P1）：
// desc 各级「施放 N+1 级百步穿杨」（基线 _bl=min(5, 等级+1)），故
// 1430901~04 的 damage 公式常数应分别 = 百步穿杨 2/3/4/5 级常数
// 340/982/2182/3273（百步穿杨 1430101~05 对应 111/340/982/2182/3273）。
func Test143090LevelFormula(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	// 等级尾位 → 百步穿杨 (等级+1) 级常数（1430901→340 … 1430904→3273）
	want := map[string]string{
		"1430901": "#k(iAttack)+340",
		"1430902": "#k(iAttack)+982",
		"1430903": "#k(iAttack)+2182",
		"1430904": "#k(iAttack)+3273",
	}
	for sid, damageFormula := range want {
		info := data.ByID[sid]
		if info == nil {
			t.Errorf("skills_data.json 缺 %s", sid)
			continue
		}
		if len(info.Formulas) < 2 {
			t.Errorf("%s 应至少有 damage+dot 两条公式，实得 %d 条", sid, len(info.Formulas))
			continue
		}
		if got := info.Formulas[0]; got != damageFormula {
			t.Errorf("%s 主力伤害公式应为 %q（desc：施放 N+1 级百步穿杨），实得 %q", sid, damageFormula, got)
		}
		// dot 段 = 同一常数 /3（百步穿杨 dot 段口径）。
		if wantDot := "(" + damageFormula + ")/3"; info.Formulas[1] != wantDot {
			t.Errorf("%s 毒箭持续伤害公式应为 %q，实得 %q", sid, wantDot, info.Formulas[1])
		}
	}
}

// ---------- 3. Test143LineAndCrossShape ----------

// Test143LineAndCrossShape 守卫 143 群体箭的形状解析（desc / 客户端权威表）：
//   - 143020 折桂令 desc「对单排单位造成…」→ **客户端整排 5 格**（fanwei4 =
//     点选中心 + 同排左右各 2 格）；旧的 line/axis=row 只打 3 格是缺陷，Lead 已改数据；
//   - 143030 箭雨 desc「对十字范围造成…」→ area + cross 打上下左右；
//   - 两者都以玩家点选目标为首选（结果首位）。
func Test143LineAndCrossShape(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	lineSpec := parseTargetSpec(mapOf(data.ByGroup["143020"].Target))
	if lineSpec == nil || lineSpec.Side != "enemy" || lineSpec.Selector != "area" ||
		lineSpec.Fanwei != "fanwei4" {
		t.Fatalf("143020 折桂令 target 应为 enemy/area/fanwei4（客户端整排 5 格），实得 %+v", lineSpec)
	}
	crossSpec := parseTargetSpec(mapOf(data.ByGroup["143030"].Target))
	if crossSpec == nil || crossSpec.Side != "enemy" || crossSpec.Selector != "area" ||
		crossSpec.Shape != "cross" {
		t.Fatalf("143030 箭雨 target 应为 enemy/area/cross，实得 %+v", crossSpec)
	}

	// 站位：中心 order13=(2,2)；同排五格 11=(2,0)/12=(2,1)/14=(2,3)/15=(2,4)；
	// 上下 8=(1,2)/18=(3,2)；对角 7=(1,1)/9=(1,3)（两种形状均不应波及）。
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{},
		hps:   map[int32][2]int32{100001: {12800, 12800}},
	}
	for _, e := range []struct {
		id    int32
		order int32
	}{
		{900001, 13}, // 点选中心 (2,2)
		{900011, 11}, // 同排左 2
		{900012, 12}, // 同排左 1
		{900014, 14}, // 同排右 1
		{900015, 15}, // 同排右 2
		{900008, 8},  // 上
		{900018, 18}, // 下
		{900007, 7},  // 对角
		{900009, 9},  // 对角
	} {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		src.hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
	}
	ctx.SetSource(src)

	// fanwei4：中心 + 左右各 2 格 = 5 个；按 (距离, order)：距离 1 的 12/14 先，
	// 再距离 2 的 11/15 → [900001, 900012, 900014, 900011, 900015]
	ids := resolveTargets(ctx, lineSpec, 100001, 2, 13)
	wantLine := []int32{900001, 900012, 900014, 900011, 900015}
	if len(ids) != len(wantLine) {
		t.Fatalf("折桂令 fanwei4 应整排 5 格 %v（点选中心首位），实得 %v", wantLine, ids)
	}
	for i := range wantLine {
		if ids[i] != wantLine[i] {
			t.Fatalf("折桂令 fanwei4 应 %v（点选中心首位），实得 %v", wantLine, ids)
		}
	}
	// cross：中心 + 上下左右四个，距离均 1 → 按 order 升序 [900001,900008,900012,900014,900018]
	ids = resolveTargets(ctx, crossSpec, 100001, 2, 13)
	wantCross := []int32{900001, 900008, 900012, 900014, 900018}
	if len(ids) != len(wantCross) {
		t.Fatalf("箭雨 cross 应 %v，实得 %v", wantCross, ids)
	}
	for i := range wantCross {
		if ids[i] != wantCross[i] {
			t.Fatalf("箭雨 cross 应 %v（点选中心首位），实得 %v", wantCross, ids)
		}
	}
	// 对角目标不得被两种形状波及
	for _, id := range ids {
		if id == 900007 || id == 900009 {
			t.Fatalf("对角目标 %d 不应被十字范围命中，实得 %v", id, ids)
		}
	}
}

// Test143ZheGuiLingRuntimeSpecMatchesGroup 守卫折桂令运行时目标声明不漂移：
// 战斗 resolveSkill 传入的是 ByID 条目（不是 ByGroup），只改组级会导致
// 运行时仍用旧 line/axis=row（只打中心±1格）——真机录像 18:47:20 回合4
// 点 2,15 空位时，2,13 的残敌不在 ±1 格内，被 skillWouldWipeOut 判成
// 「打空」静默失败；点 2,14 时也会漏掉同排更远的 2,13。
func Test143ZheGuiLingRuntimeSpecMatchesGroup(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	for _, sid := range []string{"1430201", "1430202", "1430203", "1430204", "1430205"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("skills_data.json 缺 %s", sid)
		}
		// 运行时入口就是 scopeTargetSpec(ByID[id])，必须是整排 fanwei4。
		spec := scopeTargetSpec(info)
		if spec == nil || spec.Side != "enemy" || spec.Selector != "area" || spec.Fanwei != "fanwei4" {
			t.Fatalf("%s 运行时 scopeTargetSpec 应为 enemy/area/fanwei4（整排 5 格），实得 %+v", sid, spec)
		}
		groupSpec := scopeTargetSpec(data.ByGroup[sid[:6]])
		if groupSpec == nil || groupSpec.Fanwei != spec.Fanwei || groupSpec.Shape != spec.Shape {
			t.Fatalf("%s ByID 与组级 target 漂移：id=%+v group=%+v", sid, spec, groupSpec)
		}
	}

	// 复现 18:47:20 回合4：敌方只剩 2,13 的 299995，玩家点 2,15 空位（2,14/2,15 已阵亡离场）。
	// 整排范围必须命中 2,13（距中心 2 格），不能判打空。
	ctx := NewTurnCtx()
	ctx.RegisterAt(100008, UnitHero, 1, 8)
	ctx.RegisterAt(299995, UnitEnemy, 2, 13)
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{100008: {"iSpeed": 100}, 299995: {"iSpeed": 100}},
		hps:   map[int32][2]int32{100008: {15000, 15000}, 299995: {82000, 110000}},
	}
	ctx.SetSource(src)
	spec := scopeTargetSpec(data.ByID["1430204"])
	ids := resolveTargets(ctx, spec, 100008, 2, 15)
	if len(ids) != 1 || ids[0] != 299995 {
		t.Fatalf("点 2,15 空位时折桂令应命中同排 2,13 的残敌，实得 %v", ids)
	}

	// 同排两个残敌（2,13、2,14）时，也都要命中，按 (距离, order) 排序。
	ctx.RegisterAt(299980, UnitEnemy, 2, 14)
	src.hps[299980] = [2]int32{5000, 34496}
	ids = resolveTargets(ctx, spec, 100008, 2, 15)
	if len(ids) != 2 || ids[0] != 299980 || ids[1] != 299995 {
		t.Fatalf("点 2,15 空位时应命中整排残敌 [299980,299995]，实得 %v", ids)
	}
}

// ---------- 4. Test143FireArrowExplode ----------

// Test143FireArrowExplode 守卫 143040 伏火引爆（desc / 客户端权威表）：
//   - 主伤害 = 基础公式 #f[#k(iAttack)+N]（desc 无倍率；数据已删 multiply）；
//   - 目标带火箭时引爆：中心本体（explode.include_center=true，desc「使目标
//     以及周围单位受到火伤害」）与周围单位各受 explode_formula 火伤害；
//     explode_formula 是 per-level **数字索引 1**（resolveFormulaNode 的 bonus
//     递归解析），1430403 → (#k(iAttack)+982)*0.6，不是组级满级 2148；
//   - 火箭状态被消耗（51 清除 + 状态表移除）。
func Test143FireArrowExplode(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["143040"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.143040（伏火）")
	}
	var dmgDef *skillpkg.EffectDef
	for i := range grp.EffectDefs {
		if grp.EffectDefs[i].Type == "damage" {
			dmgDef = &grp.EffectDefs[i]
			break
		}
	}
	if dmgDef == nil {
		t.Fatal("143040 缺 damage 效果声明")
	}
	bonus := mapOf(dmgDef.Params["bonus"])
	if bonus == nil {
		t.Fatal("143040 damage 缺 bonus（火箭引爆声明）")
	}
	when := mapOf(bonus["when"])
	if when == nil || when["target_has_state"] != "火箭" {
		t.Errorf("143040 bonus.when.target_has_state 应为「火箭」，实得 %v", when)
	}
	if bonus["consume_state"] != "火箭" {
		t.Errorf("143040 bonus.consume_state 应为「火箭」，实得 %v", bonus["consume_state"])
	}
	ex := mapOf(bonus["explode"])
	if ex == nil {
		t.Errorf("143040 bonus.explode 应声明为对象（含 include_center），实得 %v", bonus["explode"])
	} else if !effBool(ex, "include_center") {
		t.Errorf("143040 bonus.explode.include_center 应为 true（desc：目标以及周围单位都受火伤害），实得 %v", ex)
	}
	if bonus["explode_element"] != "火" {
		t.Errorf("143040 bonus.explode_element 应为「火」（desc：火伤害），实得 %v", bonus["explode_element"])
	}
	// 原始 JSON 形态：explode_formula 是 per-level 数字索引（施放期由
	// resolveFormulaNode 的 bonus 递归解析），不是已展开的公式字符串。
	if idx, ok := bonus["explode_formula"].(float64); !ok || int(idx) != 1 {
		t.Errorf("143040 bonus.explode_formula 应为 per-level 公式索引 1，实得 %v", bonus["explode_formula"])
	}
	// desc 主伤害只有 #f[#k(iAttack)+N]，无任何倍率。
	if mult, ok := effFloat(bonus, "multiply"); ok && mult != 1 {
		t.Errorf("伏火主伤害不应被 multiply 放大（desc 无倍率），数据 multiply=%v", mult)
	}

	// 行为：目标 900001 带火箭；900002 在其周围 3x3 内。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1430403}
	ctx.AddState(900001, &activeState{Key: "火箭", Turns: 3})
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1430403", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("伏火 1430403 Resolve 失败: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatal("伏火 Resolve 未产出动作组")
	}
	g := plans[0].Groups[0]
	// 1430403 per-level：formulas[0]="#k(iAttack)+982"（主伤害，iAttack=307 → 1289）、
	// formulas[1]="(#k(iAttack)+982)*0.6"（爆炸 → round(1289×0.6)=773）。
	const wantMain = int64(307 + 982)
	const wantExplode = int64((307+982)*6+5) / 10 // 773（0.6 取整口径与 skillpkg.EvalExpr 的 math.Round 一致）
	hits := map[int32][]int64{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value < 0 {
			hits[r.Target] = append(hits[r.Target], int64(-r.Value))
		}
	}
	hasVal := func(list []int64, want int64) bool {
		for _, v := range list {
			if v == want {
				return true
			}
		}
		return false
	}
	// 中心 900001：主伤害 + include_center 的中心爆炸两段。
	if !hasVal(hits[900001], wantMain) {
		t.Errorf("伏火主伤害应为基础值 %d（desc 无倍率），实得 %v", wantMain, hits[900001])
	}
	if !hasVal(hits[900001], wantExplode) {
		t.Errorf("include_center=true 时中心本体也应受爆炸火伤 %d，实得 %v", wantExplode, hits[900001])
	}
	if len(hits[900001]) != 2 {
		t.Errorf("中心目标应恰有 2 段负伤害（主伤害 + 中心爆炸），实得 %v", hits[900001])
	}
	// 周围 900002：只有爆炸火伤一段（per-level 773，不是组级满级 2148）。
	if got := hits[900002]; len(got) != 1 || got[0] != wantExplode {
		t.Errorf("周围单位 900002 应恰受 1 段爆炸火伤 %d（per-level formula[1]），实得 %v", wantExplode, got)
	}
	// 火箭消耗：状态表移除 + 51 清除行。
	if ctx.HasState(900001, "火箭") {
		t.Errorf("伏火引爆后火箭状态应被消耗，实际仍在状态表")
	}
	cleared := false
	for _, a := range g.Addons {
		if a.Clear && a.Target == 900001 && a.Key == "huojian" {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("伏火引爆后应发 51 清除火箭状态行（huojian），实得 %+v", g.Addons)
	}
}

// ---------- 5. Test143CrossbowExtraHits ----------

// Test143CrossbowExtraHits 守卫连弩链（desc）：
//   - 143050 聚劲「攻击后获得连弩状态」→ 施放后施法者状态表出现连弩；
//   - 143060 见血封喉「有连弩状态的单位使用时可进行 2-4 次额外攻击，释放后状态消失」
//     ——引擎已有 repeat_from_state 原语（fighteffect.applyDamage；整条效果流复制
//     走 fighthandler 的 repeat_all_from_state），但 143060 数据只把
//     repeat_all_from_state 挂在**组级 target**（by_id 无该字段，引擎读 by_id 不生效），
//     damage 也未声明 repeat_from_state → 当前不接线。未落地前以 Skip 标注待实现。
func Test143CrossbowExtraHits(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	// 数据：143050 buff 连弩（self/turns=3）；143060 组级 repeat_all_from_state{连弩,2,4}。
	grp050 := data.ByGroup["143050"]
	if grp050 == nil {
		t.Fatal("缺 by_group.143050（聚劲）")
	}
	var buffDef *skillpkg.EffectDef
	for i := range grp050.EffectDefs {
		if grp050.EffectDefs[i].Type == "buff" {
			buffDef = &grp050.EffectDefs[i]
			break
		}
	}
	if buffDef == nil {
		t.Fatal("143050 缺 buff（连弩）声明")
	}
	if st, _ := effString(buffDef.Params, "state"); st != "连弩" {
		t.Errorf("143050 buff.state 应为「连弩」，实得 %q", st)
	}
	// 数据：143060 damage 段声明 repeat_from_state{连弩,2,4,consume}（引擎
	// applyDamage 读 damage.params；组级 target.repeat_all_from_state 引擎不消费，
	// 已从数据移除——D-3 修复口径）。
	var rfs map[string]any
	for _, ef := range data.ByGroup["143060"].EffectDefs {
		if ef.Type == "damage" {
			rfs = mapOf(ef.Params["repeat_from_state"])
			break
		}
	}
	if rfs == nil || rfs["state"] != "连弩" {
		t.Errorf("143060 damage.repeat_from_state 应声明「连弩」2~4 次额外攻击，实得 %v", rfs)
	}

	// 行为 a：聚劲 → 施法者获得连弩状态。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1430503}
	if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1430503", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("聚劲 1430503 Resolve 失败: %v", err)
	}
	if ctx.FindState(100001, "连弩") == nil {
		t.Fatal("聚劲施放后施法者应获得连弩状态（desc：攻击后获得连弩状态）")
	}

	// 行为 b：连弩状态下见血封喉的额外攻击（desc：额外 2-4 次，主击 1 次 → 伤害段 3~5）。
	src.skills[100001] = []uint32{1430603}
	plans, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1430603", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("见血封喉 1430603 Resolve 失败: %v", err)
	}
	var dmgRows int
	if len(plans) > 0 && len(plans[0].Groups) > 0 {
		for _, r := range plans[0].Groups[0].Rows {
			if r.Kind == "hp" && r.Value < 0 {
				dmgRows++
			}
		}
	}
	if dmgRows < 3 || dmgRows > 5 {
		t.Errorf("连弩状态下见血封喉伤害段应为 3~5（主击 1 + 额外 2-4 次），实得 %d"+
			"（检查 damage.repeat_from_state 是否被 applyDamage 消费）", dmgRows)
	}
	if ctx.FindState(100001, "连弩") != nil {
		t.Errorf("见血封喉释放后连弩状态应消失（desc：释放后状态消失）")
	}
}

// ---------- 6. Test143HoushiCharge ----------

// Test143HoushiCharge 守卫后羿射日 143080 的蓄力机制（数据 xuli=1）：
// 施放当回合产出姿势组（50,self,xuli,999，无 13/12）；回合末（20 之前）产出
// 释放组（13 + 效果行 + 51,self,xuli）。
func Test143HoushiCharge(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.Skills = []uint32{1430803} // 后羿射日 3 级（xuli=1）
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	// 抬高一击必杀的血量阈值：后羿射日 3 级多段伤害约 3.7k+1.2k×2，默认 5000 会打死，
	// 避免释放组变成"目标已死剥行"路径。
	sess.battle.Enemies[0].HP = 50000
	sess.battle.Enemies[0].MaxHP = 50000

	uid := int32(sess.actor.State.UID)
	uidStr := strconv.FormatInt(int64(uid), 10)
	if !srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1430803", "2", "13")) {
		t.Fatal("325 后羿射日指令未被战斗链路处理")
	}
	frames := drainFrames(ch, 200*time.Millisecond)
	views := xkParseFrames(frames)
	if len(views) == 0 {
		t.Fatal("发 325 后没有战斗命令流")
	}

	poseSeg := "50," + uidStr + ",xuli,999"
	releaseClearSeg := "51," + uidStr + ",xuli"
	poseIdx, releaseIdx, twentyIdx := -1, -1, -1
	for i, fv := range views {
		if poseIdx < 0 && fv.segs[poseSeg] && !fv.has13 && !fv.has12 {
			poseIdx = i
		}
		if releaseIdx < 0 && fv.has13 && fv.segs[releaseClearSeg] {
			releaseIdx = i
		}
		if fv.has20 {
			twentyIdx = i // 取最后一个 20（释放所在第 2 回合的收尾）
		}
	}
	if poseIdx < 0 {
		t.Fatalf("未找到后羿射日蓄力姿势组（应含 %q 且无 13/12）；帧流：%s", poseSeg, xkFrameSummary(views))
	}
	if releaseIdx < 0 {
		t.Fatalf("未找到后羿射日释放组（应含 13 与 %q）；帧流：%s", releaseClearSeg, xkFrameSummary(views))
	}
	if poseIdx > releaseIdx {
		t.Errorf("蓄力姿势组（第 %d 条 321）应先于释放组（第 %d 条）", poseIdx, releaseIdx)
	}
	if twentyIdx >= 0 && releaseIdx > twentyIdx {
		t.Errorf("蓄力释放组（第 %d 条 321）应在回合收尾 20（第 %d 条）之前", releaseIdx, twentyIdx)
	}
}

// ---------- 7. Test143DotStackRefresh ----------

// Test143DotStackRefresh 守卫见血封喉 143060 的毒箭叠层（desc「最多叠加5层」
// 「重新计算毒伤害回合数」）：每次施放层数 +1（封顶 5）、回合数刷新为 3。
// 直接走 skillHandler.Resolve 检查 TurnCtx.Lingers（真实效果登记路径）。
func Test143DotStackRefresh(t *testing.T) {
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1430603}
	findDuJian := func() *LingerTick {
		for i := range ctx.Lingers {
			if ctx.Lingers[i].Target == 900001 && ctx.Lingers[i].Key == "毒箭" {
				return &ctx.Lingers[i]
			}
		}
		return nil
	}
	wantLayers := []int32{1, 2, 3, 4, 5, 5} // 第 6 次封顶不再涨
	for i, want := range wantLayers {
		if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
			OpID: 100001, Action: "skill", SkillID: "1430603", Force: 2, Order: 13,
		}); err != nil {
			t.Fatalf("第 %d 次见血封喉 Resolve 失败: %v", i+1, err)
		}
		lt := findDuJian()
		if lt == nil {
			t.Fatalf("第 %d 次施放后应有毒箭 Linger 登记", i+1)
		}
		if lt.Layers != want {
			t.Errorf("第 %d 次施放后毒箭层数应为 %d（desc 最多叠加 5 层），实得 %d", i+1, want, lt.Layers)
		}
		if lt.Rounds != 3 {
			t.Errorf("第 %d 次施放后毒箭回合数应刷新为 3（desc 重新计算毒伤害回合数），实得 %d", i+1, lt.Rounds)
		}
	}
}
