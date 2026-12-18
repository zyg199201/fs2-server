package world

// fly_config.go —— 飞行器（坐骑）静态配置索引。
//
// 数据源：embed/info/info_fly_item.lua.dec（32 条，17 个名称的不同品质/等级）。
// 客户端飞行面板按 cType 查本地同一张表显示图标/名称/说明；服务端只维护
// 「拥有列表 + 当前选中」，786 起飞时下发配置里的 fly_tool_id 与速度。

import (
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// FlyItemConfig 一件飞行器的最小静态配置。
type FlyItemConfig struct {
	Type      string // cType，如 FX00001（785/792 的 type）
	FlyToolID int32  // fly_tool_id，如 33001（786 的 aircraftid）
	Name      string
	Speed     int32 // 飞行速度百分比，desc 里「【飞行速度】180%」解析得出
}

// flyDefaultSpeed 是 desc 解析不到速度时的兜底值（多数坐骑为 180%）。
const flyDefaultSpeed int32 = 180

var (
	flyItemOnce   sync.Once
	flyItemList   []FlyItemConfig
	flyItemByType map[string]*FlyItemConfig

	// 飞行器物品牌块：key = 两位字母 + 五位数字。
	flyItemBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5})\s*=\s*\{(.*?)\n\t\},`)
	flyItemNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	flyItemDescRe  = regexp.MustCompile(`desc\s*=\s*TEXT\("(.*?)"\)`)
	flyItemSpeedRe = regexp.MustCompile(`【飞行速度】(\d+)%`)
	flyToolIDRe    = regexp.MustCompile(`fly_tool_id\s*=\s*(\d+)`)
)

func loadFlyItemConfigs() {
	flyItemList = nil
	flyItemByType = map[string]*FlyItemConfig{}

	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_fly_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range flyItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
		cfg := FlyItemConfig{Type: m[1], Speed: flyDefaultSpeed}
		if nm := flyItemNameRe.FindStringSubmatch(m[2]); nm != nil {
			cfg.Name = nm[1]
		}
		if tm := flyToolIDRe.FindStringSubmatch(m[2]); tm != nil {
			if n, err := strconv.ParseInt(tm[1], 10, 32); err == nil {
				cfg.FlyToolID = int32(n)
			}
		}
		if dm := flyItemDescRe.FindStringSubmatch(m[2]); dm != nil {
			if sm := flyItemSpeedRe.FindStringSubmatch(dm[1]); sm != nil {
				if n, err := strconv.ParseInt(sm[1], 10, 32); err == nil && n > 0 {
					cfg.Speed = int32(n)
				}
			}
		}
		flyItemByType[cfg.Type] = &cfg
		flyItemList = append(flyItemList, cfg)
	}
}

// FlyItemConfigs 返回全部飞行器配置（按配置文件顺序的副本）。
func FlyItemConfigs() []FlyItemConfig {
	flyItemOnce.Do(loadFlyItemConfigs)
	out := make([]FlyItemConfig, len(flyItemList))
	copy(out, flyItemList)
	return out
}

// FlyItemConfigByType 按 cType 查配置；未知 type 返回 ok=false。
func FlyItemConfigByType(cType string) (*FlyItemConfig, bool) {
	flyItemOnce.Do(loadFlyItemConfigs)
	cfg, ok := flyItemByType[cType]
	return cfg, ok
}
