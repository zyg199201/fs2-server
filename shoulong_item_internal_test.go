package fs2server

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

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
		{"LS03054S", "魔", 2, 5, 3},   // S 后缀 = 稀有（grow=3 只是成长档）
		{"LS01051", "仙灵", 1, 5, 1},   // 无 S = 普通
		{"LS02011", "仙灵", 1, 1, 2},   // 无 S = 普通
		{"LS03032", "精怪", 1, 3, 3},   // grow=3 但无 S/无珍稀 = 普通
		{"LS00028", "仙灵", 1, 4, 1},   // 老笼子：描述给境界/种族
		{"LS00023", "通用", 1, 0, 1},   // 老笼子：普通的灵兽
		{"LS00024", "通用", 2, 0, 2},   // 老笼子：精良的灵兽
		{"LS00025", "通用", 3, 0, 3},   // 老笼子：珍稀的灵兽
	}
	for _, c := range cases {
		sc, ok := summonpkg.ShoulongItem(c.ctype)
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
		sc, ok := summonpkg.ShoulongItem(ctype)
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
	if p := summonpkg.SummonProp(22101); p.Rarity != 10 {
		t.Fatalf("22101 小白素贞 rarity=%d，期望 10（神兽）", p.Rarity)
	}
	for _, race := range []string{"仙灵", "精怪", "魂", "魔", "异物"} {
		for _, rar := range []uint32{1, 2, 3} {
			for _, id := range summonpkg.SummonTypeIDs(race, 0, rar) {
				if p := summonpkg.SummonProp(id); p.Rarity > 4 {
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
		ids := summonpkg.SummonTypeIDs(q.race, 0, q.rarity)
		if len(ids) == 0 {
			t.Fatalf("race=%s rarity=%d 无可用 typeid", q.race, q.rarity)
		}
		types := map[string]bool{}
		for _, id := range ids {
			p := summonpkg.SummonProp(id)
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

// TestShoulongPetExcludesDivineAndFixed 兽笼只能开普通灵兽：
// 神兽（rarity=10）和固定档（rarity=0，图鉴占位/剧情宠）都不得出现在开笼结果里。
//
// 回归背景（2026-12-15 玩家反馈「有的兽笼直接给神兽」）：ShoulongPet 的第二/三级
// 兜底会把 rarity 传 0（不限品质），而 summonpkg.SummonTypeIDs 对 0 不过滤，于是
// 22101 小白素贞 / 43101 夔牛 / 51101 哪吒 / 32101 敖丙之魂（全是缘生境界）
// 落进了缘生笼的候选池。
func TestShoulongPetExcludesDivineAndFixed(t *testing.T) {
	types := summonpkg.ShoulongItemTypes()
	if len(types) == 0 {
		t.Fatal("兽笼配置为空")
	}
	for _, ct := range types {
		st := &PlayerState{}
		for k := 0; k < 3; k++ {
			roll, ok := ShoulongPet(st, uint32(90000+k), ct)
			if !ok {
				continue
			}
			p := summonpkg.SummonProp(roll.TypeID)
			if p.Rarity > 4 || p.Rarity == 0 {
				t.Fatalf("兽笼 %s 开出 typeid=%d %s rarity=%d（神兽/固定档不得进笼）",
					ct, roll.TypeID, p.Name, p.Rarity)
			}
		}
	}
}

// TestShoulongPreviewCarriesBirthSkill 兽笼预览/开笼的技能表必须带「天生技」。
//
// 客户端 summon_egg_panel 的专精栏（race_skill_list）直接读 struct66 的
// TalentSkills，net/summon.lua rpc_client_summon_shoulong_info 也是
// race_skill_list = skill_info.TalentSkills。兽笼走 SummonSkillSetRandom，
// 天生技不进 SkillLib（境界 0 会让面板崩），所以必须在 payload 层补回。
func TestShoulongPreviewCarriesBirthSkill(t *testing.T) {
	st := &PlayerState{}
	roll, ok := ShoulongPet(st, 70001, "LS01051") // 灵虚·普通·仙灵
	if !ok {
		t.Skip("配置里没有 LS01051")
	}
	preview := &SummonInstance{
		TypeID: roll.TypeID, Skills: roll.Skills,
		SkillLib: roll.SkillLib, TalentSkills: roll.TalentSkills,
	}
	want := SummonBirthSkills(preview)
	if len(want) == 0 {
		t.Fatalf("typeid=%d 取不到天生技", roll.TypeID)
	}
	m := buildSummonSkillMap(preview)
	got := map[string]bool{}
	if list, ok := m["TalentSkills"].([]interface{}); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				got[s] = true
			}
		}
	}
	for _, id := range want {
		if !got[id] {
			t.Errorf("兽笼预览 TalentSkills 缺天生技 %q（实得 %v）", id, got)
		}
	}
}
