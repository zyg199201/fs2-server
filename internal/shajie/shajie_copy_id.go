package shajie

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
)

// shajie_copy_id.go —— 客户端关卡表 info_shajiecopy.lua.dec 的导出数据。
//
// 这张表给出**真实 copy_id**（如冰冻岐山=108）和 boss_name/copy_name 映射，
// 比 shajie_data.json 的数组序号更贴近原服协议。copy_fight_path 指向的
// copy/all_copys/**/*_data.c 本地未导出，怪物阵容文件缺失，所以本表**不能**
// 推导怪物类型/数量，只用于把权威 copy_id 填进 VoteSession/FightOpts。
type ShajieCopyIDEntry struct {
	Key       int32  `json:"key"`
	CopyID    int32  `json:"copy_id"`
	CopyName  string `json:"copy_name"`
	BossName  string `json:"boss_name"`
	FightPath string `json:"fight_path"`
	Difficult string `json:"difficult"`
	Step      int32  `json:"step"` // 0=boss 名与主表不完全一致，未能匹配关卡
}

type ShajieCopyIDDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Entries []*ShajieCopyIDEntry `json:"entries"`

	byName map[string]int32
}

func LoadShajieCopyIDData() (*ShajieCopyIDDataFile, error) {
	return LoadShajieCopyIDDataFromFS(assets.EmbedAll)
}

func LoadShajieCopyIDDataFromFS(fsys fs.FS) (*ShajieCopyIDDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_copy_id_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_copy_id_data.json: %w", err)
	}
	var d ShajieCopyIDDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_copy_id_data.json: %v", err)
	}
	d.byName = make(map[string]int32)
	for _, e := range d.Entries {
		if e == nil || e.CopyName == "" || e.CopyID <= 0 {
			continue
		}
		// 同一副本各关 copy_id 一致（原表事实），首次命中即可。
		if _, ok := d.byName[e.CopyName]; !ok {
			d.byName[e.CopyName] = e.CopyID
		}
	}
	return &d, nil
}

// CopyID 按副本权威名查真实 copy_id；未覆盖的副本（如前世之劫）返回 false，
// 调用方回退到主表序号，不臆造原服 id。
func (d *ShajieCopyIDDataFile) CopyID(name string) (int32, bool) {
	if d == nil || name == "" {
		return 0, false
	}
	id, ok := d.byName[name]
	return id, ok
}
