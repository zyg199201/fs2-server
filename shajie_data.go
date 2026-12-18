package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
)

// shajie_data.go —— 杀劫副本主表的加载层与查询入口。
//
// 权威数据源（导出脚本见 tmp/export_shajie_data.py，一次性产物不在本包内）：
//
//	_offline/exported/data/info/server_info/*.lua.dec 的
//	table.merge(const_shajie_table, { ... }) 块，排除 *_alpha.lua.dec。
//
// 注意 fs2_server/embed/mission/sj_*.lua.dec 只有客户端 const_string_table /
// const_task_table，**不含** const_shajie_table，不能当主表来源。
// 主表里 sj_dh2 / sj_llt2 查询全仓无条目（只有客户端任务文本），
// 因此没有臆造这两条；extra 的"前世之劫"来自 fb_qszj.lua.dec，
// 它是 const_shajie_table 的真实条目，任务书点名要覆盖。
//
// 字段语义全部来自 Lua 原表：
//
//	Jingjie / Time(分钟) / BackGround / Condition{副本等级,精力限制}
//	ExitPos{scene,x,y} / InitPos{scene,x,y} / Name / Type
//	Process[] = { boss名, 任务id, 消耗精力, { 难度名=经验 } }
//
// 难度名（普通/困难/神话）只作为 JSON 的 key 存在，Go 侧不枚举、不硬编码，
// 合法性判定一律查 exp_by_difficulty 是否含该 key（见 HasDifficulty）。

// ShajieCondition 是 Condition 表的两个约束（副本等级 / 精力限制）。
type ShajieCondition struct {
	Level  int32 `json:"level"`
	Energy int32 `json:"energy"`
}

// ShajieProcess 是 Process 数组的一项（一个 boss / 一场战斗）。
type ShajieProcess struct {
	Boss            string           `json:"boss"`              // boss 名（原文 TEXT(...) 已解出）
	Quest           string           `json:"quest"`             // 任务 id，如 sj_xyfdM003
	Energy          int32            `json:"energy"`            // 消耗精力
	ExpByDifficulty map[string]int32 `json:"exp_by_difficulty"` // 难度名 → 经验值（键由数据决定）
}

// ShajieCopy 是一条副本主表配置。
type ShajieCopy struct {
	Name       string          `json:"name"`
	Jingjie    int32           `json:"jingjie"`
	Time       int32           `json:"time"` // 分钟
	Background string          `json:"background"`
	Condition  ShajieCondition `json:"condition"`
	ExitPos    []int32         `json:"exit_pos"` // [scene, x, y]
	InitPos    []int32         `json:"init_pos"` // [scene, x, y]
	Type       string          `json:"type"`
	Process    []ShajieProcess `json:"process"`
	Source     string          `json:"source"` // 导出来源文件名，便于审计 / 排除 alpha
	// Solo 单人杀劫（官方口径「梦境朝歌：单人完成」）：true 时 1 人队伍即可起票
	// 并进本，不走「至少两名队员」的投票下限。零值 = 沿用 2 人下限（其它副本不变）。
	Solo bool `json:"solo"`
}

// ShajieDataFile 是 shajie_data.json 的顶层结构。
type ShajieDataFile struct {
	Meta struct {
		Source      string   `json:"source"`
		Note        string   `json:"note"`
		Count       int      `json:"count"`
		SourceFiles []string `json:"source_files"`
	} `json:"meta"`
	Copies []*ShajieCopy `json:"copies"`

	byName map[string]*ShajieCopy // 加载时构建的索引（按权威 Name 字段）
}

// LoadShajieData 从 embed 加载杀劫副本主表。
func LoadShajieData() (*ShajieDataFile, error) {
	return LoadShajieDataFromFS(assets.EmbedAll)
}

// LoadShajieDataFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadShajieDataFromFS(fsys fs.FS) (*ShajieDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_data.json: %w", err)
	}
	var d ShajieDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_data.json: %w", err)
	}
	d.byName = make(map[string]*ShajieCopy, len(d.Copies))
	for _, c := range d.Copies {
		if c == nil || c.Name == "" {
			continue
		}
		d.byName[c.Name] = c
	}
	return &d, nil
}

// CopyByName 按副本名查配置（客户端 shajie_query_panel 用 shajie_name 反查本地表，
// 服务端这里按同一份权威 Name 字段查）。
func (d *ShajieDataFile) CopyByName(name string) *ShajieCopy {
	if d == nil {
		return nil
	}
	return d.byName[name]
}

// SoloCopy 判断该副本是否单人杀劫（官方「梦境朝歌：单人完成」）。
// 副本名未知或未标 solo 时返回 false —— 调用方据此保留「至少两名队员」的旧口径。
func (d *ShajieDataFile) SoloCopy(name string) bool {
	cp := d.CopyByName(name)
	return cp != nil && cp.Solo
}

// Names 按 JSON 原始顺序返回副本名（651 的 shajie_info 列表顺序即此顺序，
// 顺序来自导出时的文件名排序，不在 Go 侧重排、不硬编码）。
func (d *ShajieDataFile) Names() []string {
	if d == nil {
		return nil
	}
	out := make([]string, 0, len(d.Copies))
	for _, c := range d.Copies {
		if c != nil {
			out = append(out, c.Name)
		}
	}
	return out
}

// HasStep 判断 step（1-based）是否是该副本的有效关卡。
func (c *ShajieCopy) HasStep(step int32) bool {
	return c != nil && step >= 1 && step <= int32(len(c.Process))
}

// HasDifficulty 判断指定关卡是否配置了请求难度。
// 难度名不硬编码：只要 exp_by_difficulty 有这个 key 即合法，
// 未来加第四档难度只需改数据，不用改 Go。
func (c *ShajieCopy) HasDifficulty(step int32, difficulty string) bool {
	if !c.HasStep(step) || difficulty == "" {
		return false
	}
	_, ok := c.Process[step-1].ExpByDifficulty[difficulty]
	return ok
}

// Difficulties 返回该副本所有可用难度（各关 exp_by_difficulty 的 key 并集），
// 顺序按 Process 关卡顺序、同关内按 JSON 键序去重。
// 用途：995 投票弹窗的 enable_difficults——客户端 set_enable_level_setting_button
// 先 disable 全部难度按钮，只按本列表 enable，空列表会导致"无法选择难度"。
// 难度名全部来自权威数据，Go 侧不枚举、不硬编码。
func (c *ShajieCopy) Difficulties() []string {
	if c == nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 3)
	for _, p := range c.Process {
		for d := range p.ExpByDifficulty {
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}
