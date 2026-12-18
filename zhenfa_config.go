package fs2server

// zhenfa_config.go —— 组队阵法（module/fight/lineup）静态配置索引。
//
// 数据源（客户端同名表，服务端 embed 内已带 .dec）：
//   - embed/info/info_zhenfa.lua.dec：阵 id(1001..1006) → 名字/图标/说明；
//   - embed/info/info_zhenyan.lua.dec：阵眼 id = 阵 id*100 + 阵眼号(1..15)
//     → seat（人1..5 / 宠1..5 / 空）+ desc1..5（每档属性名与数值区间）。
//
// 站位口径：阵眼号就是战斗 62 的站位数 order（客户端 5 列 × N 排：
// delta_x=(order-1)%5、delta_y=(order-1)/5），阵营 force=1 内唯一。
// 一个阵 15 个阵眼，其中 5 个人位（人k = 队伍 pos k-1 的英雄）、
// 5 个灵兽位（宠k = pos k-1 的出战灵兽），其余 5 个为空位。
//
// 数值口径：descN 是该阵第 N 档（等级 N，1..5）的属性区间 low-high，档位间首尾
// 相接（如攻击 0-50 / 50-150 / 150-400 / 400-900 / 900-1650）。战斗加成按队长
// 该阵等级取该档上限（见 LineupEye.ValueAtLevel），等级由熟练成长（见 lineup_state.go）。

import (
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// LineupMaxOrder 单阵阵眼总数（客户端 uitemplate2/zhengfa 的 wnd_1..15）。
const LineupMaxOrder = int32(15)

// LineupMaxLevel 阵法等级上限（desc1..desc5 五档）。
const LineupMaxLevel = int32(5)

// lineupAttrKeys 客户端属性名 → 服务端战斗属性键。
//
// 键名以客户端 data_prop_rule 为准（entergame/fightcrit 注释）：物理暴击等级是
// iWuliBaojiji（双 ji），旧键 iWuliBaoji 只作兼容读取，这里写权威键。
var lineupAttrKeys = map[string]string{
	"攻击":     "iAttack",
	"防御":     "iDefence",
	"速度":     "iSpeed",
	"强火":     "iQianghuo",
	"强水":     "iQiangshui",
	"强地":     "iQiangdi",
	"强风":     "iQiangfeng",
	"抗火":     "iKanghuo",
	"抗水":     "iKangshui",
	"抗地":     "iKangdi",
	"抗风":     "iKangfeng",
	"物理暴击等级": "iWuliBaojiji",
	"法术暴击等级": "iFashuBaoji",
	"物理破防等级": "iWuliPofang",
	"法术穿透等级": "iFashuChuantou",
	"物理免疫等级": "iWuliMianyi",
	"法术抗性等级": "iFashuKangxing",
}

// LineupCfg 一个阵法的展示配置（339/1070/阵法面板用）。
type LineupCfg struct {
	ID   int32
	Name string
	Icon int32
	Desc string
}

// LineupEye 一个阵眼：座位 + 属性 + 五档数值区间。
// SeatSuffix 是座位原文（人1..人5 / 宠1..宠5），空位为空串。
type LineupEye struct {
	Order      int32
	SeatSuffix string
	Attr       string   // 服务端属性键；空位为空串
	Low        [5]int64 // 第 N 档下限（下标 N-1）
	High       [5]int64 // 第 N 档上限（下标 N-1）
}

// IsPerson / IsPet 判断阵眼坐的是人还是灵兽；ParseSeat 给出座位序号（1..5）。
func (e LineupEye) IsPerson() bool { return strings.HasPrefix(e.SeatSuffix, "人") }
func (e LineupEye) IsPet() bool    { return strings.HasPrefix(e.SeatSuffix, "宠") }

// SeatIndex 座位序号 1..5；空位/未知返回 0。
// 座位串是「人1」这类全角字+数字，必须按 rune 取数字（按 byte 取会切在
// UTF-8 中间字节上，ParseInt 恒失败，五个座位全变成 0）。
func (e LineupEye) SeatIndex() int32 {
	r := []rune(e.SeatSuffix)
	if len(r) < 2 {
		return 0
	}
	n, err := strconv.ParseInt(string(r[1:]), 10, 32)
	if err != nil || n < 1 || n > 5 {
		return 0
	}
	return int32(n)
}

// ValueAtLevel 返回该阵眼在等级 level（1..5）时的加成值。
// 取该档上限（档满数值）：1 级攻击 +50、5 级 +1650；空位返回 0。
func (e LineupEye) ValueAtLevel(level int32) int64 {
	if e.Attr == "" {
		return 0
	}
	if level < 1 {
		level = 1
	}
	if level > LineupMaxLevel {
		level = LineupMaxLevel
	}
	return e.High[level-1]
}

var (
	zhenfaCfgOnce   sync.Once
	lineupCfgByID   map[int32]LineupCfg
	lineupEyesByID  map[int32]map[int32]LineupEye // 阵 id → 阵眼号 → 阵眼
	lineupIDsSorted []int32

	lineupItemBlockRe = regexp.MustCompile(`(?s)\[(\d+)\]\s*=\s*\{(.*?)\n\t\},?`)
	lineupNameRe      = regexp.MustCompile(`name\s*=\s*TEXT\("([^"]*)"\)`)
	lineupIconRe      = regexp.MustCompile(`icon\s*=\s*(\d+)`)
	lineupDescRe      = regexp.MustCompile(`desc\s*=\s*TEXT\("([^"]*)"\)`)
	lineupSeatRe      = regexp.MustCompile(`seat\s*=\s*TEXT\("([^"]*)"\)`)
	lineupDescNRe     = regexp.MustCompile(`desc(\d)\s*=\s*TEXT\("([^"]*)"\)`)
	lineupAttrValRe   = regexp.MustCompile(`#G([^#]+)#R(\d+)-(\d+)`)
)

func loadLineupConfigs() {
	lineupCfgByID = map[int32]LineupCfg{}
	lineupEyesByID = map[int32]map[int32]LineupEye{}
	lineupIDsSorted = nil

	loadLineupNames()
	loadLineupEyes()

	for id, eyes := range lineupEyesByID {
		if err := validateLineupEyes(id, eyes); err != nil {
			log.Printf("lineup: 阵法 %d 配置异常: %v", id, err)
		}
	}
	for id := range lineupCfgByID {
		lineupIDsSorted = append(lineupIDsSorted, id)
	}
	sort.Slice(lineupIDsSorted, func(i, j int) bool { return lineupIDsSorted[i] < lineupIDsSorted[j] })
}

func loadLineupNames() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_zhenfa.lua.dec")
	if err != nil {
		log.Printf("lineup: 读取 info_zhenfa 失败: %v", err)
		return
	}
	for _, m := range lineupItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id64, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil || id64 < 1000 || id64 > 9999 {
			continue
		}
		cfg := LineupCfg{ID: int32(id64)}
		if n := lineupNameRe.FindStringSubmatch(m[2]); n != nil {
			cfg.Name = n[1]
		}
		if i := lineupIconRe.FindStringSubmatch(m[2]); i != nil {
			if v, err := strconv.ParseInt(i[1], 10, 32); err == nil {
				cfg.Icon = int32(v)
			}
		}
		if d := lineupDescRe.FindStringSubmatch(m[2]); d != nil {
			cfg.Desc = d[1]
		}
		if cfg.Name == "" {
			continue
		}
		lineupCfgByID[cfg.ID] = cfg
	}
}

func loadLineupEyes() {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_zhenyan.lua.dec")
	if err != nil {
		log.Printf("lineup: 读取 info_zhenyan 失败: %v", err)
		return
	}
	for _, m := range lineupItemBlockRe.FindAllStringSubmatch(string(raw), -1) {
		key, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil || key < 100000 {
			continue // 只认 6 位阵眼 id
		}
		lineupID := int32(key) / 100
		order := int32(key) % 100
		if order < 1 || order > LineupMaxOrder {
			continue
		}
		eye := LineupEye{Order: order}
		if sm := lineupSeatRe.FindStringSubmatch(m[2]); sm != nil {
			eye.SeatSuffix = sm[1]
		}
		if eye.SeatSuffix == "" {
			// 空位：仍登记，站位不用（保持 15 格完整，便于前端展示）。
			eye.Attr = ""
		} else {
			attrName := ""
			for _, d := range lineupDescNRe.FindAllStringSubmatch(m[2], -1) {
				n, err := strconv.Atoi(d[1])
				if err != nil || n < 1 || n > int(LineupMaxLevel) {
					continue
				}
				av := lineupAttrValRe.FindStringSubmatch(d[2])
				if av == nil {
					continue
				}
				if attrName == "" {
					attrName = av[1]
				}
				low, _ := strconv.ParseInt(av[2], 10, 64)
				high, _ := strconv.ParseInt(av[3], 10, 64)
				eye.Low[n-1] = low
				eye.High[n-1] = high
			}
			if attrKey, ok := lineupAttrKeys[attrName]; ok {
				eye.Attr = attrKey
			} else if attrName != "" {
				log.Printf("lineup: 阵眼 %d 属性 %q 未映射到战斗属性键", key, attrName)
			}
		}
		eyes := lineupEyesByID[lineupID]
		if eyes == nil {
			eyes = map[int32]LineupEye{}
			lineupEyesByID[lineupID] = eyes
		}
		eyes[order] = eye
	}
}

// validateLineupEyes 校验单阵：恰好 5 人位 + 5 兽位，座位不重复。
func validateLineupEyes(id int32, eyes map[int32]LineupEye) error {
	if len(eyes) != int(LineupMaxOrder) {
		return errLineupInvalid("阵眼数")
	}
	persons := map[int32]bool{}
	pets := map[int32]bool{}
	for _, e := range eyes {
		switch {
		case e.IsPerson():
			if persons[e.SeatIndex()] {
				return errLineupInvalid("人位重复")
			}
			persons[e.SeatIndex()] = true
		case e.IsPet():
			if pets[e.SeatIndex()] {
				return errLineupInvalid("兽位重复")
			}
			pets[e.SeatIndex()] = true
		}
	}
	if len(persons) != 5 || len(pets) != 5 {
		return errLineupInvalid("人/兽位数量")
	}
	return nil
}

type lineupConfigError string

func (e lineupConfigError) Error() string { return "阵法配置非法: " + string(e) }

func errLineupInvalid(what string) error { return lineupConfigError(what) }

// LineupIDs 返回全部阵法 id（升序）。
func LineupIDs() []int32 {
	zhenfaCfgOnce.Do(loadLineupConfigs)
	return lineupIDsSorted
}

// LineupCfgOf 按阵 id 取展示配置。
func LineupCfgOf(id int32) (LineupCfg, bool) {
	zhenfaCfgOnce.Do(loadLineupConfigs)
	cfg, ok := lineupCfgByID[id]
	return cfg, ok
}

// LineupEyeAt 按阵 id + 阵眼号取阵眼配置。
func LineupEyeAt(id int32, order int32) (LineupEye, bool) {
	zhenfaCfgOnce.Do(loadLineupConfigs)
	eyes, ok := lineupEyesByID[id]
	if !ok {
		return LineupEye{}, false
	}
	e, ok := eyes[order]
	return e, ok
}

// LineupSeatOrder 返回队伍 pos（0..4）在阵法里的站位号。
// pet=false 找人位（人 pos+1），pet=true 找兽位（宠 pos+1）。
func LineupSeatOrder(lineup int32, pet bool, pos int32) (int32, bool) {
	if lineup <= 0 || pos < 0 || pos > TeamMaxSize-1 {
		return 0, false
	}
	zhenfaCfgOnce.Do(loadLineupConfigs)
	eyes := lineupEyesByID[lineup]
	if eyes == nil {
		return 0, false
	}
	for order, e := range eyes {
		if e.SeatIndex() != pos+1 {
			continue
		}
		if (pet && e.IsPet()) || (!pet && e.IsPerson()) {
			return order, true
		}
	}
	return 0, false
}

// LineupEyeBonus 返回某阵眼在该等级下的属性键与加成值（空位/未知档返回 false）。
func LineupEyeBonus(lineup, order, level int32) (string, int64, bool) {
	e, ok := LineupEyeAt(lineup, order)
	if !ok || e.Attr == "" {
		return "", 0, false
	}
	return e.Attr, e.ValueAtLevel(level), true
}
