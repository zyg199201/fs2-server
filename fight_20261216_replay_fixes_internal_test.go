package fs2server

// fight_20261216_replay_fixes_internal_test.go —— 录像
// 100008-2026-12-16-17-26-46 三个问题的回归守卫：
//  1) 灵兽隐身 3143 施放后同一组被 51 清除（脱离控制误用 dispel 消掉刚挂的隐身）；
//  2) 西昆仑凝血箭 1430904 面板 mp:1530（iGrade=人物等级60），服务端按数据
//     grade=114 算 2907 判蓝量不足「放不出来」；
//  3) 四海升平 1810701 自动施放时按敌方点选位解析 ally 单体，把 204 气血回给了
//     敌人（desc：回复己方 3 个单位）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

// TestHeroSkillCostUsesHeroGrade 人物技能 need 的 iGrade 必须取施法者属性表
// iGrade（人物等级），不能取数据条目 grade（1110103 grade=41）。
func TestHeroSkillCostUsesHeroGrade(t *testing.T) {
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.attrs[100001]["iGrade"] = 60 // 人物 60 级（与 100008 同级）
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 || len(plans[0].Groups) == 0 {
		t.Fatalf("应产出 1 个 CastPlan，实得 %+v", plans)
	}
	g := plans[0].Groups[0]
	var cost int32
	for _, r := range g.Rows {
		if r.Kind == "mp" && r.Target == 100001 && r.Value < 0 {
			cost = -r.Value
		}
	}
	// need=mp:#f[#k(iGrade)*5*2.3] × 60 = 690（旧口径 grade=41 → 471）
	if cost != 690 {
		t.Fatalf("人物技能耗蓝=%d，期望 690（60×5×2.3，与客户端面板同源）", cost)
	}
}

// TestStealth3143KeepsStealth 灵兽隐身：挂 隐身 的同时只解负面控制，不得把
// 自己刚挂上的 隐身 清掉（录像回合2 50 yinshen,2 紧跟 51 yinshen）。
func TestStealth3143KeepsStealth(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	src.attrs[100001]["iJingjie"] = 3 // hit_chance=100/(3-3+1)=100%
	ctx.AddState(100001, &activeState{Key: "封印", Negative: true, Turns: 2})

	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	info := data.ByID["3143"]
	if info == nil {
		t.Fatal("by_id 缺 3143")
	}
	defs := data.EffectDefsOf("3143")
	if len(defs) < 2 {
		t.Fatalf("3143 应有 2 段效果，实得 %d", len(defs))
	}
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: 100001, SkillID: "3143",
		Scope:     map[string]uint64{"iAttack": testIAttack, "iJingjie": 3},
		GroupSpec: scopeTargetSpec(info),
	}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("3143 效果流失败: %v", err)
	}
	if !ctx.HasState(100001, "隐身") {
		t.Fatal("施放隐身技后自身应保留「隐身」状态")
	}
	if ctx.HasState(100001, "封印") {
		t.Fatal("隐身技的脱离控制应清除负面控制状态「封印」")
	}
	for _, a := range g.Addons {
		if a.Clear && a.Target == 100001 && a.Key == "yinshen" {
			t.Fatalf("同一动作组不应出现 51 清除自身 yinshen: %+v", g.Addons)
		}
	}
}

// TestSihaiShengpingTargetsAllies 四海升平：自动施放点选位在敌方时也必须回己方，
// 且按 desc 回复己方 3 个气血百分比最低的单位。
func TestSihaiShengpingTargetsAllies(t *testing.T) {
	ctx := newAttackCtx(testIAttack) // 我方 100001(force1,8)，敌方 900001(2,13)/900002(2,8)
	spec := &targetSpec{Side: "ally", Selector: "single"}
	got := resolveTargets(ctx, spec, 200008107, 2, 13) // 敌方点选位
	if len(got) != 1 || got[0] != 100001 {
		t.Fatalf("己方单体被传敌方点选位时应兜底己方 100001，实得 %v", got)
	}
	// 数据口径：1810701-704 ally sort hp_percent asc count 3
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	for _, sid := range []string{"1810701", "1810702", "1810703", "1810704"} {
		defs := data.EffectDefsOf(sid)
		if len(defs) == 0 {
			t.Fatalf("%s 无 effect_defs", sid)
		}
		ts := parseTargetSpec(mapOf(defs[0].Params["target"]))
		if ts == nil || ts.Side != "ally" || ts.Selector != "sort" || ts.Count != 3 || ts.By != "hp_percent" {
			t.Fatalf("%s 四海升平目标应为 ally/sort/hp_percent/count3，实得 %+v", sid, ts)
		}
		got := resolveTargets(ctx, ts, 200008107, 2, 13)
		if len(got) != 1 || got[0] != 100001 {
			t.Fatalf("%s 不应把敌方 %v 当治疗目标", sid, got)
		}
	}
}

// TestFabaoAutoClickTargetMatchesSkillSide 自动法宝 13 放法包的点选位必须跟
// 技能阵营一致：四海升平/氤氲紫气等己方技能点己方（Force=1），不能沿用旧的
// 「一律点第一个敌人（Force=2）」，否则客户端播的像在治疗敌人。
func TestFabaoAutoClickTargetMatchesSkillSide(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100008, UnitHero, 1, 8)
	ctx.RegisterAt(10000802, UnitSummon, 1, 3)
	ctx.RegisterAt(299995, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		hps: map[int32][2]int32{
			100008:   {18800, 18800},
			10000802: {7349, 7349},
			299995:   {50000, 50000},
		},
	})
	fs := &BattleState{
		Ctx:     ctx,
		Enemies: []*FightEnemy{{ID: 299995, Order: 13, HP: 50000, MaxHP: 50000}},
	}
	p := &FightPlayer{UID: 100008, HeroFID: 100008}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	for _, sid := range []string{"1810601", "1810701", "1811001"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺少技能 %s", sid)
		}
		force, order, ok := fabaoAutoClickTarget(fs, p, 200008107, info, data.EffectDefsOf(sid))
		if !ok || force != 1 {
			t.Fatalf("%s 为己方类自动法宝，放法包应点己方 Force=1，实得 force=%d order=%d ok=%v", sid, force, order, ok)
		}
		id, has := ctx.FighterAt(force, order)
		if !has || id == 299995 {
			t.Fatalf("%s 放法包落点 %d,%d 不应是敌人 %d", sid, force, order, id)
		}
	}
	// 敌方类自动法宝保持点第一个存活敌人。
	info := data.ByID["1810101"]
	force, order, ok := fabaoAutoClickTarget(fs, p, 200008107, info, data.EffectDefsOf("1810101"))
	if !ok || force != 2 || order != 13 {
		t.Fatalf("1810101 敌方技能应点 2,13，实得 %d,%d ok=%v", force, order, ok)
	}
}

// TestPetQixiCritLevelFromStateAttr 灵兽奇袭 buff（录像 18:04：iWuliBaoji=690）
// 必须进入暴击等级读取链路：如花被动基础暴击等级 245 + 奇袭 690 = 935；
// 按客户端 get_baoji_odds(935,90)=61%（不是旧线性公式的 38%）。
func TestPetQixiCritLevelFromStateAttr(t *testing.T) {
	const summonFID int32 = 10000802
	fs := &BattleState{
		Summons: map[int32]*SummonInstance{
			summonFID: {SummonID: uint32(summonFID), TypeID: 21012, Name: "如花", Grade: 90, Jingjie: 4,
				Att: 9485, HP: 7349, MaxHP: 7349, MP: 5124, MaxMP: 5124},
		},
		// 如花被动/内丹面板基础物理暴击等级 245（SummonPanelAttrs 同源叠加）。
		SummonAttrMods: map[int32]map[string]int64{summonFID: {"iWuliBaoji": 245}},
	}
	ctx := NewTurnCtx()
	ctx.RegisterAt(summonFID, UnitSummon, 1, 3)
	ctx.RegisterAt(299995, UnitEnemy, 2, 13)
	ctx.SetSource(fs)
	fs.Ctx = ctx
	ctx.AddState(summonFID, &activeState{Key: "奇袭", Turns: 1,
		Attrs: map[string]int32{"iWuliBaoji": 690, "iFashuBaoji": 690}})
	v, ok := ctx.AttrOf(summonFID, "iWuliBaoji")
	if !ok || v != 935 {
		t.Fatalf("灵兽基础 245 + 奇袭 690 后 iWuliBaoji 应读到 935，实得 %d ok=%v", v, ok)
	}
	e := &engine{ctx: ctx}
	lv := e.critLevel(summonFID, true)
	if lv != 935 {
		t.Fatalf("暴击等级应汇总为 935，实得 %d", lv)
	}
	if got := BaojiRate(uint64(lv), 90); got != 61 {
		t.Fatalf("935 暴击等级按客户端 get_baoji_odds(.,90) 应为 61%%，实得 %d%%", got)
	}
}
