package fs2server

// state_neidan.go —— 内丹/属性与子状态归一化（由 state.go 拆分，仅文件组织调整，语义不变）。

import (
	neidancfg "fs2server/internal/neidan"
	summonpkg "fs2server/internal/summon"
	"log"
	"math"
	"math/rand"
	"strings"
)

// NormalizeNeidan 迁移/钳制内丹存档（幂等）：
//   - TypeID 按 SType 重算（老档占位 1 → 1001）；
//   - Level 钳 1..12，12 级经验清零；
//   - OwnerID 指向不存在的灵兽时退回英雄；
//   - Pos 统一 1 起：0/越界/重复按 owner 重新落到空位。
func (st *PlayerState) NormalizeNeidan() {
	if st == nil {
		return
	}
	// 孔位 0 = 一格都没开启（由玩家在内丹面板逐个开格），不再凭空补默认格数。
	if st.NeidanCap < 0 {
		st.NeidanCap = 0
	}
	if st.NeidanCap > NeidanMaxCap {
		st.NeidanCap = NeidanMaxCap
	}

	valid := map[int32]bool{-1: true}
	for i := range st.Summons {
		valid[int32(st.Summons[i].SummonID)] = true
	}
	for i := range st.NeidanPack {
		s := &st.NeidanPack[i]
		if s.SType != "" {
			if id, ok := neidancfg.NeidanTypeIDFromSType(s.SType); ok {
				s.TypeID = id
			}
		}
		if s.Level == 0 {
			s.Level = 1
		}
		if s.Level > neidanMaxLevel {
			s.Level = neidanMaxLevel
		}
		if s.Level >= neidanMaxLevel {
			s.Exp = 0
		}
		if !valid[s.OwnerID] {
			s.OwnerID = -1
		}
	}

	// 按切片顺序落位：合法且未占用的 Pos 原样保留；0/越界/重复的槽位
	// 从 1 起找空位（满格时顺延到 cap 之外，不丢存档）。
	used := map[int32]map[int32]bool{}
	for i := range st.NeidanPack {
		s := &st.NeidanPack[i]
		cap := NeidanOwnerCap(st, s.OwnerID)
		if s.Pos >= 1 && s.Pos <= cap && !used[s.OwnerID][s.Pos] {
			if used[s.OwnerID] == nil {
				used[s.OwnerID] = map[int32]bool{}
			}
			used[s.OwnerID][s.Pos] = true
			continue
		}
		if used[s.OwnerID] == nil {
			used[s.OwnerID] = map[int32]bool{}
		}
		pos := int32(1)
		for used[s.OwnerID][pos] {
			pos++
		}
		s.Pos = pos
		used[s.OwnerID][pos] = true
	}
}

// 默认灵兽/法宝配置 id：info_summon_prop.lua.dec[11011]、
// info_fabao_config.lua.dec[101]（降魔杵）。
const (
	defaultSummonTypeID uint32 = 11011
	defaultFabaoTypeID  uint32 = 101
	// 灵兽实例初始气血/法力（T7 C1）：必须从源头给非零值。战斗回合引擎的
	// 66 操作者列表按 HP<=0 过滤死亡单位，0 血灵兽永远进不了 66，
	// summonHandler 真实路径不可达；S2C 406 发的也是实例 HP，0 血会让客户端
	// 显示异常。老档已有实例由 Normalize 补齐。
	summonInitHP uint32 = 100
	summonInitMP uint32 = 50
	// SummonGrowMax 是灵兽品质档 grow 的合法上限。客户端
	// LOGIC_CONST.GROW_TO_COLOR 只有 4 档（1=绿 2=蓝 3=紫 4=橙），
	// 越界值下标为 nil 会让灵兽面板初始化时报错打不开。
	SummonGrowMax uint32 = 4
	// summonInitLife 是创建灵兽时的默认寿命。客户端只展示 iLife，没有
	// 配置表给出成长规则，成长函数不再覆盖该字段。
	summonInitLife uint32 = 2000
)

// SummonJingjieByGrade 灵兽境界由等级派生（与客户端 common/util.lua 的
// get_jingjie_by_level 完全一致）：1-20→1、21-40→2、41-60→3、61-90→4、91-120→5。
func SummonJingjieByGrade(grade uint32) uint32 {
	switch {
	case grade <= 20:
		return 1
	case grade <= 40:
		return 2
	case grade <= 60:
		return 3
	case grade <= 90:
		return 4
	default:
		return 5
	}
}

// SummonGradeByJingjie 返回境界对应的起始等级（与 SummonJingjieByGrade 互逆）：
// 缘生1 / 旋照21 / 筑基41 / 开光61 / 灵虚91。
// 兽笼按境界发放等级时用它（2026-12-11 用户指定）。
func SummonGradeByJingjie(jingjie uint32) uint32 {
	switch jingjie {
	case 2:
		return 21
	case 3:
		return 41
	case 4:
		return 61
	case 5:
		return 91
	default:
		return 1
	}
}

// NewSummonInstance 是灵兽实例的唯一创建入口：等级/境界、属性、技能与内丹槽
// 在此初始化。属性与技能走 ApplySummonGrowth（Python pet_stats 同款公式），
// 避免建号与补档两套口径。
func NewSummonInstance(summonID, typeID uint32) SummonInstance {
	s := SummonInstance{
		SummonID:   summonID,
		TypeID:     typeID,
		Grade:      1,
		Exp:        0,
		Jingjie:    1,
		Grow:       1,
		Life:       summonInitLife,
		Neidans:    []NeidanSlot{},
		TalentInit: true,
		// 新建灵兽直接置当前版本，不必再跑一次迁移（SummonSkillSet 已发完整 id）。
		SkillVer: summonSkillVerCurrent,
	}
	randomizeSummonTalent(&s)
	ApplySummonGrowth(&s)
	return s
}

// summonTalentRange 一项资质的随机区间（相对图鉴上限的百分比）。
type summonTalentRange struct{ min, max float64 }

// summonTalentWeights 按灵兽类型（攻/法/血/敏）分配七项资质的随机区间：
// 主属性 85%-100%、次属性 55%-80%、弱属性 25%-60%。
//
// 图鉴 max_init_*/max_zz_* 本身已按类型区分上限（血型气血 143、法型强法 81、
// 敏型速度 142…），但旧实现是「均匀随机 1..上限」——血宠气血可能只随到 8、
// 法力随到 40，于是出现"血灵兽法力资质最高"。这里让类型主导分布，
// 保证主属性稳定最高、弱属性稳定偏低。
var summonTalentWeights = map[string]map[string]summonTalentRange{
	"攻": {
		"att": {0.85, 1.00}, "hp": {0.55, 0.80}, "spe": {0.55, 0.80},
		"def": {0.45, 0.70}, "mp": {0.25, 0.55}, "qiang": {0.25, 0.55}, "kang": {0.30, 0.60},
	},
	"法": {
		"qiang": {0.85, 1.00}, "mp": {0.80, 1.00}, "kang": {0.55, 0.80},
		"hp": {0.45, 0.70}, "spe": {0.45, 0.70}, "def": {0.30, 0.60}, "att": {0.25, 0.55},
	},
	"血": {
		"hp": {0.85, 1.00}, "def": {0.70, 0.95}, "kang": {0.55, 0.80},
		"spe": {0.35, 0.65}, "att": {0.30, 0.60}, "mp": {0.30, 0.60}, "qiang": {0.25, 0.55},
	},
	"敏": {
		"spe": {0.85, 1.00}, "att": {0.55, 0.80}, "hp": {0.50, 0.75},
		"def": {0.40, 0.65}, "mp": {0.25, 0.55}, "qiang": {0.25, 0.55}, "kang": {0.30, 0.60},
	},
}

// talentRangeFor 取某类型某属性的随机区间；未知类型回落到中高区间。
func talentRangeFor(typ, key string) summonTalentRange {
	if m, ok := summonTalentWeights[typ]; ok {
		if r, ok := m[key]; ok {
			return r
		}
	}
	return summonTalentRange{min: 0.35, max: 1.00}
}

// rollTalent 在上限内按区间取随机值（至少 1，且不超过上限）。
func rollTalent(max uint32, r summonTalentRange) uint32 {
	if max == 0 {
		return 1
	}
	p := r.min + rand.Float64()*(r.max-r.min)
	v := uint32(float64(max) * p)
	if v < 1 {
		v = 1
	}
	if v > max {
		v = max
	}
	return v
}

// supperSummonZZFactor 是神兽（grow=4）资质上限的放大系数，取自客户端
// logic_const.lua.dec:556（SUPPER_SUMMON_ZZ_FACTOR = 1.25）。
const supperSummonZZFactor = 1.25

// summonZZMax 按客户端 get_max_summon_zz（summon_refine_panel_2.lua.dec:3）
// 的口径换算资质上限：
//
//	grow 1/2/3 → max_zz_* × (grow×0.1 + 0.7)  = ×0.8 / ×0.9 / ×1.0
//	grow 4（神兽） → max_zz_* × 1.25
//
// 图鉴 max_zz_* 本身已按类型区分（血型气血 143、法型强法 81…），所以缩放后的
// 上限就是"按灵兽类型生成的合理资质上限"；慧根仍用 max_init_*（统一 140）。
func SummonZZMax(raw, grow uint32) uint32 {
	if raw == 0 {
		return 0
	}
	g := grow
	if g < 1 {
		g = 1
	}
	if g > 4 {
		g = 4
	}
	if g == 4 {
		return uint32(math.Floor(float64(raw)*supperSummonZZFactor + 0.1))
	}
	return uint32(math.Floor(float64(raw)*(float64(g)*0.1+0.7) + 0.1))
}

// RerollSummonTalent 按当前成长档重新随机全部资质（开宠设置 Grow 后调用）。
// 慧根统一走 max_init_*；资质上限走 summonZZMax（按类型图鉴上限 × 成长档缩放）。
func RerollSummonTalent(s *SummonInstance) {
	if s == nil {
		return
	}
	randomizeSummonTalent(s)
	ApplySummonGrowth(s)
}

// randomizeSummonTalent 生成 15 项资质：
//   - 慧根 Ini*：所有类型统一口径（均匀随机 1..max_init_*，上限 140）；
//   - 资质 Zz*：均匀随机 1..资质上限；上限 = summonZZMax(图鉴 max_zz_*, Grow)，
//     即客户端 get_max_summon_zz 的公式（图鉴上限已按类型区分 × 成长档缩放）。
//     资质上限决定炼妖时能随机出的最大值，数值本身不做类型加权（2026-12-10 用户澄清）。
func randomizeSummonTalent(s *SummonInstance) {
	if s == nil {
		return
	}
	cfg := summonpkg.SummonProp(s.TypeID)

	// 慧根：与类型无关的统一随机，上限 max_init_*（统一 140）。
	rollIni := func(max uint32) uint32 {
		if max == 0 {
			return 1
		}
		return uint32(rand.Intn(int(max))) + 1
	}
	s.IniHP, s.IniMP, s.IniAtt = rollIni(cfg.Init.HP), rollIni(cfg.Init.MP), rollIni(cfg.Init.Attack)
	s.IniFangyu, s.IniSpe = rollIni(cfg.Init.Def), rollIni(cfg.Init.Speed)
	s.IniQiangfa, s.IniKangfa = rollIni(cfg.Init.Qiang), rollIni(cfg.Init.Kang)

	// 资质：上限按成长档缩放（客户端权威公式），数值在 1..上限内均匀随机。
	rollZz := func(rawMax uint32) uint32 { return rollIni(SummonZZMax(rawMax, s.Grow)) }
	s.ZzHP, s.ZzMP, s.ZzAtt = rollZz(cfg.Grow.HP), rollZz(cfg.Grow.MP), rollZz(cfg.Grow.Attack)
	s.ZzFangyu, s.ZzSpe = rollZz(cfg.Grow.Def), rollZz(cfg.Grow.Speed)
	s.ZzQiangfa, s.ZzKangfa = rollZz(cfg.Grow.Qiang), rollZz(cfg.Grow.Kang)
	s.Lianyao = 0
}

// lianyaoRerollFloorRatio 炼妖重随下限：结果不小于对应上限的 80%
// （用户 2026-12-12 确认的规则）。
const lianyaoRerollFloorRatio = 0.8

// summonTalentLockCanon 把客户端 lock_set 里的属性名归一成 14 个规范键之一，
// 无法识别时返回空串。
//
// 为什么要归一：客户端在不同面板/版本里传的名字并不统一——正式属性名
// （panel2/summon/summon_lianyao_ex_panel.lua.dec:311-368 的 real_prop，如
// iZZSpeed、iIniFangYu）与模板 tmp 名（iZZSpeed_tmp、iInitDefence_tmp）都可能
// 出现，大小写也随实现变化。旧实现按精确字符串比对，日志里出现过
// 「未知炼妖锁定项 key="iIniFangYu"」——锁定直接失效。
// 这里统一：小写、去掉下划线与 tmp 后缀，再把两种拼写都映射到同一键。
func summonTalentLockCanon(name string) string {
	k := strings.ToLower(strings.TrimSpace(name))
	k = strings.ReplaceAll(k, "_", "")
	k = strings.TrimSuffix(k, "tmp")
	switch k {
	case "iinihp", "iinithp":
		return "iinihp"
	case "izzhp":
		return "izzhp"
	case "iinimp", "iinitmp":
		return "iinimp"
	case "izzmp":
		return "izzmp"
	case "iiniatt", "iinitattack":
		return "iiniatt"
	case "izzatt", "izzattack":
		return "izzatt"
	case "iinifangyu", "iinitdefence":
		return "iinifangyu"
	case "izzfangyu", "izzdefence":
		return "izzfangyu"
	case "iinispe", "iinitspeed":
		return "iinispe"
	case "izzspe", "izzspeed":
		return "izzspe"
	case "iiniqiangfa", "iinitqiangfa":
		return "iiniqiangfa"
	case "izzqiangfa":
		return "izzqiangfa"
	case "iinikangfa", "iinitkangfa":
		return "iinikangfa"
	case "izzkangfa":
		return "izzkangfa"
	}
	return ""
}

// RollSummonTalentDraft 计算一次炼妖的新资质草稿（**不修改实例**）。
//
// 规则（用户 2026-12-12）：
//   - 14 项各自落在 [ceil(上限×0.8), 上限]；
//   - lockAtMax=true（高级炼妖）时，已达上限的项保持原值（自动锁定）；
//   - locked 是客户端 lock_set 里的属性名（如 iZZSpeed、iIniFangYu，也可能是
//     iZZSpeed_tmp 这类模板名），命中的项一律保持原值——玩家用炼妖值解锁的
//     手动锁定必须生效。
//
// 结果由 463/460 确认时才写回（见 SummonTalentDraft.ApplyTo）。
func RollSummonTalentDraft(s *SummonInstance, lockAtMax bool, locked map[string]bool) *SummonTalentDraft {
	if s == nil {
		return nil
	}
	cfg := summonpkg.SummonProp(s.TypeID)
	norm := make(map[string]bool, len(locked))
	for k := range locked {
		if key := summonTalentLockCanon(k); key != "" {
			norm[key] = true
		} else if k != "" {
			log.Printf("summon: 未知炼妖锁定项 key=%q（已忽略）", k)
		}
	}
	lockedQ := func(name string) bool { return norm[summonTalentLockCanon(name)] }
	roll := func(cur, max uint32, name string) uint32 {
		if max == 0 {
			return cur // 该类型无此上限：保持原值
		}
		if lockedQ(name) {
			return cur // 玩家手动锁定
		}
		if lockAtMax && cur >= max {
			return cur // 高级炼妖自动锁定已满项
		}
		lo := uint32(math.Ceil(float64(max) * lianyaoRerollFloorRatio))
		if lo < 1 {
			lo = 1
		}
		if lo > max {
			lo = max
		}
		return lo + uint32(rand.Intn(int(max-lo+1)))
	}

	d := &SummonTalentDraft{SummonID: s.SummonID, LockAtMax: lockAtMax}
	// 慧根：上限 max_init_*（统一 140）。
	d.IniHP, d.IniMP, d.IniAtt = roll(s.IniHP, cfg.Init.HP, "iIniHP"),
		roll(s.IniMP, cfg.Init.MP, "iIniMP"), roll(s.IniAtt, cfg.Init.Attack, "iIniAtt")
	d.IniFangyu, d.IniSpe = roll(s.IniFangyu, cfg.Init.Def, "iIniFangYu"),
		roll(s.IniSpe, cfg.Init.Speed, "iIniSpe")
	d.IniQiangfa, d.IniKangfa = roll(s.IniQiangfa, cfg.Init.Qiang, "iIniQiangfa"),
		roll(s.IniKangfa, cfg.Init.Kang, "iIniKangfa")

	// 资质：上限按成长档缩放（与面板下发的 cur_ex_prop_set 同源）。
	d.ZzHP, d.ZzMP, d.ZzAtt = roll(s.ZzHP, SummonZZMax(cfg.Grow.HP, s.Grow), "iZZHP"),
		roll(s.ZzMP, SummonZZMax(cfg.Grow.MP, s.Grow), "iZZMP"),
		roll(s.ZzAtt, SummonZZMax(cfg.Grow.Attack, s.Grow), "iZZAtt")
	d.ZzFangyu, d.ZzSpe = roll(s.ZzFangyu, SummonZZMax(cfg.Grow.Def, s.Grow), "iZZFangYu"),
		roll(s.ZzSpe, SummonZZMax(cfg.Grow.Speed, s.Grow), "iZZSpe")
	d.ZzQiangfa, d.ZzKangfa = roll(s.ZzQiangfa, SummonZZMax(cfg.Grow.Qiang, s.Grow), "iZZQiangfa"),
		roll(s.ZzKangfa, SummonZZMax(cfg.Grow.Kang, s.Grow), "iZZKangfa")
	return d
}

// RerollSummonTalentForLianyao 立即重随并写回实例（无草稿版本）。
// 仅用于不需要确认面板的场景（测试/运维脚本）；协议链路一律走
// RollSummonTalentDraft + ApplyTo，避免「关闭面板也保存」。
func RerollSummonTalentForLianyao(s *SummonInstance, lockAtMax bool) {
	if d := RollSummonTalentDraft(s, lockAtMax, nil); d != nil {
		d.ApplyTo(s)
	}
}

// migrateSummonToTalentModel 把旧口径实例迁到新模型：
// 旧 Grade 实际是品质档（1..4），迁为 Grow；等级从 1 起，资质随机。
func migrateSummonToTalentModel(s *SummonInstance) {
	if s == nil {
		return
	}
	switch {
	case s.Grade >= 1 && s.Grade <= SummonGrowMax:
		// 旧 Grade 就是品质档。
		s.Grow = s.Grade
	case s.Grade > SummonGrowMax:
		s.Grow = SummonGrowMax
	default:
		// Grade 缺省（0）：已有的合法 Grow 优先保留，否则回 1。
		if s.Grow < 1 || s.Grow > SummonGrowMax {
			s.Grow = 1
		}
	}
	s.Grade = 1
	s.Exp = 0
	s.Jingjie = 1
	if s.Life == 0 {
		s.Life = summonInitLife
	}
	randomizeSummonTalent(s)
	s.TalentInit = true
	ApplySummonGrowth(s)
}

// NewFabaoInstance 是法宝实例的唯一创建入口：Props/Fazhen 在此初始化，
// 后续 handler 可直接对 Props 赋值而不必先 make。
func NewFabaoInstance(typeID uint32) FabaoInstance {
	return FabaoInstance{
		TypeID:  typeID,
		Jingjie: 1,
		Grade:   1,
		Fazhen:  []FazhenSlot{},
		Props:   make(map[int32]int32),
	}
}

// NewFazhenSlot 创建可写的法阵槽。
func NewFazhenSlot(index int32) FazhenSlot {
	return FazhenSlot{Index: index, Props: make(map[int32]int32)}
}

// qiangAttrDefault 是旧口径兜底值（2026-12-02 拍板的 982）。2026-12-03 真机
// 发现天命系控制技能面板命中率全为负数：60 级档公式的目标抗风基准是 2000，
// 982 代进去 100-(2000/982*100) < 0，服务端 hitChanceFor 又把负值钳成 0，
// 控制 100% 落空。现改为按技能公式档位给强系与法穿（见 vxPropTierByLevel）；
// 982 只保留作「旧档旧口径值」的识别标记，Normalize 会把它按等级重算。
const qiangAttrDefault uint64 = 982

// qiangAttrKeys 需要兜底的强系属性键（四系强法）。
var qiangAttrKeys = []string{"iQiangfeng", "iQiangdi", "iQiangshui", "iQianghuo"}

// vxPropTier 是技能公式档位对应的属性基准。客户端 desc 的命中率公式每档
// 写死「目标抗风」与「法术抗性等级」（20 级 200/210、40 级 680/420、
// 60 级 2000/680、90 级 4000/980、120 级 10000/1660），角色强系/法穿取同档
// 值时命中率公式才落在正常区间（60 级约 72%）。
type vxPropTier struct {
	qiang    uint64 // iQiangdi/iQiangshui/iQiangfeng/iQianghuo
	chuantou uint64 // iFashuChuantou 法术穿透等级
	kangxing uint64 // iFashuKangxing 法术抗性等级
}

// vxPropTierByLevel 按角色等级取公式档位（档位边界对齐技能 grade：20/40/60/90/120）。
func vxPropTierByLevel(level uint32) vxPropTier {
	switch {
	case level <= 20:
		return vxPropTier{qiang: 200, chuantou: 210, kangxing: 210}
	case level <= 40:
		return vxPropTier{qiang: 680, chuantou: 420, kangxing: 420}
	case level <= 60:
		return vxPropTier{qiang: 2000, chuantou: 680, kangxing: 680}
	case level <= 90:
		return vxPropTier{qiang: 4000, chuantou: 980, kangxing: 980}
	default:
		return vxPropTier{qiang: 10000, chuantou: 1660, kangxing: 1660}
	}
}

// SetNeidanPack 写入内丹收纳列表。
func SetNeidanPack(st *PlayerState, pack []NeidanSlot) {
	if st == nil {
		return
	}
	st.NeidanPack = pack
}

// AppendNeidanSlot 追加一颗内丹到收纳列表。
func AppendNeidanSlot(st *PlayerState, slot NeidanSlot) {
	if st == nil {
		return
	}
	st.NeidanPack = append(st.NeidanPack, slot)
}

// SetNeidanCap 写入内丹收纳格已开数。
func SetNeidanCap(st *PlayerState, cap int32) {
	if st == nil {
		return
	}
	st.NeidanCap = cap
}
