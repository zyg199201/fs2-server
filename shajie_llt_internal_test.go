package fs2server

import (
	fightpkg "fs2server/internal/fight"
	"strings"
	"testing"
)

// shajie_llt_internal_test.go —— 玲珑塔两个新钩子的白盒测试（2026-12-14）。
//
// 覆盖用户拍板的两条原服机制：
//   1) 「遁龙桩锁着木吒」：木吒开战挂「无敌」，桩倒下的瞬间解封；
//   2) 「桩碎刷宝剑」：桩死亡时刷出完整编成的宝剑小怪（带攻击/防御/技能），
//      不是只有血量的分裂碎片。

// lltBattleForTest 构造玲珑塔二吒战的最小战场：木吒（未解无敌）+ 金吒 + 遁龙桩。
func lltBattleForTest(t *testing.T) (*Server, *session, <-chan []byte, *BattleState) {
	t.Helper()
	srv := &Server{}
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 1, Name: "队长", Level: 81, HPMax: 20000, HP: 20000, MPMax: 8000, MP: 8000, SceneState: SceneState{SceneID: 2302, PosX: 120, PosY: 240},
	}
	st.Normalize()
	st.FightSummonID, st.FightFabaoID = 0, 0
	sess.actor = &PlayerActor{UID: 1, State: st}

	fs := &BattleState{
		Active: true, Turn: 1,
		CD:             map[string]int32{},
		PendingCharges: map[int32]*CastPlan{},
		Sessions:       map[uint32]*session{},
	}
	p := &FightPlayer{
		UID: 1, St: st, HeroFID: 1, Order: fightSelfOrder,
		MaxHP: 20000, HP: 20000, MaxMP: 8000, MP: 8000,
	}
	fs.addPlayer(p)
	fs.Participants = []int32{1}
	fs.LeaderUID = 1

	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(1, UnitHero, 1, fightSelfOrder)
	fs.Enemies = []*FightEnemy{
		{ID: 900013, Name: "木吒", Shape: 32006, HP: 30000, MaxHP: 30000, MP: 5000, MaxMP: 5000,
			Order: 13, IsBoss: true, InvincibleWhile: "遁龙桩", Attack: 3000, Defence: 3600},
		{ID: 900016, Name: "金吒", Shape: 32006, HP: 35000, MaxHP: 35000, MP: 5000, MaxMP: 5000,
			Order: 16, IsBoss: true, Attack: 3200, Defence: 3600},
		{ID: 900008, Name: "遁龙桩", Shape: 25006, HP: 22000, MaxHP: 22000, MP: 4000, MaxMP: 4000,
			Order: 8, SupportOnly: true, Defence: 4500,
			LinkSpawn: []LinkSpawnSpec{
				{Name: "宝剑·甲", Shape: 32050, Order: 9, HP: 6000, Atk: 2400, Def: 2900, Speed: 132,
					Grade: 81, Skills: []string{"1110104"}, Bubble: "桩碎了，剑出鞘！"},
				{Name: "宝剑·乙", Shape: 32050, Order: 21, HP: 6000, Atk: 2400, Def: 2900, Speed: 132,
					Grade: 81, Skills: []string{"1110104"}},
			}},
	}
	fs.Ctx.RegisterAt(900013, UnitEnemy, 2, 13)
	fs.Ctx.RegisterAt(900016, UnitEnemy, 2, 16)
	fs.Ctx.RegisterAt(900008, UnitEnemy, 2, 8)
	fs.Ctx.SetSource(fs)
	// 生产路径由 StartFight 按 InvincibleWhile 挂「无敌」（见 fightflow.go 开战注册
	// 循环）；手工构图没有走那一步，这里显式补上。
	fs.Ctx.AddState(900013, &activeState{Key: "无敌"})

	fs.Sessions[1] = sess
	sess.battle = fs
	t.Cleanup(func() { fs.killTurnTimer() })
	return srv, sess, ch, fs
}

// TestLinkSpawnUnsealsInvincibleAndSpawnsSwords：桩死 → 木吒解封 + 两只宝剑入场，
// 且宝剑自带攻击/技能（不是白板碎片）。
func TestLinkSpawnUnsealsInvincibleAndSpawnsSwords(t *testing.T) {
	srv, sess, ch, fs := lltBattleForTest(t)
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗表: %v", err)
	}

	// 开场契约：木吒吃「无敌」，且因为不是永久无敌，仍计入必须击杀。
	if !fs.Ctx.HasState(900013, "无敌") {
		t.Fatal("木吒开战应挂无敌（invincible_while 遁龙桩）")
	}
	if fs.Enemies[0].Invincible {
		t.Fatal("木吒不应是永久无敌")
	}
	if got := fs.aliveMustKillEnemies(); got != 3 {
		t.Fatalf("必须击杀存活数=%d want 3（木吒/金吒/桩）", got)
	}

	// 桩死：解封 + 刷两只宝剑。
	fs.Enemies[2].HP = 0
	srv.Fight().spawnSplits(sess, tables, []int32{900008})
	if fs.Ctx.HasState(900013, "无敌") {
		t.Fatal("桩倒下后木吒应解封")
	}
	if fs.Enemies[0].InvincibleWhile != "" {
		t.Fatal("解封后 InvincibleWhile 应清空，避免重复 RemoveState")
	}
	if len(fs.Enemies) != 5 {
		t.Fatalf("桩碎后敌方单位数=%d want 5", len(fs.Enemies))
	}
	spawned := 0
	for _, e := range fs.Enemies[3:] {
		if e.Name != "宝剑·甲" && e.Name != "宝剑·乙" {
			t.Fatalf("刷出的单位名不对：%q", e.Name)
		}
		if e.Attack != 2400 || e.Defence != 2900 || e.SpeedOverride != 132 {
			t.Fatalf("%s 属性未带全：atk=%d def=%d speed=%d", e.Name, e.Attack, e.Defence, e.SpeedOverride)
		}
		if len(e.Skills) == 0 {
			t.Fatalf("%s 应带技能（不能是白板碎片）", e.Name)
		}
		if e.Order != 9 && e.Order != 21 {
			t.Fatalf("%s 站位 order=%d 不在编成里", e.Name, e.Order)
		}
		if hp, _, _ := fs.Ctx.HPInfoOf(e.ID); hp <= 0 {
			t.Fatalf("%s 未注册进回合上下文（id=%d）", e.Name, e.ID)
		}
		spawned++
	}
	if spawned != 2 {
		t.Fatalf("应刷 2 只宝剑，实得 %d", spawned)
	}
	// 客户端必须收到 40 入场帧，否则场上多两只看不见的单位。
	payload := joinedPayload(drainFrames(ch, 2000))
	if !strings.Contains(payload, "宝剑·甲") || !strings.Contains(payload, "iHpMax,6000") {
		t.Fatalf("宝剑入场帧/血条帧缺失：%s", payload)
	}
}

// TestLinkSpawnOnlyOnce：刷完即清 LinkSpawn，重复走死亡结算不会再刷第二波。
func TestLinkSpawnOnlyOnce(t *testing.T) {
	srv, sess, _, fs := lltBattleForTest(t)
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗表: %v", err)
	}
	fs.Enemies[2].HP = 0
	srv.Fight().spawnSplits(sess, tables, []int32{900008})
	n := len(fs.Enemies)
	srv.Fight().spawnSplits(sess, tables, []int32{900008})
	if len(fs.Enemies) != n {
		t.Fatalf("重复结算又刷了一波：%d → %d", n, len(fs.Enemies))
	}
}

// TestLltFlowValidation 校验「配错在启动期就报」：
// invincible_while 指向不存在/自己、link_death_spawn 缺名称/站位撞号/再嵌套一层。
func TestLltFlowValidation(t *testing.T) {
	base := func() ShajieFlowFight {
		spawn := ShajieFlowUnit{Name: "宝剑·甲", Shape: 32050, Role: ShajieUnitEnemy, Order: 9, HP: 6000}
		return ShajieFlowFight{
			Quest: "sj_lltM104",
			Units: []ShajieFlowUnit{
				{Name: "木吒", Shape: 32006, Role: ShajieUnitEnemy, Order: 13, HP: 30000, Boss: true},
				{Name: "遁龙桩", Shape: 25006, Role: ShajieUnitEnemy, Order: 8, HP: 22000,
					SupportOnly: true, LinkDeathSpawn: []ShajieFlowUnit{spawn}},
			},
		}
	}

	ok := base()
	ok.Units[0].InvincibleWhile = "遁龙桩"
	if err := validateShajieFlowFight(ok); err != nil {
		t.Fatalf("合规编成应通过：%v", err)
	}

	bad := base()
	bad.Units[0].InvincibleWhile = "不存在的桩"
	if err := validateShajieFlowFight(bad); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("指向不存在的单位应拦下：%v", err)
	}

	self := base()
	self.Units[0].InvincibleWhile = "木吒"
	if err := validateShajieFlowFight(self); err == nil || !strings.Contains(err.Error(), "自己") {
		t.Fatalf("指向自己应拦下：%v", err)
	}

	both := base()
	both.Units[0].Invincible = true
	both.Units[0].InvincibleWhile = "遁龙桩"
	if err := validateShajieFlowFight(both); err == nil {
		t.Fatal("永久无敌与未解无敌不能同配")
	}

	dup := base()
	dup.Units[1].LinkDeathSpawn[0].Order = 13
	if err := validateShajieFlowFight(dup); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("站位撞号应拦下：%v", err)
	}

	blank := base()
	blank.Units[1].LinkDeathSpawn[0].Name = ""
	if err := validateShajieFlowFight(blank); err == nil {
		t.Fatal("刷出的单位缺 name 应拦下")
	}

	nested := base()
	nested.Units[1].LinkDeathSpawn[0].LinkDeathSpawn = []ShajieFlowUnit{
		{Name: "宝剑·孙", Shape: 32050, Role: ShajieUnitEnemy, Order: 4, HP: 3000},
	}
	if err := validateShajieFlowFight(nested); err == nil || !strings.Contains(err.Error(), "一层") {
		t.Fatalf("死亡刷怪不应允许再嵌套：%v", err)
	}

	noHP := base()
	noHP.Units[1].LinkDeathSpawn[0].HP = 0
	if err := validateShajieFlowFight(noHP); err == nil {
		t.Fatal("刷出的单位没血应拦下")
	}
}
