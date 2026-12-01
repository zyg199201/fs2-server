package fs2server

// fightcrit.go 暴击引擎补全（设计文档 2026-12-02-summon-trigger-hooks §6.5）。
//
// 体系属性键（客户端 data_prop_rule.lua 确认，物理/法术各一套）：
//
//	iWuliBaoji / iFashuBaoji        物理/法术暴击等级（灵兽存档 PhyBaoji/MagicBaoji
//	                                 经 summonAttrs 注入；玩家 Attrs 与 prop_rule 同名键）
//	iWuliBaojidu / iFashuBaojidu    物理/法术暴击程度（暴伤加成%，来源 stat_mod/buff）
//	iKangWuliBaoji / iKangFashuBaoji 目标抗暴击（体系占位，当前数据源无值恒 0）
//
// 换算口径声明：暴击等级 → 暴击率的官方公式不在客户端任何源文件
// （net/rpc.cfg 与 net/summon.lua 只证明 rate 是服务端下发的派生属性，
// 基线 stub_login.py:8393 注释「等 402 回来补暴击率」、桩填常数 5），
// 故本文件的换算与基础倍率均为发明近似口径，集中在此单文件可替换；
// 真机数值异常或日后拿到官方公式，只改 BaojiRate / baojiBasePct 两个常量级入口。

import "math/rand"

const (
	// baojiRateDiv 换算分母：等级 79 → 5%，对齐基线 402 桩的 phy_baoji_rate=5。
	baojiRateDiv = int64(1500)
	// baojiRateCap 暴击率上限 %（防极端存档掷骰恒中）。
	baojiRateCap = int64(75)
	// baojiBasePct 暴击基础伤害倍率（×150 = 1.5 倍，发明口径）。
	baojiBasePct = int64(150)
)

// BaojiRate 暴击等级 → 暴击率%（钳 0~baojiRateCap）。
// 发明口径：率 = 等级×100/(等级+1500)，量级对齐基线 402 桩（等级 79 → 5%）。
// 导出供 handlers/summon.go 402 summon_element 面板下发真实率（替换原常数直传）。
func BaojiRate(lv uint64) int64 {
	if lv == 0 {
		return 0
	}
	l := int64(lv)
	r := l * 100 / (l + baojiRateDiv)
	if r > baojiRateCap {
		r = baojiRateCap
	}
	if r < 0 {
		r = 0
	}
	return r
}

// baojiRoll 一次暴击掷骰（emitDamage 咽喉内调用）。
// physical=true 用物理暴击率/程度，否则法术轨；返回是否暴击。
// 目标抗暴击（iKangWuliBaoji 等）字段预留：数据源无值恒 0，扣减位置已留，
// 日后有抗暴数据时在此处减去即可。
func (e *engine) baojiRoll(caster int32, physical bool) bool {
	lvKey := "iWuliBaoji"
	if !physical {
		lvKey = "iFashuBaoji"
	}
	lv, ok := e.ctx.AttrOf(caster, lvKey)
	if !ok || lv == 0 {
		return false
	}
	rate := BaojiRate(lv)
	if rate <= 0 {
		return false
	}
	return rand.Intn(100) < int(rate)
}

// baojiDegreePct 攻击者暴击程度（暴伤加成%，缺省 0 → 基础 1.5 倍）。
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
