package fs2server

import "testing"

// TestSummonTalentZzFollowsType 验证资质（Zz*）按类型生成：
// 血宠气血、法宠强法/法力、攻宠攻击、敏宠速度 应稳定最高。
// 慧根（Ini*）不参与本断言——用户口径：慧根统一，只有资质区分类型。
func TestSummonTalentZzFollowsType(t *testing.T) {
	cases := []struct {
		typeID  uint32
		typ     string
		primary []string
	}{
		{11011, "攻", []string{"att"}},
		{22022, "法", []string{"qiang", "mp"}},
		{33041, "血", []string{"hp"}},
		{24052, "敏", []string{"spe"}},
	}
	for _, c := range cases {
		const n = 200
		sums := map[string]uint64{}
		for i := 0; i < n; i++ {
			s := NewSummonInstance(uint32(i+1), c.typeID)
			sums["hp"] += uint64(s.ZzHP)
			sums["mp"] += uint64(s.ZzMP)
			sums["att"] += uint64(s.ZzAtt)
			sums["def"] += uint64(s.ZzFangyu)
			sums["spe"] += uint64(s.ZzSpe)
			sums["qiang"] += uint64(s.ZzQiangfa)
			sums["kang"] += uint64(s.ZzKangfa)
		}
		avg := map[string]float64{}
		for k, v := range sums {
			avg[k] = float64(v) / n
		}
		best := 0.0
		for _, k := range c.primary {
			if avg[k] > best {
				best = avg[k]
			}
		}
		for k, v := range avg {
			if containsStrTalent(c.primary, k) {
				continue
			}
			if v >= best {
				t.Fatalf("%s型(typeid=%d) 非主属性 %s 均值 %.1f >= 主属性 %.1f（类型未生效）",
					c.typ, c.typeID, k, v, best)
			}
		}
	}
}

func containsStrTalent(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
// TestSummonZZMaxFormula 验证客户端权威公式：
// grow 1/2/3 → ×0.8/×0.9/×1.0；grow 4（神兽）→ ×1.25。
func TestSummonZZMaxFormula(t *testing.T) {
	cases := []struct{ raw, grow, want uint32 }{
		{100, 1, 80}, {100, 2, 90}, {100, 3, 100}, {100, 4, 125},
		{143, 1, 114}, {0, 3, 0}, {81, 1, 64},
	}
	for _, c := range cases {
		if got := summonZZMax(c.raw, c.grow); got != c.want {
			t.Fatalf("summonZZMax(%d,%d)=%d，期望 %d", c.raw, c.grow, got, c.want)
		}
	}
}

// TestSummonTalentWithinGrowScaledMax 验证随机资质不超过「图鉴上限 × 成长档缩放」。
func TestSummonTalentWithinGrowScaledMax(t *testing.T) {
	s := NewSummonInstance(1, 33041) // 血型，默认 grow=1 → 上限 ×0.8
	cfg := SummonProp(33041)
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
		limit := summonZZMax(c.raw, s.Grow)
		if c.val > limit {
			t.Fatalf("%s 资质 %d 超过上限 %d（原始 %d × grow%d 缩放）", c.name, c.val, limit, c.raw, s.Grow)
		}
	}
}
