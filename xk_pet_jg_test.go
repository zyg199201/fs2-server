package fs2server

// xk_pet_jg_test.go —— 精怪系灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=精怪，29 组）。
// 原则：全部数据驱动断言——效果声明/目标/几率/条件都来自 skills_data.json，
// 引擎只提供通用原语（stat_mod/pct/cond 组合/命中闸），不允许技能 id 静态分支。
// 复用 xk_111_113_test.go 的 zg* 辅助（同包）。

import (
	skillpkg "fs2server/internal/skill"
	"strconv"
	"strings"
	"testing"
)

func jgDefs(t *testing.T, top string) []Effect {
	t.Helper()
	return zgDefs(t, top)
}

func jgDef(t *testing.T, defs []Effect, typ string) *Effect {
	t.Helper()
	for i := range defs {
		if defs[i].Type == typ {
			return &defs[i]
		}
	}
	t.Fatalf("缺 %s 声明", typ)
	return nil
}

func jgTarget(t *testing.T, e *Effect) map[string]any {
	t.Helper()
	tg, _ := e.Params["target"].(map[string]any)
	if tg == nil {
		t.Fatalf("缺 target: %+v", e.Params)
	}
	return tg
}

func TestJGActiveCDAndNeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 客户端权威表 bout_cd；need 统一 mp:#f[#k(iGrade)*4*1.5*3.4]。
	want := map[string]int{
		"3145": 3, "3175": 3, "3185": 3, "3195": 2, "3205": 2,
		"3215": 3, "3235": 3, "3415": 3, "3425": 3, "3435": 2,
		"3445": 2, "3455": 3, "3505": 3, "3615": 3, "3625": 5,
	}
	for sid, cd := range want {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		if info.CD != cd {
			t.Errorf("%s cd=%d，客户端 bout_cd=%d", sid, info.CD, cd)
		}
		if info.Need == "" {
			t.Errorf("%s 缺耗蓝声明（客户端 need=mp:#f[#k(iGrade)*4*1.5*3.4]）", sid)
		}
		if expr := data.CostExpr(sid); expr == "" {
			t.Errorf("%s CostExpr 为空（灵兽技能将不耗蓝）", sid)
		}
	}
}

func TestJGDataGuards(t *testing.T) {
	// 314 隐身：自助、不可被选中、按 desc 几率脱控。
	d := jgDefs(t, "3145")
	b := jgDef(t, d, "buff")
	if st, _ := effString(b.Params, "state"); st != "隐身" {
		t.Errorf("3145 buff state=%v", b.Params["state"])
	}
	if !zgHasTrait(b.Params, "untargetable") {
		t.Error("3145 隐身缺 traits=untargetable")
	}
	if !zgHasTrait(b.Params, "break_on_action") {
		t.Error("3145 隐身缺 traits=break_on_action（desc 任何行动将解除此状态）")
	}
	if side, _ := jgTarget(t, b)["side"].(string); side != "self" {
		t.Errorf("3145 隐身应 self，实得 %v", jgTarget(t, b)["side"])
	}
	ds := jgDef(t, d, "purge")
	if fm, _ := effString(ds.Params, "hit_chance_formula"); fm == "" {
		t.Error("3145 脱控缺 hit_chance_formula（desc 有X%几率脱离控制）")
	}

	// 321/350 破障：主伤(可选隐身) + 十字隐身目标次伤 + 显形。
	for _, top := range []string{"3215", "3505"} {
		d := jgDefs(t, top)
		if len(d) != 3 {
			t.Fatalf("%s 应 3 段效果，实得 %d", top, len(d))
		}
		main := d[0]
		if main.Type != "damage" || jgTarget(t, &main)["selector"] != "single" {
			t.Errorf("%s 第一段应为单体主伤", top)
		}
		if ok, _ := jgTarget(t, &main)["allow_sealed"].(bool); !ok {
			t.Errorf("%s 主伤必须 allow_sealed（否则点不中隐身主目标）", top)
		}
		second := d[1]
		tg := jgTarget(t, &second)
		if tg["shape"] != "cross" {
			t.Errorf("%s 次伤应为十字范围，实得 %v", top, tg["shape"])
		}
		cs, _ := tg["cond_state"].([]any)
		if len(cs) == 0 || cs[0] != "隐身" {
			t.Errorf("%s 次伤应只打隐身目标，实得 %v", top, tg["cond_state"])
		}
		rm := d[2]
		if rm.Type != "remove_state" {
			t.Errorf("%s 第三段应为显形 remove_state，实得 %s", top, rm.Type)
		}
		if st, _ := effString(rm.Params, "state"); st != "隐身" {
			t.Errorf("%s 显形 state=%v", top, rm.Params["state"])
		}
	}

	// 341/342 水牢：只减速（非硬控），按 desc 20%/40%。
	for _, tc := range []struct {
		top string
		pct float64
	}{{"3415", -20}, {"3425", -40}} {
		d := jgDefs(t, tc.top)
		deb := jgDef(t, d, "debuff")
		if a, _ := effString(deb.Params, "attr"); a != "iSpeed" {
			t.Errorf("%s 应降 iSpeed，实得 %v", tc.top, deb.Params["attr"])
		}
		if pv, _ := effFloat(deb.Params, "pct"); pv != tc.pct {
			t.Errorf("%s pct=%v，desc 速度下降 %v%%", tc.top, pv, -tc.pct)
		}
		if fm, _ := effString(deb.Params, "hit_chance_formula"); fm == "" {
			t.Errorf("%s 缺 hit_chance_formula", tc.top)
		}
		for _, x := range d {
			if x.Type == "control" {
				t.Errorf("%s 不应是 control（desc 只减速，不是无法行动）", tc.top)
			}
		}
	}

	// 343 风刺：一竖条（fanwei5）。
	tg := jgTarget(t, jgDef(t, jgDefs(t, "3435"), "damage"))
	if tg["fanwei"] != "fanwei5" {
		t.Errorf("3435 应 fanwei5 一竖条，实得 %v", tg)
	}

	// 344 狂滔：主伤 + 相邻4目标溅射（去中心）。
	d = jgDefs(t, "3445")
	if len(d) != 2 {
		t.Fatalf("3445 应 2 段，实得 %d", len(d))
	}
	splash := jgTarget(t, &d[1])
	if splash["shape"] != "around" || splash["count"] != float64(4) {
		t.Errorf("3445 溅射应 around count=4，实得 %v", splash)
	}
	if ok, _ := splash["exclude_center"].(bool); !ok {
		t.Error("3445 溅射应 exclude_center（主目标由第一段承担）")
	}

	// 345 山崩：3x3 不限数量。
	tg = jgTarget(t, jgDef(t, jgDefs(t, "3455"), "damage"))
	if _, has := tg["count"]; has {
		t.Errorf("3455 3x3 不应限制数量，实得 %v", tg["count"])
	}

	// 346 碧磷 / 360 潜踪：暴击条件走通用 cond 组合。
	tr := jgDef(t, jgDefs(t, "3465"), "trigger")
	if c, _ := tr.Params["cond"].(string); c != "magic+crit" {
		t.Errorf("3465 cond=%v，desc 法术命中且暴击", tr.Params["cond"])
	}
	tr = jgDef(t, jgDefs(t, "3605"), "trigger")
	if c, _ := tr.Params["cond"].(string); c != "magic+no_crit" {
		t.Errorf("3605 cond=%v，desc 法术命中未暴击", tr.Params["cond"])
	}

	// 349 潜伏：几率公式与 desc 对齐（0.5^(境界-5)*100）。
	tr = jgDef(t, jgDefs(t, "3495"), "trigger")
	if cf, _ := effString(tr.Params, "chance_formula"); cf != "0.5^(#k(iJingjie)-5)*100" {
		t.Errorf("3495 chance_formula=%v，desc 0.5^(iJingjie-5)*100", tr.Params["chance_formula"])
	}

	// 361 乱眼：嘲讽（非无法行动）+ 几率。
	d = jgDefs(t, "3615")
	tnt := jgDef(t, d, "taunt")
	if zgInt(t, tnt.Params, "turns") != 1 {
		t.Errorf("3615 嘲讽 turns=%v，desc 一回合", tnt.Params["turns"])
	}
	if fm, _ := effString(tnt.Params, "hit_chance_formula"); fm == "" {
		t.Error("3615 缺 hit_chance_formula")
	}

	// 328/329 凝神：stat_mod 通用受治疗加成属性（数据驱动）。
	for _, top := range []string{"3285", "3295"} {
		sm := jgDef(t, jgDefs(t, top), "stat_mod")
		if a, _ := effString(sm.Params, "attr"); a != "iHealInPct" {
			t.Errorf("%s attr=%v，应 iHealInPct", top, sm.Params["attr"])
		}
		if fm, _ := effString(sm.Params, "formula"); fm == "" {
			t.Errorf("%s 缺 formula", top)
		}
	}
}

// 凝神：受治疗加成走通用属性 iHealInPct（stat_mod 注入），1000 → 1500。
func TestJGNingshenHealInPct(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{5000, 10000}
	src.attrs[zgPlayer]["iHealInPct"] = 50
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: zgEnv("3285")}
	if got := e.emitHeal(zgPlayer, 1000, true); got != 1500 {
		t.Fatalf("iHealInPct=50 应回 1500，实得 %d", got)
	}
}

// 水牢 pct 原语：iSpeed=100 的目标被 pct=-20 → 状态修正 -20。
func TestJGShuilaoSpeedPct(t *testing.T) {
	ctx, _ := zgCtx()
	defs := []Effect{{Type: "debuff", Params: map[string]any{
		"state": "水牢", "turns": 1, "attr": "iSpeed", "pct": float64(-20),
		"target": map[string]any{"side": "enemy", "selector": "single"},
	}}}
	env := zgEnv("3415")
	env.CmdForce, env.CmdOrder = 2, 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("水牢效果流失败: %v", err)
	}
	st := ctx.FindState(zgE1, "水牢")
	if st == nil {
		t.Fatal("水牢状态未挂上")
	}
	if st.Attrs["iSpeed"] != -20 {
		t.Fatalf("iSpeed=100 降 20%% 应为 -20，实得 %d", st.Attrs["iSpeed"])
	}
	if ctx.HasFlag(zgE1, FlagNoAct) {
		t.Fatal("水牢只是减速，不应置无法行动")
	}
}

// 破障：隐身主目标可被点中、吃主伤+次伤，且显形。
func TestJGPozhangReveal(t *testing.T) {
	ctx, _ := zgCtx()
	ctx.AddState(zgE1, &activeState{Key: "隐身", Turns: 2, Traits: []string{"untargetable"}})
	ctx.SetFlag(zgE1, FlagUntargetable)
	defs := jgDefs(t, "3215")
	env := zgEnv("3215")
	env.CmdForce, env.CmdOrder = 2, 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("破障效果流失败: %v", err)
	}
	if ctx.HasState(zgE1, "隐身") {
		t.Fatal("破障后隐身应被显形清除")
	}
	hits := 0
	for _, r := range g.Rows {
		if r.Target == zgE1 && r.Kind == "hp" && r.Value < 0 {
			hits++
		}
	}
	if hits < 2 {
		t.Fatalf("隐身主目标应吃主伤+次伤两跳，实得 %d（%+v）", hits, g.Rows)
	}
}

// 通用 cond 组合：crit/no_crit 与 magic 可同时约束。
func TestJGTriggerCondCombo(t *testing.T) {
	mk := func(cond string) *TriggerDef { return &TriggerDef{On: "hit", Cond: cond} }
	cases := []struct {
		cond     string
		physical bool
		crit     bool
		want     bool
	}{
		{"magic+crit", false, true, true},
		{"magic+crit", false, false, false},
		{"magic+crit", true, true, false},
		{"magic+no_crit", false, false, true},
		{"magic+no_crit", false, true, false},
		{"magic", false, true, true},
		{"physical", true, false, true},
	}
	for _, c := range cases {
		got := mk(c.cond).triggerPasses(TriggerMeta{Physical: c.physical, Crit: c.crit}, "")
		if got != c.want {
			t.Errorf("cond=%s physical=%v crit=%v：got %v want %v", c.cond, c.physical, c.crit, got, c.want)
		}
	}
}

// ============================================================================
// 2026-12-04 本轮补修守卫（阶段 6 续）
// ============================================================================

// 恐惧 317/318：命中公式 = desc 原文 MAX2(0)(…)，必须可求值。
// 注：2026-12-14 引擎侧已支持柯里化极值函数（isCurriedFunc：MAX2..MAX6 /
// MIN2..MIN6），desc 里的 MAX2 负值夹紧可以直接保留，不必手工去包装。
func TestJGKongHeHitFormulaEvaluable(t *testing.T) {
	for _, sid := range []string{"3175", "3185"} {
		c := jgDef(t, jgDefs(t, sid), "control")
		fm, _ := effString(c.Params, "hit_chance_formula")
		if fm == "" {
			t.Fatalf("%s 缺 hit_chance_formula", sid)
		}
		scope := map[string]uint64{"iAttack": 10000, "iWuliPofang": 100, "iGrade": 5, "iJingjie": 5}
		if _, err := evalSkillExpr(fm, scope); err != nil {
			t.Errorf("%s 命中公式求值失败: %v", sid, err)
		}
		// 攻击低于阈值时 MAX2(0)(…) 必须夹到 0，而不是放出负值。
		low := map[string]uint64{"iAttack": 1000, "iWuliPofang": 100, "iGrade": 5, "iJingjie": 5}
		if v, err := evalSkillExpr(fm, low); err != nil || v < 0 {
			t.Errorf("%s 低攻时未夹紧为非负：v=%v err=%v", sid, v, err)
		}
	}
}

// 奇袭 315/316：解除隐身回合（通用 break 事件）触发限时双暴击等级 buff。
func TestJGQiXiBreakTrigger(t *testing.T) {
	for _, sid := range []string{"3155", "3165"} {
		tr := jgDef(t, jgDefs(t, sid), "trigger")
		if on, _ := effString(tr.Params, "on"); on != "break" {
			t.Errorf("%s 奇袭 trigger.on=%v，应为 break（解除隐身回合）", sid, on)
		}
	}
	ctx, src := zgCtx()
	tdef := parseTriggerDef(jgDefs(t, "3155")[0], "3155")
	if tdef == nil {
		t.Fatal("3155 trigger 解析失败")
	}
	ctx.AddTriggers(zgPlayer, []TriggerDef{*tdef})
	src.attrs[zgPlayer]["iJingjie"] = 5
	src.attrs[zgPlayer]["iGrade"] = 1
	ctx.AddState(zgPlayer, &activeState{Key: "隐身", Turns: 2, Traits: []string{"break_on_action"}})
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: zgEnv("3155")}
	e.fireTriggers("break", zgPlayer, TriggerMeta{})
	st := ctx.FindState(zgPlayer, "奇袭")
	if st == nil {
		t.Fatal("解除隐身（break 事件）后应获得奇袭 buff")
	}
	if st.Attrs["iWuliBaoji"] <= 0 || st.Attrs["iFashuBaoji"] <= 0 {
		t.Errorf("奇袭 buff 应提升 iWuliBaoji/iFashuBaoji，实得 %+v", st.Attrs)
	}
}

// 震爆 336/337：法术暴击等级 stat_mod 存在；「法术攻击 -10%」因客户端/基线
// 无该属性键，口径待拍板（不臆造属性）。
func TestJGZhenBaoCrit(t *testing.T) {
	for _, sid := range []string{"3365", "3375"} {
		sm := jgDef(t, jgDefs(t, sid), "stat_mod")
		if a, _ := effString(sm.Params, "attr"); a != "iFashuBaoji" {
			t.Errorf("%s attr=%v，应为 iFashuBaoji", sid, sm.Params["attr"])
		}
	}
}

// 反震 330/331：受击几率反弹 25%/50%（reflect 原语，纯数据）。
func TestJGFanZhenReflect(t *testing.T) {
	for _, tc := range []struct {
		sid string
		pct float64
	}{{"3305", 25}, {"3315", 50}} {
		tr := jgDef(t, jgDefs(t, tc.sid), "trigger")
		if on, _ := effString(tr.Params, "on"); on != "attacked" {
			t.Errorf("%s on=%v，反震应 attacked", tc.sid, on)
		}
		efs, _ := tr.Params["effects"].([]any)
		if len(efs) == 0 {
			t.Fatalf("%s 缺 effects", tc.sid)
		}
		m, _ := efs[0].(map[string]any)
		if pv, _ := m["pct"].(float64); pv != tc.pct {
			t.Errorf("%s reflect pct=%v，desc 反弹 %v%%", tc.sid, pv, tc.pct)
		}
	}
}

// 自疗 362：自身回复 iHpMax*25%+4746。
func TestJGZiLiao(t *testing.T) {
	heal := jgDef(t, jgDefs(t, "3625"), "heal")
	if fm, _ := effString(heal.Params, "formula"); fm != "#k(iHpMax)*25/100+4746" {
		t.Errorf("3625 自疗公式=%v", heal.Params["formula"])
	}
	if tg, _ := heal.Params["target"].(map[string]any); tg["side"] != "self" {
		t.Errorf("3625 目标应为 self，实得 %v", heal.Params["target"])
	}
}

// ============================================================================
// 2026-12-04 用户口径补强：宠物 per-level / 强法 / every_n / 出场事件
// ============================================================================

// 宠物 per-level：各级 by_id 条目存在，公式/耗蓝按客户端表分级（用户要求
// 「按照技能等级结算伤害」）。
func TestJGPetPerLevelData(t *testing.T) {
	d, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	f1, f3, f5 := d.ByID["3141"], d.ByID["3143"], d.ByID["3145"]
	if f1 == nil || f3 == nil || f5 == nil {
		t.Fatal("3141/3143/3145 应均存在 by_id（per-level 条目）")
	}
	if f1.Formulas[0] == f5.Formulas[0] {
		t.Errorf("1 级与 5 级公式不应相同：%q vs %q", f1.Formulas[0], f5.Formulas[0])
	}
	if f1.Need == f5.Need {
		t.Errorf("1 级与 5 级耗蓝不应相同：%q vs %q", f1.Need, f5.Need)
	}
	if !strings.Contains(f1.Formulas[0], "-1+1") {
		t.Errorf("3141 公式 %q 应来自客户端 1 级 desc（-1+1）", f1.Formulas[0])
	}
}

// 宠物技能取档（2026-12-16 保真口径，用户拍板）：**灵兽持有哪一档就用哪一档**，
// 不再按灵兽等级换档（面板/客户端灰化判定/伤害预览都按持有档算）。
// 只有持有 id 不在库里（数据缺口）时才走旧兜底链。
func TestJGPetPerLevelNormalize(t *testing.T) {
	ctx, _ := zgCtx()
	for _, lv := range []int32{1, 3, 99, 0} {
		ctx.SetSummonGrade(zgPlayer, lv)
		if got := petSkillDataID(ctx, zgPlayer, "3141"); got != "3141" {
			t.Errorf("灵兽等级 %d：持有 1 级就必须按 1 级算（保真），实得 %s", lv, got)
		}
	}
	// 数据缺口兜底：族内不存在的 id 才退回按等级取档。
	ctx.SetSummonGrade(zgPlayer, 3)
	if got := petSkillDataID(ctx, zgPlayer, "3149"); got != "3143" {
		t.Errorf("不存在的 3149 应按等级 3 兜底到 3143，实得 %s", got)
	}
}

// 震爆 336/337：法术攻击降低 10% = 四系强法各降 10%（宠物强法属性）。
func TestJGZhenBaoQiangFa(t *testing.T) {
	for _, sid := range []string{"3365", "3375"} {
		var found bool
		for _, def := range jgDefs(t, sid) {
			if def.Type != "stat_mod" {
				continue
			}
			attrs, _ := def.Params["attr"].([]any)
			if len(attrs) != 4 {
				continue
			}
			want := map[string]bool{"iQianghuo": true, "iQiangshui": true, "iQiangfeng": true, "iQiangdi": true}
			ok := true
			for _, x := range attrs {
				if s, _ := x.(string); !want[s] {
					ok = false
				}
			}
			if ok {
				if pv, _ := effFloat(def.Params, "pct"); pv == -10 {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%s 应声明四系强法 pct=-10（desc「法术攻击会降低10%%」）", sid)
		}
	}
}

// every_n：潜踪 360 声明 every_n=2（每次满足条件计数，每 2 次触发一次）。
func TestJGPetEveryN(t *testing.T) {
	tr := jgDef(t, jgDefs(t, "3605"), "trigger")
	if n, _ := effInt(tr.Params, "every_n"); n != 2 {
		t.Errorf("3605 every_n=%v，desc「触发后的第 2 次未暴击法术伤害会再次触发」", tr.Params["every_n"])
	}
	ctx, _ := zgCtx()
	key := "3605|hit|" + strconv.Itoa(int(zgPlayer))
	var hits []int32
	for i := 0; i < 4; i++ {
		if n := ctx.CountTrigger(key); n%2 == 0 {
			hits = append(hits, n)
		}
	}
	if len(hits) != 2 || hits[0] != 2 || hits[1] != 4 {
		t.Errorf("every_n=2 应在第 2/4 次触发，实得 %v", hits)
	}
}

// 出场事件：潜伏 349 使用 summon_in（灵兽出场），引擎 at fireScheduledTriggers 发射。
func TestJGPetSummonIn(t *testing.T) {
	tr := jgDef(t, jgDefs(t, "3495"), "trigger")
	if on, _ := effString(tr.Params, "on"); on != "summon_in" {
		t.Errorf("3495 on=%v，应 summon_in（出场事件）", on)
	}
	if !triggerEventSet["summon_in"] {
		t.Error("triggerEventSet 应注册 summon_in 事件")
	}
}
