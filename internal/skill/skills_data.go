package skill

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"strings"
)

// skills_data.go —— D1-lite 导出产物的加载层。
//
// embed/data/skills_data.json 由 fs2_emu_dev/tools/export_skills_go.py 一次性导出：
// 444 个 7 位技能 id（111 组，每组 4~5 级），每条含 desc 里解析出的公式、
// need（耗蓝）、cd、门派、被动标记、审核过的 target 信息。
//
// Go 侧 skill_engine.go 只会求值 #f[...] 里的表达式，公式字符串由这里提供。

// SkillData 一条技能组/技能 id 的配置（角色/宠物/法宝/套装/杂项共用）。
type SkillData struct {
	Name     string                 `json:"name"`
	Desc     string                 `json:"desc"`
	Formula  *string                `json:"formula"`  // 第一个 #f[...] 的表达式
	Formula2 *string                `json:"formula2"` // 第二个（区间技/追加伤害）
	Formulas []string               `json:"formulas"` // desc 全部公式（多效果技防丢；效果引擎按序消费）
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
	Kind     string                 `json:"kind"`     // hero/pet/fabao/suit/misc
	Category string                 `json:"category"` // 主效果类别（damage/heal/buff/... 20 类体系）
	Effects  []string               `json:"effects"`  // 命中的效果类别列表（按优先序）
	Why      string                 `json:"_why"`     // 分类依据（audit/keyword + 命中词）
	// EffectDefs 结构化效果声明（M5.1 合并，仅 by_group 审核组有）：
	// fs2_emu_dev/data/skills.json 的 effects 数组，公式索引已解析为表达式字符串。
	// by_id 条目无此字段（经 ByGroup[id[:6]] 查组级声明，防两份数据漂移）。
	EffectDefs []EffectDef `json:"effect_defs"`
	// Hook 特化 death 钩子的数据声明（重生 495 / 同仇敌忾 375/385）：
	// 这些技能的"替补真实上场/复活尸体"是战斗机制（协议发包 + PlayerState
	// 改动），无法用普通 effect_defs 表达；但几率数值、递减幅度、衰减资源
	// 键与复活效果声明全部由数据提供，Go 侧不含技能 id 数值分支。
	Hook map[string]any `json:"hook"`
}

// EffectDef 一条结构化效果声明（M5 效果引擎的数据驱动入口）。
// Params 原样透传 skills.json 的参数键（state/turns/attr/value/formula/…），
// 类型化取参归 fighteffect.go 的 effectString/effectInt 等访问器。
type EffectDef struct {
	Type   string
	Params map[string]any
}

// SkillDataFile 是导出 JSON 的顶层结构（catalog/meta 为清单信息，Go 侧不解析）。
type SkillDataFile struct {
	ByID    map[string]*SkillData `json:"by_id"`
	ByGroup map[string]*SkillData `json:"by_group"`
}

// UnmarshalJSON 解析 effect_defs：JSON 对象整体是参数表，"type" 键抽出为
// Type、其余进 Params（EffectDef 类型化访问的前提）。
func (e *EffectDef) UnmarshalJSON(b []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if t, ok := raw["type"].(string); ok {
		e.Type = t
		delete(raw, "type")
	}
	e.Params = raw
	return nil
}

// GroupOf 技能 id 的组级配置（hero 技能 id 末位是等级，前 6 位是组 id；
// effect_defs/审核 target 只挂在组级）。非 hero 的短 id 回退 by_id 自身。
func (d *SkillDataFile) GroupOf(skillID string) *SkillData {
	if d == nil || d.ByGroup == nil {
		return nil
	}
	if len(skillID) >= 6 {
		if g := d.ByGroup[skillID[:6]]; g != nil {
			return g
		}
	}
	return d.ByID[skillID]
}

// EffectDefsOf 技能 id 的结构化效果声明（组级）；无声明返回 nil。
func (d *SkillDataFile) EffectDefsOf(skillID string) []EffectDef {
	g := d.GroupOf(skillID)
	if g == nil {
		return nil
	}
	return g.EffectDefs
}

// ResolveEffectFormulas 把效果声明里的公式索引（formula/*_formula，JSON 解出
// float64）就地解析成 per-level 表达式（by_id[skillID].formulas 随级变化——
// 战击 Lv1 +111 … Lv5 +3273，组级常量会污染低等级技能；M5.1 导出只保留索引）。
// on_death 嵌套与 span.hi_formula 同步递归。字符串公式（覆盖组就地解析产物）
// 原样保留。
func ResolveEffectFormulas(defs []EffectDef, formulas []string) ([]EffectDef, error) {
	out := make([]EffectDef, len(defs))
	for i, d := range defs {
		p := make(map[string]any, len(d.Params))
		for k, v := range d.Params {
			p[k] = v
		}
		if err := resolveFormulaNode(p, formulas); err != nil {
			return nil, fmt.Errorf("eff[%d] %s: %w", i, d.Type, err)
		}
		out[i] = EffectDef{Type: d.Type, Params: p}
	}
	return out, nil
}

// resolveFormulaNode 单节点递归（ResolveEffectFormulas 的实现底座）。
func resolveFormulaNode(node map[string]any, formulas []string) error {
	for k, v := range node {
		if k == "formula" || strings.HasSuffix(k, "_formula") {
			if f, ok := v.(float64); ok {
				idx := int(f)
				if idx < 0 || idx >= len(formulas) {
					return fmt.Errorf("公式索引 %d 越界（per-level 共 %d 条）", idx, len(formulas))
				}
				node[k] = formulas[idx]
			}
			continue
		}
		switch k {
		case "on_death":
			if arr, ok := v.([]any); ok {
				for _, x := range arr {
					if m, ok := x.(map[string]any); ok {
						if err := resolveFormulaNode(m, formulas); err != nil {
							return err
						}
					}
				}
			}
		case "span":
			if m, ok := v.(map[string]any); ok {
				if err := resolveFormulaNode(m, formulas); err != nil {
					return err
				}
			}
		case "bonus":
			// bonus 内的 *_formula（如伏火 explode_formula）同样支持 per-level
			// 数字索引：导出只保留索引，组级常量会污染低等级（143040 一级爆炸
			// 曾按满级 3273 算成 2148，应 251）。
			if m, ok := v.(map[string]any); ok {
				if err := resolveFormulaNode(m, formulas); err != nil {
					return err
				}
			}
		case "states":
			// random_state 候选状态数组（143010/020/030 火箭/毒箭二选一）：
			// 候选里的 formula 数字索引按 per-level 解析。
			if arr, ok := v.([]any); ok {
				for _, x := range arr {
					if m, ok := x.(map[string]any); ok {
						if err := resolveFormulaNode(m, formulas); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

// LoadSkillData 从 embed 加载技能公式表。
func LoadSkillData() (*SkillDataFile, error) {
	return LoadSkillDataFromFS(assets.EmbedAll)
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
	m := EvalExprRe.FindStringSubmatch(s.Need)
	if m == nil {
		return ""
	}
	return m[1]
}
