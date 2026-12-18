package fs2server

import (
	neidancfg "fs2server/internal/neidan"
	"math/rand"
	"sort"
	"strings"
	"testing"
)

// TestNeidanConfigItems 校验内丹物品表：44 种可炼化内丹、排除经验球、关键字段。
func TestNeidanConfigItems(t *testing.T) {
	types := neidancfg.NeidanTypes()
	if len(types) != 44 {
		t.Fatalf("neidancfg.NeidanTypes() 数量=%d，期望 44", len(types))
	}
	if !sort.SliceIsSorted(types, func(i, j int) bool { return types[i] < types[j] }) {
		t.Fatalf("neidancfg.NeidanTypes() 未按 TypeID 升序：%v", types)
	}
	for _, id := range types {
		if id >= 5000 {
			t.Fatalf("可炼化池混入经验球 typeid=%d", id)
		}
		cfg, ok := neidancfg.NeidanItem(id)
		if !ok {
			t.Fatalf("neidancfg.NeidanItem(%d) 缺失", id)
		}
		if cfg.Grow < 1 || cfg.Grow > 4 {
			t.Fatalf("typeid=%d grow=%d，期望 1..4", id, cfg.Grow)
		}
		if cfg.SType == "" || cfg.Name == "" {
			t.Fatalf("typeid=%d 缺 sType/name：%+v", id, cfg)
		}
	}

	cfg, ok := neidancfg.NeidanItem(1001)
	if !ok {
		t.Fatalf("neidancfg.NeidanItem(1001) 缺失")
	}
	if cfg.SType != "ND01001" || cfg.Grow != 1 || cfg.Jingjie != 2 || cfg.Prob != 150 || cfg.MaxAmount != 1 {
		t.Fatalf("ND01001 配置不符：%+v", cfg)
	}
	if cfg.Name != "气吞山河" || cfg.ConflictName != "一气三清" {
		t.Fatalf("ND01001 名称/互斥不符：%+v", cfg)
	}

	if id, ok := neidancfg.NeidanTypeIDBySType("ND01001"); !ok || id != 1001 {
		t.Fatalf("neidancfg.NeidanTypeIDBySType(ND01001)=%d,%v，期望 1001", id, ok)
	}
	if _, ok := neidancfg.NeidanTypeIDBySType("BAD"); ok {
		t.Fatalf("非法 sType 不应命中")
	}
	id, ok := neidancfg.NeidanTypeIDByName("一气三清")
	if !ok {
		t.Fatalf("neidancfg.NeidanTypeIDByName(一气三清) 未命中")
	}
	if c, ok := neidancfg.NeidanItem(id); !ok || c.Name != "一气三清" {
		t.Fatalf("名称反查结果不符：id=%d cfg=%+v", id, c)
	}
}

// TestNeidanConfigExp 校验经验表 1..12 级与越界口径。
func TestNeidanConfigExp(t *testing.T) {
	if got := neidancfg.NeidanExpNeed(1001, 1); got != 100 {
		t.Fatalf("Need(1001,1)=%d，期望 100", got)
	}
	if got := neidancfg.NeidanExpNeed(1001, 12); got != 14600 {
		t.Fatalf("Need(1001,12)=%d，期望 14600", got)
	}
	if got := neidancfg.NeidanExpNeed(1001, 0); got != 0 {
		t.Fatalf("Need(1001,0)=%d，期望 0", got)
	}
	if got := neidancfg.NeidanExpNeed(1001, 13); got != 0 {
		t.Fatalf("Need(1001,13)=%d，期望 0", got)
	}
	if got := neidancfg.NeidanExpNeed(9999, 1); got != 0 {
		t.Fatalf("未知 type 的经验=%d，期望 0", got)
	}
}

// TestNeidanConfigAttrs 校验属性文本→服务端键：直接匹配、别名、百分比。
func TestNeidanConfigAttrs(t *testing.T) {
	speed := neidancfg.NeidanLevelAttrs(1005, 1)
	if speed["iSpeed"] != 17 {
		t.Fatalf("ND01005 1 级 iSpeed=%d，期望 17（%v）", speed["iSpeed"], speed)
	}
	if len(neidancfg.NeidanLevelAttrs(1005, 0)) != 0 {
		t.Fatalf("0 级属性应为空")
	}

	var sawPofang, sawPct bool
	for _, id := range neidancfg.NeidanTypes() {
		for lvl := uint32(1); lvl <= 12; lvl++ {
			for k, v := range neidancfg.NeidanLevelAttrs(id, lvl) {
				if v < 0 {
					t.Fatalf("typeid=%d lvl=%d %s=%d 为负", id, lvl, k, v)
				}
				if k == "iWuliPofang" && v > 0 {
					sawPofang = true
				}
				if k == "iHpMaxPct" && v > 0 {
					sawPct = true
					if _, hasAbs := neidancfg.NeidanLevelAttrs(id, lvl)["iHpMax"]; hasAbs {
						t.Fatalf("typeid=%d 百分比气血同时出现绝对值", id)
					}
				}
			}
		}
	}
	if !sawPofang {
		t.Fatalf("未解析出 iWuliPofang（破防等级别名失效）")
	}
	if !sawPct {
		t.Fatalf("未解析出 iHpMaxPct（百分比气血）")
	}
	if got := neidancfg.NeidanLevelAttrs(1009, 1)["iHpMaxPct"]; got == 0 {
		t.Fatalf("ND01009 1 级气血百分比=%d，期望 >0", got)
	}

	// 加载期不允许出现未识别的属性名，否则等于静默丢属性。
	if len(neidancfg.NeidanUnknownAttrNames()) != 0 {
		names := make([]string, 0, len(neidancfg.NeidanUnknownAttrNames()))
		for n := range neidancfg.NeidanUnknownAttrNames() {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Fatalf("存在未映射的内丹属性名：%s", strings.Join(names, ","))
	}
}

// TestNeidanRollType 抽样结果必须落在可炼化池内。
func TestNeidanRollType(t *testing.T) {
	pool := map[uint32]bool{}
	for _, id := range neidancfg.NeidanTypes() {
		pool[id] = true
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 200; i++ {
		id, ok := neidancfg.NeidanRollType(rng)
		if !ok || !pool[id] {
			t.Fatalf("第 %d 次抽样 id=%d ok=%v 不在池内", i, id, ok)
		}
	}
}

// TestNeidanFeedOrbs 经验球/经验珠：吞噬经验从 desc 解析，进炼化池但不进召唤池。
func TestNeidanFeedOrbs(t *testing.T) {
	cases := []struct {
		id  uint32
		exp uint64
	}{
		{5001, 1200}, // ND05001 内丹经验球
		{5002, 120},  // ND05002 内丹经验珠
	}
	for _, c := range cases {
		cfg, ok := neidancfg.NeidanItem(c.id)
		if !ok {
			t.Fatalf("neidancfg.NeidanItem(%d) 缺失", c.id)
		}
		if cfg.FeedExp != c.exp {
			t.Fatalf("typeid=%d FeedExp=%d，期望 %d（desc=%q）", c.id, cfg.FeedExp, c.exp, cfg.Desc)
		}
	}

	// 召唤池保持只含普通内丹。
	for _, id := range neidancfg.NeidanTypes() {
		if id >= 5000 {
			t.Fatalf("neidancfg.NeidanTypes() 混入经验球 typeid=%d", id)
		}
	}

	// 炼化池必须同时包含普通内丹与两种经验球。
	all := map[uint32]bool{}
	for _, id := range neidancfg.NeidanAllTypes() {
		all[id] = true
	}
	if !all[1001] || !all[5001] || !all[5002] {
		t.Fatalf("neidancfg.NeidanAllTypes() 缺项：%v", neidancfg.NeidanAllTypes())
	}
	if got, want := len(neidancfg.NeidanAllTypes()), len(neidancfg.NeidanTypes())+2; got != want {
		t.Fatalf("neidancfg.NeidanAllTypes() 数量=%d，期望 %d", got, want)
	}

	// 炼化抽样必须能命中经验球（prob=1000，权重远高于普通丹）。
	rng := rand.New(rand.NewSource(7))
	sawOrb := false
	for i := 0; i < 2000; i++ {
		id, ok := neidancfg.NeidanRollTypeAll(rng)
		if !ok {
			t.Fatalf("neidancfg.NeidanRollTypeAll 抽样失败")
		}
		if c, ok := neidancfg.NeidanItem(id); ok && c.FeedExp > 0 {
			sawOrb = true
			break
		}
	}
	if !sawOrb {
		t.Fatalf("炼化抽样 2000 次未命中经验球")
	}
}

// TestNeidanRollTypeAtStep 火焰档位越高，产出的内丹品质档越高。
func TestNeidanRollTypeAtStep(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	sample := func(step int32) map[uint32]int {
		m := map[uint32]int{}
		for i := 0; i < 3000; i++ {
			id, ok := neidancfg.NeidanRollTypeAtStep(step, rng)
			if !ok {
				t.Fatalf("档位 %d 抽样失败", step)
			}
			m[id]++
		}
		return m
	}
	growOf := func(id uint32) uint32 {
		cfg, ok := neidancfg.NeidanItem(id)
		if !ok {
			t.Fatalf("neidancfg.NeidanItem(%d) 缺失", id)
		}
		return cfg.Grow
	}
	highCount := func(m map[uint32]int) int {
		n := 0
		for id, c := range m {
			cfg, ok := neidancfg.NeidanItem(id)
			if !ok || cfg.FeedExp > 0 {
				continue // 经验球不参与品质档统计
			}
			if cfg.Grow >= 3 {
				n += c
			}
		}
		return n
	}
	hasOrb := func(m map[uint32]int) bool {
		for id, c := range m {
			if c > 0 {
				if cfg, ok := neidancfg.NeidanItem(id); ok && cfg.FeedExp > 0 {
					return true
				}
			}
		}
		return false
	}

	fire1 := sample(1)
	fire5 := sample(5)
	// 凡火（1 档）不产出 4 档高级内丹。
	for id, c := range fire1 {
		if c > 0 && growOf(id) == 4 {
			t.Fatalf("凡火产出了 grow=4 的 typeid=%d", id)
		}
	}
	if highCount(fire5) <= highCount(fire1)*2 {
		t.Fatalf("5 档高级产出=%d，应显著高于 1 档=%d", highCount(fire5), highCount(fire1))
	}
	if !hasOrb(fire1) || !hasOrb(fire5) {
		t.Fatalf("经验球未在档位抽样中出现")
	}
}

// TestNeidanOrbChanceFivePercent 经验球产出恒定 5%（不随火焰档位变化）。
func TestNeidanOrbChanceFivePercent(t *testing.T) {
	rng := rand.New(rand.NewSource(2026))
	const n = 20000
	orbs := 0
	for i := 0; i < n; i++ {
		id, ok := neidancfg.NeidanRollTypeAtStep(3, rng)
		if !ok {
			t.Fatalf("抽样失败")
		}
		if cfg, ok := neidancfg.NeidanItem(id); ok && cfg.FeedExp > 0 {
			orbs++
		}
	}
	ratio := float64(orbs) / float64(n)
	if ratio < 0.04 || ratio > 0.06 {
		t.Fatalf("经验球占比=%.3f，期望约 0.05", ratio)
	}
}

// TestNeidanRollIncludesGrow4 档 5 抽样必须出现 grow=4 的属性内丹（非经验球），
// 防止“橙色只出经验球”的回归。
func TestNeidanRollIncludesGrow4(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	sawGrow4 := false
	for i := 0; i < 5000; i++ {
		id, ok := neidancfg.NeidanRollTypeAtStep(5, rng)
		if !ok {
			t.Fatalf("档 5 抽样失败")
		}
		cfg, ok := neidancfg.NeidanItem(id)
		if !ok {
			t.Fatalf("neidancfg.NeidanItem(%d) 缺失", id)
		}
		if cfg.FeedExp == 0 && cfg.Grow == 4 {
			sawGrow4 = true
			break
		}
	}
	if !sawGrow4 {
		t.Fatal("档 5 抽样 5000 次未出现 grow=4 属性内丹")
	}
}

// TestNeidanRollRespectsStepCap 低级火焰档不产出超过档位品质的内丹（档 N ≤ grow N）。
func TestNeidanRollRespectsStepCap(t *testing.T) {
	for step := int32(1); step <= 3; step++ {
		rng := rand.New(rand.NewSource(int64(100 + step)))
		for i := 0; i < 3000; i++ {
			id, ok := neidancfg.NeidanRollTypeAtStep(step, rng)
			if !ok {
				t.Fatalf("档 %d 抽样失败", step)
			}
			cfg, ok := neidancfg.NeidanItem(id)
			if !ok {
				t.Fatalf("neidancfg.NeidanItem(%d) 缺失", id)
			}
			if cfg.FeedExp > 0 {
				continue // 经验球不受品质档限制
			}
			if cfg.Grow > uint32(step) {
				t.Fatalf("档 %d 产出了 grow=%d 的 %s", step, cfg.Grow, cfg.SType)
			}
		}
	}
}

// TestNeidanOrbRespectsStepCap 经验球也有品质：低档只出紫珠（101），橙球（102）4 档起。
func TestNeidanOrbRespectsStepCap(t *testing.T) {
	// 档 1/2：命中经验球必须是 grow=101（内丹经验珠）。
	for _, step := range []int32{1, 2} {
		rng := rand.New(rand.NewSource(int64(200 + step)))
		for i := 0; i < 3000; i++ {
			id, ok := neidancfg.NeidanRollTypeAtStep(step, rng)
			if !ok {
				t.Fatalf("档 %d 抽样失败", step)
			}
			cfg, _ := neidancfg.NeidanItem(id)
			if cfg.FeedExp > 0 && cfg.Grow != 101 {
				t.Fatalf("档 %d 产出了高品质经验球 grow=%d（%s）", step, cfg.Grow, cfg.SType)
			}
		}
	}
	// 档 4：应能出现橙色经验球（grow=102）。
	rng := rand.New(rand.NewSource(9))
	sawOrangeOrb := false
	for i := 0; i < 5000; i++ {
		id, _ := neidancfg.NeidanRollTypeAtStep(4, rng)
		cfg, _ := neidancfg.NeidanItem(id)
		if cfg.FeedExp > 0 && cfg.Grow == 102 {
			sawOrangeOrb = true
			break
		}
	}
	if !sawOrangeOrb {
		t.Fatal("档 4 抽样 5000 次未出现橙色经验球（grow=102）")
	}
}
