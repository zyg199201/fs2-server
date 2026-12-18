package summon

// summon_prop.go —— 灵兽配置表（info_summon_prop.lua.dec）读取。
//
// 用途：建号/Normalize 补档与成长计算。Python 基线 stub_login.py 的 406 全部
// 字段都来自这张表（resid/name/初始属性/成长值/种族/境界），Go 早期只写
// typeid，导致头像白块、面板点不开、属性全 0。

import (
	"fs2server/internal/assets"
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

// summonRarityText 把 info_summon_prop 的品级文案映射为客户端 server_rarity_index。
// 神兽=10（P4 特殊档）、固定=0（不参与普通/稀有/珍品筛选）。
// 关键：未知文案不能归一成"常见"，否则神兽会混进普通兽笼的造型池
// （2026-12-10 真机：普通笼开出小白素贞/夔牛）。
var summonRarityText = map[string]uint32{"常见": 1, "稀有": 2, "珍品": 3, "连城": 4, "神兽": 10, "固定": 0}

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
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_summon_prop.lua.dec")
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
			if v, ok := summonRarityText[rm[1]]; ok {
				c.Rarity = v
			} else {
				c.Rarity = 1 // 未来新增文案兜底常见，不影响已知档
			}
		} else {
			c.Rarity = 1 // 字段缺失按常见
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

// SummonNormalTypeIDs 是「随机开宠」专用池：只保留普通灵兽（rarity 1..4）。
//
// 背景（2026-12-15 玩家反馈「有的兽笼直接给神兽」）：SummonTypeIDs 把 rarity=0
// 当「不限」，于是兜底池会把神兽（rarity=10：小白素贞/夔牛/哪吒/敖丙之魂）和
// 固定档（rarity=0：剧情/图鉴占位宠）一起捞进来，缘生笼因此能开出神兽。
// 兽笼、蛋这类发宠入口必须走本函数，不能用裸的 SummonTypeIDs。
func SummonNormalTypeIDs(race string, jingjie, rarity uint32) []uint32 {
	ids := SummonTypeIDs(race, jingjie, rarity)
	kept := ids[:0]
	for _, id := range ids {
		if p := SummonProp(id); p.Rarity >= 1 && p.Rarity <= 4 {
			kept = append(kept, id)
		}
	}
	return kept
}

// SummonTypeIDs 按种族/境界/稀有度筛选可用的灵兽 typeid（升序）。
// 任一条件为 0/空表示不限制；race 为「通用」等同不限制。
//
// 兽笼开宠必须三维同时约束：同一只笼子标注「灵虚境界的稀有异物」，
// 若只按种族筛，会随机到其它境界/品质的造型（2026-12-10 用户报告的
// "开出的宠物类型和造型不对"根因）。
func SummonTypeIDs(race string, jingjie, rarity uint32) []uint32 {
	summonPropOnce.Do(loadSummonProps)
	ids := make([]uint32, 0, len(summonPropCfgMap))
	for id, c := range summonPropCfgMap {
		if race != "" && race != "通用" && c.Race != race {
			continue
		}
		if jingjie != 0 && c.Jingjie != jingjie {
			continue
		}
		if rarity != 0 && c.Rarity != rarity {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// SummonTypeIDsByRace 是旧口径（只按种族、不限境界/稀有度），保留给
// 旧调用点与测试；新代码应优先用 SummonTypeIDs。
func SummonTypeIDsByRace(race string) []uint32 {
	return SummonTypeIDs(race, 0, 0)
}
