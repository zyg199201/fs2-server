package fs2server

// achievement_config.go —— 成就静态配置索引（info_achievement.lua.dec，501 条）。
//
// 字段：stats 是统计口径 id，statslimit 是达成阈值，point 是成就点，
// category/type 是客户端分类（523 请求的顶层分类名与之匹配）。

import (
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// AchievementCfg 一条成就的静态配置。
type AchievementCfg struct {
	ID         int32
	Stats      int32
	StatsLimit int32
	Point      int32
	Category   string
	Type       string
	Name       string
	Desc       string
	Order      int32
}

var (
	achieveCfgOnce sync.Once
	achieveCfgs    []AchievementCfg
	achieveCfgByID map[int32]*AchievementCfg
)

var (
	achieveBlockRe = regexp.MustCompile(`(?s)\[(\d+)\]\s*=\s*\{(.*?)\n\t\}`)
	achieveStatsRe = regexp.MustCompile(`stats\s*=\s*"(\d+)"`)
	achieveLimitRe = regexp.MustCompile(`statslimit\s*=\s*"(\d+)"`)
	achievePointRe = regexp.MustCompile(`point\s*=\s*(\d+)`)
	achieveOrderRe = regexp.MustCompile(`order\s*=\s*(\d+)`)
	achieveCatRe   = regexp.MustCompile(`category\s*=\s*(?:TEXT\()?"([^"]*)"`)
	achieveTypeRe  = regexp.MustCompile(`type\s*=\s*TEXT\("(.*?)"\)`)
	achieveNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	achieveDescRe  = regexp.MustCompile(`(?s)desc\s*=\s*TEXT\("(.*?)"\)`)
)

// AchievementConfigs 返回按 Order、ID 排序的全量成就配置。
func AchievementConfigs() []AchievementCfg {
	achieveCfgOnce.Do(loadAchievementConfigs)
	return achieveCfgs
}

// AchievementByID 按成就 id 查配置。
func AchievementByID(id int32) (*AchievementCfg, bool) {
	achieveCfgOnce.Do(loadAchievementConfigs)
	c, ok := achieveCfgByID[id]
	return c, ok
}

func loadAchievementConfigs() {
	achieveCfgByID = map[int32]*AchievementCfg{}
	raw, err := embedAll.ReadFile("embed/info/info_achievement.lua.dec")
	if err != nil {
		log.Printf("achievement: 读取配置失败: %v", err)
		return
	}
	for _, m := range achieveBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			continue
		}
		body := m[2]
		c := AchievementCfg{ID: int32(id)}
		if v := achieveStatsRe.FindStringSubmatch(body); v != nil {
			n, _ := strconv.ParseInt(v[1], 10, 32)
			c.Stats = int32(n)
		}
		if v := achieveLimitRe.FindStringSubmatch(body); v != nil {
			n, _ := strconv.ParseInt(v[1], 10, 32)
			c.StatsLimit = int32(n)
		}
		if v := achievePointRe.FindStringSubmatch(body); v != nil {
			n, _ := strconv.ParseInt(v[1], 10, 32)
			c.Point = int32(n)
		}
		if v := achieveOrderRe.FindStringSubmatch(body); v != nil {
			n, _ := strconv.ParseInt(v[1], 10, 32)
			c.Order = int32(n)
		}
		if v := achieveCatRe.FindStringSubmatch(body); v != nil {
			c.Category = decodeLuaStr(v[1])
		}
		if v := achieveTypeRe.FindStringSubmatch(body); v != nil {
			c.Type = decodeLuaStr(v[1])
		}
		if v := achieveNameRe.FindStringSubmatch(body); v != nil {
			c.Name = decodeLuaStr(v[1])
		}
		if v := achieveDescRe.FindStringSubmatch(body); v != nil {
			c.Desc = decodeLuaStr(v[1])
		}
		achieveCfgs = append(achieveCfgs, c)
	}
	sort.Slice(achieveCfgs, func(i, j int) bool {
		if achieveCfgs[i].Order != achieveCfgs[j].Order {
			return achieveCfgs[i].Order < achieveCfgs[j].Order
		}
		return achieveCfgs[i].ID < achieveCfgs[j].ID
	})
	for i := range achieveCfgs {
		achieveCfgByID[achieveCfgs[i].ID] = &achieveCfgs[i]
	}
	log.Printf("achievement: 载入 %d 条配置", len(achieveCfgs))
}

// decodeLuaStr 还原 Lua 字符串里的转义引号与换行。
func decodeLuaStr(s string) string {
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\n`, "\n")
	return s
}
