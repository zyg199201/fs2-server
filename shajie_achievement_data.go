package fs2server

import (
	"encoding/json"
	"fmt"
	"io/fs"
)

// shajie_achievement_data.go —— 杀劫副本成就与 stats 数据层。
//
// 权威源：客户端 data/info/info_achievement.lua.dec（成就条目）与
// data/info/info_statics.lua.dec（stats 描述）。id / stats / name / desc /
// type / category / icon / point / statslimit 全部取客户端原值；
// trigger / difficulties / count / window_sec / unit 是判定口径
// （设计方案 §2.5 + §9 A3/A4/A5/A12/A17 + 2026-12-05 用户拍板）。
//
// 数据驱动纪律：Go 侧只按 trigger 分派，**不写死副本名、任务 id 与成就 id**；
// 新增副本或成就只需追加 JSON。

// 成就触发类型。
const (
	// ShajieAchieveCopyClear：整链完成（按难度分别计数）。
	ShajieAchieveCopyClear = "copy_clear"
	// ShajieAchieveDogsAvoided：本局未被任何巡逻刍狗撞见。
	ShajieAchieveDogsAvoided = "dogs_avoided"
	// ShajieAchieveCraftKills：用 307 攻击指令秒杀的修狗工匠数 ≥ count。
	ShajieAchieveCraftKills = "craft_kills"
	// ShajieAchieveDriveSameSecond：同一秒内赶走 ≥ count 个不同官兵。
	ShajieAchieveDriveSameSecond = "drive_same_second"
	// ShajieAchieveDriveAllWithin：从首个官兵被赶走起 window_sec 秒内赶走全部官兵。
	ShajieAchieveDriveAllWithin = "drive_all_within"
	// ShajieAchieveUnitsSameTurnDeath：同名单位 count 个在同一回合内死亡。
	ShajieAchieveUnitsSameTurnDeath = "units_same_turn_death"
	// ShajieAchieveUnitDeathNoTransform：指定单位在未变身的情况下死亡。
	ShajieAchieveUnitDeathNoTransform = "unit_death_without_transform"
	// ShajieAchieveProtectedDeadAfterClear：非保护敌方全灭后保护单位死亡（被玩家误杀）。
	ShajieAchieveProtectedDeadAfterClear = "protected_dead_after_clear"
	// ShajieAchievePearlRating：本局挖满 3 颗 → 称赞（stats2），1~2 颗 → 嘲讽（stats2 为第二个 stats）。
	ShajieAchievePearlRating = "pearl_rating"
	// ShajieAchievePearlSpeed：从首次挖到珍珠到「东海拾贝」收尾 ≤ window_sec 秒。
	ShajieAchievePearlSpeed = "pearl_speed"
	// ShajieAchieveBudNoRepair：完成带蚌精修复者的 item_use 节点时没有被修复过。
	ShajieAchieveBudNoRepair = "bud_no_repair"
	// ShajieAchieveQihunAllAlive：战斗胜利且 units 列表中的器魂全部存活。
	ShajieAchieveQihunAllAlive = "qihun_all_alive"
	// ShajieAchieveFirstKillMythic：全服首个该副本神话通关。
	ShajieAchieveFirstKillMythic = "first_kill_mythic"
)

// ShajieAchievement 是一条杀劫副本成就。
//
// Difficulties 为空 = 不限难度；非空时只有这些难度才计数（A17 隐藏难度门槛）。
// Count / WindowSec / Unit 按 Trigger 解释，校验期拦下缺字段的脏配置。
type ShajieAchievement struct {
	ID         int32  `json:"id"`
	Stats      int32  `json:"stats"`
	Name       string `json:"name"`
	Desc       string `json:"desc"`
	Type       string `json:"type"`
	Category   string `json:"category"`
	Icon       int32  `json:"icon"`
	Point      int32  `json:"point"`
	StatsLimit int32  `json:"statslimit"`
	// Stats2 / StatsLimit2：双统计成就（如 31036 的「称赞 2046 / 嘲讽 2047」各限一次）。
	Stats2       int32    `json:"stats2"`
	StatsLimit2  int32    `json:"statslimit2"`
	Trigger      string   `json:"trigger"`
	Difficulties []string `json:"difficulties"`
	Count        int32    `json:"count"`
	WindowSec    int32    `json:"window_sec"`
	Unit         string   `json:"unit"`
	// Units：多单位名列表（器魂全部存活）。
	Units []string `json:"units"`
}

// AllowsDifficulty 判断该成就是否在指定难度下计数。
func (a ShajieAchievement) AllowsDifficulty(difficulty string) bool {
	if len(a.Difficulties) == 0 {
		return true
	}
	for _, d := range a.Difficulties {
		if d == difficulty {
			return true
		}
	}
	return false
}

// ShajieAchievementCopy 是一个副本的全部成就。
type ShajieAchievementCopy struct {
	Name         string              `json:"name"`
	Category     string              `json:"category"`
	Achievements []ShajieAchievement `json:"achievements"`
}

// ShajieAchievementDataFile 是 shajie_achievement_data.json 的顶层结构。
type ShajieAchievementDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Copies []*ShajieAchievementCopy `json:"copies"`

	byName map[string]*ShajieAchievementCopy
}

// LoadShajieAchievementData 从 embed 加载杀劫成就配置。
func LoadShajieAchievementData() (*ShajieAchievementDataFile, error) {
	return LoadShajieAchievementDataFromFS(embedAll)
}

// LoadShajieAchievementDataFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadShajieAchievementDataFromFS(fsys fs.FS) (*ShajieAchievementDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_achievement_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_achievement_data.json: %w", err)
	}
	var d ShajieAchievementDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_achievement_data.json: %w", err)
	}
	d.byName = make(map[string]*ShajieAchievementCopy, len(d.Copies))
	for _, c := range d.Copies {
		if c == nil || c.Name == "" {
			continue
		}
		if err := validateShajieAchievementCopy(c); err != nil {
			return nil, fmt.Errorf("shajie_achievement_data.json 副本 %q: %w", c.Name, err)
		}
		d.byName[c.Name] = c
	}
	return &d, nil
}

// validateShajieAchievementCopy 在启动期拦下脏配置：成就 id / stats 缺失或重复、
// trigger 非法、trigger 必需的 count / window_sec / unit 缺失、statslimit 非正。
func validateShajieAchievementCopy(c *ShajieAchievementCopy) error {
	if len(c.Achievements) == 0 {
		return fmt.Errorf("没有任何成就条目")
	}
	seenID := map[int32]bool{}
	seenStats := map[int32]bool{}
	for i, a := range c.Achievements {
		if a.ID <= 0 || a.Stats <= 0 {
			return fmt.Errorf("第 %d 条成就缺 id/stats", i+1)
		}
		if seenID[a.ID] {
			return fmt.Errorf("成就 id %d 重复", a.ID)
		}
		if seenStats[a.Stats] {
			return fmt.Errorf("stats %d 重复", a.Stats)
		}
		seenID[a.ID], seenStats[a.Stats] = true, true
		if a.StatsLimit <= 0 {
			return fmt.Errorf("成就 %d 的 statslimit 必须为正", a.ID)
		}
		switch a.Trigger {
		case ShajieAchieveCopyClear, ShajieAchieveDogsAvoided,
			ShajieAchieveProtectedDeadAfterClear, ShajieAchieveBudNoRepair,
			ShajieAchieveFirstKillMythic:
		case ShajieAchievePearlRating:
			if a.Stats2 <= 0 {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给 stats2", a.ID, a.Trigger)
			}
		case ShajieAchievePearlSpeed:
			if a.WindowSec <= 0 {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给正 window_sec", a.ID, a.Trigger)
			}
		case ShajieAchieveQihunAllAlive:
			if len(a.Units) == 0 {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给 units", a.ID, a.Trigger)
			}
		case ShajieAchieveCraftKills, ShajieAchieveDriveSameSecond,
			ShajieAchieveUnitsSameTurnDeath:
			if a.Count <= 0 {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给正 count", a.ID, a.Trigger)
			}
			if a.Trigger == ShajieAchieveUnitsSameTurnDeath && a.Unit == "" {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给 unit", a.ID, a.Trigger)
			}
		case ShajieAchieveDriveAllWithin:
			if a.WindowSec <= 0 {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给正 window_sec", a.ID, a.Trigger)
			}
		case ShajieAchieveUnitDeathNoTransform:
			if a.Unit == "" {
				return fmt.Errorf("成就 %d 的 trigger=%s 必须给 unit", a.ID, a.Trigger)
			}
		default:
			return fmt.Errorf("成就 %d 的 trigger=%q 非法", a.ID, a.Trigger)
		}
	}
	return nil
}

// Copy 按副本名取成就配置；无数据返回 nil（不臆造）。
func (d *ShajieAchievementDataFile) Copy(name string) *ShajieAchievementCopy {
	if d == nil {
		return nil
	}
	return d.byName[name]
}

// ByTrigger 取某副本下指定触发类型的全部成就（无数据返回 nil）。
// 条目数是十量级，直接过滤即可，不建索引（避免加载后的并发读写）。
func (c *ShajieAchievementCopy) ByTrigger(trigger string) []ShajieAchievement {
	if c == nil {
		return nil
	}
	out := []ShajieAchievement{}
	for _, a := range c.Achievements {
		if a.Trigger == trigger {
			out = append(out, a)
		}
	}
	return out
}

// All 返回某副本下的全部成就（无数据返回 nil）。
func (c *ShajieAchievementCopy) All() []ShajieAchievement {
	if c == nil {
		return nil
	}
	return c.Achievements
}

// CategoryOf 取某副本成就的顶层分类名（客户端 517/523 的 type 口径）。
func (d *ShajieAchievementDataFile) CategoryOf(name string) string {
	if c := d.Copy(name); c != nil {
		return c.Category
	}
	return ""
}

// Categories 返回全部顶层分类名（去重，顺序稳定）。登录补发按分类逐个发 517：
// 客户端按 type 记 versions[type]，一个分类一帧。
func (d *ShajieAchievementDataFile) Categories() []string {
	if d == nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, c := range d.Copies {
		if c == nil || c.Category == "" || seen[c.Category] {
			continue
		}
		seen[c.Category] = true
		out = append(out, c.Category)
	}
	return out
}
