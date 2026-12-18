package fs2server

// home_config.go —— 家园（洞府）静态配置解析。
//
// 数据来源（权威：客户端导出 embed/info）：
//   - info_construct_depend.lua.dec：建筑建造/升级需求（灵气 lingqi、时长 Bticks 秒、
//     玩家等级 level、家园等级 Grade、研究前置 research、占用妖仆 yaofu）；
//   - info_construct_research.lua.dec：科技研究（依赖建筑/前置科技/时长/灵气/等级）；
//   - info_lingcai_depend.lua.dec：灵材种植需求（研究前置、妖仆、灵气、等级）；
//   - embed/data/home_lingcai_reward.json：灵材收获产物与数量（种类定境界、等级定档位）；
//   - info_construct.lua.dec：建筑/灵材名称；
//   - info_courtyard_grade_exp.lua.dec：家园等级展示数据；
//   - info_yaopu_depend.lua.dec：妖仆繁衍条目（Y###）。
//
// 缺失数值（灵气上限/每日恢复、妖仆上限/繁衍周期、家园经验等）来自
// embed/data/home_rules.json，集中可调；启动强校验，非法直接退出。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	itembag "fs2server/internal/bag"
	"io/fs"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// HomeRules 家园运行数值（embed/data/home_rules.json）。
type HomeRules struct {
	ZoneConfigID      int32  `json:"zone_config_id"`
	HomeSpawnX        int32  `json:"home_spawn_x"`
	HomeSpawnY        int32  `json:"home_spawn_y"`
	BuildableZoneCnt  int32  `json:"buildable_zone_count"`
	InitialLingqi     int64  `json:"initial_lingqi"`
	LingqiMax         int64  `json:"lingqi_max"`
	LingqiRecoverDay  int64  `json:"lingqi_recover_per_day"`
	InitialServants   int32  `json:"initial_servants"`
	ServantCap        int32  `json:"servant_cap"`
	ServantCycleSec   int64  `json:"servant_cycle_sec"`
	PlantGrowSec      int64  `json:"plant_grow_sec"`
	BuildExp          int64  `json:"build_exp"`
	ResearchExp       int64  `json:"research_exp"`
	GatherExp         int64  `json:"gather_exp"`
	GradeExpBase      int64  `json:"grade_exp_base"`
	GatherJadeItem    string `json:"gather_jade_item"`
	GatherJadePerPlot int32  `json:"gather_jade_per_plot"`
	DianhuaBaseLingqi int64  `json:"dianhua_base_lingqi"` // 他人家园点化灵物的基础灵气奖励
	DianhuaDailyLimit int32  `json:"dianhua_daily_limit"` // 每个灵物每日最多被点化次数
	ScanIntervalSec   int64  `json:"scan_interval_sec"`
	ClientTickPerSec  int64  `json:"client_tick_per_sec"`
	AccelDailyLimit   int32  `json:"accel_daily_limit"`
}

// HomeConstructReq 建筑/灵材地块的建造需求（info_construct_depend）。
type HomeConstructReq struct {
	Type     string
	Lingqi   int64
	Bticks   int64 // 建造时长（秒）
	Level    int32 // 玩家等级要求
	Grade    int32 // 家园等级要求
	Research string
	Yaofu    int32
	Name     string
	YbQuick  string // 元宝加速价格公式（info yb_quick）
}

// HomeResearchReq 科技研究需求（info_construct_research）。
type HomeResearchReq struct {
	ID             string
	DependBuilding string
	DependTech     string
	Bticks         int64
	Lqcnt          int64
	DependLevel    int32
	Name           string
	Type           string // 客户端科技类型（建筑建造科技/灵气生成科技/...）
	YbQuick        string
}

// HomeLingcaiReq 灵材种植需求（info_lingcai_depend）。
type HomeLingcaiReq struct {
	Type     string
	Research string
	Yaofu    int32
	Lingqi   int64
	Level    int32
	Name     string
	YbQuick  string
}

// HomeLingcaiReward 灵材收获产物（embed/data/home_lingcai_reward.json）。
type HomeLingcaiReward struct {
	Item  string `json:"item"`
	Count int32  `json:"count"`
}

// HomeGradeRow 家园等级展示行（info_courtyard_grade_exp）。
type HomeGradeRow struct {
	ZBuildingUpLimit int32
	GradeLmt         int32
	Desc             string
}

var (
	homeCfgOnce sync.Once
	homeCfgErr  error

	homeRules     *HomeRules
	homeConstruct map[string]HomeConstructReq
	homeResearch  map[string]HomeResearchReq
	homeLingcai   map[string]HomeLingcaiReq
	homeReward    map[string]HomeLingcaiReward
	homeNames     map[string]string
	homeLayicons  map[string]string
	homeYaopu     map[string]string
	homeGrades    []HomeGradeRow

	homeBlockRe = regexp.MustCompile(`(?ms)^\t([A-Za-z][A-Za-z0-9_]*)\s*=\s*\{(.*?)^\t\}[ \t]*,?`)
	homeArrayRe = regexp.MustCompile(`(?ms)^\t\{\n(.*?)^\t\}[ \t]*,?`)
	homeFieldRe = regexp.MustCompile(`(?m)^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*,?\s*$`)
	homeTextRe  = regexp.MustCompile(`TEXT\("(.*)"\)`)
)

// LoadHomeConfig 加载家园静态配置（单例）。
func LoadHomeConfig() error {
	homeCfgOnce.Do(func() {
		homeCfgErr = loadHomeConfigFromFS(assets.EmbedAll)
	})
	return homeCfgErr
}

// MustLoadHomeConfig 启动强校验：配置缺失/非法直接退出。
func MustLoadHomeConfig() {
	if err := LoadHomeConfig(); err != nil {
		log.Fatalf("home_config: 家园配置加载失败: %v", err)
	}
}

// HomeRule 返回全局只读规则表；加载失败返回 nil。
func HomeRule() *HomeRules {
	if LoadHomeConfig() != nil {
		return nil
	}
	return homeRules
}

// HomeConstruct 查询建筑建造需求。
func HomeConstruct(typeID string) (HomeConstructReq, bool) {
	r, ok := homeConstruct[typeID]
	return r, ok
}

// HomeResearch 查询科技研究需求。
func HomeResearch(sid string) (HomeResearchReq, bool) {
	r, ok := homeResearch[sid]
	return r, ok
}

// HomeLingcai 查询灵材种植需求。
func HomeLingcai(lid string) (HomeLingcaiReq, bool) {
	r, ok := homeLingcai[lid]
	return r, ok
}

// HomeHarvestItem 查询灵材收获产物与数量。
func HomeHarvestItem(lid string) (string, int32, bool) {
	v, ok := homeReward[lid]
	if !ok {
		return "", 0, false
	}
	return v.Item, v.Count, true
}

// HomeConstructName 查询建筑/灵材名称。
func HomeConstructName(typeID string) string {
	if n := homeNames[typeID]; n != "" {
		return n
	}
	return typeID
}

// HomeLayicon 查询建筑/灵材的客户端造型 id（info_construct.layicon）。
// 客户端 1180 的 layout.type 必须是造型 id，传逻辑类型（B071）会找不到资源。
func HomeLayicon(typeID string) string {
	if v := homeLayicons[typeID]; v != "" {
		return v
	}
	return typeID
}

// HomeGradeAt 查询家园等级行（1 基）。
func HomeGradeAt(grade int32) (HomeGradeRow, bool) {
	if grade < 1 || int(grade) > len(homeGrades) {
		return HomeGradeRow{}, false
	}
	return homeGrades[grade-1], true
}

// HomeGradeMax 家园等级上限（信息表行数）。
func HomeGradeMax() int32 { return int32(len(homeGrades)) }

// HomeAllResearchIDs 返回全部科技 ID（升序），供研究院面板过滤。
func HomeAllResearchIDs() []string {
	ids := make([]string, 0, len(homeResearch))
	for k := range homeResearch {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

// HomeServantYForHouse 妖仆之屋（B001-B004）对应的繁衍条目 Y###。
func HomeServantYForHouse(typeID string) string {
	n, err := strconv.Atoi(strings.TrimPrefix(typeID, "B"))
	if err != nil || n < 1 || n > 4 {
		return ""
	}
	y := fmt.Sprintf("Y%03d", n)
	if _, ok := homeYaopu[y]; ok {
		return y
	}
	return ""
}

// HomeYaopuQuick 返回妖仆繁衍条目的元宝加速公式。
func HomeYaopuQuick(yid string) string {
	return homeYaopu[yid]
}

func loadHomeConfigFromFS(fsys fs.FS) error {
	raw, err := fs.ReadFile(fsys, "embed/data/home_rules.json")
	if err != nil {
		return fmt.Errorf("读 home_rules.json: %w", err)
	}
	var rules HomeRules
	if err := json.Unmarshal(raw, &rules); err != nil {
		return fmt.Errorf("解析 home_rules.json: %w", err)
	}
	if rules.ZoneConfigID <= 0 || rules.BuildableZoneCnt <= 0 {
		return fmt.Errorf("zone_config_id/buildable_zone_count 非法")
	}
	if rules.HomeSpawnX <= 0 || rules.HomeSpawnY <= 0 {
		return fmt.Errorf("home_spawn_x/home_spawn_y 非法")
	}
	if rules.InitialLingqi < 0 || rules.LingqiMax <= 0 || rules.LingqiRecoverDay < 0 {
		return fmt.Errorf("灵气配置非法")
	}
	if rules.InitialLingqi > rules.LingqiMax {
		return fmt.Errorf("initial_lingqi 不能大于 lingqi_max")
	}
	if rules.InitialServants < 0 || rules.ServantCap <= 0 || rules.ServantCycleSec <= 0 {
		return fmt.Errorf("妖仆配置非法")
	}
	if rules.PlantGrowSec <= 0 || rules.GradeExpBase <= 0 || rules.ClientTickPerSec <= 0 {
		return fmt.Errorf("种植/经验/tick 配置非法")
	}
	if rules.GatherJadeItem == "" || rules.GatherJadePerPlot < 0 || rules.ScanIntervalSec < 0 {
		return fmt.Errorf("采集/扫描配置非法")
	}
	if rules.AccelDailyLimit <= 0 {
		return fmt.Errorf("accel_daily_limit 非法")
	}

	construct, err := parseHomeConstruct(fsys, "embed/info/info_construct_depend.lua.dec")
	if err != nil {
		return err
	}
	research, err := parseHomeResearch(fsys, "embed/info/info_construct_research.lua.dec")
	if err != nil {
		return err
	}
	lingcai, err := parseHomeLingcai(fsys, "embed/info/info_lingcai_depend.lua.dec")
	if err != nil {
		return err
	}
	reward, err := loadHomeLingcaiReward(fsys, "embed/data/home_lingcai_reward.json")
	if err != nil {
		return err
	}
	names, layicons, err := parseHomeConstructInfo(fsys, "embed/info/info_construct.lua.dec")
	if err != nil {
		return err
	}
	yaopu, err := parseHomeYaopu(fsys, "embed/info/info_yaopu_depend.lua.dec")
	if err != nil {
		return err
	}
	grades, err := parseHomeGrades(fsys, "embed/info/info_courtyard_grade_exp.lua.dec")
	if err != nil {
		return err
	}

	if len(construct) == 0 || len(research) == 0 || len(lingcai) == 0 || len(grades) == 0 {
		return fmt.Errorf("家园配置表为空 construct=%d research=%d lingcai=%d grades=%d",
			len(construct), len(research), len(lingcai), len(grades))
	}
	// 每个灵材必须有收获产物，产物存在于物品表，数量为正。
	for id := range lingcai {
		rw, ok := reward[id]
		if !ok || rw.Item == "" {
			return fmt.Errorf("灵材 %s 缺少收获产物映射(home_lingcai_reward.json)", id)
		}
		if rw.Count <= 0 {
			return fmt.Errorf("灵材 %s 的收获数量 %d 非法", id, rw.Count)
		}
		if _, ok := itembag.ItemMetaOf(rw.Item); !ok {
			return fmt.Errorf("灵材 %s 的收获物品 %s 不存在于物品表", id, rw.Item)
		}
	}
	for id := range reward {
		if _, ok := lingcai[id]; !ok {
			return fmt.Errorf("home_lingcai_reward.json 含未知灵材 %s", id)
		}
	}
	// 建筑需求里的研究前置必须存在（空串除外）。
	for id, req := range construct {
		if req.Research != "" {
			if _, ok := research[req.Research]; !ok {
				return fmt.Errorf("建筑 %s 的研究前置 %s 不存在", id, req.Research)
			}
		}
	}
	// 科技依赖建筑必须是已配置建筑。
	for id, req := range research {
		if req.DependBuilding != "" {
			if _, ok := construct[req.DependBuilding]; !ok {
				return fmt.Errorf("科技 %s 的依赖建筑 %s 不存在", id, req.DependBuilding)
			}
		}
	}

	if err := loadHomeEffects(fsys, research); err != nil {
		return err
	}
	if err := LoadFabaoWarmConfig(); err != nil {
		return err
	}
	if err := LoadHomeSummonTrainConfig(); err != nil {
		return err
	}

	homeRules = &rules
	homeConstruct = construct
	homeResearch = research
	homeLingcai = lingcai
	homeReward = reward
	homeNames = names
	homeLayicons = layicons
	homeYaopu = yaopu
	homeGrades = grades
	return nil
}

func readHomeDec(fsys fs.FS, path string) (string, error) {
	raw, err := fs.ReadFile(fsys, path)
	if err != nil {
		return "", fmt.Errorf("读 %s: %w", path, err)
	}
	// 统一换行，避免 CRLF 导致数组/块正则匹不到。
	return strings.ReplaceAll(string(raw), "\r\n", "\n"), nil
}

func parseHomeConstruct(fsys fs.FS, path string) (map[string]HomeConstructReq, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, err
	}
	out := map[string]HomeConstructReq{}
	for key, body := range luaBlocks(src) {
		f := luaFields(body)
		out[key] = HomeConstructReq{
			Type:     key,
			Lingqi:   luaInt64(f["lingqi"]),
			Bticks:   luaInt64(f["Bticks"]),
			Level:    int32(luaInt64(f["level"])),
			Grade:    int32(luaInt64(f["Grade"])),
			Research: luaString(f["research"]),
			Yaofu:    int32(luaInt64(f["yaofu"])),
			Name:     luaText(f["name"]),
			YbQuick:  luaString(f["yb_quick"]),
		}
	}
	return out, nil
}

func parseHomeResearch(fsys fs.FS, path string) (map[string]HomeResearchReq, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, err
	}
	out := map[string]HomeResearchReq{}
	for key, body := range luaBlocks(src) {
		f := luaFields(body)
		out[key] = HomeResearchReq{
			ID:             key,
			DependBuilding: luaString(f["depend_building"]),
			DependTech:     luaString(f["depend_tech"]),
			Bticks:         luaInt64(f["Bticks"]),
			Lqcnt:          luaInt64(f["lqcnt"]),
			DependLevel:    int32(luaInt64(f["depend_level"])),
			Name:           luaText(f["name"]),
			Type:           luaText(f["type"]),
			YbQuick:        luaString(f["yb_quick"]),
		}
	}
	return out, nil
}

func parseHomeLingcai(fsys fs.FS, path string) (map[string]HomeLingcaiReq, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, err
	}
	out := map[string]HomeLingcaiReq{}
	for key, body := range luaBlocks(src) {
		f := luaFields(body)
		out[key] = HomeLingcaiReq{
			Type:     key,
			Research: luaString(f["research"]),
			Yaofu:    int32(luaInt64(f["yaofu"])),
			Lingqi:   luaInt64(f["lingqi"]),
			Level:    int32(luaInt64(f["level"])),
			Name:     luaText(f["name"]),
			YbQuick:  luaString(f["yb_quick"]),
		}
	}
	return out, nil
}

// loadHomeLingcaiReward 解析灵材收获产物配置（种类定境界、等级定档位）。
func loadHomeLingcaiReward(fsys fs.FS, path string) (map[string]HomeLingcaiReward, error) {
	raw, err := fs.ReadFile(fsys, path)
	if err != nil {
		return nil, fmt.Errorf("读 %s: %w", path, err)
	}
	out := map[string]HomeLingcaiReward{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	return out, nil
}

// parseHomeConstructInfo 解析 info_construct：名称与客户端造型 id（layicon）。
func parseHomeConstructInfo(fsys fs.FS, path string) (map[string]string, map[string]string, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	layicons := map[string]string{}
	for key, body := range luaBlocks(src) {
		f := luaFields(body)
		names[key] = luaText(f["name"])
		if lay := luaString(f["layicon"]); lay != "" {
			layicons[key] = lay
		}
	}
	return names, layicons, nil
}

func parseHomeYaopu(fsys fs.FS, path string) (map[string]string, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for key, body := range luaBlocks(src) {
		f := luaFields(body)
		out[key] = luaString(f["yb_quick"])
	}
	return out, nil
}

func parseHomeGrades(fsys fs.FS, path string) ([]HomeGradeRow, error) {
	src, err := readHomeDec(fsys, path)
	if err != nil {
		return nil, err
	}
	var out []HomeGradeRow
	for _, body := range homeArrayRe.FindAllStringSubmatch(src, -1) {
		f := luaFields(body[1])
		out = append(out, HomeGradeRow{
			ZBuildingUpLimit: int32(luaInt64(f["ZBuildingUpLimit"])),
			GradeLmt:         int32(luaInt64(f["GradeLmt"])),
			Desc:             luaText(f["desc"]),
		})
	}
	return out, nil
}

// luaBlocks 提取 `KEY = { ... },` 形式的顶层表项（这些 info 表无嵌套花括号）。
func luaBlocks(src string) map[string]string {
	out := map[string]string{}
	for _, m := range homeBlockRe.FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// luaFields 提取表体中的 `key = value` 行（只保留首个）。
func luaFields(body string) map[string]string {
	out := map[string]string{}
	for _, m := range homeFieldRe.FindAllStringSubmatch(body, -1) {
		if _, exists := out[m[1]]; !exists {
			out[m[1]] = m[2]
		}
	}
	return out
}

func luaString(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimSuffix(v, ",")
	if strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) && len(v) >= 2 {
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return strings.Trim(v, `"`)
	}
	return v
}

func luaText(v string) string {
	if m := homeTextRe.FindStringSubmatch(v); len(m) == 2 {
		return m[1]
	}
	return luaString(v)
}

func luaInt64(v string) int64 {
	v = strings.TrimSpace(v)
	v = strings.TrimSuffix(v, ",")
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return int64(f)
	}
	return 0
}
