package equip

// equip2_config.go —— 新版装备静态配置查询。
//
// 数据来源（客户端导出，embed/info）：
//   - info_newequip_config_s1..s6.lua.dec：每件装备的基础属性、部位、套装、限制、耐久；
//   - info_newequip_item.lua.dec：物品名/图标（索引见 equip_item.go）；
//   - info_equipset_config.lua.dec：套装名与收集奖励属性。
//
// 本文件只做「读表 + 查询」，不包含任何业务数值；字段名到属性名的映射
// 由 equip_rules.json 的 attrFields 提供。

import (
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// NewEquipConfig 一件新版装备的静态配置。
type NewEquipConfig struct {
	Key         string
	SetID       int32
	PlaceIndex  int32
	PlaceType   int32
	SchoolLimit int32
	LevelLimit  int32
	Durability  int32
	Name        string
	Department  string
	PlaceOn     string
	// BaseAttrs 装备字段名（attack/hp_max...）→ 配置值；只收录 attrFields 声明的字段。
	BaseAttrs map[string]int64
	PropExK1  string
	PropExK2  string
	PropExV1  float64
	PropExV2  float64
}

// EquipSetConfig 套装配置（info_equipset_config）。
type EquipSetConfig struct {
	SetID          int32
	Name           string
	Department     string
	RewardK        string
	ServerRewardK  string
	RewardV        int64
	RewardK2       string
	ServerRewardK2 string
	RewardV2       int64
}

var (
	newEquipCfgOnce  sync.Once
	newEquipCfgByKey map[string]*NewEquipConfig
	equipSetCfgByID  map[int32]*EquipSetConfig
	equipSetKeys     map[int32][]string

	newEquipBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{3}\d{4})\s*=\s*\{(.*?)\n\t\},`)
	FieldLineRe     = regexp.MustCompile(`(?m)^\s*([a-z][a-z0-9_]*)\s*=\s*(.+?)\s*,?\s*$`)
	textValueRe     = regexp.MustCompile(`TEXT\("(.*)"\)`)
	stringValueRe   = regexp.MustCompile(`^"(.*)"$`)

	equipSetBlockRe = regexp.MustCompile(`(?s)\n\t\[(\d+)\]\s*=\s*\{(.*?)\n\t\},`)
)

func loadNewEquipConfigs() {
	newEquipCfgByKey = map[string]*NewEquipConfig{}
	equipSetCfgByID = map[int32]*EquipSetConfig{}
	equipSetKeys = map[int32][]string{}

	rules := EquipRulesTable()
	if rules == nil {
		log.Printf("equip2_config: 规则表未加载，装备配置不可用")
		return
	}

	for school := 1; school <= 6; school++ {
		path := fmt.Sprintf("embed/info/info_newequip_config_s%d.lua.dec", school)
		raw, err := fs.ReadFile(assets.EmbedAll, path)
		if err != nil {
			log.Printf("equip2_config: 读取 %s 失败: %v", path, err)
			continue
		}
		for _, m := range newEquipBlockRe.FindAllStringSubmatch(string(raw), -1) {
			cfg := parseNewEquipBlock(m[1], m[2], rules)
			if cfg == nil {
				continue
			}
			if _, dup := newEquipCfgByKey[cfg.Key]; dup {
				log.Printf("equip2_config: 装备 %s 重复定义，跳过", cfg.Key)
				continue
			}
			newEquipCfgByKey[cfg.Key] = cfg
			if cfg.SetID != 0 {
				equipSetKeys[cfg.SetID] = append(equipSetKeys[cfg.SetID], cfg.Key)
			}
		}
	}
	for setID := range equipSetKeys {
		keys := equipSetKeys[setID]
		sort.Slice(keys, func(i, j int) bool {
			a, b := newEquipCfgByKey[keys[i]], newEquipCfgByKey[keys[j]]
			if a.PlaceIndex != b.PlaceIndex {
				return a.PlaceIndex < b.PlaceIndex
			}
			return a.Key < b.Key
		})
	}

	loadEquipSetConfigs()
}

func parseNewEquipBlock(key, body string, rules *EquipRules) *NewEquipConfig {
	cfg := &NewEquipConfig{Key: key, BaseAttrs: map[string]int64{}}
	for _, m := range FieldLineRe.FindAllStringSubmatch(body, -1) {
		name, raw := m[1], m[2]
		if num, err := strconv.ParseFloat(raw, 64); err == nil {
			switch name {
			case "equipset_id":
				cfg.SetID = int32(num)
			case "place_index":
				cfg.PlaceIndex = int32(num)
			case "place_type":
				cfg.PlaceType = int32(num)
			case "school_limit":
				cfg.SchoolLimit = int32(num)
			case "level_limit":
				cfg.LevelLimit = int32(num)
			case "durability":
				cfg.Durability = int32(num)
			case "prop_ex_v1":
				cfg.PropExV1 = num
			case "prop_ex_v2":
				cfg.PropExV2 = num
			default:
				if _, ok := rules.AttrFields[name]; ok {
					cfg.BaseAttrs[name] = int64(num)
				}
			}
			continue
		}
		text := LuaTextValue(raw)
		switch name {
		case "equip_name":
			cfg.Name = text
		case "department":
			cfg.Department = text
		case "place_on":
			cfg.PlaceOn = text
		case "prop_ex_k1":
			cfg.PropExK1 = text
		case "prop_ex_k2":
			cfg.PropExK2 = text
		}
	}
	return cfg
}

// LuaTextValue 解析 TEXT("...") / "..." 形式的字符串值；其他形式返回空串。
func LuaTextValue(raw string) string {
	if m := textValueRe.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	if m := stringValueRe.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return ""
}

func loadEquipSetConfigs() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_equipset_config.lua.dec")
	if err != nil {
		log.Printf("equip2_config: 读取套装配置失败: %v", err)
		return
	}
	for _, m := range equipSetBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id64, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			continue
		}
		cfg := &EquipSetConfig{SetID: int32(id64)}
		for _, f := range FieldLineRe.FindAllStringSubmatch(m[2], -1) {
			name, val := f[1], f[2]
			if num, err := strconv.ParseInt(val, 10, 64); err == nil {
				switch name {
				case "reward_v":
					cfg.RewardV = num
				case "reward_v2":
					cfg.RewardV2 = num
				}
				continue
			}
			if s, ok := quotedOrText(val); ok {
				switch name {
				case "name":
					cfg.Name = s
				case "department":
					cfg.Department = s
				case "reward_k":
					cfg.RewardK = s
				case "server_reward_k":
					cfg.ServerRewardK = s
				case "reward_k2":
					cfg.RewardK2 = s
				case "server_reward_k2":
					cfg.ServerRewardK2 = s
				}
			}
		}
		equipSetCfgByID[cfg.SetID] = cfg
	}
}

// quotedOrText 解析 TEXT("...") 或 "..."，并兼容未加引号的裸字符串。
func quotedOrText(raw string) (string, bool) {
	if m := textValueRe.FindStringSubmatch(raw); m != nil {
		return m[1], true
	}
	if m := stringValueRe.FindStringSubmatch(raw); m != nil {
		return m[1], true
	}
	if raw == "" {
		return "", false
	}
	return raw, true
}

// NewEquipKeys 返回全部新版装备 key（升序），供升阶目标查找。
func NewEquipKeys() []string {
	newEquipCfgOnce.Do(loadNewEquipConfigs)
	keys := make([]string, 0, len(newEquipCfgByKey))
	for key := range newEquipCfgByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// NewEquipConfigByKey 查询一件新版装备配置；未知 key 返回 ok=false。
func NewEquipConfigByKey(key string) (*NewEquipConfig, bool) {
	newEquipCfgOnce.Do(loadNewEquipConfigs)
	cfg, ok := newEquipCfgByKey[key]
	return cfg, ok
}

// NewEquipName 返回新版装备名：优先配置表 equip_name，回退物品表 name。
func NewEquipName(key string) string {
	if cfg, ok := NewEquipConfigByKey(key); ok && cfg.Name != "" {
		return cfg.Name
	}
	return NewEquipItemName(key)
}

// EquipSetConfigByID 查询套装配置。
func EquipSetConfigByID(setID int32) (*EquipSetConfig, bool) {
	newEquipCfgOnce.Do(loadNewEquipConfigs)
	cfg, ok := equipSetCfgByID[setID]
	return cfg, ok
}

// EquipKeysBySet 返回套装全部装备 key，按 place_index 升序。
func EquipKeysBySet(setID int32) []string {
	newEquipCfgOnce.Do(loadNewEquipConfigs)
	keys := equipSetKeys[setID]
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// EnsureNewEquipConfigs 确保新版装备与套装配置已从内嵌资源加载（测试/诊断入口）。
func EnsureNewEquipConfigs() {
	if newEquipCfgByKey == nil {
		loadNewEquipConfigs()
	}
	if equipSetCfgByID == nil {
		loadEquipSetConfigs()
	}
}

// AllNewEquipConfigs 返回 key→新版装备配置映射（只读；首次调用触发加载）。
func AllNewEquipConfigs() map[string]*NewEquipConfig {
	EnsureNewEquipConfigs()
	return newEquipCfgByKey
}

// SetEquipSetOverrideForTest 临时注入一套套装配置与件列表（仅测试用于验证收集加成口径）。
func SetEquipSetOverrideForTest(setID int32, cfg *EquipSetConfig, keys []string) {
	if equipSetCfgByID == nil {
		equipSetCfgByID = map[int32]*EquipSetConfig{}
	}
	if equipSetKeys == nil {
		equipSetKeys = map[int32][]string{}
	}
	equipSetCfgByID[setID] = cfg
	equipSetKeys[setID] = keys
}

// DeleteEquipSetOverrideForTest 移除临时注入的套装配置（与 SetEquipSetOverrideForTest 配对）。
func DeleteEquipSetOverrideForTest(setID int32) {
	delete(equipSetCfgByID, setID)
	delete(equipSetKeys, setID)
}
