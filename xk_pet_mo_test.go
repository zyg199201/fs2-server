package fs2server

// xk_pet_mo_test.go —— 魔族灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=魔，33 组）。
// 原则：全部数据驱动——属性走 stat_mod，自损/转血走通用原语，trait 由数据声明。
// 复用 xk_111_113_test.go 的 zg* 辅助（同包）。

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

func moDefs(t *testing.T, top string) []Effect {
	t.Helper()
	return zgDefs(t, top)
}

func moFirst(t *testing.T, defs []Effect, typ string) *Effect {
	t.Helper()
	for i := range defs {
		if defs[i].Type == typ {
			return &defs[i]
		}
	}
	t.Fatalf("缺 %s 声明", typ)
	return nil
}

func moAttrList(p map[string]any) []string {
	var out []string
	switch v := p["attr"].(type) {
	case string:
		out = append(out, v)
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestMoActiveCDAndNeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	want := map[string]int{
		"1715": 2, "1725": 2, "1735": 2, "1745": 2, "1755": 2,
		"1765": 3, "1785": 3, "1875": 2, "1885": 2, "1895": 2,
		"1905": 2, "1915": 3, "1925": 3, "2015": 5,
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
	// 耗蓝型必须可解析；自损型（毁劫/沸血/焚魄）need=0 不要求。
	for _, sid := range []string{"1735", "1765", "1785", "1875", "1885", "1915"} {
		if data.ByID[sid].Need == "" || data.CostExpr(sid) == "" {
			t.Errorf("%s 缺耗蓝声明/CostExpr", sid)
		}
	}
}

func TestMoDataGuards(t *testing.T) {
	// 属性型 stat_mod：凝血（气血上限+公式、法力-40%）。
	d := moDefs(t, "1615")
	if len(d) != 2 {
		t.Fatalf("1615 应 2 条 stat_mod，实得 %d", len(d))
	}
	if attrs := moAttrList(d[0].Params); len(attrs) != 1 || attrs[0] != "iHpMax" {
		t.Errorf("1615 第一条应 iHpMax，实得 %v", d[0].Params["attr"])
	}
	if fm, _ := effString(d[0].Params, "formula"); fm == "" {
		t.Error("1615 气血上限缺 formula")
	}
	if p, _ := effFloat(d[1].Params, "pct"); p != -40 {
		t.Errorf("1615 法力上限应 -40%%，实得 %v", p)
	}

	// 魔相：气血上限按防御公式。
	if fm, _ := effString(moFirst(t, moDefs(t, "1625"), "stat_mod").Params, "formula"); fm == "" {
		t.Error("1625 魔相缺 formula")
	}

	// 血魔之躯（低）：防御 +50%。
	if p, _ := effFloat(moFirst(t, moDefs(t, "1641"), "stat_mod").Params, "pct"); p != 50 {
		t.Errorf("1641 防御应 +50%%，实得 %v", p)
	}

	// 狂骨：攻击公式 + 四系抗法 -30% / -702。
	d = moDefs(t, "1655")
	if len(d) != 3 {
		t.Fatalf("1655 应 3 条 stat_mod，实得 %d", len(d))
	}
	if attrs := moAttrList(d[1].Params); len(attrs) != 4 {
		t.Errorf("1655 抗法应四系，实得 %v", d[1].Params["attr"])
	}
	if p, _ := effFloat(d[1].Params, "pct"); p != -30 {
		t.Errorf("1655 抗法应 -30%%，实得 %v", p)
	}
	if v, _ := effFloat(d[2].Params, "value"); v != -702 {
		t.Errorf("1655 抗法应再 -702，实得 %v", v)
	}

	// 怒焰：强火公式。
	if fm, _ := effString(moFirst(t, moDefs(t, "1845"), "stat_mod").Params, "formula"); fm == "" {
		t.Error("1845 怒焰缺 formula")
	}

	// 醉生：受治疗降低走 heal_down_pct（不是 attr heal_rate）。
	d = moDefs(t, "1735")
	deb := moFirst(t, d, "debuff")
	if _, ok := deb.Params["attr"]; ok {
		t.Error("1735 醉生不应再用 attr heal_rate")
	}
	// 满级 50% 由权威公式 0.5^(境界-5)*50 在施法时求值，引擎不再吃固定值
	if f, _ := effString(deb.Params, "heal_down_pct_formula"); f != "0.5^(#k(iJingjie)-5)*50" {
		t.Errorf("1735 醉生应按权威 desc 声明 heal_down_pct_formula，实得 %q", f)
	}

	// 裁决：span by=random 且 hi 公式存在。
	dm := moFirst(t, moDefs(t, "1785"), "damage")
	span, _ := dm.Params["span"].(map[string]any)
	if span == nil || span["by"] != "random" {
		t.Errorf("1785 裁决应 span by=random，实得 %v", dm.Params["span"])
	}
	if fm, _ := effString(span, "hi_formula"); fm == "" {
		t.Error("1785 缺 hi_formula")
	}

	// 火瀑：3*1 fanwei8。
	for _, sid := range []string{"1875", "1885"} {
		tg, _ := moFirst(t, moDefs(t, sid), "damage").Params["target"].(map[string]any)
		if tg == nil || tg["fanwei"] != "fanwei8" {
			t.Errorf("%s 火瀑应 fanwei8，实得 %v", sid, tg)
		}
	}

	// 毁劫/沸血/焚魄：自损 hp_cost。
	for _, tc := range []struct {
		sid string
		pct float64
	}{{"1715", 35}, {"1725", 50}, {"1745", 30}, {"1755", 30}, {"1895", 30}, {"1905", 30}} {
		hc := moFirst(t, moDefs(t, tc.sid), "hp_cost")
		if p, _ := effFloat(hc.Params, "pct"); p != tc.pct {
			t.Errorf("%s hp_cost pct=%v，desc 消耗 %v%%", tc.sid, p, tc.pct)
		}
	}

	// 幻血：mp_to_hp。
	if fm, _ := effString(moFirst(t, moDefs(t, "1925"), "mp_to_hp").Params, "max_formula"); fm == "" {
		t.Error("1925 幻血缺 max_formula")
	}

	// 血影/业火：下一次沸血/焚魄不耗血。
	for _, sid := range []string{"1765", "1915"} {
		found := false
		for _, e := range moDefs(t, sid) {
			if zgHasTrait(e.Params, "free_cost_next") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 应声明 traits=free_cost_next", sid)
		}
	}

	// 魔将：攻击最高（by=iAttack）+ 禁物理。
	for _, sid := range []string{"1975", "1985"} {
		trig := moFirst(t, moDefs(t, sid), "trigger")
		td := parseTriggerDef(*trig, sid)
		if td == nil || len(td.Effect) == 0 {
			t.Fatalf("%s 触发解析失败", sid)
		}
		ef := td.Effect[0]
		tg, _ := ef.Params["target"].(map[string]any)
		if tg == nil || tg["by"] != "iAttack" {
			t.Errorf("%s 魔将应按 iAttack 排序，实得 %v", sid, tg)
		}
		if !zgHasTrait(ef.Params, "no_physical_skill") {
			t.Errorf("%s 魔将应带 traits=no_physical_skill", sid)
		}
	}
}

// 自损：气血上限 35% 直接扣血。
func TestMoHPCost(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{10000, 10000}
	defs := []Effect{{Type: "hp_cost", Params: map[string]any{"pct": float64(35)}}}
	g := zgRun(t, ctx, "1715", defs...)
	found := false
	for _, r := range g.Rows {
		if r.Target == zgPlayer && r.Kind == "hp" && r.Value == -3500 {
			found = true
		}
	}
	if !found {
		t.Fatalf("毁劫应自损 3500，实得 %+v", g.Rows)
	}
}

// 血影/业火：free_cost_next 状态使下一次自损归零并被消耗。
func TestMoFreeCostNext(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{10000, 10000}
	ctx.AddState(zgPlayer, &activeState{Key: "血影", Turns: 3, Traits: []string{"free_cost_next"}})
	defs := []Effect{{Type: "hp_cost", Params: map[string]any{"pct": float64(30)}}}
	g := zgRun(t, ctx, "1745", defs...)
	if len(g.Rows) != 0 {
		t.Fatalf("free_cost_next 应免去自损，实得 %+v", g.Rows)
	}
	if ctx.HasState(zgPlayer, "血影") {
		t.Fatal("free_cost_next 触发后状态应被消耗")
	}
}

// 幻血：MP 1:1 转气血，受上限与 max_formula 约束。
func TestMoMPToHP(t *testing.T) {
	ctx, src := zgCtx()
	src.hps[zgPlayer] = [2]int32{5000, 10000}
	src.mps[zgPlayer] = [2]int32{5000, 5000}
	defs := []Effect{{Type: "mp_to_hp", Params: map[string]any{"max_formula": "3000"}}}
	g := zgRun(t, ctx, "1925", defs...)
	var mp, hp int32
	for _, r := range g.Rows {
		if r.Target == zgPlayer && r.Kind == "mp" {
			mp = r.Value
		}
		if r.Target == zgPlayer && r.Kind == "hp" {
			hp = r.Value
		}
	}
	if mp != -3000 || hp != 3000 {
		t.Fatalf("幻血应扣 3000 蓝回 3000 血，实得 mp=%d hp=%d", mp, hp)
	}
}

// 裁决：随机区间落在 [lo,hi]。
func TestMoJuecaiRandomSpan(t *testing.T) {
	ctx, _ := zgCtx()
	env := zgEnv("1785")
	seen := map[int64]bool{}
	for i := 0; i < 200; i++ {
		v, err := spanValue(ctx, env, "random", zgE1, 100, 140)
		if err != nil {
			t.Fatalf("random span 失败: %v", err)
		}
		if v < 100 || v > 140 {
			t.Fatalf("random span 越界: %d", v)
		}
		seen[v] = true
	}
	if len(seen) < 10 {
		t.Fatalf("random span 应有多样取值，实得 %v", seen)
	}
}
