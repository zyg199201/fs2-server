package fs2server

// fightcrit.go 暴击引擎（设计文档 2026-12-02-summon-trigger-hooks §6.5）。
//
// 体系属性键（客户端 data_prop_rule.lua.dec 确认，物理/法术各一套）：
//
//	iWuliBaojiji / iFashuBaoji       物理/法术暴击等级（客户端权威键名；
//	                                  物理键是 "Baojiji" 双 ji，不是 iWuliBaoji）
//	iWuliBaoji                       物理暴击等级旧键：skills_data 里祭剑/狂怒等
//	                                  stat_mod 仍在使用，读取时与权威键求和兼容
//	iWuliBaojidu / iFashuBaojidu     物理/法术暴击程度（暴伤加成%，来源 stat_mod/buff）
//	iKangWuliBaoji / iKangFashuBaoji 目标抗暴击（体系占位，当前数据源无值恒 0）
//
// 数值口径全部来自 embed/data/combat_rules.json（baseRatePct/rateDivisor/
// rateCapPct/baseDamagePct），本文件不硬编码这些规则。

import (
	"math"
	"math/rand"
)

// BaojiRate 暴击等级 → 暴击率%（钳 0~rateCapPct）。
// 权威口径与客户端 common/util.lua.dec::get_baoji_odds(value, grade) 一致：
//
//	率% = value^(2/3) * 100 / (等级*1.5 + 20)
//
// 例：灵兽 90 级、暴击等级 245 → 25%（面板显示 25%）；叠加高级奇袭 +690
// 后等级 935 → 61%。旧实现用线性「等级*100/(等级+1500)」且忽略等级，
// 会把 245 算成 14%、935 算成 38%，与客户端面板和玩家预期严重不符。
func BaojiRate(lv, grade uint64) int64 {
	if lv == 0 {
		return 0
	}
	base := float64(grade)*1.5 + 20
	if base <= 0 {
		base = 20
	}
	raw := math.Pow(float64(lv), 2.0/3.0) * 100 / base
	r := int64(raw)
	capPct := int64(100)
	if cfg := CombatRulesTable(); cfg != nil && cfg.Crit.RateCapPct > 0 {
		capPct = cfg.Crit.RateCapPct
	}
	if r > capPct {
		r = capPct
	}
	if r < 0 {
		r = 0
	}
	return r
}

// critLevel 汇总攻击者的暴击等级：物理轨同时读取权威键与旧键（求和），
// 法术轨读 iFashuBaoji。状态/buff 的 stat_mod 已由 Attr 的属性层叠加。
func (e *engine) critLevel(caster int32, physical bool) int64 {
	keys := []string{"iFashuBaoji"}
	if physical {
		keys = []string{"iWuliBaojiji", "iWuliBaoji"}
	}
	var total int64
	for _, key := range keys {
		if v, ok := e.ctx.AttrOf(caster, key); ok {
			total += int64(v)
		}
	}
	return total
}

// baojiRoll 一次暴击掷骰（emitDamage 咽喉内调用）。
// physical=true 用物理暴击率/程度，否则法术轨；返回是否暴击。
// 目标抗暴击（iKangWuliBaoji 等）字段预留：数据源无值恒 0，扣减位置已留。
func (e *engine) baojiRoll(caster int32, physical bool) bool {
	return e.baojiRollWithBonus(caster, physical, 0)
}

// baojiRollWithBonus 带临时暴击等级加成的掷骰（玉虚 151040：本次伤害暴击
// 等级 +60/120/...，只影响当前这一条伤害效果）。
func (e *engine) baojiRollWithBonus(caster int32, physical bool, bonus int64) bool {
	lv := e.critLevel(caster, physical) + bonus
	if lv <= 0 {
		return false
	}
	grade, ok := e.ctx.AttrOf(caster, "iGrade")
	if !ok || grade == 0 {
		grade = 1
	}
	rate := BaojiRate(uint64(lv), grade)
	if rate <= 0 {
		return false
	}
	return rand.Intn(100) < int(rate)
}

// baojiDegreePct 攻击者暴击程度（暴伤加成%，缺省 0 → 基础倍率由配置给出）。
func (e *engine) baojiDegreePct(caster int32, physical bool) int64 {
	duKey := "iWuliBaojidu"
	if !physical {
		duKey = "iFashuBaojidu"
	}
	if v, ok := e.ctx.AttrOf(caster, duKey); ok && v > 0 {
		return int64(v)
	}
	return 0
}

// critBaseDamagePct 暴击基础伤害倍率（配置 baseDamagePct，150 = 1.5 倍）。
func (e *engine) critBaseDamagePct() int64 {
	if cfg := CombatRulesTable(); cfg != nil {
		return cfg.Crit.BaseDamagePct
	}
	return 0
}

// pofangMianyiRate 破防/免疫类属性 → 百分比（0~100）。
//
// 权威公式（客户端面板说明文本，panel/main/detail_prop_panel.lua.dec）：
//
//	iWuliPofang   「面对同等级敌人时，能够忽视对方 X% 的物理免疫」
//	iWuliMianyi   「受到物理伤害时，能够减免 X% 的物理伤害」
//	iFashuChuantou「面对同等级敌人时，能够忽视对方 X% 的法术抗性」
//	iFashuKangxing「受到法术伤害时，能够减免 X% 的法术伤害」
//
// 四者共用同一换算：
//
//	X% = value^(2/3) × 100 / (iGrade × 1.5 + 20)
//
// 其中 iGrade 取**承受方**等级（该属性描述的是自身承受/减免能力）。
// 例：100 级角色 iWuliMianyi=1000 → 1000^0.667×100/(100×1.5+20) ≈ 10000/170 ≈ 58%。
// 结果钳到 0~maxPofangMianyiPct，避免高等级堆叠后减免溢出导致无敌。
func pofangMianyiRate(value, grade uint64) int64 {
	if value == 0 {
		return 0
	}
	base := float64(grade)*1.5 + 20
	if base <= 0 {
		base = 20
	}
	// value^(2/3)：math.Pow 在 value=0 时返回 0，上面已提前返回。
	rate := math.Pow(float64(value), 2.0/3.0) * 100 / base
	if rate < 0 {
		return 0
	}
	if rate > maxPofangMianyiPct {
		return int64(maxPofangMianyiPct)
	}
	return int64(rate)
}

// maxPofangMianyiPct 破防/免疫换算的百分比上限。面板公式本身不封顶，
// 但减免类属性若允许到 100% 会让目标完全免疫物理伤害（破坏战斗可玩性），
// 故按常见 MMO 口径钳到 75%（与原服「高抗性仍有最小伤害」的体验一致）。
const maxPofangMianyiPct = 75

// maxKangBaojiPct 抗暴击减伤上限（% 数值）。
// 客户端公式 X% = value/10 本身不封顶；100% 等于
// 暴击完全无效，按同族减伤口径钳到 75% 。
const maxKangBaojiPct = 75
