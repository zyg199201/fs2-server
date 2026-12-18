package fs2server

// fight_clickattack_internal_test.go —— "战斗中直接点敌方 = 普通攻击" 的解析守卫。
//
// 客户端事实（_offline/exported/game/fight）：
//   - fight_const.lua.dec:29  SKILL_ATTACK = "1000000"
//   - manager/fight_select_mgr.lua.dec:1682-1693  未选技能时点敌方 →
//     cmd = CMD_SKILL("skill")、skill_id = SKILL_ATTACK("1000000")
//   - 同文件 1748-1750 / 1547  以此二值发 325
//
// 所以"点敌人"在 wire 上是 skill+1000000，而非 attack。修复前 1000000 不在
// 玩家技能表，resolveSkill 按"表外 → 防御兜底"，玩家点敌人等于待机一回合。

import "testing"

// TestClickEnemyIsPlainAttack 点敌方 → 产出普攻 CastPlan（与 cmd="attack" 同口径）。
func TestClickEnemyIsPlainAttack(t *testing.T) {
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: clientPlainAttackSkillID, Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("点敌方 Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("点敌方应产出 1 个普攻 CastPlan，实得 %d（0 说明又掉进防御兜底）", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != attackSkillID || plan.Force != 2 || plan.Order != 13 {
		t.Fatalf("普攻计划字段不符: %+v", plan)
	}
	g := plan.Groups[0]
	if len(g.Rows) != 1 || g.Rows[0].Target != 900001 || g.Rows[0].Value != -testIAttack {
		t.Fatalf("应打出 iAttack 伤害到 900001: %+v", g)
	}
	if len(g.Percents) != 2 || g.Percents[0].Prop != "iHp" || g.Percents[0].Value != 5000-testIAttack ||
		g.Percents[1].Prop != "iHpPercent" || g.Percents[1].Value != testHpPct(testIAttack) {
		t.Fatalf("应带成对血量绝对值与血条 15 行: %+v", g.Percents)
	}
	if ctx.HasFlag(100001, FlagDefending) {
		t.Fatal("点敌方不应置防御标志")
	}
}

// TestClickTeammateIsAttacked 点队友要真打到队友身上（用户口径：点谁打谁，
// 不做阵营过滤）。队友 100002 在 force=1/order=9，与施法者同阵营。
func TestClickTeammateIsAttacked(t *testing.T) {
	ctx := newSkillCtx()
	ctx.RegisterAt(100002, UnitHero, 1, 9)
	src := ctx.src.(*stubUnitSource)
	src.hps[100002] = [2]int32{3000, 3000}
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: clientPlainAttackSkillID, Force: 1, Order: 9,
	})
	if err != nil {
		t.Fatalf("点队友不应报错: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("点队友应产出 1 个普攻计划（要真打到队友），实得 %d", len(plans))
	}
	if plans[0].Groups[0].Rows[0].Target != 100002 {
		t.Fatalf("伤害应落在队友 100002 身上: %+v", plans[0].Groups[0].Rows)
	}
}

// TestClickSelfIsGuarded 点自己不算攻击（防误触自残），置防御、零计划。
func TestClickSelfIsGuarded(t *testing.T) {
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: clientPlainAttackSkillID, Force: 1, Order: 8,
	})
	if err != nil {
		t.Fatalf("点自己不应报错: %v", err)
	}
	if len(plans) != 0 {
		t.Fatalf("点自己不应产出攻击计划，实得 %d 个", len(plans))
	}
	if !ctx.HasFlag(100001, FlagDefending) {
		t.Fatal("点自己应按防御处理（置 FlagDefending）")
	}
}

// TestClickAttackBadTarget 目标位不存在 → error（不静默改打别人）。
func TestClickAttackBadTarget(t *testing.T) {
	ctx := newSkillCtx()
	if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: clientPlainAttackSkillID, Force: 2, Order: 99,
	}); err == nil {
		t.Fatal("无效目标位应 error")
	}
}

// TestClickAttackSummon 灵兽点敌方同样按普攻（op 是灵兽 fighter_id）。
func TestClickAttackSummon(t *testing.T) {
	ctx := newSkillCtx()
	ctx.RegisterAt(700001, UnitSummon, 1, 9)
	src := ctx.src.(*stubUnitSource)
	src.attrs[700001] = map[string]uint64{"iAttack": 120}
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 700001, Action: "skill", SkillID: clientPlainAttackSkillID, Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("灵兽点敌方 Resolve 失败: %v", err)
	}
	if len(plans) != 1 || plans[0].CasterID != 700001 {
		t.Fatalf("灵兽点敌方应产出 1 个普攻计划: %+v", plans)
	}
	if plans[0].Groups[0].Rows[0].Value != -120 {
		t.Fatalf("灵兽普攻伤害应为自身 iAttack=120: %+v", plans[0].Groups[0].Rows)
	}
}

// TestClickAttackRealSkillUnaffected 选好技能再点敌人仍走技能公式（不能被普攻分支吃掉）。
func TestClickAttackRealSkillUnaffected(t *testing.T) {
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("技能 Resolve 失败: %v", err)
	}
	if len(plans) != 1 || plans[0].SkillID != "1110103" {
		t.Fatalf("选技能点敌人应施放该技能: %+v", plans)
	}
}
