package fs2server

// egg_item.go —— 灵兽蛋物品配置与候选生成。
//
// 客户端口径（panel2/summon/summon_egg_reset_panel.lua.dec）：
//   - 蛋按 info_other_item 的 grow 区分品质：2 精良 / 3 珍稀 / 4 绝世；
//   - 打开/刷新时服务端回「候选灵兽」（struct71：iSummonType/iGrow/iAttrRate/iIniRate/aSkill）；
//   - 单蛋确认 438 取第 idx 只；批量 6 只候选，刷新一次扣 10 根凤凰之羽。
//
// 蛋的产出是「随机一只该品质的灵兽」（desc 原文），不限定种族/境界。

import (
	"fs2server/internal/assets"
	summonpkg "fs2server/internal/summon"
	"io/fs"
	"math/rand"
	"regexp"
	"strconv"
	"sync"
)

var (
	eggOnce    sync.Once
	eggCfgMap  map[string]uint32 // cType -> 品质档 grow
	eggBlockRe = regexp.MustCompile(`(?s)\n\t(ZH\d+)\s*=\s*\{(.*?)\n\t\}`)
	eggNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("([^"]*灵兽蛋[^"]*)"\)`)
	eggGrowRe  = regexp.MustCompile(`grow\s*=\s*(\d+)`)
)

func loadEggItems() {
	eggCfgMap = map[string]uint32{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_other_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range eggBlockRe.FindAllStringSubmatch(string(raw), -1) {
		body := m[2]
		if !eggNameRe.MatchString(body) {
			continue
		}
		gm := eggGrowRe.FindStringSubmatch(body)
		if gm == nil {
			continue
		}
		v, _ := strconv.ParseUint(gm[1], 10, 32)
		if v == 0 {
			continue
		}
		eggCfgMap[m[1]] = uint32(v)
	}
}

// EggItem 返回灵兽蛋的品质档（2 精良 / 3 珍稀 / 4 绝世）；非蛋返回 false。
func EggItem(cType string) (uint32, bool) {
	eggOnce.Do(loadEggItems)
	g, ok := eggCfgMap[cType]
	return g, ok
}

// EggRolls 按蛋品质随机 n 只候选灵兽（不落库，由调用方缓存）。
func EggRolls(cType string, n int) []ShoulongRoll {
	grow, ok := EggItem(cType)
	if !ok || n <= 0 {
		return nil
	}
	ids := summonpkg.SummonNormalTypeIDs("", 0, grow)
	if len(ids) == 0 {
		ids = summonpkg.SummonNormalTypeIDs("", 0, 0)
	}
	if len(ids) == 0 {
		return nil
	}
	out := make([]ShoulongRoll, 0, n)
	for i := 0; i < n; i++ {
		typeID := ids[rand.Intn(len(ids))]
		skillCap := summonpkg.SummonProp(typeID).Jingjie
		if skillCap == 0 {
			skillCap = 1
		}
		roll := ShoulongRoll{TypeID: typeID, Grow: grow, SkillCap: skillCap}
		roll.Skills, roll.SkillLib, roll.TalentSkills = SummonSkillSetRandom(typeID, skillCap)
		// 与兽笼一致：开出来即可用，按已解锁孔位装上点亮的主动技能。
		roll.Skills = SummonSkillActivateOnOpen(roll.SkillLib, roll.Grow, 1)
		out = append(out, roll)
	}
	return out
}
