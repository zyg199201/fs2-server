package summon

// shoulong_item.go —— 兽笼物品配置（info_shoulong_item.lua.dec）读取。
//
// 兽笼开宠规则（2026-12-10 用户指定）：
//   - 种族固定：魔族兽笼只开魔族灵兽（仙灵/精怪/魂族/魔族/异物）；
//   - 类型随机：攻 / 法 / 血 / 敏 不限制，由 typeid 随机命中；
//   - 造型按兽笼品质档：普通兽笼=普通造型、稀有兽笼=稀有造型、珍品兽笼=珍品造型。
//     品质档数据里就是 grow 字段（1=普通 / 2=稀有 / 3=珍品），与图鉴 rarity 的
//     常见/稀有/珍品三档一一对应；造型（resid）随 rarity 变化。
//
// 数据表结构（info_shoulong_item.lua.dec）：
//   - Race = TEXT("异物") —— 种族，直接可读；
//   - grow = 1/2/3 —— 品质档；
//   - desc = TEXT("...灵虚境界的稀有异物宝宝") —— 带境界与稀有度文案；
//   - 物品 ID 编码（描述缺失时兜底，225 条里 216 条可解析）：
//     LS + 品质档(2位) + 0 + 境界(1位) + 种族(1位) + 后缀
//     LS01055SB → grow=1(普通), jingjie=5(灵虚), race=5(异物), 后缀 SB
//     老笼子 LS0002x（新手/活动笼）无种族/境界，保持全图鉴随机兜底。
//
// 注意：info_summon_prop 的 race 取值是「仙灵/精怪/魂/魔/异物」，
// 描述文案写作「魂族/魔族」，必须规范化，否则筛选会落空。

import (
	"fs2server/internal/assets"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ShoulongCfg 一条兽笼配置。
type ShoulongCfg struct {
	CTYPE   string // 物品类型串（LS01055SB 等）
	Name    string
	Race    string // 已规范化：仙灵 / 精怪 / 魂 / 魔 / 异物；空=不限（老笼子）
	Rarity  uint32 // 品质档 1 普通 / 2 稀有 / 3 珍品；由 grow 映射；0=不限
	Jingjie uint32 // 境界 1..5：决定开出的灵兽境界（= 携带境界 = 点亮技能上限），0=老笼子未解析
	Grow    uint32 // 成长档位（1 起，与 Rarity 同源）
}

var (
	shoulongOnce    sync.Once
	shoulongCfgMap  map[string]ShoulongCfg
	shoulongBlockRe = regexp.MustCompile(`(?s)\n\t(LS\d+[A-Z]*)\s*=\s*\{(.*?)\n\t\}`)
	shoulongGrowRe  = regexp.MustCompile(`grow\s*=\s*(\d+)`)
	shoulongNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)

	// Race 字段：数据表里存在（老笼子没有）。
	shoulongRaceFieldRe = regexp.MustCompile(`Race\s*=\s*TEXT\("(.*?)"\)`)
	// 描述通道：境界 + 可选稀有度 + 种族（种族前可能带 #B）。
	shoulongDescRe = regexp.MustCompile(`#B(缘生|旋照|筑基|开光|灵虚)#n境界的(?:#B(常见|稀有|珍品|连城)#n)?(?:#B)?(仙灵|精怪|魂族|魔族|异物)`)
	// 编号通道：LS + grow2 + 0 + jingjie + race + 后缀。
	shoulongCodeRe = regexp.MustCompile(`^LS(\d{2})(\d)(\d)(\d)([A-Z]*)$`)

	shoulongJingjieText = map[string]uint32{"缘生": 1, "旋照": 2, "筑基": 3, "开光": 4, "灵虚": 5}
	shoulongRarityText  = map[string]uint32{"常见": 1, "稀有": 2, "珍品": 3, "连城": 4}
	shoulongRaceText    = map[string]string{
		"仙灵": "仙灵", "精怪": "精怪", "魂族": "魂", "魔族": "魔", "异物": "异物",
	}
	shoulongRaceName = map[string]string{"仙灵": "仙灵", "精怪": "精怪", "魂": "魂族", "魔": "魔族", "异物": "异物"}
	// 品质档文案，按用户口径：普通/稀有/珍品。
	shoulongQualityName = map[uint32]string{1: "普通", 2: "稀有", 3: "珍品"}
)

// normalizeShoulongRace 把数据表/描述里的种族文案规范成 info_summon_prop 的 race 值。
func normalizeShoulongRace(s string) string {
	if v, ok := shoulongRaceText[s]; ok {
		return v
	}
	return s
}

func loadShoulongItems() {
	shoulongCfgMap = map[string]ShoulongCfg{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_shoulong_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range shoulongBlockRe.FindAllStringSubmatch(string(raw), -1) {
		c := ShoulongCfg{CTYPE: m[1]}
		body := m[2]
		if mm := shoulongGrowRe.FindStringSubmatch(body); mm != nil {
			v, _ := strconv.ParseUint(mm[1], 10, 32)
			c.Grow = uint32(v)
		}
		if mm := shoulongNameRe.FindStringSubmatch(body); mm != nil {
			c.Name = mm[1]
		}

		// 通道 1：Race 字段（最权威）。
		if mm := shoulongRaceFieldRe.FindStringSubmatch(body); mm != nil {
			c.Race = normalizeShoulongRace(mm[1])
		}
		// 通道 2：描述文本（境界/种族/品质）。
		if mm := shoulongDescRe.FindStringSubmatch(body); mm != nil {
			if c.Jingjie == 0 {
				c.Jingjie = shoulongJingjieText[mm[1]]
			}
			if c.Race == "" {
				c.Race = normalizeShoulongRace(mm[3])
			}
			// 描述里明确写出的稀有度优先（"稀有"来自 S 后缀笼子）。
			if mm[2] != "" {
				c.Rarity = shoulongRarityText[mm[2]]
			}
		}
		// 品质兜底 1：老笼子的「普通/精良/珍稀的灵兽」文案。
		if c.Rarity == 0 {
			switch {
			case strings.Contains(body, "珍稀") || strings.Contains(body, "珍品"):
				c.Rarity = 3
			case strings.Contains(body, "精良") || strings.Contains(body, "稀有"):
				c.Rarity = 2
			case strings.Contains(body, "普通"):
				c.Rarity = 1
			}
		}
		// 通道 3：物品 ID 编码兜底（老笼子 LS0002x 是 00 前缀，不适用编号规律）。
		if c.Jingjie == 0 || c.Race == "" {
			if cd := shoulongCodeRe.FindStringSubmatch(c.CTYPE); cd != nil {
				if cd[1] == "01" || cd[1] == "02" || cd[1] == "03" {
					if cd[2] == "0" {
						jj, _ := strconv.ParseUint(cd[3], 10, 32)
						rc, _ := strconv.ParseUint(cd[4], 10, 32)
						if jj >= 1 && jj <= 5 && rc >= 1 && rc <= 5 {
							if c.Jingjie == 0 {
								c.Jingjie = uint32(jj)
							}
							if c.Race == "" {
								c.Race = []string{"", "仙灵", "精怪", "魂", "魔", "异物"}[rc]
							}
						}
					}
				}
			}
		}

		// 品质兜底 2：编号后缀含 S = 稀有；其余普通。
		// 注意：grow（1/2/3）只是成长档，不再当作品质——2026-12-10 用户确认
		// 品质以兽笼描述/S 后缀为准（无"稀有"=普通、S=稀有、珍稀/珍品=珍品）。
		if c.Rarity == 0 {
			if cd := shoulongCodeRe.FindStringSubmatch(c.CTYPE); cd != nil && strings.Contains(cd[5], "S") {
				c.Rarity = 2
			} else {
				c.Rarity = 1
			}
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

// ShoulongItemTypes 返回全部兽笼 cType（升序），供 GM 发放与测试随机抽取。
func ShoulongItemTypes() []string {
	shoulongOnce.Do(loadShoulongItems)
	out := make([]string, 0, len(shoulongCfgMap))
	for k := range shoulongCfgMap {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ContentsLabel 返回确认框里的"内含…灵兽宝宝"描述，如「稀有品质·魔族灵兽宝宝」。
// 缺维度时自动省略，避免"内含 灵兽宝宝"这种空洞文案。
func (c ShoulongCfg) ContentsLabel() string {
	var sb strings.Builder
	if n, ok := shoulongQualityName[c.Rarity]; ok {
		sb.WriteString(n)
		sb.WriteString("品质·")
	}
	if c.Race != "" {
		if n, ok := shoulongRaceName[c.Race]; ok {
			sb.WriteString(n)
		}
	}
	sb.WriteString("灵兽宝宝")
	return sb.String()
}
