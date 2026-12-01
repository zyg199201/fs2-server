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
	if len(g.Rows) != 1 || len(g.Percents) != 1 {
		t.Fatalf("damage 应产出 1 条 4 行 + 1 条 15 行，实得 rows=%d percents=%d", len(g.Rows), len(g.Percents))
	}
	r := g.Rows[0]
	if r.Target != 900001 || r.Value != -407 || r.Kind != "hp" || r.Crit || !r.Hit {
		t.Fatalf("damage 4 行不符: %+v", r)
	}
	// (5000-407)*100/5000 = 91（整除截断，attackHandler 同口径）
	if p := g.Percents[0]; p.Target != 900001 || p.Prop != "iHpPercent" || p.Value != 91 {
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

// TestApplyEffectDamageMissingHPInfo 目标缺血量信息即 error（不静默发血条行）。
func TestApplyEffectDamageMissingHPInfo(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "damage", Params: map[string]any{"formula": "1"}}
	if err := applyEffect(ctx, g, eff, "131010", nil, 999999); err == nil {
		t.Fatal("无血量信息的目标应报错")
	}
}

// ---------- heal 映射 ----------

// TestApplyEffectHealRow heal 模板：正 4 行 + 15 iHpPercent 行（治疗后百分比，
// maxHP 上限钳制），与 damage 模板镜像（设计 §4.7① heal 模板）。
func TestApplyEffectHealRow(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "heal", Params: map[string]any{"formula": "#k(iAttack)*2"}}
	// 敌 900002 血 100/500：+614 → remain 钳 maxHP=500 → 100
	if err := applyEffect(ctx, g, eff, "142010", map[string]uint64{"iAttack": 307}, 900002); err != nil {
		t.Fatalf("applyEffect(heal): %v", err)
	}
	if len(g.Rows) != 1 || len(g.Percents) != 1 {
		t.Fatalf("heal 应产出 1 条 4 行 + 1 条 15 行，实得 rows=%d percents=%d", len(g.Rows), len(g.Percents))
	}
	r := g.Rows[0]
	if r.Target != 900002 || r.Value != 614 || r.Kind != "hp" || r.Crit || !r.Hit {
		t.Fatalf("heal 4 行不符: %+v", r)
	}
	if p := g.Percents[0]; p.Target != 900002 || p.Prop != "iHpPercent" || p.Value != 100 {
		t.Fatalf("heal 15 行不符（应钳 100）: %+v", p)
	}
}

// ---------- dot 映射 ----------

// TestApplyEffectDotAddonAndLinger dot 模板：50 状态行（state/turns）+ 引擎
// LingerTick 登记（设计 §4.7③——施法回合只发包，跳伤由回合头按 Linger 表结算）。
func TestApplyEffectDotAddonAndLinger(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "蝎子蛊", "turns": float64(3),
	}}
	if err := applyEffect(ctx, g, eff, "131010", map[string]uint64{"iAttack": 307}, 900001); err != nil {
		t.Fatalf("applyEffect(dot): %v", err)
	}
	if len(g.Addons) != 1 {
		t.Fatalf("dot 应产出 1 条 50 状态行，实得 %d", len(g.Addons))
	}
	a := g.Addons[0]
	if a.Target != 900001 || a.Key != "蝎子蛊" || a.Bout == nil || *a.Bout != 3 || a.Clear {
		t.Fatalf("dot 50 行不符: %+v", a)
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
	if len(g2.Addons) != 1 || g2.Addons[0].Key != "吸血蛊" {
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

// TestApplyEffectBuffAttrWithoutValue buff 带 attr 缺 value 即 error（15 行数值缺失
// 属配置残缺，静默发 0 值行会劣化）。
func TestApplyEffectBuffAttrWithoutValue(t *testing.T) {
	ctx := newEffectCtx(307)
	g := &ActionGroup{}
	eff := Effect{Type: "buff", Params: map[string]any{"state": "xuli", "attr": "iAttack"}}
	if err := applyEffect(ctx, g, eff, "111030", nil, 900001); err == nil {
		t.Fatal("buff 带 attr 缺 value 应报错")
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

// placeholderEffectTypes 占位类型集合（20 种设计枚举减五类真实映射的 6 种类型，
// 共 14 种——任务书"十五类"按 case 计数，实际按类型计数为 14）。
// 注意：本清单与 fighteffect.go switch 占位 case 是双份维护——M5 增删类型需
// 同步两处；漏同步表现为覆盖变少不报红（测试只逐清单项断言，不反向穷举 switch）。
var placeholderEffectTypes = []string{
	"revive", "dispel", "purge", "spend", "copy_state", "restore_mp", "refresh",
	"shield", "gain", "taunt", "interrupt", "cd_up", "reveal", "drain",
}

// TestApplyEffectPlaceholderSentinel 占位类型返回类型化 sentinel（M5 逐类替换）：
// errors.Is 可判、错误信息含类型与技能 id，不发占位行（偏离设计"预留模板占位行"
// 原文——占位行会产出无意义包，见 fighteffect.go 注释）。
func TestApplyEffectPlaceholderSentinel(t *testing.T) {
	ctx := newEffectCtx(307)
	for _, ty := range placeholderEffectTypes {
		g := &ActionGroup{}
		eff := Effect{Type: ty}
		err := applyEffect(ctx, g, eff, "131100", nil, 900001)
		if !errors.Is(err, ErrEffectNotImplemented) {
			t.Errorf("占位类型 %q 应返回 ErrEffectNotImplemented，实得 %v", ty, err)
			continue
		}
		if !strings.Contains(err.Error(), ty) || !strings.Contains(err.Error(), "131100") {
			t.Errorf("占位类型 %q 的错误信息应含类型与技能 id：%v", ty, err)
		}
		if len(g.Rows)+len(g.Addons)+len(g.Percents) != 0 {
			t.Errorf("占位类型 %q 不应产出任何行", ty)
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
