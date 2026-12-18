package test

import (
	fightpkg "fs2server/internal/fight"
	"testing"
)

// test/fight_tables_test.go —— 战斗客户端资源表（client_skill/fight_status）
// 的加载与锚点断言。锚点见 fight-cmd 重构计划任务 2.3。

func TestFightTablesLoad(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("LoadFightTables: %v", err)
	}
	// T8：主表 759 + 权威导出补入 1215（法宝/灵兽/boss/产物/香火）= 1974 条
	if len(tables.ClientSkills) != 1974 {
		t.Fatalf("client_skill 共 %d 条，期望 1974", len(tables.ClientSkills))
	}
	if len(tables.FightStatus) != 217 {
		t.Fatalf("fight_status 共 %d 条，期望 217", len(tables.FightStatus))
	}
}

// 锚点：1110101 ∈ client_skill 且 skill_effect="11101"
func TestFightTablesAnchorClientSkill(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("LoadFightTables: %v", err)
	}
	s := tables.ClientSkills["1110101"]
	if s == nil {
		t.Fatalf("1110101 不在 client_skill 表里")
	}
	if s.SkillEffect != "11101" {
		t.Fatalf("1110101 skill_effect = %q，期望 \"11101\"", s.SkillEffect)
	}
	if s.SkillType != "目标" || s.EffectType != "单体" {
		t.Fatalf("1110101 skill_type/effect_type = %q/%q", s.SkillType, s.EffectType)
	}
}

// T8 守护：法宝/灵兽技必须并入 client_skill，否则 composer 白名单
// （fightcomposer.go checkComposeWhitelist）会拒绝组装 → 战斗没有施法帧/伤害。
func TestFightTablesAnchorFabaoAndSummonSkills(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("LoadFightTables: %v", err)
	}
	for _, id := range []string{"1810101", "1811101", "1810401"} {
		s := tables.ClientSkills[id]
		if s == nil {
			t.Fatalf("%s 不在 client_skill 表里（法宝技白名单缺口回退）", id)
		}
		if s.SkillType != "法宝" {
			t.Fatalf("%s skill_type = %q，期望 \"法宝\"", id, s.SkillType)
		}
	}
	if s := tables.ClientSkills["1810101"]; s.SkillName != "神通降魔" || s.SkillEffect != "89301" || s.Scope != "TARGET_SIDE_ENEMY" {
		t.Fatalf("1810101 字段异常: %+v", s)
	}
	// 灵兽技来自 client_skill_summ：9601=生死劫（school=神兽）。
	if s := tables.ClientSkills["9601"]; s == nil || s.SkillName != "生死劫" || s.School != "神兽" {
		t.Fatalf("灵兽技 9601 字段异常: %+v", s)
	}
}

// 锚点：die/seal/xuli ∈ fight_status，且 HasStatus 白名单判断可用
func TestFightTablesAnchorFightStatus(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("LoadFightTables: %v", err)
	}
	for _, id := range []string{"die", "seal", "xuli"} {
		if !tables.HasStatus(id) {
			t.Fatalf("%s 不在 fight_status 白名单里", id)
		}
	}
	if tables.HasStatus("not_a_status") {
		t.Fatalf("not_a_status 不应通过白名单判断")
	}
	// 蓄力：effect_list=[1]、prop=增益，抽查字段解析
	xuli := tables.FightStatus["xuli"]
	if xuli == nil || xuli.Name != "蓄力" || xuli.Prop != "增益" || len(xuli.EffectList) != 1 || xuli.EffectList[0] != 1 {
		t.Fatalf("xuli 字段异常: %+v", xuli)
	}
}
