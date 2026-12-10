package fs2server

import "testing"

// TestShoulongParse 验证兽笼双通道解析：
// 种族（Race 字段优先，描述/编号兜底）、品质档（grow 1/2/3 = 普通/稀有/珍品）、
// 境界（编号/描述）。带字母后缀的 ID（S/B/A）也必须能进表。
func TestShoulongParse(t *testing.T) {
	cases := []struct {
		ctype  string
		race   string
		rarity uint32
		jj     uint32
		grow   uint32
	}{
		{"LS01055SB", "异物", 2, 5, 1}, // S 后缀 = 稀有
		{"LS02055S", "异物", 2, 5, 2},  // S 后缀 = 稀有
		{"LS03054S", "魔", 2, 5, 3},    // S 后缀 = 稀有（grow=3 只是成长档）
		{"LS01051", "仙灵", 1, 5, 1},   // 无 S = 普通
		{"LS02011", "仙灵", 1, 1, 2},   // 无 S = 普通
		{"LS03032", "精怪", 1, 3, 3},   // grow=3 但无 S/无珍稀 = 普通
		{"LS00028", "仙灵", 1, 4, 1},   // 老笼子：描述给境界/种族
		{"LS00023", "通用", 1, 0, 1},   // 老笼子：普通的灵兽
		{"LS00024", "通用", 2, 0, 2},   // 老笼子：精良的灵兽
		{"LS00025", "通用", 3, 0, 3},   // 老笼子：珍稀的灵兽
	}
	for _, c := range cases {
		sc, ok := ShoulongItem(c.ctype)
		if !ok {
			t.Fatalf("%s 未解析到兽笼配置（块正则/后缀问题）", c.ctype)
		}
		if sc.Race != c.race {
			t.Errorf("%s race=%q，期望 %q", c.ctype, sc.Race, c.race)
		}
		if sc.Rarity != c.rarity {
			t.Errorf("%s rarity=%d，期望 %d（grow 映射）", c.ctype, sc.Rarity, c.rarity)
		}
		if sc.Jingjie != c.jj {
			t.Errorf("%s jingjie=%d，期望 %d", c.ctype, sc.Jingjie, c.jj)
		}
		if sc.Grow != c.grow {
			t.Errorf("%s grow=%d，期望 %d", c.ctype, sc.Grow, c.grow)
		}
	}
}

// TestShoulongContentsLabel 确认框文案按品质+种族展示。
func TestShoulongContentsLabel(t *testing.T) {
	cases := map[string]string{
		"LS03054S":  "稀有品质·魔族灵兽宝宝",
		"LS01055SB": "稀有品质·异物灵兽宝宝",
		"LS02055S":  "稀有品质·异物灵兽宝宝",
		"LS03032":   "普通品质·精怪灵兽宝宝",
		"LS00025":   "珍品品质·灵兽宝宝",
	}
	for ctype, want := range cases {
		sc, ok := ShoulongItem(ctype)
		if !ok {
			t.Fatalf("%s 未解析到", ctype)
		}
		if got := sc.ContentsLabel(); got != want {
			t.Errorf("%s ContentsLabel=%q，期望 %q", ctype, got, want)
		}
	}
}

// TestSummonTypeIDsExcludeDivine 神兽/固定档不得进入普通兽笼的造型池。
func TestSummonTypeIDsExcludeDivine(t *testing.T) {
	if p := SummonProp(22101); p.Rarity != 10 {
		t.Fatalf("22101 小白素贞 rarity=%d，期望 10（神兽）", p.Rarity)
	}
	for _, race := range []string{"仙灵", "精怪", "魂", "魔", "异物"} {
		for _, rar := range []uint32{1, 2, 3} {
			for _, id := range SummonTypeIDs(race, 0, rar) {
				if p := SummonProp(id); p.Rarity > 4 {
					t.Fatalf("race=%s rarity=%d 池混入特殊档 typeid=%d rarity=%d", race, rar, id, p.Rarity)
				}
			}
		}
	}
}

// TestSummonTypeIDsByRaceRarity 验证开宠筛选：种族固定、品质档固定，
// 且同一组合下有多个 type（攻/法/血/敏）可供随机。
func TestSummonTypeIDsByRaceRarity(t *testing.T) {
	for _, q := range []struct {
		race   string
		rarity uint32
	}{
		{"异物", 1}, {"异物", 2}, {"异物", 3},
		{"魔", 1}, {"魔", 2}, {"魔", 3},
		{"魂", 1}, {"仙灵", 1}, {"精怪", 3},
	} {
		ids := SummonTypeIDs(q.race, 0, q.rarity)
		if len(ids) == 0 {
			t.Fatalf("race=%s rarity=%d 无可用 typeid", q.race, q.rarity)
		}
		types := map[string]bool{}
		for _, id := range ids {
			p := SummonProp(id)
			if p.Race != q.race {
				t.Fatalf("race=%s rarity=%d 筛出跨种族 typeid=%d race=%s", q.race, q.rarity, id, p.Race)
			}
			if p.Rarity != q.rarity {
				t.Fatalf("race=%s rarity=%d 筛出跨品质 typeid=%d rarity=%d", q.race, q.rarity, id, p.Rarity)
			}
			types[p.Type] = true
		}
		if len(types) < 2 {
			t.Errorf("race=%s rarity=%d 只有类型 %v，无法做到攻法血敏随机", q.race, q.rarity, types)
		}
	}
}