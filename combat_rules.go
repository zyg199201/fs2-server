package fs2server

// combat_rules.go —— 战斗规则表（embed/data/combat_rules.json）。
//
// 暴击的基础率、等级换算分母、率上限、基础伤害倍率与敌人暴击等级统一放在
// 配置表里，战斗代码不硬编码这些数值；配置缺失或非法时 main 启动期直接失败。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"math"
	"sync"
)

// CombatRules 战斗规则总表。
type CombatRules struct {
	Version         int                  `json:"version"`
	Crit            CombatCritRules      `json:"crit"`
	DamageReduction DamageReductionRules `json:"damageReduction"`
}

// DamageReductionRules 通用防御/法抗减伤规则（统一线性基准，2026-12-09 用户拍板）：
// 玄关敌方 / 灵兽 / 玩家三套体系共用同一条公式，基准统一为 0~Basis。
//
//	Basis  减伤满档对应的防御值：减伤% = 属性值 × 100 / Basis（0 → 0%，Basis → 100%）。
//	CapPct 减伤封顶（%）：属性值超过 Basis×Cap/100 后减伤恒为 CapPct，永不完全免疫。
type DamageReductionRules struct {
	Basis  int64 `json:"basis"`
	CapPct int64 `json:"capPct"`
}

// CombatCritRules 暴击规则。
//
//	BaseRatePct   玩家方基础暴击率（%）；按 RateDivisor 反推出基础暴击等级
//	              写入角色属性（历史遗留反推口径，仅用于补齐缺失等级）。
//	RateDivisor   legacy 线性分母（仅 BaseCritLevel 反推基础等级用）。暴击率
//	              换算已统一为客户端 get_baoji_odds：lv^(2/3)*100/(等级*1.5+20)。
//	RateCapPct    暴击率上限（%）。
//	BaseDamagePct 暴击基础伤害倍率（150 = 1.5 倍），命中后再叠加暴伤程度。
//	EnemyLevel    敌人自带暴击等级（物理/法术各一份），0 = 敌人不暴击。
type CombatCritRules struct {
	BaseRatePct   int64  `json:"baseRatePct"`
	RateDivisor   int64  `json:"rateDivisor"`
	RateCapPct    int64  `json:"rateCapPct"`
	BaseDamagePct int64  `json:"baseDamagePct"`
	EnemyLevel    uint64 `json:"enemyLevel"`
}

var (
	combatRulesOnce sync.Once
	combatRulesVal  *CombatRules
	combatRulesErr  error
)

func loadCombatRules() error {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/combat_rules.json")
	if err != nil {
		return fmt.Errorf("combat_rules: 读取规则表失败: %w", err)
	}
	var r CombatRules
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("combat_rules: 解析规则表失败: %w", err)
	}
	if err := r.validate(); err != nil {
		return err
	}
	combatRulesVal = &r
	return nil
}

func (r *CombatRules) validate() error {
	if r.Version <= 0 {
		return fmt.Errorf("combat_rules: version 非法")
	}
	c := r.Crit
	if c.BaseRatePct < 0 || c.BaseRatePct >= 100 {
		return fmt.Errorf("combat_rules: crit.baseRatePct 非法（须在 0~99）")
	}
	if c.RateDivisor <= 0 {
		return fmt.Errorf("combat_rules: crit.rateDivisor 非法（须 > 0）")
	}
	if c.RateCapPct <= 0 || c.RateCapPct > 100 {
		return fmt.Errorf("combat_rules: crit.rateCapPct 非法（须在 1~100）")
	}
	if c.BaseDamagePct < 100 {
		return fmt.Errorf("combat_rules: crit.baseDamagePct 非法（须 >= 100）")
	}
	d := r.DamageReduction
	if d.Basis <= 0 {
		return fmt.Errorf("combat_rules: damageReduction.basis 非法（须 > 0）")
	}
	if d.CapPct <= 0 || d.CapPct > 100 {
		return fmt.Errorf("combat_rules: damageReduction.capPct 非法（须在 1~100）")
	}
	return nil
}

// LoadCombatRules 解析并缓存战斗规则表；失败返回错误（main 启动期校验）。
func LoadCombatRules() error {
	combatRulesOnce.Do(func() { combatRulesErr = loadCombatRules() })
	return combatRulesErr
}

// CombatRulesTable 返回已加载的规则表；未加载时尝试加载，失败返回 nil。
func CombatRulesTable() *CombatRules {
	if err := LoadCombatRules(); err != nil {
		return nil
	}
	return combatRulesVal
}

// legacyBaseCritLevel 旧档里由线性公式反推写死的错误基础暴击等级：
// 5*1500/(100-5)≈79。它只在旧线性口径下约等于 5%，代入客户端权威公式
// get_baoji_odds 后 15 级会变成 43%。登录迁移时只替换恰好等于 79 的档，
// 已叠加装备/养成的更高值不动。
const legacyBaseCritLevel uint64 = 79

// BaseCritLevelFor 把配置里的基础暴击率按客户端权威换算口径
// （get_baoji_odds：level^(2/3)*100/(grade*1.5+20)）反推成对应等级的暴击等级。
// 暴击等级为整数，取使 BaojiRate 最接近目标百分比的那个等级。
func BaseCritLevelFor(grade uint64) uint64 {
	cfg := CombatRulesTable()
	if cfg == nil {
		return 0
	}
	base := float64(cfg.Crit.BaseRatePct)
	if base <= 0 {
		return 0
	}
	g := float64(grade)
	if g < 1 {
		g = 1
	}
	denom := g*1.5 + 20
	// rate = lvl^(2/3)*100/denom → lvl = (base*denom/100)^(3/2)
	raw := math.Pow(base*denom/100, 1.5)
	lo := uint64(math.Floor(raw))
	if lo < 1 {
		lo = 1
	}
	best := lo
	bestDiff := math.Abs(float64(BaojiRate(lo, grade)) - base)
	for x := lo + 1; x <= lo+3; x++ {
		d := math.Abs(float64(BaojiRate(x, grade)) - base)
		if d < bestDiff {
			best = x
			bestDiff = d
		}
	}
	return best
}

// BaseCritLevel 兼容旧调用：返回 90 级档位（测试/旧工具用）。
func BaseCritLevel() uint64 { return BaseCritLevelFor(90) }

// DamageReductionPct 通用防御/法抗减伤（%）：线性基准 属性×100/Basis，钳 0~CapPct。
// 三套数值体系（玄关敌方 / 灵兽 / 玩家）统一走本公式（2026-12-09 用户拍板）。
func DamageReductionPct(value uint64) int64 {
	cfg := CombatRulesTable()
	if cfg == nil || cfg.DamageReduction.Basis <= 0 {
		return 0
	}
	r := int64(value) * 100 / cfg.DamageReduction.Basis
	if cap := cfg.DamageReduction.CapPct; r > cap {
		r = cap
	}
	if r < 0 {
		r = 0
	}
	return r
}

// EnsureCombatBaseCrit 给角色补齐暴击基础属性（幂等）：
//   - 物理/法术暴击等级缺失或为 0 时写入基础等级（配置 baseRatePct = 5%）。
//   - 同时补出旧技能数据仍在引用的 iWuliBaoji（物理暴击等级旧键）以及
//     物理/法术暴击程度键，保证 stat_mod 状态加成有基础键可叠加。
//
// 只补 0/缺失，不覆盖装备、活动等其它来源已写入的更高数值。
// 返回是否发生了修改（调用方据此决定是否落盘）。
func EnsureCombatBaseCrit(st *PlayerState) bool {
	if st == nil {
		return false
	}
	changed := false
	if st.Attrs == nil {
		st.Attrs = map[string]uint64{}
		changed = true
	}
	setIfMissing := func(key string, val uint64) {
		if _, ok := st.Attrs[key]; !ok {
			st.Attrs[key] = val
			changed = true
		}
	}
	grade := uint64(st.Level)
	if grade == 0 {
		grade = st.Attrs["iGrade"]
	}
	if grade == 0 {
		grade = 1
	}
	lv := BaseCritLevelFor(grade)
	if lv > 0 {
		var prevLv uint64
		if grade > 1 {
			prevLv = BaseCritLevelFor(grade - 1)
		}
		// 缺失（0）按当前等级补基础等级；旧档恰好为 legacyBaseCritLevel(79)
		// 或上一级的基础等级（升级时未加装备），按当前等级重算；已叠加装备/
		// 养成的更高值保留不动。
		for _, key := range []string{"iWuliBaojiji", "iFashuBaoji"} {
			cur := st.Attrs[key]
			if cur == 0 || (cur == legacyBaseCritLevel && lv != legacyBaseCritLevel) || (prevLv > 0 && cur == prevLv) {
				if cur != lv {
					st.Attrs[key] = lv
					changed = true
				}
			}
		}
	}
	setIfMissing("iWuliBaoji", 0)   // 旧键（skills_data 的 stat_mod 仍在使用）
	setIfMissing("iWuliBaojidu", 0) // 物理暴击程度
	setIfMissing("iFashuBaojidu", 0)
	return changed
}

// battleCritAttrKeys 战斗内需要从装备属性层并入的单位属性（暴击体系）。
// 装备：物理/法术暴击等级、暴击程度、抗暴击度。
var battleCritAttrKeys = []string{
	"iWuliBaojiji", "iFashuBaoji",
	"iWuliBaojidu", "iFashuBaojidu",
	"iKangWuliBaoji", "iKangFashuBaoji",
}

// combatCritPropNames 角色面板需要下发的暴击属性（CharAttributes 用）。
var combatCritPropNames = []string{
	"iWuliBaojiji", "iWuliBaojidu", "iFashuBaoji", "iFashuBaojidu",
}

// BattleEquipAttrs 返回「装备 + 心法」提供的战斗附加属性（增量，不含 st.Attrs）。
// 这是玩家侧面板与战斗共用的唯一合并入口：不再按暴击白名单裁剪，
// 否则攻击/防御/速度/五行/血蓝上限会再次出现「面板涨、战斗不涨」。
func BattleEquipAttrs(st *PlayerState) map[string]uint64 {
	if st == nil {
		return nil
	}
	out := map[string]uint64{}
	add := func(bonus map[string]int64) {
		for k, v := range bonus {
			if v == 0 {
				continue
			}
			cur := int64(out[k]) + v
			if cur < 0 {
				cur = 0
			}
			if cur == 0 {
				delete(out, k)
				continue
			}
			out[k] = uint64(cur)
		}
	}
	add(EquipAttrBonus(st))
	add(XinfaAttrBonus(st.Xinfa.Levels))
	if len(out) == 0 {
		return nil
	}
	return out
}

// PlayerBonusAttrs 返回玩家的「装备 + 心法」战斗附加属性（增量）。
// 这是玩家侧面板与战斗共用的唯一合并入口。内丹不属于玩家，收纳区
// （OwnerID=-1）的内丹不参与这里。
func PlayerBonusAttrs(st *PlayerState) map[string]uint64 {
	out := BattleEquipAttrs(st)
	if out == nil {
		out = map[string]uint64{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// PlayerBattleAttrs 返回玩家完整的战斗属性（存档基础值 + 装备/心法/英雄内丹增量）。
func PlayerBattleAttrs(st *PlayerState) map[string]uint64 {
	if st == nil {
		return nil
	}
	out := make(map[string]uint64, len(st.Attrs)+24)
	for k, v := range st.Attrs {
		out[k] = v
	}
	for k, v := range PlayerBonusAttrs(st) {
		out[k] += v
	}
	return out
}

// BattleCritEquipAttrs 兼容旧名：历史上只保留暴击白名单，现在等价于
// PlayerBonusAttrs（装备 + 心法 + 英雄内丹）。开战快照仍存 FightPlayer.BattleCritAttrs。
func BattleCritEquipAttrs(st *PlayerState) map[string]uint64 {
	return PlayerBonusAttrs(st)
}
