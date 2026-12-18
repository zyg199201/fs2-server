package fs2server

// equip_legacy_validate.go —— 旧装备名称一致性【离线只读校验 + 指定 key 定向改名】工具。
//
// 用途（对应 spec-box-name-wear.md / design 2.2）：
//   - AuditSpecifiedKeys：只读比对 info_equip_config.equip_name（权威）、
//     info_equip_item.name、info_strengthen_prior_s*.equip_name 三处名称，产出冲突清单；
//   - RenameSpecifiedKeys：仅对“指定 key”把 item.name / prior.equip_name 改为 config.equip_name
//     （info_equip_config 为权威源，不改）。
//
// 只读信息表、不读写玩家存档；Audit 读取服务端 embed 数据（= 运行期实际使用的那份），
// Rename 作用于磁盘 embed/info 源文件（离线工具，不进运行期业务流程）。

import (
	"fmt"
	"fs2server/internal/assets"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// Conflict 单条名称一致性校验结果。Kind：
//   - conflict(cfg)   config 名与 item 名不一致
//   - conflict(prior) config==item 但 prior 名不一致
//   - missing_config  主表无 equip_name（不设目标、不改名）
//   - data_error      名称解析为空/异常
type Conflict struct {
	Key        string
	ConfigName string
	ItemName   string
	PriorName  string
	Target     string
	Kind       string
}

var (
	legacyKeyBlockRe  = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5})\s*=\s*\{(.*?)\n\t\},`)
	legacyItemNameRe  = regexp.MustCompile(`\bname\s*=\s*TEXT\("([^"]*)"\)`)
	legacyEquipNameRe = regexp.MustCompile(`\bequip_name\s*=\s*TEXT\("([^"]*)"\)`)
)

// parseLegacyNameMap 从 .dec 原文解析 key→名称（fieldRe 决定取 name 还是 equip_name）。
func parseLegacyNameMap(raw []byte, fieldRe *regexp.Regexp) map[string]string {
	m := map[string]string{}
	for _, b := range legacyKeyBlockRe.FindAllSubmatch(raw, -1) {
		if nm := fieldRe.FindSubmatch(b[2]); nm != nil {
			m[string(b[1])] = string(nm[1])
		}
	}
	return m
}

// legacyItemNameMap 读取 embed 的 info_equip_item 名称索引。
func legacyItemNameMap() map[string]string {
	raw, err := assets.EmbedAll.ReadFile("embed/info/info_equip_item.lua.dec")
	if err != nil {
		return map[string]string{}
	}
	return parseLegacyNameMap(raw, legacyItemNameRe)
}

// legacyPriorNameMap 读取 embed 的 info_strengthen_prior_s1..s7 名称索引。
func legacyPriorNameMap() map[string]string {
	out := map[string]string{}
	for s := 1; s <= 7; s++ {
		raw, err := assets.EmbedAll.ReadFile(fmt.Sprintf("embed/info/info_strengthen_prior_s%d.lua.dec", s))
		if err != nil {
			continue
		}
		for k, v := range parseLegacyNameMap(raw, legacyEquipNameRe) {
			out[k] = v
		}
	}
	return out
}

// legacySchoolOfKey 旧装备 key 的门派位（第 3 个字符，1..7）；非法返回 0。
func legacySchoolOfKey(key string) int {
	if len(key) < 3 {
		return 0
	}
	c := key[2]
	if c < '1' || c > '7' {
		return 0
	}
	return int(c - '0')
}

// AuditSpecifiedKeys 只读审计：all=false 仅比对 keys；all=true 枚举全量（仅报告，不治理）。
// 结果按 key 升序稳定排序；仅返回“有问题/缺失”的项（完全一致的不返回）。
func AuditSpecifiedKeys(keys []string, all bool) []Conflict {
	LegacyEquipConfigByKey("") // 确保配置表已加载
	item := legacyItemNameMap()
	prior := legacyPriorNameMap()

	var targetKeys []string
	if all {
		set := map[string]bool{}
		for k := range legacyEquipByKey {
			set[k] = true
		}
		for k := range item {
			set[k] = true
		}
		for k := range prior {
			set[k] = true
		}
		for k := range set {
			targetKeys = append(targetKeys, k)
		}
	} else {
		targetKeys = append([]string{}, keys...)
	}
	sort.Strings(targetKeys)

	var out []Conflict
	for _, key := range targetKeys {
		cfg, ok := LegacyEquipConfigByKey(key)
		cfgName := ""
		if ok {
			cfgName = cfg.Name
		}
		itName := item[key]
		prName := prior[key]
		c := Conflict{Key: key, ConfigName: cfgName, ItemName: itName, PriorName: prName, Target: cfgName}
		switch {
		case cfgName == "":
			c.Kind = "missing_config"
		case itName == "":
			c.Kind = "data_error"
		case cfgName != itName:
			c.Kind = "conflict(cfg)"
		case prName != "" && prName != cfgName:
			c.Kind = "conflict(prior)"
		default:
			continue // 一致，忽略
		}
		out = append(out, c)
	}
	return out
}

// renameLegacyFieldInFile 定位 key 块并把指定字段值改为 target，返回(旧值,是否命中)。
// 只改该 key 的这一处字段，保留文件其余文本结构。
func renameLegacyFieldInFile(path, key string, fieldRe *regexp.Regexp, target string) (string, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	t := string(raw)
	for _, idx := range legacyKeyBlockRe.FindAllStringSubmatchIndex(t, -1) {
		if t[idx[2]:idx[3]] != key {
			continue
		}
		bodyStart, bodyEnd := idx[4], idx[5]
		body := t[bodyStart:bodyEnd]
		fm := fieldRe.FindStringSubmatchIndex(body)
		if fm == nil {
			return "", false, nil
		}
		old := body[fm[2]:fm[3]]
		nb := body[:fm[2]] + target + body[fm[3]:]
		t = t[:bodyStart] + nb + t[bodyEnd:]
		if err := os.WriteFile(path, []byte(t), 0644); err != nil {
			return old, false, err
		}
		return old, true, nil
	}
	return "", false, nil
}

// renameSpecifiedKeysInDir 在指定 info 目录对“指定 key”做定向改名（config 名取自 embed）。
func renameSpecifiedKeysInDir(dir string, keys []string) []Conflict {
	var out []Conflict
	itemPath := filepath.Join(dir, "info_equip_item.lua.dec")
	for _, key := range keys {
		cfg, ok := LegacyEquipConfigByKey(key)
		if !ok || cfg.Name == "" {
			out = append(out, Conflict{Key: key, Kind: "missing_config"})
			continue
		}
		target := cfg.Name
		c := Conflict{Key: key, Target: target, Kind: "renamed"}
		if old, hit, err := renameLegacyFieldInFile(itemPath, key, legacyItemNameRe, target); err == nil && hit {
			c.ItemName = old + "->" + target
		}
		priorPath := filepath.Join(dir, fmt.Sprintf("info_strengthen_prior_s%d.lua.dec", legacySchoolOfKey(key)))
		if old, hit, err := renameLegacyFieldInFile(priorPath, key, legacyEquipNameRe, target); err == nil && hit {
			c.PriorName = old + "->" + target
		}
		out = append(out, c)
	}
	return out
}

// RenameSpecifiedKeys 对服务端 embed/info 源文件执行定向改名（离线工具入口）。
func RenameSpecifiedKeys(keys []string) []Conflict {
	return renameSpecifiedKeysInDir("embed/info", keys)
}
