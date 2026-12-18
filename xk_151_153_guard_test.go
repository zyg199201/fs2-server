package fs2server

// xk_151_153_guard_test.go —— 玉虚宫 151/152/153 保真修复守卫（2026-12-03）
//
// 覆盖本轮已落地的数据修复：火种挂载/状态键、妙法莲华自身解控、
// 烽火对火种增伤、法天象地/显圣真身刷新、金光神盾自身目标、
// 金刚指/怒雷指/神目嘲讽与属性降值、急脉缓灸净化、金仙阵增益。
// 断言全部以 info_skill_config.lua.dec 的 desc 为基准（不迎合旧实现）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func vxLevels(group string) []string {
	out := []string{}
	for sid := range LoadSkillDataForTest().ByID {
		if len(sid) == 7 && sid[:6] == group {
			out = append(out, sid)
		}
	}
	return out
}

// LoadSkillDataForTest 读真实技能表（失败即 Fatal，测试文件内自用）。
func LoadSkillDataForTest() *skillpkg.SkillDataFile {
	d, err := skillpkg.LoadSkillData()
	if err != nil {
		panic(err)
	}
	return d
}

func vxDefs(t *testing.T, sid string) []skillpkg.EffectDef {
	t.Helper()
	e := LoadSkillDataForTest().ByID[sid]
	if e == nil {
		t.Fatalf("%s 不在 skills_data.json", sid)
	}
	if len(e.EffectDefs) == 0 {
		t.Fatalf("%s 缺 effect_defs", sid)
	}
	return e.EffectDefs
}

func vxFindDef(defs []skillpkg.EffectDef, typ, state string) *skillpkg.EffectDef {
	for i := range defs {
		if defs[i].Type != typ {
			continue
		}
		if state == "" {
			return &defs[i]
		}
		if s, _ := defs[i].Params["state"].(string); s == state {
			return &defs[i]
		}
	}
	return nil
}

func vxInt(p map[string]any, k string) (int32, bool) {
	switch v := p[k].(type) {
	case float64:
		return int32(v), true
	case int:
		return int32(v), true
	}
	return 0, false
}

func vxBool(p map[string]any, k string) bool {
	b, _ := p[k].(bool)
	return b
}

// 151030 万里长焚：伤害 + 留下火种（151020 desc「持续5回合」）。
func TestVX151_WanliChangfen_LeavesHuozhong(t *testing.T) {
	ids := vxLevels("151030")
	if len(ids) != 5 {
		t.Fatalf("151030 应有 5 级，实得 %d", len(ids))
	}
	for _, sid := range ids {
		defs := vxDefs(t, sid)
		if vxFindDef(defs, "damage", "") == nil {
			t.Errorf("%s 缺 damage", sid)
		}
		d := vxFindDef(defs, "debuff", "火种")
		if d == nil {
			t.Errorf("%s 缺 debuff 火种（desc「且留下火种」）", sid)
			continue
		}
		if n, _ := vxInt(d.Params, "turns"); n != 4 {
			t.Errorf("%s 火种 turns 应 4（客户端 desc「持续 4 回合」），实得 %d", sid, n)
		}
	}
}

// 151040 电光石火：火种状态用中文键，wire 仍 huozhong；暴击等级加成 60/120/190/280/360。
func TestVX151_Dianguang_HuozhongKey(t *testing.T) {
	critVals := []int{60, 120, 190, 280, 360}
	for _, sid := range vxLevels("151040") {
		defs := vxDefs(t, sid)
		if vxFindDef(defs, "debuff", "火种") == nil {
			t.Errorf("%s 缺 state=火种", sid)
		}
		if vxFindDef(defs, "debuff", "huozhong") != nil {
			t.Errorf("%s 仍用英文键 huozhong（引擎逻辑闸认中文）", sid)
		}
		d := vxFindDef(defs, "damage", "")
		if d == nil {
			t.Errorf("%s 缺 damage", sid)
			continue
		}
		want := critVals[int(sid[len(sid)-1]-'1')]
		if got, _ := vxInt(d.Params, "crit_bonus"); got != int32(want) {
			t.Errorf("%s crit_bonus 应 %d，实得 %d", sid, want, got)
		}
	}
	if wire, ok := config.StatusWireKey("火种"); !ok || wire != "huozhong" {
		t.Fatalf("火种 wire 映射应 huozhong，实得 %q ok=%v", wire, ok)
	}
}

// 151090 夜焰：法力伤害 + 回复此次伤害双倍法力（不扣血）。
func TestVX151_Yeyan_MPDamage(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQianghuo": 1000, "iHpMax": 12000, "iMpMax": 5000},
			900001: {"iHpMax": 10000, "iMpMax": 5000},
		},
		hps:    map[int32][2]int32{100001: {12000, 12000}, 900001: {10000, 10000}},
		mps:    map[int32][2]int32{100001: {1500, 5000}, 900001: {3000, 5000}},
		skills: map[int32][]uint32{100001: {1510901}},
	})
	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1510901", Force: 2, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	var mpLoss, mpGain, hpRows int32
	for _, rg := range plans[0].Groups {
		for _, r := range rg.Rows {
			switch r.Kind {
			case "mp":
				if r.Target == 900001 && r.Value < 0 {
					mpLoss += -r.Value
				}
				if r.Target == 100001 && r.Value > 0 {
					mpGain += r.Value
				}
			case "hp":
				hpRows++
			}
		}
	}
	// (1000+340)*0.8 = 1072；回蓝 = 1072*2 = 2144。
	if mpLoss != 1072 {
		t.Errorf("夜焰应扣目标法力 1072，实得 %d", mpLoss)
	}
	if mpGain != 2144 {
		t.Errorf("夜焰应回复自身法力 2144，实得 %d", mpGain)
	}
	if hpRows != 0 {
		t.Errorf("法力伤害不应产生血量行，实得 %d 条", hpRows)
	}
}

// 152010 日月逆行：给自己挂 2 回合转嫁状态（记录目标与上限），受伤转给目标。
func TestVX152_Riyue_Transfer(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	attrs := map[string]uint64{"iQiangdi": 1000, "iHpMax": 12000, "iMpMax": 3000}
	ctx.SetSource(&stubUnitSource{
		attrs:  map[int32]map[string]uint64{100001: attrs, 900001: {"iHpMax": 10000}},
		hps:    map[int32][2]int32{100001: {12000, 12000}, 900001: {10000, 10000}},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1520101}},
	})
	if _, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1520101", Force: 2, Order: 13}, ""); err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	// 2026-12-03：承伤者挂「日月逆行技能」（riyuenixing_self，账本），
	// 被转嫁敌人挂「日月逆行」（riyuenixing，纯标记）。
	st := ctx.FindState(100001, "日月逆行技能")
	if st == nil || st.Turns != 2 {
		t.Fatalf("施法者应挂 2 回合「日月逆行技能」，实得 %+v", st)
	}
	if mark := ctx.FindState(900001, "日月逆行"); mark == nil || mark.Turns != 2 {
		t.Fatalf("被转嫁目标应挂 2 回合「日月逆行」标记，实得 %+v", mark)
	}
	if mark := ctx.FindState(900001, "日月逆行"); mark != nil && mark.Params != nil {
		if _, ok := stateParamFloat(mark.Params, "__transfer_to"); ok {
			t.Error("敌人身上的「日月逆行」标记不应带转嫁参数（否则敌人受伤会再次转嫁）")
		}
	}
	if to, ok := stateParamFloat(st.Params, "__transfer_to"); !ok || int32(to) != 900001 {
		t.Fatalf("转嫁目标应 900001，实得 %v", st.Params["__transfer_to"])
	}
	// (1000+340)*3.33 = 4462.2 → 4462。
	if left, ok := stateParamFloat(st.Params, "__transfer_left"); !ok || int64(left) != 4462 {
		t.Fatalf("转嫁上限应 4462，实得 %v", st.Params["__transfer_left"])
	}
	// 受伤 100：转嫁目标吃 100，自己不掉血。
	g := &ActionGroup{}
	eng := &engine{ctx: ctx, g: g, env: &EffectEnv{Caster: 100001, SkillID: "1520101",
		Scope: copyScope(attrs)}}
	eng.emitDamage(100001, 100, true)
	var toEnemy, toSelf int32
	for _, r := range g.Rows {
		if r.Kind != "hp" || r.Value >= 0 {
			continue
		}
		if r.Target == 900001 {
			toEnemy += -r.Value
		}
		if r.Target == 100001 {
			toSelf += -r.Value
		}
	}
	if toEnemy != 100 || toSelf != 0 {
		t.Errorf("转嫁后目标应吃 100/自身 0，实得 enemy=%d self=%d", toEnemy, toSelf)
	}
}

// 152040 金光神盾：3 回合到期 + 消失回吸收量 50%。
func TestVX152_Shield_EndHealData(t *testing.T) {
	for _, sid := range vxLevels("152040") {
		d := vxFindDef(vxDefs(t, sid), "shield", "")
		if d == nil {
			t.Errorf("%s 缺 shield", sid)
			continue
		}
		if n, _ := vxInt(d.Params, "turns"); n != 3 {
			t.Errorf("%s 盾 turns 应 3，实得 %d", sid, n)
		}
		if n, _ := vxInt(d.Params, "heal_pct_on_end"); n != 50 {
			t.Errorf("%s heal_pct_on_end 应 50，实得 %d", sid, n)
		}
	}
}

// 151060 妙法莲华：target=self + 脱离控制（purge cannot_act）+ 回蓝。
func TestVX151_Miaofa_SelfPurge(t *testing.T) {
	for _, sid := range vxLevels("151060") {
		e := LoadSkillDataForTest().ByID[sid]
		if side, _ := e.Target["side"].(string); side != "self" {
			t.Errorf("%s target.side 应 self（客户端 TARGET_SIDE_SELF），实得 %q", sid, side)
		}
		defs := vxDefs(t, sid)
		p := vxFindDef(defs, "purge", "")
		if p == nil {
			t.Errorf("%s 缺 purge（desc「脱离控制」）", sid)
		} else if tr, _ := p.Params["only_trait"].(string); tr != "cannot_act" {
			t.Errorf("%s purge.only_trait 应 cannot_act，实得 %q", sid, tr)
		}
		if vxFindDef(defs, "restore_mp", "") == nil {
			t.Errorf("%s 缺 restore_mp", sid)
		}
	}
}

// 151070 烽火：对中火种目标伤害 ×1.3。
func TestVX151_Fenghuo_BonusVsHuozhong(t *testing.T) {
	for _, sid := range vxLevels("151070") {
		dmg := vxFindDef(vxDefs(t, sid), "damage", "")
		if dmg == nil {
			t.Errorf("%s 缺 damage", sid)
			continue
		}
		b, _ := dmg.Params["bonus"].(map[string]any)
		if b == nil {
			t.Errorf("%s 缺 bonus（desc「对中火种的目标伤害提高30%%」）", sid)
			continue
		}
		m, _ := b["multiply"].(float64)
		if m != 1.3 {
			t.Errorf("%s bonus.multiply 应 1.3，实得 %v", sid, b["multiply"])
		}
		when, _ := b["when"].(map[string]any)
		if when == nil {
			t.Errorf("%s bonus.when 缺失", sid)
			continue
		}
		if st, _ := when["target_has_state"].(string); st != "火种" {
			t.Errorf("%s bonus.when.target_has_state 应 火种，实得 %q", sid, st)
		}
	}
}

// 152020 法天象地：敌方全体刷新 金刚指/怒雷指/神目 4 回合。
func TestVX152_Fatianxiangdi_RefreshAll(t *testing.T) {
	e := LoadSkillDataForTest().ByID["1520201"]
	if e == nil {
		t.Fatal("1520201 缺失")
	}
	if side, _ := e.Target["side"].(string); side != "enemy" {
		t.Fatalf("1520201 target.side 应 enemy，实得 %q", side)
	}
	if sel, _ := e.Target["selector"].(string); sel != "all" {
		t.Fatalf("1520201 target.selector 应 all，实得 %q", sel)
	}
	r := vxFindDef(vxDefs(t, "1520201"), "refresh", "")
	if r == nil {
		t.Fatal("1520201 缺 refresh")
	}
	want := map[string]bool{"金刚指": true, "怒雷指": true, "神目": true}
	arr, _ := r.Params["states"].([]any)
	if len(arr) != 3 {
		t.Fatalf("refresh.states 应 3 个，实得 %v", r.Params["states"])
	}
	for _, x := range arr {
		if s, _ := x.(string); !want[s] {
			t.Errorf("refresh 多余状态 %q", s)
		}
	}
	if n, _ := vxInt(r.Params, "turns"); n != 4 {
		t.Errorf("refresh.turns 应 4，实得 %d", n)
	}
}

// 152030 显圣真身：刷新三状态 + 自身受治疗 +50% 2 回合。
func TestVX152_Xiansheng_RefreshAndHealBonus(t *testing.T) {
	defs := vxDefs(t, "1520301")
	if vxFindDef(defs, "refresh", "") == nil {
		t.Fatal("1520301 缺 refresh")
	}
	b := vxFindDef(defs, "buff", "显圣真身")
	if b == nil {
		t.Fatal("1520301 缺 buff 显圣真身（desc「受到的治疗量提高50%%」）")
	}
	if n, _ := vxInt(b.Params, "heal_bonus_pct"); n != 50 {
		t.Errorf("heal_bonus_pct 应 50，实得 %v", b.Params["heal_bonus_pct"])
	}
	if n, _ := vxInt(b.Params, "turns"); n != 2 {
		t.Errorf("turns 应 2，实得 %d", n)
	}
	tgt, _ := b.Params["target"].(map[string]any)
	if tgt == nil {
		t.Fatal("buff 应显式 target=self")
	}
	if side, _ := tgt["side"].(string); side != "self" {
		t.Errorf("buff.target.side 应 self，实得 %q", side)
	}
}

// 152040 金光神盾：自身目标（原缺 target 会落到敌方单体）。
func TestVX152_Jinguang_SelfTarget(t *testing.T) {
	for _, sid := range vxLevels("152040") {
		e := LoadSkillDataForTest().ByID[sid]
		side, _ := e.Target["side"].(string)
		if side != "self" {
			t.Errorf("%s target.side 应 self（客户端 TARGET_SIDE_SELF），实得 %q", sid, side)
		}
	}
}

// 152050/152080/152090：具名嘲讽状态 + 属性降值/破隐。
func TestVX152_TauntStates(t *testing.T) {
	cases := []struct {
		group string
		state string
		attrs []string
	}{
		{"152050", "金刚指", []string{"iAttack"}},
		{"152080", "怒雷指", []string{"iQiangdi", "iQiangshui", "iQiangfeng", "iQianghuo"}},
		{"152090", "神目", nil},
	}
	for _, c := range cases {
		for _, sid := range vxLevels(c.group) {
			defs := vxDefs(t, sid)
			tn := vxFindDef(defs, "taunt", c.state)
			if tn == nil {
				t.Errorf("%s 缺 taunt state=%s", sid, c.state)
				continue
			}
			if n, _ := vxInt(tn.Params, "turns"); n != 4 {
				t.Errorf("%s taunt.turns 应 4（bout_last=4），实得 %d", sid, n)
			}
			if len(c.attrs) == 0 {
				continue
			}
			if !vxBool(tn.Params, "attr_negative") {
				t.Errorf("%s taunt 应 attr_negative（desc「降低」）", sid)
			}
			var got []string
			switch av := tn.Params["attr"].(type) {
			case string:
				got = []string{av}
			case []any:
				for _, x := range av {
					if s, ok := x.(string); ok {
						got = append(got, s)
					}
				}
			}
			if len(got) != len(c.attrs) {
				t.Errorf("%s taunt.attr 应 %v，实得 %v", sid, c.attrs, got)
				continue
			}
			for i := range c.attrs {
				if got[i] != c.attrs[i] {
					t.Errorf("%s taunt.attr[%d] 应 %s，实得 %s", sid, i, c.attrs[i], got[i])
				}
			}
		}
	}
	// 神目：范围伤害 + 破隐 + 嘲讽三件套。
	for _, sid := range vxLevels("152090") {
		defs := vxDefs(t, sid)
		if vxFindDef(defs, "damage", "") == nil {
			t.Errorf("%s 缺 damage", sid)
		}
		if vxFindDef(defs, "reveal", "") == nil {
			t.Errorf("%s 缺 reveal（desc「破除范围内的隐身状态」）", sid)
		}
	}
}

// 153120 急脉缓灸：解除 9 类状态（不得再挂 debuff），目标为己方单体。
func TestVX153_Jimaijiu_Dispel(t *testing.T) {
	e := LoadSkillDataForTest().ByID["1531201"]
	if e == nil {
		t.Fatal("1531201 缺失")
	}
	if side, _ := e.Target["side"].(string); side != "ally" {
		t.Fatalf("1531201 target.side 应 ally（客户端 OWNER_TEAM），实得 %q", side)
	}
	defs := vxDefs(t, "1531201")
	d := vxFindDef(defs, "dispel", "")
	if d == nil {
		t.Fatal("1531201 缺 dispel")
	}
	if vxFindDef(defs, "debuff", "") != nil {
		t.Error("1531201 不应再有 debuff（原实现方向相反）")
	}
	arr, _ := d.Params["states"].([]any)
	got := map[string]bool{}
	for _, x := range arr {
		if s, ok := x.(string); ok {
			got[s] = true
		}
	}
	for _, s := range []string{"破胆", "中邪", "封印", "迟缓", "复归无物", "残废", "失魂"} {
		if !got[s] {
			t.Errorf("dispel 缺状态 %s", s)
		}
	}
}

// 153130 金仙阵：己方范围 5 回合，五属性同值（回归，确认未受本轮改动影响）。
func TestVX153_Jinxianzhen_Buff(t *testing.T) {
	for _, sid := range vxLevels("153130") {
		b := vxFindDef(vxDefs(t, sid), "buff", "jinxianzhen")
		if b == nil {
			t.Errorf("%s 缺 buff jinxianzhen", sid)
			continue
		}
		if n, _ := vxInt(b.Params, "turns"); n != 5 {
			t.Errorf("%s turns 应 5，实得 %d", sid, n)
		}
		arr, _ := b.Params["attr"].([]any)
		if len(arr) != 5 {
			t.Errorf("%s attr 应 5 项，实得 %v", sid, b.Params["attr"])
		}
	}
}

// 行为守卫：1520501 金刚指走真实效果流，嘲讽标记 + 攻击降低 + 15 行。
func TestVX152_Jingangzhi_ResolveBehavior(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8) // 施法者
	ctx.RegisterAt(900001, UnitHero, 2, 8) // 敌方目标
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangdi": 1000, "iHpMax": 12000, "iMpMax": 3000},
			900001: {"iAttack": 2000, "iHpMax": 12000},
		},
		hps: map[int32][2]int32{
			100001: {12000, 12000},
			900001: {12000, 12000},
		},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1520501}},
	})

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1520501", Force: 2, Order: 8}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if len(plans) != 1 || len(plans[0].Groups) != 1 {
		t.Fatalf("应 1 组 CastPlan，实得 %+v", plans)
	}
	g := plans[0].Groups[0]

	// ① 服务端状态：金刚指 4 回合，攻击降值 = -((1000+111)*0.2) = -222。
	st := ctx.FindState(900001, "金刚指")
	if st == nil || st.Turns != 4 {
		t.Fatalf("目标应登记 金刚指 4 回合，实得 %+v", st)
	}
	if v, ok := st.Attrs["iAttack"]; !ok || v != -222 {
		t.Errorf("金刚指 iAttack 应 -222，实得 %d (ok=%v)", v, ok)
	}
	// ② 嘲讽关系与标记。
	if by, ok := ctx.TauntBy(900001); !ok || by != 100001 {
		t.Errorf("目标应被 100001 嘲讽，实得 %d ok=%v", by, ok)
	}
	if !ctx.HasFlag(900001, FlagTaunted) {
		t.Error("目标应置 FlagTaunted")
	}
	// ③ 客户端行：50 jingangzhi 4 回合 + 15 iAttack=-222。
	addonOK := false
	for _, a := range g.Addons {
		if a.Target == 900001 && a.Key == "jingangzhi" && !a.Clear &&
			a.Bout != nil && *a.Bout == 4 {
			addonOK = true
		}
	}
	if !addonOK {
		t.Errorf("应发 50 jingangzhi,4 行，实得 %+v", g.Addons)
	}
	pctOK := false
	for _, p := range g.Percents {
		if p.Target == 900001 && p.Prop == "iAttack" && p.Value == -222 {
			pctOK = true
		}
	}
	if !pctOK {
		t.Errorf("应发 15 iAttack=-222 行，实得 %+v", g.Percents)
	}
}

// 行为守卫：151070 烽火对中火种目标 ×1.3（走 emitDamage 真实乘区）。
func TestVX151_Fenghuo_BonusBehavior(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitHero, 2, 8)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQianghuo": 1000, "iHpMax": 12000, "iMpMax": 3000},
			900001: {"iHpMax": 100000},
		},
		hps: map[int32][2]int32{
			100001: {12000, 12000},
			900001: {100000, 100000},
		},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1510701}},
	})
	ctx.AddState(900001, &activeState{Key: "火种", Turns: 4})

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1510701", Force: 2, Order: 8}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	var got int32
	for _, rg := range plans[0].Groups {
		for _, r := range rg.Rows {
			if r.Target == 900001 && r.Value < 0 {
				got = -r.Value
			}
		}
	}
	// (1000+340)=1340，×1.3=1742。
	if got != 1742 {
		t.Fatalf("烽火对火种目标应 1742，实得 %d", got)
	}
}

// ---------- 第二轮：151080 / 152070 / 153040-153110 ----------

// 151080 火葬：seed_burst（0.6× 全体火种 / <66% 追加 1.0× / 只消耗点选目标火种）。
func TestVX151_Huozang_SeedBurstData(t *testing.T) {
	for _, sid := range vxLevels("151080") {
		d := vxFindDef(vxDefs(t, sid), "seed_burst", "")
		if d == nil {
			t.Errorf("%s 缺 seed_burst", sid)
			continue
		}
		ent := LoadSkillDataForTest().ByID[sid]
		if f, _ := d.Params["formula"].(string); f != ent.Formulas[0] {
			t.Errorf("%s seed_burst.formula 应 %q，实得 %q", sid, ent.Formulas[0], f)
		}
		if f, _ := d.Params["extra_formula"].(string); f != ent.Formulas[1] {
			t.Errorf("%s extra_formula 应 %q，实得 %q", sid, ent.Formulas[1], f)
		}
		if n, _ := vxInt(d.Params, "hp_below"); n != 66 {
			t.Errorf("%s hp_below 应 66，实得 %d", sid, n)
		}
		if n, _ := vxInt(d.Params, "turns"); n != 4 {
			t.Errorf("%s 火种 turns 应 4（客户端 desc「持续 4 回合」），实得 %d", sid, n)
		}
	}
}

// 152070 天雷噬法：被动技（每 4 回合给盾由引擎 tick 生成）。
func TestVX152_Tianlei_Passive(t *testing.T) {
	e := LoadSkillDataForTest().ByID["1520701"]
	if e == nil {
		t.Fatal("1520701 缺失")
	}
	if !e.Passive {
		t.Error("152070 天雷噬法应 passive=true")
	}
	for _, sid := range []string{"1520401", "1520402", "1520403", "1520404"} {
		if LoadSkillDataForTest().ByID[sid] == nil {
			t.Errorf("%s 缺失（152070 按所学等级取公式）", sid)
		}
	}
}

// 153040 听天由命：随机 2~10 目标、每目标随机一种状态 3 回合。
// vxSettleHitFormula 由客户端展示公式（desc 原文，含示例抗性常数）推导结算口径：
// 裁决 2026-12-14「控制率按目标实际抗性统一」——把示例常数换成目标实抗
// #k(iKangX)/#k(iQiangX)、并把 70/+100/-70 三段折成单一基准（+30）。
func vxSettleHitFormula(display string) (string, bool) {
	norm := strings.ReplaceAll(display, " ", "")
	re := regexp.MustCompile(`^([0-9]+)\+100-[0-9]+/#k\(iQiang(\w+)\)\*100-70(.*)$`)
	m := re.FindStringSubmatch(norm)
	if m == nil {
		return "", false
	}
	base, err := strconv.Atoi(m[1])
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%d-#k(iKang%s)/#k(iQiang%s)*100%s", base+30, m[2], m[2], m[3]), true
}

func TestVX153_TingTian_RandomTargets(t *testing.T) {
	for _, sid := range vxLevels("153040") {
		ent := LoadSkillDataForTest().ByID[sid]
		if sel, _ := ent.Target["selector"].(string); sel != "random" {
			t.Errorf("%s target.selector 应 random，实得 %q", sid, sel)
		}
		if n, _ := vxInt(ent.Target, "count_min"); n != 2 {
			t.Errorf("%s count_min 应 2，实得 %d", sid, n)
		}
		if n, _ := vxInt(ent.Target, "count_max"); n != 10 {
			t.Errorf("%s count_max 应 10，实得 %d", sid, n)
		}
		d := vxFindDef(vxDefs(t, sid), "random_state", "")
		if d == nil {
			t.Errorf("%s 缺 random_state", sid)
			continue
		}
		if n, _ := vxInt(d.Params, "turns"); n != 3 {
			t.Errorf("%s random_state.turns 应 3，实得 %d", sid, n)
		}
		hf, _ := d.Params["hit_chance_formula"].(string)
		if ent.Formula == nil {
			t.Errorf("%s 缺 desc 公式", sid)
		} else if want, ok := vxSettleHitFormula(*ent.Formula); !ok {
			t.Errorf("%s desc 公式不符合客户端模板: %q", sid, *ent.Formula)
		} else if strings.ReplaceAll(hf, " ", "") != want {
			t.Errorf("%s hit_chance_formula 应按目标实际抗性结算（期望 %q），实得 %q", sid, want, hf)
		}
		arr, _ := d.Params["states"].([]any)
		if len(arr) != 3 {
			t.Errorf("%s states 应 3 个，实得 %v", sid, d.Params["states"])
		}
	}
}

// 153050/153080：1~2 倍面板伤害 + 残废/失魂 3 回合。
func TestVX153_ShenjiAndHundun(t *testing.T) {
	for _, sid := range vxLevels("153050") {
		defs := vxDefs(t, sid)
		d := vxFindDef(defs, "damage", "")
		if d == nil {
			t.Errorf("%s 缺 damage", sid)
			continue
		}
		if f, _ := d.Params["formula"].(string); f != "#k(iAttack)" {
			t.Errorf("%s damage.formula 应 #k(iAttack)，实得 %q", sid, f)
		}
		rm, _ := d.Params["random_mult"].(map[string]any)
		if rm == nil || rm["min"] != float64(1) || rm["max"] != float64(2) {
			t.Errorf("%s random_mult 应 1~2，实得 %v", sid, d.Params["random_mult"])
		}
		c := vxFindDef(defs, "control", "残废")
		if c == nil {
			t.Errorf("%s 缺 control 残废", sid)
		} else if n, _ := vxInt(c.Params, "turns"); n != 3 {
			t.Errorf("%s 残废 turns 应 3，实得 %d", sid, n)
		}
	}
	for _, sid := range vxLevels("153080") {
		defs := vxDefs(t, sid)
		d := vxFindDef(defs, "damage", "")
		if d == nil {
			t.Errorf("%s 缺 damage", sid)
			continue
		}
		if f, _ := d.Params["formula"].(string); f != "#k(iFashu)" {
			t.Errorf("%s damage.formula 应 #k(iFashu)，实得 %q", sid, f)
		}
		if f, _ := d.Params["formula_fallback"].(string); f != "#k(iAttack)" {
			t.Errorf("%s formula_fallback 应 #k(iAttack)，实得 %q", sid, f)
		}
		rm, _ := d.Params["random_mult"].(map[string]any)
		if rm == nil || rm["min"] != float64(1) || rm["max"] != float64(2) {
			t.Errorf("%s random_mult 应 1~2，实得 %v", sid, d.Params["random_mult"])
		}
		c := vxFindDef(defs, "control", "失魂")
		if c == nil {
			t.Errorf("%s 缺 control 失魂", sid)
		} else if n, _ := vxInt(c.Params, "turns"); n != 3 {
			t.Errorf("%s 失魂 turns 应 3，实得 %d", sid, n)
		}
	}
}

// 153060 徐缓无常：2x2 失魂 3 回合 + 随机蓄力（1 回合立即出手 / 2 回合下回合）。
func TestVX153_Xuhuan_RandomCharge(t *testing.T) {
	for _, sid := range vxLevels("153060") {
		ent := LoadSkillDataForTest().ByID[sid]
		if fw, _ := ent.Target["fanwei"].(string); fw != "fanwei7" {
			t.Errorf("%s target.fanwei 应 fanwei7（客户端 2*2），实得 %v", sid, ent.Target["fanwei"])
		}
		if sel, _ := ent.Target["selector"].(string); sel != "area" {
			t.Errorf("%s target.selector 应 area，实得 %q", sid, sel)
		}
		c := vxFindDef(vxDefs(t, sid), "control", "失魂")
		if c == nil {
			t.Errorf("%s 缺 control 失魂", sid)
			continue
		}
		if n, _ := vxInt(c.Params, "turns"); n != 3 {
			t.Errorf("%s 失魂 turns 应 3，实得 %d", sid, n)
		}
		if got := skillXuliOf(sid); got != 1 {
			t.Errorf("%s xuli 应 1，实得 %d", sid, got)
		}
		if got := skillXuliImmediateChance(sid); got != 0.5 {
			t.Errorf("%s xuli_random_immediate 应 0.5，实得 %v", sid, got)
		}
	}
}

// 153100 否极泰来：recorded_state（幸运目标 33%，2/3/4/4 回合）。
func TestVX153_FouJi_RecordedState(t *testing.T) {
	wantTurns := []float64{2, 3, 4, 4}
	for i, sid := range vxLevels("153100") {
		d := vxFindDef(vxDefs(t, sid), "recorded_state", "")
		if d == nil {
			t.Errorf("%s 缺 recorded_state", sid)
			continue
		}
		if n, _ := vxInt(d.Params, "hit_chance"); n != 33 {
			t.Errorf("%s hit_chance 应 33，实得 %d", sid, n)
		}
		arr, _ := d.Params["turns_by_grade"].([]any)
		if len(arr) != 4 {
			t.Errorf("%s turns_by_grade 应 4 项，实得 %v", sid, d.Params["turns_by_grade"])
			continue
		}
		if f, _ := arr[i].(float64); f != wantTurns[i] {
			t.Errorf("%s turns_by_grade[%d] 应 %v，实得 %v", sid, i, wantTurns[i], arr[i])
		}
		st, _ := d.Params["states"].([]any)
		if len(st) != 3 {
			t.Errorf("%s states 应 3 个，实得 %v", sid, d.Params["states"])
		}
	}
}

// 153110 忘忧如我：遗忘 4 回合，每个法术 70% 被遗忘。
func TestVX153_Wangyou_Forget(t *testing.T) {
	for _, sid := range vxLevels("153110") {
		d := vxFindDef(vxDefs(t, sid), "debuff", "遗忘")
		if d == nil {
			t.Errorf("%s 缺 debuff 遗忘", sid)
			continue
		}
		if n, _ := vxInt(d.Params, "turns"); n != 4 {
			t.Errorf("%s 遗忘 turns 应 4，实得 %d", sid, n)
		}
		if n, _ := vxInt(d.Params, "forget_pct"); n != 70 {
			t.Errorf("%s forget_pct 应 70，实得 %d", sid, n)
		}
		ent := LoadSkillDataForTest().ByID[sid]
		hf, _ := d.Params["hit_chance_formula"].(string)
		if ent.Formula == nil {
			t.Errorf("%s 缺 desc 公式", sid)
		} else if want, ok := vxSettleHitFormula(*ent.Formula); !ok {
			t.Errorf("%s desc 公式不符合客户端模板: %q", sid, *ent.Formula)
		} else if strings.ReplaceAll(hf, " ", "") != want {
			t.Errorf("%s hit_chance_formula 应按目标实际抗性结算（期望 %q），实得 %q", sid, want, hf)
		}
	}
}

// 行为守卫：151080 火葬只消耗点选目标火种，低血追加 1.0×。
func TestVX151_Huozang_SeedBurstBehavior(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitHero, 2, 8)
	ctx.RegisterAt(900002, UnitHero, 2, 9)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQianghuo": 1000, "iHpMax": 12000, "iMpMax": 3000},
			900001: {"iHpMax": 100000},
			900002: {"iHpMax": 100000},
		},
		hps: map[int32][2]int32{
			100001: {12000, 12000},
			900001: {50000, 100000}, // 50% < 66%
			900002: {100000, 100000},
		},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1510801, 1510201}},
	})
	ctx.AddState(900001, &activeState{Key: "火种", Turns: 4})
	ctx.AddState(900002, &activeState{Key: "火种", Turns: 4})
	// 火葬是蓄力技（xuli=1）：本单测直接验证释放阶段的效果流。
	ctx.ReleasePhase = true

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1510801", Force: 2, Order: 8}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	dmg := map[int32]int32{}
	for _, rg := range plans[0].Groups {
		for _, r := range rg.Rows {
			if r.Kind == "hp" && r.Value < 0 {
				dmg[r.Target] += -r.Value
			}
		}
	}
	// (1000+340)*0.8=1072；(1000+340)*1.3=1742（仅点选且低血）。
	if dmg[900001] != 1072+1742 {
		t.Errorf("点选目标应 1072+1742，实得 %d", dmg[900001])
	}
	if dmg[900002] != 1072 {
		t.Errorf("其他火种目标应 1072，实得 %d", dmg[900002])
	}
	if ctx.HasState(900001, "火种") {
		t.Error("点选目标的火种应被消耗")
	}
	if !ctx.HasState(900002, "火种") {
		t.Error("其他目标的火种不得消耗")
	}
}

// 行为守卫：152070 每 4 回合按所学 152040 等级公式给盾（3 回合）。
func TestVX152_TianleiShieldTick(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 5
	sess.actor.State.Depart = 12 // 仁佑：152070 属于本系被动
	sess.actor.State.Skills = []uint32{1520401, 1520701}
	sess.actor.State.Attrs = map[string]uint64{
		"iAttack": 307, "iQiangdi": 1000, "iHpMax": 12800,
	}
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 60*time.Millisecond)
	fs := sess.battle
	fs.Turn = 4
	srv.Fight().tickVxTianleiShield(sess, mustFightTables(t))
	drainFrames(ch, 40*time.Millisecond)

	uid := int32(sess.actor.State.UID)
	pool := fs.Ctx.ShieldPool("金光神盾")
	if pool == nil {
		t.Fatal("152070 第 4 回合应生成金光神盾吸收池")
	}
	// 所学 1520401：(iQiangdi+340)*2.5 = (1000+340)*2.5 = 3350。
	if pool.Amount != 3350 {
		t.Errorf("盾吸收量应按所学 1520401 公式 = 3350，实得 %d", pool.Amount)
	}
	if pool.HealPctOnEnd != 50 {
		t.Errorf("盾消失回血 50%%，实得 %d", pool.HealPctOnEnd)
	}
	st := fs.Ctx.FindState(uid, "金光神盾")
	if st == nil || st.Turns != 3 {
		t.Fatalf("金光神盾应挂 3 回合，实得 %+v", st)
	}
	found := false
	for _, lt := range fs.Ctx.Lingers {
		if lt.Target == uid && lt.Key == "金光神盾" && lt.Rounds == 3 {
			found = true
		}
	}
	if !found {
		t.Error("金光神盾应登记 3 回合到期 Linger")
	}
	// 非 4 的倍数回合不再给新盾（池保持原值，不重置）。
	pool.Amount = 100
	fs.Turn = 5
	srv.Fight().tickVxTianleiShield(sess, mustFightTables(t))
	if got := fs.Ctx.ShieldPool("金光神盾").Amount; got != 100 {
		t.Errorf("非 4 倍数回合不应重置盾，实得 %d", got)
	}
}

// 行为守卫：残废禁普攻/物理技、失魂禁法术技（玉虚 153050/153080）。
func TestVX153_CanfeiShihun_Gating(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iAttack": 307, "iQianghuo": 1000, "iQiangfeng": 1000,
				"iFashuChuantou": 500, "iHpMax": 12000, "iMpMax": 3000},
			900001: {"iHpMax": 10000},
		},
		hps:    map[int32][2]int32{100001: {12000, 12000}, 900001: {10000, 10000}},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1510101, 1530501}},
	})
	atk := FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}
	phys := FightCmd{OpID: 100001, Action: "skill", SkillID: "1530501", Force: 2, Order: 13}
	magic := FightCmd{OpID: 100001, Action: "skill", SkillID: "1510101", Force: 2, Order: 13}

	ctx.AddState(100001, &activeState{Key: "残废", Turns: 3, Traits: []string{"no_physical_skill"}})
	if plans, err := (attackHandler{}).Resolve(ctx, atk); err != nil || len(plans) != 0 {
		t.Fatalf("残废应禁止普攻，plans=%d err=%v", len(plans), err)
	}
	if plans, err := resolveSkill(ctx, phys, ""); err != nil || len(plans) != 0 {
		t.Fatalf("残废应禁止物理技 1530501，plans=%d err=%v", len(plans), err)
	}
	if plans, err := resolveSkill(ctx, magic, ""); err != nil || len(plans) == 0 {
		t.Fatalf("残废不应禁止法术技 1510101，plans=%d err=%v", len(plans), err)
	}
	ctx.RemoveState(100001, "残废")

	ctx.AddState(100001, &activeState{Key: "失魂", Turns: 3, Traits: []string{"no_magic_skill"}})
	if plans, err := resolveSkill(ctx, magic, ""); err != nil || len(plans) != 0 {
		t.Fatalf("失魂应禁止法术技 1510101，plans=%d err=%v", len(plans), err)
	}
	if plans, err := resolveSkill(ctx, phys, ""); err != nil || len(plans) == 0 {
		t.Fatalf("失魂不应禁止物理技 1530501，plans=%d err=%v", len(plans), err)
	}
	ctx.RemoveState(100001, "失魂")

	// 硬控（封印/昏睡/落魄 → FlagNoAct）：66 列表虽已过滤，残留指令也必须拒绝，
	// 否则被控单位仍能普攻/施法。
	ctx.SetFlag(100001, FlagNoAct)
	if plans, err := (attackHandler{}).Resolve(ctx, atk); err != nil || len(plans) != 0 {
		t.Fatalf("FlagNoAct 应禁止普攻，plans=%d err=%v", len(plans), err)
	}
	if plans, err := resolveSkill(ctx, magic, ""); err != nil || len(plans) != 0 {
		t.Fatalf("FlagNoAct 应禁止施法，plans=%d err=%v", len(plans), err)
	}
	ctx.ClearFlag(100001, FlagNoAct)
}

// 153070 请君入梦：自身+随机 3 敌昏睡 3 回合，每回合回 10% 上限，受击唤醒。
func TestVX153_QingJunRuMeng(t *testing.T) {
	for _, sid := range vxLevels("153070") {
		defs := vxDefs(t, sid)
		if len(defs) != 2 {
			t.Errorf("%s 应有 2 条 control（自身/敌方），实得 %d", sid, len(defs))
			continue
		}
		for _, d := range defs {
			if d.Type != "control" {
				t.Errorf("%s 效果应为 control，实得 %s", sid, d.Type)
				continue
			}
			if st, _ := d.Params["state"].(string); st != "请君入梦" {
				t.Errorf("%s state 应 请君入梦，实得 %q", sid, st)
			}
			if n, _ := vxInt(d.Params, "turns"); n != 3 {
				t.Errorf("%s turns 应 3，实得 %d", sid, n)
			}
			if b, _ := d.Params["wake_on_damage"].(bool); !b {
				t.Errorf("%s 应声明 wake_on_damage", sid)
			}
			if v, _ := d.Params["heal_pct_max"].(float64); v != 0.1 {
				t.Errorf("%s heal_pct_max 应 0.1，实得 %v", sid, d.Params["heal_pct_max"])
			}
		}
		if tg, _ := defs[1].Params["target"].(map[string]any); tg == nil {
			t.Errorf("%s 敌方段缺 target", sid)
		} else {
			if n, _ := vxInt(tg, "count"); n != 3 {
				t.Errorf("%s 敌方随机目标数应 3，实得 %d", sid, n)
			}
			if sel, _ := tg["selector"].(string); sel != "random" {
				t.Errorf("%s 敌方 selector 应 random，实得 %q", sid, sel)
			}
		}
	}

	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for i, id := range []int32{900001, 900002, 900003, 900004} {
		ctx.RegisterAt(id, UnitEnemy, 2, int32(11+i))
	}
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangfeng": 1000, "iFashuChuantou": 500, "iHpMax": 12000, "iMpMax": 3000},
		},
		hps: map[int32][2]int32{
			100001: {12000, 12000}, 900001: {10000, 10000}, 900002: {10000, 10000},
			900003: {10000, 10000}, 900004: {10000, 10000},
		},
		mps:    map[int32][2]int32{100001: {3000, 3000}},
		skills: map[int32][]uint32{100001: {1530701}},
	})
	if _, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1530701", Force: 2, Order: 11}, ""); err != nil {
		t.Fatalf("153070 施放失败: %v", err)
	}
	if !ctx.HasState(100001, "请君入梦") || !ctx.HasFlag(100001, FlagNoAct) {
		t.Fatal("施法者自身应昏睡且无法行动")
	}
	slept := 0
	for _, id := range []int32{900001, 900002, 900003, 900004} {
		if ctx.HasState(id, "请君入梦") {
			slept++
			if !ctx.HasFlag(id, FlagNoAct) {
				t.Errorf("%d 昏睡应置 FlagNoAct", id)
			}
		}
	}
	if slept != 3 {
		t.Errorf("应随机昏睡 3 个敌人，实得 %d", slept)
	}
	// 昏睡回血登记：10% 上限，到期清 FlagNoAct。
	foundHeal := false
	for _, lt := range ctx.Lingers {
		if lt.Target == 100001 && lt.Key == "请君入梦" {
			foundHeal = lt.HealPctMax == 0.1 && lt.Flag == FlagNoAct && lt.Rounds == 3
		}
	}
	if !foundHeal {
		t.Error("请君入梦应登记 10% 上限回血 + 到期清 FlagNoAct 的 Linger")
	}
	// 任意伤害立即唤醒：移除状态、回血 Linger 与控制标记。
	eng := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001, SkillID: "1530701"}}
	eng.wakeOnDamage(100001)
	if ctx.HasState(100001, "请君入梦") || ctx.HasFlag(100001, FlagNoAct) {
		t.Error("受击后应移除昏睡状态与 FlagNoAct")
	}
	for _, lt := range ctx.Lingers {
		if lt.Target == 100001 && lt.Key == "请君入梦" {
			t.Error("受击后应移除昏睡回血 Linger")
		}
	}
}

// 落魄（153040/153100 随机状态之一）：info_fight_status「此目标无法行动」。
func TestVX153_LuoPo_CannotAct(t *testing.T) {
	for _, group := range []string{"153040", "153100"} {
		for _, sid := range vxLevels(group) {
			found := false
			for _, d := range vxDefs(t, sid) {
				arr, _ := d.Params["states"].([]any)
				for _, x := range arr {
					m, _ := x.(map[string]any)
					if m == nil {
						continue
					}
					if st, _ := m["state"].(string); st != "落魄" {
						continue
					}
					found = true
					tr, _ := m["traits"].([]any)
					ok := false
					for _, y := range tr {
						if s, _ := y.(string); s == "cannot_act" {
							ok = true
						}
					}
					if !ok {
						t.Errorf("%s 落魄应带 traits=[cannot_act]", sid)
					}
				}
			}
			if !found {
				t.Errorf("%s 缺落魄候选状态", sid)
			}
		}
	}
}

// 被动按当前装备系生效：风火/仁佑/天命三系被动不得互相串（真机 2026-12-03：
// 3 系角色都吃到金光神盾/幸运）。
func TestVXPassives_DepartScoped(t *testing.T) {
	st := &PlayerState{School: 5, Depart: 11,
		Skills: []uint32{1510501, 1520701, 1521101, 1530901, 1510201}}
	got := skillsForDepart(st)
	if len(got) != 2 || got[0] != 1510501 || got[1] != 1510201 {
		t.Fatalf("风火系应只留 1510501/1510201，实得 %v", got)
	}
	st.Depart = 12
	got = skillsForDepart(st)
	if len(got) != 2 || got[0] != 1520701 || got[1] != 1521101 {
		t.Fatalf("仁佑系应只留 1520701/1521101，实得 %v", got)
	}

	start := func(school, depart int32, skills []uint32) *TurnCtx {
		srv := NewServer(nil)
		srv.DisableNPCPush = true
		sess, ch := fightSession(t, srv)
		sess.actor.State.School = school
		sess.actor.State.Depart = depart
		sess.actor.State.Skills = skills
		srv.Fight().StartFight(sess, true)
		drainFrames(ch, 60*time.Millisecond)
		return sess.battle.Ctx
	}
	// 风火系：只有 151050 生效，152070/152110/153090 一律不登记。
	c11 := start(5, 11, []uint32{1510501, 1520701, 1521101, 1530901})
	for _, g := range []string{"152070", "152110", "153090"} {
		if n := len(c11.HoldersOfPassive(g)); n != 0 {
			t.Errorf("风火系不应登记 %s 被动，实得 %d", g, n)
		}
	}
	if n := len(c11.HoldersOfPassive("151050")); n != 1 {
		t.Errorf("风火系应登记 151050 被动，实得 %d", n)
	}
	// 仁佑系：152070/152110 生效，151050/153090 不登记。
	c12 := start(5, 12, []uint32{1510501, 1520701, 1521101, 1530901})
	if n := len(c12.HoldersOfPassive("152070")); n != 1 {
		t.Errorf("仁佑系应登记 152070，实得 %d", n)
	}
	if n := len(c12.HoldersOfPassive("152110")); n != 1 {
		t.Errorf("仁佑系应登记 152110，实得 %d", n)
	}
	if n := len(c12.HoldersOfPassive("151050")); n != 0 {
		t.Errorf("仁佑系不应登记 151050，实得 %d", n)
	}
	// 天命系：153090 生效。
	c13 := start(5, 13, []uint32{1510501, 1520701, 1530901})
	if n := len(c13.HoldersOfPassive("153090")); n != 1 {
		t.Errorf("天命系应登记 153090，实得 %d", n)
	}
	if n := len(c13.HoldersOfPassive("152070")); n != 0 {
		t.Errorf("天命系不应登记 152070，实得 %d", n)
	}
}

// 火种持续伤害：151030/151040 的 debuff 火种段也必须带自燃公式并每回合跳伤。
func TestVX151_FireSeedTickAndLine(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 5
	sess.actor.State.Depart = 11
	sess.actor.State.Skills = []uint32{1510201, 1510101, 1510401}
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 60*time.Millisecond)
	ctx := sess.battle.Ctx
	var en int32
	for id, p := range ctx.positions {
		if p.force == 2 {
			en = id
			break
		}
	}
	// 走 debuff 通道（151030/151040 同款）：引擎应补上 151020 自燃公式。
	pos := ctx.positions[en]
	eng := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: int32(sess.actor.State.UID), SkillID: "1510401",
		Scope:    map[string]uint64{"iQianghuo": 1000},
		CmdForce: pos.force, CmdOrder: pos.order,
	}}
	if err := eng.applyOne(Effect{Type: "debuff", Params: map[string]any{
		"state": "火种", "turns": float64(4),
		"target": map[string]any{"side": "enemy", "selector": "single"},
	}}); err != nil {
		t.Fatalf("火种 debuff 施加失败: %v", err)
	}
	hasFormula := false
	for _, lt := range ctx.Lingers {
		if lt.Target == en && lt.Key == "火种" {
			hasFormula = lt.Formula != ""
		}
	}
	if !hasFormula {
		t.Fatal("151040 火种 debuff 必须带自燃公式（否则只有图标没有持续伤害）")
	}
	plan := srv.Fight().tickLingers(sess, mustFightTables(t))
	drainFrames(ch, 60*time.Millisecond)
	dmg := int32(0)
	if plan != nil {
		for _, grp := range plan.Groups {
			for _, r := range grp.Rows {
				if r.Kind == "hp" && r.Target == en && r.Value < 0 {
					dmg += -r.Value
				}
			}
		}
	}
	if dmg <= 0 {
		t.Fatalf("火种应每回合自燃扣血，实得 %d", dmg)
	}

	// 直线额外自燃：同一行 3 个火种 → 该行所有存活目标再吃一次同公式伤害。
	c := NewTurnCtx()
	c.RegisterAt(100001, UnitHero, 1, 8)
	// 前 3 个同一行（order 1..3），后 2 个下一行（order 6..7）。
	for i := 0; i < 3; i++ {
		c.RegisterAt(int32(900001+i), UnitEnemy, 2, int32(1+i))
	}
	for i := 0; i < 2; i++ {
		c.RegisterAt(int32(900004+i), UnitEnemy, 2, int32(6+i))
	}
	c.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iQianghuo": 1000, "iHpMax": 12000}},
		hps: map[int32][2]int32{100001: {12000, 12000}, 900001: {10000, 10000},
			900002: {10000, 10000}, 900003: {10000, 10000}, 900004: {10000, 10000},
			900005: {10000, 10000}},
		skills: map[int32][]uint32{100001: {1510201}},
	})
	formula := "(#k(iQianghuo)+340)*0.5"
	for _, id := range []int32{900001, 900002, 900003} {
		c.AddState(id, &activeState{Key: "火种", Turns: 4})
		c.AddLinger(LingerTick{Target: id, Key: "火种", Rounds: 4, Formula: formula,
			Scope: map[string]uint64{"iQianghuo": 1000}})
	}
	g := &ActionGroup{}
	srv.Fight().appendFireLineBurns(&BattleState{Ctx: c}, g)
	hit := map[int32]int32{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value < 0 {
			hit[r.Target] += -r.Value
		}
	}
	for _, id := range []int32{900001, 900002, 900003} {
		if hit[id] != 670 {
			t.Errorf("直线火种 %d 应额外受 670，实得 %d", id, hit[id])
		}
	}
	if hit[900004] != 0 || hit[900005] != 0 {
		t.Errorf("直线外单位不应受伤，实得 %v", hit)
	}
}

// 行为守卫：151080 火葬（2026-12-03 用户口径）——对目标施放火种：
// 高血量（≥66%）刷新持续回合并保留火种；低血量（<66%）追加 1.0 伤害并
// 消耗掉点选目标的火种（其它中火种目标只吃 AOE，保持原状）。
func TestVX151_Huozang_RefreshKeepOrConsume(t *testing.T) {
	mkCtx := func(hp int32) (*TurnCtx, *engine) {
		ctx := NewTurnCtx()
		ctx.RegisterAt(100001, UnitHero, 1, 8)
		ctx.RegisterAt(900001, UnitEnemy, 2, 13)
		ctx.RegisterAt(900002, UnitEnemy, 2, 14)
		ctx.SetSource(&stubUnitSource{
			attrs: map[int32]map[string]uint64{100001: {"iQianghuo": 1000, "iHpMax": 12000}},
			hps: map[int32][2]int32{100001: {12000, 12000}, 900001: {hp, 10000},
				900002: {8000, 10000}},
			skills: map[int32][]uint32{100001: {1510201}},
		})
		// 点选目标已有火种（剩 2 回合），另一个火种目标剩 3 回合。
		ctx.AddState(900001, &activeState{Key: "火种", Turns: 2})
		ctx.AddLinger(LingerTick{Target: 900001, Key: "火种", Rounds: 2,
			Formula: "(#k(iQianghuo)+111)*0.3"})
		ctx.AddState(900002, &activeState{Key: "火种", Turns: 3})
		ctx.AddLinger(LingerTick{Target: 900002, Key: "火种", Rounds: 3,
			Formula: "(#k(iQianghuo)+111)*0.3"})
		g := &ActionGroup{}
		e := &engine{ctx: ctx, g: g, env: &EffectEnv{
			Caster: 100001, SkillID: "1510801",
			Scope:    map[string]uint64{"iQianghuo": 1000},
			CmdForce: 2, CmdOrder: 13,
			GroupSpec: parseTargetSpec(map[string]any{"side": "enemy", "selector": "single"}),
		}}
		return ctx, e
	}
	def := Effect{Type: "seed_burst", Params: map[string]any{
		"state": "火种", "turns": float64(4),
		"formula":       "(#k(iQianghuo)+111)*0.8",
		"extra_formula": "(#k(iQianghuo)+111)*1.3",
		"hp_below":      float64(66),
	}}
	countHits := func(g *ActionGroup) map[int32]int {
		m := map[int32]int{}
		for _, r := range g.Rows {
			if r.Kind == "hp" && r.Value < 0 {
				m[r.Target]++
			}
		}
		return m
	}

	// 高血量 80%：刷新为 4 回合并保留，只吃一次 AOE。
	ctx, e := mkCtx(8000)
	if err := e.applySeedBurst(def); err != nil {
		t.Fatalf("高血量火葬失败: %v", err)
	}
	st := ctx.FindState(900001, "火种")
	if st == nil {
		t.Fatal("高血量应保留火种状态")
	}
	if st.Turns != 4 {
		t.Errorf("高血量应把火种刷新为 4 回合，实得 %d", st.Turns)
	}
	for _, lt := range ctx.Lingers {
		if lt.Target == 900001 && lt.Key == "火种" && lt.Rounds != 4 {
			t.Errorf("自燃 Linger 应同步刷新为 4，实得 %d", lt.Rounds)
		}
	}
	if h := countHits(e.g); h[900001] != 1 || h[900002] != 1 {
		t.Errorf("高血量只应各吃 1 次 AOE，实得 %v", h)
	}

	// 低血量 50%：追加 1.3 伤害并消耗点选目标火种；其它目标保持。
	ctx2, e2 := mkCtx(5000)
	if err := e2.applySeedBurst(def); err != nil {
		t.Fatalf("低血量火葬失败: %v", err)
	}
	if ctx2.HasState(900001, "火种") {
		t.Error("低血量结算后应消耗点选目标的火种")
	}
	for _, lt := range ctx2.Lingers {
		if lt.Target == 900001 && lt.Key == "火种" {
			t.Error("低血量应清掉点选目标的自燃 Linger")
		}
	}
	if !ctx2.HasState(900002, "火种") {
		t.Error("其它中火种目标不应被消耗")
	}
	if h := countHits(e2.g); h[900001] != 2 || h[900002] != 1 {
		t.Errorf("低血量点选目标应吃 2 次（AOE+追加），其它目标 1 次，实得 %v", h)
	}
}

// 行为守卫：153090 幸运记录（仅 153040/153060 未命中）+ 153100 对记录目标结算。
func TestVX153_LuckyRecordAndRecordedState(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitHero, 2, 13)
	ctx.RegisterAt(900002, UnitHero, 2, 14)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangfeng": 1000, "iFashuChuantou": 500, "iHpMax": 12000},
			900001: {"iHpMax": 10000},
			900002: {"iHpMax": 10000},
		},
		hps:    map[int32][2]int32{100001: {12000, 12000}, 900001: {10000, 10000}, 900002: {10000, 10000}},
		skills: map[int32][]uint32{100001: {1530401, 1530601, 1530901}},
	})
	ctx.SetPassives(100001, []string{"1530901"})

	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 100001, SkillID: "1530401", Scope: map[string]uint64{}}}
	e.recordLuckyMiss(900001)
	if got := ctx.LuckyTargets(); len(got) != 1 || got[0] != 900001 {
		t.Fatalf("听天由命未命中应记录 900001，实得 %v", got)
	}
	// 非 153040/153060 技能不记录。
	e2 := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 100001, SkillID: "1530501", Scope: map[string]uint64{}}}
	e2.recordLuckyMiss(900002)
	if got := ctx.LuckyTargets(); len(got) != 1 {
		t.Fatalf("非听天由命/徐缓无常不应记录，实得 %v", got)
	}

	// 153100：对记录目标随机挂一种状态（hit_chance 提到 100 保证断言确定性），
	// 1 级持续 2 回合。
	g := &ActionGroup{}
	e3 := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1531001", Scope: map[string]uint64{}}}
	err := e3.applyOne(Effect{Type: "recorded_state", Params: map[string]any{
		"states": []any{
			map[string]any{"state": "残废"},
			map[string]any{"state": "落魄"},
			map[string]any{"state": "失魂"},
		},
		"hit_chance":     float64(100),
		"turns_by_grade": []any{float64(2), float64(3), float64(4), float64(4)},
	}})
	if err != nil {
		t.Fatalf("recorded_state 结算失败: %v", err)
	}
	applied := 0
	for _, k := range []string{"残废", "落魄", "失魂"} {
		if st := ctx.FindState(900001, k); st != nil {
			applied++
			if st.Turns != 2 {
				t.Errorf("%s 应为 2 回合，实得 %d", k, st.Turns)
			}
		}
	}
	if applied != 1 {
		t.Fatalf("幸运目标应恰好挂一种状态，实得 %d 种", applied)
	}

	// 幸运记录 5 回合后过期。
	for i := 0; i < 5; i++ {
		ctx.TickLucky()
	}
	if got := ctx.LuckyTargets(); len(got) != 0 {
		t.Errorf("幸运记录 5 回合后应清空，实得 %v", got)
	}
}
