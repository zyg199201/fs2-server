package fs2server

// fight_ltg_internal_test.go —— 临潼关四条机制的根包守卫：
// 魂能入账/封顶/众魂宴回血、复生 + 雷箭、BOSS 逃跑与「先杀雷开→不逃」、人数缩放。
// 全部走真实编成数据（sj_ltgM003 / M005 / M025 / 追兵百夫长），不改公式。

import "testing"

func ltgFlowForTest(t *testing.T) *ShajieFlowDataFile {
	t.Helper()
	flow, err := LoadShajieFlowData()
	if err != nil {
		t.Fatalf("LoadShajieFlowData: %v", err)
	}
	if flow.Copy("临潼关") == nil {
		t.Fatal("flow 缺临潼关副本")
	}
	return flow
}

func ltgEnemies(t *testing.T, flow *ShajieFlowDataFile, quest, difficulty string, party int) []*FightEnemy {
	t.Helper()
	es, ok := BuildShajieFightEnemiesForParty(flow, "临潼关", quest, difficulty, party)
	if !ok || len(es) == 0 {
		t.Fatalf("编成缺失 quest=%s difficulty=%s", quest, difficulty)
	}
	return es
}

func ltgBoss(es []*FightEnemy) *FightEnemy {
	for _, e := range es {
		if e.IsBoss {
			return e
		}
	}
	return nil
}

// 魂能：魂魄阵亡 +per_kill、每 per_turns 回合 +1、封顶 max；BOSS 攻击按层数加成。
func TestLtgSoulEnergyCreditCapAndAtk(t *testing.T) {
	flow := ltgFlowForTest(t)
	es := ltgEnemies(t, flow, "sj_ltgM005", "普通", 5)
	boss := ltgBoss(es)
	if boss == nil || boss.Soul == nil {
		t.Fatalf("噬魂魔缺 soul 配置: %+v", boss)
	}
	fs := &BattleState{Enemies: es}
	fs.Turn.Store(1)

	baseAtk := fs.enemyAttrsFor(boss)["iAttack"]

	// 杀两只魂魄：每只 +per_kill。
	mobs := 0
	for _, e := range es {
		if e.Soul != nil || e.SoulOnDeath <= 0 {
			continue
		}
		e.HP = 0
		e.DeathTurn = 1
		mobs++
		if mobs == 2 {
			break
		}
	}
	var rows []PercentRow
	fs.applyLtgMechanics(&rows)
	if want := boss.Soul.Start + 2*boss.Soul.PerKill; fs.SoulEnergy != want {
		t.Fatalf("魂能入账=%d want %d", fs.SoulEnergy, want)
	}
	if fs.SoulEnergyMax != fs.SoulEnergy {
		t.Fatalf("SoulEnergyMax=%d 应跟随当前层数 %d", fs.SoulEnergyMax, fs.SoulEnergy)
	}

	// 同一只魂魄不重复计分。
	fs.applyLtgMechanics(&rows)
	if want := boss.Soul.Start + 2*boss.Soul.PerKill; fs.SoulEnergy != want {
		t.Fatalf("重复结算后魂能=%d want %d", fs.SoulEnergy, want)
	}

	if boss.Soul.AtkPerStack > 0 {
		got := fs.enemyAttrsFor(boss)["iAttack"]
		if got <= baseAtk {
			t.Fatalf("魂能 %d 层未提升 BOSS 攻击: base=%d got=%d", fs.SoulEnergy, baseAtk, got)
		}
	}

	// 自然增长 + 封顶。
	fs.SoulEnergy = boss.Soul.Max - 1
	fs.Turn.Store(boss.Soul.PerTurns)
	fs.applyLtgMechanics(&rows)
	if fs.SoulEnergy > boss.Soul.Max {
		t.Fatalf("魂能越界: %d > max %d", fs.SoulEnergy, boss.Soul.Max)
	}
}

// 众魂宴：气血跌破阈值时吞掉全部魂能回血一次，一场只吃一次。
func TestLtgSoulFeastOnce(t *testing.T) {
	flow := ltgFlowForTest(t)
	es := ltgEnemies(t, flow, "sj_ltgM005", "普通", 5)
	boss := ltgBoss(es)
	if boss == nil || boss.Soul == nil || boss.Soul.FeastHPRatio <= 0 {
		t.Fatalf("噬魂魔缺 feast 配置")
	}
	fs := &BattleState{Enemies: es, SoulCfg: boss.Soul, SoulEnergy: 6}
	fs.Turn.Store(1)
	boss.HP = int32(float64(boss.MaxHP) * boss.Soul.FeastHPRatio * 0.8)

	var rows []PercentRow
	fs.applyLtgMechanics(&rows)
	if !fs.SoulFeastDone || fs.SoulEnergy != 0 {
		t.Fatalf("众魂宴未触发: done=%v energy=%d", fs.SoulFeastDone, fs.SoulEnergy)
	}
	if boss.HP <= 0 || boss.HP > boss.MaxHP {
		t.Fatalf("回血后 HP 异常: %d/%d", boss.HP, boss.MaxHP)
	}
	healed := boss.HP

	// 再来一次不应重复吃。
	boss.HP = int32(float64(boss.MaxHP) * boss.Soul.FeastHPRatio * 0.8)
	fs.SoulEnergy = 6
	fs.applyLtgMechanics(&rows)
	if boss.HP != int32(float64(boss.MaxHP)*boss.Soul.FeastHPRatio*0.8) || fs.SoulEnergy != 6 {
		t.Fatalf("众魂宴重复触发: HP=%d(前次 %d) energy=%d", boss.HP, healed, fs.SoulEnergy)
	}
}

// 复生 + 雷箭：小怪死后 N 回合满血复活，每次复活射一箭打向存活 BOSS（无限）。
func TestLtgReviveAndArrows(t *testing.T) {
	flow := ltgFlowForTest(t)
	es := ltgEnemies(t, flow, "sj_ltgM003", "困难", 5)
	arrow := BuildShajieArrowDamage(flow, "临潼关", "sj_ltgM003")
	if arrow <= 0 {
		t.Fatalf("M003 缺 arrow_damage")
	}
	boss := ltgBoss(es)
	if boss == nil {
		t.Fatal("M003 缺 BOSS")
	}
	var mob *FightEnemy
	for _, e := range es {
		if !e.IsBoss && e.ReviveTurns > 0 {
			mob = e
			break
		}
	}
	if mob == nil {
		t.Fatal("M003 缺可复生小怪")
	}
	fs := &BattleState{Enemies: es, ArrowDamage: arrow}

	fire := func(turn int32) int32 {
		fs.Turn.Store(turn)
		bossBefore := boss.HP
		mob.HP = 0
		mob.DeathTurn = turn - mob.ReviveTurns
		var rows []PercentRow
		fs.applyLtgMechanics(&rows)
		return bossBefore - boss.HP
	}

	// 困难档「无限复生」：连射三箭都应命中 BOSS，且不消耗次数。
	for i := 1; i <= 3; i++ {
		if dmg := fire(int32(i)*mob.ReviveTurns + 1); dmg != arrow {
			t.Fatalf("第 %d 箭伤害=%d want %d", i, dmg, arrow)
		}
	}
	if len(fs.ArrowTimes) != 3 {
		t.Fatalf("箭次=%d want 3", len(fs.ArrowTimes))
	}
	if mob.ReviveLeft != -1 {
		t.Fatalf("无限复生被消耗: ReviveLeft=%d", mob.ReviveLeft)
	}
	if mob.HP != mob.MaxHP {
		t.Fatalf("复生未满血: %d/%d", mob.HP, mob.MaxHP)
	}
}

// BOSS 逃跑：双 BOSS 时雷开跌破阈值即离场、同伴狂暴；先杀殷破败后雷开改为背水不逃。
func TestLtgBossFleeAndBackToWall(t *testing.T) {
	flow := ltgFlowForTest(t)
	es := ltgEnemies(t, flow, "sj_ltgM025", "普通", 5)
	var leikai, yin *FightEnemy
	for _, e := range es {
		switch e.Name {
		case "雷开":
			leikai = e
		case "殷破败":
			yin = e
		}
	}
	if leikai == nil || yin == nil {
		t.Fatalf("M025 双 BOSS 缺失")
	}
	if leikai.FleeAtHPRatio <= 0 || !leikai.FleeOnlyIfPeerAlive {
		t.Fatalf("雷开缺逃跑配置: %+v", leikai)
	}

	// 场景 1：同伴存活 → 逃跑，同伴吃狂暴。
	fs := &BattleState{Enemies: es}
	fs.Turn.Store(5)
	leikai.HP = int32(float64(leikai.MaxHP) * leikai.FleeAtHPRatio * 0.9)
	yin.HP = int32(float64(yin.MaxHP) * 0.95)
	enrageAtkBefore := fs.EnrageAtk
	var rows []PercentRow
	fs.applyLtgMechanics(&rows)
	if !leikai.Fled || leikai.HP != 0 {
		t.Fatalf("雷开未逃跑: fled=%v hp=%d", leikai.Fled, leikai.HP)
	}
	if len(fs.FledNames) != 1 || fs.FledNames[0] != "雷开" {
		t.Fatalf("FledNames=%v", fs.FledNames)
	}
	if fs.EnrageAtk <= enrageAtkBefore {
		t.Fatalf("幸存者未狂暴: %v → %v", enrageAtkBefore, fs.EnrageAtk)
	}
	if fs.FleePeerHPPct != 95 {
		t.Fatalf("逃跑瞬间同伴气血=%d want 95", fs.FleePeerHPPct)
	}

	// 场景 2：先杀殷破败 → 雷开只剩自己，跌破阈值也不逃（背水，只能击杀）。
	es2 := ltgEnemies(t, flow, "sj_ltgM025", "普通", 5)
	var lk2 *FightEnemy
	for _, e := range es2 {
		if e.Name == "雷开" {
			lk2 = e
		}
		if e.Name == "殷破败" {
			e.HP = 0
			e.DeathTurn = 2
		}
	}
	fs2 := &BattleState{Enemies: es2}
	fs2.Turn.Store(6)
	lk2.HP = int32(float64(lk2.MaxHP) * lk2.FleeAtHPRatio * 0.8)
	var rows2 []PercentRow
	fs2.applyLtgMechanics(&rows2)
	if lk2.Fled {
		t.Fatal("同伴已死时雷开不应逃跑")
	}
	if lk2.HP <= 0 {
		t.Fatalf("背水状态不应被清血: %d", lk2.HP)
	}
}

// 人数缩放：队伍人数超过 party_extra_from 时按 party_orders 复制小怪并分配站位。
func TestLtgPartyScaling(t *testing.T) {
	flow := ltgFlowForTest(t)
	base := ltgEnemies(t, flow, "追兵百夫长", "普通", 4)
	full := ltgEnemies(t, flow, "追兵百夫长", "普通", 5)
	if len(full) != len(base)+1 {
		t.Fatalf("5 人队单位数=%d want %d", len(full), len(base)+1)
	}
	last := full[len(full)-1]
	if last.Name != "朝歌追兵" {
		t.Fatalf("新增单位=%q want 朝歌追兵", last.Name)
	}
	if last.Order != 21 {
		t.Fatalf("新增单位站位=%d want 21（party_orders 首个）", last.Order)
	}
	dup := false
	for i := 0; i < len(full); i++ {
		for j := i + 1; j < len(full); j++ {
			if full[i].ID == full[j].ID {
				dup = true
			}
		}
	}
	if dup {
		t.Fatal("复制出的单位 ID 重复")
	}

	// 3 人队不触发（party_extra_from=4）。
	small := ltgEnemies(t, flow, "追兵百夫长", "普通", 3)
	if len(small) != len(base) {
		t.Fatalf("3 人队单位数=%d want %d", len(small), len(base))
	}
}
