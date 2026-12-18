package fs2server

// summon_skill.go —— 灵兽技能库配置（数据驱动）。
//
// 数据源：embed/data/summon_skill_config.json
// 生成方式：fs2_emu_dev/tools/export_summon_skill_config.py
// （从客户端权威正表 embed/info/info_skill_config.lua.dec 导出，可重复执行）。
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
// 注意：战斗触发几率读的是 skills_data.json 的 effect_defs.*_formula，
// 每个「族-档」条目都必须与本档 desc 的 #f[...] 载荷一致。2026-12-14 已逐档
// 重建/校正（此前有 92 条几率公式 + 大量数值常量挂的是族内最高档公式，取档
// 变化会实际改变伤害与触发率），并补回 50 族缺失的 1-4 档共 200 条。
// 校验脚本见 tmp/petfix/，守卫测试见 xk_pet_data_guard_test.go。
//
// jingjie=0 的族（种族天生技 / 收集类被动 / 技能书）默认不下发：客户端 desc
// 把它们写成「神兽天生技能」「已收集技能数量达到 N 个」，归属体系尚未拍板。
// 需要单独放开某些 jingjie=0 族时，在 policy.include_bases 里列 base，例如
// 9 个种族天生技：611 下凡 / 950 天神下凡 / 312 直取要害 / 920 地涌金莲 /
// 461 梦魇 / 940 灵魂颤抖 / 164 血魔之躯 / 930 天魔附体 / 761 傀儡。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"io/fs"
	"log"
	"math/rand"
	"strconv"
	"sync"
)

const (
	// summonSkillConfigPath 是配置在 assets.EmbedAll 里的路径。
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
// v3：修正「魂/魔」专精池错配的存量存档——v2 及更早生成的灵兽，种族技能是另一族的
// （旧 race_class 把魂=4/魔=3 写反），v3 把错族 base 换成同境界本族 base，其余不动。
// v4：天生技改为「常驻生效、不占技能孔位」——Skills 里剔除出生技（神兽的主动版也在
// 种族技能栏而不占 5 孔），战斗/面板统一走 SummonEffectiveSkills（Skills + 天生技）。
// 存量存档必须重发一次，否则神兽存档里 950x 仍占着孔位、普通灵兽的被动天生技不生效。
// v5：天生技族（客户端 jingjie=0 的 611/312/461/164/761/950/920/930/940/960）
// 从 SkillLib 里剔除、只进专精栏。v4 把它们塞进了技能库，客户端 _listener_lib 用 0
// 索引境界框得到 nil → check_frame 抛错 → 整个 set_target 中断 → 面板孔位全「未开启」
// （2026-12-14 真机，日志 fslog-0.txt:677）。
// v6：神兽（info_supper_summon 无 race 字段）的专精池按「神兽天生技族的 class」兜底，
// 与同族普通灵兽共用 pool；同时天生技族不再从 race[cls][0] 桶里重复取（否则神兽会
// 同时拿到 6111 基础版与 9501 神兽版，违反「替代而非叠加」）。
// 凡跑过 v1 的存档，SkillLib 里已被写成完整 id，必须靠 v2 再迁一次归一，
// 否则那些孔位会一直「未开启」。将来口径再变只需把常量往上加。
const summonSkillVerCurrent uint32 = 6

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
	// IncludeBases 逐个放开 jingjie=0 的技能族（与 include_zero_jingjie 是
	// 「全放」和「点名放」两种口径）。这里只列**出生技能（基础版）**：
	// 611 下凡 / 312 直取要害 / 461 梦魇 / 164 血魔之躯 / 761 傀儡，客户端
	// type 字段是「天生技能，被动技能」，该种族所有灵兽都有。
	IncludeBases []string `json:"include_bases"`
	// SupperBases 神兽专属出生技能：神兽 typeid -> base。客户端 type 字段是
	// 「神兽天生技能」，只有 5 只神兽有（950 天神下凡 / 920 地涌金莲 /
	// 930 天魔附体 / 940 灵魂颤抖 / 960 生死劫），并且**替代**同族基础版
	// （客户端 supper_summon_panel 直接把 race_skill_base_id 摆进种族技能栏）。
	SupperBases map[string]string `json:"supper_bases"`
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
	// zeroAllow: policy.include_bases 点名的 jingjie=0 族（base 为键）。
	zeroAllow map[string]bool
	// baseClass: base -> class（天生技族归属哪个种族要用它过滤）。
	baseClass map[string]uint32
}

var (
	summonSkillOnce sync.Once
	summonSkillData summonSkillConfig
	summonSkillErr  error
)

func loadSummonSkills() {
	summonSkillData, summonSkillErr = loadSummonSkillConfigFromFS(assets.EmbedAll)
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
// 口径照 dungeoncfg.MustLoadXuanGuanConfig。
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
	for _, b := range c.Policy.IncludeBases {
		found := false
		for _, e := range c.Skills {
			if e.Base == b {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("policy.include_bases 里的 %q 不在 skills 列表", b)
		}
	}
	for tid, b := range c.Policy.SupperBases {
		if _, err := strconv.ParseUint(tid, 10, 32); err != nil {
			return fmt.Errorf("policy.supper_bases 的键 %q 不是 typeid", tid)
		}
		found := false
		for _, e := range c.Skills {
			if e.Base == b {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("policy.supper_bases 里的 %q 不在 skills 列表（typeid %s）", b, tid)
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
	c.zeroAllow = map[string]bool{}
	for _, b := range c.Policy.IncludeBases {
		c.zeroAllow[b] = true
	}
	// 神兽出生技也不进公共点亮池，但必须进索引（按 typeid 取档用）；
	// 它们不挂进 race/common 桶，只在 SummonSkillSet 里按 typeid 定向下发。
	supperOnly := map[string]bool{}
	for _, b := range c.Policy.SupperBases {
		c.zeroAllow[b] = true
		supperOnly[b] = true
	}
	c.baseClass = map[string]uint32{}

	for _, e := range c.Skills {
		if e.Jingjie == 0 && !c.Policy.IncludeZeroJingjie && !c.zeroAllow[e.Base] {
			// 默认与重构前一致：SummonSkillSet 只遍历 j=1..jingjie，0 境技能取不到。
			// 需要放开的族在 policy.include_bases 里点名。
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
		c.baseClass[e.Base] = e.Class
		// 默认档 = 最小档（重构前是"lua 文本第一条"，文本按档号升序写，二者一致）。
		c.full[e.Base] = lvs[minLevel(lvs)]

		if supperOnly[e.Base] && !inList(c.Policy.IncludeBases, e.Base) {
			// 只给神兽的出生技：不挂桶，避免被打进「专精」点亮池发给普通灵兽。
			continue
		}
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

// inList 判断 base 是否在列表里（policy 白名单只有个位数，线性扫足够）。
func inList(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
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

// summonRaceClass 种族名 → class。与客户端 _offline/exported/data/summon_skill.lua.dec
// 的 `to_str_class = {仙灵, 精怪, 魂, 魔, 异物}`（1..5）严格一致：
// **魂=3、魔=4**（2026-12-14 修：此前误写成魔3/魂4，导致魔族与魂族技能池互换）。
// 配置加载成功后会被配置里的 race_class 覆盖（数据为准，代码值只是兜底）。
var summonRaceClass = map[string]uint32{"仙灵": 1, "精怪": 2, "魂": 3, "魔": 4, "异物": 5}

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

// SummonSkillSetRandom 按兽笼/蛋开宠规则生成点亮技能（用户口径 2026-12-13）：
//   - "点亮" = 上方公共/专精技能列表里已学会（SkillLib），学会不等于可使用；
//   - 点亮范围 = 「解锁境界 ≤ skillCap（灵兽自身图鉴境界）」的技能，
//     超过该境界的技能一律不点亮（客户端页签显隐 = max(灵兽境界, 点亮最高境界)，
//     所以点亮高境界技能会让面板多出本不该有的境界页签）；
//   - 点亮数量 ≤ 可激活总数 50%，且**不超过 6 个**；每个有技能的境界保底 1 个，
//     「公共技能」与「专精技能（种族）」两类也各保底 1 个；
//   - 技能孔（Skills）由调用方按**已解锁孔位**填充，见 SummonSkillActivateOnOpen。
func SummonSkillSetRandom(typeID, skillCap uint32) (skills, lib, talents []string) {
	if skillCap == 0 {
		skillCap = 1
	}
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		log.Printf("summon_skill: 配置不可用，返回空技能库: %v", summonSkillErr)
		return nil, nil, nil
	}
	// 只收集「境界 ≤ 灵兽境界」的可点亮技能（公共 + 种族/专精）。
	_, litPool, _, _ := summonSkillCollect(typeID, skillCap)
	// 出生技能不算「可点亮」：它是每只灵兽必带的，从池里剔掉，下面单独 seeding。
	sigBases := cfg.signatureBases(typeID)
	if len(sigBases) > 0 {
		sigSet := make(map[string]bool, len(sigBases))
		for _, b := range sigBases {
			sigSet[b] = true
		}
		kept := make([]string, 0, len(litPool))
		for _, b := range litPool {
			if !sigSet[b] {
				kept = append(kept, b)
			}
		}
		litPool = kept
	}
	if len(litPool) == 0 {
		return nil, nil, nil
	}
	// 按解锁境界分组：每个境界至少点亮 1 个，客户端才会解锁该境界的技能孔。
	groups := map[uint32][]string{}
	for _, base := range litPool {
		groups[cfg.baseJingjie[base]] = append(groups[cfg.baseJingjie[base]], base)
	}
	// 客户端兽笼预览「公共技能」「专精技能」各只有 3 格（9 格满配口径）：
	// 点亮必须分区限量，否则会出现"预览只画 3 个、开笼后多出 1 个"的错位。
	const maxPerZone = 3
	// 「公共技能」与「专精技能（种族）」分区：客户端 summon_egg_panel.set_info
	// 用 data.race_skill_list[race] 把 SkillLib 拆成两区展示，每区只有 3 格，
	// 所以两侧都要限量，且两侧都要保底 1 个。
	racePool, commonPool := summonSkillSplitRacePool(cfg, typeID, skillCap, litPool)
	// 用户口径 2026-12-13（修正版）：公共 ≤3、专精 ≤3 是**上限**而不是配额，
	// 点亮总数在 1..(两区容量之和) 之间随机 —— 不能每只灵兽都恰好 3+3，
	// 否则同境界的灵兽点亮列表长度完全一致，缺少随机感。
	zoneCap := func(pool []string) int {
		if len(pool) > maxPerZone {
			return maxPerZone
		}
		return len(pool)
	}
	maxTotal := zoneCap(racePool) + zoneCap(commonPool)
	if maxTotal < 1 {
		maxTotal = 1 // 至少点亮 1 个，避免开出的灵兽上方列表全黑
	}
	if maxTotal > len(litPool) {
		maxTotal = len(litPool)
	}
	n := 1 + rand.Intn(maxTotal)               // 1..maxTotal 均匀
	zone := make(map[string]int, len(litPool)) // 1 = 专精/种族，0 = 公共
	for _, base := range racePool {
		zone[base] = 1
	}
	picked := make([]string, 0, n)
	selected := map[string]bool{}
	zoneCount := map[int]int{}
	add := func(base string) bool {
		if base == "" || selected[base] {
			return false
		}
		z := zone[base]
		if zoneCount[z] >= maxPerZone {
			return false
		}
		selected[base] = true
		zoneCount[z]++
		picked = append(picked, base)
		return true
	}
	// 种族天生技（policy.include_bases 点名的 jingjie=0 族）：**不进 SkillLib**。
	// 客户端对这些族给的境界是 0，SkillLib 里出现会让面板取到 nil 境界框并抛错
	// （详见 summonSkillCollect 里 take() 的注释）。天生技常驻生效，由
	// SummonEffectiveSkills / SummonBirthSkills 追加，不参与「点亮」抽签。
	sig := map[string]bool{}
	for _, base := range cfg.signatureBases(typeID) {
		sig[base] = true
	}
	// 天生技预占格子后仍要保「专精/公共两区都有」：缺几个区就补几个名额
	// （上限是两区容量之和，不突破客户端 3+3 的展示上限）。
	need := 0
	if zoneCount[0] == 0 && len(commonPool) > 0 {
		need++
	}
	if zoneCount[1] == 0 && len(racePool) > 0 {
		need++
	}
	if n < len(picked)+need {
		n = len(picked) + need
		if n > maxTotal {
			n = maxTotal
		}
	}
	// 主动技能集合：纯被动只进技能库、不占孔位（见 SummonSkillActivateOnOpen），
	// 若点亮全是被动，开出来的灵兽「现有技能」三格全空、战斗里一个技能都放不出。
	// 所以最后用一个主动技替换掉一个被动技（不增加数量，见下方 replace 逻辑）。
	// 注意：被动标记走 summonSkillPassiveMap() 的进程级缓存 —— LoadSkillData()
	// 每次都会重读+全量解析 skills_data.json（ms 级），开笼路径不能反复调。
	passive := summonSkillPassiveMap()
	activeSet := make(map[string]bool, len(litPool))
	for _, base := range litPool {
		if !passive[base] {
			activeSet[base] = true
		}
	}
	// 再给「专精」「公共」两类各保底 1 个（名额 ≥2 且两区都有池时），
	// 否则会出现"专精 3 格整片空白"这种观感问题。名额只有 1 个时随机挑一区，
	// 避免永远偏向专精。这里是两区覆盖率的关键，所以排在境界保底之前。
	order := []int{0, 1}
	if rand.Intn(2) == 0 {
		order = []int{1, 0}
	}
	for _, z := range order {
		if len(picked) >= n {
			break
		}
		if zoneCount[z] > 0 {
			continue
		}
		pool := commonPool
		if z == 1 {
			pool = racePool
		}
		if len(pool) == 0 {
			continue
		}
		rand.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
		for _, base := range pool {
			if add(base) {
				break
			}
		}
	}
	// 再按境界从低到高保底：每个有技能的境界尽量点到 1 个（不超过随机出的总数）。
	for jj := uint32(1); jj <= skillCap && len(picked) < n; jj++ {
		g := groups[jj]
		if len(g) == 0 {
			continue
		}
		rand.Shuffle(len(g), func(i, j int) { g[i], g[j] = g[j], g[i] })
		for _, base := range g {
			if add(base) {
				break
			}
		}
	}
	// 剩余名额从全部未选技能里随机补足（仍受分区上限约束）。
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
		add(base)
	}
	// 保底至少 1 个主动技能：用主动技**原地替换**一个被动技（数量不变），
	// 优先在同区内替换，靠分区上限挡住时再跨区替换。
	if len(activeSet) > 0 {
		hasActive := false
		for _, base := range picked {
			if activeSet[base] {
				hasActive = true
				break
			}
		}
		if !hasActive {
			cands := make([]string, 0, len(activeSet))
			for _, base := range litPool {
				if activeSet[base] && !selected[base] {
					cands = append(cands, base)
				}
			}
			rand.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
			for _, cand := range cands {
				cz := zone[cand]
				done := false
				// 第一轮只换同区，第二轮不限区（换完 zoneCount 仍然合法）。
				for pass := 0; pass < 2 && !done; pass++ {
					for i, old := range picked {
						if activeSet[old] || sig[old] {
							continue // 天生技不参与「补主动」替换，必得就是必得
						}
						if pass == 0 && zone[old] != cz {
							continue
						}
						newCount := zoneCount[cz]
						if zone[old] != cz {
							newCount++
						}
						if newCount > maxPerZone {
							continue
						}
						zoneCount[zone[old]]--
						zoneCount[cz]++
						selected[cand] = true
						delete(selected, old)
						picked[i] = cand
						done = true
						break
					}
				}
				if done {
					break
				}
			}
		}
	}
	// 跨区补主动可能把某一区换空（面板上整片空白）：名额还有余量时从空区补 1 个回来。
	for z := 0; z <= 1; z++ {
		if zoneCount[z] > 0 || len(picked) >= maxTotal {
			continue
		}
		pool := commonPool
		if z == 1 {
			pool = racePool
		}
		for _, base := range pool {
			if add(base) {
				break
			}
		}
	}
	rand.Shuffle(len(picked), func(i, j int) { picked[i], picked[j] = picked[j], picked[i] })
	// 点亮 ≠ 装孔：Skills/TalentSkills 留空，由玩家自行放入。
	return nil, picked, nil
}

var (
	summonSkillPassiveOnce sync.Once
	summonSkillPassiveIdx  map[string]bool
)

// summonSkillPassiveMap 返回 base -> 是否「纯被动」技能的进程级索引。
//
// LoadSkillData() 每次调用都会重新读文件并全量解析 skills_data.json（毫秒级、
// 还会重复分配内存），而开笼 / 预览是高频路径，逐只调用会把服务端拖慢。
// 技能表是 embed 进去的、运行期不会变，所以这里只解析一次。
func summonSkillPassiveMap() map[string]bool {
	summonSkillPassiveOnce.Do(func() {
		summonSkillPassiveIdx = map[string]bool{}
		data, err := skillpkg.LoadSkillData()
		if err != nil || data == nil {
			log.Printf("summon_skill: 读取 skills_data 失败，被动标记不可用: %v", err)
			return
		}
		cfg := LoadSummonSkillConfig()
		if cfg == nil {
			return
		}
		for base, jj := range cfg.baseJingjie {
			full, ok := SummonSkillFullIDAt(base, jj)
			for j := uint32(1); !ok && j <= 5; j++ {
				full, ok = SummonSkillFullIDAt(base, j)
			}
			if !ok {
				continue
			}
			if s, _ := summonSkillDataLookup(data, full); s != nil && s.Passive {
				summonSkillPassiveIdx[base] = true
			}
		}
	})
	return summonSkillPassiveIdx
}

// summonSkillSplitRacePool 把可点亮池按「专精（种族）/公共」拆开。
// 客户端按 data.race_skill_list[race] 判断一个 base 属于哪个区，这里用同一份
// 配置索引：cfg.race[class][境界] 收录的就是种族技能。
func summonSkillSplitRacePool(cfg *summonSkillConfig, typeID, skillCap uint32, litPool []string) (racePool, commonPool []string) {
	if cfg == nil {
		return nil, litPool
	}
	prop := summonpkg.SummonProp(typeID)
	cls := summonRaceClass[prop.Race]
	if cfg.RaceClass != nil {
		if v, ok := cfg.RaceClass[prop.Race]; ok {
			cls = v
		}
	}
	raceSet := map[string]bool{}
	if cls != 0 {
		// j=0 桶里只有 policy.include_bases 点名的种族天生技（其余 jingjie=0 族
		// 在 buildIndex 就被丢掉了），它们按客户端 race_skill_list 也属「专精」区。
		for j := uint32(0); j <= skillCap; j++ {
			for _, b := range cfg.race[cls][j] {
				raceSet[b] = true
			}
		}
	}
	for _, base := range litPool {
		if raceSet[base] {
			racePool = append(racePool, base)
		} else {
			commonPool = append(commonPool, base)
		}
	}
	return racePool, commonPool
}

// summonRaceCLS 返回 typeID 所属种族的 class（配置 race_class 优先，代码表兜底）。
func (c *summonSkillConfig) summonRaceCLS(typeID uint32) uint32 {
	prop := summonpkg.SummonProp(typeID)
	cls := summonRaceClass[prop.Race]
	if c.RaceClass != nil {
		if v, ok := c.RaceClass[prop.Race]; ok {
			cls = v
		}
	}
	return cls
}

// signatureBases 返回该 typeID 的「出生技能」base：
//   - 神兽（policy.supper_bases 里有 typeid）→ 神兽版出生技（替代基础版）；
//   - 其他灵兽 → 同种族的基础版出生技（policy.include_bases 里 jingjie=0 且 class 匹配）。
func (c *summonSkillConfig) signatureBases(typeID uint32) []string {
	if s := c.Policy.SupperBases[fmt.Sprint(typeID)]; s != "" && c.baseJingjie[s] == 0 {
		return []string{s}
	}
	if len(c.Policy.IncludeBases) == 0 {
		return nil
	}
	cls := c.summonRaceCLS(typeID)
	if cls == 0 {
		return nil
	}
	out := make([]string, 0, len(c.Policy.IncludeBases))
	for _, b := range c.Policy.IncludeBases {
		if c.baseJingjie[b] == 0 && c.baseClass[b] == cls {
			out = append(out, b)
		}
	}
	return out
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

// SummonSkillCarryJingjie 返回灵兽的「携带境界」，即兽笼预览上显示、点亮技能与
// 开笼校验都不得超出的那个境界 —— 取自图鉴 info_summon_prop.jingjie。
//
// 用户口径 2026-12-13：开笼出的灵兽恒定 1 级，但点亮范围与开笼门槛都按预览上
// 显示的携带境界走；玩家境界不足该境界时拒绝开启。
func SummonSkillCarryJingjie(typeID uint32) uint32 {
	jj := summonpkg.SummonProp(typeID).Jingjie
	if jj < 1 {
		jj = 1
	}
	return jj
}
