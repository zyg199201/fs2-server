package fs2server

// xuanguan_revive_entity_internal_test.go —— 机制复活/召唤的实体一致性回归。
//
// 背景（卡怪根因）：客户端执行 82 时 del_fighter 会把 fighter 从场景与列表里
// 删掉。假死与护主复活此前只发「4 加血」，服务端把怪救活、客户端却看不到它：
// 玩家没有目标可打，checkVictory 又判定敌方存活 —— 战斗永远停在原地。
// 同生共死早已改成 62+40 重建实体（见 twin_revive_internal_test.go），这里把
// 假死 / 护主复活也钉在同一口径上。

import (
	fightpkg "fs2server/internal/fight"
	"strings"
	"testing"
	"time"
)

func reviveFixture(t *testing.T, ids ...string) (*Server, *session, <-chan []byte, *BattleState, *fightpkg.FightTables) {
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
	e1 := &FightEnemy{ID: 900001, Name: "甲", HP: 5000, MaxHP: 5000, MP: 100, MaxMP: 100, Order: 13, Attack: 100, Speed: 100, Shape: 22003}
	e2 := &FightEnemy{ID: 900002, Name: "乙", HP: 5000, MaxHP: 5000, MP: 100, MaxMP: 100, Order: 8, Attack: 100, Speed: 100, Shape: 25007}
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
	m := mechRuntime(ids...)
	fs.Ctx.Mech = m
	t.Cleanup(func() { drainFrames(ch, 10*time.Millisecond) })
	return srv, sess, ch, fs, mustFightTables(t)
}

func framesText(ch <-chan []byte, wait time.Duration) string {
	frames := drainFrames(ch, wait)
	out := ""
	for _, f := range frames {
		out += fightMsgPayload(f) + "\n"
	}
	return out
}

func killPlan(target int32) *CastPlan {
	return &CastPlan{CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Rows: []EffectRow{{Target: target, Value: -99999, Kind: "hp", Hit: true}}}}}
}

// 假死：首次死亡必须在客户端重建实体并停在 1 点气血（可补刀），不是凭空消失。
func TestFeignDeathRebuildsEntity(t *testing.T) {
	srv, sess, ch, fs, tables := reviveFixture(t, "feign")
	m := fs.Ctx.Mech
	m.feignID = 900002

	srv.Fight().castPlan(sess, killPlan(900002), tables)

	if hp := fs.enemyByID(900002).HP; hp != 1 {
		t.Fatalf("假死应按 1 点气血维持，实得 %d", hp)
	}
	if m.feignPending == 0 {
		t.Fatal("假死未登记到期回合")
	}
	if m.canFinish(fs) {
		t.Fatal("假死期间不该允许收场")
	}

	all := framesText(ch, 120*time.Millisecond)
	for _, want := range []string{"62,900002,", "40,900002,"} {
		if !strings.Contains(all, want) {
			t.Fatalf("假死复活缺实体重建帧 %q：\n%s", want, all)
		}
	}
}

// 假死补刀：补刀后按永久死亡处理，战斗可以收场（不再无限等待复活）。
func TestFeignFinishAfterKillingBlow(t *testing.T) {
	srv, sess, ch, fs, tables := reviveFixture(t, "feign")
	m := fs.Ctx.Mech
	m.feignID = 900002
	srv.Fight().castPlan(sess, killPlan(900002), tables)
	drainFrames(ch, 60*time.Millisecond)

	// 走真实伤害入口（补刀特判在 mechIncomingDamage 里，裸计划不会触发）。
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001, SkillID: "1110103"}}
	if dmg := eng.emitDamage(900002, 99999, true); dmg != 1 {
		t.Fatalf("假死期间任何伤害都应致命（1 点），实得 %d", dmg)
	}
	plan := &CastPlan{CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Rows: eng.g.Rows, Percents: eng.g.Percents}}}
	srv.Fight().castPlan(sess, plan, tables)

	if hp := fs.enemyByID(900002).HP; hp != 0 {
		t.Fatalf("补刀后应永久死亡，实得 HP=%d", hp)
	}
	if m.feignPending != 0 {
		t.Fatalf("补刀后假死登记应清除，实得 %d", m.feignPending)
	}
	if !m.canFinish(fs) {
		t.Fatal("假死已补刀，战斗应允许收场")
	}
}

// 护主复活：命匣把 Boss 复活时同样要重建实体（62→40→15），否则 Boss 隐形卡怪。
func TestGuardianReviveRebuildsEntity(t *testing.T) {
	srv, sess, ch, fs, tables := reviveFixture(t, "guardian")
	m := fs.Ctx.Mech
	m.guardianBossID = 900001
	m.guardianGuardID = 900002

	srv.Fight().castPlan(sess, killPlan(900001), tables)
	if m.guardianPending == 0 {
		t.Fatal("Boss 死亡且命匣存活时应登记待复活")
	}
	if m.canFinish(fs) {
		t.Fatal("待复活期间不该允许收场")
	}
	drainFrames(ch, 60*time.Millisecond)

	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)

	boss := fs.enemyByID(900001)
	if boss.HP <= 0 {
		t.Fatalf("护主应把 Boss 复活，实得 HP=%d", boss.HP)
	}
	if boss.HP != boss.MaxHP {
		t.Fatalf("护主复活应满血，实得 %d/%d", boss.HP, boss.MaxHP)
	}
	if m.guardianPending != 0 {
		t.Fatalf("复活落地后待复活标记应清空，实得 %d", m.guardianPending)
	}
	if !m.canFinish(fs) {
		t.Fatal("复活落地、待复活已清空后 canFinish 应放行")
	}

	all := framesText(ch, 120*time.Millisecond)
	for _, want := range []string{"62,900001,", "40,900001,"} {
		if !strings.Contains(all, want) {
			t.Fatalf("护主复活缺实体重建帧 %q：\n%s", want, all)
		}
	}
}

// 血线锁兜底：配表只有 1 个非 Boss 单位时，清掉它必须解锁，不能永久锁在 20%。
func TestHpLockUnlocksWithSingleGuard(t *testing.T) {
	_, _, _, fs, _ := reviveFixture(t, "hp_lock")
	m := fs.Ctx.Mech
	m.hpLockBossID = 900001
	m.hpLockGuards = []int32{900002}
	fs.Enemies[1].HP = 0

	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if floor := eng.hpLockFloor(m); floor != 0 {
		t.Fatalf("唯一的护卫已死，血线锁应完全解锁，实得 floor=%d", floor)
	}
}

// 跳层保底：最好成绩等于当前层时，仍可花元宝跳过当前这一层（否则该功能永远不可用）。
func TestSkipLevelFallsBackToOneFloor(t *testing.T) {
	st := &PlayerState{UID: 1, XuanGuanState: XuanGuanState{XuanGuanLevel: 5, XuanGuanBestLevel: 5}, Yuanbao: 100}
	if max := maxSkipLevel(st); max != 6 {
		t.Fatalf("可跳上限应为当前层+1=6，实得 %d", max)
	}
	if err := canSkipLevel(st, 6); err != nil {
		t.Fatalf("应允许跳当前这一层：%v", err)
	}
	if err := canSkipLevel(st, 7); err == nil {
		t.Fatal("不允许一次跳两层")
	}

	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	sess.actor = &PlayerActor{UID: 1, State: st}
	if err := doSkipLevel(sess, 6); err != nil {
		t.Fatalf("跳层失败：%v", err)
	}
	if st.XuanGuanLevel != 6 || st.XuanGuanBestLevel != 6 {
		t.Fatalf("跳层后层数/最好成绩应同步到 6，实得 %d/%d", st.XuanGuanLevel, st.XuanGuanBestLevel)
	}
	if st.XuanGuanBestAt == 0 {
		t.Fatal("刷新最好成绩应记下达成时间（排行榜同层排序用）")
	}
}

// 跳层封顶（运营口径 2026-12-14）：最多跳到第 90 层，91 层起必须自己打。
func TestSkipLevelCappedAt90(t *testing.T) {
	// 历史最好成绩已到 95：可跳范围被 90 封顶。
	st := &PlayerState{UID: 1, XuanGuanState: XuanGuanState{XuanGuanLevel: 85, XuanGuanBestLevel: 95}, Yuanbao: 1000}
	if max := maxSkipLevel(st); max != 90 {
		t.Fatalf("可跳上限应封顶 90，实得 %d", max)
	}
	if err := canSkipLevel(st, 90); err != nil {
		t.Fatalf("应允许跳到 90 层：%v", err)
	}
	if err := canSkipLevel(st, 91); err == nil {
		t.Fatal("不应允许跳到 91 层")
	}

	// 已经站在 90 层时不再提供跳层入口（上限不大于当前层）。
	st2 := &PlayerState{UID: 2, XuanGuanState: XuanGuanState{XuanGuanLevel: 90, XuanGuanBestLevel: 100}}
	if max := maxSkipLevel(st2); max != 90 {
		t.Fatalf("90 层可跳上限应为 90，实得 %d", max)
	}
	if err := canSkipLevel(st2, 91); err == nil {
		t.Fatal("90 层不允许再跳")
	}

	// 历史最好 100、当前 60：也不能借最好成绩跳进 91 层以上。
	st3 := &PlayerState{UID: 3, XuanGuanState: XuanGuanState{XuanGuanLevel: 60, XuanGuanBestLevel: 100}, Yuanbao: 1000}
	if err := canSkipLevel(st3, 95); err == nil {
		t.Fatal("历史最好 100 也不应允许跳到 95")
	}
}

// 速度加成取真实 iSpeed（站位号或 SpeedOverride），不是 FightEnemy.Speed。
func TestMechEnrageUsesSpeedStat(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	fs.Turn = 8
	fs.Enemies[1].SpeedOverride = 200
	fs.Ctx.Mech = mechRuntime("enrage")
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	// enemyAttrs 的 iSpeed = 200（SpeedOverride 优先于站位号），+30% 应为 60，
	// 合计 260；旧实现取 e.Order（8）只会加 2。
	if spd, _ := fs.Ctx.AttrOf(900002, "iSpeed"); spd != 260 {
		t.Fatalf("速度 +30%% 应基于 iSpeed=200 得到 60（合计 260），实得 %d", spd)
	}
}

// 假死期间「无法行动」（设计 §9.3）：1 血实体不得照常出手，否则假死窗口
// 变成白送一整回合伤害，与设计不符。
func TestFeignUnitCannotActWhilePending(t *testing.T) {
	srv, sess, ch, fs, tables := reviveFixture(t, "feign")
	m := fs.Ctx.Mech
	m.feignID = 900002
	srv.Fight().castPlan(sess, killPlan(900002), tables)
	drainFrames(ch, 60*time.Millisecond)
	if m.feignPending == 0 {
		t.Fatal("前置失败：假死应已登记")
	}

	for _, p := range srv.Fight().enemyTurn(sess, tables) {
		if p.CasterID == 900002 {
			t.Fatal("假死单位不应出手")
		}
	}
}

// 反拖时间硬约束（设计 §7.3）：带复活/假死/血线锁的 2 机制层，另一个机制必须
// 是狂暴计时或倒计时自爆，否则玩家清完后排可能被无限拖住。
func TestStallProneMechanicPairsWithTimer(t *testing.T) {
	f := LoadXuanGuanMechanics()
	for level := int32(5); level <= 100; level++ {
		if !(level%f.Rules.SecondEvery == 0 || xuanGuanMechIsBossLevel(f, level)) {
			continue
		}
		defs := SelectXuanGuanMechanics(level)
		hasStall, hasTimer := false, false
		for _, d := range defs {
			if xuanGuanStallProne(d.ID) {
				hasStall = true
			}
			if xuanGuanStallTimer(d.ID) {
				hasTimer = true
			}
		}
		if hasStall && !hasTimer {
			t.Fatalf("第%d层带拖延类机制却无反拖时间解：%v", level, defs)
		}
	}
}
