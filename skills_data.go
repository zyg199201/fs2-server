package fs2server

import (
	"encoding/json"
	"fmt"
	"io/fs"
)

// skills_data.go —— D1-lite 导出产物的加载层。
//
// embed/data/skills_data.json 由 fs2_emu_dev/tools/export_skills_go.py 一次性导出：
// 444 个 7 位技能 id（111 组，每组 4~5 级），每条含 desc 里解析出的公式、
// need（耗蓝）、cd、门派、被动标记、审核过的 target 信息。
//
// Go 侧 skill_engine.go 只会求值 #f[...] 里的表达式，公式字符串由这里提供。

// SkillData 是一条技能 id 的配置（角色/宠物/法宝/套装/杂项共用）。
type SkillData struct {
	Name     string                 `json:"name"`
	Desc     string                 `json:"desc"`
	Formula  *string                `json:"formula"`  // 第一个 #f[...] 的表达式
	Formula2 *string                `json:"formula2"` // 第二个（区间技/追加伤害）
	Formulas []string               `json:"formulas"` // desc 全部公式（多效果技防丢；M4 效果库按序消费）
	Need     string                 `json:"need"`     // 如 "mp:#f[#k(iGrade)*5*2.3]"
	CD       int                    `json:"cd"`
	Grade    int                    `json:"grade"`
	Req      int                    `json:"req"`
	School   string                 `json:"school"`
	Scope    string                 `json:"scope"`
	Passive  bool                   `json:"passive"`
	AOE      int                    `json:"aoe"`
	Legacy   bool                   `json:"legacy"`
	Target   map[string]interface{} `json:"target"`
	Kind     string                 `json:"kind"`            // hero/pet/fabao/suit/misc
	Category string                 `json:"category"`        // 主效果类别（damage/heal/buff/... 20 类体系）
	Effects  []string               `json:"effects"`         // 命中的效果类别列表（按优先序）
	Why      string                 `json:"_why"`            // 分类依据（audit/keyword + 命中词）
}

// SkillDataFile 是导出 JSON 的顶层结构（catalog/meta 为清单信息，Go 侧不解析）。
type SkillDataFile struct {
	ByID    map[string]*SkillData `json:"by_id"`
	ByGroup map[string]*SkillData `json:"by_group"`
}

// LoadSkillData 从 embed 加载技能公式表。
func LoadSkillData() (*SkillDataFile, error) {
	return LoadSkillDataFromFS(embedAll)
}

// LoadSkillDataFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadSkillDataFromFS(fsys fs.FS) (*SkillDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/skills_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 skills_data.json: %w", err)
	}
	var data SkillDataFile
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("解析 skills_data.json: %w", err)
	}
	return &data, nil
}

// DamageFormula 返回该技能 id 的伤害表达式（没有则空串）。
func (d *SkillDataFile) DamageFormula(skillID string) string {
	if d == nil || d.ByID == nil {
		return ""
	}
	if s := d.ByID[skillID]; s != nil && s.Formula != nil {
		return *s.Formula
	}
	return ""
}

// CostExpr 返回耗蓝表达式（need 字段里 #f[...] 的内容，没有则空串）。
// 调用方再把它和 scope（含 iGrade=iid 末两位）一起交给 EvalExpr 求值。
func (d *SkillDataFile) CostExpr(skillID string) string {
	if d == nil || d.ByID == nil {
		return ""
	}
	s := d.ByID[skillID]
	if s == nil {
		return ""
	}
	m := evalExprRe.FindStringSubmatch(s.Need)
	if m == nil {
		return ""
	}
	return m[1]
}
