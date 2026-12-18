package fs2server

// xk_pet_hun_test.go —— 魂族灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=鬼魂，33 组）。
// 原则：全部数据驱动——属性走 stat_mod，前置条件走 require_caster_state，
// 自损/回蓝走通用原语，状态/属性键由数据声明。
// 复用 xk_pet_mo_test.go 的 moDefs/moFirst/moAttrList 与 zg* 辅助（同包）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

func TestHunActiveCDAndNeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	want := map[string]int{
		"4625": 0, "4635": 0, "4645": 0, "4655": 0,
		"4665": 3, "4685": 3, "4705": 3, "4725": 3,
		"4745": 2, "4755": 2, "4775": 5, "4785": 5,
		"4805": 5, "4815": 2, "4825": 2, "4835": 5, "4845": 3,
		"4855": 5, "4875": 5, "4895": 5, "4915": 5,
		"5095": 5, "5105": 3, "5115": 3, "5125": 2, "5135": 5,
	}
	for sid, cd := range want {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		if info.CD != cd {
			t.Errorf("%s cd=%d，客户端 bout_cd=%d", sid, info.CD, cd)
		}
	}
	for _, sid := range []string{"4625", "4665", "4705", "4725", "4755", "4775",
		"4805", "4815", "4825", "4835", "4845", "4855", "4875", "4895", "4915",
		"5095", "5105", "5115", "5125", "5135"} {
		if data.ByID[sid].Need == "" || data.CostExpr(sid) == "" {
			t.Errorf("%s 缺耗蓝声明/CostExpr", sid)
		}
	}
}

func TestHunDataGuards(t *testing.T) {
	// 冥咒/幽击：伤害后自身进入梦魇。
	for _, sid := range []string{"4625", "4635", "4645", "4655"} {
		found := false
		for _, d := range moDefs(t, sid) {
			if st, _ := effString(d.Params, "state"); st == "梦魇" && d.Type == "buff" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 应补自身梦魇状态", sid)
		}
	}

	// 461 梦魇：上场事件 + 攻/强法 +15% 数组。
	trig := moFirst(t, moDefs(t, "4611"), "trigger")
	if on, _ := effString(trig.Params, "on"); on != "summon_in" {
		t.Errorf("4611 应 on=summon_in，实得 %v", on)
	}
	td := parseTriggerDef(*trig, "4611")
	if td == nil || len(td.Effect) == 0 {
		t.Fatal("4611 缺 effects")
	}
	if p, _ := effFloat(td.Effect[0].Params, "pct"); p != 15 {
		t.Errorf("4611 梦魇应 +15%%，实得 %v", p)
	}
	if attrs := moAttrList(td.Effect[0].Params); len(attrs) != 5 {
		t.Errorf("4611 梦魇应攻+四系强法，实得 %v", attrs)
	}

	// 幽影：速度 stat_mod 公式。
	for _, sid := range []string{"5055", "5065"} {
		if fm, _ := effString(moFirst(t, moDefs(t, sid), "stat_mod").Params, "formula"); fm == "" {
			t.Errorf("%s 幽影缺 formula", sid)
		}
	}

	// 邪视：5 回合，dot 状态为邪视。
	d := moDefs(t, "4805")
	dot := moFirst(t, d, "dot")
	if zgInt(t, dot.Params, "turns") != 5 {
		t.Errorf("邪视 dot turns=%v，desc 持续5回合", dot.Params["turns"])
	}
	if st, _ := effString(dot.Params, "state"); st != "邪视" {
		t.Errorf("邪视 dot state=%v，应为邪视", st)
	}

	// 魂殇/荒歌/生杀/莫测：状态名与属性键。
	for _, tc := range []struct{ sid, st, attr string }{
		{"4855", "魂殇", "iWuliBaoji"},
		{"4875", "荒歌", "iFashuBaoji"},
		{"4895", "生杀", "iWuliPofang"},
		{"4915", "莫测", "iFashuChuantou"},
	} {
		b := moFirst(t, moDefs(t, tc.sid), "buff")
		if st, _ := effString(b.Params, "state"); st != tc.st {
			t.Errorf("%s state=%v，应 %s", tc.sid, st, tc.st)
		}
		if a, _ := effString(b.Params, "attr"); a != tc.attr {
			t.Errorf("%s attr=%v，应 %s", tc.sid, a, tc.attr)
		}
	}

	// 残魂/掠魄：属性数组 + 需梦魇前置。
	for _, tc := range []struct {
		sid string
		n   int
	}{{"5105", 5}, {"5115", 5}} {
		for _, d := range moDefs(t, tc.sid) {
			if d.Type != "debuff" {
				continue
			}
			if attrs := moAttrList(d.Params); len(attrs) != tc.n {
				t.Errorf("%s attr 应 %d 项，实得 %v", tc.sid, tc.n, attrs)
			}
			if need, _ := effString(d.Params, "require_caster_state"); need != "梦魇" {
				t.Errorf("%s 应 require_caster_state=梦魇，实得 %v", tc.sid, need)
			}
		}
	}

	// 惊梦：破隐而非挂隐身。
	d = moDefs(t, "5125")
	if moFirst(t, d, "reveal") == nil {
		t.Fatal("5125 惊梦缺 reveal")
	}
	for _, x := range d {
		if st, _ := effString(x.Params, "state"); st == "隐身" {
			t.Error("5125 不应再挂隐身状态")
		}
	}

	// 汲命/化魄：fanwei8 群伤 + 按伤害回血 + 消耗梦魇。
	for _, tc := range []struct {
		sid string
		pct float64
	}{{"4665", 50}, {"4705", 15}} {
		d := moDefs(t, tc.sid)
		tg, _ := moFirst(t, d, "damage").Params["target"].(map[string]any)
		if tg == nil || tg["fanwei"] != "fanwei8" {
			t.Errorf("%s 应 fanwei8，实得 %v", tc.sid, tg)
		}
		h := moFirst(t, d, "heal_pct_of_damage")
		if p, _ := effFloat(h.Params, "pct"); p != tc.pct {
			t.Errorf("%s 回血比例=%v，desc %v%%", tc.sid, p, tc.pct)
		}
		if need, _ := effString(h.Params, "require_caster_state"); need != "梦魇" {
			t.Errorf("%s 回血应需梦魇", tc.sid)
		}
	}

	// 灵诱/摄灵：按伤害回蓝。
	for _, tc := range []struct {
		sid string
		pct float64
	}{{"4685", 50}, {"4725", 30}} {
		h := moFirst(t, moDefs(t, tc.sid), "mp_heal_pct_of_damage")
		if p, _ := effFloat(h.Params, "pct"); p != tc.pct {
			t.Errorf("%s 回蓝比例=%v，desc %v%%", tc.sid, p, tc.pct)
		}
	}

	// 生兆：自损 + 治疗公式（公式 1，不是公式 0）。
	d = moDefs(t, "4745")
	hc := moFirst(t, d, "hp_cost")
	if p, _ := effFloat(hc.Params, "pct"); p != 20 {
		t.Errorf("4745 自损应 20%%，实得 %v", p)
	}
	heal := moFirst(t, d, "heal")
	if fm, _ := effString(heal.Params, "formula"); fm != "#k(iHpMax)*0.12+1926*3/2" {
		t.Errorf("4745 治疗公式=%v，desc 用 0.12*上限", fm)
	}

	// 易灵：消耗法力 + 3x3 回蓝。
	d = moDefs(t, "4755")
	if p, _ := effFloat(moFirst(t, d, "mp_cost").Params, "pct"); p != 20 {
		t.Errorf("4755 应消耗法力 20%%，实得 %v", p)
	}
	rm := moFirst(t, d, "restore_mp")
	if fm, _ := effString(rm.Params, "formula"); fm != "#k(iMpMax)*0.2+3452*3/2" {
		t.Errorf("4755 回蓝公式=%v", fm)
	}

	// 森罗：己方全体梦魇 + 几率。
	b := moFirst(t, moDefs(t, "4835"), "buff")
	tg, _ := b.Params["target"].(map[string]any)
	if tg == nil || tg["side"] != "ally" || tg["selector"] != "all" {
		t.Errorf("4835 应 ally all，实得 %v", tg)
	}
	if fm, _ := effString(b.Params, "hit_chance_formula"); fm == "" {
		t.Error("4835 缺 hit_chance_formula")
	}

	// 高级召梦：清敌全体梦魇 + 己方全体梦魇。
	d = moDefs(t, "5135")
	rmv := moFirst(t, d, "remove_state")
	tgt, _ := rmv.Params["target"].(map[string]any)
	if tgt == nil || tgt["side"] != "enemy" || tgt["selector"] != "all" {
		t.Errorf("5135 清除应为敌方 all，实得 %v", tgt)
	}
	b = moFirst(t, d, "buff")
	tga, _ := b.Params["target"].(map[string]any)
	if tga == nil || tga["side"] != "ally" || tga["selector"] != "all" {
		t.Errorf("5135 加梦魇应为己方 all，实得 %v", tga)
	}
}

// require_caster_state：无梦魇时治疗跳过，有梦魇时生效。
func TestHunRequireCasterState(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{5000, 10000}
	defs := []Effect{{Type: "heal", Params: map[string]any{
		"formula": "1000", "require_caster_state": "梦魇",
		"target": map[string]any{"side": "self", "selector": "single"},
	}}}
	if g := zgRun(t, ctx, "4745", defs...); len(g.Rows) != 0 {
		t.Fatalf("无梦魇时应跳过，实得 %+v", g.Rows)
	}
	ctx.AddState(zgPlayer, &activeState{Key: "梦魇", Turns: 0})
	g := zgRun(t, ctx, "4745", defs...)
	found := false
	for _, r := range g.Rows {
		if r.Target == zgPlayer && r.Kind == "hp" && r.Value == 1000 {
			found = true
		}
	}
	if !found {
		t.Fatalf("有梦魇时应回血 1000，实得 %+v", g.Rows)
	}
}

// mp_cost：消耗法力上限 20%。
func TestHunMPCost(t *testing.T) {
	ctx, src := zgCtx()
	src.mps[zgPlayer] = [2]int32{5000, 5000}
	defs := []Effect{{Type: "mp_cost", Params: map[string]any{"pct": float64(20)}}}
	g := zgRun(t, ctx, "4755", defs...)
	if len(g.Rows) != 1 || g.Rows[0].Kind != "mp" || g.Rows[0].Value != -1000 {
		t.Fatalf("易灵应扣 1000 法力，实得 %+v", g.Rows)
	}
}

// mp_heal_pct_of_damage：按已造成伤害回蓝。
func TestHunMPHealPctOfDamage(t *testing.T) {
	ctx, src := zgCtx()
	src.mps[zgPlayer] = [2]int32{1000, 5000}
	defs := []Effect{
		{Type: "damage", Params: map[string]any{
			"formula": "1000",
			"target":  map[string]any{"side": "enemy", "selector": "single"},
		}},
		{Type: "mp_heal_pct_of_damage", Params: map[string]any{
			"pct":    float64(50),
			"target": map[string]any{"side": "self", "selector": "single"},
		}},
	}
	env := zgEnv("4725")
	env.CmdForce, env.CmdOrder = 2, 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("效果流失败: %v", err)
	}
	var mp int32
	for _, r := range g.Rows {
		if r.Target == zgPlayer && r.Kind == "mp" {
			mp = r.Value
		}
	}
	if mp != 500 {
		t.Fatalf("应回蓝 500（伤害1000×50%%），实得 %d", mp)
	}
}

// 惊梦：清除隐身并发 51。
func TestHunJingmengReveal(t *testing.T) {
	ctx, _ := zgCtx()
	ctx.AddState(zgE1, &activeState{Key: "隐身", Turns: 2, Traits: []string{"untargetable"}})
	ctx.SetFlag(zgE1, FlagUntargetable)
	defs := []Effect{{Type: "reveal", Params: map[string]any{
		"target": map[string]any{"side": "enemy", "selector": "single", "allow_sealed": true},
	}}}
	env := zgEnv("5125")
	env.CmdForce, env.CmdOrder = 2, 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("惊梦效果流失败: %v", err)
	}
	if ctx.HasState(zgE1, "隐身") {
		t.Fatal("惊梦应破除隐身")
	}
}
