package fs2server

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// summon_migrate_internal_test.go —— 灵兽 P1 数据模型守卫。
//
// 旧档把 Grade 当品质档（1..4）用，且 ApplySummonGrowth 会强制写
// Grow=1 / Rarity=1 / Life=2000。迁移必须把这些旧口径转成新模型，
// 且重复 Normalize 不能重掷资质。

func TestSummonJingjieByGrade(t *testing.T) {
	cases := []struct {
		grade uint32
		want  uint32
	}{
		{1, 1}, {20, 1}, {21, 2}, {40, 2}, {41, 3}, {60, 3},
		{61, 4}, {90, 4}, {91, 5}, {120, 5},
	}
	for _, c := range cases {
		if got := SummonJingjieByGrade(c.grade); got != c.want {
			t.Fatalf("SummonJingjieByGrade(%d)=%d want %d", c.grade, got, c.want)
		}
	}
}

func TestSummonMigrateLegacyGrade(t *testing.T) {
	st := &PlayerState{
		UID: 100001,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID: 10000101,
			TypeID:   11011,
			Grade:    3, // 旧口径：品质档
			Grow:     1, // 旧 ApplySummonGrowth 强制值
		}}},
	}
	st.Normalize()

	s := &st.Summons[0]
	if s.Grow != 3 {
		t.Fatalf("旧 Grade 应迁为 Grow=3，实得 %d", s.Grow)
	}
	if s.Grade != 1 || s.Exp != 0 || s.Jingjie != 1 {
		t.Fatalf("新模型初值异常 grade=%d exp=%d jingjie=%d", s.Grade, s.Exp, s.Jingjie)
	}
	if !s.TalentInit {
		t.Fatal("迁移后 TalentInit 应为 true")
	}
	if s.Life == 0 {
		t.Fatal("Life 应补默认值")
	}
	if s.Rarity != 1 {
		t.Fatalf("11011 常见品级应映射为 1，实得 %d", s.Rarity)
	}
	cfg := summonpkg.SummonProp(11011)
	if s.ZzHP < 1 || s.ZzHP > cfg.Grow.HP {
		t.Fatalf("ZzHP=%d 越界 [1,%d]", s.ZzHP, cfg.Grow.HP)
	}
	if s.IniHP < 1 || s.IniHP > cfg.Init.HP {
		t.Fatalf("IniHP=%d 越界 [1,%d]", s.IniHP, cfg.Init.HP)
	}
	if s.Att != s.IniAtt {
		t.Fatalf("1 级 Att=%d 应等于 IniAtt=%d", s.Att, s.IniAtt)
	}

	// 幂等：重复 Normalize 不得重掷资质。
	talents := talentKey(s)
	st.Normalize()
	if got := talentKey(&st.Summons[0]); got != talents {
		t.Fatalf("重复 Normalize 重掷了资质: %v -> %v", talents, got)
	}
}

func TestSummonMigrateClampsMaxGrade(t *testing.T) {
	st := &PlayerState{
		UID: 100002,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID:   10000201,
			TypeID:     11011,
			Grade:      121,
			Exp:        999,
			Grow:       2,
			TalentInit: true,
		}}},
	}
	st.Normalize()
	s := &st.Summons[0]
	if s.Grade != 120 || s.Exp != 0 {
		t.Fatalf("越界等级应钳到 120/Exp=0，实得 grade=%d exp=%d", s.Grade, s.Exp)
	}
	if s.Jingjie != 5 {
		t.Fatalf("120 级境界应为 5，实得 %d", s.Jingjie)
	}
}

func TestNormalizeInitGourdExp(t *testing.T) {
	st := &PlayerState{UID: 100003}
	st.Normalize()
	if st.GourdExp == nil {
		t.Fatal("GourdExp 应惰性初始化")
	}
}

// talentKey 把 15 项资质压成可比较数组，用于幂等断言。
func talentKey(s *SummonInstance) [15]uint32 {
	return [15]uint32{
		s.ZzHP, s.ZzMP, s.ZzAtt, s.ZzFangyu, s.ZzSpe, s.ZzQiangfa, s.ZzKangfa,
		s.IniHP, s.IniMP, s.IniAtt, s.IniFangyu, s.IniSpe, s.IniQiangfa, s.IniKangfa,
		s.Lianyao,
	}
}

func TestApplySummonGrowthUsesTalent(t *testing.T) {
	s := SummonInstance{
		TypeID: 11011,
		Grade:  5,
		Grow:   3,
		Rarity: 0, // 品级按配置权威重算，不由成长函数硬编码为 1
		Life:   2000,
		ZzAtt:  10, IniAtt: 100,
		ZzHP: 2, IniHP: 20,
	}
	ApplySummonGrowth(&s)
	if s.Att != 140 {
		t.Fatalf("Att=%d want 140 (100+10×4)", s.Att)
	}
	if s.MaxHP != 28 {
		t.Fatalf("MaxHP=%d want 28 (20+2×4)", s.MaxHP)
	}
	if s.Grow != 3 || s.Life != 2000 {
		t.Fatalf("成长函数不得覆盖 Grow/Life: grow=%d life=%d", s.Grow, s.Life)
	}
	if s.Rarity != 1 {
		t.Fatalf("品级应按配置重算为 1（11011 常见），实得 %d", s.Rarity)
	}
	if s.Jingjie != 1 {
		t.Fatalf("5 级境界应为 1，实得 %d", s.Jingjie)
	}
}
