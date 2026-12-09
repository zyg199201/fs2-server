package fs2server

// xk_pet_yw_test.go —— 异物灵兽技能保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// embed/info/info_skill_config.lua.dec（满级 desc/bout_cd/need）、
// embed/data/client_skill.json（school=异物，33 组）。
// 原则：属性/状态全数据驱动；新增通用原语 LastRemoved（purge/dispel 清除数）、
// master_hp_scale（主人残血增伤）、absorb_pct_of_damage（护盾按伤害比例）。

import (
	"strings"
	"testing"
)

func TestYWJiahuoAndJiehua(t *testing.T) {
	// 794 嫁祸：先清主人 1 个负面，再按清除数增伤 8.3%。
	defs := moDefs(t, "7945")
	purge := moFirst(t, defs, "purge")
	if zgInt(t, purge.Params, "count") != 1 {
		t.Errorf("7945 purge 应清 1 个，实得 %v", purge.Params["count"])
	}
	dmg := moFirst(t, defs, "damage")
	if p, _ := effFloat(dmg.Params, "bonus_pct_per_removed"); p != 8.3 {
		t.Errorf("7945 增伤应 8.3%%，实得 %v", p)
	}

	ctx := trigCtxMaster(t)
	ctx.AddState(1, &activeState{Key: "测试负面", Negative: true})
	env := &EffectEnv{Caster: 2, SkillID: "7945",
		Scope: map[string]uint64{"iQiangshui": 100}, CmdForce: 2, CmdOrder: 13}
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("7945 结算失败: %v", err)
	}
	if ctx.HasState(1, "测试负面") {
		t.Error("7945 应清除主人 1 个负面状态")
	}
	// 基础 (100+2404*3/2)=3706，×1.083 → 4014。
	var got int32
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Target == 4 {
			got = r.Value
		}
	}
	if got != -4014 {
		t.Errorf("7945 增伤后伤害应 -4014，实得 %d", got)
	}

	// 788 借花献佛：目标有 1 个增益 → 清除后主人回伤害 33.3%（取整 33%）。
	defs = moDefs(t, "7885")
	dispel := moFirst(t, defs, "dispel")
	if zgInt(t, dispel.Params, "count") != 1 {
		t.Errorf("7885 dispel 应清 1 个，实得 %v", dispel.Params["count"])
	}
	ctx2 := trigCtxMaster(t)
	ctx2.AddState(4, &activeState{Key: "测试增益"})
	env2 := &EffectEnv{Caster: 2, SkillID: "7885",
		Scope: map[string]uint64{"iAttack": 300}, CmdForce: 2, CmdOrder: 13}
	g2 := &ActionGroup{}
	if err := runEffectDefs(ctx2, g2, defs, env2); err != nil {
		t.Fatalf("7885 结算失败: %v", err)
	}
	if ctx2.HasState(4, "测试增益") {
		t.Error("7885 应清除目标 1 个增益")
	}
	// 伤害 (300+2147*3/2)=3521，回血 3521*33/100=1161，目标=主人 1。
	var healed int32
	for _, r := range g2.Rows {
		if r.Kind == "hp" && r.Target == 1 && r.Value > 0 {
			healed = r.Value
		}
	}
	// 权威 desc 是 33.3%（非 33%）：pctParam 改为 float64 + math.Round 后，
	// 按 DealtTotal*33.3% 结算（旧 int64 截断 33% 少回血，属偏差待办第55条）。
	if healed != 1172 {
		t.Errorf("7885 主人应按 33.3%% 回复 1172，实得 %d", healed)
	}
}

func TestYWSheShengBonus(t *testing.T) {
	defs := moDefs(t, "7705")
	hpc := moFirst(t, defs, "hp_cost")
	// 权威 desc「耗费所有气血」= hp_cost formula #k(iHp)，非 pct:99 近似
	// （偏差待办第51条）。
	if f, _ := effString(hpc.Params, "formula"); f != "#k(iHp)" {
		t.Errorf("7705 应耗费所有气血（formula=#k(iHp)），实得 %v", hpc.Params)
	}
	dmg := moFirst(t, defs, "damage")
	b := mapOf(dmg.Params["bonus"])
	if b == nil {
		t.Fatal("7705 缺 90%% 气血加成声明")
	}
	if m, _ := effFloat(b, "multiply"); m != 1.5 {
		t.Errorf("7705 应 1.5 倍，实得 %v", m)
	}
	if f, _ := effFloat(mapOf(b["when"]), "target_hp_at_or_above"); f != 90 {
		t.Errorf("7705 触发阈值应 90%%，实得 %v", f)
	}
}

func TestYWKuileiAndTurns(t *testing.T) {
	defs := moDefs(t, "7611")
	var guard, mast bool
	for _, d := range defs {
		if d.Type != "trigger" {
			continue
		}
		on, _ := effString(d.Params, "on")
		if on == "summon_in" {
			guard = true
		}
		if on == "master_death" {
			mast = true
		}
	}
	if !guard || !mast {
		t.Errorf("7611 应有 summon_in 护控与 master_death 减益，guard=%v mast=%v", guard, mast)
	}
	// 遗言/减速状态 2 回合。
	for _, sid := range []string{"7625", "7635", "7995", "8005"} {
		defs := moDefs(t, sid)
		found := false
		for _, d := range defs {
			if d.Type != "trigger" {
				continue
			}
			td := parseTriggerDef(d, sid)
			if td == nil {
				continue
			}
			for _, e := range td.Effect {
				if e.Type == "debuff" || e.Type == "buff" {
					if zgInt(t, e.Params, "turns") == 2 {
						found = true
					}
				}
			}
		}
		if !found {
			t.Errorf("%s 状态应持续 2 回合", sid)
		}
	}
}

func TestYWPeizangMax5(t *testing.T) {
	for _, sid := range []string{"7665", "7675"} {
		found := false
		for _, d := range moDefs(t, sid) {
			if d.Type != "trigger" {
				continue
			}
			td := parseTriggerDef(d, sid)
			if td == nil {
				continue
			}
			for _, e := range td.Effect {
				if e.Type != "damage" {
					continue
				}
				fm, _ := effString(e.Params, "formula")
				if strings.Contains(fm, "MAX5") && !strings.Contains(fm, "*1.5") {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%s 伤害应为 MAX5 原值（无 1.5 倍）", sid)
		}
	}
}

func TestYWHuzhuHudun(t *testing.T) {
	for _, sid := range []string{"7715", "7725"} {
		d := moFirst(t, moDefs(t, sid), "buff")
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil || spec.Side != "master" {
			t.Errorf("%s 护主目标应为主人，实得 %+v", sid, spec)
		}
	}
	defs := moDefs(t, "7735")
	if len(defs) != 2 {
		t.Fatalf("7735 应两条 buff（防御/四抗），实得 %d", len(defs))
	}
	if fm, _ := effString(defs[0].Params, "value_formula"); fm != "771" {
		t.Errorf("7735 防御固定值应 771，实得 %q", fm)
	}
	if p, _ := effFloat(defs[0].Params, "pct"); p != 25 {
		t.Errorf("7735 防御应 +25%%，实得 %v", p)
	}
	if fm, _ := effString(defs[1].Params, "value_formula"); fm != "1849" {
		t.Errorf("7735 四抗固定值应 1849，实得 %q", fm)
	}
	if attrs := moAttrList(defs[1].Params); len(attrs) != 4 {
		t.Errorf("7735 四抗应 4 项，实得 %v", attrs)
	}
}

func TestYWHateAndShield(t *testing.T) {
	d := moFirst(t, moDefs(t, "7925"), "damage")
	if !effBool(d.Params, "master_hp_scale") {
		t.Error("7925 应声明 master_hp_scale")
	}
	spec := parseTargetSpec(mapOf(d.Params["target"]))
	if spec == nil || spec.Selector != "area" || spec.Shape != "around" {
		t.Errorf("7925 应为 3x3 范围，实得 %+v", spec)
	}
	for _, sid := range []string{"8015", "8025"} {
		sh := moFirst(t, moDefs(t, sid), "shield")
		if p, _ := effFloat(sh.Params, "absorb_pct_of_damage"); p != 50 {
			t.Errorf("%s 护盾应吸收伤害 50%%，实得 %v", sid, p)
		}
		spec := parseTargetSpec(mapOf(sh.Params["target"]))
		if spec == nil || spec.Side != "master" {
			t.Errorf("%s 护盾目标应为主人", sid)
		}
	}
	// 断后：几率走 hit_chance_formula。
	b := moFirst(t, moDefs(t, "8035"), "buff")
	if _, ok := effString(b.Params, "hit_chance_formula"); !ok {
		t.Error("8035 几率应声明 hit_chance_formula")
	}
}

func TestYWDuanhouReviveAndSelfBurn(t *testing.T) {
	// 785 自焚：50% 自损 + 十字 heal/restore_mp。
	defs := moDefs(t, "7855")
	if zgInt(t, moFirst(t, defs, "hp_cost").Params, "pct") != 50 {
		t.Error("7855 应自损 50% 气血")
	}
	for _, typ := range []string{"heal", "restore_mp"} {
		d := moFirst(t, defs, typ)
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil || spec.Fanwei != "fanwei1" {
			t.Errorf("7855 %s 应十字 fanwei1，实得 %+v", typ, spec)
		}
	}
	// 793 报恩：自损 + 复活 + 回蓝。
	defs = moDefs(t, "7935")
	moFirst(t, defs, "hp_cost")
	moFirst(t, defs, "revive")
	moFirst(t, defs, "restore_mp")
}
