package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"sort"
	"strconv"
)

// school.go —— 门派反查与初始技能（Python stub_login.py:7378-7445 移植）。

// ICON_TO_SCHOOL 六门派表：客户端建角色只发 icon，门派藏在 info_leading_role 里。
// 奇数 icon 男、偶数女（客户端 is_male = icon % 2）。
var ICON_TO_SCHOOL = map[int32]int32{
	10001: 1, 10002: 1, // 镇国府
	10003: 6, 10004: 6, // 八景宫
	10005: 4, 10006: 4, // 西昆仑
	10007: 3, 10008: 3, // 九黎
	10009: 5, 10010: 5, // 玉虚宫
	10011: 2, 10012: 2, // 河洛
}

// SCHOOL_NAMES 门派编号 -> 中文名（与 info_skill_config 的 school 字段一致）。
var SCHOOL_NAMES = map[int32]string{
	1: "镇国府", 2: "河洛", 3: "九黎",
	4: "西昆仑", 5: "玉虚宫", 6: "八景宫",
}

// SchoolOfIcon 反查门派；未知 icon 退回镇国府（1），对齐 Python。
func SchoolOfIcon(icon int32) int32 {
	if s := ICON_TO_SCHOOL[icon]; s != 0 {
		return s
	}
	return 1
}

// IsMale 由 icon 奇偶判性别（奇数男）。
func IsMale(icon int32) bool { return icon%2 == 1 }

// SkillsForSchool 按门派 + 等级算出该学哪些技能（每技能组取 <= level 的最高级）。
// 对齐 Python stub_login.py:7420-7445：
//   - 从 skills_data.json 的 by_id 里筛 school 匹配、id 7 位的条目
//   - 按 id 前 5 位分组，组内按 req（需求等级）排序，取 req <= level 的最高级
//   - 返回 7 位技能 id 字符串切片（升序）
func SkillsForSchool(data *skillpkg.SkillDataFile, school int32, level uint32) []string {
	if data == nil || data.ByID == nil {
		return nil
	}
	sname := SCHOOL_NAMES[school]
	if sname == "" {
		return nil
	}
	groups := map[string][]string{}
	for sid, info := range data.ByID {
		if len(sid) != 7 || info.School != sname {
			continue
		}
		if _, err := strconv.Atoi(sid); err != nil {
			continue
		}
		groups[sid[:5]] = append(groups[sid[:5]], sid)
	}
	out := []string{}
	for _, ids := range groups {
		sort.Slice(ids, func(i, j int) bool {
			ri, rj := data.ByID[ids[i]].Req, data.ByID[ids[j]].Req
			if ri != rj {
				return ri < rj
			}
			return ids[i] < ids[j]
		})
		best := ""
		for _, sid := range ids {
			if uint32(data.ByID[sid].Req) <= level {
				best = sid
			}
		}
		if best != "" {
			out = append(out, best)
		}
	}
	sort.Strings(out)
	return out
}
