package fs2server

import "testing"

// fight_aura_internal_test.go —— 器魂（aura）增益对 BOSS 的实际生效路径。
//
// 背景：东海 M007「致命一击」神话难度有 3 个器魂（赤琉金甲 def+50% /
// 水灵珠 heal+2000 / 龙脊盾 atk+30%），对 BOSS 敖丙的加成按存活情况实时生效。
//
// 引擎里有两条读敌方属性的路径：
//   - baseAttrs(fighterID) → enemyAttrsFor(e)  ← 含 aura 加成
//   - baseAttr(fighterID, key) → enemyAttrsFor(e) ← 含 aura 加成（已修正）
//
// 伤害减免（fighteffect.go 的 ②½「玄关敌方防御/抗性减伤」）走的是
// AttrOf → baseAttr → enemyAttrsFor，攻击/防御/速度加成都会生效。
//
// 结论（见下面用例）：
//   - 攻击/速度/防御加成：AttrOf 与技能求值都能读到；
//   - 水灵珠回血：applyAuraTick 在回合开始结算并下发血条。

// newAuraBattleState 造一个最小战斗态：一个 BOSS + 一个带 aura 的器魂。
func newAuraBattleState(auraStat string, auraValue float64) *BattleState {
	return &BattleState{
		Enemies: []*FightEnemy{
			{ID: fightEnemyBase, Name: "敖丙", Shape: 32064, HP: 90000, MaxHP: 90000, IsBoss: true, Order: 13},
			{ID: fightEnemyBase + 1, Name: "赤琉金甲", Shape: 32009, HP: 20000, MaxHP: 20000,
				Order: 8, AuraStat: auraStat, AuraValue: auraValue},
		},
	}
}

// TestAura_DefenceAppliedOnAttrOfPath 验证器魂防御加成在 AttrOf（伤害减伤实际
// 读的路径）上真实生效：无防御基值时以普攻基准 500 兜底，50% 加成 → 750。
func TestAura_DefenceAppliedOnAttrOfPath(t *testing.T) {
	fs := newAuraBattleState("def", 0.5)

	attrs, ok := fs.baseAttrs(fightEnemyBase)
	if !ok {
		t.Fatal("baseAttrs 应能读到 BOSS 属性")
	}
	if attrs["iDefence"] != 750 {
		t.Fatalf("baseAttrs 防御加成=%d want 750（500×1.5）", attrs["iDefence"])
	}
	v, ok := fs.Attr(fightEnemyBase, "iDefence")
	if !ok || v != 750 {
		t.Fatalf("AttrOf(iDefence)=(%d,%v) want (750,true)：减伤路径必须读到器魂加成", v, ok)
	}
}

// TestAura_AttackAppliesOnBaseAttrsPath 记录攻击加成的生效路径：
// 技能求值读 baseAttrs（enemyAttrsFor），aura 加成在此生效。
func TestAura_AttackAppliesOnBaseAttrsPath(t *testing.T) {
	fs := newAuraBattleState("atk", 0.3)

	attrs, ok := fs.baseAttrs(fightEnemyBase)
	if !ok {
		t.Fatal("baseAttrs 应能读到 BOSS 属性")
	}
	// 无器魂基准：iAttack 不存在（e.Attack=0 不注入）。
	plain := enemyAttrs(fs.Enemies[0])
	baseAtk, hasBase := plain["iAttack"]

	withAura, hasAura := attrs["iAttack"]
	if !hasAura {
		t.Fatal("baseAttrs 应注入 iAttack（含 aura 的 500 兜底 ×1.3）")
	}
	if hasBase && withAura <= baseAtk {
		t.Fatalf("攻击加成未生效：base=%d withAura=%d", baseAtk, withAura)
	}
	// fightEnemyATK=500 是 e.Attack=0 时的兜底基数，500×1.3=650。
	if withAura != 650 {
		t.Fatalf("攻击加成数值不对：got=%d want=650（500×1.3）", withAura)
	}
}

// TestAura_DeadDisenchantDisables 器魂死亡 → 加成立即失效。
func TestAura_DeadDisenchantDisables(t *testing.T) {
	fs := newAuraBattleState("atk", 0.3)

	alive, _ := fs.baseAttrs(fightEnemyBase)
	fs.Enemies[1].HP = 0
	dead, _ := fs.baseAttrs(fightEnemyBase)

	if dead["iAttack"] >= alive["iAttack"] {
		t.Fatalf("器魂死亡后攻击加成应失效：alive=%d dead=%d",
			alive["iAttack"], dead["iAttack"])
	}
}

// TestAura_SpeedAppliesOnBaseAttrsPath 速度加成走同一路径（iSpeed 有基数，
// 因为 enemyAttrs 恒注入 Order）。
func TestAura_SpeedAppliesOnBaseAttrsPath(t *testing.T) {
	fs := newAuraBattleState("speed", 0.3)

	base := enemyAttrs(fs.Enemies[0])["iSpeed"]
	attrs, ok := fs.baseAttrs(fightEnemyBase)
	if !ok {
		t.Fatal("baseAttrs 应能读到 BOSS 属性")
	}
	if attrs["iSpeed"] <= base {
		t.Fatalf("速度加成未生效：base=%d withAura=%d", base, attrs["iSpeed"])
	}
}
