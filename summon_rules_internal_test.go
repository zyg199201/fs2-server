package fs2server

// summon_rules_internal_test.go —— 灵兽栏上限与兽笼道具技能。

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// TestSummonMaxCountBoundary 上限 = max(3, 3×境界)。
func TestSummonMaxCountBoundary(t *testing.T) {
	cases := []struct {
		jingjie uint32
		want    int32
	}{{0, 3}, {1, 3}, {3, 9}, {5, 15}}
	for _, c := range cases {
		st := &PlayerState{JIngjie: c.jingjie}
		if got := SummonMaxCount(st); got != c.want {
			t.Fatalf("境界 %d 上限=%d want %d", c.jingjie, got, c.want)
		}
	}
}

// TestShoulongCageKeepsItsJingjie 兽笼开出的灵兽境界必须等于兽笼标注的境界。
//
// 用户口径 2026-12-13（修正）：兽笼文案是「收服了一只缘生境界的异物宝宝」，
// 之前类型池按境界 0（不限）随机，缘生笼能开出灵虚宝宝，携带境界跟着变 5，
// 结果缘生/开光角色点开预览就弹「境界不足，无法开启」。
func TestShoulongCageKeepsItsJingjie(t *testing.T) {
	st := &PlayerState{}
	var inst uint32
	checked := 0
	for _, ct := range summonpkg.ShoulongItemTypes() {
		sc, ok := summonpkg.ShoulongItem(ct)
		if !ok || sc.Jingjie == 0 {
			continue // 「神秘的兽笼」这类没标注境界的笼子不在本口径内
		}
		inst++
		roll, ok := ShoulongPet(st, inst, ct)
		if !ok {
			t.Fatalf("兽笼 %s（境界 %d）开不出灵兽", ct, sc.Jingjie)
		}
		if got := summonpkg.SummonProp(roll.TypeID).Jingjie; got != sc.Jingjie {
			t.Fatalf("兽笼 %s 标注境界 %d，却开出境界 %d 的灵兽 %d", ct, sc.Jingjie, got, roll.TypeID)
		}
		if roll.SkillCap != sc.Jingjie {
			t.Fatalf("兽笼 %s 携带境界=%d，期望 %d", ct, roll.SkillCap, sc.Jingjie)
		}
		checked++
	}
	if checked < 40 {
		t.Fatalf("只校验了 %d 个兽笼，样本不足（数据表可能没加载）", checked)
	}
}

// TestShoulongSkillListStable 同一兽笼实例多次查询返回稳定列表（1~3 个）。
func TestShoulongSkillListStable(t *testing.T) {
	st := &PlayerState{}
	first := ShoulongSkillList(st, 7, "LS00020")
	if len(first) < 1 || len(first) > 3 {
		t.Fatalf("兽笼技能数量=%d，期望 1~3：%v", len(first), first)
	}
	again := ShoulongSkillList(st, 7, "LS00020")
	if len(again) != len(first) {
		t.Fatalf("重复查询长度不一致：%v vs %v", first, again)
	}
	for i := range first {
		if first[i] != again[i] {
			t.Fatalf("重复查询内容不一致：%v vs %v", first, again)
		}
	}
}

// TestSummonFuseChanceByJingjie 技能境界 1..5 → 50/40/30/20/10%。
func TestSummonFuseChanceByJingjie(t *testing.T) {
	if got := SummonFuseChance("no_such_skill"); got != 50 {
		t.Fatalf("未知境界应为 50%%，实得 %d", got)
	}
	for _, base := range SummonSkillBasesForTest() {
		jj, ok := SummonSkillJingjie(base)
		if !ok || jj == 0 {
			continue
		}
		exp := 60 - int(jj)*10
		if exp < 10 {
			exp = 10
		}
		if exp > 50 {
			exp = 50
		}
		if got := SummonFuseChance(base); got != exp {
			t.Fatalf("技能 %s 境界 %d 几率=%d want %d", base, jj, got, exp)
		}
		// 高级融合石：每技能 +10%。
		if got := SummonFuseChanceAdv(base); got != exp+10 {
			t.Fatalf("技能 %s 境界 %d 高级几率=%d want %d", base, jj, got, exp+10)
		}
	}
}

// TestSummonFuseRollAdvancedGuarantee 高级融合保底 1 个；普通掷骰结果是候选子集。
func TestSummonFuseRollAdvancedGuarantee(t *testing.T) {
	cands := []string{"no_such_skill"}
	got := SummonFuseRoll(cands, true)
	if len(got) != 1 || got[0] != "no_such_skill" {
		t.Fatalf("高级融合应保底 1 个，实得 %v", got)
	}
	for i := 0; i < 50; i++ {
		r := SummonFuseRoll(cands, false)
		if len(r) > 1 {
			t.Fatalf("普通掷骰不应超过候选数：%v", r)
		}
		for _, id := range r {
			if id != "no_such_skill" {
				t.Fatalf("掷骰结果不在候选内：%v", r)
			}
		}
	}
}
