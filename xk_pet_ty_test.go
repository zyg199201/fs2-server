package fs2server

// xk_pet_ty_test.go —— 通用灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=通用，54 组）。
// 原则：属性走 stat_mod（技囊类带 require_skill_lib_min），受击触发走
// trigger on=attacked + cond=physical/magic，法力抵伤走 mp_shield_* 参数。

import (
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

func TestTYPassiveStatMods(t *testing.T) {
	want := map[string]string{
		"15": "iHpMax", "25": "iHpMax", "35": "iMpMax", "45": "iMpMax",
		"55": "iAttack", "65": "iAttack", "75": "iSpeed", "85": "iSpeed",
		"95": "iDefence", "105": "iDefence",
		"115": "iQiangdi", "125": "iQiangdi", "135": "iQiangshui", "145": "iQiangshui",
		"155": "iQiangfeng", "165": "iQiangfeng", "175": "iQianghuo", "185": "iQianghuo",
		"255": "iWuliPofang", "265": "iWuliPofang", "275": "iWuliMianyi", "285": "iWuliMianyi",
		"335": "iFashuChuantou", "345": "iFashuChuantou", "355": "iFashuKangxing", "365": "iFashuKangxing",
	}
	for sid, attr := range want {
		d := moFirst(t, moDefs(t, sid), "stat_mod")
		if got, _ := effString(d.Params, "attr"); got != attr {
			t.Errorf("%s attr=%v，应 %s", sid, got, attr)
		}
		if fm, _ := effString(d.Params, "formula"); fm == "" {
			if _, ok := effFloat(d.Params, "value"); !ok {
				t.Errorf("%s 缺 formula/value", sid)
			}
		}
	}
	// 正脉：四抗数组 + MAX4 公式。
	for _, sid := range []string{"195", "205"} {
		d := moFirst(t, moDefs(t, sid), "stat_mod")
		if attrs := moAttrList(d.Params); len(attrs) != 4 {
			t.Errorf("%s 应四项抗性，实得 %v", sid, attrs)
		}
		if fm, _ := effString(d.Params, "formula"); !strings.Contains(fm, "MAX4") ||
			!strings.Contains(fm, "iKangdi") || !strings.Contains(fm, "iKangshui") {
			t.Errorf("%s 公式应含 MAX4 四抗：%s", sid, fm)
		}
	}
}

func TestTYJinangStatMods(t *testing.T) {
	cases := map[string]struct {
		attr string
		val  int
	}{
		"436": {"iAttack", 3359},
		"456": {"iHpMax", 16053},
		"466": {"iSpeed", 369},
	}
	for sid, tc := range cases {
		found := false
		for _, d := range moDefs(t, sid) {
			if d.Type != "stat_mod" {
				continue
			}
			// 2026-12-15：收集奖励的门槛改由 SummonCollectRewardSkills 按
			// NEED(iRace)(n) 选档，stat_mod 上不再挂固定 require_skill_lib_min。
			if a, _ := effString(d.Params, "attr"); a == tc.attr {
				if v, _ := effFloat(d.Params, "value"); int(v) != tc.val {
					t.Errorf("%s %s 应 %d，实得 %v", sid, tc.attr, tc.val, v)
				}
				found = true
			}
		}
		if !found {
			t.Errorf("%s 缺 stat_mod %s", sid, tc.attr)
		}
	}
	// 446 四系强法。
	found := false
	for _, d := range moDefs(t, "446") {
		if d.Type == "stat_mod" {
			if attrs := moAttrList(d.Params); len(attrs) == 4 {
				found = true
			}
		}
	}
	if !found {
		t.Error("446 应有四系强法 stat_mod")
	}
}

func TestTYIronWallAndDaogu(t *testing.T) {
	tie := moDefs(t, "475")
	tr := moFirst(t, tie, "trigger")
	if on, _ := effString(tr.Params, "on"); on != "attacked" {
		t.Errorf("475 应 on=attacked，实得 %v", on)
	}
	if cond, _ := effString(tr.Params, "cond"); cond != "physical" {
		t.Errorf("475 应 cond=physical，实得 %v", cond)
	}
	td := parseTriggerDef(*tr, "475")
	if td == nil || len(td.Effect) != 2 {
		t.Fatal("475 触发器应含互斥清除 + 防御 buff 两段")
	}
	b := td.Effect[1]
	if p, _ := effFloat(b.Params, "pct"); p != 900 {
		t.Errorf("475 防御应 +900%%（×10），实得 %v", p)
	}

	dao := moDefs(t, "485")
	tr = moFirst(t, dao, "trigger")
	if cond, _ := effString(tr.Params, "cond"); cond != "magic" {
		t.Errorf("485 应 cond=magic，实得 %v", cond)
	}
	td = parseTriggerDef(*tr, "485")
	if td == nil || len(td.Effect) != 2 {
		t.Fatal("485 触发器应含互斥清除 + 法抗 buff 两段")
	}
	if attrs := moAttrList(td.Effect[1].Params); len(attrs) != 4 {
		t.Errorf("485 法抗应四系数组，实得 %v", attrs)
	}
}

func TestTYHualingMPShield(t *testing.T) {
	defs := moDefs(t, "545")
	tr := moFirst(t, defs, "trigger")
	td := parseTriggerDef(*tr, "545")
	if td == nil || len(td.Effect) == 0 {
		t.Fatal("545 缺 trigger effects")
	}
	b := td.Effect[0]
	if r := zgInt(t, b.Params, "mp_shield_ratio"); r != 2 {
		t.Errorf("545 法力抵伤比例应 2，实得 %d", r)
	}
	if f := zgInt(t, b.Params, "mp_shield_floor_pct"); f != 20 {
		t.Errorf("545 法力下限应 20%%，实得 %d", f)
	}
	if fm, _ := effString(b.Params, "mp_shield_chance_formula"); fm == "" {
		t.Error("545 缺受击几率公式")
	}

	// 行为：500/1000 法力、下限 20% → 可用 300 法力；400 伤害全额抵掉（耗 200 蓝）。
	mpRow := func(g *ActionGroup) int32 {
		for i := len(g.Rows) - 1; i >= 0; i-- {
			if g.Rows[i].Kind == "mp" {
				return g.Rows[i].Value
			}
		}
		return 0
	}
	ctx := trigCtxMaster(t)
	ctx.AddState(2, &activeState{Key: "化灵", Params: map[string]any{
		"mp_shield_ratio": float64(2), "mp_shield_floor_pct": float64(20),
		"__mp_shield_chance": float64(100),
	}})
	e := &engine{ctx: ctx, g: &ActionGroup{}}
	if cover := e.applyMPShield(2, 400); cover != 400 {
		t.Errorf("400 伤害应由法力全额抵扣，实得 cover=%d", cover)
	}
	if v := mpRow(e.g); v != -200 {
		t.Errorf("400/2 应耗 200 法力，实得 %d", v)
	}
	// 新上下文测上限：1500 伤害只能抵 300 法力 ×2 = 600。
	ctx2 := trigCtxMaster(t)
	ctx2.AddState(2, &activeState{Key: "化灵", Params: map[string]any{
		"mp_shield_ratio": float64(2), "mp_shield_floor_pct": float64(20),
		"__mp_shield_chance": float64(100),
	}})
	e2 := &engine{ctx: ctx2, g: &ActionGroup{}}
	if cover := e2.applyMPShield(2, 1500); cover != 600 {
		t.Errorf("法力不足时应只抵 600，实得 %d", cover)
	}
	if v := mpRow(e2.g); v != -300 {
		t.Errorf("法力应只耗到下限 300，实得 %d", v)
	}
}

func TestTYActiveNeed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	for _, sid := range []string{"395", "405", "415", "425", "505", "515", "525", "535"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		if info.Passive {
			t.Errorf("%s 主动技不应 passive", sid)
		}
		if info.Need == "" || data.CostExpr(sid) == "" {
			t.Errorf("%s 缺耗蓝声明/CostExpr", sid)
		}
	}
}
