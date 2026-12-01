package test

import (
	"testing"

	"fs2server"
)

// test/skills_data_test.go —— D1-lite 技能公式表的加载与抽取测试。

func TestSkillsDataLoad(t *testing.T) {
	data, err := fs2server.LoadSkillData()
	if err != nil {
		t.Fatalf("LoadSkillData: %v", err)
	}
	// 全量技能表：714 角色 + 224 宠物 + 80 法宝 + 36 套装 + 37 杂项 = 1091
	if len(data.ByID) != 1091 {
		t.Fatalf("by_id 共 %d 条，期望 1091", len(data.ByID))
	}
	if len(data.ByGroup) != 111 {
		t.Fatalf("by_group 共 %d 条，期望 111", len(data.ByGroup))
	}
	// 分类字段可用：kind 与 category 随表带入（宠物/法宝分类整理解导出）
	kinds := map[string]int{}
	for _, s := range data.ByID {
		kinds[s.Kind]++
	}
	if kinds["hero"] != 714 || kinds["pet"] != 224 || kinds["fabao"] != 80 {
		t.Fatalf("kind 分布不符: %v", kinds)
	}
}

func TestSkillsDataFormulaAndCost(t *testing.T) {
	data, err := fs2server.LoadSkillData()
	if err != nil {
		t.Fatalf("LoadSkillData: %v", err)
	}
	// 战击 1110103：伤害公式 (#k(iAttack)+982)，耗蓝 mp:#f[#k(iGrade)*5*2.3]
	if got := data.DamageFormula("1110103"); got != "#k(iAttack)+982" {
		t.Fatalf("1110103 伤害公式 = %q", got)
	}
	if got := data.CostExpr("1110103"); got != "#k(iGrade)*5*2.3" {
		t.Fatalf("1110103 耗蓝表达式 = %q", got)
	}
	// 剑荡四方 1110203：群体 4 目标，公式含 0.6 系数
	if got := data.DamageFormula("1110203"); got != "(#k(iAttack)+982)*0.6" {
		t.Fatalf("1110203 伤害公式 = %q", got)
	}
	if s := data.ByID["1110203"]; s == nil || s.AOE != 4 {
		t.Fatalf("1110203 AOE = %v，期望 4", s)
	}
	// 被动技能标记（竭泽 1110601）
	if s := data.ByID["1110601"]; s != nil && !s.Passive {
		t.Fatalf("1110601 应标为被动")
	}
	// 不存在的 id
	if got := data.DamageFormula("0000000"); got != "" {
		t.Fatalf("不存在的 id 返回 %q", got)
	}
}
