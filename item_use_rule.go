package fs2server

import (
	"encoding/json"
	"fs2server/internal/assets"
	summonpkg "fs2server/internal/summon"
	"io/fs"
	"log"
	"sync"
)

// item_use_rule.go —— 右键物品规则表（embed/data/item_use_rules.json）。
//
// 客户端对背包右键没有物品级分发（use_type 只有空串/目标），效果完全由服务端决定。
// 本表把「哪个物品 → 哪个效果 → 什么参数」集中到数据里，Go 侧只做匹配与分发。
//
// 匹配顺序：
//  1. cTypes 精确匹配；
//  2. source=shoulong_item 时用 info_shoulong_item 反查（兽笼）。
//
// 加载时做参数校验，非法条目只打日志并跳过，不影响其他规则。

// ItemUseRule 一条右键物品规则。
type ItemUseRule struct {
	ID          string   // 规则 id（日志用）
	Effect      string   // shoulong / equip_box / summon_exp_gourd / summon_qinmi_gourd
	DisplayName string   // 提示文案里的物品名（可空，空则用 cType）
	Source      string   // shoulong_item 表示按兽笼表匹配
	Confirm     bool     // 是否需要 428 二次确认
	Quality     string   // equip_box：B=蓝 / P=紫
	Tier        int      // equip_box：境界 1-5
	Class       string   // equip_box：E=非套装 / T=套装
	Place       int      // equip_box：指定部位（place_index 1-12；0=不限定，随机抽）
	Exp         int      // xinfa_book：每次使用获得的熟练度（100 普通 / 200 高级）
	Lineup      int32    // lineup_skill：目标阵法 id（1001..1006；0 时按 cType 反查）
	CTypes      []string // 显式匹配的物品类型
}

type itemUseRulesFile struct {
	Version int               `json:"version"`
	Rules   []itemUseRuleJSON `json:"rules"`
}

type itemUseRuleJSON struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Match       struct {
		CTypes []string `json:"cTypes"`
		Source string   `json:"source"`
	} `json:"match"`
	Effect  string `json:"effect"`
	Confirm bool   `json:"confirm"`
	Params  struct {
		Quality string `json:"quality"`
		Tier    int    `json:"tier"`
		Class   string `json:"class"`
		Place   int    `json:"place"`
		Exp     int    `json:"exp"`
		Lineup  int32  `json:"lineup"`
	} `json:"params"`
}

var (
	itemUseRuleOnce     sync.Once
	itemUseRuleByCType  map[string]ItemUseRule
	itemUseShoulongRule *ItemUseRule
)

func loadItemUseRules() {
	itemUseRuleByCType = map[string]ItemUseRule{}
	itemUseShoulongRule = nil

	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/item_use_rules.json")
	if err != nil {
		log.Printf("item_use_rule: 读取规则表失败: %v", err)
		return
	}
	var f itemUseRulesFile
	if err := json.Unmarshal(raw, &f); err != nil {
		log.Printf("item_use_rule: 解析规则表失败: %v", err)
		return
	}

	for _, jr := range f.Rules {
		r := ItemUseRule{
			ID:          jr.ID,
			Effect:      jr.Effect,
			DisplayName: jr.DisplayName,
			Source:      jr.Match.Source,
			Confirm:     jr.Confirm,
			Quality:     jr.Params.Quality,
			Tier:        jr.Params.Tier,
			Class:       jr.Params.Class,
			Place:       jr.Params.Place,
			Exp:         jr.Params.Exp,
			Lineup:      jr.Params.Lineup,
			CTypes:      jr.Match.CTypes,
		}
		switch r.Effect {
		case "shoulong":
		case "equip_box":
			if !validEquipBoxParams(r) {
				log.Printf("item_use_rule: 规则 %s 的 equip_box 参数非法（quality=%s tier=%d class=%s），跳过",
					r.ID, r.Quality, r.Tier, r.Class)
				continue
			}
		case "xinfa_book":
			// 心法秘录：exp 必须为正，否则升级无意义。
			if r.Exp <= 0 {
				log.Printf("item_use_rule: 规则 %s 的 xinfa_book exp=%d 非法，跳过", r.ID, r.Exp)
				continue
			}
		case "lineup_skill":
			// 阵图：params.lineup 指明加哪个阵的熟练；缺省时按 cType 反查
			// （ZH00087..ZH00092 与 1001..1006 一一对应）。
			id := NormalizeLineupID(r.Lineup)
			if id <= 0 {
				for _, ct := range r.CTypes {
					if lid, ok := LineupIDForItem(ct); ok {
						id = lid
						break
					}
				}
			}
			if _, ok := LineupCfgOf(id); !ok {
				log.Printf("item_use_rule: 规则 %s 的 lineup_skill 阵 id=%d 非法，跳过", r.ID, id)
				continue
			}
			r.Lineup = id
			if r.Exp <= 0 {
				r.Exp = int(LineupSkillItemGain)
			}
		case "summon_exp_gourd", "summon_qinmi_gourd":
			// 灵葫效果无需参数；误带参数说明配置串行，跳过以免行为不明。
			if r.Quality != "" || r.Tier != 0 || r.Class != "" {
				log.Printf("item_use_rule: 规则 %s 的 %s 不允许带参数，跳过", r.ID, r.Effect)
				continue
			}
		default:
			log.Printf("item_use_rule: 规则 %s 的 effect=%q 未知，跳过", r.ID, r.Effect)
			continue
		}

		if r.Source == "shoulong_item" {
			rule := r
			itemUseShoulongRule = &rule
		}
		for _, ct := range r.CTypes {
			if ct == "" {
				continue
			}
			if _, dup := itemUseRuleByCType[ct]; dup {
				log.Printf("item_use_rule: cType=%s 重复配置，规则 %s 跳过", ct, r.ID)
				continue
			}
			itemUseRuleByCType[ct] = r
		}
	}
}

func validEquipBoxParams(r ItemUseRule) bool {
	if r.Quality != "B" && r.Quality != "P" {
		return false
	}
	if r.Tier < 1 || r.Tier > 5 {
		return false
	}
	if r.Class != "E" && r.Class != "T" {
		return false
	}
	// place=0 表示不限部位（随机抽）；指定部位时必须是 1..12（place_index 口径）。
	return r.Place >= 0 && r.Place <= 12
}

// RuleForItem 返回物品类型对应的右键规则；未命中返回 ok=false。
func RuleForItem(cType string) (ItemUseRule, bool) {
	itemUseRuleOnce.Do(loadItemUseRules)
	if cType == "" {
		return ItemUseRule{}, false
	}
	if r, ok := itemUseRuleByCType[cType]; ok {
		return r, true
	}
	if itemUseShoulongRule != nil {
		if _, ok := summonpkg.ShoulongItem(cType); ok {
			return *itemUseShoulongRule, true
		}
	}
	return ItemUseRule{}, false
}
