package fs2server

import (
	"testing"

	"fs2server/internal/fightbuilder"
)

// shajie_transform_internal_test.go —— P4 战斗内统计守卫：
//   - 刽子手变身（2026-12-05 用户拍板）：气血降到配置比例后下一次出手发 80「变身」；
//   - 敌方单位死亡回合记录（31030「两个小宝同一回合内死亡」的判定数据）；
//   - FightResult.Enemies 结算快照（31030/31031/31032 的判定数据）。

// TestMaybeTransform：未到比例不变身；到比例后首次出手变身一次；重复出手不再变身。
func TestMaybeTransform(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 900002, Name: "刽子手", HP: 6000, MaxHP: 10000, Order: 8,
			TransformResID: 24005, TransformHPRatio: 0.5},
	}}
	e := fs.Enemies[0]
	plan := &CastPlan{Groups: []ActionGroup{{}}}

	// 气血 60% > 50%：不变身。
	fs.maybeTransform(e, plan)
	if e.Transformed || len(plan.Groups[0].Shapes) != 0 {
		t.Fatalf("未到比例不应变身: transformed=%v shapes=%v", e.Transformed, plan.Groups[0].Shapes)
	}

	// 气血 50%：本次出手变身。
	e.HP = 5000
	fs.maybeTransform(e, plan)
	if !e.Transformed {
		t.Fatal("到比例应变身")
	}
	if len(plan.Groups[0].Shapes) != 1 {
		t.Fatalf("变身行数=%d want 1", len(plan.Groups[0].Shapes))
	}
	row := plan.Groups[0].Shapes[0]
	if row.Target != 900002 || row.ResID != 24005 {
		t.Fatalf("变身行=%+v want {900002 24005}", row)
	}

	// 已变身：不再重复发。
	plan2 := &CastPlan{Groups: []ActionGroup{{}}}
	fs.maybeTransform(e, plan2)
	if len(plan2.Groups[0].Shapes) != 0 {
		t.Fatal("已变身不应重复发 80")
	}

	// 未配变身的单位：不变身。
	plain := &FightEnemy{ID: 900003, HP: 1, MaxHP: 10000}
	fs.maybeTransform(plain, &CastPlan{Groups: []ActionGroup{{}}})
	if plain.Transformed {
		t.Fatal("未配 transform 的单位不应变身")
	}
}

// TestEnemyDeathTurnRecorded：敌方 HP 由正归零时记下当前回合号（只记首次）。
func TestEnemyDeathTurnRecorded(t *testing.T) {
	fs := &BattleState{Turn: 3, Enemies: []*FightEnemy{
		{ID: 900001, Name: "小宝", HP: 100, MaxHP: 100, Order: 13},
		{ID: 900002, Name: "小宝", HP: 100, MaxHP: 100, Order: 14},
	}}
	plan := &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{
		{Target: 900001, Kind: "hp", Value: -100},
		{Target: 900002, Kind: "hp", Value: -50},
	}}}}
	applyPlan(fs, plan)
	if fs.Enemies[0].DeathTurn != 3 {
		t.Fatalf("小宝1 死亡回合=%d want 3", fs.Enemies[0].DeathTurn)
	}
	if fs.Enemies[1].DeathTurn != 0 {
		t.Fatalf("未死亡单位不应记死亡回合，实得 %d", fs.Enemies[1].DeathTurn)
	}

	// 下一回合再杀另一个：各记各的回合。
	fs.Turn = 4
	applyPlan(fs, &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{
		{Target: 900002, Kind: "hp", Value: -50},
	}}}})
	if fs.Enemies[1].DeathTurn != 4 {
		t.Fatalf("小宝2 死亡回合=%d want 4", fs.Enemies[1].DeathTurn)
	}

	// 复活后再死：沿用首次回合号（不回退为 0）。
	fs.Enemies[0].HP = 100
	fs.Turn = 6
	applyPlan(fs, &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{
		{Target: 900001, Kind: "hp", Value: -100},
	}}}})
	if fs.Enemies[0].DeathTurn != 3 {
		t.Fatalf("复活后再死应沿用首次回合号，实得 %d want 3", fs.Enemies[0].DeathTurn)
	}
}

// TestEnemyStatsSnapshot：结算快照带出死亡/变身/保护单位标记。
func TestEnemyStatsSnapshot(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 900001, Name: "监斩官", HP: 0, MaxHP: 20000, DeathTurn: 4},
		{ID: 900002, Name: "刽子手", HP: 0, MaxHP: 10000, DeathTurn: 4, Transformed: true},
		{ID: 900003, Name: "殿下", HP: 0, MaxHP: 5000, DeathTurn: 5, Protected: true},
	}}
	stats := fs.enemyStats()
	if len(stats) != 3 {
		t.Fatalf("快照条数=%d want 3", len(stats))
	}
	if !stats[0].Dead || stats[0].DeathTurn != 4 || stats[0].Protected {
		t.Fatalf("监斩官快照错误: %+v", stats[0])
	}
	if !stats[1].Transformed {
		t.Fatalf("刽子手快照缺变身标记: %+v", stats[1])
	}
	if !stats[2].Protected || !stats[2].Dead {
		t.Fatalf("殿下快照错误: %+v", stats[2])
	}
}

// TestBuilderChangeShapeWire：80「变身」行落在 1..2 动作组窗口内，格式 target,res_id。
func TestBuilderChangeShapeWire(t *testing.T) {
	b := fightbuilder.NewWireBuilder(900002, "普攻")
	if err := b.Cast([]int32{900002}, 1, 8); err != nil {
		t.Fatalf("Cast: %v", err)
	}
	b.ChangeShape(900002, 24005)
	cmds, err := b.Build(false)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// 客户端只消费 1…2 之间的 80 行（fight_protocol.lua.dec cur_action）。
	open, close, found := false, false, false
	for _, c := range cmds {
		if len(c) == 0 {
			continue
		}
		switch c[0] {
		case 1:
			open = true
		case 2:
			close = true
		case 80:
			if !open || close {
				t.Fatalf("80 变身行必须落在 1…2 内: %v", cmds)
			}
			if len(c) != 3 || c[1] != int32(900002) || c[2] != int32(24005) {
				t.Fatalf("80 行格式错误: %v", c)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("未找到 80 变身行: %v", cmds)
	}
}
