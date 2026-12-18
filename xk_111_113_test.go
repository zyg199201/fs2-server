package fs2server

// xk_111_113_test.go —— 镇国府 111/112/113 保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（desc/bout_last/bout_cd/xuli）、
// tmp/zg_team/01_assertions.md（断言表与阻塞清单）。
// 原则：按 desc 断言，不迎合实现；per-level 走 by_id.formulas 真实解析。
// desc 未定义数值的机制（风噬反噬承受方、刚毅强火映射、破甲持续回合等）
// 不在本文件断言，已列入阻塞清单。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
	"time"
)

const (
	zgPlayer = int32(100001)
	zgE1     = int32(900001)
	zgE2     = int32(900002)
	zgE3     = int32(900003)
	zgE4     = int32(900004)
	zgE5     = int32(900005)
)

func zgCtx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs:  map[int32]map[string]uint64{},
		hps:    map[int32][2]int32{},
		mps:    map[int32][2]int32{},
		skills: map[int32][]uint32{},
	}
	ctx.RegisterAt(zgPlayer, UnitHero, 1, 8)
	src.hps[zgPlayer] = [2]int32{10000, 10000}
	src.mps[zgPlayer] = [2]int32{10000, 10000}
	src.attrs[zgPlayer] = map[string]uint64{
		"iAttack": 1000, "iQianghuo": 300, "iQiangfeng": 300, "iQiangshui": 300,
		"iQiangdi": 300, "iHpMax": 10000, "iDefence": 500, "iSpeed": 100,
	}
	for i, id := range []int32{zgE1, zgE2, zgE3, zgE4, zgE5} {
		ctx.RegisterAt(id, UnitEnemy, 2, int32(11+i))
		src.hps[id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.mps[id] = [2]int32{5000, 5000}
		src.attrs[id] = map[string]uint64{"iSpeed": 100, "iDefence": 300, "iHpMax": uint64(fightEnemyHP)}
	}
	ctx.SetSource(src)
	return ctx, src
}

func zgEnv(sid string) *EffectEnv {
	return &EffectEnv{
		Caster: zgPlayer, SkillID: sid,
		Scope: map[string]uint64{
			"iAttack": 1000, "iQianghuo": 300, "iQiangfeng": 300, "iQiangshui": 300,
			"iQiangdi": 300, "iHpMax": 10000, "iGrade": 100,
		},
		CmdForce: 2, CmdOrder: 8,
	}
}

// zgDefs 真实数据效果声明 + per-level 公式解析（与 resolveSkill 同构）。
func zgDefs(t *testing.T, sid string) []Effect {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	info := data.ByID[sid]
	if info == nil {
		t.Fatalf("by_id 缺 %s", sid)
	}
	defs := data.EffectDefsOf(sid)
	if len(defs) == 0 {
		t.Fatalf("%s 缺 effect_defs", sid)
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, info.Formulas)
	if err != nil {
		t.Fatalf("%s 公式解析失败: %v", sid, err)
	}
	return resolved
}

func zgEnvFor(t *testing.T, sid string) *EffectEnv {
	t.Helper()
	env := zgEnv(sid)
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	if s := data.ByID[sid]; s != nil && s.Target != nil {
		env.GroupSpec = parseTargetSpec(s.Target)
	}
	return env
}

func zgRun(t *testing.T, ctx *TurnCtx, sid string, defs ...Effect) *ActionGroup {
	t.Helper()
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, zgEnvFor(t, sid)); err != nil {
		t.Fatalf("%s 效果流失败: %v", sid, err)
	}
	return g
}

func zgDefByState(t *testing.T, defs []Effect, typ, state string) *Effect {
	t.Helper()
	for i := range defs {
		if defs[i].Type != typ {
			continue
		}
		if state == "" {
			return &defs[i]
		}
		if st, _ := effString(defs[i].Params, "state"); st == state {
			return &defs[i]
		}
	}
	t.Fatalf("缺 %s/%s 声明", typ, state)
	return nil
}

func zgInt(t *testing.T, p map[string]any, key string) int {
	t.Helper()
	v, ok := effInt(p, key)
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	return int(v)
}

// ---------- A. 数据守卫 ----------

func TestZGDataGuards(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}

	// 公式括号：多一个右括号会让 evalSkillExpr 报错、整条技能放不出（P0）。
	for _, sid := range []string{"1110501", "1110701", "1110702", "1110703", "1110704",
		"1120201", "1120202", "1120203", "1120204", "1120205"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		for _, f := range info.Formulas {
			if f == "" {
				continue
			}
			if _, err := evalSkillExpr(f, map[string]uint64{"iAttack": 1000, "iQiangfeng": 300}); err != nil {
				t.Errorf("%s 公式 %q 无法求值: %v", sid, f, err)
			}
		}
	}

	// 111030 祭剑：暴击等级与连击层数随 5 级。
	e := zgDefByState(t, zgDefs(t, "1110301"), "buff", "祭剑")
	if arr, _ := e.Params["value_by_grade"].([]any); len(arr) != 5 {
		t.Errorf("祭剑 value_by_grade 应 5 级，实得 %v", e.Params["value_by_grade"])
	}
	if arr, _ := e.Params["layers_random_by_grade"].([]any); len(arr) != 5 {
		t.Errorf("祭剑 layers_random_by_grade 应 5 级，实得 %v", e.Params["layers_random_by_grade"])
	}

	// 111040 破甲：持续 5 回合、每回合 +1 层、上限 5。
	e = zgDefByState(t, zgDefs(t, "1110401"), "buff", "破甲")
	if zgInt(t, e.Params, "turns") != 5 {
		t.Errorf("破甲 turns=%v，用户裁决：最大 5 层持续 5 回合", e.Params["turns"])
	}
	if zgInt(t, e.Params, "max_layers") != 5 || zgInt(t, e.Params, "layer_up_per_turn") != 1 {
		t.Errorf("破甲应 max_layers=5/layer_up_per_turn=1，实得 %v", e.Params)
	}

	// 112020 破胆：2 回合 + 禁物理系技能。
	d := zgDefs(t, "1120201")
	e = zgDefByState(t, d, "debuff", "破胆")
	if zgInt(t, e.Params, "turns") != 2 {
		t.Errorf("破胆 turns=%v，客户端 bout_last=2", e.Params["turns"])
	}
	if !zgHasTrait(e.Params, "no_physical_skill") {
		t.Error("破胆缺 traits=[no_physical_skill]（desc 无法使用物理系技能）")
	}

	// 112010 风噬：耗蓝提升/反噬比例随 5 级（desc 160~200%、50~70%）。
	e = zgDefByState(t, zgDefs(t, "1120101"), "debuff", "风噬")
	if arr, _ := e.Params["mp_cost_up_by_grade"].([]any); len(arr) != 5 {
		t.Errorf("风噬 mp_cost_up_by_grade 应 5 级，实得 %v", e.Params["mp_cost_up_by_grade"])
	}
	if arr, _ := e.Params["reflect_pct_by_grade"].([]any); len(arr) != 5 {
		t.Errorf("风噬 reflect_pct_by_grade 应 5 级，实得 %v", e.Params["reflect_pct_by_grade"])
	}

	// 112080 亡魂：命中率走 per-level 公式，不能固定 50。
	e = zgDefByState(t, zgDefs(t, "1120801"), "control", "亡魂")
	if _, ok := e.Params["hit_chance"]; ok {
		t.Error("亡魂不应再固定 hit_chance")
	}
	if fm, _ := effString(e.Params, "hit_chance_formula"); fm == "" {
		t.Error("亡魂缺 hit_chance_formula")
	}

	// 112110 灵公显圣：value 随级（公式）。
	e = zgDefByState(t, zgDefs(t, "1121101"), "buff", "灵公显圣")
	if _, ok := e.Params["value"]; ok {
		t.Error("灵公显圣不应固定 value")
	}
	if fm, _ := effString(e.Params, "value_formula"); fm == "" {
		t.Error("灵公显圣缺 value_formula")
	}

	// 113010 燃血：嘲讽/降攻 3 回合；降攻 per-level。
	d = zgDefs(t, "1130101")
	tnt := zgDefByState(t, d, "taunt", "")
	if zgInt(t, tnt.Params, "turns") != 3 {
		t.Errorf("燃血 taunt turns=%v，客户端 bout_last=3", tnt.Params["turns"])
	}
	deb := zgDefByState(t, d, "debuff", "燃血")
	if zgInt(t, deb.Params, "turns") != 3 || !effBool(deb.Params, "attr_negative") {
		t.Errorf("燃血 debuff 应 turns=3/attr_negative，实得 %v", deb.Params)
	}
	if fm, _ := effString(deb.Params, "value_formula"); fm == "" {
		t.Error("燃血 debuff 缺 value_formula")
	}

	// 113030 睥睨天下：随机 2/3/4/5 个目标、嘲讽 3 回合。
	tnt = zgDefByState(t, zgDefs(t, "1130301"), "taunt", "")
	if zgInt(t, tnt.Params, "turns") != 3 {
		t.Errorf("睥睨 taunt turns=%v，客户端 bout_last=3", tnt.Params["turns"])
	}
	for _, sid := range []string{"1130301", "1130304"} {
		tg := data.ByID[sid].Target
		arr, _ := tg["count_by_grade"].([]any)
		if len(arr) != 4 {
			t.Errorf("%s target.count_by_grade 应 4 级，实得 %v", sid, tg["count_by_grade"])
		}
	}
	e = zgDefByState(t, zgDefs(t, "1130301"), "heal", "")
	if arr, _ := e.Params["max_targets_by_grade"].([]any); len(arr) != 4 {
		t.Errorf("睥睨 heal.max_targets_by_grade 应 4 级，实得 %v", e.Params["max_targets_by_grade"])
	}

	// 113050 怒发冲冠：回血系数随 4 级。
	e = zgDefByState(t, zgDefs(t, "1130501"), "heal", "")
	if arr, _ := e.Params["resource_mult_by_grade"].([]any); len(arr) != 4 {
		t.Errorf("怒发冲冠 resource_mult_by_grade 应 4 级，实得 %v", e.Params["resource_mult_by_grade"])
	}

	// 113080 宿敌：嘲讽 3 回合；气血上限 per-level。
	d = zgDefs(t, "1130801")
	if zgInt(t, zgDefByState(t, d, "taunt", "").Params, "turns") != 3 {
		t.Error("宿敌 taunt 应 3 回合")
	}
	e = zgDefByState(t, d, "buff", "宿敌")
	if fm, _ := effString(e.Params, "value_formula"); fm == "" {
		t.Error("宿敌气血上限缺 value_formula")
	}

	// 113090 南斗星官：3 回合；上限 per-level。
	e = zgDefByState(t, zgDefs(t, "1130901"), "buff", "南斗星官")
	if zgInt(t, e.Params, "turns") != 3 {
		t.Errorf("南斗星官 turns=%v，客户端 bout_last=3", e.Params["turns"])
	}
	if fm, _ := effString(e.Params, "value_formula"); fm == "" {
		t.Error("南斗星官缺 value_formula")
	}

	// 113100 九方：嘲讽 3 回合；激怒按公式。
	d = zgDefs(t, "1131001")
	if zgInt(t, zgDefByState(t, d, "taunt", "").Params, "turns") != 3 {
		t.Error("九方 taunt 应 3 回合")
	}
	if fm, _ := effString(zgDefByState(t, d, "gain", "").Params, "amount_formula"); fm == "" {
		t.Error("九方 gain 缺 amount_formula")
	}

	// 113120/113130：常驻（bout_last=0）；求诊被动。
	for _, g := range []string{"113120", "113130"} {
		d := zgDefs(t, g+"1")
		e := zgDefByState(t, d, "buff", "")
		if zgInt(t, e.Params, "turns") != 0 {
			t.Errorf("%s turns=%v，客户端 bout_last=0 应常驻", g, e.Params["turns"])
		}
	}
	if info := data.ByID["1131301"]; info == nil || !info.Passive {
		t.Error("求诊 113130 应为被动（客户端 skill_type=被动）")
	}
}

func zgHasTrait(p map[string]any, want string) bool {
	arr, _ := p["traits"].([]any)
	for _, x := range arr {
		if s, _ := x.(string); s == want {
			return true
		}
	}
	return false
}

// ---------- B. 行为守卫 ----------

// 竭泽：直接治疗被 heal_down_pct 降低（25% → 1000 只回 750）。
func TestZgJiezeHealDown(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{5000, 10000}
	ctx.AddState(zgPlayer, &activeState{
		Key: "竭泽", Turns: 3,
		Params: map[string]any{"heal_down_pct": float64(25)},
	})
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: zgEnv("1110601")}
	if got := e.emitHeal(zgPlayer, 1000, true); got != 750 {
		t.Fatalf("竭泽 25%% 后应只回 750，实得 %d", got)
	}
}

// 九方：gain 按 amount_formula 获得激怒（不是恒 0 的 amount_from_value）。
func TestZgJiufangGainFormula(t *testing.T) {
	ctx, _ := zgCtx()
	defs := []Effect{
		{Type: "taunt", Params: map[string]any{
			"state": "嘲讽", "turns": 3,
			"target": map[string]any{"side": "enemy", "selector": "single"},
		}},
		{Type: "gain", Params: map[string]any{
			"resource": "rage", "amount_formula": "1000",
			"target": map[string]any{"side": "self", "selector": "all"},
		}},
	}
	zgRun(t, ctx, "1131001", defs...)
	if got := ctx.ResourceOf(zgPlayer, "rage"); got < 1000 {
		t.Fatalf("九方应按公式获得 1000 激怒，实得 %d", got)
	}
}

// 睥睨天下：目标上限随等级（1 级 2 个、4 级 5 个）。
func TestZgPiniTargetsByGrade(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	for _, tc := range []struct {
		sid  string
		want int
	}{
		{"1130301", 2}, // 1 级随机 2 个
		{"1130304", 3}, // 4 级上限 5，但 3x3 范围内只有 3 个敌人
	} {
		ctx, _ := zgCtx()
		env := zgEnv(tc.sid)
		env.GroupSpec = parseTargetSpec(data.ByID[tc.sid].Target)
		e := &engine{ctx: ctx, g: &ActionGroup{}, env: env}
		got := e.targetsOf(Effect{})
		if len(got) != tc.want {
			t.Errorf("%s 应选 %d 个目标，实得 %d（%v）", tc.sid, tc.want, len(got), got)
		}
	}
}

// 破甲：tickLingers 每回合 +1 层，攻击力按基础*5%*层数重算并发 52。
func TestZgPojiaLayerUp(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	bctx := sess.battle.Ctx
	uid := int32(sess.actor.State.UID)

	bctx.AddState(uid, &activeState{
		Key: "破甲", Turns: 5, Layers: 1,
		Params: map[string]any{
			"max_layers": float64(5), "__base_atk": float64(1000), "layer_up_per_turn": float64(1),
		},
		Attrs: map[string]int32{"iAttack": 50},
	})
	bctx.AddLinger(LingerTick{Target: uid, Key: "破甲", Rounds: 99, LayerUp: true})
	plan := srv.Fight().tickLingers(sess, mustFightTables(t))
	if plan == nil {
		t.Fatal("破甲层数推进应产出 tick 计划")
	}
	st := bctx.FindState(uid, "破甲")
	if st == nil || st.Layers != 2 {
		t.Fatalf("破甲应涨到 2 层，实得 %+v", st)
	}
	if st.Attrs["iAttack"] != 100 {
		t.Fatalf("破甲 2 层应加攻 1000*5%%*2=100，实得 %d", st.Attrs["iAttack"])
	}
	found52 := false
	for _, a := range plan.Groups[0].Addons {
		if len(a.Params) == 1 && a.Params[0] == 2 {
			found52 = true
		}
	}
	if !found52 {
		t.Errorf("破甲层数变化应发 52（层数 2），实得 %+v", plan.Groups[0].Addons)
	}
}

// 逆境：状态到期与 51 同帧归还所扣法力的一半。
func TestZgNijingRefundOnExpire(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	bctx := sess.battle.Ctx
	uid := int32(sess.actor.State.UID)
	soloPlayerForTest(sess.battle).MP = 1000 // 留出空间

	bctx.AddState(uid, &activeState{
		Key: "逆境", Turns: 1,
		Params: map[string]any{"refund_mp": float64(500)},
	})
	bctx.AddLinger(LingerTick{Target: uid, Key: "逆境", Rounds: 1})
	plan := srv.Fight().tickLingers(sess, mustFightTables(t))
	if plan == nil {
		t.Fatal("逆境到期应产出 tick 计划")
	}
	found := false
	for _, r := range plan.Groups[0].Rows {
		if r.Target == uid && r.Kind == "mp" && r.Value == 500 {
			found = true
		}
	}
	if !found {
		t.Fatalf("逆境到期应归还 500 法力，实得 %+v", plan.Groups[0].Rows)
	}
}
