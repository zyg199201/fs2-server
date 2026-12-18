package fabao

// fabao_config.go —— 法宝静态配置索引。
//
// 数据源：embed/info/info_fabao_config.lua.dec，数字键 [101]–[110] 共 10 件。
// 这里只取发放与回包需要的字段（名称/主属性/类型）；法宝基础属性由客户端
// 读本地同一张表展示，服务端 1099 只下发额外的 Props（祭炼等产出）。

import (
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// FabaoConfigEntry 一件法宝的最小静态配置。
type FabaoConfigEntry struct {
	TypeID   uint32 // 配置数字键，如 101
	Name     string
	MainProp string // main_prop，如「攻击」
	Type     string // type，如「攻击」
}

var (
	fabaoCfgOnce sync.Once
	fabaoCfgList []FabaoConfigEntry
	fabaoCfgByID map[uint32]*FabaoConfigEntry

	// 法宝块：key = 数字键 [101]；嵌套 valid_prop 以两个 tab 缩进收尾，
	// 不会误命中外层一个 tab 的 `\n\t},`。
	fabaoCfgBlockRe = regexp.MustCompile(`(?s)\n\t\[(\d+)\]\s*=\s*\{(.*?)\n\t\},?`)
	fabaoCfgNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	fabaoCfgMainRe  = regexp.MustCompile(`main_prop\s*=\s*TEXT\("(.*?)"\)`)
	fabaoCfgTypeRe  = regexp.MustCompile(`\n\t\ttype\s*=\s*TEXT\("(.*?)"\)`)
)

func loadFabaoConfigs() {
	fabaoCfgList = nil
	fabaoCfgByID = map[uint32]*FabaoConfigEntry{}

	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_fabao_config.lua.dec")
	if err != nil {
		return
	}
	for _, m := range fabaoCfgBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, err := strconv.ParseUint(m[1], 10, 32)
		if err != nil {
			continue
		}
		cfg := FabaoConfigEntry{TypeID: uint32(id)}
		if nm := fabaoCfgNameRe.FindStringSubmatch(m[2]); nm != nil {
			cfg.Name = nm[1]
		}
		if mm := fabaoCfgMainRe.FindStringSubmatch(m[2]); mm != nil {
			cfg.MainProp = mm[1]
		}
		if tm := fabaoCfgTypeRe.FindStringSubmatch(m[2]); tm != nil {
			cfg.Type = tm[1]
		}
		fabaoCfgByID[cfg.TypeID] = &cfg
		fabaoCfgList = append(fabaoCfgList, cfg)
	}
}

// FabaoConfigs 返回全部法宝配置（按配置文件顺序的副本）。
func FabaoConfigs() []FabaoConfigEntry {
	fabaoCfgOnce.Do(loadFabaoConfigs)
	out := make([]FabaoConfigEntry, len(fabaoCfgList))
	copy(out, fabaoCfgList)
	return out
}

// FabaoConfigByTypeID 按配置 id 查法宝；未知 id 返回 ok=false。
func FabaoConfigByTypeID(typeID uint32) (*FabaoConfigEntry, bool) {
	fabaoCfgOnce.Do(loadFabaoConfigs)
	cfg, ok := fabaoCfgByID[typeID]
	return cfg, ok
}
