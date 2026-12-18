package shajie

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
)

// shajie_quest.go —— 杀劫任务链数据层。
//
// 权威源：_offline/exported/data/info/mission/sj_*.lua.dec 的 const_task_table。
// 任务名 / 背景直接导出为 embed/data/shajie_quest_data.json，Go 侧不写死任务名。
// 任务先后顺序按任务 id 的 M 编号；M0012/M0013/Mb* 等重复变体导出时已去重。
// 前后置锚点取 shajie_data.json Process[].quest（主表原值），不在这里猜 boss 顺序。

// ShajieQuest 是一条任务链节点。
type ShajieQuest struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Background string `json:"background"`
}

// ShajieQuestCopy 是一个副本的完整任务链。
type ShajieQuestCopy struct {
	Name   string        `json:"name"`
	Source string        `json:"source"`
	Quests []ShajieQuest `json:"quests"`
}

// ShajieQuestDataFile 是 shajie_quest_data.json 的顶层结构。
type ShajieQuestDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Copies []*ShajieQuestCopy `json:"copies"`

	byName map[string]*ShajieQuestCopy
}

// LoadShajieQuestData 从 embed 加载任务链。
func LoadShajieQuestData() (*ShajieQuestDataFile, error) {
	return LoadShajieQuestDataFromFS(assets.EmbedAll)
}

// LoadShajieQuestDataFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadShajieQuestDataFromFS(fsys fs.FS) (*ShajieQuestDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_quest_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_quest_data.json: %w", err)
	}
	var d ShajieQuestDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_quest_data.json: %w", err)
	}
	d.byName = make(map[string]*ShajieQuestCopy, len(d.Copies))
	for _, c := range d.Copies {
		if c != nil && c.Name != "" {
			d.byName[c.Name] = c
		}
	}
	return &d, nil
}

// Quests 返回指定副本的任务链；无数据返回 nil（不臆造）。
func (d *ShajieQuestDataFile) Quests(name string) []ShajieQuest {
	if d == nil || d.byName[name] == nil {
		return nil
	}
	return d.byName[name].Quests
}

// Quest 按任务 id 查一条任务。
func (d *ShajieQuestDataFile) Quest(name, questID string) (ShajieQuest, bool) {
	for _, q := range d.Quests(name) {
		if q.ID == questID {
			return q, true
		}
	}
	return ShajieQuest{}, false
}

// Index 返回任务 id 在链中的下标；找不到返回 -1。
func (d *ShajieQuestDataFile) Index(name, questID string) int {
	for i, q := range d.Quests(name) {
		if q.ID == questID {
			return i
		}
	}
	return -1
}
