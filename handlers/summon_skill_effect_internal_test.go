package handlers

// summon_skill_effect_internal_test.go —— 402 summon_element_t 面板增量的离线断言。
//
// 对应设计文档 §5.2 / §7 断言 8/8b/8c/11：
// 402 的 6 个字段全部无基础值（存档 SummonInstance 里没有对应字段），
// 标准是「0 基 + 已激活技能的 stat_mod 增量」，与战斗侧同源。
//
// 其中两个暴击程度（phy_baoji_rate / magic_baoji_rate）旧实现填的是
// `BaojiRate(PhyBaoji)` —— 那是**暴击率**，而客户端 tooltip 把它当**暴伤加成**
// （`value/10+100`，0 → 100%）。用户 2026-12-08 拍板确认语义，本轮纠偏。

import (
	"testing"

	"fs2server"
)

// summonElementFixture 造一只灵兽：Grades 按参数定（SummonJingjieByGrade: 41..60→3, 91+→5）。
func summonElementFixture(skills, skillLib []string, phyBaoji uint32) *fs2server.SummonInstance {
	sp := fs2server.NewSummonInstance(1, 11011)
	sp.Grade = 50
	fs2server.ApplySummonGrowth(&sp)
	sp.Skills = append([]string(nil), skills...)
	sp.SkillLib = append([]string(nil), skillLib...)
	sp.PhyBaoji = phyBaoji
	return &sp
}

// 断言 11：未激活时 402 六字段全 0 —— 尤其暴击程度不能是 `BaojiRate()` 的非零值。
func TestSummonElementMapZeroWhenNoActiveSkill(t *testing.T) {
	// PhyBaoji=100 时旧实现会算出非零的暴击率，用它把「旧口径」区分出来。
	s := summonElementFixture(nil, []string{"11"}, 100)
	m := summonElementMap(nil, s)

	for _, k := range []string{"phy_baoji_rate", "pofang", "phy_anti", "magic_baoji_rate", "magic_chuantou", "magic_kangxing"} {
		if got, _ := m[k].(int32); got != 0 {
			t.Errorf("未激活时 %s=%d，期望 0（暴击程度是暴伤加成，不是暴击率）", k, got)
		}
	}
	if len(m) != 6 {
		t.Errorf("402 字段数=%d，期望 6（字段集不许漂移）", len(m))
	}
}

// 断言 8：破防类技能激活后 402 该栏有增量。
func TestSummonElementMapAppliesActiveSkill(t *testing.T) {
	// 蛮力 9116：iWuliPofang，require_skill_lib_min=6 → 库补足 6 条。
	s := summonElementFixture([]string{"9116"}, []string{"1", "2", "3", "4", "5", "6"}, 0)
	m := summonElementMap(nil, s)
	got, _ := m["pofang"].(int32)
	if got <= 0 {
		t.Fatalf("激活蛮力后 pofang=%d，期望 > 0", got)
	}
	// 与战斗侧同值（同源）。
	mods := fs2server.SummonPanelAttrs(s)
	if want := fs2server.SummonPanelDelta(mods, "iWuliPofang"); got != want {
		t.Errorf("pofang=%d，期望与战斗增量 %d 一致", got, want)
	}
}

// 断言 8b：暴击程度 → 0 基 + 增量（不再填暴击率）。
func TestSummonElementMapBaojiRateIsDamageBonus(t *testing.T) {
	// 怒目 235 的公式 1/(iJingjie-5+1)*30 只在境界 5 为正 → Grade 100。
	sp := fs2server.NewSummonInstance(1, 11011)
	sp.Grade = 100 // → 境界 5
	fs2server.ApplySummonGrowth(&sp)
	sp.Skills = []string{"235"}
	sp.SkillLib = []string{"1", "2", "3", "4", "5", "6"}
	sp.PhyBaoji = 100 // 若旧实现，会算出非零暴击率

	m := summonElementMap(nil, &sp)
	got, _ := m["phy_baoji_rate"].(int32)
	mods := fs2server.SummonPanelAttrs(&sp)
	want := fs2server.SummonPanelDelta(mods, "iWuliBaojidu")

	if got != want {
		t.Fatalf("phy_baoji_rate=%d，期望=暴伤加成增量 %d（不是暴击率）", got, want)
	}
	if got <= 0 {
		t.Errorf("境界 5 的怒目应给出正的暴伤加成，实得 %d", got)
	}
	// 反证：不能等于暴击率函数 BaojiRate(100,100)。
	if old := int32(fs2server.BaojiRate(100, 100)); got == old {
		t.Errorf("phy_baoji_rate=%d 仍等于 BaojiRate(100,100)，说明还在填暴击率", got)
	}
}

// 断言 10：406 的 handler 侧 wrapper 与 fs2server 权威实现一致（防两份漂移）。
func TestSummonStructMapForwardsToAuthoritative(t *testing.T) {
	s := summonElementFixture([]string{"115"}, []string{"11"}, 0)
	fromHandler := summonStructMap(nil, s)
	fromRoot := fs2server.BuildSummonStructMap(s)

	if len(fromHandler) != len(fromRoot) {
		t.Fatalf("字段数 %d ≠ 权威 %d", len(fromHandler), len(fromRoot))
	}
	for k, v := range fromRoot {
		if got := fromHandler[k]; got != v {
			t.Errorf("字段 %s：handler=%v 权威=%v", k, got, v)
		}
	}
}
