package fs2server

// summon_skill.go —— 灵兽技能库（info_skill_config_tmp.lua.dec）读取。
//
// 客户端 data/summon_skill.lua 按 (class, jingjie) 切公共技能与种族技能：
//   class = 0     公共技能（所有灵兽共享，按境界分组）
//   class = 1..5  种族技能（仙灵/精怪/魔/魂/异物）
// 406 的 summon_skill_t 三个数组就来自这里：SkillLib 放 base_id（客户端自己拼
// 等级位），Skills 只放主动技能（客户端会显示成"可使用"），TalentSkills 放
// 完整 id（专精栏）。Python 基线 stub_login.py:summon_skill_set 同源。

import (
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// summonRaceClass 种族名 → class（与客户端 summon_skill.lua 的 to_str_class 同序）。
var summonRaceClass = map[string]uint32{"仙灵": 1, "精怪": 2, "魔": 3, "魂": 4, "异物": 5}

type summonSkillLib struct {
	common map[uint32][]string            // jingjie -> base ids
	race   map[uint32]map[uint32][]string // class -> jingjie -> base ids
	// full base Id -> 配置里的真实完整 id（含等级位）。客户端会把 SkillLib
	// 的 base 拼上 "1" 去和 Skills 比对，Skills 若也发 base 就永远匹配不上
	// → 面板全显示"未开启"（2026-12-03 用户截图实证）。
	full map[string]string
}

var (
	summonSkillOnce sync.Once
	summonSkillData summonSkillLib
	summonSkillRe   = regexp.MustCompile(`(?s)\n\t(\d+) = \{(.*?)\n\t\},`)
	summonJJRe      = regexp.MustCompile(`jingjie\s*=\s*(\d+)`)
	summonClassRe   = regexp.MustCompile(`class\s*=\s*(\d+)`)
)

func loadSummonSkills() {
	summonSkillData = summonSkillLib{
		common: map[uint32][]string{},
		race:   map[uint32]map[uint32][]string{},
		full:   map[string]string{},
	}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_skill_config_tmp.lua.dec")
	if err != nil {
		return
	}
	for _, m := range summonSkillRe.FindAllStringSubmatch(string(raw), -1) {
		sid, err := strconv.ParseUint(m[1], 10, 64)
		if err != nil || sid >= 1000000 {
			continue // >=1000000 是角色技能，宠物技能库只收短 id
		}
		body := m[2]
		jjM := summonJJRe.FindStringSubmatch(body)
		clM := summonClassRe.FindStringSubmatch(body)
		if jjM == nil || clM == nil {
			continue
		}
		jj, _ := strconv.ParseUint(jjM[1], 10, 32)
		cl, _ := strconv.ParseUint(clM[1], 10, 32)
		base := m[1][:len(m[1])-1] // 去掉末尾等级位
		if _, ok := summonSkillData.full[base]; !ok {
			summonSkillData.full[base] = m[1] // 保留真实完整 id（等级位不一定是 1）
		}
		if cl == 0 {
			summonSkillData.common[uint32(jj)] = append(summonSkillData.common[uint32(jj)], base)
			continue
		}
		if cl >= 1 && cl <= 5 {
			if summonSkillData.race[uint32(cl)] == nil {
				summonSkillData.race[uint32(cl)] = map[uint32][]string{}
			}
			summonSkillData.race[uint32(cl)][uint32(jj)] = append(
				summonSkillData.race[uint32(cl)][uint32(jj)], base)
		}
	}
}

// SummonSkillSet 按 typeid + 境界生成三个技能数组（已去重，主动最多 5 个）：
// skills=主动可放、lib=技能库 base、talents=完整 id（专精栏）。
func SummonSkillSet(typeID, jingjie uint32) (skills, lib, talents []string) {
	summonSkillOnce.Do(loadSummonSkills)
	cfg := SummonProp(typeID)
	if jingjie == 0 {
		jingjie = cfg.Jingjie
	}
	if jingjie == 0 {
		jingjie = 1
	}
	seen := map[string]bool{}
	data, _ := LoadSkillData()
	take := func(base string) {
		if seen[base] {
			return
		}
		seen[base] = true
		lib = append(lib, base)
		full := base
		if real, ok := summonSkillData.full[base]; ok {
			full = real
		}
		if data != nil {
			if s, _ := summonSkillDataLookup(data, base); s != nil && s.Passive {
				// 纯被动只进技能库/专精栏，不进"可使用"列表
				talents = append(talents, full)
				return
			}
		}
		if len(skills) < 5 {
			skills = append(skills, full)
		}
		talents = append(talents, full)
	}
	if cls := summonRaceClass[cfg.Race]; cls != 0 {
		for j := uint32(1); j <= jingjie; j++ {
			for _, b := range summonSkillData.race[cls][j] {
				take(b)
			}
		}
	}
	for j := uint32(1); j <= jingjie; j++ {
		for _, b := range summonSkillData.common[j] {
			take(b)
		}
	}
	return skills, lib, talents
}

// ApplySummonGrowth 已迁移到 summon_growth.go（P1：属性改由实例资质驱动）。
