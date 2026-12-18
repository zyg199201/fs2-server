package config

// prop_rule.go —— 属性名 ↔ 属性 id 映射（embed/data/data_prop_rule.lua.dec 的 map_id2name）。
//
// 客户端与服务端共用同一套属性编号：数组按出现顺序从 1 开始编号，
// nil 占位保留（该下标没有名字）。装备配置里的 attack/hp_max 等字段名到
// iAttack/iHpMax 的映射不写在本文件，而由 equip_rules.json 的 attrFields 提供。

import (
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"strings"
	"sync"
)

var (
	propRuleOnce sync.Once
	propRuleErr  error

	propIDByName map[string]int32
	propNameByID map[int32]string

	propMapBlockRe = regexp.MustCompile(`(?s)map_id2name\s*=\s*\{(.*?)\n\}`)
	propMapItemRe  = regexp.MustCompile(`"([^"]*)"`)
)

func loadPropRule() error {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/data_prop_rule.lua.dec")
	if err != nil {
		return fmt.Errorf("prop_rule: 读取属性映射表失败: %w", err)
	}
	m := propMapBlockRe.FindStringSubmatch(string(raw))
	if m == nil {
		return fmt.Errorf("prop_rule: 未找到 map_id2name 定义")
	}
	// **逐行按位置编号**，nil 占位也占一个下标。
	//
	// 旧实现用「引号条目序号」编号，跳过了 nil —— data_prop_rule 在 iTili 之后
	// 有两个 nil，导致其后的属性整体偏 2 位：iAbility 被算成 54（客户端读作
	// iQuankang「全抗」），iYuanBao 被算成 49。客户端 `data.prop_rule.map_id2name[attr.key]`
	// 是 Lua 数组索引（含 nil 占位），所以服务端必须用**位置**编号。
	// 靠前的属性（iAttack=27 / iHpMax=25 等，均在 nil 之前）修前修后不变。
	lines := strings.Split(m[1], "\n")
	byName := make(map[string]int32, len(lines))
	byID := make(map[int32]string, len(lines))
	idx := int32(0)
	for _, ln := range lines {
		s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ln), ","))
		if s == "" {
			continue
		}
		idx++ // 每个条目占一个下标（含 nil）
		if s == "nil" {
			continue
		}
		it := propMapItemRe.FindStringSubmatch(s)
		if it == nil || it[1] == "" {
			continue
		}
		byName[it[1]] = idx
		byID[idx] = it[1]
	}
	if len(byName) == 0 {
		return fmt.Errorf("prop_rule: map_id2name 为空")
	}
	propIDByName = byName
	propNameByID = byID
	return nil
}

// LoadPropRule 解析并缓存属性映射表；失败时返回错误（main 启动期校验）。
func LoadPropRule() error {
	propRuleOnce.Do(func() { propRuleErr = loadPropRule() })
	return propRuleErr
}

// PropNameToID 返回属性名对应的属性 id；未加载或不存在时 ok=false。
func PropNameToID(name string) (int32, bool) {
	if err := LoadPropRule(); err != nil {
		return 0, false
	}
	id, ok := propIDByName[name]
	return id, ok
}

// PropIDToName 返回属性 id 对应的属性名；未知 id 返回空串。
func PropIDToName(id int32) string {
	if err := LoadPropRule(); err != nil {
		return ""
	}
	return propNameByID[id]
}
