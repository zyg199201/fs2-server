package fs2server

// xk_133_guard_test.go —— 九黎 133 木正系保真守卫测试（QA / X-test，task-3）。
//
// 依据：
//   - docs/门派技能保真修复流程-交接文档.md 阶段 6（守卫测试）与「常见掩盖陷阱」；
//   - tmp/xk_team/133_gap.md（数据/引擎差异清单 V0，数据快照 2026-12-03 12:20）；
//   - 客户端权威表 embed/info/info_skill_config.lua.dec（bout_last / desc）；
//   - 既定口径：狂血「提高气血上限」量 = 回复量（公式/2.4）；苦行目标=自己+灵兽
//     （严格 desc）；护持自施放不回血（基线守卫）。
//
// 测试原则（按 desc 断言，不迎合当前实现）：
//   - 不写死满级数值掩盖 per-level：每个 per-level 用例逐级对照 by_id.formulas；
//   - 不手工注入 __scope：全部走 runEffectDefs / skillHandler.Resolve /
//     resolveTargets / emitDamage / tickLingers 的真实路径；
//   - 不使用 t.Skip 占位：实现未落地时断言如实标红，报告里区分「实现缺失 /
//     数据缺失 / 测试待补」。
//
// 报告：tmp/xk_team/133_test_plan.md（用例↔desc 对应、红绿现状、失败分类）。

import (
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	jl133Player = int32(100001) // 玩家（真实会话里为 sess.actor.State.UID）
	jl133Ally   = int32(100002) // 友方/灵兽桩
	jl133Ally2  = int32(100003) // 第二友方桩
	jl133Enemy  = int32(900001) // 敌方桩
)

// ---------- 数据/加载 helpers ----------

func jl133Data(t *testing.T) *skillpkg.SkillDataFile {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	return data
}

func jl133Group(t *testing.T, gid string) *skillpkg.SkillData {
	t.Helper()
	g := jl133Data(t).ByGroup[gid]
	if g == nil {
		t.Fatalf("skills_data.json 缺 by_group.%s", gid)
	}
	return g
}

// jl133Def 组级 effect_defs 里找指定 type（可选匹配 state）。
func jl133Def(t *testing.T, gid, typ, state string) *skillpkg.EffectDef {
	t.Helper()
	g := jl133Group(t, gid)
	for i := range g.EffectDefs {
		d := &g.EffectDefs[i]
		if d.Type != typ {
			continue
		}
		if state != "" {
			if st, _ := effString(d.Params, "state"); st != state {
				continue
			}
		}
		return d
	}
	t.Fatalf("%s（%s）缺 %s/%s 效果声明", gid, g.Name, typ, state)
	return nil
}

func jl133Num(t *testing.T, p map[string]any, key string) int {
	t.Helper()
	v, ok := p[key]
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	}
	t.Fatalf("参数 %s 非数字: %v", key, v)
	return 0
}

func jl133Bool(t *testing.T, p map[string]any, key string) bool {
	t.Helper()
	v, ok := p[key]
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("参数 %s 非 bool: %v", key, v)
	}
	return b
}

// jl133IntList 读 JSON 数字数组（per-grade 键）。
func jl133IntList(t *testing.T, p map[string]any, key string) []int {
	t.Helper()
	v, ok := p[key]
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("参数 %s 非数组: %v", key, v)
	}
	out := make([]int, len(arr))
	for i, x := range arr {
		f, ok := x.(float64)
		if !ok {
			t.Fatalf("参数 %s[%d] 非数字: %v", key, i, x)
		}
		out[i] = int(f)
	}
	return out
}

// jl133SkillID 技能 id 字符串 → 技能表 uint32。
func jl133SkillID(t *testing.T, sid string) uint32 {
	t.Helper()
	n, err := strconv.ParseUint(sid, 10, 32)
	if err != nil {
		t.Fatalf("技能 id %q 非法: %v", sid, err)
	}
	return uint32(n)
}

// jl133BoutLast 解析客户端权威表 info_skill_config.lua.dec 的 133 系 bout_last
// （desc 回合数的唯一权威源；数据 turns 必须与之对齐）。
func jl133BoutLast(t *testing.T) map[string]int32 {
	t.Helper()
	raw, err := assets.EmbedAll.ReadFile("embed/info/info_skill_config.lua.dec")
	if err != nil {
		t.Fatalf("读客户端 info_skill_config.lua.dec 失败: %v", err)
	}
	out := map[string]int32{}
	cur := ""
	for _, line := range strings.Split(string(raw), "\n") {
		trim := strings.TrimSpace(line)
		if i := strings.Index(trim, " = {"); i > 0 {
			id := strings.TrimSpace(trim[:i])
			if len(id) == 7 && id[:3] == "133" {
				cur = id
			} else {
				cur = ""
			}
			continue
		}
		if cur == "" || !strings.HasPrefix(trim, "bout_last") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(trim, "bout_last"))
		val = strings.TrimSpace(strings.TrimPrefix(val, "="))
		val = strings.TrimSpace(strings.TrimSuffix(val, ",")) // 行尾逗号：bout_last = "3",
		val = strings.Trim(val, "\"")
		if n, err := strconv.Atoi(val); err == nil {
			out[cur] = int32(n)
		}
		cur = ""
	}
	if len(out) == 0 {
		t.Fatal("客户端表未解析出任何 133 系 bout_last（解析器失效或表结构变更）")
	}
	return out
}

// jl133Defs 取技能 id 的真实效果声明：组级 effect_defs + by_id per-level 公式解析
// （与 skillHandler.resolveSkill 完全同构，不手工拼公式）。
func jl133Defs(t *testing.T, sid string) []Effect {
	t.Helper()
	data := jl133Data(t)
	info := data.ByID[sid]
	if info == nil {
		t.Fatalf("by_id 缺 %s", sid)
	}
	defs := data.EffectDefsOf(sid)
	if len(defs) == 0 {
		t.Fatalf("%s 缺组级 effect_defs", sid)
	}
	formulas := info.Formulas
	if len(formulas) == 0 {
		if grp := data.GroupOf(sid); grp != nil {
			formulas = grp.Formulas
		}
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, formulas)
	if err != nil {
		t.Fatalf("%s 公式索引解析失败: %v", sid, err)
	}
	return resolved
}

// jl133Run 用真实效果流跑技能（与 skillHandler 同构：组级 defs + by_id 公式 +
// scopeTargetSpec 目标声明），失败即 Fatal。
func jl133Run(t *testing.T, ctx *TurnCtx, sid string, caster, force, order int32, scope map[string]uint64) *ActionGroup {
	t.Helper()
	data := jl133Data(t)
	info := data.ByID[sid]
	if info == nil {
		t.Fatalf("by_id 缺 %s", sid)
	}
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: caster, SkillID: sid, Scope: scope,
		CmdForce: force, CmdOrder: order, GroupSpec: scopeTargetSpec(info),
	}
	if err := runEffectDefs(ctx, g, jl133Defs(t, sid), env); err != nil {
		t.Fatalf("技能 %s 效果流失败: %v", sid, err)
	}
	return g
}

// ---------- 战斗上下文 helpers ----------

// jl133BasicCtx 标准桩：玩家 100001(order8) + 灵兽 100002(order9) + 敌 900001(order13)。
func jl133BasicCtx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs:  map[int32]map[string]uint64{},
		hps:    map[int32][2]int32{},
		mps:    map[int32][2]int32{},
		skills: map[int32][]uint32{},
	}
	ctx.RegisterAt(jl133Player, UnitHero, 1, 8)
	src.hps[jl133Player] = [2]int32{8000, 10000}
	src.attrs[jl133Player] = map[string]uint64{"iAttack": testIAttack, "iQiangfeng": 0, "iHpMax": 10000}

	ctx.RegisterAt(jl133Ally, UnitSummon, 1, 9)
	src.hps[jl133Ally] = [2]int32{8000, 10000}
	src.attrs[jl133Ally] = map[string]uint64{"iAttack": 100, "iQiangfeng": 0}

	ctx.RegisterAt(jl133Enemy, UnitEnemy, 2, 13)
	src.hps[jl133Enemy] = [2]int32{fightEnemyHP, fightEnemyHP}
	src.attrs[jl133Enemy] = map[string]uint64{"iSpeed": 100}

	ctx.SetSource(src)
	return ctx, src
}

// jl133Scope 公式 scope（施法者属性 + iGrade；#k 变量缺省 0，与引擎同口径）。
func jl133Scope(iGrade uint64) map[string]uint64 {
	return map[string]uint64{"iAttack": testIAttack, "iQiangfeng": 0, "iGrade": iGrade}
}

// jl133Engine 独立引擎句柄（直接调 emitDamage 原语、验证咽喉收口用）。
func jl133Engine(ctx *TurnCtx, caster int32) (*engine, *ActionGroup) {
	g := &ActionGroup{}
	return &engine{ctx: ctx, g: g, env: &EffectEnv{Caster: caster}}, g
}

// jl133DamageRows 某目标的负向伤害行数（4 行 hit=true 进 3 受击）。
func jl133DamageRows(g *ActionGroup, target int32) int {
	n := 0
	for _, r := range g.Rows {
		if r.Target == target && r.Kind == "hp" && r.Value < 0 && r.Hit {
			n++
		}
	}
	return n
}

// jl133HealRows 某目标的正向回血行值列表。
func jl133HealRows(g *ActionGroup, target int32) []int32 {
	out := []int32{}
	for _, r := range g.Rows {
		if r.Target == target && r.Kind == "hp" && r.Value > 0 {
			out = append(out, r.Value)
		}
	}
	return out
}

// jl133FightSession 真实战斗会话（玩家技能表替换为 skills；zhanmo 单敌 order13）：
// 走 BattleState → TurnCtx 真实数据源，供 skillHandler.Resolve / tickLingers 用。
func jl133FightSession(t *testing.T, skills ...uint32) (*Server, *session, *TurnCtx, int32, <-chan []byte) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 3 // 圣巫：133 系
	sess.actor.State.Depart = 13
	sess.actor.State.Skills = skills
	sess.actor.State.Attrs["iQiangfeng"] = 0
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	return srv, sess, sess.battle.Ctx, int32(sess.actor.State.UID), ch
}

// jl133SetEnemies 把真实会话的敌方阵容替换为指定站位（真实 FightEnemy + 注册），
// 用于一线斩/十字斩的几何断言（原斩妖怪从 Enemies 移除后 HPInfo 返回 !ok 被过滤）。
func jl133SetEnemies(ctx *TurnCtx, sess *session, orders []int32) []int32 {
	sess.battle.Enemies = nil
	ids := make([]int32, 0, len(orders))
	for i, order := range orders {
		id := int32(910001 + i)
		sess.battle.Enemies = append(sess.battle.Enemies, &FightEnemy{
			ID: id, Name: "靶子", Shape: 24001,
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
			Order: order,
		})
		ctx.RegisterAt(id, UnitEnemy, 2, order)
		ids = append(ids, id)
	}
	return ids
}

// ==========================================================================
// A. 数据守卫
// ==========================================================================

// TestJL133DataGroupDefs 11 组 by_group 登记 + 各组关键 effect_defs 字段：
//   - 133030 苦行（desc：自己+灵兽每回合减伤 90%/30%，减免总量达标后状态消失）
//   - 133040 一线斩（desc：对目标及自己一线直线上所有单位物理伤害，并使其目标改向）
//   - 133050 十字斩（desc：十字范围目标物理伤害，并使其目标改向）
//   - 133060 一夫当关（desc：强制目标敌对技能指向自己，同时自己气血上限提高 N%）
//   - 133070 护持（desc：被护持者受击减免一半，自己获得减免伤害的回血）
//   - 133080 挑衅（desc：使目标敌对技能指向自己，同时降低目标攻击力）
//   - 133100 蚩尤之力（desc：为周围范围目标吸收物理伤害，吸收量有上限）
func TestJL133DataGroupDefs(t *testing.T) {
	data := jl133Data(t)
	// 11 组（客户端 type=木正）。被动组 133010/020/090 的 by_group 卫生条目按
	// gap D-E 应补齐（GroupOf 回退 by_id 不阻断功能，但组级 defs 守卫需要它）。
	for _, gid := range []string{"133010", "133020", "133030", "133040", "133050",
		"133060", "133070", "133080", "133090", "133100", "133110"} {
		if data.ByGroup[gid] == nil {
			t.Errorf("by_group 缺 %s（11 组应齐全；被动组按 gap D-E 补卫生条目）", gid)
		}
	}

	// 133030 苦行：turns=3（客户端 bout_last=3）、reduce=90、reduce_pet=30、
	// shared_cap=true、absorb_cap_formula 声明（总量池 = desc「(q+X)*3」）。
	kx := jl133Def(t, "133030", "buff", "苦行")
	if got := jl133Num(t, kx.Params, "turns"); got != 3 {
		t.Errorf("133030 苦行 turns=%d，客户端 bout_last=3", got)
	}
	if got := jl133Num(t, kx.Params, "reduce"); got != 90 {
		t.Errorf("133030 苦行 reduce=%d，desc「受到伤害减少 90%%」", got)
	}
	if got := jl133Num(t, kx.Params, "reduce_pet"); got != 30 {
		t.Errorf("133030 苦行 reduce_pet=%d，desc「灵兽受到伤害减少 30%%」", got)
	}
	if !jl133Bool(t, kx.Params, "shared_cap") {
		t.Error("133030 苦行缺 shared_cap=true（减免总量池必须是单份，不能按目标翻倍）")
	}
	if _, ok := kx.Params["absorb_cap_formula"]; !ok {
		t.Error("133030 苦行缺 absorb_cap_formula（desc「减免总量达到 (q+X)*3 后状态消失」的总量池公式）")
	}

	// 133040 一线斩：风伤害 + taunt 3（客户端 bout_last=3）。
	// desc 原文：「…造成#f[(#k(iQiangfeng)+111)*0.3]的**风伤害**」；九黎木正系
	// relate=TEXT("风")（info_skill_config.lua.dec:31359 区块起），故不是物理。
	yx := jl133Def(t, "133040", "damage", "")
	if elem, _ := effString(yx.Params, "element"); elem != "风" {
		t.Errorf("133040 一线斩 element=%q，desc「造成…的风伤害」+ 木正=风系，应为 风", elem)
	}
	if got := jl133Num(t, jl133Def(t, "133040", "taunt", "").Params, "turns"); got != 3 {
		t.Errorf("133040 一线斩 taunt turns=%d，客户端 bout_last=3", got)
	}

	// 133050 十字斩：物理/风系口径——desc 未写元素，木正=风系且数据 element=风，
	// 属门系口径，不做“物理”断言（避免与 desc 相反）；taunt 3；target 十字 5 格。
	sz := jl133Def(t, "133050", "damage", "")
	if elem, _ := effString(sz.Params, "element"); elem == "" {
		t.Error("133050 十字斩 damage 缺 element（desc「造成…的伤害」，门系为风）")
	}
	if got := jl133Num(t, jl133Def(t, "133050", "taunt", "").Params, "turns"); got != 3 {
		t.Errorf("133050 十字斩 taunt turns=%d，客户端 bout_last=3", got)
	}
	if spec := parseTargetSpec(data.ByGroup["133050"].Target); spec == nil || spec.Shape != "cross" || spec.Count != 5 {
		t.Errorf("133050 十字斩 target 应为 cross/count=5（中心+四向），实得 %+v", spec)
	}

	// 133060 一夫当关：taunt 3 + buff 一夫当关 turns=3、heal_on_apply、
	// 气血上限按级提升（hp_max_percent_by_grade 见 TestJL133HpMaxPercentByGrade）。
	if got := jl133Num(t, jl133Def(t, "133060", "taunt", "").Params, "turns"); got != 3 {
		t.Errorf("133060 一夫当关 taunt turns=%d，客户端 bout_last=3", got)
	}
	yf := jl133Def(t, "133060", "buff", "一夫当关")
	if got := jl133Num(t, yf.Params, "turns"); got != 3 {
		t.Errorf("133060 一夫当关 buff turns=%d，客户端 bout_last=3", got)
	}
	if !jl133Bool(t, yf.Params, "heal_on_apply") {
		t.Error("133060 一夫当关缺 heal_on_apply（desc「气血上限提高」施放即回血）")
	}

	// 133070 护持：reduce=50、transfer_to_caster、回合数按级（见 TestJL133TurnsByGrade）。
	hc := jl133Def(t, "133070", "buff", "护持")
	if got := jl133Num(t, hc.Params, "reduce"); got != 50 {
		t.Errorf("133070 护持 reduce=%d，desc「减免一半伤害」", got)
	}
	if !jl133Bool(t, hc.Params, "transfer_to_caster") {
		t.Error("133070 护持缺 transfer_to_caster（desc「自己获得减免伤害的回血」）")
	}

	// 133080 挑衅：taunt 3 + debuff 挑衅 iAttack 3 回合（负值见 TestJL133DebuffNegative）。
	if got := jl133Num(t, jl133Def(t, "133080", "taunt", "").Params, "turns"); got != 3 {
		t.Errorf("133080 挑衅 taunt turns=%d，客户端 bout_last=3", got)
	}
	tx := jl133Def(t, "133080", "debuff", "挑衅")
	if attr, _ := effString(tx.Params, "attr"); attr != "iAttack" {
		t.Errorf("133080 挑衅 debuff attr=%q，desc「降低目标攻击力」应作用于 iAttack", attr)
	}
	if got := jl133Num(t, tx.Params, "turns"); got != 3 {
		t.Errorf("133080 挑衅 debuff turns=%d，客户端 bout_last=3", got)
	}

	// 133100 蚩尤之力：shield 2 回合、shared、physical_only、吸收上限公式。
	cy := jl133Def(t, "133100", "shield", "蚩尤之力")
	if got := jl133Num(t, cy.Params, "turns"); got != 2 {
		t.Errorf("133100 蚩尤之力 shield turns=%d，客户端 bout_last=2", got)
	}
	if !jl133Bool(t, cy.Params, "shared") {
		t.Error("133100 蚩尤之力缺 shared（范围成员共享同一个吸收池）")
	}
	if !jl133Bool(t, cy.Params, "physical_only") {
		t.Error("133100 蚩尤之力缺 physical_only（desc「吸收物理伤害」）")
	}
	if _, ok := cy.Params["absorb_formula"]; !ok {
		t.Error("133100 蚩尤之力缺 absorb_formula（desc「吸收伤害量有上限」）")
	}

	// 133110 神明：被动登记在 by_id（组级 defs 允许占位空，行为断言见 TestJL133ShenMing）。
	if info := data.ByID["1331101"]; info == nil || !info.Passive {
		t.Errorf("1331101 应为被动（desc：受到伤害减少 25%%），实得 %+v", info)
	}
}

// TestJL133PerLevelFormulas 关键技能 per-level 公式索引（逐级对照 desc 常数，
// 不写死满级值）：
//   - 133010 战神：各级 (q+111/340/982/2182/3273)*1
//   - 133020 狂血：各级 (q+…)/2.4
//   - 133030 苦行：各级 (q+…)*3
//   - 133040 一线斩：各级 (q+…)*0.3
//   - 133050 十字斩：各级 (q+…)*0.1（4 级：340/982/2182/3273）
//   - 133080 挑衅：各级 (q+…)*0.2
//   - 133100 蚩尤之力：各级 (q+…)*3.33（4 级）
func TestJL133PerLevelFormulas(t *testing.T) {
	data := jl133Data(t)
	a, b, c, d, e := "111", "340", "982", "2182", "3273"
	cases := []struct {
		group  string
		frag   string
		consts []string
		levels []string
	}{
		{"133010 战神", "*1", []string{a, b, c, d, e},
			[]string{"1330101", "1330102", "1330103", "1330104", "1330105"}},
		{"133020 狂血", "/2.4", []string{a, b, c, d, e},
			[]string{"1330201", "1330202", "1330203", "1330204", "1330205"}},
		{"133030 苦行", "*3", []string{a, b, c, d, e},
			[]string{"1330301", "1330302", "1330303", "1330304", "1330305"}},
		{"133040 一线斩", "*0.3", []string{a, b, c, d, e},
			[]string{"1330401", "1330402", "1330403", "1330404", "1330405"}},
		{"133050 十字斩", "*0.1", []string{b, c, d, e},
			[]string{"1330501", "1330502", "1330503", "1330504"}},
		{"133080 挑衅", "*0.2", []string{a, b, c, d, e},
			[]string{"1330801", "1330802", "1330803", "1330804", "1330805"}},
		{"133100 蚩尤之力", "*3.33", []string{b, c, d, e},
			[]string{"1331001", "1331002", "1331003", "1331004"}},
	}
	for _, tc := range cases {
		for i, sid := range tc.levels {
			info := data.ByID[sid]
			if info == nil {
				t.Errorf("%s：by_id 缺 %s", tc.group, sid)
				continue
			}
			if len(info.Formulas) == 0 {
				t.Errorf("%s %s 缺 per-level formulas（组级常量会污染低等级）", tc.group, sid)
				continue
			}
			f := info.Formulas[0]
			if !strings.Contains(f, tc.consts[i]) {
				t.Errorf("%s %s 公式=%q，缺少该级常数 %s（per-level 错误）", tc.group, sid, f, tc.consts[i])
			}
			if !strings.Contains(f, tc.frag) {
				t.Errorf("%s %s 公式=%q，缺少系数 %s（desc 公式系数）", tc.group, sid, f, tc.frag)
			}
		}
	}
	// 被动组登记：by_id passive=true + 各级公式条数（战神/狂血 5 级、绝境 3 级）。
	for _, sid := range []string{"1330101", "1330105", "1330201", "1330205", "1330901", "1330902", "1330903"} {
		info := data.ByID[sid]
		if info == nil || !info.Passive {
			t.Errorf("%s 应为被动（by_id passive=true），实得 %+v", sid, info)
		}
	}
}

// TestJL133BoutLastAlign 数据 turns 与客户端权威表 bout_last 逐组对齐：
//   - 133030 buff 3 / 133040 taunt 3 / 133050 taunt 3 / 133060 taunt+buff 3 /
//     133080 taunt+debuff 3 / 133100 shield 2；
//   - 133070 护持各级 bout_last=2/3/4，数据必须用 turns_by_grade 表达（固定 3 会让
//     1 级多 1 回合、3 级少 1 回合）。
func TestJL133BoutLastAlign(t *testing.T) {
	bl := jl133BoutLast(t)
	// 组级 turns 对齐（每组各级 bout_last 相同）。
	checks := []struct {
		gid, typ, state string
		sid             string
	}{
		{"133030", "buff", "苦行", "1330301"},
		{"133040", "taunt", "", "1330401"},
		{"133050", "taunt", "", "1330501"},
		{"133060", "taunt", "", "1330601"},
		{"133060", "buff", "一夫当关", "1330601"},
		{"133080", "taunt", "", "1330801"},
		{"133080", "debuff", "挑衅", "1330801"},
		{"133100", "shield", "蚩尤之力", "1331001"},
	}
	for _, c := range checks {
		want, ok := bl[c.sid]
		if !ok {
			t.Errorf("客户端表缺 %s 的 bout_last", c.sid)
			continue
		}
		got := jl133Num(t, jl133Def(t, c.gid, c.typ, c.state).Params, "turns")
		if int32(got) != want {
			t.Errorf("%s %s 数据 turns=%d，客户端 bout_last=%d（desc 回合数必须对齐）",
				c.gid, c.typ, got, want)
		}
	}
	// 133070 护持 per-level 回合数：客户端 2/3/4。
	wantTurns := []int32{-1, -1, -1}
	for i, sid := range []string{"1330701", "1330702", "1330703"} {
		v, ok := bl[sid]
		if !ok {
			t.Errorf("客户端表缺 %s 的 bout_last", sid)
			continue
		}
		wantTurns[i] = v
	}
	if wantTurns[0] != 2 || wantTurns[1] != 3 || wantTurns[2] != 4 {
		t.Fatalf("客户端 133070 护持 bout_last 应为 2/3/4，实得 %v（权威表变动需重新核对）", wantTurns)
	}
	arr := jl133IntList(t, jl133Def(t, "133070", "buff", "护持").Params, "turns_by_grade")
	if len(arr) != 3 {
		t.Fatalf("133070 护持 turns_by_grade 应 3 级，实得 %v", arr)
	}
	for i, want := range wantTurns {
		if int32(arr[i]) != want {
			t.Errorf("133070 护持 turns_by_grade[%d]=%d，客户端 bout_last=%d", i, arr[i], want)
		}
	}
}

// TestJL133RangeFanweiTeshu1 133040 一线斩目标声明：
// desc「对目标及自己一线直线上所有单位造成…伤害」+ 客户端 fight_select_mgr
// teshu1 硬编码同列 {1,0}..{5,0}（固定整列）。服务端 target 必须用 fanwei=teshu1，
// 不能是 line/axis=col（引擎只取上下相邻 2 格，最多 3 目标）。
func TestJL133RangeFanweiTeshu1(t *testing.T) {
	data := jl133Data(t)
	spec := parseTargetSpec(data.ByGroup["133040"].Target)
	if spec == nil {
		t.Fatal("133040 缺 target 声明")
	}
	if spec.Fanwei != "teshu1" {
		t.Errorf("133040 target.fanwei=%q（selector=%q shape=%q axis=%q count=%d），desc 一线全列应 fanwei=teshu1",
			spec.Fanwei, spec.Selector, spec.Shape, spec.Axis, spec.Count)
	}
	// by_id 各级 target 与组级一致（引擎读 by_id target）。
	for _, sid := range []string{"1330401", "1330402", "1330403", "1330404", "1330405"} {
		info := data.ByID[sid]
		if info == nil || info.Target == nil {
			t.Errorf("%s 缺 by_id target", sid)
			continue
		}
		if fs := parseTargetSpec(info.Target); fs == nil || fs.Fanwei != "teshu1" {
			t.Errorf("%s by_id target.fanwei=%v，应与组级同为 teshu1", sid, fs)
		}
	}
}

// TestJL133HpMaxPercentByGrade 133060 一夫当关气血上限 per-level：
// desc 各级「自己气血上限提高 20%/22%/24%/26%」，数据必须有
// hp_max_percent_by_grade=[20,22,24,26]（固定 24 会让 1/2/4 级全错）。
func TestJL133HpMaxPercentByGrade(t *testing.T) {
	d := jl133Def(t, "133060", "buff", "一夫当关")
	arr := jl133IntList(t, d.Params, "hp_max_percent_by_grade")
	want := []int{20, 22, 24, 26}
	if len(arr) != len(want) {
		t.Fatalf("133060 hp_max_percent_by_grade=%v，应 %v（4 级）", arr, want)
	}
	for i, w := range want {
		if arr[i] != w {
			t.Errorf("133060 hp_max_percent_by_grade[%d]=%d，desc 该级应为 %d%%", i, arr[i], w)
		}
	}
}

// TestJL133TurnsByGrade 133070 护持回合数 per-level：客户端 bout_last 2/3/4，
// 数据必须 turns_by_grade=[2,3,4]（固定 3 会让 1 级多 1 回合、3 级少 1 回合）。
func TestJL133TurnsByGrade(t *testing.T) {
	d := jl133Def(t, "133070", "buff", "护持")
	arr := jl133IntList(t, d.Params, "turns_by_grade")
	want := []int{2, 3, 4}
	if len(arr) != len(want) {
		t.Fatalf("133070 turns_by_grade=%v，应 %v（3 级）", arr, want)
	}
	for i, w := range want {
		if arr[i] != w {
			t.Errorf("133070 turns_by_grade[%d]=%d，客户端 bout_last 该级为 %d", i, arr[i], w)
		}
	}
}

// TestJL133DebuffNegative 133080 挑衅 debuff 值必须为负：
// desc「降低目标攻击力 (q+111)*0.2」；当前 value_formula 求值为正，applyBuffDebuff
// 把 +值 写进 iAttack → 降攻变升攻（gap D-B P0）。允许两种实现表达：值为负数
// 或显式 attr_negative=true。
func TestJL133DebuffNegative(t *testing.T) {
	d := jl133Def(t, "133080", "debuff", "挑衅")
	neg := false
	if v, ok := effFloat(d.Params, "value"); ok && v < 0 {
		neg = true
	}
	if b, _ := d.Params["attr_negative"].(bool); b {
		neg = true
	}
	if expr, ok := effString(d.Params, "value_formula"); ok && strings.HasPrefix(strings.TrimSpace(expr), "-") {
		neg = true
	}
	if !neg {
		t.Errorf("133080 挑衅 debuff 值为正：value_formula=%v、value=%v、attr_negative=%v；"+
			"desc「降低目标攻击力」必须解析为负值（否则引擎把降攻当升攻）",
			d.Params["value_formula"], d.Params["value"], d.Params["attr_negative"])
	}
}

// TestJL133SharedCap 133030 苦行「总量池」声明：shared_cap=true 表示减免总量
// 全队共用一份（desc 未提翻倍；多目标时不能按目标累加池上限）。
func TestJL133SharedCap(t *testing.T) {
	d := jl133Def(t, "133030", "buff", "苦行")
	if !jl133Bool(t, d.Params, "shared_cap") {
		t.Error("133030 苦行 shared_cap 应为 true（减免总量池单份）")
	}
	if _, ok := d.Params["absorb_cap_formula"]; !ok {
		t.Error("133030 苦行缺 absorb_cap_formula（总量池上限公式）")
	}
}

// ==========================================================================
// B. 行为守卫：目标选择（一线斩 / 十字斩）
// ==========================================================================

// TestJL133YiXianZhanTargets 133040 一线斩（desc：「对目标及自己一线直线上所有
// 单位造成 (q+X)*0.3 的物理伤害」）：点选同列任意一格，整列 5 格全部命中，且每个
// 目标恰 1 条伤害行（不得漏目标，也不得双份伤害）。
// 站位：敌方同列 col0 → order 1/6/11/16/21（行 0..4），点选中心 order1。
func TestJL133YiXianZhanTargets(t *testing.T) {
	_, sess, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, "1330401"))
	orders := []int32{1, 6, 11, 16, 21}
	ids := jl133SetEnemies(ctx, sess, orders)

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1330401", Force: 2, Order: 1,
	})
	if err != nil {
		t.Fatalf("一线斩 Resolve 失败: %v", err)
	}
	if len(plans) != 1 || len(plans[0].Groups) != 1 {
		t.Fatalf("一线斩应产出 1 个单组 CastPlan，实得 %d", len(plans))
	}
	g := plans[0].Groups[0]
	hit := map[int32]int{}
	for _, id := range ids {
		hit[id] = jl133DamageRows(&g, id)
	}
	got := 0
	for _, n := range hit {
		if n > 0 {
			got++
		}
	}
	if got != 5 {
		t.Errorf("desc 一线直线应命中同列 5 格，实际命中 %d 个: %v（gap D-A：line/axis=col 只覆盖上下相邻 2 格）", got, hit)
	}
	for _, id := range ids {
		if hit[id] != 1 {
			t.Errorf("目标 %d 应恰 1 条伤害行（每目标 1 条 4 行），实得 %d", id, hit[id])
		}
	}
}

// TestJL133ShiZiZhanCross 133050 十字斩（desc：「对十字范围目标造成 (q+X)*0.1 的
// 物理伤害」）：中心 + 上下左右四向共 5 格全命中；每目标 1 条伤害行。
// 站位：中心 order17(row3,col1)，四向 order16/18/12/22。
func TestJL133ShiZiZhanCross(t *testing.T) {
	_, sess, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, "1330501"))
	ids := jl133SetEnemies(ctx, sess, []int32{12, 16, 17, 18, 22})

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1330501", Force: 2, Order: 17,
	})
	if err != nil {
		t.Fatalf("十字斩 Resolve 失败: %v", err)
	}
	g := plans[0].Groups[0]
	for _, id := range ids {
		if n := jl133DamageRows(&g, id); n != 1 {
			t.Errorf("十字斩目标 %d 应恰 1 条伤害行，实得 %d（中心候选=%v）", id, n, ids)
		}
	}
}

// ==========================================================================
// C. 行为守卫：挑衅降攻 + 嘲讽
// ==========================================================================

// TestJL133TiaoXinAttackDown 133080 挑衅（desc：「使目标敌对技能指向自己施放，
// 同时降低目标 (q+111)*0.2 的攻击力」）：
//   - 目标的 iAttack 必须下降（状态层属性增量为负、15 行发负值）；
//   - 「嘲讽」状态挂上且 taunt 关系指向施法者。
func TestJL133TiaoXinAttackDown(t *testing.T) {
	_, _, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, "1330801"))
	enemy := zhanmoFighterID

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1330801", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("挑衅 Resolve 失败: %v", err)
	}
	g := plans[0].Groups[0]

	// 15 属性行必须发负值（客户端属性面板才显示降攻）。
	var attrRow *PercentRow
	for i := range g.Percents {
		if g.Percents[i].Target == enemy && g.Percents[i].Prop == "iAttack" {
			attrRow = &g.Percents[i]
		}
	}
	if attrRow == nil {
		t.Error("挑衅未发 iAttack 的 15 属性行（客户端属性面板看不到降攻）")
	} else if attrRow.Value >= 0 {
		t.Errorf("挑衅 15 行 iAttack=%d，desc 降攻必须为负值", attrRow.Value)
	}
	// 状态层：引擎减伤/属性叠加读 StateAttrMods，必须为负。
	if mods := ctx.StateAttrMods(enemy); mods["iAttack"] >= 0 {
		t.Errorf("挑衅状态层 iAttack 增量=%d，应为负值（否则降攻变升攻，gap D-B P0）", mods["iAttack"])
	}
	// 嘲讽：状态 + taunt 关系。
	if !ctx.HasState(enemy, "嘲讽") {
		t.Error("挑衅未挂「嘲讽」状态（desc：使目标敌对技能指向自己）")
	}
	if by, ok := ctx.TauntBy(enemy); !ok || by != uid {
		t.Errorf("挑衅嘲讽关系=(%d,%v)，应指向施法者 %d", by, ok, uid)
	}
}

// ==========================================================================
// D. 行为守卫：一夫当关（气血上限按级 + HPInfo max 同步 + 嘲讽）
// ==========================================================================

// TestJL133YiFuDangGuan 133060 一夫当关（desc 各级：「强制目标的敌对技能指向
// 自己，同时自己气血上限提高 20%/22%/24%/26%」）：
//   - 状态层 iHpMax 增量 = 当前上限 × 该级百分比（逐级，不写死 24%）；
//   - 上限提升后 HPInfo 的 max 同步（否则承伤/百分比仍按旧上限，gap E-F）；
//   - 嘲讽目标指向施法者。
func TestJL133YiFuDangGuan(t *testing.T) {
	for _, tc := range []struct {
		sid string
		pct int
	}{
		{"1330601", 20}, {"1330602", 22}, {"1330603", 24}, {"1330604", 26},
	} {
		t.Run(tc.sid, func(t *testing.T) {
			_, _, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, tc.sid))
			enemy := zhanmoFighterID
			_, beforeMax, ok := ctx.HPInfoOf(uid)
			if !ok {
				t.Fatal("真实会话查不到玩家血量上限")
			}
			wantAdd := int64(beforeMax) * int64(tc.pct) / 100

			plans, err := skillHandler{}.Resolve(ctx, FightCmd{
				OpID: uid, Action: "skill", SkillID: tc.sid, Force: 2, Order: 13,
			})
			if err != nil {
				t.Fatalf("一夫当关 Resolve 失败: %v", err)
			}
			g := plans[0].Groups[0]

			// desc「气血上限提高 N%」：状态层 iHpMax 增量。
			st := ctx.FindState(uid, "一夫当关")
			if st == nil {
				t.Fatal("一夫当关未给自己挂 buff 状态（desc：同时自己气血上限提高）")
			}
			if got := int64(st.Attrs["iHpMax"]); got != wantAdd {
				t.Errorf("%s 状态 iHpMax 增量=%d，应 = %d×%d%% = %d（per-level，不能用固定 24%%）",
					tc.sid, got, beforeMax, tc.pct, wantAdd)
			}
			// 施放即回血：heal_on_apply 回血量 = 上限提升量。
			heals := jl133HealRows(&g, uid)
			foundHeal := false
			for _, v := range heals {
				if int64(v) == wantAdd {
					foundHeal = true
				}
			}
			if !foundHeal {
				t.Errorf("%s heal_on_apply 回血行=%v，应含上限提升量 %d", tc.sid, heals, wantAdd)
			}
			// 上限同步：HPInfo max 必须变成 beforeMax + wantAdd（否则护盾/百分比按旧上限算）。
			_, afterMax, ok := ctx.HPInfoOf(uid)
			if !ok {
				t.Fatal("上限提升后查不到玩家血量上限")
			}
			if int64(afterMax) != int64(beforeMax)+wantAdd {
				t.Errorf("%s 上限提升后 HPInfo max=%d，应 %d（StateAttrMods iHpMax 未同步进承伤上限，gap E-F）",
					tc.sid, afterMax, int64(beforeMax)+wantAdd)
			}
			// 嘲讽目标。
			if !ctx.HasState(enemy, "嘲讽") {
				t.Error("一夫当关未给目标挂「嘲讽」状态（desc：强制目标的敌对技能指向自己）")
			}
			if by, ok := ctx.TauntBy(enemy); !ok || by != uid {
				t.Errorf("一夫当关嘲讽关系=(%d,%v)，应指向施法者 %d", by, ok, uid)
			}
		})
	}
}

// ==========================================================================
// E. 行为守卫：护持（50% 减免 + 施法者回血 = 减免量 + 自施放不回血）
// ==========================================================================

// TestJL133HuChi 133070 护持（desc：「被护持者受到伤害时减免一半，同时自己获得
// 减免伤害的回血」）：
//   - 被护持者受击 1000 → 实际 500（减免 50%）；
//   - 施法者获得 +500 回血行（回血量 = 减免量）；
//   - 基线守卫：自施放（caster==target）不回血（防 100% 免伤），减免本身保留。
func TestJL133HuChi(t *testing.T) {
	// A. 给友方 100002 上护持（施法者 100001），再打 100002。
	ctx, _ := jl133BasicCtx()
	jl133Run(t, ctx, "1330701", jl133Player, 1, 9, jl133Scope(29))
	if ctx.FindState(jl133Ally, "护持") == nil {
		t.Fatal("护持未挂到被护持者 100002")
	}
	e, g := jl133Engine(ctx, jl133Player)
	if left := e.emitDamage(jl133Ally, 1000, false); left != 500 {
		t.Errorf("护持减伤：1000 伤害应剩 500（减免一半），实得 %d", left)
	}
	if n := jl133DamageRows(g, jl133Ally); n != 1 {
		t.Errorf("被护持者应恰 1 条伤害行，实得 %d", n)
	}
	heals := jl133HealRows(g, jl133Player)
	if len(heals) != 1 || heals[0] != 500 {
		t.Errorf("施法者回血行=%v，应恰 1 条 +500（回血量 = 减免量），双回血/漏回血均算错", heals)
	}

	// B. 自施放（caster==target）：只减免不回血。
	ctx2, _ := jl133BasicCtx()
	jl133Run(t, ctx2, "1330701", jl133Ally, 1, 9, jl133Scope(29))
	if ctx2.FindState(jl133Ally, "护持") == nil {
		t.Fatal("自施放护持未挂状态")
	}
	e2, g2 := jl133Engine(ctx2, jl133Ally)
	if left := e2.emitDamage(jl133Ally, 1000, false); left != 500 {
		t.Errorf("自施放护持减伤：1000 应剩 500，实得 %d", left)
	}
	if heals := jl133HealRows(g2, jl133Ally); len(heals) != 0 {
		t.Errorf("自施放护持不得回血（基线 stub_login.py:6136 守卫，防 100%% 免伤），实得回血行 %v", heals)
	}
}

// TestJL133HuChiTurnsPerLevel 133070 护持回合数按级（客户端 bout_last 2/3/4）：
// 真实 Resolve 逐级施放，状态 Turns 必为该级回合数（固定 3 是 per-level 错误）。
func TestJL133HuChiTurnsPerLevel(t *testing.T) {
	for i, tc := range []struct {
		sid   string
		turns int32
	}{
		{"1330701", 2}, {"1330702", 3}, {"1330703", 4},
	} {
		t.Run(tc.sid, func(t *testing.T) {
			_, _, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, tc.sid))
			// 护持目标 = 自己（force1/order8），自施放仅验证回合数。
			if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
				OpID: uid, Action: "skill", SkillID: tc.sid, Force: 1, Order: fightSelfOrder,
			}); err != nil {
				t.Fatalf("护持 Resolve 失败: %v", err)
			}
			st := ctx.FindState(uid, "护持")
			if st == nil {
				t.Fatal("护持状态未挂上（目标=自己）")
			}
			if st.Turns != tc.turns {
				t.Errorf("护持 %s 状态回合=%d，客户端 bout_last 该级应为 %d（第 %d 级）",
					tc.sid, st.Turns, tc.turns, i+1)
			}
		})
	}
}

// ==========================================================================
// F. 行为守卫：苦行（90%/30% 减免 + 池单倍 + 池空清状态 + 目标=自己+灵兽）
// ==========================================================================

// TestJL133KuXing 133030 苦行（desc：「施放后自己和灵兽每回合受到伤害减少 90%/
// 30%，减免总量达到 (q+111)*3 后状态消失」）：
//   - 玩家减 90%、灵兽减 30%（真实 emitDamage 咽喉）；
//   - 总量池只按单倍 cap 计：目标=自己+灵兽两个成员，池 Amount 不得翻倍（gap E-E）；
//   - 池被打空时全部成员状态清除、池移除（desc「状态消失」）。
func TestJL133KuXing(t *testing.T) {
	ctx, _ := jl133BasicCtx()
	jl133Run(t, ctx, "1330301", jl133Player, 1, 8, jl133Scope(20))
	pool := ctx.ShieldPool("苦行")
	if pool == nil {
		t.Fatal("苦行未登记减免池")
	}
	// 单倍口径：iQiangfeng=0、1 级公式 (0+111)*3 = 333。
	wantCap, err := evalSkillExpr(jl133Defs(t, "1330301")[0].Params["absorb_cap_formula"].(string), jl133Scope(20))
	if err != nil {
		t.Fatalf("苦行 absorb_cap_formula 求值失败: %v", err)
	}
	if pool.Amount != int64(wantCap) {
		t.Errorf("苦行池余量=%d，单倍 cap 应 %d（玩家+灵兽两个成员不得各加一份，gap E-E）",
			pool.Amount, wantCap)
	}
	// 玩家 90% 减免：100 伤害 → 10。
	e, g := jl133Engine(ctx, jl133Enemy)
	if left := e.emitDamage(jl133Player, 100, false); left != 10 {
		t.Errorf("苦行玩家减伤 90%%：100 伤害应剩 10，实得 %d", left)
	}
	_ = jl133DamageRows(g, jl133Player)
	// 灵兽 30% 减免：100 → 70。
	e2, g2 := jl133Engine(ctx, jl133Enemy)
	if left := e2.emitDamage(jl133Ally, 100, false); left != 70 {
		t.Errorf("苦行灵兽减伤 30%%：100 伤害应剩 70，实得 %d", left)
	}
	_ = jl133DamageRows(g2, jl133Ally)

	// 池空 → 状态消失（desc）：打足量伤害把池耗空。
	ctx3, _ := jl133BasicCtx()
	jl133Run(t, ctx3, "1330301", jl133Player, 1, 8, jl133Scope(20))
	e3, _ := jl133Engine(ctx3, jl133Enemy)
	e3.emitDamage(jl133Player, 99999, false)
	if pool3 := ctx3.ShieldPool("苦行"); pool3 != nil {
		t.Errorf("苦行池打空后未移除，余量=%d", pool3.Amount)
	}
	for _, fid := range []int32{jl133Player, jl133Ally} {
		if ctx3.FindState(fid, "苦行") != nil {
			t.Errorf("苦行池打空后成员 %d 状态未清（desc：状态消失）", fid)
		}
	}
}

// TestJL133KuXingSelfPetTarget 133030 苦行目标（desc「对自己施放…自己和灵兽获得
// 苦行状态」）：
//   - 正向断言：目标集合必须含自己与灵兽（真实按数据 target 解析，不臆造选择器）；
//   - 已知 P2 差异记录（不判失败）：当前 target=ally/all。X-spec §5.2 复核结论：
//     force1 只登记玩家/灵兽/法宝，没有「队友」概念；ally/all 的溢出对象只有法宝，
//     而法宝不可被攻击（只会多发一条状态行、不影响减伤数值）。故 gap D-G 降为 P2，
//     已冻结口径：引擎不引入 self_pet 选择器、数据 target 维持 ally/all。
func TestJL133KuXingSelfPetTarget(t *testing.T) {
	ctx, src := jl133BasicCtx()
	ctx.RegisterAt(jl133Ally2, UnitHero, 1, 10)
	src.hps[jl133Ally2] = [2]int32{8000, 10000}
	src.attrs[jl133Ally2] = map[string]uint64{"iAttack": 100}

	info := jl133Data(t).ByID["1330301"]
	if info == nil {
		t.Fatal("by_id 缺 1330301")
	}
	spec := scopeTargetSpec(info)
	ids := resolveTargets(ctx, spec, jl133Player, 1, 8)
	got := map[int32]bool{}
	for _, id := range ids {
		got[id] = true
	}
	if !got[jl133Player] || !got[jl133Ally] {
		t.Errorf("苦行目标必须含自己(%d)和灵兽(%d)，实得 %v", jl133Player, jl133Ally, ids)
	}
	// 口径已冻结为 P2（不修）：ally/all 的溢出对象在本项目里只有不可被攻击的法宝，
	// 不影响减伤数值；此处仅记录，不判失败（X-spec §5.2 D-G 反驳）。
	if got[jl133Ally2] {
		t.Logf("已知 P2：苦行目标额外包含非灵兽单位 %d（当前 target=ally/all；force1 无队友概念、法宝不可被攻击，减伤数值不受影响；X-spec §5.2 D-G 已冻结为 P2 不修）", jl133Ally2)
	}
}

// TestJL133KuXingTickExpire 苦行状态到期走 tickLingers：3 回合后状态清除、减免池
// 撤除（真实回合尾路径，不手工删状态）。
func TestJL133KuXingTickExpire(t *testing.T) {
	srv, sess, ctx, uid, _ := jl133FightSession(t, jl133SkillID(t, "1330301"))
	if _, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1330301", Force: 1, Order: fightSelfOrder,
	}); err != nil {
		t.Fatalf("苦行 Resolve 失败: %v", err)
	}
	if ctx.ShieldPool("苦行") == nil {
		t.Fatal("苦行未登记减免池")
	}
	// 把全部 linger 推到最后一跳（等价于打完 3 回合），走真实 tickLingers。
	for i := range ctx.Lingers {
		ctx.Lingers[i].Rounds = 1
	}
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if p := ctx.ShieldPool("苦行"); p != nil {
		t.Errorf("苦行 3 回合到期后池未撤，余量=%d", p.Amount)
	}
	if ctx.FindState(uid, "苦行") != nil {
		t.Error("苦行 3 回合到期后状态未清（tickLingers 未走 expirePool）")
	}
}

// ==========================================================================
// G. 行为守卫：蚩尤之力（只吸物理、魔法不吸、shared 全成员吃池）
// ==========================================================================

// TestJL133ChiYouZhiLi 133100 蚩尤之力（desc：「为周围范围目标吸收物理伤害，吸收
// 伤害量有上限 (q+X)*3.33」）：
//   - 物理伤害被池吸收（剩余 0）；魔法伤害不吸（原额落地）；
//   - shared：状态只挂中心（客户端只画一个罩子），但全部成员吃同一个池；
//   - 池上限 = 公式值（单份）。
func TestJL133ChiYouZhiLi(t *testing.T) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{}, hps: map[int32][2]int32{},
		mps: map[int32][2]int32{}, skills: map[int32][]uint32{},
	}
	ctx.RegisterAt(jl133Player, UnitHero, 1, 8)
	src.hps[jl133Player] = [2]int32{8000, 10000}
	src.attrs[jl133Player] = map[string]uint64{"iAttack": testIAttack, "iQiangfeng": 0}
	// rect 5×3 圈内两名友方（玩家 order8 中心；order7/9 同排左右）。
	ctx.RegisterAt(jl133Ally, UnitHero, 1, 7)
	src.hps[jl133Ally] = [2]int32{8000, 10000}
	src.attrs[jl133Ally] = map[string]uint64{"iAttack": 100, "iQiangfeng": 0}
	ctx.RegisterAt(jl133Ally2, UnitSummon, 1, 9)
	src.hps[jl133Ally2] = [2]int32{8000, 10000}
	src.attrs[jl133Ally2] = map[string]uint64{"iAttack": 100, "iQiangfeng": 0}
	ctx.SetSource(src)

	g := jl133Run(t, ctx, "1331001", jl133Player, 1, 8, jl133Scope(39))
	if len(g.Addons) == 0 {
		t.Error("蚩尤之力未发 50 状态行")
	}
	pool := ctx.ShieldPool("蚩尤之力")
	if pool == nil {
		t.Fatal("蚩尤之力未登记吸收池")
	}
	if len(pool.Members) != 3 {
		t.Errorf("shared 池成员应 3 个（中心+左右友方），实得 %d", len(pool.Members))
	}
	// 状态只挂中心（客户端只画一个罩子）。
	if ctx.FindState(jl133Player, "蚩尤之力") == nil {
		t.Error("蚩尤之力中心成员未挂状态")
	}
	for _, fid := range []int32{jl133Ally, jl133Ally2} {
		if ctx.FindState(fid, "蚩尤之力") != nil {
			t.Errorf("shared 非中心成员 %d 不应挂状态（客户端会画多个重叠罩子）", fid)
		}
	}
	// 池上限 = 1 级公式 (0+340)*3.33（单份）。
	capExpr, _ := effString(jl133Defs(t, "1331001")[0].Params, "absorb_formula")
	wantCap, err := evalSkillExpr(capExpr, jl133Scope(39))
	if err != nil {
		t.Fatalf("蚩尤之力 absorb_formula 求值失败: %v", err)
	}
	if pool.Amount != int64(wantCap) {
		t.Errorf("蚩尤之力池余量=%d，应公式值 %d", pool.Amount, wantCap)
	}
	// 物理：非中心成员也被吸收（shared 全成员）。
	e, _ := jl133Engine(ctx, jl133Enemy)
	if left := e.emitDamage(jl133Ally, 500, true); left != 0 {
		t.Errorf("蚩尤之力物理伤害应被吸收（剩余 0），实得剩余 %d", left)
	}
	if pool.Amount != int64(wantCap)-500 {
		t.Errorf("吸收 500 后池余量=%d，应 %d", pool.Amount, int64(wantCap)-500)
	}
	// 魔法：不吸（physical_only）。
	e2, gMagic := jl133Engine(ctx, jl133Enemy)
	if left := e2.emitDamage(jl133Ally2, 500, false); left != 500 {
		t.Errorf("蚩尤之力不应吸收魔法伤害（剩余应 500），实得剩余 %d", left)
	}
	if pool.Amount != int64(wantCap)-500 {
		t.Errorf("魔法伤害不得耗池：池余量=%d，应仍 %d", pool.Amount, int64(wantCap)-500)
	}
	if n := jl133DamageRows(gMagic, jl133Ally2); n != 1 {
		t.Errorf("魔法伤害应落地 1 条伤害行，实得 %d", n)
	}
}

// ==========================================================================
// H. 行为守卫：4 个被动（战神 / 狂血 / 绝境 / 神明）
// ==========================================================================

// TestJL133ZhanShen 133010 战神被动（desc：「受到伤害超过气血上限 50% 时，回复
// (q+X)*1 气血」）：
//   - 单次伤害 > 50% 上限触发回血；≤50% 不触发；
//   - 回血量按学习等级取 by_id 公式（1 级 +111、5 级 +3273，不写死满级）。
func TestJL133ZhanShen(t *testing.T) {
	// 1 级：伤害 6000 > 10000/2 → 触发；公式 (0+111)*1=111。
	check := func(t *testing.T, lv string, wantHeal int64) {
		ctx, _ := jl133BasicCtx()
		ctx.SetPassives(jl133Player, []string{lv})
		e, g := jl133Engine(ctx, jl133Enemy)
		e.emitDamage(jl133Player, 6000, true)
		heals := jl133HealRows(g, jl133Player)
		found := false
		for _, v := range heals {
			if int64(v) == wantHeal {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 战神：受 6000 伤害（>50%% 上限 10000）应回血 %d，实得回血行 %v（被动钩子缺失）",
				lv, wantHeal, heals)
		}
	}
	check(t, "1330101", 111)
	check(t, "1330105", 3273)

	// 条件反例：伤害 4000 ≤ 5000（50%）不触发。
	ctx, _ := jl133BasicCtx()
	ctx.SetPassives(jl133Player, []string{"1330105"})
	e, g := jl133Engine(ctx, jl133Enemy)
	e.emitDamage(jl133Player, 4000, true)
	if heals := jl133HealRows(g, jl133Player); len(heals) != 0 {
		t.Errorf("战神：伤害 4000 未超过上限 50%%，不应回血，实得 %v", heals)
	}
}

// TestJL133KuangXue 133020 狂血被动（desc：「受到暴击时提高气血上限并回复
// (q+X)/2.4 气血」，口径：上限提升量 = 回复量）：
//   - 被暴击时回血 + 状态层 iHpMax 增量，两者相等；
//   - 逐级公式（1 级 (0+111)/2.4=46，5 级 (0+3273)/2.4=1363）。
func TestJL133KuangXue(t *testing.T) {
	check := func(t *testing.T, lv string, want int64) {
		ctx, src := jl133BasicCtx()
		src.hps[jl133Player] = [2]int32{100000, 100000}
		src.attrs[jl133Enemy]["iWuliBaoji"] = 100000 // 暴击率钳 75%，循环必中
		ctx.SetPassives(jl133Player, []string{lv})

		foundCrit := false
		var heals []int32
		var maxAdd int32
		for i := 0; i < 300 && !foundCrit; i++ {
			e, g := jl133Engine(ctx, jl133Enemy)
			e.emitDamage(jl133Player, 100, true)
			for _, r := range g.Rows {
				if r.Target == jl133Player && r.Kind == "hp" && r.Value < 0 && r.Crit {
					foundCrit = true
				}
			}
			if foundCrit {
				heals = jl133HealRows(g, jl133Player)
				if mods := ctx.StateAttrMods(jl133Player); mods != nil {
					maxAdd = int32(mods["iHpMax"])
				}
			}
		}
		if !foundCrit {
			t.Fatalf("%s 狂血：300 次攻击仍未出现暴击（暴击率 75%%），测试环境异常", lv)
		}
		foundHeal := false
		for _, v := range heals {
			if int64(v) == want {
				foundHeal = true
			}
		}
		if !foundHeal {
			t.Errorf("%s 狂血：被暴击应回血 %d，实得回血行 %v（gap E-B 被暴击钩子缺失）", lv, want, heals)
		}
		if int64(maxAdd) != want {
			t.Errorf("%s 狂血：气血上限提升量=%d，应 = 回复量 %d（口径：提高上限量=回复量）", lv, maxAdd, want)
		}
	}
	// 公式值由 desc 公式直接求值（不写死取整方式）。
	check1 := uint64(0)
	if v, err := evalSkillExpr("(#k(iQiangfeng)+111)/2.4", jl133Scope(20)); err == nil {
		check1 = v
	} else {
		t.Fatalf("狂血 1 级公式求值失败: %v", err)
	}
	check5 := uint64(0)
	if v, err := evalSkillExpr("(#k(iQiangfeng)+3273)/2.4", jl133Scope(109)); err == nil {
		check5 = v
	} else {
		t.Fatalf("狂血 5 级公式求值失败: %v", err)
	}
	check(t, "1330201", int64(check1))
	check(t, "1330205", int64(check5))
}

// TestJL133JueJing 133090 绝境被动（desc：「使一次将气血降到 20% 以下的伤害失效，
// 内置冷却回合数 8/7/6（逐级递减）」）。
//
// 触发条件按已冻结口径（基线 stub_login.py:4297 `cur_hp > th and cur_hp - dmg < th`，
// th=20%）：必须**从 20% 以上跌破 20%** 才失效；当前血已 <20% 时，该伤害不是
// 「让你降到 20% 的伤害」，不触发（X-spec U15 同口径）。
//   - 25% 血受 600 → 1900/10000=19% < 20% → 失效（0 伤害行、返回 0）；
//   - 内置 CD 键 passive:133090，逐级 8/7/6；
//   - 反例：50% 血受 500 后仍 >20%，伤害正常落地、不登记 CD。
func TestJL133JueJing(t *testing.T) {
	cases := []struct {
		lv string
		cd int32
	}{
		{"1330901", 8}, {"1330902", 7}, {"1330903", 6},
	}
	for _, tc := range cases {
		t.Run(tc.lv, func(t *testing.T) {
			ctx, src := jl133BasicCtx()
			src.hps[jl133Player] = [2]int32{2500, 10000} // 25%，受 600 → 19%，从 20% 以上跌破
			ctx.SetPassives(jl133Player, []string{tc.lv})
			e, g := jl133Engine(ctx, jl133Enemy)
			left := e.emitDamage(jl133Player, 600, true)
			if left != 0 || jl133DamageRows(g, jl133Player) != 0 {
				t.Errorf("%s 绝境：从 20%% 以上跌破 20%% 的伤害应失效（返回 0/无伤害行），实得 left=%d rows=%d（gap E-C 未实现）",
					tc.lv, left, jl133DamageRows(g, jl133Player))
			}
			if cd, ok := ctx.CDLeft(jl133Player, "passive:133090"); !ok || cd != tc.cd {
				t.Errorf("%s 绝境：内置 CD=(%d,%v)，应 %d（desc 冷却回合数逐级 8/7/6）", tc.lv, cd, ok, tc.cd)
			}
		})
	}
	// 反例 A：50% 血受 500 → 45%，仍 >20%，伤害正常落地且不登记 CD。
	ctx, src := jl133BasicCtx()
	src.hps[jl133Player] = [2]int32{5000, 10000}
	ctx.SetPassives(jl133Player, []string{"1330901"})
	e, g := jl133Engine(ctx, jl133Enemy)
	if left := e.emitDamage(jl133Player, 500, true); left != 500 {
		t.Errorf("绝境：50%% 血受 500 后仍在 20%% 以上，伤害应正常落地 500，实得 %d", left)
	}
	if _, ok := ctx.CDLeft(jl133Player, "passive:133090"); ok {
		t.Error("绝境：条件未满足时不得登记内置 CD")
	}
	_ = g

	// 反例 B：当前已 <20%（10%）时受 500，不属于「让你降到 20% 的伤害」，不得触发
	// （基线条件要求 cur_hp > th；X-spec U15）。
	ctx2, src2 := jl133BasicCtx()
	src2.hps[jl133Player] = [2]int32{1000, 10000}
	ctx2.SetPassives(jl133Player, []string{"1330901"})
	e2, _ := jl133Engine(ctx2, jl133Enemy)
	if left := e2.emitDamage(jl133Player, 500, true); left != 500 {
		t.Errorf("绝境：当前血已低于 20%% 时伤害不应失效（基线要求从 20%% 以上跌破），应落地 500，实得 %d", left)
	}
	if _, ok := ctx2.CDLeft(jl133Player, "passive:133090"); ok {
		t.Error("绝境：当前血已低于 20% 时不得登记内置 CD")
	}
}

// TestJL133ShenMing 133110 神明被动（desc：「受到伤害减少 25%」= ×0.75）：
// 固定伤害 1000 → 落地 750。
func TestJL133ShenMing(t *testing.T) {
	ctx, _ := jl133BasicCtx()
	ctx.SetPassives(jl133Player, []string{"1331101"})
	e, g := jl133Engine(ctx, jl133Enemy)
	left := e.emitDamage(jl133Player, 1000, true)
	if left != 750 {
		t.Errorf("神明：1000 伤害应减少 25%% 后剩 750，实得 %d（gap E-D 未实现）", left)
	}
	if n := jl133DamageRows(g, jl133Player); n != 1 {
		t.Errorf("神明：应恰 1 条伤害行，实得 %d", n)
	}
	for _, r := range g.Rows {
		if r.Target == jl133Player && r.Kind == "hp" && r.Value == -1000 {
			t.Errorf("神明：4 行仍为 -1000（未减伤），应为 -750")
		}
	}
}
