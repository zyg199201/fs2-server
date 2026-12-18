package fs2server

// xk_142_test.go —— 霜骨系 142 守卫测试（task-12）。
//
// 依据：
//   - 设计：docs/superpowers/specs/2026-12-02-xikunlun-combat-fidelity-design.md
//   - 现状取证：tmp/xk_team/03_range_142_143.md（142 系逐组偏差）、tmp/xk_team/02_code_gap.md
//   - 写法参考：fs2_server/xk_fidelity_test.go（141 守卫）、fs2_server/xk_143_test.go（143 守卫）
//
// 七项守卫：
//  1. Test142ControlTurns         —— 142010 封印4 / 142040 伤寒6 / 142050 减速4 / 142070 镜天2 / 142090 隐身2 / 142080 封印4；
//  2. Test142IceSealHitFormula    —— 142010 封印命中率按 per-level 抗水常数与目标 iKangshui 求值；
//  3. Test142HujiaBurst           —— 142030 六棱飞霜：目标封印时爆裂（中心+3×3 水伤、封印消耗；未封印闸）；
//  4. Test142ShanghanOnDeathSpread—— 142040 伤寒 6 回合 + 死亡 50% 传染周围；
//  5. Test142SlowSpeed            —— 142050 减速必须作用到 iSpeed（-300）；
//  6. Test142LingmengSeal         —— 142080 速度最高 4 目标封印（点选首选 + 速度降序；命中率取 5 级冰封术）；
//  7. Test142MirrorHeal           —— 142070 镜天：己方镜天状态（untargetable）+ 气血/2、法力/4 持续回复。
//
// 口径：**desc 为唯一功能基准**——不迎合当前错误实现；实现/数据未落地项以 t.Skipf
// 标注「待实现/待修」（断言按 desc 写，修复后去掉 skip 即转绿）。

import (
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
	"time"
)

// xk142Def 在组级 defs 里找指定 type（可选匹配 state）的效果声明。
func xk142Def(t *testing.T, grp *skillpkg.SkillData, typ, state string) *skillpkg.EffectDef {
	t.Helper()
	for i := range grp.EffectDefs {
		d := &grp.EffectDefs[i]
		if d.Type != typ {
			continue
		}
		if state != "" {
			if st, _ := effString(d.Params, "state"); st != state {
				continue
			}
		}
		return d
	}
	return nil
}

// xk142TraitsContain 判断状态 traits 数组是否含某原语标签。
func xk142TraitsContain(v any, want string) bool {
	arr, ok := v.([]any)
	if !ok {
		return false
	}
	for _, x := range arr {
		if s, ok := x.(string); ok && s == want {
			return true
		}
	}
	return false
}

// ---------- 1. Test142ControlTurns ----------

// Test142ControlTurns 守卫 142 系控制/持续状态回合数（对齐客户端 bout_last / desc）：
// 142010 封印=4、142040 伤寒=6、142050 减速=4、142070 镜天=2、142090 隐身=2、
// 142080 凌梦封印=4（=5 级冰封术回合数）。
func Test142ControlTurns(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	cases := []struct {
		gid   string
		typ   string
		state string
		want  int32
	}{
		{"142010", "control", "封印", 4},
		{"142040", "dot", "伤寒", 6},
		{"142050", "debuff", "减速", 4},
		{"142070", "buff", "镜天", 2},
		{"142090", "buff", "隐身", 2},
		{"142080", "control", "封印", 4},
	}
	for _, tc := range cases {
		grp := data.ByGroup[tc.gid]
		if grp == nil {
			t.Errorf("skills_data.json 缺 by_group.%s", tc.gid)
			continue
		}
		def := xk142Def(t, grp, tc.typ, tc.state)
		if def == nil {
			t.Errorf("%s（%s）缺 %s/%s 效果声明", tc.gid, grp.Name, tc.typ, tc.state)
			continue
		}
		turns, ok := effInt(def.Params, "turns")
		if !ok {
			t.Errorf("%s %s/%s 缺 turns 字段", tc.gid, tc.typ, tc.state)
			continue
		}
		if turns != tc.want {
			t.Errorf("%s（%s）%s 回合数应为 %d（客户端 bout_last/desc），实得 %d",
				tc.gid, grp.Name, tc.state, tc.want, turns)
		}
	}
}

// ---------- 2. Test142IceSealHitFormula ----------

// Test142IceSealHitFormula 守卫冰封术 142010 的封印命中率：
//   - 数据：control 段带 hit_chance_formula（引用 iKangshui/iQiangshui/iFashuChuantou/iGrade）；
//   - per-level 抗水常数：by_id[1420101..05].formulas[0] 的抗水基准逐级递增
//     （300/600/800/1250/1500，2026-12-06 重标定后对应 desc 的档位示例）；
//   - 行为：同一目标下 1 级与 5 级的命中率求值不同（iGrade 进公式）。
func Test142IceSealHitFormula(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142010"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142010（冰封术）")
	}
	control := xk142Def(t, grp, "control", "封印")
	if control == nil {
		t.Fatal("142010 缺 control 封印声明")
	}
	formula, ok := effString(control.Params, "hit_chance_formula")
	if !ok || formula == "" {
		t.Fatal("142010 control 缺 hit_chance_formula（封印命中率应按抗水/法穿求值）")
	}
	for _, key := range []string{"iKangshui", "iQiangshui", "iFashuChuantou", "iGrade"} {
		if !containsSub(formula, "#k("+key+")") {
			t.Errorf("142010 命中率公式应引用 #k(%s)，实得 %q", key, formula)
		}
	}
	// per-level 展示公式抗水常数（以客户端权威 desc 原文为准：70+100-抗水/iQiangshui*100-70+...）。
	for _, tc := range []struct{ sid, base string }{
		{"1420101", "200"},
		{"1420102", "680"},
		{"1420103", "2000"},
		{"1420104", "4000"},
		{"1420105", "10000"},
	} {
		info := data.ByID[tc.sid]
		if info == nil || len(info.Formulas) == 0 {
			t.Errorf("缺 %s 的 per-level 公式", tc.sid)
			continue
		}
		if !containsSub(info.Formulas[0], "-"+tc.base+"/#k(iQiangshui)*100") {
			t.Errorf("%s 命中率公式的抗水基准应为 %s，实得 %q", tc.sid, tc.base, info.Formulas[0])
		}
	}
	// 行为：1 级 vs 5 级对同一目标（iQiangshui=982、iKangshui=100、iFashuChuantou=500）
	// 的命中率求值应不同（iGrade 进分母 20+iGrade*1.5）。
	scope := map[string]uint64{"iQiangshui": 982, "iKangshui": 100, "iFashuChuantou": 500, "iGrade": 1}
	v1, err := evalSkillExpr(formula, scope)
	if err != nil {
		t.Fatalf("1 级命中率公式求值失败: %v", err)
	}
	scope["iGrade"] = 5
	v5, err := evalSkillExpr(formula, scope)
	if err != nil {
		t.Fatalf("5 级命中率公式求值失败: %v", err)
	}
	if v1 == v5 {
		t.Errorf("142010 1 级与 5 级对同目标命中率不应相同（iGrade 应进公式），实得 v1=%d v5=%d", v1, v5)
	}
}

// ---------- 3. Test142HujiaBurst ----------

// Test142HujiaBurst 守卫六棱飞霜 142030（desc / 最终方案 B 口径）：
//   - 点选目标**带封印**时爆裂：伤害走 damage 的 AoE（damage 自带 target：
//     中心 + 周围 3*3 = 9 格，2026-12-14 按客户端权威 desc「被封印目标以及
//     周围3*3范围单位」修正，不再 count=4 截断），**每个目标恰好 1 条伤害行**
//     （方案 B 移除 explode，防双份回退）；中心封印被消耗；
//   - 点选目标**未封印**时 require_center_state 闸阻止效果流（desc：只有
//     "被封印的目标"才能爆裂）。
func Test142HujiaBurst(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142030"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142030（六棱飞霜）")
	}
	// 数据：require_center_state=封印 + allow_sealed 必须在 **by_id target**
	//（引擎 fighthandler 读 by_id；只挂组级不生效）；damage.bonus 消耗封印；
	// 方案 B 下 bonus 不含 explode（避免每目标双份伤害）。
	byID := data.ByID["1420303"]
	if byID == nil {
		t.Fatal("skills_data.json 缺 by_id.1420303")
	}
	if req, _ := byID.Target["require_center_state"].(string); req != "封印" {
		t.Errorf("1420303 by_id target.require_center_state 应为「封印」（引擎读 by_id），实得 %v", byID.Target["require_center_state"])
	}
	if !effBool(byID.Target, "allow_sealed") {
		t.Errorf("1420303 by_id target.allow_sealed 应为 true（点选封印目标可爆裂）")
	}
	dmg := xk142Def(t, grp, "damage", "")
	if dmg == nil {
		t.Fatal("142030 缺 damage 效果声明")
	}
	dmgBonus := mapOf(dmg.Params["bonus"])
	if dmgBonus == nil {
		t.Errorf("142030 damage 应带 bonus（封印引爆声明），实得 %v", dmg.Params["bonus"])
	} else {
		if cs, _ := effString(dmgBonus, "consume_state"); cs != "封印" {
			t.Errorf("142030 damage.bonus.consume_state 应为「封印」（爆裂消耗封印），实得 %q", cs)
		}
		if mapOf(dmgBonus["explode"]) != nil {
			t.Errorf("142030 方案 B 下 bonus 不应再声明 explode（伤害由 AoE 承担，避免每目标双份）")
		}
	}

	// 行为：5 敌，点选中心 900001（order13=(2,2)）带封印；其余在 3×3 内。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1420303}
	src.mps[100001] = [2]int32{10000, 10000} // 142030 耗蓝高于默认 fixture
	ctx.AddState(900001, &activeState{Key: "封印", Turns: 4, Negative: true, Traits: []string{"untargetable"}})
	ctx.SetFlag(900001, FlagUntargetable)
	surround := []struct {
		id    int32
		order int32
	}{{900002, 8}, {900003, 18}, {900004, 12}, {900005, 14}}
	for _, e := range surround {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		src.hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
	}
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1420303", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("六棱飞霜 1420303 Resolve 失败: %v", err)
	}
	rowsPerTarget := map[int32]int{}
	if len(plans) > 0 && len(plans[0].Groups) > 0 {
		for _, r := range plans[0].Groups[0].Rows {
			if r.Kind == "hp" && r.Value < 0 {
				rowsPerTarget[r.Target]++
			}
		}
	}
	// 期望：desc「被封印目标以及周围3*3范围单位」——爆裂伤害覆盖整个 3×3（9 格），
	// 不再按 count=4 截断（2026-12-14 按客户端权威实现修正）。
	want := []int32{900001, 900002, 900003, 900004, 900005}
	for _, id := range want {
		if rowsPerTarget[id] != 1 {
			t.Errorf("爆裂应覆盖目标 %d 且每目标恰好 1 条伤害行（方案 B 无 explode），实得 %d 条", id, rowsPerTarget[id])
		}
	}
	// 中心封印被消耗（状态表移除 + 51 行）。
	if ctx.HasState(900001, "封印") {
		t.Errorf("爆裂后中心目标的封印应被消耗")
	}

	// 未封印闸：新 ctx（点选目标无封印）→ require_center_state 闸应阻止效果流。
	ctx2 := newSkillCtx()
	src2 := ctx2.src.(*stubUnitSource)
	src2.skills[100001] = []uint32{1420303}
	src2.mps[100001] = [2]int32{10000, 10000}
	plans2, err := skillHandler{}.Resolve(ctx2, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1420303", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("六棱飞霜（未封印）Resolve 失败: %v", err)
	}
	dmgRows := 0
	if len(plans2) > 0 && len(plans2[0].Groups) > 0 {
		for _, r := range plans2[0].Groups[0].Rows {
			if r.Kind == "hp" && r.Value < 0 {
				dmgRows++
			}
		}
	}
	if dmgRows != 0 {
		t.Errorf("点选目标未封印时 142030 应被 require_center_state 闸阻止（desc：使被封印的目标爆裂），实得 %d 条伤害行", dmgRows)
	}
}

// ---------- 4. Test142ShanghanOnDeathSpread ----------

// Test142ShanghanOnDeathSpread 守卫生寒 142040：
//   - 数据：dot 伤寒 6 回合；on_death 声明 50% 几率传染周围 3×3（turns 6）；
//   - 行为：runOnDeath 路径——带伤寒状态的单位死亡后，周围单位按 on_death 声明
//     获得伤寒（测试把 hit_chance 置 100 以稳定验证路径，数据仍断言 50%）。
func Test142ShanghanOnDeathSpread(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142040"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142040（伤寒）")
	}
	dot := xk142Def(t, grp, "dot", "伤寒")
	if dot == nil {
		t.Fatal("142040 缺 dot 伤寒声明")
	}
	if turns, _ := effInt(dot.Params, "turns"); turns != 6 {
		t.Errorf("142040 伤寒 dot 回合数应为 6，实得 %d", turns)
	}
	// on_death：50% 传染周围 3×3。
	ods, ok := dot.Params["on_death"].([]any)
	if !ok || len(ods) == 0 {
		t.Fatal("142040 伤寒 dot 缺 on_death 传染声明（desc：死亡时有几率传染周围单位）")
	}
	od := mapOf(ods[0])
	if od == nil {
		t.Fatal("142040 on_death[0] 不是对象")
	}
	if hc, ok := effInt(od, "hit_chance"); !ok || hc != 50 {
		t.Errorf("142040 on_death 传染几率应为 50%%（desc：有几率），实得 %v", od["hit_chance"])
	}
	odTarget := mapOf(od["target"])
	if odTarget == nil || odTarget["selector"] != "area" || odTarget["shape"] != "around" {
		t.Errorf("142040 on_death 传染目标应为周围 area/around，实得 %v", od["target"])
	}
	// 传染子 dot 回合数 = 3（Lead 最终口径：主 dot 6 回合、传染子状态 3 回合）。
	if turns, _ := effInt(od, "turns"); turns != 3 {
		t.Errorf("142040 on_death 传染子 dot 回合数应为 3，实得 %d", turns)
	}

	// 行为：6 敌战斗，给死亡单位挂带 on_death 的伤寒状态，走 runOnDeath。
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, false) // 6 敌（非斩妖战）
	drainFrames(ch, 60*time.Millisecond)
	fs := sess.battle
	tables := mustFightTables(t)
	if len(fs.Enemies) < 2 {
		t.Fatalf("需要多敌战斗验证传染，实得 %d 敌", len(fs.Enemies))
	}
	dead := fs.Enemies[0]
	// 模拟施放后的状态快照：on_death 公式已解析、hit_chance 置 100（稳定验证路径；
	// 数据 50% 由上面的数据断言锁定）。
	onDeath := []any{map[string]any{
		"type": "dot", "formula": "(#k(iQiangshui)+3273)*0.3", "state": "伤寒",
		"turns": float64(6), "element": "水", "hit_chance": float64(100),
		"target": map[string]any{
			"side": "enemy", "selector": "area", "shape": "around",
			"w": float64(3), "h": float64(3), "count": float64(4),
		},
	}}
	fs.Ctx.AddState(dead.ID, &activeState{Key: "伤寒", Turns: 6, Negative: true,
		Params: map[string]any{"on_death": onDeath, "__scope": map[string]uint64{"iQiangshui": 982}}})
	dead.HP = 0
	srv.Fight().runOnDeath(sess, tables, []int32{dead.ID}, 1)

	spread := 0
	for _, e := range fs.Enemies {
		if e.ID == dead.ID {
			continue
		}
		if fs.Ctx.HasState(e.ID, "伤寒") {
			spread++
		}
	}
	if spread == 0 {
		t.Errorf("伤寒死亡后 on_death 应把伤寒传染给周围单位（desc：有几率传染），实际 0 个单位获得伤寒")
	}
}

// ---------- 5. Test142SlowSpeed ----------

// Test142SlowSpeed 守卫生声慢 142050 的减速（desc 各级「降低目标 200/250/300/300 速度」）：
// 数据用 value_by_grade（按技能等级取负值，负数=降低）；引擎状态属性键是 iSpeed，
// 减速必须作用到 iSpeed 才能在属性叠加里生效。
func Test142SlowSpeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142050"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142050（声声慢）")
	}
	debuff := xk142Def(t, grp, "debuff", "减速")
	if debuff == nil {
		t.Fatal("142050 缺 debuff 减速声明")
	}
	attr, _ := effString(debuff.Params, "attr")
	if attr != "iSpeed" {
		t.Fatalf("142050 减速 debuff.attr 应为「iSpeed」（引擎状态属性键；desc：降低目标速度），当前为 %q 不生效", attr)
	}
	// 数据：value_by_grade = [-200,-250,-300,-300]（desc 各级 200/250/300/300）；
	// 不再使用固定 value。
	arr, ok := debuff.Params["value_by_grade"].([]any)
	if !ok || len(arr) != 4 {
		t.Fatalf("142050 减速值应为 value_by_grade 数组（4 级），实得 %v", debuff.Params["value_by_grade"])
	}
	wantByGrade := []float64{-200, -250, -300, -300}
	for i, want := range wantByGrade {
		got, ok := arr[i].(float64)
		if !ok || got != want {
			t.Errorf("142050 value_by_grade[%d] 应为 %v（desc 各级 200/250/300/300 的负值），实得 %v", i, want, arr[i])
		}
	}
	if _, hasValue := debuff.Params["value"]; hasValue {
		t.Errorf("142050 减速已改 value_by_grade，不应再有固定 value 字段")
	}

	// 行为：1420503（3 级 → value_by_grade[2] = -300）施放后目标状态属性含 iSpeed=-300。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1420503}
	if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1420503", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("声声慢 1420503 Resolve 失败: %v", err)
	}
	mods := ctx.StateAttrMods(900001)
	if mods["iSpeed"] != -300 {
		t.Errorf("施放 3 级声声慢后目标状态属性应含 iSpeed=-300，实得 %v", mods)
	}
}

// ---------- 6. Test142LingmengSeal ----------

// Test142LingmengSeal 守卫凌梦 142080（desc「对敌方速度最快的4个单位施放5级冰封术」）：
//   - 目标选择：sort/speed/desc/count=4，点选目标首选（AOE 硬规则）；
//   - 封印回合数 = 4（5 级冰封术口径）；
//   - 命中率：应取 5 级冰封术公式（142010 的 hit_chance_formula）——当前数据
//     control 段缺该字段，按 desc 断言，未落地则 Skip 标注待修。
func Test142LingmengSeal(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142080"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142080（凌梦）")
	}
	spec := parseTargetSpec(mapOf(grp.Target))
	if spec == nil || spec.Side != "enemy" || spec.Selector != "sort" ||
		spec.By != "speed" || spec.Order != "desc" || spec.Count != 4 {
		t.Fatalf("142080 target 应为 enemy/sort/speed/desc/count=4，实得 %+v", spec)
	}
	control := xk142Def(t, grp, "control", "封印")
	if control == nil {
		t.Fatal("142080 缺 control 封印声明")
	}
	if turns, _ := effInt(control.Params, "turns"); turns != 4 {
		t.Errorf("142080 封印回合数应为 4（5 级冰封术），实得 %d", turns)
	}

	// 目标选择行为：5 敌、点选最慢目标 → 首位=点选目标，其余按速度降序补 3 个。
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	for _, e := range []struct {
		id    int32
		order int32
		speed uint64
	}{
		{900003, 18, 400},
		{900004, 12, 300},
		{900005, 14, 200},
	} {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
		src.hps[e.id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.attrs[e.id] = map[string]uint64{"iSpeed": e.speed}
	}
	src.attrs[900001] = map[string]uint64{"iSpeed": 100} // 点选最慢
	src.attrs[900002] = map[string]uint64{"iSpeed": 500}
	ids := resolveTargets(ctx, spec, 100001, 2, 13)
	want := []int32{900001, 900002, 900003, 900004}
	if len(ids) != 4 {
		t.Fatalf("凌梦应选速度最快 4 个目标，实得 %v", ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("凌梦目标序应 %v（点选目标首位 + 速度降序），实得 %v", want, ids)
		}
	}

	// 命中率：desc「施放 5 级冰封术」→ control 应带 hit_chance_formula（与 142010 同源）。
	hf, ok := effString(control.Params, "hit_chance_formula")
	if !ok || hf == "" {
		t.Fatalf("142080 凌梦 desc「施放5级冰封术」→ control 应带 hit_chance_formula（与 142010 冰封术一致），当前缺失（封印会给成必中）")
	}
	for _, key := range []string{"iKangshui", "iQiangshui", "iFashuChuantou", "iGrade"} {
		if !containsSub(hf, "#k("+key+")") {
			t.Errorf("142080 命中率公式应引用 #k(%s)（5 级冰封术口径），实得 %q", key, hf)
		}
	}
}

// ---------- 7. Test142MirrorHeal ----------

// Test142MirrorHeal 守卫镜天 142070（desc「封印己方一个单位…持续回复
// #f0 气血和 #f1 法力」；最终口径为**单 buff**）：
//   - 己方目标获得「镜天」状态（untargetable，无法被攻击到）；
//   - heal_from_value + restore_mp_from_value：施放回合不即时回复，改为**每回合末
//     tick 各回一次**——气血 = per-level formulas[0]（/2 = 1091）、法力 = formulas[1]（/4 = 546）。
func Test142MirrorHeal(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142070"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142070（镜天）")
	}
	buff := xk142Def(t, grp, "buff", "镜天")
	if buff == nil {
		t.Fatal("142070 缺 buff 镜天声明")
	}
	if turns, _ := effInt(buff.Params, "turns"); turns != 2 {
		t.Errorf("镜天回合数应为 2，实得 %d", turns)
	}
	if !xk142TraitsContain(buff.Params["traits"], "untargetable") {
		t.Errorf("镜天 buff 应带 untargetable trait（desc：无法被攻击到），实得 %v", buff.Params["traits"])
	}
	if !effBool(buff.Params, "heal_from_value") {
		t.Errorf("142070 单 buff 应声明 heal_from_value（每回合回气血）")
	}
	if !effBool(buff.Params, "restore_mp_from_value") {
		t.Errorf("142070 单 buff 应声明 restore_mp_from_value（每回合回法力）")
	}
	// 单 buff 口径：不应再有独立 heal / restore_mp 段（旧实现会双回血）。
	for _, def := range grp.EffectDefs {
		if def.Type == "heal" || def.Type == "restore_mp" {
			t.Errorf("142070 已改为单 buff（heal_from_value + restore_mp_from_value），不应再有独立 %s 段", def.Type)
		}
	}

	// 行为：真实战斗上下文里对己方（玩家自己 force1/order8）施放镜天 1420703。
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	uid := int32(sess.actor.State.UID)
	sess.actor.State.Skills = []uint32{1420703}
	// 固定 iQiangshui=0（Lead 口径 / 20:38 样本）：气血 (0+2182)/2=1091、
	// 法力 round((0+2182)/4)=546。Normalize 会补 iQiangshui=982，这里显式覆盖
	// 以锁定验收数字。
	sess.actor.State.Attrs["iQiangshui"] = 0
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 60*time.Millisecond)
	fs := sess.battle
	tables := mustFightTables(t)
	plans, err := skillHandler{}.Resolve(fs.Ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1420703", Force: 1, Order: fightSelfOrder,
	})
	if err != nil {
		t.Fatalf("镜天 1420703 Resolve 失败: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatal("镜天 Resolve 未产出动作组")
	}
	if !fs.Ctx.HasState(uid, "镜天") {
		t.Errorf("镜天施放后己方目标应获得「镜天」状态")
	}
	if !fs.Ctx.HasFlag(uid, FlagUntargetable) {
		t.Errorf("镜天状态下目标应带 untargetable 标记（desc：无法被攻击到）")
	}
	// 施放回合不应即时回血/回蓝（新口径：删 instant，改为每回合末 tick 回复）。
	for _, r := range plans[0].Groups[0].Rows {
		if r.Target != uid {
			continue
		}
		if r.Kind == "hp" && r.Value > 0 {
			t.Errorf("镜天不应在施放回合即时回血（新口径：每回合末 tick 回复），实得 +%d", r.Value)
		}
		if r.Kind == "mp" && r.Value > 0 {
			t.Errorf("镜天不应在施放回合即时回蓝（新口径：每回合末 tick 回复），实得 +%d", r.Value)
		}
	}
	// 每回合末 tick 一次：气血 /2、法力 /4 各回一条。
	// 玩家血量降为非满血：满血 HOT 不再产回血行（用户口径 2026-12-03）。
	// 法力同样降为非满：满蓝时有效回蓝为 0，按新口径不再产回蓝行。
	soloPlayerForTest(fs).HP = 5000
	soloPlayerForTest(fs).MP = 1000
	const wantHeal = int64(2182 / 2) // (iQiangshui 0 + 2182)/2 = 1091
	const wantMP = int64(546)        // round((0+2182)/4) = 546
	tickPlan := srv.Fight().tickLingers(sess, tables)
	if tickPlan == nil {
		t.Fatal("镜天 tickLingers 未产出计划（Linger 未登记？）")
	}
	var gotHeal, gotMP int64
	for _, r := range tickPlan.Groups[0].Rows {
		if r.Target != uid {
			continue
		}
		switch {
		case r.Kind == "hp" && r.Value > 0:
			gotHeal = int64(r.Value)
		case r.Kind == "mp" && r.Value > 0:
			gotMP = int64(r.Value)
		}
	}
	if gotHeal == 0 || gotMP == 0 {
		t.Fatalf("镜天 tick 应同时发回血与回蓝行（desc：每回合末气血/法力各回一次），实得 heal=%d mp=%d", gotHeal, gotMP)
	}
	if gotHeal != wantHeal {
		t.Errorf("镜天每回合末回血应为 %d（(iQiangshui+2182)/2），实得 %d", wantHeal, gotHeal)
	}
	if gotMP != wantMP {
		t.Errorf("镜天每回合末回蓝应为 %d（(iQiangshui+2182)/4），实得 %d", wantMP, gotMP)
	}
}

// ---------- 8. Test142ZhaochaiDelay ----------

// Test142ZhaochaiDelay 守卫招差术 142060 的蓄力延时（desc「使目标的施法蓄力延时+1」，
// 引擎新能力 delay_charge）：
//   - 数据：142060 defs = `delay_charge{add:1, state:迟缓, turns:1}`；「迟缓」wire=chihuan；
//   - 行为 a：施放 1420603 → 目标获得「迟缓」状态 + ChargeDelayOf(target)==1；
//   - 行为 b：蓄力计划 + 延时>0 → `releasePendingCharges` **跳过释放**（计划保留在
//     PendingCharges、客户端 xuli 不清、无 13/51 帧），延时计数递减到 0；
//     下一次（延时 0）正常释放（帧流含 13 与 51,self,xuli，计划清空）。
func Test142ZhaochaiDelay(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	grp := data.ByGroup["142060"]
	if grp == nil {
		t.Fatal("skills_data.json 缺 by_group.142060（招差术）")
	}
	dc := xk142Def(t, grp, "delay_charge", "")
	if dc == nil {
		t.Fatal("142060 缺 delay_charge 效果声明")
	}
	if add, _ := effInt(dc.Params, "add"); add != 1 {
		t.Errorf("142060 delay_charge.add 应为 1（延时+1），实得 %d", add)
	}
	if st, _ := effString(dc.Params, "state"); st != "迟缓" {
		t.Errorf("142060 delay_charge.state 应为「迟缓」，实得 %q", st)
	}
	if turns, _ := effInt(dc.Params, "turns"); turns != 1 {
		t.Errorf("142060 delay_charge.turns 应为 1，实得 %d", turns)
	}
	if wire, ok := config.StatusWireKey("迟缓"); !ok || wire != "chihuan" {
		t.Errorf("「迟缓」状态 wire 应为 chihuan（客户端 fight_status），实得 %q（ok=%v）", wire, ok)
	}

	// 行为 a：施放招差术 → 目标获得迟缓状态 + 蓄力延时计数 1。
	// 注：招差术只有 1 级（by_id 1420601），没有 02~04 级条目。
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1420601}
	if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1420601", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("招差术 1420601 Resolve 失败: %v", err)
	}
	if !ctx.HasState(900001, "迟缓") {
		t.Errorf("招差术施放后目标应获得「迟缓」状态（desc：施法蓄力延时+1）")
	}
	if d := ctx.ChargeDelayOf(900001); d != 1 {
		t.Errorf("招差术施放后目标蓄力延时计数应为 1，实得 %d", d)
	}

	// 行为 b：构造待释放蓄力指令（PendingChargeCmds）+ 延时 1 → 跳过释放；
	// 延时归零后重新 Resolve 执行效果并下发释放组（13 + 51,self,xuli）。
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	uid := int32(sess.actor.State.UID)
	// 注入真实蓄力技（凌梦 1420803，数据 xuli=1）供释放阶段 Resolve。
	sess.actor.State.Skills = append(sess.actor.State.Skills, 1420803)
	srv.Fight().StartFight(sess, true) // 斩妖战单敌
	drainFrames(ch, 60*time.Millisecond)
	fs := sess.battle
	tables := mustFightTables(t)
	enemy := fs.Enemies[0]
	uidStr := strconv.FormatInt(int64(uid), 10)
	cmd := FightCmd{OpID: uid, Action: "skill", SkillID: "1420803", Force: 2, Order: int32(enemy.Order)}
	fs.Ctx.AddPendingChargeCmd(cmd)
	fs.Ctx.AddChargeDelay(uid, 1)
	drainFrames(ch, 10*time.Millisecond) // 清掉启动帧

	if srv.Fight().releasePendingCharges(sess, tables) {
		t.Fatal("延时未归零时 releasePendingCharges 不应收场（应返回 false）")
	}
	// 指令保留、延时递减到 0、客户端 xuli 不清（本回合无 13/51 帧）。
	if kept := fs.Ctx.PendingChargeCmds; len(kept) != 1 || kept[0].SkillID != "1420803" {
		t.Errorf("蓄力延时期间指令应保留在 PendingChargeCmds，实得 %+v", kept)
	}
	if d := fs.Ctx.ChargeDelayOf(uid); d != 0 {
		t.Errorf("延时消费后计数应为 0（本回合消耗 1 回合延时），实得 %d", d)
	}
	skipViews := xkParseFrames(drainFrames(ch, 30*time.Millisecond))
	for _, fv := range skipViews {
		if fv.has13 || fv.segs["51,"+uidStr+",xuli"] {
			t.Fatalf("蓄力延时期间不应下发释放组（13/51,self,xuli），实得帧流：%s", xkFrameSummary(skipViews))
		}
	}

	// 第二次（延时 0）正常释放：13 + 51,self,xuli 出现，指令清空。
	if srv.Fight().releasePendingCharges(sess, tables) {
		t.Fatal("正常释放不应触发收场（应返回 false）")
	}
	if len(fs.Ctx.PendingChargeCmds) != 0 {
		t.Errorf("释放后 PendingChargeCmds 应清空，实得 %+v", fs.Ctx.PendingChargeCmds)
	}
	releaseViews := xkParseFrames(drainFrames(ch, 60*time.Millisecond))
	has13, has51 := false, false
	for _, fv := range releaseViews {
		if fv.has13 {
			has13 = true
		}
		if fv.segs["51,"+uidStr+",xuli"] {
			has51 = true
		}
	}
	if !has13 || !has51 {
		t.Errorf("延时归零后应正常释放（帧流需含 13 与 51,%s,xuli），实得帧流：%s", uidStr, xkFrameSummary(releaseViews))
	}
}
