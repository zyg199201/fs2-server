package fs2server

// summon_skill.go —— 灵兽技能库配置（数据驱动）。
//
// 数据源：embed/data/summon_skill_config.json
// 生成方式：fs2_emu_dev/tools/export_summon_skill_config.py
// （从客户端权威表 embed/info/info_skill_config_tmp.lua.dec 导出，可重复执行）。
// 本文件不再解析 lua —— 旧实现用正则读 lua 文本，并把「哪个技能属于哪个境界、
// 取哪一档、哪些种族可见」的规则写死在 Go 里，口径分散且无法调参。
//
// 客户端四个硬口径（改数据前先看这四条）：
//  1. net/summon.lua:116（**最容易漏的一层**，包在进面板之前先被加工）：
//     for i, skill_id in ipairs(skill_info.SkillLib) do
//         skill_info.SkillLib[i] = skill_id .. "1"      -- SkillLib 拼 "1"
//     end
//     tSkillList = skill_info.Skills                    -- Skills 不拼
//     tRaceSkillList = skill_info.TalentSkills          -- TalentSkills 不拼
//     → 所以三个数组形态**不能统一**：SkillLib 发 base、Skills/TalentSkills 发完整 id。
//     （2026-12-08 我把它们统一成完整 id，导致孔位全部未开启、既激活不了也取消不了，
//     详见设计文档 §11。）
//  2. data/summon_skill.lua + summon_skill_panel.lua:649：面板拿 tSkillLib 再
//     `string.sub(id, 1, -2)` 砍一位。与口径 1 的拼位**互逆**，得到的是服务端原值；
//     再用它查 base_id_to_jingjie → 查不到则孔位保持 lock=true（模板默认「未开启」）。
//     所以 SkillLib 里的每一项必须是**合法 base**。
//  3. summon_skill_panel.lua:524：元宝领悟确认框预览用
//     data.skill_config[base_id .. iJingjie]
//     → 激活出来的技能等级 = **灵兽当前境界所在的那一档**（policy.level_mode）。
//  4. summon_skill_panel.lua:1106：已激活栏 skill_level = 下发 id 的末尾位
//     → Skills 发哪一档，面板就显示几级（所以必须是完整 id，发 base 会被砍成
//     "61" 这种张冠李戴的值）。
//
// 三个概念别混：
//   jingjie（配置字段）= 技能的**解锁境界**，不是等级；
//   境界（灵兽 iJingjie）= 等级区间档位，与人物同一套标准（缘生≤20/旋照≤40/筑基≤60/开光≤90，
//                          见 SummonJingjieByGrade 与客户端 JINGJIE_LIST）；
//   levels 的键 = 技能等级档（完整 id 末尾位），面板显示的等级。
//
// 注意：战斗触发几率读的是 skills_data.json 的 effect_defs.chance_formula，
// 与下发 id 的等级位无关（同族各档的 effect_defs 目前内容相同）——所以取档
// 变化只影响面板显示，不影响战斗数值。数据里「低档条目挂着族最高档公式」的
// 存量问题（实测 92 条）另开一轮修，见设计文档 §10。

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"sync"
)

const (
	// summonSkillConfigPath 是配置在 embedAll 里的路径。
	summonSkillConfigPath = "embed/data/summon_skill_config.json"
	// summonSkillConfigVersion 是当前接受的配置版本。
	summonSkillConfigVersion = 1
)

// summonSkillVerCurrent 是技能形态版本号（设计文档 §6.3）。
// 旧存档没有 SkillVer 字段，读出来是零值 ≠ 当前版本 → 天然当"未迁移"标记，
// 不需要写迁移脚本。
//
// v1：把三数组统一成完整 id（事后证明 SkillLib 那一半是错的，见 v2）。
// v2：回退为「SkillLib=base、Skills/TalentSkills=完整 id」的正确口径。
// 凡跑过 v1 的存档，SkillLib 里已被写成完整 id，必须靠 v2 再迁一次归一，
// 否则那些孔位会一直「未开启」。将来口径再变只需把常量往上加。
const summonSkillVerCurrent uint32 = 2

// level_mode 取值。
const (
	summonLevelModeByJingjie = "by_jingjie" // 原版口径：取灵兽境界所在档
	summonLevelModeFirst     = "first"      // 重构前行为：取该族最小档（对照/回滚用）
)

// level_fallback 取值（境界那一档不存在时）。
const (
	summonFallbackMaxLEThenMin = "max_le_then_min" // 不超过境界的最高可用档，再退最小档
	summonFallbackMax          = "max"             // 该族最高档
	summonFallbackMin          = "min"             // 该族最小档
)

// SummonSkillEntry 一个技能族（base = 完整 id 去掉末尾等级位）。
type SummonSkillEntry struct {
	Base    string            `json:"base"`
	Name    string            `json:"name"`
	Class   uint32            `json:"class"`   // 0 公共 / 1..5 种族 / 99 特殊（客户端无种族名）
	Jingjie uint32            `json:"jingjie"` // 解锁境界，不是等级
	Levels  map[string]string `json:"levels"`  // 档号（字符串）-> 完整 id
}

// SummonSkillPolicy 取档与收录策略。
type SummonSkillPolicy struct {
	LevelMode          string `json:"level_mode"`
	LevelFallback      string `json:"level_fallback"`
	IncludeZeroJingjie bool   `json:"include_zero_jingjie"`
	IncludeClass99     bool   `json:"include_class_99"`
	MaxActiveSkills    int    `json:"max_active_skills"`
}

type summonSkillConfig struct {
	Version int `json:"version"`
	Meta    struct {
		Source      string `json:"source"`
		GeneratedBy string `json:"generated_by"`
		Note        string `json:"note"`
	} `json:"meta"`
	Policy    SummonSkillPolicy  `json:"policy"`
	RaceClass map[string]uint32  `json:"race_class"`
	Skills    []SummonSkillEntry `json:"skills"`

	// ---- 加载时构建的索引（字段名沿用重构前，enemy_skill.go 无需改动）----

	// common: 解锁境界 -> base 列表（class=0）
	common map[uint32][]string
	// race: class -> 解锁境界 -> base 列表
	race map[uint32]map[uint32][]string
	// full: base -> 默认档完整 id（= 该族最小档，等价重构前"lua 文本第一条"）。
	// boss 敌方技能（enemy_skill.go）与 SummonSkillFullID 用它；灵兽技能库
	// 按境界取档走 levelFor，不读这个字段。
	full   map[string]string
	levels map[string]map[uint32]string // base -> 档号 -> 完整 id
	// baseJingjie: base -> 解锁境界。兽笼开宠按「境界 ≤ 兽笼境界」过滤激活池。
	baseJingjie map[string]uint32
}

var (
	summonSkillOnce sync.Once
	summonSkillData summonSkillConfig
	summonSkillErr  error
)

func loadSummonSkills() {
	summonSkillData, summonSkillErr = loadSummonSkillConfigFromFS(embedAll)
}

// LoadSummonSkillConfig 返回已加载的技能库配置；加载失败返回 nil。
func LoadSummonSkillConfig() *summonSkillConfig {
	summonSkillOnce.Do(loadSummonSkills)
	if summonSkillErr != nil {
		return nil
	}
	return &summonSkillData
}

// MustLoadSummonSkillConfig 启动时强校验：配置缺失/非法直接退出进程，
// 不允许带着空技能库跑起来（玩家会看到孔位全部「未开启」且无任何提示）。
// 口径照 MustLoadXuanGuanConfig。
func MustLoadSummonSkillConfig() {
	summonSkillOnce.Do(loadSummonSkills)
	if summonSkillErr != nil {
		log.Fatalf("summon_skill: 配置加载失败: %v", summonSkillErr)
	}
}

func loadSummonSkillConfigFromFS(fsys fs.FS) (summonSkillConfig, error) {
	var cfg summonSkillConfig
	raw, err := fs.ReadFile(fsys, summonSkillConfigPath)
	if err != nil {
		return cfg, fmt.Errorf("读 %s: %w", summonSkillConfigPath, err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("解析 %s: %w", summonSkillConfigPath, err)
	}
	if err := cfg.normalizeAndValidate(); err != nil {
		return cfg, err
	}
	cfg.buildIndex()
	return cfg, nil
}

// normalizeAndValidate 补默认值并校验。策略字段缺失时回退到与重构前等价的默认值，
// 但非法值（拼错的 mode）一律拒绝——静默回退会让口径变成"谁也不知道现在是哪种"。
func (c *summonSkillConfig) normalizeAndValidate() error {
	if c.Version != summonSkillConfigVersion {
		return fmt.Errorf("summon_skill_config version=%d，期望 %d", c.Version, summonSkillConfigVersion)
	}
	if len(c.Skills) == 0 {
		return fmt.Errorf("summon_skill_config skills 为空")
	}
	if c.Policy.LevelMode == "" {
		c.Policy.LevelMode = summonLevelModeByJingjie
	}
	if c.Policy.LevelFallback == "" {
		c.Policy.LevelFallback = summonFallbackMaxLEThenMin
	}
	if c.Policy.MaxActiveSkills <= 0 {
		c.Policy.MaxActiveSkills = 5
	}
	switch c.Policy.LevelMode {
	case summonLevelModeByJingjie, summonLevelModeFirst:
	default:
		return fmt.Errorf("policy.level_mode=%q 非法（可用：by_jingjie / first）", c.Policy.LevelMode)
	}
	switch c.Policy.LevelFallback {
	case summonFallbackMaxLEThenMin, summonFallbackMax, summonFallbackMin:
	default:
		return fmt.Errorf("policy.level_fallback=%q 非法（可用：max_le_then_min / max / min）", c.Policy.LevelFallback)
	}
	if c.RaceClass == nil {
		return fmt.Errorf("race_class 缺失（灵兽种族名 -> class 的映射）")
	}
	for _, e := range c.Skills {
		if e.Base == "" {
			return fmt.Errorf("存在 base 为空的技能条目")
		}
		if len(e.Levels) == 0 {
			return fmt.Errorf("技能族 %s（%s）levels 为空", e.Base, e.Name)
		}
		if e.Class > 99 {
			return fmt.Errorf("技能族 %s class=%d 越界", e.Base, e.Class)
		}
		for lvStr, full := range e.Levels {
			lv, err := strconv.ParseUint(lvStr, 10, 32)
			if err != nil {
				return fmt.Errorf("技能族 %s 的档号 %q 不是数字", e.Base, lvStr)
			}
			if lv == 0 {
				return fmt.Errorf("技能族 %s 出现 0 档（等级档从 1 起）", e.Base)
			}
			// 结构自洽：完整 id 砍掉末位必须等于 base（客户端就是这么还原的）。
			if len(full) < 2 || full[:len(full)-1] != e.Base {
				return fmt.Errorf("技能族 %s 的档位 %d 指向 %q，砍位后不等于 base", e.Base, lv, full)
			}
			if full[len(full)-1:] != lvStr {
				return fmt.Errorf("技能族 %s 的档位 %d 指向 %q，末尾等级位与档号不符", e.Base, lv, full)
			}
		}
	}
	return nil
}

// buildIndex 构建 common/race/full/levels 索引。
// 收录范围由 policy 决定；默认（两个 include 开关都关）与重构前逐条等价：
// jingjie=0 的族取不到、class=99 的族丢弃。
func (c *summonSkillConfig) buildIndex() {
	c.common = map[uint32][]string{}
	c.race = map[uint32]map[uint32][]string{}
	c.full = map[string]string{}
	c.levels = map[string]map[uint32]string{}
	c.baseJingjie = map[string]uint32{}

	for _, e := range c.Skills {
		if e.Jingjie == 0 && !c.Policy.IncludeZeroJingjie {
			// 与重构前一致：SummonSkillSet 只遍历 j=1..jingjie，0 境技能取不到。
			continue
		}
		if e.Class == 99 && !c.Policy.IncludeClass99 {
			continue // 与重构前一致：旧代码 `cl >= 1 && cl <= 5` 把 99 丢掉
		}

		lvs := make(map[uint32]string, len(e.Levels))
		for lvStr, full := range e.Levels {
			lv, _ := strconv.ParseUint(lvStr, 10, 32)
			lvs[uint32(lv)] = full
		}
		c.levels[e.Base] = lvs
		c.baseJingjie[e.Base] = e.Jingjie
		// 默认档 = 最小档（重构前是"lua 文本第一条"，文本按档号升序写，二者一致）。
		c.full[e.Base] = lvs[minLevel(lvs)]

		switch {
		case e.Class == 0:
			c.common[e.Jingjie] = append(c.common[e.Jingjie], e.Base)
		case e.Class >= 1 && e.Class <= 5:
			if c.race[e.Class] == nil {
				c.race[e.Class] = map[uint32][]string{}
			}
			c.race[e.Class][e.Jingjie] = append(c.race[e.Class][e.Jingjie], e.Base)
		default:
			// class=99 且开关打开：客户端没有种族名，按公共技能收录（所有灵兽可见）。
			c.common[e.Jingjie] = append(c.common[e.Jingjie], e.Base)
		}
	}
}

func minLevel(lvs map[uint32]string) uint32 {
	out := ^uint32(0)
	for k := range lvs {
		if k < out {
			out = k
		}
	}
	if out == ^uint32(0) {
		return 0
	}
	return out
}

func maxLevel(lvs map[uint32]string) uint32 {
	out := uint32(0)
	for k := range lvs {
		if k > out {
			out = k
		}
	}
	return out
}

// levelFor 按 policy 取某技能族在给定灵兽境界下应下发的完整 id。
// by_jingjie 直接取「境界那一档」（客户端领悟预览就是这么拼的）；该档不存在
// 时按 level_fallback 回退。返回空串表示该族不可用。
func (c *summonSkillConfig) levelFor(base string, jingjie uint32) string {
	lvs := c.levels[base]
	if len(lvs) == 0 {
		return ""
	}
	if c.Policy.LevelMode == summonLevelModeFirst {
		return lvs[minLevel(lvs)]
	}
	if full, ok := lvs[jingjie]; ok {
		return full
	}
	switch c.Policy.LevelFallback {
	case summonFallbackMax:
		return lvs[maxLevel(lvs)]
	case summonFallbackMin:
		return lvs[minLevel(lvs)]
	default: // max_le_then_min
		best := uint32(0)
		found := false
		for k := range lvs {
			if k <= jingjie && (!found || k > best) {
				best, found = k, true
			}
		}
		if found {
			return lvs[best]
		}
		return lvs[minLevel(lvs)]
	}
}

// summonRaceClass 种族名 → class。初值与客户端 summon_skill.lua 的 to_str_class 同序，
// 配置加载成功后会被配置里的 race_class 覆盖（数据为准，代码值只是兜底）。
var summonRaceClass = map[string]uint32{"仙灵": 1, "精怪": 2, "魔": 3, "魂": 4, "异物": 5}

// SummonSkillSet 按 typeid + 境界生成三个技能数组（已去重，主动最多 max_active_skills 个）：
//
//	lib      = 技能库，**base**（客户端 net/summon.lua:116 会给它拼 "1"）
//	skills   = 已激活/可放，**完整 id**，档位按配置 policy 取（默认 by_jingjie）
//	talents  = 专精栏，**完整 id**
//
// 两个要点（详见文件头注释第 1/2 条与设计文档 §11）：
//   - 形态不能统一：客户端对 SkillLib 拼位、对 Skills/TalentSkills 不拼，
//     拼位与面板砍位互逆，所以 SkillLib 必须是合法 base；
//   - 档位跟灵兽境界走（base .. iJingjie，缺档回退），与客户端元宝领悟预览同一口径。
//
// 旧存档里形态不对的部分由 migrateSummonSkillVer 在 Normalize 里一次性转正。
func SummonSkillSet(typeID, jingjie uint32) (skills, lib, talents []string) {
	active, lib, talents, maxActive := summonSkillCollect(typeID, jingjie)
	if len(active) > maxActive {
		active = active[:maxActive]
	}
	return active, lib, talents
}

// SummonSkillSetRandom 按兽笼开宠规则生成技能（2026-12-10 用户澄清）：
//   - "点亮" = 上方公共/专精技能列表里已学会（SkillLib），学会不等于可使用；
//   - 点亮只从「解锁境界 ≤ skillCap（兽笼境界）」的技能里随机选，数量 ≤ 可点亮总数 50%；
//   - 下方技能孔（Skills）与专精栏（TalentSkills）初始为空——玩家按境界/品质
//     自行把已点亮技能拖入孔位后才生效（主动战斗可用、被动/专精面板生效、
//     涅槃技能需精良/珍稀品质）。
//
// 例：旋照(2)兽笼只会点亮缘生/旋照技能，绝不会出现筑基技能；
// 筑基(3)兽笼可以随机点亮缘生/旋照/筑基技能。
func SummonSkillSetRandom(typeID, skillCap uint32) (skills, lib, talents []string) {
	if skillCap == 0 {
		skillCap = 1
	}
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		log.Printf("summon_skill: 配置不可用，返回空技能库: %v", summonSkillErr)
		return nil, nil, nil
	}
	// 只收集「当前境界可点亮」的技能 base（公共 + 种族/专精）。
	_, litPool, _, _ := summonSkillCollect(typeID, skillCap)
	if len(litPool) == 0 {
		return nil, nil, nil
	}
	// 按解锁境界分组：每个境界至少点亮 1 个，客户端才会解锁该境界的技能孔。
	// 纯随机可能一个高境界技能都点不到，面板孔位只开到低境界
	//（2026-12-11 用户报告"灵虚境界只有旋照技能分类"）。
	groups := map[uint32][]string{}
	for _, base := range litPool {
		groups[cfg.baseJingjie[base]] = append(groups[cfg.baseJingjie[base]], base)
	}
	n := len(litPool) / 2
	if n == 0 {
		n = 1 // 至少点亮 1 个，避免开出的灵兽上方列表全黑
	}
	if n > len(litPool) {
		n = len(litPool)
	}
	picked := make([]string, 0, n)
	selected := map[string]bool{}
	// 先每个有技能的境界保底 1 个。
	for jj := uint32(1); jj <= skillCap && len(picked) < n; jj++ {
		g := groups[jj]
		if len(g) == 0 {
			continue
		}
		rand.Shuffle(len(g), func(i, j int) { g[i], g[j] = g[j], g[i] })
		picked = append(picked, g[0])
		selected[g[0]] = true
	}
	// 剩余名额从全部未选技能里随机补足。
	rest := make([]string, 0, len(litPool))
	for _, base := range litPool {
		if !selected[base] {
			rest = append(rest, base)
		}
	}
	rand.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	for _, base := range rest {
		if len(picked) >= n {
			break
		}
		picked = append(picked, base)
	}
	rand.Shuffle(len(picked), func(i, j int) { picked[i], picked[j] = picked[j], picked[i] })
	// 点亮 ≠ 装孔：Skills/TalentSkills 留空，由玩家自行放入。
	return nil, picked, nil
}

// SummonSkillJingjie 返回技能 base 的解锁境界（客户端技能孔位按它解锁）。
func SummonSkillJingjie(base string) (uint32, bool) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return 0, false
	}
	jj, ok := cfg.baseJingjie[base]
	return jj, ok
}

// summonSkillCollect 收集境界 ≤ jingjie 的全部主动技能（active 不截断，由调用方
// 决定激活数）与技能库（lib/talents）。
func summonSkillCollect(typeID, jingjie uint32) (active, lib, talents []string, maxActive int) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		log.Printf("summon_skill: 配置不可用，返回空技能库: %v", summonSkillErr)
		return nil, nil, nil, 0
	}
	prop := SummonProp(typeID)
	if jingjie == 0 {
		jingjie = prop.Jingjie
	}
	if jingjie == 0 {
		jingjie = 1
	}
	seen := map[string]bool{}
	data, _ := LoadSkillData()
	maxActive = cfg.Policy.MaxActiveSkills

	take := func(base string) {
		if seen[base] {
			return
		}
		seen[base] = true
		full := cfg.levelFor(base, jingjie)
		if full == "" {
			return // 配置里该族没有可用档：宁可不发，也不发一个客户端解析不了的值
		}
		// SkillLib 发 **base**：客户端 net/summon.lua:116 收到后会给每一项
		// 追加 "1"，面板再 string.sub(id,1,-2) 砍位还原 base 去查境界表。
		// 发完整 id 会被拼成 "61831"、砍位得 "6183"、查表失败 → 孔位全部
		// 「未开启」（2026-12-08 我误改后引发的回归，已回退）。
		lib = append(lib, base)
		if data != nil {
			if s, _ := summonSkillDataLookup(data, full); s != nil && s.Passive {
				// 纯被动只进技能库/专精栏，不进"可使用"列表
				talents = append(talents, full)
				return
			}
		}
		active = append(active, full)
		talents = append(talents, full)
	}

	cls := summonRaceClass[prop.Race]
	if cfg.RaceClass != nil {
		if v, ok := cfg.RaceClass[prop.Race]; ok {
			cls = v
		}
	}
	startJ := uint32(1)
	if cfg.Policy.IncludeZeroJingjie {
		startJ = 0
	}
	if cls != 0 {
		for j := startJ; j <= jingjie; j++ {
			for _, b := range cfg.race[cls][j] {
				take(b)
			}
		}
	}
	for j := startJ; j <= jingjie; j++ {
		for _, b := range cfg.common[j] {
			take(b)
		}
	}
	return active, lib, talents, maxActive
}

// SummonSkillFullID 返回某 base 的**默认档**完整 id（该族最小档）。
// 用于 boss 敌方技能与"没有境界上下文"的归一场景。
//
// **注意反方向不成立**：传入已经是完整 id（"391"）时查不到（key 是 base），
// 调用方必须先认完整 id、再当 base 查映射，否则会把正确数据判成脏值。
func SummonSkillFullID(base string) (string, bool) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return "", false
	}
	full, ok := cfg.full[base]
	return full, ok
}

// SummonSkillFullIDAt 按**灵兽境界**取档（policy 生效），与 SummonSkillSet 同口径。
// 迁移旧存档、465 激活归一这类"知道这只宠几境"的场景必须用它，
// 否则会把老档的 base 一律转成最小档，面板等级显示得比客户端预览低。
func SummonSkillFullIDAt(base string, jingjie uint32) (string, bool) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return "", false
	}
	full := cfg.levelFor(base, jingjie)
	if full == "" {
		return "", false
	}
	return full, true
}

// SummonSkillBasesForTest 暴露已收录的 base 列表（排序后），供等价性断言使用。
func SummonSkillBasesForTest() []string {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return nil
	}
	out := make([]string, 0, len(cfg.levels))
	for b := range cfg.levels {
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}

// migrateSummonSkillVer 把旧存档（SkillVer != 当前版本）的技能形态一次性转正：
// 按当前境界重算 SkillLib/TalentSkills 为完整 id，并尽量保留已激活的 Skills。
//
// 落点在 state.go 的 Normalize（照 TalentInit 先例独立分支），**不能只挂在
// ApplySummonGrowth 里**：那道门是 `Att==0 || Resid==0 || Name=="" ||
// len(SkillLib)==0`，而待迁移的老存档恰恰字段齐全、SkillLib 非空（旧 base 形态），
// 根本进不了门，等于一次都不执行。
//
// 已激活 Skills 的归一顺序（缺一不可）：
//  1. 元素已在新库（完整 id）里 → 原样保留；
//  2. 否则当 base 按该宠境界查档，映射结果在新库里 → 换成完整 id 保留；
//  3. 其余丢弃并记日志（境界套装之外的融合/领悟技能、映射不到的脏值）。
//
// 第 1 步不是优化：省略它会让 "391"（465 修复后写入的正确形态）在第 2 步查不到
// 而被误判成脏值丢弃——玩家花过的元宝不该因为修 bug 蒸发。
//
// 返回是否发生了改动（幂等：已是当前版本直接返回 false，不动任何数据）。
func migrateSummonSkillVer(s *SummonInstance) bool {
	if s == nil || s.SkillVer == summonSkillVerCurrent {
		return false
	}
	lib, talents := SummonSkillLibAndTalents(s.TypeID, s.Jingjie)
	// lib 是 **base** 列表（SkillLib 的正确形态）。
	inBase := make(map[string]bool, len(lib))
	for _, b := range lib {
		inBase[b] = true
	}
	kept := make([]string, 0, len(s.Skills))
	for _, old := range s.Skills {
		if old == "" {
			continue
		}
		// Skills 里的旧值可能是 base（"618"）也可能是完整 id（"6183"），
		// 先还原成 base 再判：能映射到当前境界档就保留为完整 id。
		b := old
		if !inBase[b] {
			b = baseOfSkillID(old)
		}
		if !inBase[b] {
			// 3) 保留不了：明确记下来，别静默吃玩家的技能
			log.Printf("summon: 迁移丢弃已激活技能 summon_id=%d typeid=%d skill=%q（不在境界 %d 套装内）",
				s.SummonID, s.TypeID, old, s.Jingjie)
			continue
		}
		full, ok := SummonSkillFullIDAt(b, s.Jingjie)
		if !ok {
			log.Printf("summon: 迁移丢弃已激活技能 summon_id=%d base=%q 取档失败（境界 %d）",
				s.SummonID, b, s.Jingjie)
			continue
		}
		kept = append(kept, full)
	}
	s.SkillLib, s.TalentSkills, s.Skills = lib, talents, kept
	s.SkillVer = summonSkillVerCurrent
	log.Printf("summon: 技能形态迁移 summon_id=%d typeid=%d jj=%d 库(base)=%d 专精=%d 已激活=%d",
		s.SummonID, s.TypeID, s.Jingjie, len(s.SkillLib), len(s.TalentSkills), len(s.Skills))
	return true
}

// baseOfSkillID 复刻客户端 string.sub(skill_id, 1, -2)：去掉末尾等级档还原 base。
// 长度不足 2 时返回空串（客户端同样会得到空串，查表必然失败）。
func baseOfSkillID(id string) string {
	if len(id) < 2 {
		return ""
	}
	return id[:len(id)-1]
}

// SummonSkillLibAndTalents 返回技能库（base 列表）与专精栏（完整 id）。
// 迁移与测试用它避开 Skills 那一层。
func SummonSkillLibAndTalents(typeID, jingjie uint32) (lib, talents []string) {
	_, lib, talents = SummonSkillSet(typeID, jingjie)
	return lib, talents
}

// ApplySummonGrowth 已迁移到 summon_growth.go（P1：属性改由实例资质驱动）。
