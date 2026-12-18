package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
)

// TestSkillIDStringNatural 技能 id 必须是自然长度字符串。
// 补零（%07d）会让客户端本地表与导出表都查不到，导致等级显示 1、
// 技能名变 "???"、被动过滤失效（反馈第 5、7 条）。
func TestSkillIDStringNatural(t *testing.T) {
	cases := map[uint32]string{
		6455:    "6455",
		1110102: "1110102",
		1810001: "1810001",
	}
	for sid, want := range cases {
		if got := skillIDString(sid); got != want {
			t.Fatalf("skillIDString(%d)=%q，期望 %q（不能补零）", sid, got, want)
		}
	}
}

// TestFilterCastableDropsPassive 灵兽/玩家共用的可放技能过滤必须剔掉被动技能。
func TestFilterCastableDropsPassive(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Skipf("技能表不可用：%v", err)
	}
	var passive, active uint32
	for id, info := range data.ByID {
		v, err := strconv.ParseUint(id, 10, 32)
		if err != nil || v == 0 {
			continue
		}
		if info.Passive && passive == 0 {
			passive = uint32(v)
		}
		if !info.Passive && info.CD > 0 && active == 0 {
			active = uint32(v)
		}
		if passive != 0 && active != 0 {
			break
		}
	}
	if passive == 0 || active == 0 {
		t.Skip("技能表中未找到被动/主动样本")
	}
	got := filterCastableSkillIDs([]uint32{passive, active})
	for _, id := range got {
		if id == passive {
			t.Fatalf("被动技能 %d 不应出现在可放列表：%v", passive, got)
		}
	}
	kept := false
	for _, id := range got {
		if id == active {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("主动技能 %d 应保留：%v", active, got)
	}
}

// TestApplySummonGrowthAddsNewJingjieBases 跨境界时把新境界的技能 base
// 补进 SkillLib；同境界内不动（防止把开宠未点亮的技能补齐）。
func TestApplySummonGrowthAddsNewJingjieBases(t *testing.T) {
	if LoadSummonSkillConfig() == nil {
		t.Skip("灵兽技能配置不可用")
	}
	s := NewSummonInstance(1, 11011)
	s.Grade = 20
	s.SkillLib = nil // 首次构造：按境界 1 生成
	ApplySummonGrowth(&s)
	if s.Jingjie != 1 {
		t.Fatalf("Grade=20 应属境界 1，实际 %d", s.Jingjie)
	}
	base1 := len(s.SkillLib)
	if base1 == 0 {
		t.Skip("配置未给出境界 1 技能，跳过")
	}

	// 同境界内升级：SkillLib 不变。
	s.Grade = 20
	ApplySummonGrowth(&s)
	if len(s.SkillLib) != base1 {
		t.Fatalf("同境界内 SkillLib 不应变化：%d -> %d", base1, len(s.SkillLib))
	}

	// 跨到境界 2：新境界 base 必须补进来。
	s.Grade = 21
	ApplySummonGrowth(&s)
	if s.Jingjie != 2 {
		t.Fatalf("Grade=21 应属境界 2，实际 %d", s.Jingjie)
	}
	if len(s.SkillLib) <= base1 {
		t.Fatalf("跨境界后应补入新境界技能：%d -> %d", base1, len(s.SkillLib))
	}
	// 幂等：再算一次不应重复追加。
	n := len(s.SkillLib)
	ApplySummonGrowth(&s)
	if len(s.SkillLib) != n {
		t.Fatalf("重复 ApplySummonGrowth 不应重复追加：%d -> %d", n, len(s.SkillLib))
	}
}
