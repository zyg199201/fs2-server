package neidan

// neidan_config.go —— 内丹静态配置索引。
//
// 数据源（客户端导出，均在 embed/info）：
//   - info_neidan_item.lua.dec：46 条，44 种可炼化内丹（grow 1..4）+ 2 个经验球
//     （ND05001/ND05002，grow 101/102）；提供产出权重 prob、装备境界 jingjie、
//     数量上限 iMaxAmount、名称与互斥描述。
//   - info_neidan_exp.lua.dec：每个 typeid 的 grade_1..grade_12 升级所需经验。
//   - info_neidan_tips.lua.dec：每个 typeid 的 grade_N 属性文本，如「速度:17,」。
//   - embed/data/data_prop_rule.lua.dec 的 prop_to_name：属性 key → 中文名，用于
//     把属性文本里的中文名反查回服务端 key（iSpeed 等）。
//
// TypeID 规则：配置 key 是字符串（ND01001），struct70 的 sType 也是字符串；
// 服务端内部聚合统一用「去掉 ND 前缀后的十进制值」作为 TypeID：
//   ND01001 → 1001、ND05001 → 5001。
//
// 百分比属性（tips 里的「气血最大值：17%」）解析成 iHpMaxPct，聚合阶段再按
// 灵兽基础气血折算，绝不把百分数当绝对值直接相加。

import (
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// NeidanItemCfg 一种内丹的静态配置。
type NeidanItemCfg struct {
	TypeID       uint32 // 内部聚合键（ND01001 → 1001）
	SType        string // 客户端配置 key（ND01001）
	Grow         uint32 // 品质档 1..4；101/102 为经验球
	Jingjie      uint32 // 装备所需灵兽境界
	Prob         uint32 // 产出权重
	MaxAmount    uint32 // 同 typeid 可装备数量上限（缺省 1）
	FeedExp      uint64 // 经验球被吞噬时提供的固定经验；0 表示普通内丹
	Name         string
	Desc         string
	ConflictName string // desc 里 #G…%#n 抽出的互斥内丹名
}

type neidanExpCfg struct {
	Need [13]uint32 // 下标 1..12
}

type neidanTipCfg struct {
	Attr [13]map[string]int64 // 下标 1..12
}

var (
	neidanCfgOnce sync.Once

	neidanItemByType  map[uint32]*NeidanItemCfg
	neidanItemBySType map[string]*NeidanItemCfg
	neidanTypeByName  map[string]uint32
	neidanExpByType   map[uint32]*neidanExpCfg
	neidanTipByType   map[uint32]*neidanTipCfg

	neidanTypesSorted    []uint32 // 普通内丹（召唤产出）
	neidanOrbTypesSorted []uint32 // 经验球/经验珠（炼化产出的吞噬材料）
	neidanAllTypesSorted []uint32 // 普通内丹 + 经验球（炼化产出）

	// 属性中文名 → 服务端 key（来自 data_prop_rule 的 prop_to_name）。
	neidanPropKeyByCN map[string]string

	// 内丹文案里出现、但 prop_to_name 没有的属性名别名。
	neidanAttrAlias = map[string]string{
		"破防等级":    "iWuliPofang",
		"气血最大值":   "iHpMax",
		"法力最大值":   "iMpMax",
		"抗物理暴击程度": "iKangWuliBaoji",
		"抗法术暴击程度": "iKangFashuBaoji",
	}

	// 加载期记录未识别的属性名；测试断言为空，防止静默丢属性。
	neidanUnknownAttrNames = map[string]bool{}
)

var (
	neidanBlockRe = regexp.MustCompile(`(?s)\n\t(ND\d+) = \{(.*?)\n\t\},?`)

	neidanSTypeRe = regexp.MustCompile(`^ND(\d+)$`)

	neidanNameRe    = regexp.MustCompile(`name = TEXT\("(.*?)"\)`)
	neidanDescRe    = regexp.MustCompile(`desc = TEXT\("(.*?)"\)`)
	neidanNumRe     = regexp.MustCompile(`(?m)^\t\t(\w+) = (\d+)`)
	neidanGradeRe   = regexp.MustCompile(`grade_(\d+) = (\d+)`)
	neidanGradeTRe  = regexp.MustCompile(`grade_(\d+) = TEXT\("(.*?)"\)`)
	neidanPairRe    = regexp.MustCompile(`([^,，:：]+)[:：]\s*(\d+)\s*(%?)`)
	neidanConflict  = regexp.MustCompile(`#G(.*?)#n`)
	neidanFeedExpRe = regexp.MustCompile(`获得(\d+)点经验`)

	neidanPropNameBlockRe = regexp.MustCompile(`(?s)prop_to_name\s*=\s*\{(.*?)\n\}`)
	neidanPropNameItemRe  = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*=\s*TEXT\("([^"]*)"\)`)
)

func ensureNeidanConfig() {
	neidanCfgOnce.Do(loadNeidanConfig)
}

func loadNeidanConfig() {
	neidanItemByType = map[uint32]*NeidanItemCfg{}
	neidanItemBySType = map[string]*NeidanItemCfg{}
	neidanTypeByName = map[string]uint32{}
	neidanExpByType = map[uint32]*neidanExpCfg{}
	neidanTipByType = map[uint32]*neidanTipCfg{}
	neidanTypesSorted = nil
	neidanOrbTypesSorted = nil
	neidanAllTypesSorted = nil
	neidanUnknownAttrNames = map[string]bool{}

	loadNeidanPropNames()
	loadNeidanItems()
	loadNeidanExp()
	loadNeidanTips()

	// 经验球/经验珠（desc 里带「获得N点经验」）只能由炼化产出，
	// 召唤不产；它们也不能装备，只能在拖拽时被其他内丹吞噬。
	for id, cfg := range neidanItemByType {
		if cfg.FeedExp > 0 {
			neidanOrbTypesSorted = append(neidanOrbTypesSorted, id)
			continue
		}
		neidanTypesSorted = append(neidanTypesSorted, id)
	}
	sort.Slice(neidanTypesSorted, func(i, j int) bool { return neidanTypesSorted[i] < neidanTypesSorted[j] })
	sort.Slice(neidanOrbTypesSorted, func(i, j int) bool { return neidanOrbTypesSorted[i] < neidanOrbTypesSorted[j] })
	neidanAllTypesSorted = append(append([]uint32(nil), neidanTypesSorted...), neidanOrbTypesSorted...)
	sort.Slice(neidanAllTypesSorted, func(i, j int) bool { return neidanAllTypesSorted[i] < neidanAllTypesSorted[j] })
}

// loadNeidanPropNames 解析 prop_to_name（属性 key → 中文名）并反转成中文名 → key。
func loadNeidanPropNames() {
	neidanPropKeyByCN = map[string]string{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/data_prop_rule.lua.dec")
	if err != nil {
		log.Printf("neidan: 读取 data_prop_rule 失败: %v", err)
		return
	}
	m := neidanPropNameBlockRe.FindStringSubmatch(string(raw))
	if m == nil {
		log.Printf("neidan: data_prop_rule 缺 prop_to_name")
		return
	}
	for _, it := range neidanPropNameItemRe.FindAllStringSubmatch(m[1], -1) {
		key, cn := it[1], it[2]
		if cn == "" || key == "" {
			continue
		}
		neidanPropKeyByCN[cn] = key
	}
}

func loadNeidanItems() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_neidan_item.lua.dec")
	if err != nil {
		log.Printf("neidan: 读取 info_neidan_item 失败: %v", err)
		return
	}
	for _, m := range neidanBlockRe.FindAllStringSubmatch(string(raw), -1) {
		stype := m[1]
		body := m[2]
		id, ok := NeidanTypeIDFromSType(stype)
		if !ok {
			continue
		}
		cfg := &NeidanItemCfg{TypeID: id, SType: stype, MaxAmount: 1}
		for _, f := range neidanNumRe.FindAllStringSubmatch(body, -1) {
			n, err := strconv.ParseUint(f[2], 10, 32)
			if err != nil {
				continue
			}
			switch f[1] {
			case "grow":
				cfg.Grow = uint32(n)
			case "jingjie":
				cfg.Jingjie = uint32(n)
			case "prob":
				cfg.Prob = uint32(n)
			case "iMaxAmount":
				if n > 0 {
					cfg.MaxAmount = uint32(n)
				}
			}
		}
		if nm := neidanNameRe.FindStringSubmatch(body); nm != nil {
			cfg.Name = nm[1]
		}
		if dm := neidanDescRe.FindStringSubmatch(body); dm != nil {
			cfg.Desc = dm[1]
			if cm := neidanConflict.FindStringSubmatch(cfg.Desc); cm != nil {
				cfg.ConflictName = cm[1]
			}
			// 经验球/经验珠的 desc：「可以被其他内丹吞噬让其获得1200点经验」。
			if fm := neidanFeedExpRe.FindStringSubmatch(cfg.Desc); fm != nil {
				if n, err := strconv.ParseUint(fm[1], 10, 64); err == nil {
					cfg.FeedExp = n
				}
			}
		}
		neidanItemByType[id] = cfg
		neidanItemBySType[stype] = cfg
		if cfg.Name != "" {
			neidanTypeByName[cfg.Name] = id
		}
	}
}

func loadNeidanExp() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_neidan_exp.lua.dec")
	if err != nil {
		log.Printf("neidan: 读取 info_neidan_exp 失败: %v", err)
		return
	}
	for _, m := range neidanBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, ok := NeidanTypeIDFromSType(m[1])
		if !ok {
			continue
		}
		cfg := &neidanExpCfg{}
		for _, g := range neidanGradeRe.FindAllStringSubmatch(m[2], -1) {
			lvl, err1 := strconv.Atoi(g[1])
			v, err2 := strconv.ParseUint(g[2], 10, 32)
			if err1 != nil || err2 != nil || lvl < 1 || lvl > 12 {
				continue
			}
			cfg.Need[lvl] = uint32(v)
		}
		neidanExpByType[id] = cfg
	}
}

func loadNeidanTips() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_neidan_tips.lua.dec")
	if err != nil {
		log.Printf("neidan: 读取 info_neidan_tips 失败: %v", err)
		return
	}
	for _, m := range neidanBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, ok := NeidanTypeIDFromSType(m[1])
		if !ok {
			continue
		}
		cfg := &neidanTipCfg{}
		for _, g := range neidanGradeTRe.FindAllStringSubmatch(m[2], -1) {
			lvl, err := strconv.Atoi(g[1])
			if err != nil || lvl < 1 || lvl > 12 {
				continue
			}
			cfg.Attr[lvl] = parseNeidanAttrText(g[2])
		}
		neidanTipByType[id] = cfg
	}
}

// parseNeidanAttrText 把「速度:17,物理暴击等级:10,」解析成 key→数值。
// 百分比项存成 <key>Pct。
func parseNeidanAttrText(text string) map[string]int64 {
	out := map[string]int64{}
	for _, m := range neidanPairRe.FindAllStringSubmatch(text, -1) {
		cn := strings.TrimSpace(m[1])
		v, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || cn == "" {
			continue
		}
		key, ok := neidanAttrKey(cn)
		if !ok {
			neidanUnknownAttrNames[cn] = true
			continue
		}
		if m[3] == "%" {
			key += "Pct"
		}
		out[key] += v
	}
	return out
}

func neidanAttrKey(cn string) (string, bool) {
	if k, ok := neidanAttrAlias[cn]; ok {
		return k, true
	}
	if k, ok := neidanPropKeyByCN[cn]; ok {
		return k, true
	}
	return "", false
}

// NeidanTypeIDFromSType 把 ND01001 这类配置 key 转成内部 TypeID（1001）。
func NeidanTypeIDFromSType(stype string) (uint32, bool) {
	m := neidanSTypeRe.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(stype)))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(n), true
}

// NeidanTypes 返回全部可炼化内丹 TypeID（排除 grow>=101 的经验球），升序。
func NeidanTypes() []uint32 {
	ensureNeidanConfig()
	out := make([]uint32, len(neidanTypesSorted))
	copy(out, neidanTypesSorted)
	return out
}

// NeidanItem 按 TypeID 查内丹配置。
func NeidanItem(typeID uint32) (*NeidanItemCfg, bool) {
	ensureNeidanConfig()
	cfg, ok := neidanItemByType[typeID]
	return cfg, ok
}

// NeidanTypeIDBySType 按客户端配置 key（ND01001）查 TypeID。
func NeidanTypeIDBySType(stype string) (uint32, bool) {
	ensureNeidanConfig()
	if cfg, ok := neidanItemBySType[strings.ToUpper(strings.TrimSpace(stype))]; ok {
		return cfg.TypeID, true
	}
	return 0, false
}

// NeidanTypeIDByName 按内丹名查 TypeID（互斥校验用）。
func NeidanTypeIDByName(name string) (uint32, bool) {
	ensureNeidanConfig()
	id, ok := neidanTypeByName[name]
	return id, ok
}

// NeidanExpNeed 返回某等级升到下一级所需经验；level 越界返回 0。
func NeidanExpNeed(typeID, level uint32) uint32 {
	ensureNeidanConfig()
	cfg, ok := neidanExpByType[typeID]
	if !ok || level < 1 || level > 12 {
		return 0
	}
	return cfg.Need[level]
}

// NeidanLevelAttrs 返回某 typeid 在指定等级的属性加成（副本）；越界返回空表。
func NeidanLevelAttrs(typeID, level uint32) map[string]int64 {
	ensureNeidanConfig()
	cfg, ok := neidanTipByType[typeID]
	if !ok || level < 1 || level > 12 || cfg.Attr[level] == nil {
		return map[string]int64{}
	}
	out := make(map[string]int64, len(cfg.Attr[level]))
	for k, v := range cfg.Attr[level] {
		out[k] = v
	}
	return out
}

// neidanRollFrom 按 prob 权重从给定池抽一个 TypeID；池空返回 false。
func neidanRollFrom(pool []uint32, rng *rand.Rand) (uint32, bool) {
	if len(pool) == 0 {
		return 0, false
	}
	total := 0
	for _, id := range pool {
		total += neidanWeight(id)
	}
	if total <= 0 {
		return 0, false
	}
	pick := 0
	if rng != nil {
		pick = rng.Intn(total)
	} else {
		pick = rand.Intn(total)
	}
	for _, id := range pool {
		w := neidanWeight(id)
		if pick < w {
			return id, true
		}
		pick -= w
	}
	return pool[len(pool)-1], true
}

// NeidanRollType 从普通内丹池抽取（召唤产出用，不会产经验球）。
// rng 为 nil 时用全局随机源。
func NeidanRollType(rng *rand.Rand) (uint32, bool) {
	ensureNeidanConfig()
	return neidanRollFrom(neidanTypesSorted, rng)
}

// NeidanRollTypeAll 从「普通内丹 + 经验球」池抽取（炼化产出用）。
func NeidanRollTypeAll(rng *rand.Rand) (uint32, bool) {
	ensureNeidanConfig()
	return neidanRollFrom(neidanAllTypesSorted, rng)
}

// NeidanAllTypes 返回炼化产出池（普通内丹 + 经验球），按 TypeID 升序。
func NeidanAllTypes() []uint32 {
	ensureNeidanConfig()
	out := make([]uint32, len(neidanAllTypesSorted))
	copy(out, neidanAllTypesSorted)
	return out
}

// neidanStepGrowWeight 火焰档位对品质档（grow 1..4）的权重放大系数（百分比）。
// 行下标 = 档位 1..5，列下标 = grow-1（0..3）→ 对应 grow 1/2/3/4。
// 档位越高越容易出高级内丹。数值待真机调。
var neidanStepGrowWeight = [6][4]int{
	{},
	{70, 25, 5, 0},
	{45, 35, 17, 3},
	{20, 40, 30, 10},
	{8, 27, 40, 25},
	{2, 13, 35, 50},
}

// neidanOrbChancePercent 经验球/经验珠的恒定产出概率（百分比，用户口径 2026-12-12）。
const neidanOrbChancePercent = 5

// neidanOrbTier 经验球品质对应的档位：101 内丹经验珠（紫/120 经验）各档可出、
// 102 内丹经验球（橙/1200 经验）需 4 档起。低档只出低品质经验珠，
// 与普通内丹同一「不超档位品质」规则。
func neidanOrbTier(grow uint32) int32 {
	switch grow {
	case 102:
		return 4
	case 101:
		return 1
	default:
		return 1
	}
}

// NeidanRollTypeAtStep 按火焰档位（1..5）抽取炼化产出：
// 先掷经验球恒定 5%；否则从普通内丹池按 grow 权重抽取（档位越高越容易出高 grow）。
func NeidanRollTypeAtStep(step int32, rng *rand.Rand) (uint32, bool) {
	ensureNeidanConfig()
	if step < 1 {
		step = 1
	}
	if step > 5 {
		step = 5
	}
	type weighted struct {
		id uint32
		w  int
	}
	normal := make([]weighted, 0, len(neidanAllTypesSorted))
	orbs := make([]weighted, 0, 2)
	totalNormal, totalOrbs := 0, 0
	for _, id := range neidanAllTypesSorted {
		cfg := neidanItemByType[id]
		if cfg == nil {
			continue
		}
		if cfg.FeedExp > 0 {
			// 经验球也有品质：101 经验珠（紫/120 经验）3 档起、102 经验球（橙/1200）4 档起。
			if neidanOrbTier(cfg.Grow) > step {
				continue
			}
			w := int(cfg.Prob)
			if w <= 0 {
				w = 1
			}
			orbs = append(orbs, weighted{id: id, w: w})
			totalOrbs += w
			continue
		}
		if cfg.Grow >= 1 && cfg.Grow <= 4 {
			// 用户口径 2026-12-13：低级火焰档不会产出超过档位品质的内丹——
			// 档 N 最多产出 grow=N（1 档只出绿，4 档起才可能出橙）。
			if cfg.Grow > uint32(step) {
				continue
			}
			// 列下标 = grow-1（0..3）；此前用 grow 直接当列号会整体错位，
			// 导致 grow=4 永远取到越界补 0（橙色属性内丹从不产出）。
			w := int(cfg.Prob) * neidanStepGrowWeight[step][cfg.Grow-1] / 100
			if w <= 0 {
				continue
			}
			normal = append(normal, weighted{id: id, w: w})
			totalNormal += w
		}
	}
	intn := rand.Intn
	if rng != nil {
		intn = rng.Intn
	}
	pickFrom := func(pool []weighted, total int) uint32 {
		p := intn(total)
		for _, it := range pool {
			if p < it.w {
				return it.id
			}
			p -= it.w
		}
		return pool[len(pool)-1].id
	}
	if totalOrbs > 0 && (totalNormal == 0 || intn(100) < neidanOrbChancePercent) {
		return pickFrom(orbs, totalOrbs), true
	}
	if totalNormal == 0 {
		return 0, false
	}
	return pickFrom(normal, totalNormal), true
}

func neidanWeight(id uint32) int {
	w := int(neidanItemByType[id].Prob)
	if w <= 0 {
		w = 1
	}
	return w
}

// NeidanUnknownAttrNames 返回加载期未识别的属性名集合（只读，测试用）。
func NeidanUnknownAttrNames() map[string]bool {
	ensureNeidanConfig()
	return neidanUnknownAttrNames
}
