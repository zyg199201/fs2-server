package fs2server

// xk_pet_skill_test.go —— 灵兽技能查表归一的守卫测试（R1/R2）。
//
// 背景（2026-12-03 真机 09:39 op=10000501）：客户端面板技能 id 是 SkillLib base
// 拼 "1"（"6451"），而 skills_data.json 的 pet 条目只保留最高等级形态（"6455"），
// 直接查 by_id 必落空 → resolveSkill 报 "不在 skills_data.json" → 整条指令被跳过，
// 灵兽不放技能也不普攻。本测试锁死"族内归一"这条链路。

import (
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

// TestPetSkillDataLookupNormalize 归一查表：面板 id → by_id 实际 data id。
// 第二值是 EffectDefsOf/GroupOf/CostExpr 的入参，必须一并返回真实 id。
func TestPetSkillDataLookupNormalize(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// per-level 数据补齐后，带等级尾位的 id 精确命中自身；只有 3 位 base
	// 输入才走族内归一（取该族最高级，保持旧口径兜底）。
	cases := []struct{ raw, wantDataID string }{
		{"6451", "6451"},       // 秘法 1 级
		{"6381", "6381"},       // 明鉴 1 级
		{"6291", "6291"},       // 除秽 1 级
		{"6161", "6161"},       // 威慑 1 级（被动）
		{"6181", "6181"},       // 保佑 1 级（被动）
		{"638", "6385"},        // base 输入 → 满级归一
		{"1810401", "1810401"}, // 法宝 7 位：原样命中，不得被归一改坏
	}
	for _, c := range cases {
		info, dataID := summonSkillDataLookup(data, c.raw)
		if info == nil {
			t.Fatalf("summonSkillDataLookup(%q) 返回 nil，归一失效", c.raw)
		}
		if dataID != c.wantDataID {
			t.Fatalf("summonSkillDataLookup(%q) data id = %q，want %q", c.raw, dataID, c.wantDataID)
		}
		if _, ok := data.ByID[dataID]; !ok {
			t.Fatalf("归一后的 data id %q 不在 by_id", dataID)
		}
	}
	if info, id := summonSkillDataLookup(data, "9999"); info != nil || id != "" {
		t.Fatalf("不存在的 id 应返回 nil，实得 (%v,%q)", info, id)
	}
}

// TestPetSkillCastResolves 端到端：灵兽用面板 id 发 skill 指令，必须产出 CastPlan。
// 走真实 actionHandlers["skill"]（= skillHandler → resolveUnitSkill → resolveSkill），
// 状态源用真实 BattleState（灵兽属性来自 summonAttrs），不注入桩。
func TestPetSkillCastResolves(t *testing.T) {
	const (
		uid      = uint32(100005)
		summonID = int32(10000501)
		enemyID  = int32(900001)
	)
	newBattle := func() *BattleState {
		su := SummonInstance{
			SummonID: uint32(summonID), TypeID: 11011, Name: "刺灵", Grade: 1, Jingjie: 5,
			HP: 5000, MaxHP: 5000, MP: 1000, MaxMP: 1000,
			Att: 800, Spe: 100, Def: 100, QiangFeng: 500, QiangHuo: 500,
			Skills: []string{"6181", "6381", "6451", "6161", "6291"},
		}
		fs := newSoloBattleStateForTest(uid)
		hero := soloPlayerForTest(fs)
		hero.St = &PlayerState{UID: uid, SummonState: SummonState{Summons: []SummonInstance{su}}}
		fs.Enemies = []*FightEnemy{{ID: enemyID, HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 13}}
		fs.Ctx = NewTurnCtx()
		fs.Ctx.RegisterAt(int32(uid), UnitHero, 1, fightSelfOrder)
		fs.Ctx.RegisterAt(summonID, UnitSummon, 1, fightSummonOrder)
		fs.Ctx.RegisterAt(enemyID, UnitEnemy, 2, 13)
		fs.Ctx.SetSource(fs)
		return fs
	}

	cases := []struct {
		skillID string
		damage  bool // 该技能（按数据）应产出负 hp 行
	}{
		{"6451", true},  // 秘法：单体重击 damage
		{"6381", true},  // 明鉴：范围 damage + reveal
		{"6291", false}, // 除秽：dispel + buff，无伤害行但必须有动作组
	}
	for _, c := range cases {
		fs := newBattle()
		h, ok := actionHandlers["skill"]
		if !ok {
			t.Fatal("actionHandlers 缺 skill")
		}
		// plan.SkillID 必须是客户端原 id：13 放法动画与 client_skill 白名单按它走
		plans, err := h.Resolve(fs.Ctx, FightCmd{
			OpID: summonID, Action: "skill", SkillID: c.skillID, Force: 2, Order: 13,
		})
		if err != nil {
			t.Fatalf("技能 %s 施放失败（查表归一失效？）: %v", c.skillID, err)
		}
		if len(plans) != 1 {
			t.Fatalf("技能 %s 应产出 1 个 CastPlan，实得 %d", c.skillID, len(plans))
		}
		plan := plans[0]
		if plan.SkillID != c.skillID {
			t.Fatalf("plan.SkillID = %q，必须保留客户端原 id %q", plan.SkillID, c.skillID)
		}
		if len(plan.Groups) == 0 || len(plan.Groups[0].Rows)+len(plan.Groups[0].Addons)+len(plan.Groups[0].Percents) == 0 {
			t.Fatalf("技能 %s 的动作组为空，composer 会拒组装", c.skillID)
		}
		neg := 0
		for _, r := range plan.Groups[0].Rows {
			if r.Kind == "hp" && r.Value < 0 {
				neg++
			}
		}
		if c.damage && neg == 0 {
			t.Fatalf("技能 %s 应产出负 hp 伤害行，实得行集 %+v", c.skillID, plan.Groups[0].Rows)
		}
		// composer 白名单 + 序列守卫：13/12 是否真能组出来（client_skill 有面板 id）
		tables, terr := fightpkg.LoadFightTables()
		if terr != nil {
			t.Fatalf("fightpkg.LoadFightTables: %v", terr)
		}
		cmds, cerr := ComposeCast(&plan, tables)
		if cerr != nil {
			t.Fatalf("技能 %s 组流失败（白名单/序列守卫拒包？）: %v", c.skillID, cerr)
		}
		if len(cmds) == 0 || cmds[0][0] != 7 {
			t.Fatalf("技能 %s 组流首行应为 7，实得 %+v", c.skillID, cmds)
		}
		t.Logf("技能 %s → caster=%d 行数 伤害=%d 加法=%d 状态=%d 组流 cmd 数=%d",
			c.skillID, plan.CasterID, len(plan.Groups[0].Rows), len(plan.Groups[0].Percents),
			len(plan.Groups[0].Addons), len(cmds))
	}
}

// TestPetPassiveNotInCastable 纯被动（保佑 / 威慑）必须落 Passive 分支：
// 不进"可使用"Skills、施放时按 defense 兜底（零 CastPlan、无 error）。
//
// 档号不写死：技能库配置 policy.level_mode=by_jingjie（客户端元宝领悟预览按
// base..灵兽境界档取等级，summon_skill_panel.lua:524），境界 2 下发 6182/6162。
// 本测试锁的是"被动不进可使用、必须在技能册点亮"这个语义，不是具体档位。
func TestPetPassiveNotInCastable(t *testing.T) {
	baoYou, ok1 := SummonSkillFullIDAt("618", 2)
	weShe, ok2 := SummonSkillFullIDAt("616", 2)
	if !ok1 || !ok2 {
		t.Fatalf("技能库配置里找不到 base 618/616，用例失效")
	}
	skills, lib, talents := SummonSkillSet(11011, 2)
	for _, s := range skills {
		if s == baoYou || s == weShe {
			t.Fatalf("纯被动 %s 漏进 Skills（可使用列表），面板会显示可放", s)
		}
	}
	has := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	// 2026-12-16 口径变更：客户端 **TalentSkills 只画两格**（天生技能 / 技能奖励），
	// 所以纯被动不再进专精栏 —— 它只需要「点亮」（SkillLib）即可在技能册里可见，
	// 进 TalentSkills 反而会把「技能奖励」格挤成一个普通被动。
	// 见 summon_payload.go 的 summonTalentsForPayload 注释与
	// summon_talents_slots_internal_test.go 的守卫。
	if has(talents, baoYou) || has(talents, weShe) {
		t.Fatalf("纯被动不得进 TalentSkills（专精栏只有天生技+技能奖励两项），talents=%v", talents)
	}
	if !has(lib, "618") || !has(lib, "616") {
		t.Fatalf("被动仍必须点亮（SkillLib 可见），lib=%v", lib)
	}
}

// TestPetSkillPerLevelData 灵兽 per-level 数据补齐守卫：1~4 级由客户端
// info_skill_config.lua.dec 各级权威 desc 导出，效果公式随级变化；
// 查表按灵兽等级精确命中，base 族上限按实际最高级（910 系为 6 级）。
func TestPetSkillPerLevelData(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 6381 明鉴 1 级公式必须取自该级 desc，不是满级的 2641
	v := data.ByID["6381"]
	if v == nil || !strings.Contains(v.Desc, "205") {
		t.Fatal("6381 缺 1 级权威 desc")
	}
	if len(v.EffectDefs) == 0 || v.EffectDefs[0].Params["formula"] != "(#k(iAttack)+205)*0.8" {
		t.Errorf("6381 效果公式应按 1 级 desc，实得 %+v", v.EffectDefs)
	}
	// 1731 醉生 1 级降治疗公式按该级境界，不能沿用满级 50%
	found := false
	for _, e := range data.ByID["1731"].EffectDefs {
		if e.Params["state"] == "醉生" {
			if f, _ := e.Params["heal_down_pct_formula"].(string); f != "0.5^(#k(iJingjie)-1)*50" {
				t.Errorf("1731 醉生 1 级公式错误，实得 %q", f)
			}
			found = true
		}
	}
	if !found {
		t.Error("1731 缺醉生状态声明")
	}
	// 按灵兽**持有档**精确查表（2026-12-16 保真口径）：灵兽等级不再参与换档，
	// 面板上写的等级就是实际用的等级。
	ctx := NewTurnCtx()
	for _, c := range []struct {
		lv   int32
		raw  string
		want string
	}{
		{1, "6381", "6381"},
		{3, "6381", "6381"}, // 持有 1 级就是 1 级，不按等级拉到 3 档
		{9, "6381", "6381"}, // 超满级也不拉到 5 档
		{6, "9101", "9101"},
		{3, "6385", "6385"}, // 持有 5 级就用 5 级
	} {
		ctx.SetSummonGrade(77701, c.lv)
		if got := petSkillDataID(ctx, 77701, c.raw); got != c.want {
			t.Errorf("等级 %d / %s 应查 %s，实得 %s", c.lv, c.raw, c.want, got)
		}
	}
}
