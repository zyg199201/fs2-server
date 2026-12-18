package fs2server

// skill_learn_cost.go —— 角色技能学习（645 rpc_server_learn_skill）的门槛与花费。
//
// 数据来源：客户端 info_skill_config（data/skill_config）的 grade / cost /
// cost_yuanbao / school 四个字段，由脚本导出成 embed/data/skill_learn_cost.json
// （只收角色技能，召唤兽技能由灵兽面板走元宝领悟，不经 645）。
//
// 为什么要服务端表：客户端 panel/skill/skill_main_panel.lua.dec:319-350 只负责
// 显示花费并弹确认框，真正的扣减必须由服务端做；只信客户端等于学技能免费。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// SkillLearnCost 是一个技能的学习门槛与花费。
type SkillLearnCost struct {
	// Req 学习所需角色等级（客户端 grade 字段，0 表示无门槛）。
	Req int `json:"req"`
	// Cost 用金钱学习时的花费（learn_flag = 0）。
	Cost uint64 `json:"cost"`
	// Yuanbao 用元宝学习时的花费（learn_flag = 1）。
	Yuanbao uint64 `json:"yb"`
	// School 门派名（如「镇国府」），空串表示不校验。
	School string `json:"school"`
}

type skillLearnCostFile struct {
	ByID map[string]SkillLearnCost `json:"by_id"`
}

var (
	skillLearnCostOnce sync.Once
	skillLearnCostMap  map[string]SkillLearnCost
	skillLearnCostErr  error
)

func loadSkillLearnCost() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/skill_learn_cost.json")
	if err != nil {
		skillLearnCostErr = fmt.Errorf("读 skill_learn_cost.json: %w", err)
		skillLearnCostMap = map[string]SkillLearnCost{}
		return
	}
	var f skillLearnCostFile
	if err := json.Unmarshal(raw, &f); err != nil {
		skillLearnCostErr = fmt.Errorf("解析 skill_learn_cost.json: %w", err)
		skillLearnCostMap = map[string]SkillLearnCost{}
		return
	}
	if f.ByID == nil {
		f.ByID = map[string]SkillLearnCost{}
	}
	skillLearnCostMap = f.ByID
}

// SkillLearnCostOf 返回技能 id（自然长度字符串）的学习门槛与花费。
// 第二个返回值为 false 表示该技能不在表里（未知/召唤兽技能），调用方应拒绝。
func SkillLearnCostOf(skillID string) (SkillLearnCost, bool) {
	skillLearnCostOnce.Do(loadSkillLearnCost)
	c, ok := skillLearnCostMap[skillID]
	return c, ok
}

// SkillLearnCostErr 返回费用表加载错误（仅排查用）。
func SkillLearnCostErr() error {
	skillLearnCostOnce.Do(loadSkillLearnCost)
	return skillLearnCostErr
}

// SkillDepartPrefix 返回技能 id 的 3 位职业系前缀（导出 skillDepartPrefix）。
func SkillDepartPrefix(sid uint32) string { return skillDepartPrefix(sid) }

// PlayerSkillPrefix 返回玩家当前装备系的 3 位技能前缀。
// 空串表示不做系校验（门派未知或 depart 缺失时的一致性处理，与
// castableSkillIDs 的退让口径相同）。
func PlayerSkillPrefix(st *PlayerState) string {
	if st == nil {
		return ""
	}
	g, ok := departGroup[st.School]
	if !ok {
		return ""
	}
	dep := st.Depart
	if dep == 0 {
		dep = departDefault
	}
	return g[dep]
}

// SchoolSkillPrefixes 返回玩家**门派**三个职业系的 3 位技能前缀集合
// （镇国府 111/112/113、玉虚宫 151/152/153 …）。门派未知时返回 nil，
// 调用方视为"不做系校验"（与 PlayerSkillPrefix 的退让口径一致）。
//
// 与 PlayerSkillPrefix 的区别：那个是"当前装备系"（决定哪些技能可放），
// 这个是"本门派能学的全部系"。学技能只能用后者卡：三系共用一份 Skills 表，
// 切装备组只是换可用系（castableSkillIDs 按当前系过滤），学习本身与
// 当前拿哪把武器无关（真机 2026-12-14 反馈：拿执言武器去学问强系技能，
// 整片提示"该技能不属于当前职业系"）。
func SchoolSkillPrefixes(st *PlayerState) map[string]bool {
	if st == nil {
		return nil
	}
	g, ok := departGroup[st.School]
	if !ok || len(g) == 0 {
		return nil
	}
	out := make(map[string]bool, len(g))
	for _, p := range g {
		if p != "" {
			out[p] = true
		}
	}
	return out
}
