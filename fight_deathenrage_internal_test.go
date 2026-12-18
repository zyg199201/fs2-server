package fs2server

import "testing"

// TestDeathEnrageRaisesBossAtk：黏蛭倒下 → 存活主怪永久加攻（口水怪 3200×1.15）。
func TestDeathEnrageRaisesBossAtk(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 1, Name: "口水怪", HP: 8000, MaxHP: 8000, IsBoss: true, Attack: 3200, Defence: 2000},
		{ID: 2, Name: "黏液蛭", HP: 0, MaxHP: 5000, DeathEnrageStat: "atk", DeathEnrageValue: 0.15},
	}}
	base := fs.enemyAttrsFor(fs.Enemies[0])["iAttack"]
	s := &Server{}
	s.Fight().applyDeathEnrage(fs, []int32{2})
	got := fs.enemyAttrsFor(fs.Enemies[0])["iAttack"]
	if base != 3200 {
		t.Fatalf("基线攻击应为 3200，实得 %d", base)
	}
	if got < 3679 || got > 3680 {
		t.Fatalf("阵亡狂暴后攻击应为 3680（3200×1.15，浮点截断容许 3679），实得 %d", got)
	}
}

// TestDeathEnrageStacks：两只黏蛭都倒下 → 累加到 ×1.30。
func TestDeathEnrageStacks(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 1, Name: "口水怪", HP: 8000, MaxHP: 8000, IsBoss: true, Attack: 3200, Defence: 2000},
		{ID: 2, Name: "黏液蛭", HP: 0, MaxHP: 5000, DeathEnrageStat: "atk", DeathEnrageValue: 0.15},
		{ID: 3, Name: "黏液蛭", HP: 0, MaxHP: 5000, DeathEnrageStat: "atk", DeathEnrageValue: 0.15},
	}}
	s := &Server{}
	s.Fight().applyDeathEnrage(fs, []int32{2, 3})
	got := fs.enemyAttrsFor(fs.Enemies[0])["iAttack"]
	if got != 4160 {
		t.Fatalf("两只黏蛭倒下后攻击应为 4160（3200×1.30），实得 %d", got)
	}
}

// TestDeathEnrageNeedsBoss：场上没有 boss 时加成不落到任何单位（防小怪互加）。
func TestDeathEnrageNeedsBoss(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 1, Name: "小怪", HP: 8000, MaxHP: 8000, Attack: 1000, Defence: 500},
		{ID: 2, Name: "黏液蛭", HP: 0, MaxHP: 5000, DeathEnrageStat: "atk", DeathEnrageValue: 0.15},
	}}
	s := &Server{}
	s.Fight().applyDeathEnrage(fs, []int32{2})
	if got := fs.enemyAttrsFor(fs.Enemies[0])["iAttack"]; got != 1000 {
		t.Fatalf("非 boss 不该吃阵亡狂暴，攻击应保持 1000，实得 %d", got)
	}
}

// TestDonghaiJellyFightUsesDeathEnrage：数据口径——口水怪必须挂 boss（否则器魂
// aura 对它不生效），两根黏蛭各带 atk +15% 阵亡狂暴。
func TestDonghaiJellyFightUsesDeathEnrage(t *testing.T) {
	flow, _ := loadDonghai(t)
	es, ok := BuildShajieFightEnemies(flow, "东海", "sj_dhM0041", "普通")
	if !ok {
		t.Fatal("sj_dhM0041 编成应可加载")
	}
	var boss *FightEnemy
	enrage := 0
	for _, e := range es {
		if e.IsBoss {
			boss = e
		}
		if e.DeathEnrageStat == "atk" && e.DeathEnrageValue == 0.15 {
			enrage++
		}
	}
	if boss == nil {
		t.Fatal("口水怪必须是 boss，否则黏蛭的 def aura 对本体不生效")
	}
	if enrage != 2 {
		t.Fatalf("应有两根黏蛭带 atk+15%% 阵亡狂暴，实得 %d", enrage)
	}
	fs := &BattleState{Enemies: es}
	if got := fs.enemyAttrsFor(boss)["iDefence"]; got < 3399 || got > 3400 {
		t.Fatalf("两根黏蛭在位时本体防御应为 3400（2000×1.7），实得 %d", got)
	}
}
