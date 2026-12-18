package activity

// activity_config.go —— 活动面板静态配置索引（info_fs2_view_activity.lua.dec，103 条）。
//
// 客户端活动面板（activity_view_panel.query_task_state）把「当日可做」的活动
// 下标收集成 query_state_lst，通过 897 rpc_server_task_finish_times 发给服务端；
// 服务端按该下标取本文件的配置，组 882 rpc_client_task_finish_times 的
// finish_task_t{taskid, cnt, max, min}：
//   - taskid：活动下标（即本文件的 ID，客户端数组位置，1 起）；
//   - max   ：act_acount，每日可完成次数上限；
//   - min   ：act_min_count，递减类活动的最低下限（当前配置全 0）；
//   - cnt   ：普通活动 = 当日已完成次数；递减类（act_down_count=1）= 当日剩余次数。
//
// act_type=3 是限时活动（客户端 query_task_state 明确排除），不参与本协议。

import (
	"fs2server/internal/assets"
	"fs2server/internal/config"
	"log"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// ActivityCfg 一条活动面板配置。
type ActivityCfg struct {
	ID        int32  // 数组下标（1 起）
	Name      string // act_name
	Type      int32  // act_type：1 日常 / 2 周常 / 3 限时
	ACount    int32  // act_acount 每日次数上限
	DownCount int32  // act_down_count：1 = cnt 表示剩余次数
	MinCount  int32  // act_min_count 最低下限
	Level     int32  // act_level 等级下限
	Level2    int32  // act_level2 等级上限（0 = 不限）
	School    int32  // act_school 门派限制（0 = 不限）
	Unlimit   int32  // act_unlimit：1 = 次数用完后仍可继续
	CountStr  string // act_count_str 次数单位（次/层…）
	TypeText  string // act_type_text 展示分类（推荐/活动/周常…），周常用它判别
	// LiliangPoint 是 liliang_point：该活动当日做满 act_acount 时发的赏金点数
	// （面板「赏金」列）。0 表示策划未配赏金，做满也不发。
	LiliangPoint int32
}

// IsWeekly 返回该活动是否周常（act_type_text=="周常"，如 61/62/88）。
// 周常的 ActivityDaily 按周（周一）重置，而不是按天。
func (c *ActivityCfg) IsWeekly() bool {
	return c != nil && c.TypeText == "周常"
}

var (
	activityCfgOnce sync.Once
	activityCfgs    []ActivityCfg
	activityCfgByID map[int32]*ActivityCfg
)

var (
	// 每个条目形如 "\n\t{\n...\n\t},"，act_day = {} 之类的内联空表不会误匹配。
	activityBlockRe = regexp.MustCompile(`(?s)\r?\n\t\{\r?\n(.*?)\r?\n\t\},?`)

	activityNameRe     = regexp.MustCompile(`act_name\s*=\s*TEXT\("(.*?)"\)`)
	activityCountStrRe = regexp.MustCompile(`act_count_str\s*=\s*TEXT\("(.*?)"\)`)
	activityTypeTextRe = regexp.MustCompile(`act_type_text\s*=\s*TEXT\("(.*?)"\)`)
	activityTypeRe     = regexp.MustCompile(`\bact_type\s*=\s*(-?\d+)`)
	activityACountRe   = regexp.MustCompile(`\bact_acount\s*=\s*(-?\d+)`)
	activityDownRe     = regexp.MustCompile(`\bact_down_count\s*=\s*(-?\d+)`)
	activityMinRe      = regexp.MustCompile(`\bact_min_count\s*=\s*(-?\d+)`)
	activityLevelRe    = regexp.MustCompile(`\bact_level\s*=\s*(-?\d+)`)
	activityLevel2Re   = regexp.MustCompile(`\bact_level2\s*=\s*(-?\d+)`)
	activitySchoolRe   = regexp.MustCompile(`\bact_school\s*=\s*(-?\d+)`)
	activityUnlimitRe  = regexp.MustCompile(`\bact_unlimit\s*=\s*(-?\d+)`)
	activityLiliangRe  = regexp.MustCompile(`\bliliang_point\s*=\s*(-?\d+)`)
)

// ActivityConfigs 返回按 ID 升序的全量活动配置。
func ActivityConfigs() []ActivityCfg {
	activityCfgOnce.Do(loadActivityConfigs)
	return activityCfgs
}

// ActivityByID 按活动下标查配置。
func ActivityByID(id int32) (*ActivityCfg, bool) {
	activityCfgOnce.Do(loadActivityConfigs)
	c, ok := activityCfgByID[id]
	return c, ok
}

func loadActivityConfigs() {
	activityCfgByID = map[int32]*ActivityCfg{}
	raw, err := assets.EmbedAll.ReadFile("embed/info/info_fs2_view_activity.lua.dec")
	if err != nil {
		log.Printf("activity: 读取 info_fs2_view_activity 失败: %v", err)
		return
	}
	num := func(re *regexp.Regexp, body string) int32 {
		m := re.FindStringSubmatch(body)
		if m == nil {
			return 0
		}
		n, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			return 0
		}
		return int32(n)
	}
	for i, m := range activityBlockRe.FindAllStringSubmatch(string(raw), -1) {
		body := m[1]
		c := ActivityCfg{
			ID:        int32(i + 1),
			Type:      num(activityTypeRe, body),
			ACount:    num(activityACountRe, body),
			DownCount: num(activityDownRe, body),
			MinCount:  num(activityMinRe, body),
			Level:     num(activityLevelRe, body),
			Level2:    num(activityLevel2Re, body),
			School:    num(activitySchoolRe, body),
			Unlimit:   num(activityUnlimitRe, body),

			LiliangPoint: num(activityLiliangRe, body),
		}
		if v := activityNameRe.FindStringSubmatch(body); v != nil {
			c.Name = config.DecodeLuaStr(v[1])
		}
		if v := activityCountStrRe.FindStringSubmatch(body); v != nil {
			c.CountStr = config.DecodeLuaStr(v[1])
		}
		if v := activityTypeTextRe.FindStringSubmatch(body); v != nil {
			c.TypeText = config.DecodeLuaStr(v[1])
		}
		activityCfgs = append(activityCfgs, c)
	}
	sort.Slice(activityCfgs, func(i, j int) bool { return activityCfgs[i].ID < activityCfgs[j].ID })
	for i := range activityCfgs {
		activityCfgByID[activityCfgs[i].ID] = &activityCfgs[i]
	}
	log.Printf("activity: 载入 %d 条活动配置", len(activityCfgs))
}
