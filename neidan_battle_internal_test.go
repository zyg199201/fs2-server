package fs2server

import (
	neidancfg "fs2server/internal/neidan"
	"testing"
)

// neidanBattleFixture 造一只带内丹的灵兽与战斗状态（用于面板/战斗同源断言）。
func neidanBattleFixture(t *testing.T) (*BattleState, *PlayerState, *SummonInstance) {
	t.Helper()
	st := &PlayerState{
		UID: 1,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID: 7001, TypeID: 11011, Grade: 61, Jingjie: 4,
			Att: 100, Spe: 50, MaxHP: 1000, MaxMP: 500, HP: 1000, MP: 500,
			Name: "内丹灵兽", TalentInit: true,
		}}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 1, TypeID: 1005, SType: "ND01005", OwnerID: 7001, Pos: 1, Level: 1}, // 速度 17
			{ID: 2, TypeID: 1009, SType: "ND01009", OwnerID: 7001, Pos: 2, Level: 1}, // 气血 2%
		}},
	}
	fs := &BattleState{Ctx: NewTurnCtx()}
	p := &FightPlayer{UID: 1, St: st}
	fs.addPlayer(p)
	registerSummonUnit(fs, p, &st.Summons[0], 1)
	return fs, st, &st.Summons[0]
}

// TestBuildSummonStructMapWithNeidan 406 面板：技能+内丹增量，且不改存档。
func TestBuildSummonStructMapWithNeidan(t *testing.T) {
	st := neidanAttrState()
	s := &st.Summons[0]
	beforeSpe, beforeHP := s.Spe, s.MaxHP
	m := BuildSummonStructMapWith(st, s)
	if got := m["spe"].(int32); got != int32(beforeSpe)+17 {
		t.Fatalf("spe=%d，期望 %d", got, beforeSpe+17)
	}
	if got := m["maxhp"].(int32); got != int32(beforeHP)+20 {
		t.Fatalf("maxhp=%d，期望 %d（含 2%% 气血）", got, beforeHP+20)
	}
	// 旧入口不带内丹。
	raw := BuildSummonStructMap(s)
	if raw["spe"].(int32) != int32(beforeSpe) || raw["maxhp"].(int32) != int32(beforeHP) {
		t.Fatalf("旧入口不应含内丹增量：%v", raw)
	}
	// 存档字段不被改写。
	if s.Spe != beforeSpe || s.MaxHP != beforeHP {
		t.Fatalf("面板计算改写了实例：%+v", s)
	}
	for _, n := range st.NeidanPack {
		if n.Exp != 0 || n.Level != 1 {
			t.Fatalf("面板计算改写了内丹：%+v", n)
		}
	}
}

// TestSummonAttrsNeidanKeys summonAttrs 必须预置无基础值的内丹属性键。
func TestSummonAttrsNeidanKeys(t *testing.T) {
	attrs := summonAttrs(&SummonInstance{})
	for _, key := range []string{"iQuankang", "iWuliPofang", "iFashuChuantou", "iWuliMianyi", "iFashuKangxing"} {
		if _, ok := attrs[key]; !ok {
			t.Fatalf("summonAttrs 缺键 %s（内丹增量会被丢弃）", key)
		}
	}
}

// TestNeidanBattleMods 战斗叠加层：内丹增量与技能同层，Attrs/HPInfo 生效。
func TestNeidanBattleMods(t *testing.T) {
	fs, st, s := neidanBattleFixture(t)
	fid := int32(s.SummonID)
	mods := fs.SummonAttrMods[fid]
	if mods == nil || mods["iSpeed"] != 17 {
		t.Fatalf("SummonAttrMods 缺内丹速度：%v", mods)
	}

	attrs, ok := fs.Attrs(fid)
	if !ok {
		t.Fatalf("Attrs 未登记灵兽")
	}
	if attrs["iSpeed"] != uint64(50+17) {
		t.Fatalf("Attrs iSpeed=%d，期望 %d", attrs["iSpeed"], 50+17)
	}
	hp, maxHP, ok := fs.HPInfo(fid)
	if !ok || hp != 1000 || maxHP != 1020 {
		t.Fatalf("HPInfo=%d/%d ok=%v，期望 1000/1020", hp, maxHP, ok)
	}
	// 内丹不写回实例。
	if s.Spe != 50 || s.MaxHP != 1000 {
		t.Fatalf("战斗叠加写回了实例：%+v", s)
	}
	_ = st
}

// TestMPInfoSummonMods MPInfo 的灵兽法力上限叠加 iMpMax。
func TestMPInfoSummonMods(t *testing.T) {
	fs, _, s := neidanBattleFixture(t)
	fid := int32(s.SummonID)
	fs.SummonAttrMods[fid]["iMpMax"] = 50
	mp, maxMP, ok := fs.MPInfo(fid)
	if !ok || mp != 500 || maxMP != 550 {
		t.Fatalf("MPInfo=%d/%d ok=%v，期望 500/550", mp, maxMP, ok)
	}
}

// TestNeidanBattleModsIncludePofang 破防类内丹进入战斗键（0 值键预置 + 叠加）。
func TestNeidanBattleModsIncludePofang(t *testing.T) {
	var typeID uint32
	for _, id := range neidancfg.NeidanTypes() {
		if neidancfg.NeidanLevelAttrs(id, 1)["iWuliPofang"] > 0 {
			typeID = id
			break
		}
	}
	if typeID == 0 {
		t.Skip("配置里没有破防类内丹")
	}
	cfg, _ := neidancfg.NeidanItem(typeID)
	st := &PlayerState{
		UID: 1,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID: 7100, TypeID: 11011, Grade: 61, Jingjie: 4,
			Spe: 10, MaxHP: 1000, HP: 1000, Name: "破防", TalentInit: true,
		}}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 1, TypeID: typeID, SType: cfg.SType, OwnerID: 7100, Pos: 1, Level: 1},
		}},
	}
	fs := &BattleState{Ctx: NewTurnCtx()}
	p := &FightPlayer{UID: 1, St: st}
	fs.addPlayer(p)
	registerSummonUnit(fs, p, &st.Summons[0], 1)

	want := neidancfg.NeidanLevelAttrs(typeID, 1)["iWuliPofang"]
	if got := fs.SummonAttrMods[7100]["iWuliPofang"]; got != want {
		t.Fatalf("iWuliPofang=%d，期望 %d", got, want)
	}
	attrs, _ := fs.Attrs(7100)
	if attrs["iWuliPofang"] != uint64(want) {
		t.Fatalf("Attrs iWuliPofang=%d，期望 %d", attrs["iWuliPofang"], want)
	}
}
