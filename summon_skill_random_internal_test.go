package fs2server

import "testing"

// TestSummonSkillSetRandomRespectsCap 验证兽笼开宠点亮规则：
//   - 点亮总数 = 可点亮总数的一半（至少 1）；
//   - 每个有技能的境界至少点亮 1 个（保证客户端孔位解锁到最高境界）；
//   - 点亮境界不超过 skillCap；技能孔/专精栏为空。
func TestSummonSkillSetRandomRespectsCap(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("技能配置未加载: %v", summonSkillErr)
	}
	const typeID = 11011
	for cap := uint32(1); cap <= 5; cap++ {
		skills, lib, talents := SummonSkillSetRandom(typeID, cap)
		if len(skills) != 0 {
			t.Fatalf("cap=%d 技能孔应初始为空，实得 %d 个", cap, len(skills))
		}
		if len(talents) != 0 {
			t.Fatalf("cap=%d 专精栏应初始为空，实得 %d 个", cap, len(talents))
		}
		_, allLib, _, _ := summonSkillCollect(typeID, cap)
		want := len(allLib) / 2
		if want == 0 {
			want = 1
		}
		if len(lib) != want {
			t.Fatalf("cap=%d 点亮 %d 个，期望 %d（可点亮 %d 的一半）", cap, len(lib), want, len(allLib))
		}
		// 每个有技能的境界至少点亮 1 个。
		groups := map[uint32]int{}
		for _, base := range allLib {
			groups[cfg.baseJingjie[base]]++
		}
		litByJj := map[uint32]int{}
		for _, base := range lib {
			jj, ok := cfg.baseJingjie[base]
			if !ok {
				t.Fatalf("cap=%d 点亮技能 %q 不在配置索引", cap, base)
			}
			if jj > cap {
				t.Fatalf("cap=%d 点亮了境界 %d 的技能 %q", cap, jj, base)
			}
			litByJj[jj]++
		}
		for jj, cnt := range groups {
			if cnt > 0 && jj >= 1 && jj <= cap && litByJj[jj] == 0 {
				t.Fatalf("cap=%d 境界 %d 有 %d 个技能但一个都没点亮（孔位不会解锁）", cap, jj, cnt)
			}
		}
	}
}

// TestSummonSkillSetRandomLightsOnly 保证开出的灵兽上方有点亮技能、技能孔为空。
func TestSummonSkillSetRandomLightsOnly(t *testing.T) {
	for _, cap := range []uint32{1, 3, 5} {
		skills, lib, _ := SummonSkillSetRandom(11011, cap)
		if len(lib) == 0 {
			t.Fatalf("cap=%d 开出的灵兽没有任何点亮技能", cap)
		}
		if len(skills) != 0 {
			t.Fatalf("cap=%d 技能孔不应预装技能", cap)
		}
	}
}
