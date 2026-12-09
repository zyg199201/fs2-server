package fs2server

// equip_legacy.go —— 旧装备（P7）静态配置索引：
//   - info_equip_config_s1..s7：部位、等级限制、套装 id；
//   - info_strengthen_expend：强化消耗与基础成功率。
//
// 本文件只做「读表 + 查询」，强化上限、材料类型、费用、概率加成的
// 具体数值由 equip_rules.json 的 legacy 段提供。

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// LegacyEquipConfig 一件旧装备的最小静态配置。
type LegacyEquipConfig struct {
	Key         string
	PlaceIndex  int32
	LevelLimit  int32
	EquipSetID  int32
	SchoolLimit int32
	Name        string
}

// LegacyStrengthenExpend 单级强化的消耗与基础成功率。
type LegacyStrengthenExpend struct {
	Rate int32
	Lan  int32
	Lv   int32
	Zi   int32
}

var (
	legacyEquipOnce  sync.Once
	legacyEquipByKey map[string]*LegacyEquipConfig

	legacyExpendOnce  sync.Once
	legacyExpendByKey map[string]LegacyStrengthenExpend

	legacyEquipBlockRe  = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5})\s*=\s*\{(.*?)\n\t\},`)
	legacyExpendBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]_\d+_\d+_\d+)\s*=\s*\{(.*?)\n\t\},`)
)

func loadLegacyEquipConfigs() {
	legacyEquipByKey = map[string]*LegacyEquipConfig{}
	for school := 1; school <= 7; school++ {
		path := fmt.Sprintf("embed/info/info_equip_config_s%d.lua.dec", school)
		raw, err := fs.ReadFile(embedAll, path)
		if err != nil {
			continue
		}
		for _, m := range legacyEquipBlockRe.FindAllStringSubmatch(string(raw), -1) {
			cfg := &LegacyEquipConfig{Key: m[1]}
			for _, f := range fieldLineRe.FindAllStringSubmatch(m[2], -1) {
				name, rawVal := f[1], f[2]
				if num, err := strconv.ParseFloat(rawVal, 64); err == nil {
					switch name {
					case "place_index":
						cfg.PlaceIndex = int32(num)
					case "level_limit":
						cfg.LevelLimit = int32(num)
					case "equipset_id":
						cfg.EquipSetID = int32(num)
					case "school_limit":
						cfg.SchoolLimit = int32(num)
					}
					continue
				}
				if name == "equip_name" {
					cfg.Name = luaTextValue(rawVal)
				}
			}
			legacyEquipByKey[cfg.Key] = cfg
		}
	}
}

func loadLegacyStrengthenExpends() {
	legacyExpendByKey = map[string]LegacyStrengthenExpend{}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_strengthen_expend.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacyExpendBlockRe.FindAllStringSubmatch(string(raw), -1) {
		var e LegacyStrengthenExpend
		for _, f := range fieldLineRe.FindAllStringSubmatch(m[2], -1) {
			num, err := strconv.ParseInt(f[2], 10, 32)
			if err != nil {
				continue
			}
			switch f[1] {
			case "rate":
				e.Rate = int32(num)
			case "lan":
				e.Lan = int32(num)
			case "lv":
				e.Lv = int32(num)
			case "zi":
				e.Zi = int32(num)
			}
		}
		legacyExpendByKey[m[1]] = e
	}
}

// LegacyEquipConfigByKey 查询旧装备配置；未知 key 返回 ok=false。
func LegacyEquipConfigByKey(key string) (*LegacyEquipConfig, bool) {
	legacyEquipOnce.Do(loadLegacyEquipConfigs)
	cfg, ok := legacyEquipByKey[key]
	return cfg, ok
}

// LegacyStrengthenExpendByKey 查询某一级强化的消耗；缺项返回 ok=false。
func LegacyStrengthenExpendByKey(quality string, jingjie, place, next int32) (LegacyStrengthenExpend, bool) {
	legacyExpendOnce.Do(loadLegacyStrengthenExpends)
	key := fmt.Sprintf("%s_%d_%d_%d", quality, jingjie, place, next)
	e, ok := legacyExpendByKey[key]
	return e, ok
}

// LegacyJingjieByLevel 按规则表把装备等级限制换算成境界（1-5）。
func LegacyJingjieByLevel(level int32) int32 {
	rules := EquipRulesTable()
	if rules == nil || level <= 0 {
		return 0
	}
	steps := rules.Legacy.Jingjie.Steps
	for _, s := range steps {
		if level > s.MaxLevel {
			continue
		}
		if s.Divisor > 0 {
			v := (level + s.Divisor - 1) / s.Divisor
			if v < 1 {
				v = 1
			}
			return v
		}
		return s.Value
	}
	if len(steps) > 0 {
		if v := steps[len(steps)-1].Value; v > 0 {
			return v
		}
	}
	return 0
}

// LegacyGrowByQuality 返回品质首字母对应的成长档（G/B/P/O → 1..4）。
func LegacyGrowByQuality(quality string) int32 {
	rules := EquipRulesTable()
	if rules == nil {
		return 0
	}
	return rules.Legacy.GrowByQuality[quality]
}

// LegacyMaxStrengthen 返回某件旧装备的强化次数上限。
func LegacyMaxStrengthen(grow, jingjie int32) int32 {
	rules := EquipRulesTable()
	if rules == nil {
		return 0
	}
	st := rules.Legacy.Strengthen
	if grow <= 0 || grow > st.MaxGrow || jingjie <= 0 {
		return 0
	}
	j := jingjie
	if j > st.MaxJingjieCap {
		j = st.MaxJingjieCap
	}
	v := j + grow - 1
	if v > st.MaxCap {
		v = st.MaxCap
	}
	return v
}

// ---- 旧宝盒（info_equip_exchange_item） ----

// LegacyBoxConfig 一个旧宝盒的最小配置。
type LegacyBoxConfig struct {
	Key        string
	Name       string
	Quality    string // cColor 首字母：G/B/P/O
	PlaceIndex int32  // iLocate
	Grow       int32  // 1-4
}

var (
	legacyBoxOnce  sync.Once
	legacyBoxByKey map[string]*LegacyBoxConfig

	legacySetDeptOnce sync.Once
	legacySetDeptByID map[int32]string

	legacyBoxBlockRe = regexp.MustCompile(`(?s)\n\t(DH\d{5})\s*=\s*\{(.*?)\n\t\},`)
	legacySetBlockRe = regexp.MustCompile(`(?s)\n\t\[(\d+)\]\s*=\s*\{(.*?)\n\t\},`)
	legacyBoxColorRe = regexp.MustCompile(`cColor\s*=\s*"([A-Z]+)"`)
	legacyBoxPlaceRe = regexp.MustCompile(`iLocate\s*=\s*(\d+)`)
	legacyBoxGrowRe  = regexp.MustCompile(`grow\s*=\s*(\d+)`)
	legacyBoxNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("([^"]*)"\)`)
)

func loadLegacyBoxConfigs() {
	legacyBoxByKey = map[string]*LegacyBoxConfig{}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_equip_exchange_item.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacyBoxBlockRe.FindAllStringSubmatch(string(raw), -1) {
		box := &LegacyBoxConfig{Key: m[1]}
		if cm := legacyBoxColorRe.FindStringSubmatch(m[2]); cm != nil {
			box.Quality = cm[1]
		}
		if pm := legacyBoxPlaceRe.FindStringSubmatch(m[2]); pm != nil {
			box.PlaceIndex, _ = parseInt32(pm[1])
		}
		if gm := legacyBoxGrowRe.FindStringSubmatch(m[2]); gm != nil {
			box.Grow, _ = parseInt32(gm[1])
		}
		if nm := legacyBoxNameRe.FindStringSubmatch(m[2]); nm != nil {
			box.Name = nm[1]
		}
		if box.Quality != "" && box.PlaceIndex > 0 && box.Grow > 0 {
			legacyBoxByKey[box.Key] = box
		}
	}
}

func loadLegacyEquipsetDepartments() {
	legacySetDeptByID = map[int32]string{}
	raw, err := fs.ReadFile(embedAll, "embed/info/info_equipset_config.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacySetBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, err := parseInt32(m[1])
		if err != nil {
			continue
		}
		dept := ""
		for _, f := range fieldLineRe.FindAllStringSubmatch(m[2], -1) {
			if f[1] == "department" {
				dept = luaTextValue(f[2])
				break
			}
		}
		if dept != "" {
			legacySetDeptByID[id] = dept
		}
	}
}

func parseInt32(raw string) (int32, error) {
	v, err := strconv.ParseInt(raw, 10, 32)
	return int32(v), err
}

// LegacyBoxConfigByKey 查询旧宝盒配置；不是宝盒返回 ok=false。
func LegacyBoxConfigByKey(key string) (*LegacyBoxConfig, bool) {
	legacyBoxOnce.Do(loadLegacyBoxConfigs)
	box, ok := legacyBoxByKey[key]
	return box, ok
}

// LegacyEquipsetDepartment 查询套装所属派系；缺项按「通用」处理。
func LegacyEquipsetDepartment(setID int32) string {
	legacySetDeptOnce.Do(loadLegacyEquipsetDepartments)
	if dept := legacySetDeptByID[setID]; dept != "" {
		return dept
	}
	return "通用"
}

func legacyLevelBetter(a, b *LegacyEquipConfig, level int32) bool {
	aOK, bOK := a.LevelLimit <= level, b.LevelLimit <= level
	if aOK != bOK {
		return aOK
	}
	if aOK {
		return a.LevelLimit > b.LevelLimit
	}
	return a.LevelLimit < b.LevelLimit
}

// LegacyBoxCandidates 组装 608 下发的装备列表：
//   - 品质取宝盒 cColor 首字母，部位取 iLocate；
//   - 只保留本门派可用的装备（school_limit 为 0 视为通用）；
//   - 每个派系取「等级不超过玩家等级的最高档」，没有则取最低档；
//   - 最多 4 件，按客户端派系页签顺序返回。
func LegacyBoxCandidates(st *PlayerState, box *LegacyBoxConfig) []string {
	if st == nil || box == nil || box.Quality == "" || box.PlaceIndex <= 0 {
		return nil
	}
	legacyEquipOnce.Do(loadLegacyEquipConfigs)
	quality := box.Quality[:1]
	best := map[string]*LegacyEquipConfig{}
	for _, cfg := range legacyEquipByKey {
		if cfg == nil || len(cfg.Key) < 1 || cfg.Key[:1] != quality || cfg.PlaceIndex != box.PlaceIndex {
			continue
		}
		if cfg.SchoolLimit != 0 && cfg.SchoolLimit != st.School {
			continue
		}
		dept := LegacyEquipsetDepartment(cfg.EquipSetID)
		if cur := best[dept]; cur == nil || legacyLevelBetter(cfg, cur, int32(st.Level)) {
			best[dept] = cfg
		}
	}
	if len(best) == 0 {
		return nil
	}
	depts := make([]string, 0, len(best))
	for dept := range best {
		depts = append(depts, dept)
	}
	order := map[string]int{}
	if rules := EquipRulesTable(); rules != nil {
		for i, dept := range rules.Legacy.Box.DepartmentOrder {
			order[dept] = i
		}
	}
	sort.Slice(depts, func(i, j int) bool {
		oi, oki := order[depts[i]]
		oj, okj := order[depts[j]]
		if !oki {
			oi = len(order) + 1
		}
		if !okj {
			oj = len(order) + 1
		}
		if oi != oj {
			return oi < oj
		}
		return depts[i] < depts[j]
	})
	out := make([]string, 0, len(depts))
	for i, dept := range depts {
		if i >= 4 {
			break
		}
		out = append(out, best[dept].Key)
	}
	return out
}

// ---- 强化材料（info_strengthen_material + info_strengthen_prior_s*） ----

var (
	legacyMatRowOnce sync.Once
	legacyMatRows    []map[string]string

	legacyPriorOnce     sync.Once
	legacyPriorBySchool map[int32]map[string]map[string]int32

	legacyMatRowRe   = regexp.MustCompile(`(?s)\n\t\{(.*?)\n\t\},`)
	legacyPriorBlock = regexp.MustCompile(`(?s)\n\t([A-Z]{2}\d{5})\s*=\s*\{(.*?)\n\t\},`)
)

var legacyMaterialElements = []string{"jin", "mu", "shui", "huo", "tu"}

func loadLegacyMaterialRows() {
	legacyMatRows = nil
	raw, err := fs.ReadFile(embedAll, "embed/info/info_strengthen_material.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacyMatRowRe.FindAllStringSubmatch(string(raw), -1) {
		row := map[string]string{}
		for _, f := range fieldLineRe.FindAllStringSubmatch(m[1], -1) {
			if v := luaTextValue(f[2]); v != "" {
				row[f[1]] = v
			}
		}
		if len(row) > 0 {
			legacyMatRows = append(legacyMatRows, row)
		}
	}
}

func loadLegacyPriors() {
	legacyPriorBySchool = map[int32]map[string]map[string]int32{}
	for school := int32(1); school <= 7; school++ {
		path := fmt.Sprintf("embed/info/info_strengthen_prior_s%d.lua.dec", school)
		raw, err := fs.ReadFile(embedAll, path)
		if err != nil {
			continue
		}
		byKey := map[string]map[string]int32{}
		for _, m := range legacyPriorBlock.FindAllStringSubmatch(string(raw), -1) {
			prio := map[string]int32{}
			for _, f := range fieldLineRe.FindAllStringSubmatch(m[2], -1) {
				if n, err := parseInt32(f[2]); err == nil {
					prio[f[1]] = n
				}
			}
			if len(prio) > 0 {
				byKey[m[1]] = prio
			}
		}
		if len(byKey) > 0 {
			legacyPriorBySchool[school] = byKey
		}
	}
}

// LegacyStrengthenMaterial 返回某件装备在某境界、某档（lan/lv/zi）应使用的材料 cType。
// 规则：prior 表给五行优先级，取优先级最小且 >0 的五行，再到 material 表查同档材料。
func LegacyStrengthenMaterial(school, jingjie int32, equipKey, grade string) (string, bool) {
	if jingjie <= 0 || equipKey == "" || grade == "" {
		return "", false
	}
	legacyMatRowOnce.Do(loadLegacyMaterialRows)
	legacyPriorOnce.Do(loadLegacyPriors)
	rowIdx := int(jingjie - 1)
	if rowIdx < 0 || rowIdx >= len(legacyMatRows) {
		return "", false
	}
	prio := legacyPriorBySchool[school][equipKey]
	if len(prio) == 0 {
		return "", false
	}
	bestElem := ""
	bestPrio := int32(1 << 30)
	for _, elem := range legacyMaterialElements {
		p := prio[grade+"_"+elem]
		if p <= 0 || p >= bestPrio {
			continue
		}
		bestPrio, bestElem = p, elem
	}
	if bestElem == "" {
		return "", false
	}
	id := legacyMatRows[rowIdx][grade+"_"+bestElem]
	if id == "" {
		return "", false
	}
	return id, true
}
