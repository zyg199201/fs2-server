package test

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

// test/skills_data_test.go —— D1-lite 技能公式表的加载与抽取测试。

func TestSkillsDataLoad(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 全量技能表：714 角色 + 224 宠物 + 80 法宝 + 36 套装 + 37 杂项 = 1091。
	// 九黎巫毒系保真修复只补 by_group 两条（131060 掠骨 / 131110 重劫——by_id
	// 各级原本存在，缺的是组级审核声明，导致骷髅无来源、重劫被动不被登记）。
	// 2026-12-04 宠物精怪系 per-level：29 组补齐 1~4 级 by_id 共 112 条
	// （用户要求按技能等级结算）→ 期望 1091 → 1203，宠物 224 → 336。
	// 同日偏差待办全量修：按客户端 info_skill_config.lua.dec 各级权威
	// desc 再补齐 532 条灵兽 1~4 级（公式随级替换）→ 期望 1203 → 1735，
	// 宠物 336 → 868。
	// 2026-12-17：灵兽技能表后续扩充到当前数据口径（by_id 1958，宠物 1088），
	// 与 assets/embed/data/skills_data.json 实际条目一致；分类分布断言同步更新。
	if len(data.ByID) != 1958 {
		t.Fatalf("by_id 共 %d 条，期望 1958", len(data.ByID))
	}
	// 圣巫 132 保真修复新增 by_group 132080（化魄组级审核声明，by_id 各级
	// 原本存在）→ 期望 114 → 115。
	// 九黎 133 木正系保真修复新增 by_group 133010/133020/133090（三个被动组
	// 组级卫生条目；by_id passive 已可登记，补组级只为守卫友好）→ 期望 115 → 118。
	// 八景宫 161/162/163 保真修复新增 by_group 161010 清净 / 161020 蓄锐 /
	// 161030 冲盈 / 162100 玄通术（4 个被动组级条目，by_id 各级原本存在但无
	// 组级 effect_defs → 被动机制空转）→ 期望 118 → 122。
	if len(data.ByGroup) != 122 {
		t.Fatalf("by_group 共 %d 条，期望 122", len(data.ByGroup))
	}
	// 分类字段可用：kind 与 category 随表带入（宠物/法宝分类整理解导出）
	kinds := map[string]int{}
	for _, s := range data.ByID {
		kinds[s.Kind]++
	}
	if kinds["hero"] != 714 || kinds["pet"] != 1088 || kinds["fabao"] != 80 {
		t.Fatalf("kind 分布不符: %v", kinds)
	}
}

func TestSkillsDataFormulaAndCost(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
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
