package fs2server

// fight_skill_drop_fix_internal_test.go —— 技能「没动画/放不出」两根因回归：
// ① 同组重复挂状态导致 composer 拒整条计划；② 原目标死亡后不重定向。

import (
	fightpkg "fs2server/internal/fight"
	"testing"
)

// 同一动作组重复挂同一状态应合并为一条 50 行，而不是拒整条技能计划。
func TestComposeDuplicateStateMerged(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	bout := int32(4)
	plan := &CastPlan{
		CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
		Groups: []ActionGroup{{
			Rows:     []EffectRow{{Target: 900001, Value: -100, Kind: "hp", Hit: true}},
			Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 90}},
			Addons: []AddonRow{
				{Target: 900001, Key: "huozhong", Bout: &bout},
				{Target: 900001, Key: "huozhong", Bout: &bout},
			},
		}},
	}
	cmds, err := ComposeCast(plan, tables)
	if err != nil {
		t.Fatalf("重复挂状态不应拒整条计划: %v", err)
	}
	n := 0
	for _, c := range cmds {
		if len(c) >= 3 && c[0].(int) == 50 && c[2] == "huozhong" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("同组 huozhong 50 行应合并为 1 条，实得 %d", n)
	}
}

// 原目标死亡时，敌对单体技能应重定向到存活敌人。
func TestRetargetLivingEnemy(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	fs.Enemies[0].HP = 0 // 900001（站位 13）死亡
	cmd := FightCmd{OpID: 100003, SkillID: "1510802", Force: 2, Order: 13}
	if !retargetLivingEnemy(fs.Ctx, &cmd) {
		t.Fatal("应能找到存活的敌方目标")
	}
	if cmd.Force != 2 || cmd.Order != 8 {
		t.Fatalf("应改打存活的 900002（force=2 order=8），实得 force=%d order=%d", cmd.Force, cmd.Order)
	}
}
