package fs2server

// summon_prop.go —— 灵兽配置表（info_summon_prop.lua.dec）读取。
//
// 用途：建号/Normalize 补档与成长计算。Python 基线 stub_login.py 的 406 全部
// 字段都来自这张表（resid/name/初始属性/成长值/种族/境界），Go 早期只写
// typeid，导致头像白块、面板点不开、属性全 0。

import (
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// summonGrowth 灵兽成长曲线（max_init_* 初始值 + max_zz_* 每级成长）。
type summonGrowth struct {
	HP, MP, Attack, Speed, Def, Qiang, Kang uint32
}

// summonPropCfg 客户端灵兽图鉴的一条（只取战斗/面板需要的字段）。
type summonPropCfg struct {
	Name    string
	Race    string
	Type    string // 进攻类型（攻/法/守…），与 race 一起定位同族同型造型
	Resid   uint32
	Jingjie uint32
	Rarity  uint32       // 1 常见 / 2 稀有 / 3 珍品 / 4 连城（神兽=10 属 P4）
	Init    summonGrowth // max_init_*
	Grow    summonGrowth // max_zz_*
}

// summonRarityText 把 info_summon_prop 的品级文案映射为客户端 server_rarity_index
// 的前 4 档；未知/神兽/固定不在此表，回落 1（常见）。
var summonRarityText = map[string]uint32{"常见": 1, "稀有": 2, "珍品": 3, "连城": 4}

var (
	summonPropOnce   sync.Once
	summonPropCfgMap map[uint32]summonPropCfg
	summonBlockRe    = regexp.MustCompile(`(?s)\[(\d+)\]\s*=\s*\{(.*?)\n\t\},`)
	summonNameRe     = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	summonRaceRe     = regexp.MustCompile(`race\s*=\s*TEXT\("(.*?)"\)`)
	summonTypeRe     = regexp.MustCompile(`type\s*=\s*TEXT\("(.*?)"\)`)
	summonRarityRe   = regexp.MustCompile(`rarity\s*=\s*TEXT\("(.*?)"\)`)
)

func cfgUint(body, key string) uint32 {
	m := regexp.MustCompile(key + `\s*=\s*(\d+)`).FindStringSubmatch(body)
	if m == nil {
		return 0
	}
	v, _ := strconv.ParseUint(m[1], 10, 32)
	return uint32(v)
}

func loadSummonProps() {
	summonPropCfgMap = map[uint32]summonPropCfg{}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_summon_prop.lua.dec")
	if err != nil {
		return
	}
	for _, m := range summonBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, err := strconv.ParseUint(m[1], 10, 32)
		if err != nil {
			continue
		}
		body := m[2]
		c := summonPropCfg{
			Resid:   cfgUint(body, "resid"),
			Jingjie: cfgUint(body, "jingjie"),
			Init: summonGrowth{
				HP: cfgUint(body, "max_init_hp"), MP: cfgUint(body, "max_init_mp"),
				Attack: cfgUint(body, "max_init_attack"), Speed: cfgUint(body, "max_init_speed"),
				Def: cfgUint(body, "max_init_defence"), Qiang: cfgUint(body, "max_init_qiangfa"),
				Kang: cfgUint(body, "max_init_kangfa"),
			},
			Grow: summonGrowth{
				HP: cfgUint(body, "max_zz_hp"), MP: cfgUint(body, "max_zz_mp"),
				Attack: cfgUint(body, "max_zz_attack"), Speed: cfgUint(body, "max_zz_speed"),
				Def: cfgUint(body, "max_zz_defence"), Qiang: cfgUint(body, "max_zz_qiangfa"),
				Kang: cfgUint(body, "max_zz_kangfa"),
			},
		}
		if nm := summonNameRe.FindStringSubmatch(body); nm != nil {
			c.Name = nm[1]
		}
		if rm := summonRaceRe.FindStringSubmatch(body); rm != nil {
			c.Race = rm[1]
		}
		if tm := summonTypeRe.FindStringSubmatch(body); tm != nil {
			c.Type = tm[1]
		}
		if rm := summonRarityRe.FindStringSubmatch(body); rm != nil {
			c.Rarity = summonRarityText[rm[1]]
		}
		if c.Rarity == 0 {
			c.Rarity = 1
		}
		summonPropCfgMap[uint32(id)] = c
	}
}

// SummonProp 取配置（未知 typeid 返回零值）。
func SummonProp(typeID uint32) summonPropCfg {
	summonPropOnce.Do(loadSummonProps)
	return summonPropCfgMap[typeID]
}

// SummonResid 配置 typeid 对应的客户端形象资源 id（未知返回 0）。
func SummonResid(typeID uint32) uint32 { return SummonProp(typeID).Resid }

// NextSummonShape 返回同种族同类型下一档稀有度的灵兽 typeid（重生进化用）。
// 已是最高档（连城）或配置里找不到对应造型时返回 false。
func NextSummonShape(typeID uint32) (uint32, bool) {
	summonPropOnce.Do(loadSummonProps)
	cur, ok := summonPropCfgMap[typeID]
	if !ok || cur.Rarity == 0 || cur.Rarity >= 4 {
		return 0, false
	}
	target := cur.Rarity + 1
	var found uint32
	for id, c := range summonPropCfgMap {
		if c.Race == cur.Race && c.Type == cur.Type && c.Rarity == target {
			if found == 0 || id < found {
				found = id
			}
		}
	}
	if found == 0 {
		return 0, false
	}
	return found, true
}

// SummonTypeIDsByRace 取某一种族可用的全部灵兽配置 typeid（升序）。
// race 为空或「通用」时返回全部，用于兽笼随机开宠。
func SummonTypeIDsByRace(race string) []uint32 {
	summonPropOnce.Do(loadSummonProps)
	ids := make([]uint32, 0, len(summonPropCfgMap))
	for id, c := range summonPropCfgMap {
		if race == "" || race == "通用" || c.Race == race {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
