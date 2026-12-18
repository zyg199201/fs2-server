package fs2server

// xuanguan_mechanics_batch2_internal_test.go —— 第二批 7 个机制行为测试（设计 §8.2）。

import (
	dungeoncfg "fs2server/internal/dungeon"
	"testing"
)

// 1. 同生共死：同一次行动只死 1 只 → 行动结束满血复活。
func TestMechTwinRevive(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("twin")
	m.twinIDs = []int32{900001, 900002}
	m.twinRevives = map[int32]int{}
	fs.Ctx.Mech = m
	fs.Enemies[0].HP = 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	// 语义变更（2026-12-08 用户口径）：复活延后到回合结束后、原位重建。
	// 死亡当刻只登记待复活，不再立刻回血——客户端执行 82 已 del_fighter，
	// 此时发 4 加血会打在不存在的对象上被静默丢弃（真机实证）。
	if hp := fs.Enemies[0].HP; hp != 0 {
		t.Fatalf("复活应延后到回合末，此刻不该恢复（实得 %d）", hp)
	}
	if _, queued := m.twinPending[900001]; !queued {
		t.Fatalf("未登记待复活：%v", m.twinPending)
	}
	if n := m.twinRevives[900001]; n != 1 {
		t.Fatalf("复活次数应为 1，实得 %d", n)
	}
	// 回合末冲刷后应满血复活
	srv.XuanGuan().flushTwinRevives(sess, tables)
	if hp := fs.Enemies[0].HP; hp != 1000 {
		t.Fatalf("回合末应满血复活（1000），实得 %d", hp)
	}
}

// 2. 同生共死：同一次行动两只全死 → 永久死亡，不复活。
func TestMechTwinPermanent(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("twin")
	m.twinIDs = []int32{900001, 900002}
	m.twinRevives = map[int32]int{}
	fs.Ctx.Mech = m
	fs.Enemies[0].HP, fs.Enemies[1].HP = 0, 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001, 900002}}},
	})
	if fs.Enemies[0].HP != 0 || fs.Enemies[1].HP != 0 {
		t.Fatalf("同一次行动全杀应永久死亡，实得 %d/%d", fs.Enemies[0].HP, fs.Enemies[1].HP)
	}
}

// 3. 护主复活：命匣存活时 Boss 死亡 → 下回合末满血复活。
func TestMechGuardianRevive(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("guardian")
	m.guardianBossID, m.guardianGuardID = 900001, 900002
	fs.Ctx.Mech = m
	fs.Enemies[0].HP = 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	if m.guardianPending != 2 {
		t.Fatalf("Boss 应在第 2 回合末复活，实得 pending=%d", m.guardianPending)
	}
	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if hp := fs.Enemies[0].HP; hp != 1000 {
		t.Fatalf("护主复活应回满气血（1000），实得 %d", hp)
	}
	if m.guardianRevives != 1 {
		t.Fatalf("复活次数应为 1，实得 %d", m.guardianRevives)
	}
}

// 4. 伤害转移：Boss 受击 60% 转给存活护卫。
func TestMechTransfer(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("transfer")
	m.transferBossID, m.transferGuardID = 900001, 900002
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	dmg := eng.mechIncomingDamage(900001, 1000)
	if dmg != 400 {
		t.Fatalf("Boss 自身应只承受 40%%（400），实得 %d", dmg)
	}
	found := false
	for _, r := range eng.g.Rows {
		if r.Target == 900002 && r.Kind == "hp" && r.Value == -600 {
			found = true
		}
	}
	if !found {
		t.Fatalf("护卫应承受 60%%（-600），实得 rows=%+v", eng.g.Rows)
	}
	// 护卫死亡后不再转移。
	fs.Enemies[1].HP = 0
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng2.mechIncomingDamage(900001, 1000); dmg != 1000 {
		t.Fatalf("护卫死亡后不再转移，应承伤 1000，实得 %d", dmg)
	}
}

// 5. 假死补刀：首次死亡进入假死（1 血），补刀永久死；未补刀回合末 50% 复活。
func TestMechFeign(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("feign")
	m.feignID = 900001
	fs.Ctx.Mech = m
	fs.Enemies[0].HP = 0
	srv.XuanGuan().xuanGuanAfterPlan(sess, tables, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	if fs.Enemies[0].HP != 1 {
		t.Fatalf("假死应以 1 点气血维持，实得 %d", fs.Enemies[0].HP)
	}
	if m.feignPending != 2 || !m.feignUsed {
		t.Fatalf("假死应待第 2 回合结算，实得 pending=%d used=%v", m.feignPending, m.feignUsed)
	}
	// 未补刀：回合末按 50% 复活。
	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if hp := fs.Enemies[0].HP; hp != 500 {
		t.Fatalf("未补刀应 50%% 复活（500），实得 %d", hp)
	}

	// 补刀：假死期间再受伤立即致命并取消复活。
	srv2, sess2, fs2, tables2 := mechBattleFixture(t)
	m2 := mechRuntime("feign")
	m2.feignID = 900001
	fs2.Ctx.Mech = m2
	srv2.XuanGuan().xuanGuanAfterPlan(sess2, tables2, &CastPlan{
		CasterID: 100001, SkillID: "1110103",
		Groups: []ActionGroup{{Dies: []int32{900001}}},
	})
	fs2.Enemies[0].HP = 0 // 模拟尸体
	m2.feignPending = 2
	fs2.Enemies[0].HP = 1
	eng := &engine{ctx: fs2.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng.mechIncomingDamage(900001, 10); dmg < 1 {
		t.Fatalf("假死补刀应造成致命伤害，实得 %d", dmg)
	}
	if m2.feignPending != 0 {
		t.Fatalf("补刀后应取消复活，实得 pending=%d", m2.feignPending)
	}
}

// 6. 血线锁：护卫未死时 Boss 不能跌破 50%；护卫配表不足 2 只时，清掉现有
// 护卫即解锁（否则 dead>=2 永不成立，Boss 永久锁在 20%，战斗收不了场）。
func TestMechHPLock(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("hp_lock")
	m.hpLockBossID = 900001
	m.hpLockGuards = []int32{900002}
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng.mechIncomingDamage(900001, 800); dmg != 500 {
		t.Fatalf("未清护卫应锁在 50%%（只承伤 500），实得 %d", dmg)
	}
	fs.Enemies[1].HP = 0 // 唯一护卫阵亡
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng2.mechIncomingDamage(900001, 900); dmg != 900 {
		t.Fatalf("唯一护卫已死应完全解锁（承伤 900），实得 %d", dmg)
	}
}

// 6b. 两档血线（设计 §8.2，生成器保证至少 2 个护卫）：清 1 个锁 20%，清 2 个解锁。
func TestMechHPLockTwoTiers(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	g3 := &FightEnemy{ID: 900003, Name: "丙", HP: 1000, MaxHP: 1000, Order: 20}
	fs.Enemies = append(fs.Enemies, g3)
	fs.Ctx.RegisterAt(900003, UnitEnemy, 2, 20)

	m := mechRuntime("hp_lock")
	m.hpLockBossID = 900001
	m.hpLockGuards = []int32{900002, 900003}
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng.mechIncomingDamage(900001, 800); dmg != 500 {
		t.Fatalf("两个护卫都在应锁 50%%（500），实得 %d", dmg)
	}
	fs.Enemies[1].HP = 0
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng2.mechIncomingDamage(900001, 900); dmg != 800 {
		t.Fatalf("清 1 个护卫应锁 20%%（800），实得 %d", dmg)
	}
	fs.Enemies[2].HP = 0
	eng3 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng3.mechIncomingDamage(900001, 900); dmg != 900 {
		t.Fatalf("清 2 个护卫应完全解锁（900），实得 %d", dmg)
	}
}

// 7. 护甲层数：8 层每层 10% 减伤，每次直接伤害破 1 层。
func TestMechArmor(t *testing.T) {
	_, _, fs, _ := mechBattleFixture(t)
	m := mechRuntime("armor")
	m.armorID = 900001
	m.armorLayers = 8
	fs.Ctx.Mech = m
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng.mechIncomingDamage(900001, 1000); dmg != 200 {
		t.Fatalf("8 层护甲应减伤 80%%（200），实得 %d", dmg)
	}
	eng.mechAfterDamage(900001, 200, true)
	if m.armorLayers != 7 {
		t.Fatalf("受击后应破 1 层（7），实得 %d", m.armorLayers)
	}
	eng2 := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if dmg := eng2.mechIncomingDamage(900001, 1000); dmg != 300 {
		t.Fatalf("7 层护甲应减伤 70%%（300），实得 %d", dmg)
	}
}

// 8. 模仿：记录玩家有害技能，下回合可复制（非伤害/控制不记录）。
func TestMechMimic(t *testing.T) {
	srv, sess, fs, tables := mechBattleFixture(t)
	m := mechRuntime("mimic")
	m.mimicID = 900001
	fs.Ctx.Mech = m
	m.notePlayerHarmfulSkill("1110301")
	if m.mimicQueued != "1110301" {
		t.Fatalf("应记录玩家有害技能，实得 %q", m.mimicQueued)
	}
	fs.Turn = 2
	srv.XuanGuan().xuanGuanRoundEnd(sess, tables)
	if m.mimicReady != "1110301" {
		t.Fatalf("下回合应进入可复制位，实得 %q", m.mimicReady)
	}
	if plan := srv.XuanGuan().mimicCastPlan(fs, fs.Enemies[0]); plan == nil {
		t.Fatal("模仿者应能复制该技能")
	}
}

// 9. 抽签：20 层起可抽到第二批，40 层起可抽到第三批。
func TestXuanGuanSelectionIncludesBatch2(t *testing.T) {
	found2, found3 := false, false
	for level := int32(20); level <= 100; level++ {
		for _, d := range SelectXuanGuanMechanics(level) {
			if d.Batch > 3 {
				t.Fatalf("第%d层抽到未知批次机制 %s(batch=%d)", level, d.ID, d.Batch)
			}
			if d.Batch == 2 {
				found2 = true
			}
			if d.Batch == 3 {
				found3 = true
			}
		}
	}
	if !found2 {
		t.Fatal("20~100 层应能抽到第二批机制")
	}
	if !found3 {
		t.Fatal("40~100 层应能抽到第三批机制")
	}
}

// 10. 生成器：血线锁层至少生成 3 只（Boss + 2 护卫）。
func TestXuanGuanGeneratorHPLockMinCount(t *testing.T) {
	for level := int32(20); level <= 100; level++ {
		hasLock := false
		for _, d := range SelectXuanGuanMechanics(level) {
			if d.ID == "hp_lock" {
				hasLock = true
			}
		}
		if !hasLock {
			continue
		}
		enemies := buildXuanGuanEnemiesProfession(&dungeoncfg.XuanGuanLevelConfig{
			Level: level, MonsterCount: 2, Monsters: []string{"甲", "乙", "丙"},
		})
		if len(enemies) < 3 {
			t.Fatalf("第%d层血线锁应至少 3 只，实得 %d", level, len(enemies))
		}
		return
	}
	t.Skip("20~100 层未抽到血线锁，跳过")
}
