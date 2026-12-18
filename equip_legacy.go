package fs2server

// equip_legacy.go —— 旧装备（P7）静态配置索引：
//   - info_equip_config_s1..s7：部位、等级限制、套装 id；
//   - info_strengthen_expend：强化消耗与基础成功率。
//
// 本文件只做「读表 + 查询」，强化上限、材料类型、费用、概率加成的
// 具体数值由 equip_rules.json 的 legacy 段提供。

import (
	"fmt"
	"fs2server/internal/assets"
	equipcfg "fs2server/internal/equip"
	"io/fs"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// LegacyPropEx 旧装备的附加属性配对（prop_ex_k / prop_ex_v），仅内存、不落存档。
type LegacyPropEx struct {
	K string  // 属性标签（如"攻击"/"物理暴击等级"/"破防等级"）
	V float64 // 满强化时的属性数值
}

// LegacyEquipConfig 一件旧装备的最小静态配置。
type LegacyEquipConfig struct {
	Key         string
	PlaceIndex  int32
	LevelLimit  int32
	EquipSetID  int32
	SchoolLimit int32
	Name        string
	// BaseAttrs 基础属性：info_equip_config 中 attack/defence/hp_max 等命中
	// equip_rules.json attrFields 的字段（字段名 → 数值），用于旧装备属性计入 495。
	BaseAttrs map[string]int64
	// PropEx 附加属性 prop_ex_k/v 配对（按强化次数比例计入 495），仅内存、不落存档。
	PropEx []LegacyPropEx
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
	rules := equipcfg.EquipRulesTable()
	for school := 1; school <= 7; school++ {
		path := fmt.Sprintf("embed/info/info_equip_config_s%d.lua.dec", school)
		raw, err := fs.ReadFile(assets.EmbedAll, path)
		if err != nil {
			continue
		}
		for _, m := range legacyEquipBlockRe.FindAllStringSubmatch(string(raw), -1) {
			cfg := &LegacyEquipConfig{Key: m[1], BaseAttrs: map[string]int64{}}
			var vex [6]float64
			var kex [6]string
			for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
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
					case "prop_ex_v1":
						vex[1] = num
					case "prop_ex_v2":
						vex[2] = num
					case "prop_ex_v3":
						vex[3] = num
					case "prop_ex_v4":
						vex[4] = num
					case "prop_ex_v5":
						vex[5] = num
					default:
						if rules != nil {
							if _, ok := rules.AttrFields[name]; ok {
								cfg.BaseAttrs[name] = int64(num)
							}
						}
					}
					continue
				}
				switch name {
				case "equip_name":
					cfg.Name = equipcfg.LuaTextValue(rawVal)
				case "prop_ex_k1":
					kex[1] = equipcfg.LuaTextValue(rawVal)
				case "prop_ex_k2":
					kex[2] = equipcfg.LuaTextValue(rawVal)
				case "prop_ex_k3":
					kex[3] = equipcfg.LuaTextValue(rawVal)
				case "prop_ex_k4":
					kex[4] = equipcfg.LuaTextValue(rawVal)
				case "prop_ex_k5":
					kex[5] = equipcfg.LuaTextValue(rawVal)
				}
			}
			for i := 1; i <= 5; i++ {
				if kex[i] != "" {
					cfg.PropEx = append(cfg.PropEx, LegacyPropEx{K: kex[i], V: vex[i]})
				}
			}
			legacyEquipByKey[cfg.Key] = cfg
		}
	}
}

func loadLegacyStrengthenExpends() {
	legacyExpendByKey = map[string]LegacyStrengthenExpend{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_strengthen_expend.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacyExpendBlockRe.FindAllStringSubmatch(string(raw), -1) {
		var e LegacyStrengthenExpend
		for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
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

// LegacyEquipKeysBySet 返回旧套装的全部装备 key，按 place_index 升序。
// 旧套系（7xxxx/11xxx 等）不在新版 equipSetKeys 里，集齐判定需要单独取件。
func LegacyEquipKeysBySet(setID int32) []string {
	if setID == 0 {
		return nil
	}
	legacyEquipOnce.Do(loadLegacyEquipConfigs)
	out := make([]string, 0, 12)
	for key, cfg := range legacyEquipByKey {
		if cfg.EquipSetID != setID || cfg.PlaceIndex <= 0 {
			continue
		}
		out = append(out, key)
	}
	sort.Slice(out, func(i, j int) bool {
		ci := legacyEquipByKey[out[i]]
		cj := legacyEquipByKey[out[j]]
		if ci.PlaceIndex == cj.PlaceIndex {
			return out[i] < out[j]
		}
		return ci.PlaceIndex < cj.PlaceIndex
	})
	return out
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
	rules := equipcfg.EquipRulesTable()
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
	rules := equipcfg.EquipRulesTable()
	if rules == nil {
		return 0
	}
	return rules.Legacy.GrowByQuality[quality]
}

// LegacyMaxStrengthen 返回某件旧装备的强化次数上限。
func LegacyMaxStrengthen(grow, jingjie int32) int32 {
	rules := equipcfg.EquipRulesTable()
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
	Quality    string // cColor 全文：GE/BE/PE/OE（非套装）、GT/BT/PT（套装）
	PlaceIndex int32  // iLocate
	Grow       int32  // 1-4
}

var (
	legacyBoxOnce  sync.Once
	legacyBoxByKey map[string]*LegacyBoxConfig

	legacySetDeptOnce sync.Once
	legacySetDeptByID map[int32]string

	legacyBoxBlockRe = regexp.MustCompile(`(?s)\n\t((?:DH|DT)\d{5})\s*=\s*\{(.*?)\n\t\},`)
	legacySetBlockRe = regexp.MustCompile(`(?s)\n\t\[(\d+)\]\s*=\s*\{(.*?)\n\t\},`)
	legacyBoxColorRe = regexp.MustCompile(`cColor\s*=\s*"([A-Z]+)"`)
	legacyBoxPlaceRe = regexp.MustCompile(`iLocate\s*=\s*(\d+)`)
	legacyBoxGrowRe  = regexp.MustCompile(`grow\s*=\s*(\d+)`)
	legacyBoxNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("([^"]*)"\)`)
)

func loadLegacyBoxConfigs() {
	legacyBoxByKey = map[string]*LegacyBoxConfig{}
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_equip_exchange_item.lua.dec")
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
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_equipset_config.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacySetBlockRe.FindAllStringSubmatch(string(raw), -1) {
		id, err := parseInt32(m[1])
		if err != nil {
			continue
		}
		dept := ""
		for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
			if f[1] == "department" {
				dept = equipcfg.LuaTextValue(f[2])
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

// LegacyBoxKeys 返回全部旧宝盒（DH00xxx）的 key（升序）。
func LegacyBoxKeys() []string {
	legacyBoxOnce.Do(loadLegacyBoxConfigs)
	keys := make([]string, 0, len(legacyBoxByKey))
	for k := range legacyBoxByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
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
//   - 品质/类型取宝盒 cColor（如 GE=普通非套装、BT=精良套装），部位取 iLocate；
//   - 套装宝盒（cColor 以 T 结尾）在该部位没有套装装备时，回退到同品质非套装（E），
//     避免「精良套装武器宝盒」等因套装表缺该部位而开出空结果；
//   - 只保留本门派可用的装备（school_limit 为 0 视为通用）；
//   - 每个派系取「等级不超过玩家等级的最高档」，没有则取最低档；
//   - 最多 4 件，按客户端派系页签顺序返回。
func LegacyBoxCandidates(st *PlayerState, box *LegacyBoxConfig) []string {
	if st == nil || box == nil || box.Quality == "" || box.PlaceIndex <= 0 {
		return nil
	}
	legacyEquipOnce.Do(loadLegacyEquipConfigs)
	for _, pref := range legacyBoxPrefixes(box.Quality) {
		if list := legacyBoxCandidatesPref(st, box, pref); len(list) > 0 {
			return list
		}
	}
	return nil
}

// LegacyBoxFallback 判断这次开盒是否「该部位没有套装件，只能按同品质非套装发放」。
// 只有套装宝盒（cColor 以 T 结尾）才会发生：套装章只覆盖服装组，
// 武器/披风/面甲/挂件/护腕 这 5 个部位本来就没有套装件。
func LegacyBoxFallback(box *LegacyBoxConfig, equipKey string) bool {
	if box == nil || len(box.Quality) != 2 || box.Quality[1] != 'T' {
		return false
	}
	if len(equipKey) < 2 {
		return true
	}
	return equipKey[:2] != box.Quality
}

// legacyBoxPrefixes 返回候选装备前缀：优先精确命中「品质+类型」，
// 套装（T）在该部位无货时回退同品质非套装（E）。
func legacyBoxPrefixes(quality string) []string {
	prefs := []string{quality}
	if len(quality) == 2 && quality[1] == 'T' {
		prefs = append(prefs, quality[:1]+"E")
	}
	return prefs
}

func legacyBoxCandidatesPref(st *PlayerState, box *LegacyBoxConfig, pref string) []string {
	best := map[string]*LegacyEquipConfig{}
	for _, cfg := range legacyEquipByKey {
		if cfg == nil || len(cfg.Key) < 2 || cfg.Key[:2] != pref || cfg.PlaceIndex != box.PlaceIndex {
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
	if rules := equipcfg.EquipRulesTable(); rules != nil {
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
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_strengthen_material.lua.dec")
	if err != nil {
		return
	}
	for _, m := range legacyMatRowRe.FindAllStringSubmatch(string(raw), -1) {
		row := map[string]string{}
		for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[1], -1) {
			if v := equipcfg.LuaTextValue(f[2]); v != "" {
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
		raw, err := fs.ReadFile(assets.EmbedAll, path)
		if err != nil {
			continue
		}
		byKey := map[string]map[string]int32{}
		for _, m := range legacyPriorBlock.FindAllStringSubmatch(string(raw), -1) {
			prio := map[string]int32{}
			for _, f := range equipcfg.FieldLineRe.FindAllStringSubmatch(m[2], -1) {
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

// legacyPriorByPlace 在门派内找一个「同部位、紫(P) 品质」的五行优先级条目。
// 供 prior 表未收录的型号（目前是橙装 O）借用：部位相同，用的就是同一套材料。
func legacyPriorByPlace(school, place int32) map[string]int32 {
	if place <= 0 {
		return nil
	}
	byKey := legacyPriorBySchool[school]
	if len(byKey) == 0 {
		return nil
	}
	best := ""
	for key := range byKey {
		if key == "" || key[0] != 'P' {
			continue
		}
		cfg, ok := LegacyEquipConfigByKey(key)
		if !ok || cfg.PlaceIndex != place {
			continue
		}
		if best == "" || key < best {
			best = key
		}
	}
	if best == "" {
		return nil
	}
	return byKey[best]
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
	bestElem := ""
	// 客户端强化窗口的材料槽只用 LOGIC_CONST.EQUIP_STUFF_LIST[jingjie]
	// （= QC{两位境界}201，也就是本行 lan_jin），与装备、门派、品质都无关。
	// 因此服务端必须同源取 jin，否则界面按 EQUIP_STUFF_LIST 显示、
	// 服务端按 prior 五行扣，就会出现「背包里有材料但显示 0 / 检测不到」。
	// lv/zi 同理固定 jin（101 / 301），保证一次强化只吃一种材料。
	if legacyMatRows[rowIdx][grade+"_jin"] != "" {
		bestElem = "jin"
	}
	if bestElem == "" {
		prio := legacyPriorBySchool[school][equipKey]
		if len(prio) == 0 {
			// info_strengthen_prior_s* 只覆盖 G/B/P 三种品质，橙装(O)没有独立行。
			// 橙件借用「同门派 + 同部位 + 紫(P)」的五行优先级。
			if cfg, ok := LegacyEquipConfigByKey(equipKey); ok {
				prio = legacyPriorByPlace(school, cfg.PlaceIndex)
			}
		}
		bestPrio := int32(1 << 30)
		for _, elem := range legacyMaterialElements {
			p := prio[grade+"_"+elem]
			if p <= 0 || p >= bestPrio {
				continue
			}
			bestPrio, bestElem = p, elem
		}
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

// ---- 旧装备镶金（原作没有，按新版规则补） ----
//
// 新版镶金：碎片总量 suipian_info[type].Cnt（110 级 100/150/250 三档），
// 每点一次 +ceil(Cnt/10)，属性 = prop_ex_v1 × 0.3 × 碎片/总量。
// 旧装备 info_suipian 里没有任何条目，这里按「等级段 × 品质」外推同一套档位：
//   70 档 5/8/13、80 档 20/30/50、90 档 40/60/100、100 档 70/105/175、110 档 100/150/250，
// 低等级往下收，111 级以上封顶 110 档。

var legacyOrangeCapTable = []struct {
	MaxLevel   int32
	G, B, P, O int32
}{
	{20, 1, 2, 3, 5},
	{40, 2, 3, 5, 8},
	{70, 3, 5, 8, 13},
	{80, 10, 20, 30, 50},
	{90, 20, 40, 60, 100},
	{100, 35, 70, 105, 175},
	{1000, 50, 100, 150, 250},
}

// LegacyOrangeCap 返回旧装备的镶金碎片总量；等级/品质不识别时返回 0（不支持镶金）。
func LegacyOrangeCap(cfg *LegacyEquipConfig) int32 {
	if cfg == nil || cfg.LevelLimit <= 0 || len(cfg.Key) == 0 {
		return 0
	}
	for _, row := range legacyOrangeCapTable {
		if cfg.LevelLimit > row.MaxLevel {
			continue
		}
		switch cfg.Key[0] {
		case 'G':
			return row.G
		case 'B':
			return row.B
		case 'P':
			return row.P
		case 'O':
			return row.O
		}
		return 0
	}
	return 0
}

// LegacyOrangeStep 每次镶嵌推进的碎片数 = ceil(总量 / 次数档)，与新版同口径。
func LegacyOrangeStep(cap int32) int32 {
	if cap <= 0 {
		return 0
	}
	n := int32(10)
	if g := EquipGrowthRulesTable(); g != nil && g.Orange.MaxCount > 0 {
		n = g.Orange.MaxCount
	}
	step := (cap + n - 1) / n
	if step < 1 {
		step = 1
	}
	return step
}

// LegacyOrangeAttr 旧装备镶金属性：取 prop_ex 第一条，满值 = V × fallbackRatio。
// 返回属性标签（中文，需再经 growth.propExKeys 映射成属性 id）与当前数值。
func LegacyOrangeAttr(cfg *LegacyEquipConfig, count int32) (string, int64, bool) {
	if cfg == nil || len(cfg.PropEx) == 0 || count <= 0 {
		return "", 0, false
	}
	cap := LegacyOrangeCap(cfg)
	if cap <= 0 {
		return "", 0, false
	}
	if count > cap {
		count = cap
	}
	pe := cfg.PropEx[0]
	if pe.K == "" || pe.K == "0" || pe.V == 0 {
		return "", 0, false
	}
	ratio := 0.3
	if g := EquipGrowthRulesTable(); g != nil && g.Orange.FallbackRatio > 0 {
		ratio = g.Orange.FallbackRatio
	}
	val := int64(math.Round(pe.V * ratio * float64(count) / float64(cap)))
	if val == 0 {
		return "", 0, false
	}
	return pe.K, val, true
}
