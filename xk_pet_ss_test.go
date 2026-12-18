package fs2server

// xk_pet_ss_test.go —— 神兽灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=神兽，9 组）。
// 原则：全部数据驱动——属性走 stat_mod（技能库门槛 require_skill_lib_min），
// 条件走 require_caster_state / require_caster_state_absent /
// require_master_alive，主人阵亡走 master_death 事件。
// 复用 xk_pet_mo_test.go 的 moDefs/moFirst/moAttrList 与 zg* 辅助（同包）。

import (
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

func TestSSFieldsAndDefs(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 主动组：客户端 bout_cd / need；必须 passive=false 才能施放。
	for _, tc := range []struct {
		sid  string
		cd   int
		need bool
	}{
		{"9201", 3, true},
		{"9301", 5, false},
		{"9401", 3, true},
		{"9501", 4, true},
		{"9601", 3, true},
	} {
		info := data.ByID[tc.sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", tc.sid)
		}
		if info.CD != tc.cd {
			t.Errorf("%s cd=%d，客户端 bout_cd=%d", tc.sid, info.CD, tc.cd)
		}
		if info.Passive {
			t.Errorf("%s 有主动施放段，passive 必须为 false", tc.sid)
		}
		if tc.need && (info.Need == "" || data.CostExpr(tc.sid) == "") {
			t.Errorf("%s 缺耗蓝声明/CostExpr", tc.sid)
		}
	}
	// 950 天神下凡客户端 xuli=1（蓄力）。
	if v := skillXuliOf("9501"); v != 1 {
		t.Errorf("9501 应 xuli=1，实得 %d", v)
	}
	// 910-913 纯属性被动。
	for _, sid := range []string{"9106", "9116", "9126", "9136"} {
		if !data.ByID[sid].Passive {
			t.Errorf("%s 纯属性被动应 passive=true", sid)
		}
	}
}

func TestSSStatMods(t *testing.T) {
	if _, err := skillpkg.LoadSkillData(); err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	want := map[string][]string{
		"9106": {"iHpMax", "iWuliPofang", "iFashuChuantou"},
		"9116": {"iAttack", "iWuliPofang"},
		"9126": {"iQianghuo", "iQiangshui", "iQiangfeng", "iQiangdi", "iFashuChuantou"},
		"9136": {"iSpeed", "iWuliPofang", "iFashuChuantou"},
	}
	for sid, attrs := range want {
		got := map[string]bool{}
		for _, d := range moDefs(t, sid) {
			if d.Type != "stat_mod" {
				continue
			}
			for _, a := range moAttrList(d.Params) {
				got[a] = true
			}
			// 2026-12-15：910-913 是「神兽技能奖励」逐档技能，门槛不再写在
			// stat_mod 上（旧的固定 require_skill_lib_min=6 与 desc 的
			// NEED(iRace)(n) 不符），改由 SummonCollectRewardSkills 选档，
			// 守卫见 summon_collect_internal_test.go。
		}
		for _, a := range attrs {
			if !got[a] {
				t.Errorf("%s 缺 stat_mod attr %s（实得 %v）", sid, a, got)
			}
		}
	}
	// 920 被动暴击程度 +30（iWuliBaojidu/iFashuBaojidu）。
	var baoji bool
	for _, d := range moDefs(t, "9201") {
		if d.Type != "stat_mod" {
			continue
		}
		for _, a := range moAttrList(d.Params) {
			if a == "iWuliBaojidu" || a == "iFashuBaojidu" {
				baoji = true
			}
		}
	}
	if !baoji {
		t.Error("9201 被动应提升物理/法术暴击程度")
	}
	// 930 被动防御 +50%。
	sm := moFirst(t, moDefs(t, "9301"), "stat_mod")
	if p, _ := effFloat(sm.Params, "pct"); p != 50 {
		t.Errorf("9301 防御被动应 pct=50，实得 %v", p)
	}
}

func TestSSStatModSkillLibGateAndHpMax(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	su := NewSummonInstance(2, 11011)
	scope := summonAttrs(&su)
	// 2026-12-15：9106 是收集奖励的**第 6 档**，desc 值直接生效；
	// 「技能库不够就不发」由 SummonCollectRewardSkills 选档保证，
	// 不再靠 stat_mod 上的固定门槛（旧写法把 NEED(iRace)(n) 一律写成 6）。
	mods := collectSummonStatMods(data, []string{"9106"}, scope, 6)
	if mods["iHpMax"] != 32106 {
		t.Errorf("9106 气血增效应 32106，实得 %d", mods["iHpMax"])
	}
	if mods["iWuliPofang"] <= 0 || mods["iFashuChuantou"] <= 0 {
		t.Errorf("9106 破防/穿透增量应 >0，实得 %+v", mods)
	}
	// require_skill_lib_min 机制本身仍保留在引擎里（其它技能可以声明），
	// 用一条合成定义守住它：库不足时整条跳过，够了才叠加。
	synth := &skillpkg.SkillDataFile{ByID: map[string]*skillpkg.SkillData{
		"TSTGATE": {Kind: "pet", EffectDefs: []skillpkg.EffectDef{{
			Type:   "stat_mod",
			Params: map[string]any{"attr": "iAttack", "value": float64(50), "require_skill_lib_min": float64(10)},
		}}},
	}}
	if got := collectSummonStatMods(synth, []string{"TSTGATE"}, scope, 9); got["iAttack"] != 0 {
		t.Errorf("技能库 9 < 门槛 10 时不应生效，实得 %v", got)
	}
	if got := collectSummonStatMods(synth, []string{"TSTGATE"}, scope, 10); got["iAttack"] != 50 {
		t.Errorf("技能库 10 达标时应加 50，实得 %v", got)
	}
	// stat_mod iHpMax 必须进入实际血上限（hpMaxWithMods）。
	fs := newSoloBattleStateForTest(1)
	fs.Ctx = NewTurnCtx()
	fs.SummonAttrMods = map[int32]map[string]int64{2: {"iHpMax": 32106}}
	if v := fs.hpMaxWithMods(2, 10000); v != 42106 {
		t.Errorf("灵兽上限应 10000+32106=42106，实得 %d", v)
	}
}

func TestSS920Targets(t *testing.T) {
	defs := moDefs(t, "9201")
	var dmgs []Effect
	for _, d := range defs {
		if d.Type == "damage" {
			dmgs = append(dmgs, d)
		}
	}
	if len(dmgs) != 2 {
		t.Fatalf("9201 应有 2 段伤害（选中+血最少3个），实得 %d", len(dmgs))
	}
	if f, _ := effString(dmgs[0].Params, "formula"); !strings.Contains(f, "*0.6") {
		t.Errorf("9201 选中目标公式应为 0.6 倍：%s", f)
	}
	spec := parseTargetSpec(mapOf(dmgs[1].Params["target"]))
	if spec == nil || spec.Selector != "sort" || spec.Count != 3 ||
		spec.By != "hp_percent" || spec.Order != "asc" || spec.IncludeSelected {
		t.Errorf("9201 其余 3 目标应为血最少且排除选中目标，实得 %+v", spec)
	}
}

func TestSS930BuffAndCost(t *testing.T) {
	defs := moDefs(t, "9301")
	hpc := moFirst(t, defs, "hp_cost")
	if zgInt(t, hpc.Params, "pct") != 30 {
		t.Errorf("9301 应消耗最大气血 30%%，实得 %v", hpc.Params["pct"])
	}
	b := moFirst(t, defs, "buff")
	if st, _ := effString(b.Params, "state"); st != "天魔附体" {
		t.Errorf("9301 buff state=%v，应天魔附体", st)
	}
	if zgInt(t, b.Params, "turns") != 5 {
		t.Errorf("9301 buff 应 5 回合，实得 %v", b.Params["turns"])
	}
	if attrs := moAttrList(b.Params); len(attrs) != 5 {
		t.Errorf("9301 应加防御+四抗，实得 %v", attrs)
	}
	if fm, _ := effString(b.Params, "value_formula"); !strings.Contains(fm, "10000") {
		t.Errorf("9301 buff 公式应为 10000*((iHpMax/300000)^(1/2))，实得 %s", fm)
	}
}

func TestSS940DataAndHalfDamage(t *testing.T) {
	defs := moDefs(t, "9401")
	// 数据：入场梦魇 / 全额与半伤两条 / 降上限 / 消耗梦魇。
	trig := moFirst(t, defs, "trigger")
	if on, _ := effString(trig.Params, "on"); on != "summon_in" {
		t.Errorf("9401 被动应 on=summon_in，实得 %v", on)
	}
	full, half := false, false
	for _, d := range defs {
		if d.Type != "damage" {
			continue
		}
		if need, _ := effString(d.Params, "require_caster_state"); need == "梦魇" {
			full = true
		}
		if need, _ := effString(d.Params, "require_caster_state_absent"); need == "梦魇" {
			half = true
		}
	}
	if !full || !half {
		t.Errorf("9401 应有全额（需梦魇）与半伤（无梦魇）两条，full=%v half=%v", full, half)
	}
	db := moFirst(t, defs, "debuff")
	if st, _ := effString(db.Params, "state"); st != "灵魂颤抖" {
		t.Errorf("9401 降上限 state=%v，应灵魂颤抖", st)
	}
	if a, _ := effString(db.Params, "attr"); a != "iHpMax" {
		t.Errorf("9401 降上限 attr=%v，应 iHpMax", a)
	}
	if !effBool(db.Params, "attr_negative") {
		t.Error("9401 降上限应 attr_negative")
	}
	if zgInt(t, db.Params, "turns") != 5 {
		t.Errorf("9401 降上限应 5 回合，实得 %v", db.Params["turns"])
	}

	// 行为：无梦魇半伤 84、有梦魇全额 168 且降上限 + 消耗梦魇。
	newEnv := func() *EffectEnv {
		return &EffectEnv{Caster: 2, SkillID: "9401",
			Scope: map[string]uint64{"iQiangdi": 100}, CmdForce: 2, CmdOrder: 13}
	}
	ctx := trigCtxMaster(t)
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, newEnv()); err != nil {
		t.Fatalf("9401 无梦魇结算失败: %v", err)
	}
	if len(g.Rows) != 1 || -g.Rows[0].Value != 84 {
		t.Errorf("无梦魇应只有半伤 84，实得 %+v", g.Rows)
	}
	if ctx.HasState(4, "灵魂颤抖") {
		t.Error("无梦魇不应降低目标气血上限")
	}

	ctx.AddState(2, &activeState{Key: "梦魇"})
	g = &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, newEnv()); err != nil {
		t.Fatalf("9401 有梦魇结算失败: %v", err)
	}
	if len(g.Rows) != 1 || -g.Rows[0].Value != 169 {
		t.Errorf("有梦魇应全额 169，实得 %+v", g.Rows)
	}
	if !ctx.HasState(4, "灵魂颤抖") {
		t.Error("有梦魇应降低目标气血上限")
	}
	if ctx.HasState(2, "梦魇") {
		t.Error("9401 应消耗施法者梦魇")
	}
}

func TestSS950EnterTriggeredAndRepeat(t *testing.T) {
	defs := moDefs(t, "9501")
	trig := moFirst(t, defs, "trigger")
	if on, _ := effString(trig.Params, "on"); on != "enter_triggered" {
		t.Errorf("9501 被动应 on=enter_triggered，实得 %v", on)
	}
	td := parseTriggerDef(*trig, "9501")
	if td == nil || len(td.Effect) == 0 {
		t.Fatal("9501 缺 effects")
	}
	if p, _ := effFloat(td.Effect[0].Params, "pct"); p != 20 {
		t.Errorf("9501 瞩目应 +20%%，实得 %v", p)
	}
	dmg := moFirst(t, defs, "damage")
	rr := mapOf(dmg.Params["repeat_range"])
	if rr == nil || zgInt(t, rr, "min") != 2 || zgInt(t, rr, "max") != 5 {
		t.Errorf("9501 连击应为 2~5 次，实得 %v", dmg.Params["repeat_range"])
	}

	// 行为：入场技触发 → 自身获得瞩目。
	ctx := trigCtxMaster(t)
	data, _ := skillpkg.LoadSkillData()
	ctx.AddTriggers(2, collectSummonTriggers(data, []string{"9501"}))
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 2, SkillID: "9501", Scope: map[string]uint64{}}}
	e.fireTriggers(TriggerEnterTriggered, 2, TriggerMeta{})
	if !ctx.HasState(2, "瞩目") {
		t.Fatal("9501 入场技触发后应获得瞩目")
	}
}

func TestSS960PassiveTriggers(t *testing.T) {
	defs := moDefs(t, "9601")
	// 主动段：降四抗（生死劫状态，attr_negative，3 回合）。
	db := moFirst(t, defs, "debuff")
	if st, _ := effString(db.Params, "state"); st != "生死劫" {
		t.Errorf("9601 降抗 state=%v，应生死劫", st)
	}
	if attrs := moAttrList(db.Params); len(attrs) != 4 {
		t.Errorf("9601 降全抗应四系抗性，实得 %v", attrs)
	}
	if !effBool(db.Params, "attr_negative") {
		t.Error("9601 降全抗应 attr_negative")
	}
	// 被动：summon_in 护控（require_master_alive）+ master_death 减益。
	var hasGuard, hasMasterDeath bool
	for _, d := range defs {
		if d.Type != "trigger" {
			continue
		}
		on, _ := effString(d.Params, "on")
		switch on {
		case "summon_in":
			td := parseTriggerDef(d, "9601")
			if td != nil && len(td.Effect) > 0 && effBool(td.Effect[0].Params, "require_master_alive") {
				hasGuard = true
			}
		case "master_death":
			hasMasterDeath = true
		}
	}
	if !hasGuard {
		t.Error("9601 应有 require_master_alive 的入场护控声明")
	}
	if !hasMasterDeath {
		t.Error("9601 应有 master_death 声明")
	}
	if !triggerEventSet["master_death"] {
		t.Error("触发事件枚举缺 master_death")
	}

	// 行为：主人存活 → 免疫控制状态；主人阵亡 → 解除护控 + 属性减半 + 蚀血。
	ctx := trigCtxMaster(t)
	data, _ := skillpkg.LoadSkillData()
	ctx.AddTriggers(2, collectSummonTriggers(data, []string{"9601"}))
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 2, SkillID: "9601", Scope: map[string]uint64{}}}
	e.fireTriggers("summon_in", 2, TriggerMeta{})
	guard := ctx.FindState(2, "傀儡")
	if guard == nil || !guard.hasTrait("immune_control") {
		t.Fatal("9601 主人存活时灵兽应获得 immune_control 护控状态")
	}
	e.fireTriggers(TriggerMasterDeath, 2, TriggerMeta{Other: 1})
	if ctx.HasState(2, "傀儡") {
		t.Error("9601 主人阵亡后应解除护控")
	}
	weak := ctx.FindState(2, "生死劫_虚弱")
	if weak == nil || weak.Attrs["iAttack"] != -150 {
		t.Errorf("9601 主人阵亡后攻击应减半 -150，实得 %+v", weak)
	}
	if !ctx.HasState(2, "生死劫_蚀血") {
		t.Error("9601 主人阵亡后应每回合蚀血")
	}
}
