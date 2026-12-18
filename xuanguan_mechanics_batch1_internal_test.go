package fs2server

// xuanguan_mechanics_batch1_internal_test.go —— 第一批 13 个机制行为测试（设计 §8.1）。

import (
	fightpkg "fs2server/internal/fight"
	"testing"
	"time"
)

// mechBattleFixture 构造最小玄关战斗：1 名玩家 + 2 名敌人，Ctx 实时源接 fs。
func mechBattleFixture(t *testing.T) (*Server, *session, *BattleState, *fightpkg.FightTables) {
	t.Helper()
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100001, sess)
	ctx := NewTurnCtx()
	hero := &FightPlayer{
		UID: 100001, HeroFID: 100001, Order: 8,
		HP: 10000, MaxHP: 10000, MP: 1000, MaxMP: 1000,
		St: &PlayerState{UID: 100001, Name: "测试", Skills: []uint32{1110103, 1110203, 1110301}},
	}
	e1 := &FightEnemy{ID: 900001, Name: "甲", HP: 1000, MaxHP: 1000, MP: 100, MaxMP: 100, Order: 13, Attack: 100}
	e2 := &FightEnemy{ID: 900002, Name: "乙", HP: 1000, MaxHP: 1000, MP: 100, MaxMP: 100, Order: 8, Attack: 100}
	fs := &BattleState{
		Active: true, Turn: 1, Mode: FightModeXuanGuan, XuanGuanLevel: 10,
		Ctx:      ctx,
		Enemies:  []*FightEnemy{e1, e2},
		Players:  map[uint32]*FightPlayer{100001: hero},
		Sessions: map[uint32]*session{100001: sess},
	}
	sess.battle = fs
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.RegisterAt(900002, UnitEnemy, 2, 8)
	ctx.SetSource(fs)
	t.Cleanup(func() { drainFrames(ch, 10*time.Millisecond) })
	return srv, sess, fs, mustFightTables(t)
}

func mechRuntime(ids ...string) *xuanGuanMechRuntime {
	m := &xuanGuanMechRuntime{
		ids:          map[string]bool{},
		deathLinkDR:  map[int32]int32{},
		executeMarks: map[int32]int32{},
		tauntRounds:  map[int32]int32{},
	}
	for _, id := range ids {
		m.ids[id] = true
	}
	return m
}

// 1. 复仇亡语：敌人死亡后剩余敌人加攻/加速，最多叠 2 层。
func TestMechRevenge(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Ctx.Mech = mechRuntime("revenge")
	fs.Enemies[0].HP = 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	m := fs.Ctx.Mech
	if m.revengeStacks != 1 {
		t.Fatalf("复仇应叠 1 层，实得 %d", m.revengeStacks)
	}
	if atk, _ := fs.Ctx.AttrOf(900002, "iAttack"); atk != 130 {
		t.Fatalf("剩余敌人攻击应 +30%% = 130，实得 %d", atk)
	}
}

// 2. 倒计时自爆：引信归零对全队造成 30% 最大气血并自毁。
func TestMechBomb(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("bomb")
	m.bombID, m.bombFuse = 900001, 1
	fs.Ctx.Mech = m
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if hp := fs.Players[100001].HP; hp != 7000 {
		t.Fatalf("自爆应扣 30%% 最大气血，玩家剩余 %d", hp)
	}
	if fs.Enemies[0].HP != 0 {
		t.Fatalf("自爆怪应自毁，实得 HP=%d", fs.Enemies[0].HP)
	}
	if m.bombID != 0 {
		t.Fatalf("自爆后应清除 bombID")
	}
}

// 3. 阵眼图腾：其他敌人受到伤害 -30%。
func TestMechTotem(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("totem")
	m.totemID = 900002
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 900001}}
	if dmg := eng.emitDamage(900001, 1000, true); dmg != 700 {
		t.Fatalf("阵眼减伤 30%% 后应为 700，实得 %d", dmg)
	}
	// 阵眼自身不减伤。
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 900001}}
	if dmg := eng2.emitDamage(900002, 1000, true); dmg != 1000 {
		t.Fatalf("阵眼自身不减伤，应为 1000，实得 %d", dmg)
	}
}

// 4. 反击姿态：激活时被玩家伤害反弹 25%（单次上限 25% 玩家最大气血）。
func TestMechCounter(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("counter")
	m.counterOn = true
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	eng.mechAfterDamage(900001, 1000, true)
	found := false
	for _, r := range eng.g.Rows {
		if r.Target == 100001 && r.Value == -250 {
			found = true
		}
	}
	if !found {
		t.Fatalf("反击应反弹 250，实得 rows=%+v", eng.g.Rows)
	}
	// 未激活时不反弹。
	m.counterOn = false
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	eng2.mechAfterDamage(900001, 1000, true)
	if len(eng2.g.Rows) != 0 {
		t.Fatalf("未激活反击不应有伤害行，实得 %+v", eng2.g.Rows)
	}
}

// 5. 狂暴计时：第 8 回合起敌人攻击 +80%、速度 +30%。
func TestMechEnrage(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Turn = 8
	m := mechRuntime("enrage")
	fs.Ctx.Mech = m
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if !m.enraged {
		t.Fatal("第 8 回合应触发狂暴")
	}
	if atk, _ := fs.Ctx.AttrOf(900002, "iAttack"); atk != 180 {
		t.Fatalf("狂暴后攻击应为 180，实得 %d", atk)
	}
}

// 6. 法力燃烧：烧 15% 最大法力，见底时敌方回血 10%。
func TestMechManaBurn(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Players[100001].MP = 100
	fs.Enemies[0].HP = 500
	fs.Enemies[1].HP = 500
	fs.Ctx.Mech = mechRuntime("mana_burn")
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if mp := fs.Players[100001].MP; mp != 0 {
		t.Fatalf("法力应被烧到 0，实得 %d", mp)
	}
	if hp := fs.Enemies[0].HP; hp != 600 {
		t.Fatalf("法力见底应让敌人回血 10%%（500→600），实得 %d", hp)
	}
}

// 7. 技能冷却诅咒：每 3 回合随机延长玩家技能 CD。
func TestMechCDCurse(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Turn = 3
	fs.Ctx.SetCD(100001, "1110103", 2)
	fs.Ctx.Mech = mechRuntime("cd_curse")
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	sum := int32(0)
	for _, sid := range fs.Players[100001].St.Skills {
		if left, _ := fs.Ctx.CDLeft(100001, itoaSkill(sid)); left > 0 {
			sum += left
		}
	}
	if sum <= 2 {
		t.Fatalf("CD 诅咒应至少延长一个技能，CD 合计 %d", sum)
	}
}

func itoaSkill(v uint32) string {
	// 技能 id 均为 7 位数字，strconv 会引入额外依赖；手写转换足够。
	if v == 0 {
		return "0"
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// 8. 尸爆链：敌人死亡时对玩家造成 12% 最大气血伤害。
func TestMechCorpseBlast(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Ctx.Mech = mechRuntime("corpse_blast")
	fs.Enemies[0].HP = 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	if hp := fs.Players[100001].HP; hp != 8800 {
		t.Fatalf("尸爆应扣 12%% 最大气血（10000→8800），实得 %d", hp)
	}
}

// 9. 吸血：敌人造成直接伤害按 20% 回血。
func TestMechLifesteal(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	fs.Ctx.Mech = mechRuntime("lifesteal")
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 900001}}
	eng.mechAfterDamage(100001, 1000, true)
	found := false
	for _, r := range eng.g.Rows {
		if r.Target == 900001 && r.Kind == "hp" && r.Value == 200 {
			found = true
		}
	}
	if !found {
		t.Fatalf("吸血应给敌人回 200，实得 rows=%+v", eng.g.Rows)
	}
}

// 10. 禁疗图腾：图腾存活时玩家受治疗 -50%，图腾死亡解除。
func TestMechHealBlock(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("heal_block")
	m.healBlockID = 900002
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	eng.emitHeal(100001, 1000, false)
	if len(eng.g.Rows) != 1 || eng.g.Rows[0].Value != 500 {
		t.Fatalf("禁疗后治疗应为 500，实得 %+v", eng.g.Rows)
	}
	// 图腾死亡后恢复全额。
	fs.Enemies[1].HP = 0
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	eng2.emitHeal(100001, 1000, false)
	if len(eng2.g.Rows) != 1 || eng2.g.Rows[0].Value != 1000 {
		t.Fatalf("图腾死亡后治疗应为 1000，实得 %+v", eng2.g.Rows)
	}
}

// 11. 同命锁链：敌人死亡后其余敌人回血并获得 2 回合减伤。
func TestMechDeathLink(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Ctx.Mech = mechRuntime("death_link")
	fs.Enemies[0].HP = 0
	fs.Enemies[1].HP = 500
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	if hp := fs.Enemies[1].HP; hp != 750 {
		t.Fatalf("同命锁链应回血 25%%（500→750），实得 %d", hp)
	}
	if n := fs.Ctx.Mech.deathLinkDR[900002]; n != 2 {
		t.Fatalf("同命锁链减伤应持续 2 回合，实得 %d", n)
	}
}

// 12. 处决标记：每 3 回合标记玩家，到期低血受 50% 最大气血伤害。
func TestMechExecute(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Players[100001].HP = 3000 // 30% < 40%
	m := mechRuntime("execute")
	fs.Ctx.Mech = m
	fs.Turn = 3
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if n := m.executeMarks[100001]; n != 2 {
		t.Fatalf("第 3 回合应给玩家挂 2 回合处决，实得 %d", n)
	}
	fs.Turn = 4
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if n := m.executeMarks[100001]; n != 1 {
		t.Fatalf("处决应递减为 1，实得 %d", n)
	}
	fs.Turn = 5
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if hp := fs.Players[100001].HP; hp != 0 {
		t.Fatalf("处决到期且低于 40%% 应扣 50%% 最大气血（3000→0），实得 %d", hp)
	}
}

// 13. 护卫嘲讽：每 3 回合嘲讽玩家 2 回合，到期解除。
func TestMechTauntGuard(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("taunt_guard")
	m.guardID = 900001
	fs.Ctx.Mech = m
	fs.Turn = 1
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if by, ok := fs.Ctx.TauntBy(100001); !ok || by != 900001 {
		t.Fatalf("第 1 回合应被护卫嘲讽，实得 by=%d ok=%v", by, ok)
	}
	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if _, ok := fs.Ctx.TauntBy(100001); !ok {
		t.Fatal("嘲讽应持续到第 2 回合末")
	}
	fs.Turn = 3
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if _, ok := fs.Ctx.TauntBy(100001); ok {
		t.Fatal("嘲讽到期应解除")
	}
}
