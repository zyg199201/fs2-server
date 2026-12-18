package fs2server

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// TestSummonZZMaxFormula 验证客户端权威公式：
// grow 1/2/3 → ×0.8/×0.9/×1.0；grow 4（神兽）→ ×1.25。
func TestSummonZZMaxFormula(t *testing.T) {
	cases := []struct{ raw, grow, want uint32 }{
		{100, 1, 80}, {100, 2, 90}, {100, 3, 100}, {100, 4, 125},
		{143, 1, 114}, {0, 3, 0}, {81, 1, 64},
	}
	for _, c := range cases {
		if got := SummonZZMax(c.raw, c.grow); got != c.want {
			t.Fatalf("SummonZZMax(%d,%d)=%d，期望 %d", c.raw, c.grow, got, c.want)
		}
	}
}

// TestSummonTalentWithinGrowScaledMax 验证随机资质不超过「图鉴上限 × 成长档缩放」。
func TestSummonTalentWithinGrowScaledMax(t *testing.T) {
	s := NewSummonInstance(1, 33041) // 血型，默认 grow=1 → 上限 ×0.8
	cfg := summonpkg.SummonProp(33041)
	checks := []struct {
		name string
		val  uint32
		raw  uint32
	}{
		{"hp", s.ZzHP, cfg.Grow.HP}, {"mp", s.ZzMP, cfg.Grow.MP},
		{"att", s.ZzAtt, cfg.Grow.Attack}, {"def", s.ZzFangyu, cfg.Grow.Def},
		{"spe", s.ZzSpe, cfg.Grow.Speed}, {"qiang", s.ZzQiangfa, cfg.Grow.Qiang},
		{"kang", s.ZzKangfa, cfg.Grow.Kang},
	}
	for _, c := range checks {
		limit := SummonZZMax(c.raw, s.Grow)
		if c.val > limit {
			t.Fatalf("%s 资质 %d 超过上限 %d（原始 %d × grow%d 缩放）", c.name, c.val, limit, c.raw, s.Grow)
		}
	}
}

// TestSummonZZMaxMapUsesTypeLimits 验证 handlers 下发的资质上限按图鉴类型：
// 血型气血上限应远高于法力上限。
func TestSummonZZMaxMapUsesTypeLimits(t *testing.T) {
	// 33041 锁魂：血型，图鉴 max_zz_hp=143、max_zz_mp=41。
	cfg := summonpkg.SummonProp(33041)
	s := NewSummonInstance(1, 33041)
	hpMax := SummonZZMax(cfg.Grow.HP, s.Grow)
	mpMax := SummonZZMax(cfg.Grow.MP, s.Grow)
	if hpMax <= mpMax {
		t.Fatalf("血型气血上限 %d 应高于法力上限 %d", hpMax, mpMax)
	}
}
