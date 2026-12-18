package fs2server

import "testing"

// 梦境朝歌的回合末机制（心防流失 / BOSS 吞噬）单测：只验证状态变更与血条行，
// 不依赖网络与 session —— applyShajieMechanics 刻意与发包分离就是为了这个。

func dreamBoss(id int32, hp int32) *FightEnemy {
	return &FightEnemy{ID: id, Name: "妲己化身", HP: hp, MaxHP: hp, Attack: 700, Protected: false}
}

func TestApplyShajieMechanics_ProtectDrain(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(1)
	boss := dreamBoss(1, 16000)
	boss.ProtectDrain = 300
	boss.ProtectDrainUnit = "伯邑考"
	protected := &FightEnemy{ID: 2, Name: "伯邑考", HP: 6000, MaxHP: 6000, Protected: true}
	fs.Enemies = []*FightEnemy{boss, protected}

	res := fs.applyShajieMechanics()
	if !res.DrainHit {
		t.Fatalf("心防应流失，实际未触发")
	}
	if protected.HP != 5700 {
		t.Fatalf("保护单位 HP=%d want 5700", protected.HP)
	}
	if res.BossID != 1 {
		t.Fatalf("组流施法者=%d want 1", res.BossID)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("应下发 2 行血条（iHp + iHpPercent），实得 %d", len(res.Rows))
	}
	if fs.DrainTicks != 1 {
		t.Fatalf("DrainTicks=%d want 1", fs.DrainTicks)
	}
}

func TestApplyShajieMechanics_ProtectDrainSkipWhenControlled(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(2)
	boss := dreamBoss(1, 16000)
	boss.ProtectDrain = 300
	protected := &FightEnemy{ID: 2, Name: "伯邑考", HP: 6000, MaxHP: 6000, Protected: true}
	fs.Enemies = []*FightEnemy{boss, protected}
	// 被控（noact）时 BOSS 无法维持心防压迫 —— 这一回合不扣。
	fs.Ctx.SetFlag(1, FlagNoAct)

	res := fs.applyShajieMechanics()
	if res.DrainHit || protected.HP != 6000 {
		t.Fatalf("被控时不流流失，实得 hit=%v hp=%d", res.DrainHit, protected.HP)
	}
}

func TestApplyShajieMechanics_ProtectDrainCanKill(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(3)
	boss := dreamBoss(1, 16000)
	boss.ProtectDrain = 400
	protected := &FightEnemy{ID: 2, Name: "伯邑考", HP: 300, MaxHP: 6000, Protected: true}
	fs.Enemies = []*FightEnemy{boss, protected}

	fs.applyShajieMechanics()
	if protected.HP != 0 || protected.DeathTurn != 3 {
		t.Fatalf("心防归零应判死：hp=%d deathTurn=%d", protected.HP, protected.DeathTurn)
	}
	if !fs.protectedDead() {
		t.Fatal("protectedDead 应为 true（判负在 settleTurn 里接住）")
	}
}

func TestApplyShajieMechanics_Devour(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(3) // every_turns=3 的整除回合
	boss := &FightEnemy{ID: 1, Name: "病魔", HP: 5000, MaxHP: 12000, Attack: 500, IsBoss: true}
	boss.Devour = &DevourSpec{EveryTurns: 3, Target: "邪恶双子", HealPct: 0.25, AtkPct: 0.15}
	twin1 := &FightEnemy{ID: 2, Name: "邪恶双子", HP: 3000, MaxHP: 3000}
	twin2 := &FightEnemy{ID: 3, Name: "邪恶双子", HP: 3000, MaxHP: 3000}
	fox := &FightEnemy{ID: 4, Name: "小狐狸精", HP: 1800, MaxHP: 1800}
	fs.Enemies = []*FightEnemy{boss, twin1, twin2, fox}

	res := fs.applyShajieMechanics()
	if !res.DevourHit {
		t.Fatal("第 3 回合应吞噬一只双子")
	}
	if twin1.HP != 0 || twin1.DeathTurn != 3 {
		t.Fatalf("第一只双子应被吞：hp=%d deathTurn=%d", twin1.HP, twin1.DeathTurn)
	}
	if twin2.HP != 3000 {
		t.Fatalf("每回合只吞一只，第二只 HP 仍应为 3000，实得 %d", twin2.HP)
	}
	// 回 25% 上限血 = 3000 → 5000+3000=8000（未超上限）。
	if boss.HP != 8000 {
		t.Fatalf("BOSS HP=%d want 8000", boss.HP)
	}
	if boss.Attack != 575 {
		t.Fatalf("BOSS 攻击=%d want 575（×1.15）", boss.Attack)
	}
	if fs.DevourCount != 1 {
		t.Fatalf("DevourCount=%d want 1", fs.DevourCount)
	}
}

func TestApplyShajieMechanics_DevourOnlyOnInterval(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(2) // 非整除回合
	boss := &FightEnemy{ID: 1, Name: "病魔", HP: 5000, MaxHP: 12000, Attack: 500}
	boss.Devour = &DevourSpec{EveryTurns: 3, Target: "邪恶双子", HealPct: 0.25, AtkPct: 0.15}
	twin := &FightEnemy{ID: 2, Name: "邪恶双子", HP: 3000, MaxHP: 3000}
	fs.Enemies = []*FightEnemy{boss, twin}

	res := fs.applyShajieMechanics()
	if res.DevourHit || twin.HP != 3000 || fs.DevourCount != 0 {
		t.Fatalf("第 2 回合不应吞噬：hit=%v hp=%d count=%d", res.DevourHit, twin.HP, fs.DevourCount)
	}
}

func TestApplyShajieMechanics_NoConfigIsNoop(t *testing.T) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	fs.Turn.Store(3)
	fs.Enemies = []*FightEnemy{
		{ID: 1, Name: "普通敌人", HP: 1000, MaxHP: 1000},
		{ID: 2, Name: "另一个", HP: 1000, MaxHP: 1000, Protected: true},
	}
	res := fs.applyShajieMechanics()
	if res.DrainHit || res.DevourHit || len(res.Rows) != 0 || res.BossID != 0 {
		t.Fatalf("未配机制的编成必须完全不动：%+v", res)
	}
}
