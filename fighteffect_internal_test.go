package fs2server

// fighteffect_internal_test.go —— 效果闸① applyEffect 穷尽 switch 的单测与扫描测试
// （设计 §4.7①，Task 4.4）。
//
// 两层验证：
//  1. 五类真实映射（damage/heal/dot/buff+debuff/control）的 fixture 单测：
//     Effect → applyEffect → 断言 ActionGroup 行与引擎登记（Linger/Flags）；
//  2. 扫描测试：读 fs2_emu_dev/data/skills.json（Python 引擎配置，含 effects 20 类，
//     与 embed/data/skills_data.json 是两份数据——设计 §4.7① 根基事实），收集实际
//     出现的效果类型集合（含嵌套 on_death，设计 §4.7③ 递归同 switch），逐个喂给
//     applyEffect 断言命中命名 case——错误信息含"未知效果类型"即 default 触发，测试红。
//
// 跨仓数据路径说明：无现有测试引用 fs2_emu_dev 的先例，用相对路径
// ../fs2_emu_dev/data/skills.json（本包测试 cwd=fs2_server 根），文件不存在则
// t.Skip——防 CI/他人环境无该仓时红，防漂移断言只在本地有数据时生效。

import (
	"encoding/json"
	"errors"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"os"
	"strings"
	"testing"
)

// newEffectCtx 造一个带状态源桩的回合上下文：施法者 100001（iAttack 可调）、
// 敌 900001（血 5000/5000）、敌 900002（血 100/500）——复用 fighthandler 测试的
// 桩形状（stubUnitSource/newAttackCtx 同款站位与血量口径）。
func newEffectCtx(atk uint64) *TurnCtx {
	return newAttackCtx(atk)
}

// ---------- damage 映射 ----------

// TestApplyEffectDamageRow damage 模板：负 4 行（hit=true 进 3 受击）+ 15 iHpPercent
// 行（伤害后百分比，0 下限），与 attackHandler/skillHandler 的 damage 模板同构
// （设计 §4.7① damage/drain 模板；drain 本任务为占位，见 ErrEffectNotImplemented 注释）。
func TestApplyEffectDamageRow(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "damage", Params: map[string]any{"formula": "#k(iAttack)+100"}}
	if err := applyEffect(ctx, g, eff, "131010", map[string]uint64{"iAttack": 307}, 900001); err != nil {
		t.Fatalf("applyEffect(damage): %v", err)
	}
	if len(g.Rows) != 1 || len(g.Percents) != 2 {
		t.Fatalf("damage 应产出 1 条 4 行 + 2 条 15 行（iHp+iHpPercent），实得 rows=%d percents=%d", len(g.Rows), len(g.Percents))
	}
	r := g.Rows[0]
	if r.Target != 900001 || r.Value != -407 || r.Kind != "hp" || r.Crit || !r.Hit {
		t.Fatalf("damage 4 行不符: %+v", r)
	}
	// (5000-407)*100/5000 = 91.7 → battlePct 四舍五入 = 92（与 attackHandler 同口径）
	if p := g.Percents[0]; p.Target != 900001 || p.Prop != "iHp" || p.Value != 5000-407 {
		t.Fatalf("damage 15 iHp 绝对血量行不符: %+v", p)
	}
	if p := g.Percents[1]; p.Target != 900001 || p.Prop != "iHpPercent" || p.Value != battlePct(5000-407, 5000) {
		t.Fatalf("damage 15 行不符: %+v", p)
	}
}

// TestApplyEffectDamageFormulaIndexRejected formula 只接受已解析的表达式字符串；
// skills.json 原始形态是数字索引（M5 目录层解析），喂索引响亮报错不猜语义。
func TestApplyEffectDamageFormulaIndexRejected(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "damage", Params: map[string]any{"formula": float64(0)}}
	err := applyEffect(ctx, g, eff, "131010", nil, 900001)
	if err == nil || !strings.Contains(err.Error(), "formula") {
		t.Fatalf("数字索引 formula 应报错，实得 err=%v", err)
	}
}

// TestApplyEffectDamageMissingHPInfo 目标缺血量信息：M5 咽喉口径静默跳过（不发
// 血行/血条行）——目标解析层保证注册单位必有血量信息，未注册 id 只能来自异常
// 调用，跳过即暴露（不再以 error 中断整回合）。
func TestApplyEffectDamageMissingHPInfo(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "damage", Params: map[string]any{"formula": "1"}}
	if err := applyEffect(ctx, g, eff, "131010", nil, 999999); err != nil {
		t.Fatalf("未注册目标应静默跳过不报错，实得 %v", err)
	}
	if len(g.Rows)+len(g.Percents) != 0 {
		t.Fatalf("未注册目标不应产出任何行，实得 rows=%d percents=%d", len(g.Rows), len(g.Percents))
	}
}

// ---------- heal 映射 ----------

// TestApplyEffectHealRow heal 模板：正 4 行 + 15 iHpPercent 行（治疗后百分比，
// maxHP 上限钳制），与 damage 模板镜像（设计 §4.7① heal 模板）。
func TestApplyEffectHealRow(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "heal", Params: map[string]any{"formula": "#k(iAttack)*2"}}
	// 敌 900002 血 100/500：+614 请求但只能回 400（有效治疗=上限差，
	// 用户口径 2026-12-03：治疗行只发实际有效量）
	if err := applyEffect(ctx, g, eff, "142010", map[string]uint64{"iAttack": 307}, 900002); err != nil {
		t.Fatalf("applyEffect(heal): %v", err)
	}
	if len(g.Rows) != 1 || len(g.Percents) != 2 {
		t.Fatalf("heal 应产出 1 条 4 行 + 2 条 15 行（iHp+iHpPercent），实得 rows=%d percents=%d", len(g.Rows), len(g.Percents))
	}
	r := g.Rows[0]
	if r.Target != 900002 || r.Value != 400 || r.Kind != "hp" || r.Crit || !r.Hit {
		t.Fatalf("heal 4 行不符（应为有效治疗 400）: %+v", r)
	}
	if p := g.Percents[0]; p.Target != 900002 || p.Prop != "iHp" || p.Value != 500 {
		t.Fatalf("heal 15 iHp 绝对血量行不符（100+400=500）: %+v", p)
	}
	if p := g.Percents[1]; p.Target != 900002 || p.Prop != "iHpPercent" || p.Value != 100 {
		t.Fatalf("heal 15 行不符（应钳 100）: %+v", p)
	}
}

// ---------- dot 映射 ----------

// TestApplyEffectDotAddonAndLinger dot 模板：50 状态行（state/turns）+ 52 层数行
// （客户端 desc_ex「叠加层数：%s」靠 52 渲染，2026-12-15 用户反馈右键看不到层数）
// + 引擎 LingerTick 登记（设计 §4.7③——施法回合只发包，跳伤由回合头按 Linger 表结算）。
func TestApplyEffectDotAddonAndLinger(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "蝎子蛊", "turns": float64(3),
	}}
	if err := applyEffect(ctx, g, eff, "131010", map[string]uint64{"iAttack": 307}, 900001); err != nil {
		t.Fatalf("applyEffect(dot): %v", err)
	}
	if len(g.Addons) != 2 {
		t.Fatalf("dot 应产出 50 状态行 + 52 层数行（2 条），实得 %d", len(g.Addons))
	}
	a := g.Addons[0]
	if a.Target != 900001 || a.Key != "xiezigu" || a.Bout == nil || *a.Bout != 3 || a.Clear {
		t.Fatalf("dot 50 行不符: %+v", a)
	}
	l := g.Addons[1]
	if l.Key != "xiezigu" || len(l.Params) != 1 || l.Params[0] != 1 {
		t.Fatalf("dot 52 层数行不符（首挂应 1 层）: %+v", l)
	}
	if len(ctx.Lingers) != 1 {
		t.Fatalf("dot 应登记 1 条 LingerTick，实得 %d", len(ctx.Lingers))
	}
	lt := ctx.Lingers[0]
	if lt.Target != 900001 || lt.Key != "蝎子蛊" || lt.Formula != "#k(iAttack)*2" || lt.Rounds != 3 {
		t.Fatalf("LingerTick 不符: %+v", lt)
	}
}

// TestApplyEffectDotMissingState dot 缺 state/turns 即 error（state 是 50 行的
// addon_id、回合用尽发 51 的键，缺了必漏清理）。
func TestApplyEffectDotMissingState(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "dot", Params: map[string]any{"formula": "1", "turns": float64(3)}}
	if err := applyEffect(ctx, g, eff, "131010", nil, 900001); err == nil {
		t.Fatal("dot 缺 state 应报错")
	}
}

// ---------- buff/debuff 映射 ----------

// TestApplyEffectBuffDebuffRows buff/debuff 模板（同一 case）：50/52 状态行
// + 15 属性行（attr/value，设计 §4.7① buff/debuff 模板）。
func TestApplyEffectBuffDebuffRows(t *testing.T) {
	ctx := newEffectCtx(307)
	// buff：attr/value 都有
	g := &ActionGroup{}
	eff := Effect{Type: "buff", Params: map[string]any{
		"state": "xuli", "turns": float64(2), "attr": "iAttack", "value": float64(20),
	}}
	if err := applyEffect(ctx, g, eff, "111030", nil, 900001); err != nil {
		t.Fatalf("applyEffect(buff): %v", err)
	}
	if len(g.Addons) != 1 || g.Addons[0].Key != "xuli" || *g.Addons[0].Bout != 2 {
		t.Fatalf("buff 50 行不符: %+v", g.Addons)
	}
	if len(g.Percents) != 1 || g.Percents[0].Prop != "iAttack" || g.Percents[0].Value != 20 {
		t.Fatalf("buff 15 行不符: %+v", g.Percents)
	}

	// debuff：同 case，value 可为负
	g2 := &ActionGroup{}
	eff2 := Effect{Type: "debuff", Params: map[string]any{
		"state": "吸血蛊", "turns": float64(4), "attr": "iDefend", "value": float64(-20),
	}}
	if err := applyEffect(ctx, g2, eff2, "131030", nil, 900001); err != nil {
		t.Fatalf("applyEffect(debuff): %v", err)
	}
	if len(g2.Addons) != 1 || g2.Addons[0].Key != "xixuegu" {
		t.Fatalf("debuff 50 行不符: %+v", g2.Addons)
	}
	if len(g2.Percents) != 1 || g2.Percents[0].Prop != "iDefend" || g2.Percents[0].Value != -20 {
		t.Fatalf("debuff 15 行不符: %+v", g2.Percents)
	}

	// 纯状态 buff（无 attr）：只发 50 行，不发 15 行
	g3 := &ActionGroup{}
	eff3 := Effect{Type: "buff", Params: map[string]any{"state": "xuli", "turns": float64(1)}}
	if err := applyEffect(ctx, g3, eff3, "111030", nil, 900001); err != nil {
		t.Fatalf("applyEffect(buff 无 attr): %v", err)
	}
	if len(g3.Addons) != 1 || len(g3.Percents) != 0 {
		t.Fatalf("无 attr 的 buff 应只有 50 行，实得 addons=%d percents=%d", len(g3.Addons), len(g3.Percents))
	}
}

// TestApplyEffectBuffAttrWithoutValue buff 带 attr 缺 value：M5 语义变更——
// 破甲型（attr=iAttack 无 value，层数驱动）是合法配置，不再报错；属性行按
// 破甲口径（目标 iAttack×5%×层数）计算，目标无属性时发 0 值行。
func TestApplyEffectBuffAttrWithoutValue(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "buff", Params: map[string]any{"state": "xuli", "attr": "iAttack", "turns": float64(2)}}
	if err := applyEffect(ctx, g, eff, "111030", nil, 900001); err != nil {
		t.Fatalf("破甲型 buff（attr 缺 value）不应报错: %v", err)
	}
	if len(g.Percents) != 1 || g.Percents[0].Prop != "iAttack" {
		t.Fatalf("应产出破甲口径 15 行，实得 %+v", g.Percents)
	}
}

// ---------- control 映射 ----------

// TestApplyEffectControlAddonAndFlag control 模板：50 状态行 + TurnCtx 置
// FlagNoAct（设计 §4.7③——下一回合 66 可操作列表生成读 Flags 过滤被控单位）。
func TestApplyEffectControlAddonAndFlag(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "control", Params: map[string]any{"state": "seal", "turns": float64(1)}}
	if err := applyEffect(ctx, g, eff, "112080", nil, 900001); err != nil {
		t.Fatalf("applyEffect(control): %v", err)
	}
	if len(g.Addons) != 1 || g.Addons[0].Key != "seal" || g.Addons[0].Target != 900001 {
		t.Fatalf("control 50 行不符: %+v", g.Addons)
	}
	if !ctx.HasFlag(900001, FlagNoAct) {
		t.Fatal("control 应给目标置 FlagNoAct")
	}
}

// ---------- 占位类型 sentinel ----------

// placeholderEffectTypes 原 T4.4 的 14 类占位集合（M5 后全部真实实现，
// 本清单保留作扫描面：断言无一命中 ErrEffectNotImplemented/ErrUnknownEffectType）。
var placeholderEffectTypes = []string{
	"revive", "dispel", "purge", "spend", "copy_state", "restore_mp", "refresh",
	"shield", "gain", "taunt", "interrupt", "cd_up", "reveal", "drain",
}

// TestApplyEffectNoPlaceholderLeft M5 全量覆盖闸：原 14 类占位类型全部真实实现——
// 逐类型调用不得命中 ErrEffectNotImplemented（占位 sentinel 已死）也不得命中
// ErrUnknownEffectType（default 闸）；参数残缺报的参数错误属命名 case 行为。
func TestApplyEffectNoPlaceholderLeft(t *testing.T) {
	ctx := newEffectCtx(307)
	for _, ty := range placeholderEffectTypes {
		g := &ActionGroup{}
		eff := Effect{Type: ty}
		err := applyEffect(ctx, g, eff, "131100", nil, 900001)
		if errors.Is(err, ErrEffectNotImplemented) {
			t.Errorf("类型 %q 仍命中占位 sentinel——M5 未全量实现", ty)
		}
		if errors.Is(err, ErrUnknownEffectType) {
			t.Errorf("类型 %q 误命中 default 闸", ty)
		}
	}
}

// ---------- default 闸 ----------

// TestApplyEffectUnknownTypeError 表外类型触发 default 报错：errors.Is 判类型化
// sentinel ErrUnknownEffectType（防魔法串契约——生产文案一改闸不静默失效），
// 错误信息仍应保留类型与技能 id 定位信息，且不误判为占位 sentinel。
func TestApplyEffectUnknownTypeError(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	err := applyEffect(ctx, g, Effect{Type: "bogus"}, "131010", nil, 900001)
	if !errors.Is(err, ErrUnknownEffectType) {
		t.Fatalf("未知类型应触发 ErrUnknownEffectType，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "bogus") || !strings.Contains(err.Error(), "131010") {
		t.Fatalf("未知类型错误信息应含类型与技能 id：%v", err)
	}
	if errors.Is(err, ErrEffectNotImplemented) {
		t.Fatal("未知类型不应误判为占位 sentinel")
	}
}

// ---------- 扫描测试（设计 §4.7① 配套闸）----------

// scanEffectTypes 解析 skills.json，收集全部效果类型（顶层 effects 数组 +
// 嵌套 on_death 等递归子效果，设计 §4.7③"触发时仍走 applyEffect 递归"）。
// 只认带字符串 type 字段的节点（实证只有效果声明带该键，不会误收 target/bonus 等）。
func scanEffectTypes(t *testing.T, raw []byte) map[string]bool {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("skills.json 解析失败: %v", err)
	}
	found := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if ty, ok := x["type"].(string); ok {
				found[ty] = true
			}
			for _, sub := range x {
				walk(sub)
			}
		case []any:
			for _, sub := range x {
				walk(sub)
			}
		}
	}
	for _, sk := range doc {
		if m, ok := sk.(map[string]any); ok {
			walk(m["effects"])
		}
	}
	return found
}

// cannedEffectParams 扫描测试按类型喂最小参数：五类真实映射给能走通 case 的
// 最小配置，其余类型无参（命中占位 case 即可）。
func cannedEffectParams(ty string) map[string]any {
	switch ty {
	case "damage", "heal":
		return map[string]any{"formula": "1"}
	case "dot":
		return map[string]any{"formula": "1", "state": "蝎子蛊", "turns": float64(1)}
	case "buff", "debuff":
		return map[string]any{"state": "蝎子蛊", "turns": float64(1)}
	case "control":
		return map[string]any{"state": "seal", "turns": float64(1)}
	}
	return nil
}

// TestScanSkillsJSONEffectTypesCovered 扫描测试：skills.json 实际出现的效果类型
// 全部被 applyEffect 的命名 case 覆盖、default 不触发。判定法：逐类型带最小参数
// 调 applyEffect，errors.Is 命中 default 的类型化 sentinel ErrUnknownEffectType
// 即 default 被触发（测试红）——真实映射类型参数残缺报的参数错误、占位类型的
// sentinel 都属命名 case 行为，不算漏。
func TestScanSkillsJSONEffectTypesCovered(t *testing.T) {
	raw, err := os.ReadFile("../fs2_emu_dev/data/skills.json")
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("fs2_emu_dev 仓不在本地，跳过效果类型扫描测试")
		}
		t.Fatalf("读 skills.json 失败: %v", err)
	}
	found := scanEffectTypes(t, raw)
	if len(found) == 0 {
		t.Fatal("skills.json 未收集到任何效果类型（数据为空或结构变更）")
	}
	ctx := newEffectCtx(307)
	scope := map[string]uint64{"iAttack": 307}
	for ty := range found {
		g := &ActionGroup{}
		eff := Effect{Type: ty, Params: cannedEffectParams(ty)}
		err := applyEffect(ctx, g, eff, "131010", scope, 900001)
		if errors.Is(err, ErrUnknownEffectType) {
			t.Errorf("效果类型 %q（skills.json 实际出现）未被 switch 命名 case 覆盖（触发 default）", ty)
		}
	}
}

// ---------- 效果闸②：manifest 覆盖校验（设计 §4.7②，Task 4.5）----------
//
// 闸①封"类型→行映射缺失"（穷尽 switch），闸②封"handler 忘写效果"：对每个
// 多效果技能渲染 CastPlan，逐声明效果断言 planCovers——声明的每种效果都在
// 产出的行里有对应物。composer 不丢行（W1-W7 结构守卫只管顺序不管语义），
// 语义完整性由这条 manifest 断言兜底。
//
// 放置说明：applyEffect 未导出，闸②测试与其 fixture 渲染函数放根包 internal
// test（追加本文件），而非计划原文的 test/fighteffect_test.go 外部包。
// planCovers 签名含 ctx：dot 的 LingerTick 登记与 control 的 FlagNoAct 都在
// TurnCtx 上（引擎登记与产出行同时完成，§4.7③），CastPlan 结构里没有这两样，
// 不带 ctx 无法断言"登记存在"。

// planCovers 判定一个效果声明在 CastPlan（行结构）与引擎登记（ctx）里是否有
// 对应物（语义层检查，不经过解码——解码回环属闸 B/compareWithPlan）。
// 按效果类型分派，判定规则：
//
//	damage     → 存在负值 hp 行（4 行，任意目标——目标精确匹配归闸 B）
//	heal       → 存在正值 hp 行
//	dot        → 存在 50 状态行（state 匹配）+ ctx.Lingers 有登记
//	buff/debuff→ 存在 50 状态行（state 匹配）
//	control    → 存在 50 状态行（state 匹配）+ 存在单位带 FlagNoAct
//	其余类型   → true（"不适用"而非 false）：占位 14 类渲染即 sentinel 报错、
//	             不产出行（闸①测试锁定），manifest 层无可断言的对应物；表外
//	             未知类型渲染即 ErrUnknownEffectType 报错（渲染阶段先红），归
//	             闸① default 闸管辖。返回 true 避免闸②对这类效果误报。
func planCovers(ctx *TurnCtx, plan *CastPlan, eff Effect) bool {
	switch eff.Type {
	case "damage":
		return planHasHPRow(plan, func(v int32) bool { return v < 0 })
	case "heal":
		return planHasHPRow(plan, func(v int32) bool { return v > 0 })
	case "dot":
		key := effectStateKey(eff)
		if !planHasAddon(plan, wireStateKey(key)) {
			return false
		}
		return ctxHasLinger(ctx, key)
	case "buff", "debuff":
		return planHasAddon(plan, wireStateKey(effectStateKey(eff)))
	case "control":
		if !planHasAddon(plan, wireStateKey(effectStateKey(eff))) {
			return false
		}
		return ctxHasNoActFlag(ctx)
	default:
		// 占位 14 类与表外未知类型：true（"不适用"而非 false）——占位类型渲染
		// 即 sentinel 报错、不产出行（闸①锁定），未知类型渲染即 ErrUnknownEffectType
		// 报错（渲染阶段先红，归闸①管辖）。manifest 层对这类效果无可断言的
		// 对应物，返回 true 避免误报。
		return true
	}
}

// effectStateKey 取效果声明的 state 参数（50 状态行的 addon_id）；无该参数返回
// 空串（匹配退化为"任意状态行即可"）。
func effectStateKey(eff Effect) string {
	if s, ok := eff.Params["state"].(string); ok {
		return s
	}
	return ""
}

// wireStateKey 声明态键 → wire 行键（config.StatusWireKey 映射，无映射/已是英文键
// 原样返回）——声明用中文状态名、wire 行是映射后英文键，manifest 匹配必须
// 走同一条映射。
func wireStateKey(key string) string {
	if wire, ok := config.StatusWireKey(key); ok {
		return wire
	}
	return key
}

// planHasHPRow 遍历全部动作组的 4 行，断言存在满足谓词（damage 负值/heal 正值）
// 的 hp 行。
func planHasHPRow(plan *CastPlan, pred func(int32) bool) bool {
	for _, g := range plan.Groups {
		for _, r := range g.Rows {
			if r.Kind == "hp" && pred(r.Value) {
				return true
			}
		}
	}
	return false
}

// planHasAddon 遍历全部动作组的 50 状态行，断言存在未清除（Clear=false）且
// Key 匹配（key 为空串时不匹配 Key）的状态行。
func planHasAddon(plan *CastPlan, key string) bool {
	for _, g := range plan.Groups {
		for _, a := range g.Addons {
			if !a.Clear && (key == "" || a.Key == key) {
				return true
			}
		}
	}
	return false
}

// ctxHasLinger 断言 ctx.Lingers 有 dot 登记（key 非空时按 Key 匹配）——
// 施法回合只发 50 行，跳伤靠 Linger 表（§4.7③），漏登记 = 回合头无从跳伤。
func ctxHasLinger(ctx *TurnCtx, key string) bool {
	for _, lt := range ctx.Lingers {
		if key == "" || lt.Key == key {
			return true
		}
	}
	return false
}

// ctxHasNoActFlag 断言存在单位带 FlagNoAct——control 的引擎登记（§4.7③，
// 下一回合 66 可操作列表生成读取）。ctx.flags 为同包未导出字段，internal test
// 直接遍历。
func ctxHasNoActFlag(ctx *TurnCtx) bool {
	for _, flags := range ctx.flags {
		if flags[FlagNoAct] {
			return true
		}
	}
	return false
}

// renderSkillEffects 标准渲染 fixture：模拟 handler 把技能声明的每个效果逐个
// 映射进 CastPlan 首组（applyEffect 单目标口径：调用侧解析目标后逐效果调用，
// 一个多效果技能的多条效果 append 进同一动作组）。占位类型（sentinel）跳过
// 不渲染——闸②对其断言"不适用"，sentinel 行为由闸①测试锁定；其余渲染错误
// 即 fatal（渲染失败时 manifest 断言无意义）。
func renderSkillEffects(t *testing.T, ctx *TurnCtx, plan *CastPlan, skillID string, scope map[string]uint64, target int32, effects []Effect) {
	t.Helper()
	if len(plan.Groups) == 0 {
		plan.Groups = append(plan.Groups, ActionGroup{})
	}
	for _, eff := range effects {
		err := applyEffect(ctx, &plan.Groups[0], eff, skillID, scope, target)
		if errors.Is(err, ErrEffectNotImplemented) {
			continue
		}
		if err != nil {
			t.Fatalf("渲染技能 %s 效果 %q 失败: %v", skillID, eff.Type, err)
		}
	}
}

// renderSkillEffectsMissingLast 劣质渲染 fixture：模拟"handler 忘写效果"——
// 故意丢弃最后一个声明效果，只渲染其余效果（漏效果演示专用，非生产代码）。
func renderSkillEffectsMissingLast(t *testing.T, ctx *TurnCtx, plan *CastPlan, skillID string, scope map[string]uint64, target int32, effects []Effect) {
	t.Helper()
	if len(effects) <= 1 {
		t.Fatal("劣质渲染 fixture 需要多效果技能（否则无效果可漏）")
	}
	renderSkillEffects(t, ctx, plan, skillID, scope, target, effects[:len(effects)-1])
}

// TestManifestCatchesMissingEffect 漏效果演示（闸②机制固化）：劣质渲染漏掉
// 控制效果后，planCovers 必须对被漏的效果报 false——handler 忘写效果 = 测试红
// （设计 §4.7②"语义完整性由 manifest 测试兜底"）。control 被漏时 50 行与
// FlagNoAct 两条判定路径同时缺失，演示最典型的漏法。
// 合成 fixture 说明：skills.json 全部 111 个技能中不存在 damage+control 组合，
// 990001 为测试专用合成 id（真实技能 id 与效果组合不符会误导后续对照，评审修正）。
func TestManifestCatchesMissingEffect(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	plan := &CastPlan{CasterID: 100001, SkillID: "990001", Force: 2, Order: 13}
	effects := []Effect{
		{Type: "damage", Params: map[string]any{"formula": "#k(iAttack)+100"}},
		{Type: "control", Params: map[string]any{"state": "seal", "turns": float64(1)}},
	}
	renderSkillEffectsMissingLast(t, ctx, plan, "990001", map[string]uint64{"iAttack": testIAttack}, 900001, effects)
	// 未漏的效果不受劣质渲染殃及，仍应覆盖
	if !planCovers(ctx, plan, effects[0]) {
		t.Fatal("已渲染的 damage 效果应被 planCovers 覆盖")
	}
	// 被漏的 control 必须被抓住
	if planCovers(ctx, plan, effects[1]) {
		t.Fatal("漏渲染的 control 效果未被 manifest 校验抓住——效果闸②失效")
	}
}

// manifestAssertCovers 逐声明效果断言 planCovers（manifest 覆盖断言本体，
// 设计 §4.7② 伪码 for eff := range skill.Effects: assert planCovers(plan, eff)）。
func manifestAssertCovers(t *testing.T, ctx *TurnCtx, plan *CastPlan, effects []Effect) {
	t.Helper()
	for i, eff := range effects {
		if !planCovers(ctx, plan, eff) {
			t.Errorf("技能 %s 声明效果 #%d %q 在 CastPlan 行/引擎登记中无对应物（manifest 覆盖失败）", plan.SkillID, i, eff.Type)
		}
	}
}

// TestManifestDamagePlusControl 合成组合：伤害+控制。skills.json 全部 111 个
// 技能中不存在 damage+control 组合（该组合为闸②覆盖所需），990001 为测试专用
// 合成 id——效果组合按闸②判定路径构造，非真实技能配置（评审修正）。
func TestManifestDamagePlusControl(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	plan := &CastPlan{CasterID: 100001, SkillID: "990001", Force: 2, Order: 13}
	effects := []Effect{
		{Type: "damage", Params: map[string]any{"formula": "#k(iAttack)+100"}},
		{Type: "control", Params: map[string]any{"state": "seal", "turns": float64(1)}},
	}
	renderSkillEffects(t, ctx, plan, "990001", map[string]uint64{"iAttack": testIAttack}, 900001, effects)
	manifestAssertCovers(t, ctx, plan, effects)
}

// TestManifestDamagePlusDot 多效果组合②伤害+dot（真实技能 143010 百步穿杨，
// skills.json 实证 effects=[damage(formula:0), dot(state:毒箭,turns:3,hit_chance:66)]；
// formula 索引→表达式归 M5 目录层，fixture 按已解析口径喂表达式字符串）：
// damage → 负 4 行；dot → 50 状态行（state 匹配）+ LingerTick 登记（跳伤靠
// 引擎回合头结算，§4.7③）。
func TestManifestDamagePlusDot(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	plan := &CastPlan{CasterID: 100001, SkillID: "143010", Force: 2, Order: 13}
	effects := []Effect{
		{Type: "damage", Params: map[string]any{"formula": "#k(iAttack)+100"}},
		{Type: "dot", Params: map[string]any{
			"formula": "#k(iAttack)*2", "state": "毒箭", "turns": float64(3),
		}},
	}
	renderSkillEffects(t, ctx, plan, "143010", map[string]uint64{"iAttack": testIAttack}, 900001, effects)
	manifestAssertCovers(t, ctx, plan, effects)
}

// TestManifestHealPlusDispel 多效果组合③治疗+驱散（真实技能 132060 春冰咒，
// skills.json 实证 effects=[heal(formula:0,per_positive:0.2), dispel(count:-1)]；
// per_positive/count 属 M5 语义精确化，本层 fixture 只取 formula 与类型）：
// heal → 正 4 行（治疗目标 100001 自疗，血 12800/12800，maxHP 上限钳制不影响
// 行值符号）；dispel 为占位类型——渲染跳过（sentinel，闸①锁定），planCovers
// 返回 true 表"不适用"而非 false（manifest 层无可断言的对应物，M5 充实后此
// 断言自然变为真实 51 清除行校验）。
func TestManifestHealPlusDispel(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	// 目标非满血（差额 2800）：满血时主动治疗不产行（用户口径 2026-12-03）。
	ctx.src.(*stubUnitSource).hps[100001] = [2]int32{10000, 12800}
	plan := &CastPlan{CasterID: 100001, SkillID: "132060", Force: 1, Order: 8}
	effects := []Effect{
		{Type: "heal", Params: map[string]any{"formula": "#k(iAttack)*2"}},
		{Type: "dispel"},
	}
	renderSkillEffects(t, ctx, plan, "132060", map[string]uint64{"iAttack": testIAttack}, 100001, effects)
	manifestAssertCovers(t, ctx, plan, effects)
}

// ---------- 块 E：西风烈爆炸 ----------

// TestApplyExplodeHitsAround3x3 爆炸（块 E 验收）：主目标带星落、bonus.explode
// 为**空声明**（真实数据 141050 就是 `"explode": {}`）时，仍对周围 3x3 内其他
// 敌方各造成与主伤害相同的伤害，随后清除星落；中心本体不重复结算、范围外不受击。
//
// 旧实现两处根因：空声明经 parseTargetSpec 返回空 spec 覆盖默认 area 声明 →
// 选择器退化 single 只返回中心、中心又被跳过 → 爆炸 0 目标（20:56 样本
// 900004/900005 未受击）；伤害读 env.LastValue 而非最终主伤害。
func TestApplyExplodeHitsAround3x3(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	// 900001 在 order13=(2,2)；3x3 内另 5 格：900002(order8=(1,2))、
	// 900003(18=(3,2))、900004(12=(2,1))、900005(14=(2,3))、900006(7=(1,1))。
	// 范围外：900007(order3=(0,2))，行距中心 2 格。
	for _, c := range []struct {
		id    int32
		order int32
	}{
		{900003, 18}, {900004, 12}, {900005, 14}, {900006, 7}, {900007, 3},
	} {
		ctx.RegisterAt(c.id, UnitEnemy, 2, c.order)
		src.hps[c.id] = [2]int32{fightEnemyHP, fightEnemyHP}
	}
	ctx.AddState(900001, &activeState{Key: "星落", Turns: 4})

	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: 100001, SkillID: "1410502",
		Scope:    map[string]uint64{"iAttack": testIAttack},
		CmdForce: 2, CmdOrder: 13,
		GroupSpec: &targetSpec{Side: "enemy", Selector: "single"},
	}
	e := &engine{ctx: ctx, g: g, env: env}
	def := Effect{Type: "damage", Params: map[string]any{
		"formula": "#k(iAttack)+282", // 307+282=589，与 20:56 样本主伤害同量级
		"bonus": map[string]any{
			"when":          map[string]any{"target_has_state": "星落"},
			"multiply":      float64(1),
			"explode":       map[string]any{}, // 真实数据 141050 的空声明形态
			"consume_state": "星落",
		},
	}}
	if err := e.applyDamage(def); err != nil {
		t.Fatalf("applyDamage(西风烈): %v", err)
	}
	// 主伤害 589：中心 1 次 + 3x3 内其他 5 个敌方各 1 次；范围外 0 次。
	hits := map[int32][]int32{}
	for _, r := range g.Rows {
		if r.Kind == "hp" {
			hits[r.Target] = append(hits[r.Target], r.Value)
		}
	}
	for _, id := range []int32{900001, 900002, 900003, 900004, 900005, 900006} {
		v := hits[id]
		if len(v) != 1 || v[0] != -589 {
			t.Fatalf("目标 %d 应恰受 1 次 -589（主伤害或等额爆炸），实得 %v；全部=%v", id, v, hits)
		}
	}
	if len(hits[900007]) != 0 {
		t.Fatalf("3x3 范围外 900007 不应受爆炸，实得 %v", hits[900007])
	}
	if len(hits) != 6 {
		t.Fatalf("爆炸应命中 6 个单位（中心+周围 5），实得 %v", hits)
	}
	// 爆炸后清除主目标星落（consume_state）
	if ctx.HasState(900001, "星落") {
		t.Fatal("爆炸后应清除主目标的星落状态（consume_state）")
	}
}

// ---------- 块 C/D：星落 30% 转化治疗 ----------

// TestApplyHealRatioSingleTarget 星落 30% 转化（数据 heal.target.count:1）：
// ratio 分支金额 = round(DealtTotal×0.3)，且只治目标列表里的 1 个（血量最低），
// 不再对全部己方单位各发一份全额（旧实现无 count → 玩家+法宝各 392 的根因）。
func TestApplyHealRatioSingleTarget(t *testing.T) {
	ctx := newEffectCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	// 己方：玩家 100001 血量 10%（最低）；灵兽 100002 满血陪跑（旧实现也被治）。
	src.hps[100001] = [2]int32{1280, 12800}
	ctx.RegisterAt(100002, UnitSummon, 1, 7)
	src.hps[100002] = [2]int32{100, 100}

	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: 100001, SkillID: "1410203",
		Scope:    map[string]uint64{"iAttack": testIAttack},
		CmdForce: 2, CmdOrder: 13,
		GroupSpec:  &targetSpec{Side: "enemy", Selector: "single"},
		DealtTotal: 1308, // 4 目标 × 327 即时伤害（20:38 样本口径）
	}
	e := &engine{ctx: ctx, g: g, env: env}
	def := Effect{Type: "heal", Params: map[string]any{
		"ratio": float64(0.3),
		"target": map[string]any{
			"side": "ally", "selector": "sort", "by": "hp_percent", "order": "asc", "count": float64(1),
		},
	}}
	if err := e.applyHeal(def); err != nil {
		t.Fatalf("applyHeal(星落 30%%): %v", err)
	}
	hpRows := []EffectRow{}
	for _, r := range g.Rows {
		if r.Kind == "hp" {
			hpRows = append(hpRows, r)
		}
	}
	// 1308×0.3 = 392.4 → round 392
	if len(hpRows) != 1 || hpRows[0].Target != 100001 || hpRows[0].Value != 392 {
		t.Fatalf("星落转化应只治血量最低的 100001 共 +392，实得 %v", hpRows)
	}
	if len(g.Percents) != 2 || g.Percents[0].Target != 100001 ||
		g.Percents[0].Prop != "iHp" || g.Percents[0].Value != 1672 ||
		g.Percents[1].Prop != "iHpPercent" || g.Percents[1].Value != 13 {
		t.Fatalf("应只产出 1 组治疗血量行（iHp=1672 + iHpPercent=13），实得 %v", g.Percents)
	}
}

// TestApplyTransferState 魂族 4845 召梦：把目标灵兽身上的梦魇转移到施法者。
// 权威依据 by_id["4845"].desc：按 100*0.5^(iJingjie-5)% 几率转移，源状态消失。
func TestApplyTransferState(t *testing.T) {
	ctx := newEffectCtx(307)
	// 敌方 900001 带梦魇（攻击+15% 属性快照 + 3 回合 Linger）。
	ctx.AddState(900001, &activeState{
		Key: "梦魇", Turns: 3, Negative: false,
		Attrs: map[string]int32{"iAttack": 150, "iQianghuo": 150},
	})
	ctx.AddLinger(LingerTick{Target: 900001, Key: "梦魇", Rounds: 3, Formula: ""})

	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: 100001, SkillID: "4845",
		// iJingjie=5 → 100*0.5^0 = 100%，必中，消除随机性。
		Scope:    map[string]uint64{"iJingjie": 5},
		CmdForce: 2, CmdOrder: 13,
		GroupSpec: &targetSpec{Side: "enemy", Selector: "single"},
	}
	e := &engine{ctx: ctx, g: g, env: env}
	def := Effect{Type: "transfer_state", Params: map[string]any{
		"state": "梦魇", "formula": "100*0.5^(#k(iJingjie)-5)",
	}}
	if err := e.applyTransferState(def); err != nil {
		t.Fatalf("applyTransferState: %v", err)
	}
	// 施法者获得梦魇（含属性快照）。
	st := ctx.FindState(100001, "梦魇")
	if st == nil {
		t.Fatal("施法者应获得转移的梦魇状态")
	}
	if st.Attrs["iAttack"] != 150 {
		t.Errorf("转移应带属性快照 iAttack=150，实得 %v", st.Attrs)
	}
	// 源状态消失（转移而非复制）。
	if ctx.FindState(900001, "梦魇") != nil {
		t.Error("目标身上的梦魇应被移除（转移语义）")
	}
	// 51 清除行发给源目标。
	// wire key 经 config.StatusWireKey 映射为 mengyan（fight_status addon_id）。
	cleared := false
	for _, a := range g.Addons {
		if a.Target == 900001 && (a.Key == "梦魇" || a.Key == "mengyan") && a.Clear {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("应有发给目标的 51 清除行，实得 addons=%+v", g.Addons)
	}
}

// TestZhaomeng4845DataDriven 数据驱动守卫：4845 召梦的 effect_defs 必须是
// transfer_state 且带 state/formula（不是硬编码在引擎里）；引擎从数据取参数
// 走通用原语，desc「按几率把敌方灵兽梦魇转移到自己」才有权威依据。
func TestZhaomeng4845DataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	defs := data.EffectDefsOf("4845")
	if len(defs) == 0 {
		t.Fatal("4845 召梦缺 effect_defs")
	}
	def := defs[0]
	if def.Type != "transfer_state" {
		t.Fatalf("4845 应为 transfer_state 数据驱动，实得 %q", def.Type)
	}
	st, _ := def.Params["state"].(string)
	if st != "梦魇" {
		t.Errorf("4845 应声明 state=梦魇，实得 %v", def.Params["state"])
	}
	if f, _ := def.Params["formula"].(string); f == "" {
		t.Error("4845 缺 transfer_state 几率公式 formula")
	}
	// 从数据直接走引擎分发（不经静态技能分支）。
	ctx := newEffectCtx(307)
	ctx.AddState(900001, &activeState{Key: "梦魇", Turns: 3, Attrs: map[string]int32{"iAttack": 150}})
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 100001, SkillID: "4845", Scope: map[string]uint64{"iJingjie": 5},
		CmdForce: 2, CmdOrder: 13, // 点选 900001（force=2, order=13）
		GroupSpec: &targetSpec{Side: "enemy", Selector: "single"},
	}}
	if err := e.applyOne(def); err != nil {
		t.Fatalf("4845 数据驱动执行失败: %v", err)
	}
	if ctx.FindState(100001, "梦魇") == nil {
		t.Error("4845 数据驱动未把梦魇转移到施法者")
	}
	if ctx.FindState(900001, "梦魇") != nil {
		t.Error("4845 数据驱动未清除源目标梦魇")
	}
}

// TestPetBiasBatchDataGuards 宠物技能偏差修复数据守卫：12 条纯数据修正均有
// 权威 desc 依据，防止后续数据导出回滚这些声明。
func TestPetBiasBatchDataGuards(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	D := data.ByID
	defs := func(k string) []skillpkg.EffectDef {
		v := D[k]
		if v == nil {
			t.Fatalf("%s 缺 by_id 条目", k)
		}
		return v.EffectDefs
	}
	js := func(d []skillpkg.EffectDef) string {
		b, _ := json.Marshal(d)
		return string(b)
	}
	// 38: 910/911/912/913 MIN2（权威 desc MIN2(iGrade,120)）
	for _, k := range []string{"9106", "9116", "9126", "9136"} {
		if !strings.Contains(js(defs(k)), "MIN2(#k(iGrade))(120)") {
			t.Errorf("%s stat_mod 应用 MIN2(iGrade,120)", k)
		}
	}
	// 16: 658 震慑 turns=1（bout_last=1）
	if !strings.Contains(js(defs("6585")), `"turns":1`) {
		t.Error("6585 震慑 turns 应为 1")
	}
	// 7: 624/625 驱鬼 对魂族+50%
	for _, k := range []string{"6245", "6255"} {
		s := js(defs(k))
		if !strings.Contains(s, `"target_race":"魂"`) || !strings.Contains(s, `"multiply":1.5`) {
			t.Errorf("%s 应有 bonus target_race=魂 multiply=1.5", k)
		}
	}
	// 21: 201 灵魂隔断 目标灵兽
	if !strings.Contains(js(defs("2015")), `"cond_unit_type":"summon"`) {
		t.Error("2015 目标应限定 summon")
	}
	// 50: 766/767 陪葬 MAX5 阈值 + 非玩家单位
	for _, k := range []string{"7665", "7675"} {
		s := js(defs(k))
		if !strings.Contains(s, "only_if_target_hp_below_formula") || !strings.Contains(s, "MAX5(") {
			t.Errorf("%s 应有 MAX5 血量阈值", k)
		}
	}
	// 51/57: 耗费所有气血 = hp_cost formula
	for _, k := range []string{"7705", "7935", "8045"} {
		if !strings.Contains(js(defs(k)), `"formula":"#k(iHp)"`) {
			t.Errorf("%s hp_cost 应为 #k(iHp)", k)
		}
	}
	// 57: 报恩 对毁劫无效
	for _, k := range []string{"7935", "8045"} {
		if !strings.Contains(js(defs(k)), `"exclude_state":["毁劫"]`) {
			t.Errorf("%s 应 exclude_state 毁劫", k)
		}
	}
	// 29: 481/482 目标灵兽 CD+1 + 梦魇额外+1
	for _, k := range []string{"4815", "4825"} {
		if !strings.Contains(js(defs(k)), `"cond_state":["梦魇"]`) {
			t.Errorf("%s 应有梦魇额外 CD+1", k)
		}
	}
	// 31: 479 索命 消耗梦魇 + 玩家单位
	{
		s := js(defs("4795"))
		if !strings.Contains(s, `"require_caster_state":"梦魇"`) || !strings.Contains(s, `"cond_unit_type":"hero"`) {
			t.Error("4795 应消耗梦魇且目标为玩家单位")
		}
	}
	// 32: 477/478 还阳 消耗梦魇
	for _, k := range []string{"4775", "4785"} {
		if !strings.Contains(js(defs(k)), `"require_caster_state":"梦魇"`) {
			t.Errorf("%s 应消耗梦魇", k)
		}
	}
	// 33: 483/513 魂类灵兽限定
	for _, k := range []string{"4835", "5135"} {
		if !strings.Contains(js(defs(k)), `"cond_races":["魂"]`) {
			t.Errorf("%s 应限定魂族灵兽", k)
		}
	}
}

// TestMingjianNoStealthDataDriven 638/656 明鉴「持续2回合无法隐身」数据驱动守卫：
// 明鉴状态由数据声明 block_stealth trait，隐身状态由数据声明 stealth trait；
// 引擎只认 trait 交集，不认技能 id（禁止静态构建技能效果）。
func TestMingjianNoStealthDataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	defWithTrait := func(skill, trait string) skillpkg.EffectDef {
		for _, d := range data.EffectDefsOf(skill) {
			if tr, ok := d.Params["traits"].([]any); ok {
				for _, x := range tr {
					if s, ok := x.(string); ok && s == trait {
						return d
					}
				}
			}
		}
		t.Fatalf("%s 缺 traits 含 %q 的 effect_def", skill, trait)
		return skillpkg.EffectDef{}
	}
	traitsOf := func(d skillpkg.EffectDef) []string {
		var out []string
		if tr, ok := d.Params["traits"].([]any); ok {
			for _, x := range tr {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
		}
		return out
	}
	// 明鉴两技能都必须声明 block_stealth 状态
	for _, k := range []string{"6385", "6565"} {
		d := defWithTrait(k, "block_stealth")
		if st, _ := d.Params["state"].(string); st != "明鉴" {
			t.Errorf("%s 互斥状态名应为明鉴，实得 %q", k, st)
		}
	}
	// 全部隐身来源都必须声明 stealth（云归/道生一/断后/隐身/巧击）
	for _, k := range []string{"1231001", "1610801", "8035", "3145", "3235"} {
		defWithTrait(k, "stealth")
	}
	mj, ys := defWithTrait("6385", "block_stealth"), defWithTrait("1231001", "stealth")
	mjState, _ := mj.Params["state"].(string)
	ysState, _ := ys.Params["state"].(string)
	ctx := newEffectCtx(307)
	e := &engine{ctx: ctx, g: &ActionGroup{}}
	// 带明鉴的目标禁止挂隐身（状态行与控制标记都不应出现）
	e.applyState(900001, mjState, 2, true, traitsOf(mj), nil, mj.Params)
	e.applyState(900001, ysState, 3, false, traitsOf(ys), nil, ys.Params)
	if ctx.FindState(900001, ysState) != nil {
		t.Errorf("明鉴状态下不应挂上隐身（state=%s）", ysState)
	}
	if ctx.HasFlag(900001, FlagUntargetable) {
		t.Error("明鉴状态下不应获得 untargetable 标记")
	}
	for _, a := range e.g.Addons {
		if a.Target == 900001 {
			w, _ := config.StatusWireKey(ysState)
			if a.Key == w && !a.Clear {
				t.Errorf("明鉴状态下不应发隐身状态行，实得 %+v", a)
			}
		}
	}
	// 无明鉴的目标仍可隐身（反例守卫：闸不能泛化成全局禁隐身）
	e.applyState(900002, ysState, 3, false, traitsOf(ys), nil, ys.Params)
	if ctx.FindState(900002, ysState) == nil {
		t.Errorf("无明鉴目标应可隐身（state=%s）", ysState)
	}
	if !ctx.HasFlag(900002, FlagUntargetable) {
		t.Error("无明鉴目标挂隐身应获得 untargetable 标记")
	}
}

// TestZuiShengHealDownPctFormulaDataDriven 173 醉生：desc「受治疗效果降低
// 0.5^(境界-5)*50%」——数值必须由数据公式声明，引擎按施法时属性快照求值，
// 不硬编码满级 50。
func TestZuiShengHealDownPctFormulaDataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	var def skillpkg.EffectDef
	found := false
	for _, d := range data.ByID["1735"].EffectDefs {
		if st, _ := d.Params["state"].(string); st == "醉生" {
			def, found = d, true
		}
	}
	if !found {
		t.Fatal("1735 缺醉生状态声明")
	}
	if f, _ := def.Params["heal_down_pct_formula"].(string); f != "0.5^(#k(iJingjie)-5)*50" {
		t.Errorf("醉生降治疗应数据声明权威公式，实得 %q", f)
	}
	ctx := newEffectCtx(307)
	// 900002 血量差拉到 4900，避免 1000 治疗被 500 上限钳制掩盖降幅
	ctx.src.(*stubUnitSource).hps[900002] = [2]int32{100, 5000}
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 100001, SkillID: "1735", Scope: map[string]uint64{"iJingjie": 5},
		CmdForce: 2, CmdOrder: 13, GroupSpec: &targetSpec{Side: "enemy", Selector: "single"},
	}}
	if err := e.applyOne(def); err != nil {
		t.Fatalf("醉生数据驱动执行失败: %v", err)
	}
	st := ctx.FindState(900001, "醉生")
	if st == nil {
		t.Fatal("醉生状态未挂上")
	}
	pct, ok := stateParamFloat(st.Params, "heal_down_pct")
	if !ok || pct != 50 {
		t.Errorf("境界 5 应求值得 50%%，实得 %v (ok=%v)", pct, ok)
	}
	// 900001 满血（5000/5000）不产生有效治疗，用 900002（100/500）验证咽喉
	e.applyState(900002, "醉生", 2, true, nil, nil, st.Params)
	if got := e.emitHeal(900002, 1000, true); got != 500 {
		t.Errorf("醉生应使 1000 直接治疗降为 500，实得 %d", got)
	}
}

// TestSummonDeathHooksDataDriven 特化 death 钩子参数数据化守卫：495 重生 /
// 375/385 同仇敌忾的几率基数、递减幅度、衰减资源键与复活效果声明必须来自
// skills_data.json（权威 desc），Go 钩子不再静态构建技能效果。
func TestSummonDeathHooksDataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	check := func(id string, base, decay float64, res string) map[string]any {
		v := data.ByID[id]
		if v == nil || v.Hook == nil {
			t.Fatalf("%s 缺 hook 数据声明", id)
		}
		h := v.Hook
		if h["on"] != "death" {
			t.Errorf("%s hook.on 应为 death，实得 %v", id, h["on"])
		}
		if b, _ := h["chance_base"].(float64); b != base {
			t.Errorf("%s 几率基数应为 %v，实得 %v", id, base, b)
		}
		if d, _ := h["decay"].(float64); d != decay {
			t.Errorf("%s 递减幅度应为 %v，实得 %v", id, decay, d)
		}
		if r, _ := h["decay_resource"].(string); r != res {
			t.Errorf("%s 衰减资源键应为 %s，实得 %v", id, res, r)
		}
		return h
	}
	h495 := check("495", 30, 20, "cs_decay")
	raw, ok := h495["effects"].([]any)
	if !ok || len(raw) == 0 {
		t.Fatal("495 重生缺 effects 数据声明")
	}
	defs := effectsFromJSON(raw)
	if len(defs) == 0 || defs[0].Type != "revive" {
		t.Fatalf("495 重生效果应为 revive，实得 %+v", defs)
	}
	if f, _ := defs[0].Params["formula"].(string); f != "200000" {
		t.Errorf("495 复活量应为权威 200000，实得 %q", f)
	}
	// 375/385 递减 20% 是 desc 明文（"本技能成功后技能几率下降20%"）
	check("375", 60, 20, "tc_decay")
	check("385", 100, 20, "tc_decay")
}

// TestHuzhuShareDamage 护主 771/772 desc「主人降低X%伤害，施术者将受到Y%伤害」
// 数据驱动：目标减伤 + 施术者（施加者）承伤，走 emitDamage 咽喉（不是回血）。
func TestHuzhuShareDamage(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for _, c := range []struct {
		id  string
		pct float64
	}{{"7715", 60}, {"7725", 90}} {
		found := false
		for _, e := range data.ByID[c.id].EffectDefs {
			if e.Params["state"] == "护主" {
				if v, _ := e.Params["share_to_caster_pct"].(float64); v != c.pct {
					t.Errorf("%s 护主代受比例应为 %v，实得 %v", c.id, c.pct, v)
				}
				found = true
			}
		}
		if !found {
			t.Errorf("%s 缺护主状态声明", c.id)
		}
	}
	// 端到端：主人（100001）带护主，施加者宠物（100002）在别处；敌人打主人
	ctx := newEffectCtx(307)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iAttack": 100}, 100002: {"iAttack": 100}},
		hps:   map[int32][2]int32{100001: {10000, 10000}, 100002: {10000, 10000}, 900001: {10000, 10000}},
	})
	ctx.RegisterAt(100002, UnitSummon, 1, 10)
	ctx.AddState(100001, &activeState{Key: "护主", Turns: 3, Params: map[string]any{
		"share_to_caster_pct": float64(60), "__caster": float64(100002),
	}})
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{Caster: 900001, SkillID: "test"}}
	e.emitDamage(100001, 1000, false)
	// 主人只受 400，施术者承担 600（emitDamage 只产血行，落库在 castPlan）
	masterCut, casterCut := int32(0), int32(0)
	for _, r := range g.Rows {
		if r.Kind != "hp" || r.Value >= 0 {
			continue
		}
		if r.Target == 100001 {
			masterCut = -r.Value
		}
		if r.Target == 100002 {
			casterCut = -r.Value
		}
	}
	if masterCut != 400 {
		t.Errorf("护主应让主人只受 400，实得 %d（rows=%+v）", masterCut, g.Rows)
	}
	if casterCut != 600 {
		t.Errorf("护主施术者应承担 600，实得 %d（rows=%+v）", casterCut, g.Rows)
	}
}

// hpOf 测试辅助：从 ctx 读当前气血
func hpOf(ctx *TurnCtx, fid int32) int32 {
	hp, _, _ := ctx.HPInfoOf(fid)
	return hp
}

// TestHPCostDeathBranch 致死分支数据守卫：174/175 沸血、189/190 焚魄追加
// cond.caster_dying 伤害；785/786 自焚追加 cond.caster_dying 的 3*3 治疗/回蓝。
func TestHPCostDeathBranch(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	hasDying := func(k string, typ string) bool {
		for _, e := range data.ByID[k].EffectDefs {
			if e.Type == typ {
				if m, ok := e.Params["cond"].(map[string]any); ok {
					if d, ok2 := m["caster_dying"].(bool); ok2 && d {
						return true
					}
				}
			}
		}
		return false
	}
	for _, k := range []string{"1741", "1745", "1751", "1755", "1891", "1895", "1901", "1905"} {
		if !hasDying(k, "damage") {
			t.Errorf("%s 缺致死追加 damage（cond.caster_dying）", k)
		}
	}
	for _, k := range []string{"7851", "7855", "7861", "7865"} {
		if !hasDying(k, "heal") || !hasDying(k, "restore_mp") {
			t.Errorf("%s 缺自焚致死扩大范围段", k)
		}
	}
	// 引擎闸：hp_cost 扣到 0 后置 SelfDying，condPass 消费
	ctx := newEffectCtx(307)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 100001}}
	if err := e.applyHPCost(Effect{Params: map[string]any{"pct": float64(100)}}); err != nil {
		t.Fatalf("applyHPCost: %v", err)
	}
	if !e.env.SelfDying {
		t.Error("自损致死应置 SelfDying")
	}
	if !e.condPass(900001, map[string]any{"caster_dying": true}) {
		t.Error("caster_dying 闸应通过")
	}
	if e.condPass(900001, map[string]any{"caster_dying": false}) {
		t.Error("非致死应不通过 caster_dying=true 闸")
	}
}

// TestInterruptOnControl 邪视 480 desc「自己或目标死亡、被控制将打断邪视」：
// dot 数据声明 interrupt_on_control trait，目标被挂 cannot_act 控制时通用打断。
func TestInterruptOnControl(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for _, k := range []string{"4801", "4805"} {
		found := false
		for _, e := range data.ByID[k].EffectDefs {
			if e.Params["state"] == "邪视" {
				if tr, ok := e.Params["traits"].([]any); ok {
					for _, x := range tr {
						if x == "interrupt_on_control" {
							found = true
						}
					}
				}
			}
		}
		if !found {
			t.Errorf("%s 邪视缺 interrupt_on_control trait", k)
		}
	}
	ctx := newEffectCtx(307)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 900001}}
	// dot 走数据路径登记，trait 必须进状态表
	e.applyDotState(900001, "邪视", 5, "100", 0, map[string]any{"traits": []any{"interrupt_on_control"}})
	if ctx.FindState(900001, "邪视") == nil || !ctx.FindState(900001, "邪视").hasTrait("interrupt_on_control") {
		t.Fatal("dot 声明的 trait 未进状态表")
	}
	// 被控制（封印带 cannot_act）→ 邪视被打断
	e.applyState(900001, "封印", 3, true, []string{"cannot_act"}, nil, nil)
	if ctx.FindState(900001, "邪视") != nil {
		t.Error("被控制应打断邪视状态")
	}
}
