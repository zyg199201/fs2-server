package fs2server

// shoulong_item.go —— 兽笼物品配置（info_shoulong_item.lua.dec）读取。
//
// 兽笼右键使用后随机获得一只对应种族的灵兽宝宝；种族/品质来自该表。
// 只取生成灵兽需要的字段，其余展示字段忽略。

import (
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// ShoulongCfg 一条兽笼配置。
type ShoulongCfg struct {
	CTYPE string // 物品类型串（LS00020 等）
	Name  string
	Race  string // 仙灵 / 精怪 / 通用 / 异物 ...
	Grow  uint32 // 品质档位（1 起）
}

var (
	shoulongOnce    sync.Once
	shoulongCfgMap  map[string]ShoulongCfg
	shoulongBlockRe = regexp.MustCompile(`(?s)\n\t(LS\d+)\s*=\s*\{(.*?)\n\t\},`)
	shoulongRaceRe  = regexp.MustCompile(`Race\s*=\s*TEXT\("(.*?)"\)`)
	shoulongGrowRe  = regexp.MustCompile(`grow\s*=\s*(\d+)`)
	shoulongNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
)

func loadShoulongItems() {
	shoulongCfgMap = map[string]ShoulongCfg{}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_shoulong_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range shoulongBlockRe.FindAllStringSubmatch(string(raw), -1) {
		c := ShoulongCfg{CTYPE: m[1]}
		body := m[2]
		if mm := shoulongRaceRe.FindStringSubmatch(body); mm != nil {
			c.Race = mm[1]
		}
		if mm := shoulongGrowRe.FindStringSubmatch(body); mm != nil {
			v, _ := strconv.ParseUint(mm[1], 10, 32)
			c.Grow = uint32(v)
		}
		if mm := shoulongNameRe.FindStringSubmatch(body); mm != nil {
			c.Name = mm[1]
		}
		shoulongCfgMap[c.CTYPE] = c
	}
}

// ShoulongItem 取兽笼配置（非兽笼返回 ok=false）。
func ShoulongItem(cType string) (ShoulongCfg, bool) {
	shoulongOnce.Do(loadShoulongItems)
	c, ok := shoulongCfgMap[cType]
	return c, ok
}
