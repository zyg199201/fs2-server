package fs2server

// fight_hpmp_caliber_internal_test.go —— P1 单一真值源的回归测试：
//   C-1/C-2 灵兽满血百分比必须到 100（钳制与上报同一上限）；
//   C-4   玩家 MPInfo 必须吃 iMpMax；
//   C-5   applyPlan 的 mp 行必须有上限钳制；
//   C-8   装备/心法加成通过 GearHPMax 叠加，且不写入 MaxHP（存档安全）。

import "testing"

// TestUnitMaxHPClampsSummonToModdedMax：灵兽上限 = MaxHP + SummonAttrMods[iHpMax]，
// applyPlan 回满后 HP 等于该上限，百分比正好 100。
func TestUnitMaxHPClampsSummonToModdedMax(t *testing.T) {
	fs := &BattleState{
		Active:         true,
		Summons:        map[int32]*SummonInstance{},
		SummonAttrMods: map[int32]map[string]int64{},
		Ctx:            NewTurnCtx(),
	}
	const fid = int32(9001)
	su := &SummonInstance{SummonID: uint32(fid), HP: 10000, MaxHP: 10000, MP: 500, MaxMP: 500}
	fs.Summons[fid] = su
	fs.SummonAttrMods[fid] = map[string]int64{"iHpMax": 32106}
	fs.Ctx.SetSource(fs)

	hp, maxHP, ok := fs.HPInfo(fid)
	if !ok || hp != 10000 || maxHP != 42106 {
		t.Fatalf("HPInfo = (%d,%d,%v)，期望 (10000,42106,true)", hp, maxHP, ok)
	}

	applyPlan(fs, &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{{Target: fid, Value: 50000, Kind: "hp"}}}}})
	if su.HP != 42106 {
		t.Fatalf("回满后 su.HP=%d，期望 42106（不得被裸 MaxHP 钉住）", su.HP)
	}

	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}}
	pct, ok := eng.hpPercentAfter(fid, 0)
	if !ok || pct != 100 {
		t.Fatalf("满血灵兽 iHpPercent=%d (ok=%v)，期望 100", pct, ok)
	}
}

// TestPlayerMPInfoAndApplyPlanUseModdedMax：玩家 MPInfo 的上限吃 iMpMax，
// applyPlan 的正向 mp 行被钳在该上限，不再出现 200 倍蓝量。
func TestPlayerMPInfoAndApplyPlanUseModdedMax(t *testing.T) {
	fs := &BattleState{
		Active:  true,
		Players: map[uint32]*FightPlayer{},
		OpOwner: map[int32]uint32{},
		Ctx:     NewTurnCtx(),
	}
	const uid = uint32(1)
	const fid = int32(1)
	p := &FightPlayer{UID: uid, HeroFID: fid, HP: 1000, MaxHP: 1000, MP: 500, MaxMP: 500}
	fs.Players[uid] = p
	fs.OpOwner[fid] = uid
	fs.Ctx.SetSource(fs)
	fs.Ctx.AddState(fid, &activeState{Key: "test_mp", Attrs: map[string]int32{"iMpMax": 200}})

	if _, maxMP, ok := fs.MPInfo(fid); !ok || maxMP != 700 {
		t.Fatalf("MPInfo maxMP=%d (ok=%v)，期望 700", maxMP, ok)
	}

	applyPlan(fs, &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{{Target: fid, Value: 100000, Kind: "mp"}}}}})
	if p.MP != 700 {
		t.Fatalf("施加上限后 p.MP=%d，期望 700（必须有上限钳制）", p.MP)
	}
}

// TestGearHPMaxIsSeparateFromSaveBase：装备/心法加成只进 unitMaxHP，
// MaxHP 仍是存档基础值——收场写回不会把临时加成永久写进存档。
func TestGearHPMaxIsSeparateFromSaveBase(t *testing.T) {
	fs := &BattleState{
		Active:  true,
		Players: map[uint32]*FightPlayer{},
		OpOwner: map[int32]uint32{},
		Ctx:     NewTurnCtx(),
	}
	const uid = uint32(2)
	const fid = int32(2)
	p := &FightPlayer{UID: uid, HeroFID: fid, HP: 12000, MaxHP: 12000, GearHPMax: 10}
	fs.Players[uid] = p
	fs.OpOwner[fid] = uid
	fs.Ctx.SetSource(fs)

	if mx, ok := fs.unitMaxHP(fid); !ok || mx != 12010 {
		t.Fatalf("unitMaxHP=%d (ok=%v)，期望 12010", mx, ok)
	}
	if p.MaxHP != 12000 {
		t.Fatalf("GearHPMax 污染了存档基础值：MaxHP=%d，期望 12000", p.MaxHP)
	}
}
