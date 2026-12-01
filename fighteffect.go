package fs2server

import (
	"errors"
	"fmt"
	"math"
)

// fighteffect.go —— 效果闸①：效果类型→ActionGroup 行的穷尽映射器
//（设计 §4.7①，Task 4.4）。
//
// 根基事实（配置实证）：效果清单来自每条技能配置显式声明的 effects 数组，
// 共 20 种效果类型。"漏效果"的映射缺失用本文件封死：switch 穷尽 20 类且
// default 必须报错——skills.json 冒出新类型而映射缺失时，扫描测试直接红
//（fighteffect_internal_test.go TestScanSkillsJSONEffectTypesCovered），
// 而不是真机上"怎么少了个效果"慢慢排查。
//
// 职责边界（设计 §4.2/§4.7①）：
//   - applyEffect 是"效果类型→行"的通用映射器，供 handler 与 M4/M5 效果库
//     共用；本任务还无人调用（M4/M5 接入），不碰 handler/composer/builder；
//   - 目标选择（skills.json 的 side/selector/shape/count）归调用侧解析成
//     fighter_id，本函数逐目标调用、逐目标产出行（伤害/治疗的血条百分比
//     按各目标自身 HP 计算，天然支持群体技逐目标循环）；
//   - 引擎登记（dot→LingerTick、control→FlagNoAct）在产出行的同时完成，
//     防"当场发了包、之后没人管"（设计 §4.7③）；
//   - M4/M5 handler 接入 applyEffect 时，应删除 fighthandler.go 的 attackHandler
//     与 resolveHeroSkill 两处内联伤害行副本（damage 模板），统一走本映射器——
//     防同一模板三份副本漂移。
//
// 参数口径（Task 4.4 边界决策）：Effect 只做最小定义（Type+Params 透传），
// M5 接数据时再精确化字段。Params["formula"] 只接受已解析的公式表达式字符串
// ——skills.json 原始形态是公式索引（0/1），索引→表达式属 M5 技能目录层职责，
// 喂进原始数字索引响亮报错，不猜语义。
//
// 占位类型口径（偏离设计"预留模板占位行"原文，报告已说明）：14 种未实现类型
// 返回类型化 sentinel ErrEffectNotImplemented 而非占位行——发占位行会产出
// 无意义包，sentinel 让"漏效果"显式化（调用方必须处理），M5 逐类替换为真实映射。

// ErrEffectNotImplemented 占位效果类型的 sentinel（M5 逐类充实后此分支逐个删除）。
// 调用方用 errors.Is 判定；与 default 的 ErrUnknownEffectType 严格区分——前者是
// 已知枚举内的未实现，后者是表外新类型（扫描测试红）。
var ErrEffectNotImplemented = errors.New("效果类型未实现（预留，M5 逐类接入）")

// ErrUnknownEffectType 表外（20 种枚举之外）效果类型的 sentinel：default 闸的
// 类型化错误，errors.Is 判定（扫描测试防魔法串契约——生产文案改动不致闸失效）。
var ErrUnknownEffectType = errors.New("未知效果类型（表外新类型，禁止静默跳过）")

// Effect 一个效果的原始声明（skills.json effects 数组元素的最小 Go 表示）。
type Effect struct {
	Type   string         // 效果类型（20 种封闭枚举，见 applyEffect 的 switch）
	Params map[string]any // 原始参数透传（formula/state/turns/attr/value/count/...）
}

// applyEffect 把一个效果映射进动作组并做引擎登记（设计 §4.7①）。
// 单目标口径：调用侧解析目标选择后逐目标调用；g 由调用侧持有（一个多效果
// 技能的多条效果逐次 append 进同一动作组）。scope 为公式求值变量表
// （damage/heal/dot 用，与 evalSkillExpr 的 scope 同源——施法者属性+iGrade）。
// 错误信息一律带技能 id，供定位是哪条技能配置出的问题。
func applyEffect(ctx *TurnCtx, g *ActionGroup, eff Effect, skillID string, scope map[string]uint64, target int32) error {
	switch eff.Type {
	case "damage":
		return applyDamageHeal(ctx, g, eff, skillID, scope, target, false)
	case "heal":
		return applyDamageHeal(ctx, g, eff, skillID, scope, target, true)
	case "dot":
		return applyDot(ctx, g, eff, skillID, scope, target)
	case "buff", "debuff":
		return applyBuffDebuff(g, eff, skillID, target)
	case "control":
		return applyControl(ctx, g, eff, skillID, target)

	// 以下 14 类为占位（M5 逐类充实，各类型映射模板见设计 §4.7① 伪码）：
	case "revive", "dispel", "purge", "spend", "copy_state", "restore_mp", "refresh",
		"shield", "gain", "taunt", "interrupt", "cd_up", "reveal", "drain":
		return fmt.Errorf("效果 %q（技能 %s）: %w", eff.Type, skillID, ErrEffectNotImplemented)

	default:
		return fmt.Errorf("未知效果类型 %q（技能 %s）——禁止静默跳过: %w", eff.Type, skillID, ErrUnknownEffectType)
	}
}

// applyDamageHeal damage/heal 共用模板（镜像：damage 负值、heal 正值）：
// 公式求值 → 4 行（hit=true 进 3 受击）+ 15 iHpPercent 行（血量变化后百分比，
// 0 下限 / maxHP 上限钳制）。求值 0 拒绝（skillHandler 同口径：算不出值还发流
// 会静默劣化）；skillMaxDamage 封顶防异常配置打出天文数字（damage/heal 共用
// skillMaxDamage 上限，M5 如需分离再拆）；封顶后必 < MaxInt32，int32 收窄安全
// （skillHandler 同款：死分支检查已删，T3.3 打磨口径）。
func applyDamageHeal(ctx *TurnCtx, g *ActionGroup, eff Effect, skillID string, scope map[string]uint64, target int32, heal bool) error {
	expr, err := effectFormula(eff, skillID)
	if err != nil {
		return err
	}
	v, err := evalSkillExpr(expr, scope)
	if err != nil {
		return fmt.Errorf("效果 %q（技能 %s）公式求值失败: %w", eff.Type, skillID, err)
	}
	if v == 0 {
		return fmt.Errorf("效果 %q（技能 %s）公式求值为 0（scope=%v）", eff.Type, skillID, scope)
	}
	if v > skillMaxDamage {
		v = skillMaxDamage
	}
	amount := int32(v)
	// damage：4 行负值 + 血量负增量；heal：镜像取正
	rowVal, delta := -amount, -amount
	if heal {
		rowVal, delta = amount, amount
	}
	pct, err := hpPercentAfter(ctx, target, delta)
	if err != nil {
		return fmt.Errorf("效果 %q（技能 %s）: %w", eff.Type, skillID, err)
	}
	g.Rows = append(g.Rows, EffectRow{Target: target, Value: rowVal, Kind: "hp", Hit: true})
	g.Percents = append(g.Percents, PercentRow{Target: target, Prop: "iHpPercent", Value: pct})
	return nil
}

// applyDot dot 模板（设计 §4.7③）：施法回合只发 50 状态行（state/turns），
// 同时登记 LingerTick（公式 + 变量快照冻结）——每回合跳伤由引擎在回合收尾
// 按 Linger 表统一结算（基线 _fight_round_tail 末尾同款，见 fightturn.go
// tickLingers），回合数用尽自动 51 清除；漏跳伤 = 收尾没查 Linger 表
// （T4.6 单测锁定）。instant（施放当回合先结算一次）等语义属 M5 精确化，
// 本层不做。
func applyDot(ctx *TurnCtx, g *ActionGroup, eff Effect, skillID string, scope map[string]uint64, target int32) error {
	expr, err := effectFormula(eff, skillID)
	if err != nil {
		return err
	}
	state, err := effectString(eff, skillID, "state", true)
	if err != nil {
		return err
	}
	turns, ok, err := effectInt(eff, skillID, "turns")
	if err != nil {
		return err
	}
	if !ok || turns <= 0 {
		return fmt.Errorf("效果 %q（技能 %s）缺 turns 或非正数，dot 无法登记跳伤回合数", eff.Type, skillID)
	}
	g.Addons = append(g.Addons, AddonRow{Target: target, Key: state, Bout: &turns})
	ctx.AddLinger(LingerTick{Target: target, Key: state, Formula: expr, Rounds: turns, Scope: copyScope(scope)})
	return nil
}

// copyScope 公式变量快照（防外部 map 后续变更污染跳伤求值口径）。
func copyScope(scope map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(scope))
	for k, v := range scope {
		out[k] = v
	}
	return out
}

// applyBuffDebuff buff/debuff 共用模板：50/52 状态行（state/turns）+ 15 属性行
// （attr/value 可选——纯状态 buff 无 attr 只发 50 行；带 attr 缺 value 报错，
// 静默发 0 值行属配置残缺劣化）。
func applyBuffDebuff(g *ActionGroup, eff Effect, skillID string, target int32) error {
	state, err := effectString(eff, skillID, "state", true)
	if err != nil {
		return err
	}
	turns, hasTurns, err := effectInt(eff, skillID, "turns")
	if err != nil {
		return err
	}
	row := AddonRow{Target: target, Key: state}
	if hasTurns {
		row.Bout = &turns
	}
	g.Addons = append(g.Addons, row)

	attr, err := effectString(eff, skillID, "attr", false)
	if err != nil {
		return err
	}
	if attr == "" {
		return nil
	}
	value, ok, err := effectInt(eff, skillID, "value")
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("效果 %q（技能 %s）带 attr=%s 缺 value，15 属性行发不出", eff.Type, skillID, attr)
	}
	g.Percents = append(g.Percents, PercentRow{Target: target, Prop: attr, Value: value})
	return nil
}

// applyControl control 模板（设计 §4.7③）：50 状态行之外，必须在 TurnCtx 置
// FlagNoAct——下一回合 66 可操作列表生成时读取 Flags 过滤被控单位，控制自然
// 持续到 51 清除；漏控制 = 列表生成没查 Flags（T4.6 单测锁定）。
// 到期清理（T4.6 补设计缝隙）：带 turns 的控制同时登记 LingerTick（Formula 空、
// Flag=FlagNoAct），回合收尾统一递减，到 0 发 51 + ClearFlag——倒计时口径与
// 基线封印一致（XK_TIMED 同款：施放当回合尾即递减，turns=2 控住下一整回合）。
// 不带 turns 的控制不登记（无到期机制，持续到被驱散——M5 dispel 接入）。
func applyControl(ctx *TurnCtx, g *ActionGroup, eff Effect, skillID string, target int32) error {
	state, err := effectString(eff, skillID, "state", true)
	if err != nil {
		return err
	}
	turns, hasTurns, err := effectInt(eff, skillID, "turns")
	if err != nil {
		return err
	}
	row := AddonRow{Target: target, Key: state}
	if hasTurns {
		row.Bout = &turns
	}
	g.Addons = append(g.Addons, row)
	ctx.SetFlag(target, FlagNoAct)
	if hasTurns && turns > 0 {
		ctx.AddLinger(LingerTick{Target: target, Key: state, Rounds: turns, Flag: FlagNoAct})
	}
	return nil
}

// hpPercentAfter 血量变化后的 15 iHpPercent 行值（attackHandler/skillHandler 同
// 口径：int64 防回绕、伤害 0 下限、治疗 maxHP 上限钳制）。
func hpPercentAfter(ctx *TurnCtx, target int32, delta int32) (int32, error) {
	hp, maxHP, ok := ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return 0, fmt.Errorf("目标 %d 无血量信息", target)
	}
	remain := hp + delta
	if remain < 0 {
		remain = 0
	}
	if remain > maxHP {
		remain = maxHP
	}
	return int32(int64(remain) * 100 / int64(maxHP)), nil
}

// effectFormula 取公式参数：只接受已解析的表达式字符串；数字（JSON 解出的
// float64，即 skills.json 原始索引形态）报错——索引→表达式归调用侧（M5 技能
// 目录层），applyEffect 不猜语义。
func effectFormula(eff Effect, skillID string) (string, error) {
	v, ok := eff.Params["formula"]
	if !ok || v == nil {
		return "", fmt.Errorf("效果 %q（技能 %s）缺 formula 参数", eff.Type, skillID)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("效果 %q（技能 %s）的 formula 是 %T（疑似未解析的公式索引）——applyEffect 只接受表达式字符串，索引解析归调用侧", eff.Type, skillID, v)
	}
	return s, nil
}

// effectString 取字符串参数；required=true 时缺失报错，false 时缺失返回空串。
func effectString(eff Effect, skillID, key string, required bool) (string, error) {
	v, ok := eff.Params[key]
	if !ok || v == nil {
		if required {
			return "", fmt.Errorf("效果 %q（技能 %s）缺 %s 参数", eff.Type, skillID, key)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("效果 %q（技能 %s）的 %s 应为字符串，实得 %T", eff.Type, skillID, key, v)
	}
	return s, nil
}

// effectInt 取整数参数（JSON 数字解出 float64，这里收窄 int32 并校验无损）；
// 缺失返回 ok=false（可选参数用）。
func effectInt(eff Effect, skillID, key string) (int32, bool, error) {
	v, ok := eff.Params[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	f, ok := v.(float64)
	if !ok {
		return 0, false, fmt.Errorf("效果 %q（技能 %s）的 %s 应为数字，实得 %T", eff.Type, skillID, key, v)
	}
	n := int64(f)
	if n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false, fmt.Errorf("效果 %q（技能 %s）的 %s=%d 超出 int32", eff.Type, skillID, key, n)
	}
	return int32(n), true, nil
}
