package fs2server

import "testing"

// TestSummonSkillSetRandomRespectsCap 验证兽笼开宠技能规则：
//   - 激活技能的解锁境界不超过兽笼境界（旋照不会带筑基技能）；
//   - 激活数不超过已激活栏上限，且不超过可学习总数的一半；
//   - 技能库保持全量（含更高境界技能），升级后仍可学习。
func TestSummonSkillSetRandomRespectsCap(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("技能配置未加载: %v", summonSkillErr)
	}
	// 11011 = 仙灵·刺灵，class 1，覆盖公共+种族技能。
	const typeID = 11011
	for cap := uint32(1); cap <= 5; cap++ {
		skills, lib, _ := SummonSkillSetRandom(typeID, cap)
		if len(skills) > cfg.Policy.MaxActiveSkills {
			t.Fatalf("cap=%d 激活 %d 个技能，超过上限 %d", cap, len(skills), cfg.Policy.MaxActiveSkills)
		}
		if half := len(lib) / 2; len(skills) > half && half > 0 {
			t.Fatalf("cap=%d 激活 %d 个，超过可学习总数 %d 的一半 %d", cap, len(skills), len(lib), half)
		}
		for _, full := range skills {
			if len(full) < 2 {
				t.Fatalf("cap=%d 激活技能 id 非法: %q", cap, full)
			}
			base := full[:len(full)-1]
			jj, ok := cfg.baseJingjie[base]
			if !ok {
				t.Fatalf("cap=%d 激活技能 %q 的 base %q 不在配置索引", cap, full, base)
			}
			if jj > cap {
				t.Fatalf("cap=%d 激活了境界 %d 的技能 %q（不到境界不得激活）", cap, jj, full)
			}
		}
		if cap < 5 {
			hasHigher := false
			for _, base := range lib {
				if cfg.baseJingjie[base] > cap {
					hasHigher = true
					break
				}
			}
			if !hasHigher {
				t.Fatalf("cap=%d 技能库未包含更高境界技能，升级后将无法继续学习", cap)
			}
		}
	}
}

// TestSummonSkillSetRandomHasSkills 保证开出的灵兽至少有技能可激活（池非空时）。
func TestSummonSkillSetRandomHasSkills(t *testing.T) {
	for _, cap := range []uint32{1, 3, 5} {
		skills, _, _ := SummonSkillSetRandom(11011, cap)
		if len(skills) == 0 {
			t.Fatalf("cap=%d 开出的灵兽没有任何激活技能", cap)
		}
	}
}