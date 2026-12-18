package fs2server

// xk_pet_xl_test.go —— 仙灵系灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=仙灵，33 组）。
// 原则：全部数据驱动——效果/范围/几率/条件/trait 都来自 skills_data.json，
// 引擎只提供通用原语（pct 数组、clear_states、call_random_owned、trait 消费）。
// 复用 xk_111_113_test.go 的 zg* 辅助（同包）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

func xlDefs(t *testing.T, top string) []Effect {
	t.Helper()
	return zgDefs(t, top)
}

func xlFirst(t *testing.T, defs []Effect, typ string) *Effect {
	t.Helper()
	for i := range defs {
		if defs[i].Type == typ {
			return &defs[i]
		}
	}
	t.Fatalf("缺 %s 声明", typ)
	return nil
}

func xlTarget(t *testing.T, e *Effect) map[string]any {
	t.Helper()
	tg, _ := e.Params["target"].(map[string]any)
	if tg == nil {
		t.Fatalf("缺 target: %+v", e.Params)
	}
	return tg
}

func TestXLActiveCDAndNeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	want := map[string]int{
		"6245": 2, "6255": 2, "6295": 3, "6305": 3, "6315": 5,
		"6385": 3, "6395": 2, "6405": 2, "6415": 3, "6425": 3,
		"6455": 0, "6505": 3, "6515": 3, "6565": 3, "6575": 0, "6595": 3,
	}
	for sid, cd := range want {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		if info.CD != cd {
			t.Errorf("%s cd=%d，客户端 bout_cd=%d", sid, info.CD, cd)
		}
		if info.Need == "" || data.CostExpr(sid) == "" {
			t.Errorf("%s 缺耗蓝声明/CostExpr（客户端 need 非空）", sid)
		}
	}
}

func TestXLDataGuards(t *testing.T) {
	// 范围：十字 fanwei1 / 3x3 fanwei2 / 5x1 fanwei4。
	for _, sid := range []string{"6245", "6255", "6385"} {
		tg := xlTarget(t, xlFirst(t, xlDefs(t, sid), "damage"))
		if tg["fanwei"] != "fanwei1" {
			t.Errorf("%s 应十字 fanwei1，实得 %v", sid, tg)
		}
	}
	tg := xlTarget(t, xlFirst(t, xlDefs(t, "6565"), "damage"))
	if tg["fanwei"] != "fanwei2" {
		t.Errorf("6565 高级明鉴应 3x3 fanwei2，实得 %v", tg)
	}
	for _, sid := range []string{"6395", "6405"} {
		tg := xlTarget(t, xlFirst(t, xlDefs(t, sid), "damage"))
		if tg["fanwei"] != "fanwei4" {
			t.Errorf("%s 巨灵应 5*1 fanwei4，实得 %v", sid, tg)
		}
	}

	// 天降甘霖：三个己方单位。
	tg = xlTarget(t, xlFirst(t, xlDefs(t, "6595"), "heal"))
	if n, _ := tg["count"].(float64); int(n) != 3 {
		t.Errorf("6595 天降甘霖应回 3 个目标，实得 %v", tg["count"])
	}

	// 秘法：desc 未写连击衰减，不应带 repeat_decay。
	for _, sid := range []string{"6455", "6575"} {
		d := xlFirst(t, xlDefs(t, sid), "damage")
		if _, ok := d.Params["repeat_decay"]; ok {
			t.Errorf("%s desc 无衰减，不应有 repeat_decay", sid)
		}
	}

	// 神力/高级神力：stat_mod 四系强法 pct + 固定值。
	for _, tc := range []struct {
		sid string
		pct float64
		val float64
	}{{"6325", 5, 792}, {"6335", 10, 1107}} {
		d := xlDefs(t, tc.sid)
		if len(d) != 2 {
			t.Fatalf("%s 应 2 条 stat_mod，实得 %d", tc.sid, len(d))
		}
		pctDef, valDef := d[0], d[1]
		if p, _ := effFloat(pctDef.Params, "pct"); p != tc.pct {
			t.Errorf("%s pct=%v，desc 强法+%v%%", tc.sid, p, tc.pct)
		}
		if v, _ := effFloat(valDef.Params, "value"); v != tc.val {
			t.Errorf("%s value=%v，desc 额外+%v", tc.sid, v, tc.val)
		}
		arr, _ := pctDef.Params["attr"].([]any)
		if len(arr) != 4 {
			t.Errorf("%s 强法应四系 attr，实得 %v", tc.sid, pctDef.Params["attr"])
		}
	}

	// trait 消费标记：失魂禁法、重置跳技、保佑致死保护。
	trig := xlFirst(t, xlDefs(t, "6225"), "trigger")
	td := parseTriggerDef(*trig, "6225")
	if td == nil {
		t.Fatal("6225 触发声明解析失败")
	}
	found := false
	for _, ef := range td.Effect {
		if zgHasTrait(ef.Params, "no_magic_skill") {
			found = true
		}
	}
	if !found {
		t.Error("6225 失魂应带 traits=no_magic_skill")
	}
	trig = xlFirst(t, xlDefs(t, "6145"), "trigger")
	td = parseTriggerDef(*trig, "6145")
	found = false
	for _, ef := range td.Effect {
		if zgHasTrait(ef.Params, "skip_next_skill") {
			found = true
		}
	}
	if !found {
		t.Error("6145 重置应带 traits=skip_next_skill")
	}
	trig = xlFirst(t, xlDefs(t, "6185"), "trigger")
	td = parseTriggerDef(*trig, "6185")
	found = false
	for _, ef := range td.Effect {
		if zgHasTrait(ef.Params, "lethal_guard_once") {
			found = true
		}
	}
	if !found {
		t.Error("6185 保佑应带 traits=lethal_guard_once")
	}

	// 611 下凡：数据 trigger enter_triggered → 瞩目 +20%。
	trig = xlFirst(t, xlDefs(t, "6111"), "trigger")
	td = parseTriggerDef(*trig, "6111")
	if on, _ := effString(trig.Params, "on"); on != "enter_triggered" {
		t.Errorf("6111 应 on=enter_triggered，实得 %v", on)
	}
	if td == nil || len(td.Effect) == 0 {
		t.Fatal("6111 缺 effects")
	}
	if st, _ := effString(td.Effect[0].Params, "state"); st != "瞩目" {
		t.Errorf("6111 应挂瞩目，实得 %v", st)
	}
	if p, _ := effFloat(td.Effect[0].Params, "pct"); p != 20 {
		t.Errorf("6111 瞩目 pct=%v，desc 攻击/强法+20%%", p)
	}

	// 636 显圣：数据 trigger round → clear_states + call_random_owned。
	trig = xlFirst(t, xlDefs(t, "6365"), "trigger")
	td = parseTriggerDef(*trig, "6365")
	if on, _ := effString(trig.Params, "on"); on != "round" {
		t.Errorf("6365 应 on=round，实得 %v", on)
	}
	types := map[string]bool{}
	if td != nil {
		for _, ef := range td.Effect {
			types[ef.Type] = true
		}
	}
	if !types["clear_states"] || !types["call_random_owned"] {
		t.Errorf("6365 应包含 clear_states + call_random_owned，实得 %v", types)
	}
}

// 保佑：致死伤害钳到剩 1 血并消耗状态。
func TestXLBaoYouLethalGuard(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{100, 10000}
	ctx.AddState(zgPlayer, &activeState{
		Key: "保佑", Turns: 0, Traits: []string{"lethal_guard_once"},
	})
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: zgEnv("6185")}
	got := e.emitDamage(zgPlayer, 500, false)
	if got != 99 {
		t.Fatalf("保佑应把致死伤害钳到剩 1 血（实扣 99），实得 %d", got)
	}
	if ctx.HasState(zgPlayer, "保佑") {
		t.Fatal("保佑触发后应被消耗")
	}
}

// pct 数组：瞩目同时提升攻击与强法。
func TestXLZhuguangPctArray(t *testing.T) {
	ctx, _ := zgCtx()
	defs := []Effect{{Type: "buff", Params: map[string]any{
		"state": "瞩目", "turns": 0,
		"attr": []any{"iAttack", "iQiangfeng"}, "pct": float64(20),
		"target": map[string]any{"side": "self", "selector": "all"},
	}}}
	zgRun(t, ctx, "6111", defs...)
	st := ctx.FindState(zgPlayer, "瞩目")
	if st == nil {
		t.Fatal("瞩目未挂上")
	}
	if st.Attrs["iAttack"] != 200 || st.Attrs["iQiangfeng"] != 60 {
		t.Fatalf("瞩目 +20%% 应攻+200/强风+60，实得 %+v", st.Attrs)
	}
}

// 显圣 clear_states：清除自身全部状态。
func TestXLClearStates(t *testing.T) {
	ctx, _ := zgCtx()
	ctx.AddState(zgPlayer, &activeState{Key: "甲", Turns: 3})
	ctx.AddState(zgPlayer, &activeState{Key: "乙", Turns: 3})
	defs := []Effect{{Type: "clear_states", Params: map[string]any{
		"target": map[string]any{"side": "self", "selector": "all"},
	}}}
	zgRun(t, ctx, "6365", defs...)
	if ctx.HasState(zgPlayer, "甲") || ctx.HasState(zgPlayer, "乙") {
		t.Fatal("clear_states 应清空自身全部状态")
	}
}

// 显圣 call_random_owned：从自身已学威慑/保佑里随机触发一个（必产生行或状态）。
func TestXLCallRandomOwned(t *testing.T) {
	ctx, _ := zgCtx()
	registerSummonPassives(ctx, zgPlayer, []string{"6161", "6181"})
	defs := []Effect{{Type: "call_random_owned", Params: map[string]any{
		"groups": []any{"616", "617", "618", "619"},
	}}}
	g := zgRun(t, ctx, "6365", defs...)
	if len(g.Rows) == 0 && len(g.Addons) == 0 && !ctx.HasState(zgPlayer, "保佑") {
		t.Fatalf("随机联动应产生伤害行或保佑状态，实得 rows=%+v addons=%+v", g.Rows, g.Addons)
	}
}
