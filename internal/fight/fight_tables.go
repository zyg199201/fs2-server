package fight

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// fight_tables.go —— 战斗客户端资源表的加载层。
//
// embed/data/client_skill.json 与 fight_status.json 由
// fs2_emu_dev/tools/export_fight_tables.py 一次性导出（设计 §4.6、附录 A）：
//   - client_skill：1974 条客户端技能记录（主表 759 + T8 补入法宝/灵兽/boss/
//     产物/香火 1215；skill_effect/effect_type/skill_type 等原始字段），
//     用于技能行为校验与白名单；
//   - fight_status：217 个合法战斗状态（addon_id）清单，die/xuli/seal 等，
//     fight_cmd 重构的 T3/T4 用它做状态白名单判断。

// ClientSkill 是一条客户端技能表记录，字段与源 Lua 表一一对应（均为字符串）。
type ClientSkill struct {
	SkillEffect string `json:"skill_effect"` // 效果资源号，如 "11101"
	EffectType  string `json:"effect_type"`  // 单体/群体等
	SkillType   string `json:"skill_type"`   // 目标/被动等
	Range       string `json:"range"`
	SelectType  string `json:"select_type"`
	AdvEffect   string `json:"adv_effect"`
	SkillGrade  string `json:"skill_grade"`
	Department  string `json:"department"`
	Scope       string `json:"scope"`
	School      string `json:"school"`
	SkillName   string `json:"skill_name"`
	SkillID     string `json:"skill_id"`
	MagicType   string `json:"magic_type"`
}

// FightStatus 是一个合法战斗状态（addon_id）的定义。
type FightStatus struct {
	Icon       string `json:"icon"`
	EffectList []int  `json:"effect_list"`
	Name       string `json:"name"`
	Prop       string `json:"prop"` // 增益/减益
}

// FightTables 聚合两份导出表。
type FightTables struct {
	ClientSkills map[string]*ClientSkill `json:"client_skill"` // 技能 id -> 记录
	FightStatus  map[string]*FightStatus `json:"fight_status"` // addon_id -> 定义
}

// embed 版加载结果缓存（T4.2 质量评审项：settleTurn 每回合调一次
// LoadFightTables，embed 数据静态不变，sync.Once 只读盘一次；失败也缓存
// error——embed 数据损坏属部署期问题，反复重读无意义）。
var (
	fightTablesOnce  sync.Once
	fightTablesCache *FightTables
	fightTablesErr   error
)

// LoadFightTables 从 embed 加载战斗客户端资源表（sync.Once 缓存，含失败缓存）。
func LoadFightTables() (*FightTables, error) {
	fightTablesOnce.Do(func() {
		fightTablesCache, fightTablesErr = LoadFightTablesFromFS(assets.EmbedAll)
	})
	return fightTablesCache, fightTablesErr
}

// LoadFightTablesFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadFightTablesFromFS(fsys fs.FS) (*FightTables, error) {
	tables := &FightTables{}

	raw, err := fs.ReadFile(fsys, "embed/data/client_skill.json")
	if err != nil {
		return nil, fmt.Errorf("读 client_skill.json: %w", err)
	}
	if err := json.Unmarshal(raw, &tables.ClientSkills); err != nil {
		return nil, fmt.Errorf("解析 client_skill.json: %w", err)
	}

	raw, err = fs.ReadFile(fsys, "embed/data/fight_status.json")
	if err != nil {
		return nil, fmt.Errorf("读 fight_status.json: %w", err)
	}
	if err := json.Unmarshal(raw, &tables.FightStatus); err != nil {
		return nil, fmt.Errorf("解析 fight_status.json: %w", err)
	}
	return tables, nil
}

// HasStatus 判断 addon_id 是否为合法战斗状态（T3/T4 白名单判断用）。
func (t *FightTables) HasStatus(addonID string) bool {
	if t == nil || t.FightStatus == nil {
		return false
	}
	_, ok := t.FightStatus[addonID]
	return ok
}
