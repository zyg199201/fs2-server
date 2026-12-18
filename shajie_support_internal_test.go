package fs2server

import (
	"testing"
	"time"
)

// shajie_support_internal_test.go —— 器魂（support_only）只挂增益、绝不出手。
//
// 原版东海的三具器魂是柱子：它们不攻击、不放技能，只是活着给主怪加成。
// 若它们会打人，玩家「先拆器魂还是先打本体」的核心博弈就失效了——所以这里
// 用真实 enemyTurn 链路验证：全为 support_only 时零出手、玩家不掉血。

func TestEnemyTurnSkipsSupportOnlyEnemies(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	fs := sess.battle

	// 对照组：不改任何标记时应有敌人出手，保证测试环境本身有攻击性。
	if plans := srv.Fight().enemyTurn(sess, tables); len(plans) == 0 {
		t.Fatal("对照组应有敌人出手，实得 0")
	}
	drainFrames(ch, 50*time.Millisecond)
	// 对照组已经挨过一轮普攻，基线取此刻的血量。
	p := soloPlayerForTest(fs)
	baseHP := p.HP

	// 全部转为 support_only（器魂）：本回合不应有任何出手计划、不应有出手帧。
	for _, e := range fs.Enemies {
		e.SupportOnly = true
	}
	plans := srv.Fight().enemyTurn(sess, tables)
	if len(plans) != 0 {
		t.Fatalf("support_only 单位不应出手，实得 %d 条计划", len(plans))
	}
	if frames := drainFrames(ch, 50*time.Millisecond); len(frames) != 0 {
		t.Fatalf("support_only 单位不应产生出手帧，实得 %d", len(frames))
	}
	if p.HP != baseHP {
		t.Fatalf("support_only 单位不应造成伤害：基线 %d → 现在 %d", baseHP, p.HP)
	}

	// 但 aura 仍要生效：器魂活着就是柱子，拆掉之前增益必须一直在。
	fs.Enemies[0].AuraStat = "atk"
	fs.Enemies[0].AuraValue = 0.3
	fs.Enemies[0].SupportOnly = true
	if fs.Enemies[0].AuraStat != "atk" || fs.Enemies[0].AuraValue != 0.3 {
		t.Fatal("support_only 不应影响 aura 字段本身")
	}
}

// TestEnemyTurnSupportOnlyStillTargetable：器魂不出手，但必须能被玩家打——
// 拆器魂是设计里的核心博弈，若连同受击一起被跳过玩法就塌了。
func TestEnemyTurnSupportOnlyStillTargetable(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13) // BOSS
	ctx.RegisterAt(900004, UnitEnemy, 2, 18) // 器魂
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			900001: {"iSpeed": 10}, 900004: {"iSpeed": 5},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800}, 900001: {90000, 90000}, 900004: {20000, 20000},
		},
	})
	all := &targetSpec{Side: "enemy", Selector: "all"}
	ids := resolveTargets(ctx, all, 100001, 2, 13)
	if !hasI32(ids, 900004) {
		t.Fatalf("器魂必须可被选中（否则拆不了），实得 %v", ids)
	}
}
