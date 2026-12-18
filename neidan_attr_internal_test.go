package fs2server

import "testing"

func neidanAttrState() *PlayerState {
	return &PlayerState{
		SummonState: SummonState{Summons: []SummonInstance{
			{SummonID: 7, Grade: 21, MaxHP: 1000, MaxMP: 500},
			{SummonID: 8, Grade: 61, MaxHP: 3000, MaxMP: 1500},
		}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 1, TypeID: 1005, OwnerID: 7, Pos: 1, Level: 1},
			{ID: 2, TypeID: 1009, OwnerID: 7, Pos: 2, Level: 1},
			{ID: 3, TypeID: 1005, OwnerID: 8, Pos: 1, Level: 1},
			{ID: 4, TypeID: 1001, OwnerID: -1, Pos: 1, Level: 1},
		}},
	}
}

// TestNeidanBonus 累加单只灵兽身上内丹的当前等级属性。
func TestNeidanBonus(t *testing.T) {
	st := neidanAttrState()
	// 灵兽 7：ND01005（速度 17）+ ND01009（气血 2% → 1000×2/100=20）。
	got := NeidanBonus(st, 7, nil)
	if got["iSpeed"] != 17 {
		t.Fatalf("灵兽 7 iSpeed=%d，期望 17（%v）", got["iSpeed"], got)
	}
	if got["iHpMax"] != 20 {
		t.Fatalf("灵兽 7 iHpMax=%d，期望 20（百分比折算）", got["iHpMax"])
	}
	if _, ok := got["iHpMaxPct"]; ok {
		t.Fatalf("聚合结果不应残留 Pct 键：%v", got)
	}
	// 灵兽 8 只有一枚速度丹；英雄背包的不参与。
	if got8 := NeidanBonus(st, 8, nil); got8["iSpeed"] != 17 || got8["iHpMax"] != 0 {
		t.Fatalf("灵兽 8 聚合不符：%v", got8)
	}
	// 无内丹/未知灵兽 → nil。
	if NeidanBonus(st, 999, nil) != nil || NeidanBonus(nil, 7, nil) != nil {
		t.Fatalf("无内丹应返回 nil")
	}
}

// TestNeidanBonusPctBaseIncludesStatMods 方案 A（2026-12-09 用户拍板）：
// 百分比键的折算基数 = 裸值 + stat_mod 的同键绝对加成，百分比作用于当前总上限。
func TestNeidanBonusPctBaseIncludesStatMods(t *testing.T) {
	st := neidanAttrState()
	// 灵兽 7：MaxHP=1000，ND01009 lv1 给 iHpMaxPct=2。
	// 裸值基数 → 1000×2/100 = 20；含 stat_mod +3000 → 4000×2/100 = 80。
	if got := NeidanBonus(st, 7, nil); got["iHpMax"] != 20 {
		t.Fatalf("裸值基数 iHpMax=%d，期望 20", got["iHpMax"])
	}
	got := NeidanBonus(st, 7, map[string]int64{"iHpMax": 3000})
	if got["iHpMax"] != 80 {
		t.Fatalf("含 stat_mod 基数 iHpMax=%d，期望 80（(1000+3000)×2%%）", got["iHpMax"])
	}
	// iMpMaxPct 当前配置不存在，但折算规则必须与 iHpMax 同构（含 stat_mod 加成）。
	st.NeidanPack = append(st.NeidanPack,
		NeidanSlot{ID: 9, TypeID: 1009, OwnerID: 7, Pos: 3, Level: 12})
	// lv12 的 ND01009 给 15%：两枚累加 2%+15%=17%，基数 4000 → 680。
	got2 := NeidanBonus(st, 7, map[string]int64{"iHpMax": 3000})
	if got2["iHpMax"] != 4000*17/100 {
		t.Fatalf("多枚百分比累加 iHpMax=%d，期望 %d", got2["iHpMax"], 4000*17/100)
	}
}

// TestNeidanBonusAccumulates 同属性多枚累加（非 Pct 键走纯加法）。
func TestNeidanBonusAccumulates(t *testing.T) {
	st := neidanAttrState()
	st.NeidanPack = append(st.NeidanPack,
		NeidanSlot{ID: 5, TypeID: 2005, OwnerID: 8, Pos: 2, Level: 1})
	got := NeidanBonus(st, 8, nil)
	if got["iSpeed"] != 17+35 {
		t.Fatalf("两枚速度丹 iSpeed=%d，期望 52", got["iSpeed"])
	}
}

// TestNeidanBonusDoesNotMutate 聚合不修改存档。
func TestNeidanBonusDoesNotMutate(t *testing.T) {
	st := neidanAttrState()
	before := make([]NeidanSlot, len(st.NeidanPack))
	copy(before, st.NeidanPack)
	_ = NeidanBonus(st, 7, nil)
	for i := range st.NeidanPack {
		if st.NeidanPack[i] != before[i] {
			t.Fatalf("NeidanBonus 修改了存档：%+v → %+v", before[i], st.NeidanPack[i])
		}
	}
	if st.Summons[0].MaxHP != 1000 {
		t.Fatalf("NeidanBonus 修改了灵兽字段")
	}
}
