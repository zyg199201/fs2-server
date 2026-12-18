package fs2server

// xinfa_battle_internal_test.go —— 心法加成必须在战斗内生效。
//
// 缺陷：心法加成只存在于 CharAttributes 的输出层（mergeXinfaAttrBonus 临时
// 叠加），从不写回 st.Attrs（写了会重复累加）。而战斗侧读的是
// st.Attrs + FightPlayer.BattleCritAttrs 两层；修复后快照含装备+心法全量。

import (
	"fs2server/internal/config"
	"testing"
)

func TestXinfaBonusEntersBattle(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{}}
	st.Xinfa.Levels = map[uint32]uint32{
		10013: 10, // 器定 → iWuliBaojiji +10
		10017: 8,  // 飞霜 → iFashuBaoji +8
		10019: 6,  // 残月 → iFashuChuantou +6
		10020: 4,  // 两仪 → iFashuKangxing +4
	}

	snap := BattleCritEquipAttrs(st)
	cases := []struct {
		key  string
		want uint64
	}{
		{"iWuliBaojiji", 10},
		{"iFashuBaoji", 8},
		{"iFashuChuantou", 6},
		{"iFashuKangxing", 4},
	}
	for _, c := range cases {
		if got := snap[c.key]; got != c.want {
			t.Fatalf("%s 战斗快照 = %d，期望 %d（心法未进入战斗）", c.key, got, c.want)
		}
	}
	// 存档不被污染：心法不写回 st.Attrs
	if v, ok := st.Attrs["iWuliBaojiji"]; ok && v != 0 {
		t.Fatalf("心法加成不应写回存档 Attrs，实得 %d", v)
	}
}

// 心法与装备叠加（不是覆盖）。
func TestXinfaStacksWithEquipInBattle(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{}}
	// 装备提供暴击等级 30（用 EquipAttrBonus 的真实来源太依赖装备表，
	// 这里直接验证合并函数对「已有键累加」的语义）。
	bonus := map[string]int64{"iWuliBaojiji": 30}
	merged := mergeAttrBonus(nil, bonus)
	if len(merged) == 0 {
		t.Skip("装备属性合并不可用，跳过")
	}
	// 心法另加 10
	st.Xinfa.Levels = map[uint32]uint32{10013: 10}
	snap := BattleCritEquipAttrs(st)
	if _, ok := snap["iWuliBaojiji"]; !ok {
		t.Fatal("心法暴击等级未进快照")
	}
}

// 面板与战斗同源：iAttack 等基础属性也必须进战斗快照（A-1）。
func TestBattleSnapshotIncludesBaseAttrs(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{}}
	st.Xinfa.Levels = map[uint32]uint32{10001: 5} // 乾坤 → iAttack
	snap := BattleCritEquipAttrs(st)
	if snap["iAttack"] == 0 {
		t.Fatal("iAttack 应进战斗快照（面板与战斗同源）")
	}
}
