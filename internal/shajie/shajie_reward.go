package shajie

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
)

// shajie_reward.go —— 杀劫副本奖励预览表的加载层。
//
// 权威源：embed/info/info_sj_reward.lua.dec 的 sj_reward_info（24 行 = 8 副本
// × 3 类奖励）。客户端 shajie_enter_panel 按 name 分组、按 type=1/2/3 展示，
// 难度通过选列实现：pt_reward=普通、kn_reward=困难、sh_reward=神话；
// _use_new_equip_sys 为假时改选 alpha_* 列。当前服务端未下发该 flag，
// 因此 ItemIDs 默认取 alpha_*（导出 JSON 同时保留两套供审计）。
//
// 权威边界：表里只有逗号分隔的**物品 ID 串**，没有数量、概率、dyn_tips、
// 关卡/boss 映射。所以这里只产出 type=物品 ID、amount=1、dyn_tips="" 的
// 652 item_list 预览；不代表服务端真的发放物品（无背包/概率权威源）。

type ShajieRewardDifficulty struct {
	Difficulty   string   `json:"difficulty"`
	ItemIDs      []string `json:"item_ids"`
	AlphaItemIDs []string `json:"alpha_item_ids"`
}

type ShajieRewardEntry struct {
	Name         string                    `json:"name"`
	Type         int32                     `json:"type"`
	Difficulties []*ShajieRewardDifficulty `json:"difficulties"`
}

type ShajieRewardDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Rewards []*ShajieRewardEntry `json:"rewards"`

	byName map[string][]*ShajieRewardEntry
}

func LoadShajieRewardData() (*ShajieRewardDataFile, error) {
	return LoadShajieRewardDataFromFS(assets.EmbedAll)
}

func LoadShajieRewardDataFromFS(fsys fs.FS) (*ShajieRewardDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_reward_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_reward_data.json: %w", err)
	}
	var d ShajieRewardDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_reward_data.json: %w", err)
	}
	d.byName = make(map[string][]*ShajieRewardEntry)
	for _, e := range d.Rewards {
		if e == nil || e.Name == "" {
			continue
		}
		d.byName[e.Name] = append(d.byName[e.Name], e)
	}
	return &d, nil
}

// ItemIDs 按副本名+难度取物品 ID（三类奖励合并，保序去重）。
// newEquip 为 true 取新装备系统的 item_ids，否则取 alpha_item_ids。
// 无该副本/难度时返回 nil，调用方不得臆造物品。
func (d *ShajieRewardDataFile) ItemIDs(name, difficulty string, newEquip bool) []string {
	if d == nil || name == "" || difficulty == "" {
		return nil
	}
	entries := d.byName[name]
	if len(entries) == 0 {
		return nil // 无该副本的权威奖励行，不臆造
	}
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, e := range entries {
		for _, diff := range e.Difficulties {
			if diff == nil || diff.Difficulty != difficulty {
				continue
			}
			ids := diff.AlphaItemIDs
			if newEquip {
				ids = diff.ItemIDs
			}
			for _, id := range ids {
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}
