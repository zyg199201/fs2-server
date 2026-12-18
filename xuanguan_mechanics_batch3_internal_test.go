package fs2server

// xuanguan_mechanics_batch3_internal_test.go —— 第三批机制（召唤献祭/阶段变身，设计 §8.3）。

import (
	"strings"
	"testing"
)

// 1. 召唤献祭：每 2 回合召唤 1 只小怪；下个献祭回合小怪死亡、召唤者回血加攻。
func TestMechSummon(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("summon")
	m.summonID = 900002
	fs.Ctx.Mech = m
	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if len(m.summonedIDs) != 1 {
		t.Fatalf("第 2 回合应召唤 1 只，实得 %d", len(m.summonedIDs))
	}
	if len(fs.Enemies) != 3 {
		t.Fatalf("敌方应增加到 3 只，实得 %d", len(fs.Enemies))
	}
	minion := m.summonedIDs[0]
	if mo := fs.enemyByID(minion); mo == nil || mo.Shape != 25002 {
		t.Fatalf("献祭傀儡应使用傀儡娃娃外形 25002，实得 %+v", mo)
	}
	// 第 4 回合：献祭并再次召唤。
	summoner := fs.enemyByID(900002)
	summoner.HP = 500
	fs.Turn = 4
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if mo := fs.enemyByID(minion); mo == nil || mo.HP != 0 {
		t.Fatalf("召唤物应被献祭死亡，实得 %+v", mo)
	}
	if summoner.HP != 600 {
		t.Fatalf("献祭应回 10%% 最大气血（500→600），实得 %d", summoner.HP)
	}
	if m.summonBuffs != 1 {
		t.Fatalf("献祭应叠 1 层加攻，实得 %d", m.summonBuffs)
	}
	if len(m.summonedIDs) != 1 {
		t.Fatalf("献祭同回合应再召唤 1 只，实得 %d", len(m.summonedIDs))
	}
}

// 2. 阶段变身：Boss 血量降到 50% 以下进入二阶段（改名/加速/护盾）。
func TestMechTransform(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("transform")
	m.transformBossID = 900001
	fs.Ctx.Mech = m
	fs.Enemies[0].HP = 500 // 50%
	fs.Turn = 3
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if !m.transformDone {
		t.Fatal("Boss 血量到 50% 应触发变身")
	}
	if !strings.HasPrefix(fs.Enemies[0].Name, "变身·") {
		t.Fatalf("变身后名字应带前缀，实得 %q", fs.Enemies[0].Name)
	}
	if spd, _ := fs.Ctx.AttrOf(900001, "iSpeed"); spd != 16 {
		t.Fatalf("变身后速度应 +30%%（13→16），实得 %d", spd)
	}
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng.mechIncomingDamage(900001, 1000); dmg != 700 {
		t.Fatalf("二阶段护盾应减伤 30%%（700），实得 %d", dmg)
	}
}
