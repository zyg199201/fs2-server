package fs2server

// summon_collect.go —— 灵兽「技能收集奖励 / 神兽技能奖励」（客户端 class=99）结算。
//
// 客户端 info_skill_config 里这 8 个族的 desc 是一致的模型：
//
//	已收集技能数量达到 NEED(#k(iRace))(n) 个
//	（目前拥有 #k(iSkillLibSize) 个技能）
//	攻击/气血/强法/速度 总共提升 X
//
// 门槛 NEED(iRace)(n) 就是客户端 data/summon_skill.lua:101 的
// get_need_count(race, n) = max_skill_count[race][n]。换句话说这是一个
// **按技能库条目数自动发档的常驻被动**，不需要领悟、不占技能孔位。
//
// 族归属：普通灵兽按 info_summon_prop 的 type（攻/法/血/敏）分到
// 43 锋芒毕露 / 44 造化灵秀 / 45 菩提正果 / 46 刹那光电；神兽（info_supper_summon）
// 有各自的 type_skill_base_id：910 圣血 / 911 蛮力 / 912 灵佑 / 913 神行。
//
// 旧实现的问题（2026-12-15 审查）：policy.include_class_99=false 把这 8 个族
// 排除在技能索引外，它们既不进 SkillLib 也不进 SummonEffectiveSkills，
// 于是 stat_mod 一条都没结算 —— 收集奖励完全不生效。本文件按技能库条目数
// 选出当前应得的**最高档**，由 SummonEffectiveSkills 并入生效源（战斗与面板同源）。

import (
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// summonCollectNeedByClass 是客户端 max_skill_count 的逐种族门槛（class 1..5）。
// 下标 0 对应第 1 档，依次到第 6 档。改这里必须同步 data/summon_skill.lua 的表。
var summonCollectNeedByClass = map[uint32][6]int{
	1: {10, 25, 41, 51, 61, 82}, // 仙灵
	2: {10, 25, 41, 50, 58, 78}, // 精怪
	3: {10, 25, 41, 51, 61, 82}, // 魂
	4: {10, 25, 42, 52, 61, 82}, // 魔
	5: {10, 25, 42, 52, 61, 82}, // 异物
}

// summonCollectFamilyByType 普通灵兽的收集奖励族：info_summon_prop.type → base。
var summonCollectFamilyByType = map[string]string{
	"攻": "43", // 锋芒毕露：攻击 + 物理破防
	"法": "44", // 造化灵秀：强法 + 法术穿透
	"血": "45", // 菩提正果：气血 + 破防 + 穿透
	"敏": "46", // 刹那光电：速度 + 破防 + 穿透
}

// summonSupperCollectFamilyByType 神兽兜底（拿不到 type_skill_base_id 时用）。
var summonSupperCollectFamilyByType = map[string]string{
	"攻": "911", // 蛮力
	"法": "912", // 灵佑
	"血": "910", // 圣血
	"敏": "913", // 神行
}

var (
	summonSupperSkillOnce  sync.Once
	summonSupperTypeSkill  map[uint32]string // 神兽 typeid → type_skill_base_id
	summonSupperBlockRe    = regexp.MustCompile(`(?s)\[(\d+)\]\s*=\s*\{(.*?)\n\t\},?`)
	summonSupperTypeBaseRe = regexp.MustCompile(`type_skill_base_id\s*=\s*(\d+)`)
)

// summonSupperTypeSkillBase 读 info_supper_summon 的 type_skill_base_id。
// 注意：不能用 summonBlockRe（要求块尾带逗号），那只表的最后一条没有逗号。
func summonSupperTypeSkillBase(typeID uint32) string {
	summonSupperSkillOnce.Do(func() {
		summonSupperTypeSkill = map[uint32]string{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_supper_summon.lua.dec")
		if err != nil {
			return
		}
		for _, m := range summonSupperBlockRe.FindAllStringSubmatch(string(raw), -1) {
			id, perr := strconv.ParseUint(m[1], 10, 32)
			if perr != nil {
				continue
			}
			if v := summonSupperTypeBaseRe.FindStringSubmatch(m[2]); v != nil {
				summonSupperTypeSkill[uint32(id)] = v[1]
			}
		}
	})
	return summonSupperTypeSkill[typeID]
}

// summonCollectFamilyOf 取该 typeID 应结算的收集奖励族 base（""=无）。
func summonCollectFamilyOf(typeID uint32) string {
	if typeID == 0 {
		return ""
	}
	prop := summonpkg.SummonProp(typeID)
	if sb := summonSupperTypeSkillBase(typeID); sb != "" {
		if f := summonSupperCollectFamilyByType[prop.Type]; f != "" {
			return f
		}
		return sb // 数据直接给的族（911/910/912/913）
	}
	return summonCollectFamilyByType[prop.Type]
}

// summonCollectTier 按技能库条目数算当前档位（0=还没到第一档）。
func summonCollectTier(skillLibCount int, cls uint32) int {
	need, ok := summonCollectNeedByClass[cls]
	if !ok {
		return 0
	}
	tier := 0
	for i, n := range need {
		if skillLibCount >= n {
			tier = i + 1
		}
	}
	return tier
}

// SummonCollectRewardSkills 返回该灵兽当前应得的收集奖励技能（0 或 1 条完整 id）。
//
// 只发当前最高档：desc 里的数值是「总共提升」的累计值，逐档叠加会翻倍。
// 技能 id = 族 base + 档位（43+3="433"、910+3="9103"），与客户端 info_skill_config 一致。
func SummonCollectRewardSkills(s *SummonInstance) []string {
	if s == nil || s.TypeID == 0 {
		return nil
	}
	fam := summonCollectFamilyOf(s.TypeID)
	if fam == "" {
		return nil
	}
	tier := summonCollectTier(len(s.SkillLib), summonSkillClassOf(s.TypeID))
	if tier == 0 {
		return nil
	}
	id := fam + strconv.Itoa(tier)
	// 数据自检：配置里没有这一档就不发（宁可少加成，也不发查不到的 id）。
	if data, err := skillpkg.LoadSkillData(); err != nil || data == nil || data.ByID[id] == nil {
		return nil
	}
	return []string{id}
}
