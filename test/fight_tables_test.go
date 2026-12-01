package test

import (
	"testing"

	"fs2server"
)

// test/fight_tables_test.go —— 战斗客户端资源表（client_skill/fight_status）
// 的加载与锚点断言。锚点见 fight-cmd 重构计划任务 2.3。

func TestFightTablesLoad(t *testing.T) {
	tables, err := fs2server.LoadFightTables()
	if err != nil {
		t.Fatalf("LoadFightTables: %v", err)
	}
	if len(tables.ClientSkills) != 759 {
		t.Fatalf("client_skill 共 %d 条，期望 759", len(tables.ClientSkills))
	}
	if len(tables.FightStatus) != 217 {
		t.Fatalf("fight_status 共 %d 条，期望 217", len(tables.FightStatus))
	}
}

// 锚点：1110101 ∈ client_skill 且 skill_effect="11101"
func TestFightTablesAnchorClientSkill(t *testing.T) {
	tables, err := fs2server.LoadFightTables()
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

// 锚点：die/seal/xuli ∈ fight_status，且 HasStatus 白名单判断可用
func TestFightTablesAnchorFightStatus(t *testing.T) {
	tables, err := fs2server.LoadFightTables()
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
