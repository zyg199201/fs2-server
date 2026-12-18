package fs2server

import "testing"

// TestSummonSkillLibExcludesZeroJingjie 守住 2026-12-14 真机回归：
//
// 客户端 summon_skill_panel._listener_lib 会用 data.base_id_to_jingjie[base] 去索引
// _common_skill_frame_list（只有 1..5 五格）。天生技族在客户端 info_skill_config_tmp
// 里的 jingjie 是 **0**，一旦出现在 SkillLib 里就会取到 nil 并抛
// `attempt to index local 'frame' (a nil value)`，整个 set_target 中断，
// 结果是「左边公共/专精技能亮着、右边已激活孔位全『未开启』」（fslog-0.txt:677）。
//
// 所以 SkillLib 只能包含 1..5 境的族；天生技走 TalentSkills + SummonEffectiveSkills。
func TestSummonSkillLibExcludesZeroJingjie(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("summon_skill_config 不可用: %v", summonSkillErr)
	}
	typeIDs := []uint32{
		11011, 11014, 11101, // 仙灵：普通 / 普通 / 神兽
		22001, 22101, // 精怪
		32001, 32101, // 魂
		43034, 43101, // 魔
		51023, 51101, // 异物
	}
	for _, typeID := range typeIDs {
		for jj := uint32(1); jj <= 5; jj++ {
			_, lib, _ := SummonSkillSet(typeID, jj)
			if len(lib) == 0 {
				t.Fatalf("typeid=%d 境界=%d 技能库为空", typeID, jj)
			}
			for _, base := range lib {
				if cfg.zeroAllow[base] {
					t.Errorf("typeid=%d 境界=%d：天生技族 %q 出现在 SkillLib —— 客户端境界=0，会让孔位全「未开启」",
						typeID, jj, base)
					continue
				}
				if bj := cfg.baseJingjie[base]; bj < 1 || bj > 5 {
					t.Errorf("typeid=%d 境界=%d：SkillLib 项 %q 的解锁境界=%d，客户端框位只有 1..5",
						typeID, jj, base, bj)
				}
			}
			// 开笼随机点亮同样不能带出天生技族。
			_, rlib, _ := SummonSkillSetRandom(typeID, jj)
			for _, base := range rlib {
				if cfg.zeroAllow[base] {
					t.Errorf("typeid=%d 境界=%d：开笼点亮里出现天生技族 %q", typeID, jj, base)
				}
			}
		}
	}
}

// TestBornSkillStillDeliveredOutOfLib 剔出 SkillLib 后，天生技仍要能从
// 专精栏 / 生效源拿到（否则等于把技能删了）。
func TestBornSkillStillDeliveredOutOfLib(t *testing.T) {
	skills, lib, talents := SummonSkillSet(11011, 3)
	birth := "6111"
	hasTal := false
	for _, id := range talents {
		if id == birth {
			hasTal = true
		}
	}
	if !hasTal {
		t.Fatalf("专精栏缺天生技 %s：talents=%v", birth, talents)
	}
	for _, base := range lib {
		if base == "611" {
			t.Fatalf("SkillLib 仍含天生技族 611：%v", lib)
		}
	}
	inst := &SummonInstance{TypeID: 11011, Jingjie: 3, Skills: skills, SkillLib: lib, TalentSkills: talents}
	eff := SummonEffectiveSkills(inst)
	hasEff := false
	for _, id := range eff {
		if id == birth {
			hasEff = true
		}
	}
	if !hasEff {
		t.Fatalf("生效源缺天生技 %s：%v", birth, eff)
	}
}
