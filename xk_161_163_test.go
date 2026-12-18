package fs2server

// xk_161_163_test.go —— 八景宫 161/162/163 三系保真守卫（task-3，X-test）
//
// 断言基准（唯一权威，不迎合当前实现）：
//   - 客户端权威表 embed/info/info_skill_config.lua.dec 的 desc/bout_last/bout_cd/
//     need/xuli/scope/grade，已解析快照：tmp/bj_team/161_client.md；
//   - 状态名/描述：embed/info/info_fight_status.lua.dec（wire 键经 status_names.json）；
//   - 运行数据：embed/data/skills_data.json（快照 2026-12-03 19:36:44 +08:00）。
//
// 覆盖任务要求的六类维度：
//  1. per-level 公式（161040 五级 +111/+340/+982/+2182/+3273，
//     161050/161090 ×0.6、161100 ×0.33 逐级常数）；
//  2. 目标选择（161050 四目标 + 点选目标首位、161090 客户端 fanwei1 十字 5 格、
//     161100 己方群体回蓝）；
//  3. 状态回合/层数（反噬 turns=2/max_layers=4、木强则折+迟缓 turns=2、
//     冲盈 3 回合 4 层）；
//  4. 资源（cd/need/xuli per-level）；
//  5. 特殊机制（玄之又玄 interrupt + cd_up 净 +2、道生一 cast_skill 逐级碎镜、
//     熄灭 restore_mp 同值回蓝、上善 restore_mp、清净被动回蓝）；
//  6. 未实现机制：以 t.Skip 标注「待引擎/待数据」并写明验收口径（不留空占位）。
//
// 行为断言优先走真实入口：skillHandler.Resolve / resolveTargets / scopeTargetSpec /
// fireTriggers（触发框架），数据断言直读 skills_data.json（含 resolveEffectFormulas
// 的 per-level 解析路径）。测试只读数据、不改产品代码。
//
// 工具函数统一 bj 前缀，避免与同包其他测试（vx/xk/jl/sw 前缀）redeclared。

import (
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
	"time"
)

// ============================================================================
// 工具函数（bj 前缀）
// ============================================================================

// bjData 读真实技能表（失败即 Fatal）。
func bjData(t *testing.T) *skillpkg.SkillDataFile {
	t.Helper()
	d, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data.json 失败: %v", err)
	}
	return d
}

// bjLevels 某组全部 7 位技能 id（升序，即 1..5 级）。
func bjLevels(t *testing.T, group string) []string {
	t.Helper()
	d := bjData(t)
	out := []string{}
	for sid := range d.ByID {
		if len(sid) == 7 && sid[:6] == group {
			out = append(out, sid)
		}
	}
	// 冒泡排序（级别少，避免引 sort 依赖与既有测试风格冲突）。
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// bjGroupDefs 组级 effect_defs（引擎真实读取点 EffectDefsOf）。
func bjGroupDefs(t *testing.T, group string) []skillpkg.EffectDef {
	t.Helper()
	g := bjData(t).ByGroup[group]
	if g == nil {
		t.Fatalf("skills_data.json 缺 by_group.%s", group)
	}
	return g.EffectDefs
}

// bjResolvedDefs 走引擎真实路径把组级 defs 的公式索引解析成 per-level 表达式
// （skills_data.go resolveEffectFormulas 同款：by_id formulas 优先，空则回退组级）。
func bjResolvedDefs(t *testing.T, sid string) []skillpkg.EffectDef {
	t.Helper()
	d := bjData(t)
	info := d.ByID[sid]
	if info == nil {
		t.Fatalf("%s 不在 skills_data.json", sid)
	}
	defs := d.EffectDefsOf(sid)
	if len(defs) == 0 {
		t.Fatalf("%s 组级缺 effect_defs", sid)
	}
	formulas := info.Formulas
	if len(formulas) == 0 {
		if g := d.GroupOf(sid); g != nil {
			formulas = g.Formulas
		}
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, formulas)
	if err != nil {
		t.Fatalf("%s 公式索引解析失败: %v", sid, err)
	}
	return resolved
}

// bjDefByType 找指定 type（state 非空时还要求 state 匹配）的效果声明。
func bjDefByType(defs []skillpkg.EffectDef, typ, state string) *skillpkg.EffectDef {
	for i := range defs {
		if defs[i].Type != typ {
			continue
		}
		if state == "" {
			return &defs[i]
		}
		if s, _ := effString(defs[i].Params, "state"); s == state {
			return &defs[i]
		}
	}
	return nil
}

// bjNewCtx 八景宫测试 fixture：
//
//	我方 100001（施法者，order8）、100002（队友，order9）；
//	敌方 900001（点选中心 order13）、900002(order12)、900003(order14)、
//	     900004(order8)、900005(order18)、900006(order7 对角)、900007(order9 对角)。
//
// 属性 iQiangshui=100 / iQiangdi=200 / iQianghuo=150，便于按 desc 公式心算期望值；
// sids 为施法者技能表（Resolve 要求 skillID ∈ 技能表）。
func bjNewCtx(t *testing.T, sids ...string) (*TurnCtx, *stubUnitSource) {
	t.Helper()
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(100002, UnitHero, 1, 9)
	for _, e := range []struct {
		id    int32
		order int32
	}{
		{900001, 13}, // 点选中心 (2,2)
		{900002, 12}, // 左
		{900003, 14}, // 右
		{900004, 8},  // 上
		{900005, 18}, // 下
		{900006, 7},  // 左上对角
		{900007, 9},  // 右上对角
	} {
		ctx.RegisterAt(e.id, UnitEnemy, 2, e.order)
	}
	skills := make([]uint32, 0, len(sids))
	for _, s := range sids {
		u, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			t.Fatalf("技能 id %q 非法: %v", s, err)
		}
		skills = append(skills, uint32(u))
	}
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {
				"iAttack": 307, "iQiangshui": 100, "iQiangdi": 200, "iQianghuo": 150,
				"iFashuChuantou": 300, "iHpMax": 12800, "iMpMax": 20000, "iSpeed": 100,
			},
			100002: {
				"iQiangshui": 100, "iQiangdi": 200, "iHpMax": 12000, "iMpMax": 20000, "iSpeed": 90,
			},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800},
			100002: {5000, 12000},
			900001: {5000, 5000}, // 100% 血（水击三千：点选目标即使不是最少血也须首位）
			900002: {1000, 5000}, // 20%
			900003: {2000, 5000}, // 40%
			900004: {4000, 5000}, // 80%
			900005: {3000, 5000}, // 60%
			900006: {4500, 5000}, // 90%
			900007: {3500, 5000}, // 70%
		},
		mps: map[int32][2]int32{
			100001: {10000, 20000},
			100002: {5000, 20000},
		},
		skills: map[int32][]uint32{100001: skills},
	}
	// 目标抗性属性（命中率公式 如「70+100-2000/#k(iQianghuo)*100-70+…」按目标抗性求值）：
	// 设 8000 使 2000/8000*100=25 的扣减很小、命中率饱和，避免行为断言被随机命中率干扰。
	for _, id := range []int32{900001, 900002, 900003, 900004, 900005, 900006, 900007} {
		src.attrs[id] = map[string]uint64{
			"iQianghuo": 8000, "iQiangdi": 8000, "iQiangfeng": 8000, "iKangshui": 0,
		}
	}
	ctx.SetSource(src)
	return ctx, src
}

// bjResolve 走真实入口 skillHandler.Resolve（不手工注入 __scope 等旁路）。
func bjResolve(t *testing.T, ctx *TurnCtx, sid string, force, order int32) []CastPlan {
	t.Helper()
	plans, err := (skillHandler{}).Resolve(ctx, FightCmd{
		OpID: 100001, Action: "skill", SkillID: sid, Force: force, Order: order,
	})
	if err != nil {
		t.Fatalf("%s Resolve 失败: %v", sid, err)
	}
	if len(plans) == 0 {
		t.Fatalf("%s Resolve 未产出 CastPlan", sid)
	}
	return plans
}

// bjFirstGroup 取首个计划的动作组（断言前置对空保护）。
func bjFirstGroup(t *testing.T, plans []CastPlan) ActionGroup {
	t.Helper()
	if len(plans[0].Groups) == 0 {
		t.Fatalf("CastPlan 无动作组: %+v", plans[0])
	}
	return plans[0].Groups[0]
}

// bjRows 按 Kind 过滤行（hp=4 行 / mp=5 行）。
func bjRows(g ActionGroup, kind string) []EffectRow {
	out := []EffectRow{}
	for _, r := range g.Rows {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

// bjTargetValues 某目标某 Kind 的全部行值（保持产出顺序）。
func bjTargetValues(g ActionGroup, target int32, kind string) []int32 {
	out := []int32{}
	for _, r := range g.Rows {
		if r.Target == target && r.Kind == kind {
			out = append(out, r.Value)
		}
	}
	return out
}

// bjAddonHas 动作组是否含指定 addon 行（clear=true 找 51 清除行）。
func bjAddonHas(g ActionGroup, target int32, key string, clear bool) bool {
	for _, a := range g.Addons {
		if a.Target == target && a.Key == key && a.Clear == clear {
			return true
		}
	}
	return false
}

// bjFindLinger 查 TurnCtx 登记的 Linger（dot/hot 真实登记口）。
func bjFindLinger(ctx *TurnCtx, target int32, key string) *LingerTick {
	for i := range ctx.Lingers {
		if ctx.Lingers[i].Target == target && ctx.Lingers[i].Key == key {
			return &ctx.Lingers[i]
		}
	}
	return nil
}

// bjSameIDs 比较 int32 切片（顺序敏感）。
func bjSameIDs(got, want []int32) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// bjWalkState 深度遍历效果声明（含 trigger.params.effects 等嵌套），
// 对每个带 state==want 的 map 回调（数据层状态声明扫描）。
func bjWalkState(node any, want string, cb func(m map[string]any)) {
	switch v := node.(type) {
	case map[string]any:
		if s, _ := v["state"].(string); s == want {
			cb(v)
		}
		for _, x := range v {
			bjWalkState(x, want, cb)
		}
	case []any:
		for _, x := range v {
			bjWalkState(x, want, cb)
		}
	}
}

// bjCombatSession 开一场斩妖战（回合引擎级守卫的真实入口）：玩家走八景宫·逍遥
// （School=6/Depart=11 → 161 系），属性 iQiangshui=100/iQiangdi=200；斩妖战单敌
// 299999（order13），无灵兽/法宝。返回 server/session/tables 以便直接调用
// fireRoundEndTriggers / settleRoundStateStacks / fireStateCastHooks。
func bjCombatSession(t *testing.T, skills ...uint32) (*Server, *session, *fightpkg.FightTables) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 6
	sess.actor.State.Depart = 11
	sess.actor.State.Skills = skills
	sess.actor.State.Attrs["iQiangshui"] = 100
	sess.actor.State.Attrs["iQiangdi"] = 200
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 120*time.Millisecond)
	return srv, sess, mustFightTables(t)
}

// ============================================================================
// 1. per-level 公式（数据 + resolveEffectFormulas 真实解析路径）
// ============================================================================

// TestBJ161_FormulaPerLevel 守卫 161 系四组主动技的 per-level 公式（客户端权威表）：
//
//	161040 碎镜：   #k(iQiangshui)+111/340/982/2182/3273（单体水伤，desc 无倍率）
//	161050 水击三千：(#k(iQiangshui)+340/982/2182/3273)*0.6（各级 ×0.6）
//	161090 无为：   (#k(iQiangshui)+111/340/982/2182/3273)*0.6（各级 ×0.6）
//	161100 上善：   (#k(iQiangshui)+340/982/2182/3273)*0.33（各级 ×0.33）
//
// 断言同时覆盖 by_id.formulas（公式源）与 resolveEffectFormulas（引擎读取路径）：
// 组级常量会污染低等级（D2 坑），必须逐级解出各自表达式。
func TestBJ161_FormulaPerLevel(t *testing.T) {
	cases := []struct {
		group string
		typ   string            // 组级效果类型（161100 上善是 restore_mp）
		want  map[string]string // sid → 期望 per-level 表达式
	}{
		{"161040", "damage", map[string]string{
			"1610401": "#k(iQiangshui)+111",
			"1610402": "#k(iQiangshui)+340",
			"1610403": "#k(iQiangshui)+982",
			"1610404": "#k(iQiangshui)+2182",
			"1610405": "#k(iQiangshui)+3273",
		}},
		{"161050", "damage", map[string]string{
			"1610501": "(#k(iQiangshui)+340)*0.6",
			"1610502": "(#k(iQiangshui)+982)*0.6",
			"1610503": "(#k(iQiangshui)+2182)*0.6",
			"1610504": "(#k(iQiangshui)+3273)*0.6",
		}},
		{"161090", "damage", map[string]string{
			"1610901": "(#k(iQiangshui)+111)*0.6",
			"1610902": "(#k(iQiangshui)+340)*0.6",
			"1610903": "(#k(iQiangshui)+982)*0.6",
			"1610904": "(#k(iQiangshui)+2182)*0.6",
			"1610905": "(#k(iQiangshui)+3273)*0.6",
		}},
		{"161100", "restore_mp", map[string]string{
			"1611001": "(#k(iQiangshui)+340)*0.33",
			"1611002": "(#k(iQiangshui)+982)*0.33",
			"1611003": "(#k(iQiangshui)+2182)*0.33",
			"1611004": "(#k(iQiangshui)+3273)*0.33",
		}},
	}
	d := bjData(t)
	for _, c := range cases {
		levels := bjLevels(t, c.group)
		if len(levels) != len(c.want) {
			t.Errorf("%s 应有 %d 级，实得 %d（%v）", c.group, len(c.want), len(levels), levels)
			continue
		}
		for _, sid := range levels {
			info := d.ByID[sid]
			if info == nil || len(info.Formulas) == 0 {
				t.Errorf("%s 缺 by_id.formulas（per-level 公式源）", sid)
				continue
			}
			if got := info.Formulas[0]; got != c.want[sid] {
				t.Errorf("%s per-level 公式应为 %q（客户端权威表 desc），实得 %q",
					sid, c.want[sid], got)
			}
			// 引擎读取路径：组级 effect_defs 的 formula 索引必须解析成同一 per-level 表达式。
			defs := bjResolvedDefs(t, sid)
			eff := bjDefByType(defs, c.typ, "")
			if eff == nil {
				t.Errorf("%s 缺 %s 效果声明", sid, c.typ)
				continue
			}
			if got, _ := effString(eff.Params, "formula"); got != c.want[sid] {
				t.Errorf("%s 引擎解析后的 %s formula 应为 %q，实得 %q", sid, c.typ, c.want[sid], got)
			}
		}
	}
}

// ============================================================================
// 2. 碎镜 161040：普通单体伤害（非蓄力）+ 逐级伤害值 + CD
// ============================================================================

// TestBJ161_ShuiJing_DamagePerLevel 守卫 161040 碎镜（desc「单体法术攻击对目标造成
// #f[#k(iQiangshui)+N]水伤害」）：
//   - 客户端权威表 1610402~05 的 xuli 均为 "0"，desc 无蓄力语义 → 不得被判为蓄力技
//     （D13 坑：数据 xuli 字段错会把普通伤害技变成蓄力技，当回合不出伤害）；
//   - 各级施放伤害 = 施法者 iQiangshui + N（111/340/982/2182/3273），逐级验证；
//   - 客户端 bout_cd 均为 "0" → 施放后 CD 登记 0（可连续施放）。
func TestBJ161_ShuiJing_DamagePerLevel(t *testing.T) {
	for _, sid := range []string{"1610402", "1610403", "1610404", "1610405"} {
		if skillIsChargeSkill(sid) {
			t.Errorf("%s 碎镜 desc 为直接单体水伤、客户端权威表 xuli=0，不应判为蓄力技"+
				"（当回合应直接出伤害）", sid)
		}
	}

	const iQiangshui = int32(100)
	cases := []struct {
		sid string
		add int32
	}{
		{"1610402", 340},
		{"1610403", 982},
		{"1610404", 2182},
		{"1610405", 3273},
	}
	for _, c := range cases {
		ctx, _ := bjNewCtx(t, c.sid)
		plans := bjResolve(t, ctx, c.sid, 2, 13)
		if plans[0].NoCast {
			t.Errorf("%s Resolve 产出无施法壳姿势组（NoCast）——碎镜不是蓄力技", c.sid)
			continue
		}
		g := bjFirstGroup(t, plans)
		want := int32(-(iQiangshui + c.add))
		got := bjTargetValues(g, 900001, "hp")
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s 对点选目标 900001 应恰 1 段水伤 %d（iQiangshui+N），实得 %v",
				c.sid, want, got)
		}
		// 15 iHpPercent 行与 4 行成对（伤害后血条百分比：5000 - dmg，
		// 走 battlePct 单一真值源——四舍五入 + 钳 0..100）。
		remain := int32(5000) - (iQiangshui + c.add)
		if remain < 0 {
			remain = 0
		}
		wantPct := battlePct(remain, 5000)
		foundPct := false
		for _, p := range g.Percents {
			if p.Target == 900001 && p.Prop == "iHpPercent" && p.Value == wantPct {
				foundPct = true
			}
		}
		if !foundPct {
			t.Errorf("%s 缺 15 iHpPercent 行（应 %d）：%+v", c.sid, wantPct, g.Percents)
		}
		// 客户端 bout_cd=0 → 施放后 CD 登记 0。
		if left, ok := ctx.CDLeft(100001, c.sid); !ok || left != 0 {
			t.Errorf("%s 客户端 bout_cd=0，施放后 CD 应登记 0，实得 left=%d ok=%v",
				c.sid, left, ok)
		}
	}
}

// ============================================================================
// 3. 水击三千 161050：4 目标 + 点选目标首位 + 蓄力 xuli=1 + ×0.6
// ============================================================================

// TestBJ161_ShuiJiSanQian_FourTargets 守卫 161050 水击三千：
//   - 客户端权威表各级 xuli=1、bout_cd=5 → 蓄力技（姿势组无 13/伤害；释放组出伤害）；
//   - desc「对4个目标造成…第一个目标为选定目标，其余3个为场上血最少的目标」：
//     释放组必须恰 4 段伤害，首目标 = 点选目标（即使它血量百分比最高），
//     其余按 hp_percent 升序取 3 个；
//   - 每段伤害 = round((iQiangshui+N)*0.6)，per-level（1610503：iQiangshui=100 → 1369）。
func TestBJ161_ShuiJiSanQian_FourTargets(t *testing.T) {
	// 数据：sort/hp_percent/asc/count=4（点选目标占首由 parseTargetSpec 块 A 硬规则保证）。
	d := bjData(t)
	spec := scopeTargetSpec(d.ByID["1610503"])
	if spec == nil || spec.Selector != "sort" || spec.Count != 4 ||
		spec.By != "hp_percent" || spec.Order != "asc" {
		t.Fatalf("161050 水击三千 target 应为 sort/hp_percent/asc/count=4（desc「4个目标…其余3个血最少」），实得 %+v", spec)
	}
	if !skillIsChargeSkill("1610503") {
		t.Errorf("161050 客户端权威表各级 xuli=1，应判为蓄力技")
	}

	// 阶段一：姿势组（本回合只发蓄力动作，不执行效果、不出伤害行）。
	ctx, _ := bjNewCtx(t, "1610503")
	plans := bjResolve(t, ctx, "1610503", 2, 13)
	if !plans[0].NoCast {
		t.Errorf("蓄力技施放当回合应产出无施法壳姿势组（NoCast），实得 %+v", plans[0])
	}
	g := bjFirstGroup(t, plans)
	if len(bjRows(g, "hp")) != 0 {
		t.Errorf("蓄力姿势阶段不应产出伤害行，实得 %v", bjRows(g, "hp"))
	}
	hasPose := false
	for _, a := range g.Addons {
		if a.Target == 100001 && a.Key == "xuli" && a.Bout != nil && *a.Bout == 999 {
			hasPose = true
		}
	}
	if !hasPose {
		t.Errorf("蓄力姿势组应含 50,self,xuli,999（蓄力状态行），实得 %+v", g.Addons)
	}

	// 阶段二：释放阶段（真实入口 ReleasePhase=true）→ 4 段伤害 + 清蓄力状态。
	ctx2, _ := bjNewCtx(t, "1610503")
	ctx2.ReleasePhase = true
	plans = bjResolve(t, ctx2, "1610503", 2, 13)
	g = bjFirstGroup(t, plans)
	hps := bjRows(g, "hp")
	if len(hps) != 4 {
		t.Fatalf("水击三千 desc「对4个目标」应恰 4 段伤害，实得 %d 段: %v", len(hps), hps)
	}
	// 首位必须是被点选的目标（cmdOrder=13 → 900001，其血量百分比 100% 最高）。
	if hps[0].Target != 900001 {
		t.Errorf("desc「第一个目标为选定目标」：首段应打点选目标 900001，实得 %d（顺序 %v）",
			hps[0].Target, hps)
	}
	// 其余 3 个 = 场上血最少：900002(20%%)、900003(40%%)、900005(60%%)。
	wantTargets := []int32{900001, 900002, 900003, 900005}
	gotTargets := []int32{}
	for _, r := range hps {
		gotTargets = append(gotTargets, r.Target)
	}
	if !bjSameIDs(gotTargets, wantTargets) {
		t.Errorf("水击三千目标集合应为 %v（点选 + 3 个血最少），实得 %v", wantTargets, gotTargets)
	}
	// 1610503：formula=(iQiangshui+2182)*0.6 → round((100+2182)*0.6)=round(1369.2)=1369。
	wantDmg := int32(1369)
	for _, r := range hps {
		if r.Value != -wantDmg {
			t.Errorf("1610503 每段伤害应为 -%d（(iQiangshui+2182)*0.6），目标 %d 实得 %d",
				wantDmg, r.Target, r.Value)
		}
	}
	// 释放组必须发 51,self,xuli 清蓄力姿势。
	if !bjAddonHas(g, 100001, "xuli", true) {
		t.Errorf("蓄力释放组应发 51,self,xuli 清蓄力状态，实得 %+v", g.Addons)
	}
}

// ============================================================================
// 4. 无为 161090：客户端 scope=fanwei1 → 十字 5 格（不是 3×3 九宫格）
// ============================================================================

// TestBJ161_WuWei_Fanwei1Cross 守卫 161090 无为的范围形状：
// 客户端权威表 1610901~05 的 scope 均为 "fanwei1"（range_type：中心 + 上下左右 4 格，
// 共 5 格十字）；当前数据 target 写成 around 3×3（含 4 个对角 = 9 格）是范围超发。
// 断言：aoeOffsets 必须是十字四偏移（不含对角）+ resolveTargets 命中中心与四邻。
func TestBJ161_WuWei_Fanwei1Cross(t *testing.T) {
	d := bjData(t)
	info := d.ByID["1610903"]
	if info == nil {
		t.Fatal("skills_data.json 缺 1610903")
	}
	spec := scopeTargetSpec(info)
	if spec == nil || spec.Selector != "area" {
		t.Fatalf("161090 无为 target 应解析为 area（客户端 scope=fanwei1），实得 %+v", spec)
	}
	offs := aoeOffsets(spec)
	for _, o := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		if !offs[o] {
			t.Errorf("fanwei1 十字范围应含偏移 %v，实得偏移集 %v", o, offs)
		}
	}
	for _, o := range [][2]int{{-1, -1}, {-1, 1}, {1, -1}, {1, 1}} {
		if offs[o] {
			t.Errorf("客户端 scope=fanwei1 是十字（无对角），不应含对角偏移 %v（范围超发）", o)
		}
	}

	ctx, _ := bjNewCtx(t, "1610903")
	ids := resolveTargets(ctx, spec, 100001, 2, 13)
	want := []int32{900001, 900004, 900002, 900003, 900005}
	if !bjSameIDs(ids, want) {
		t.Fatalf("无为十字应命中 %v（中心 + 上下左右），实得 %v", want, ids)
	}
	for _, id := range ids {
		if id == 900006 || id == 900007 {
			t.Errorf("对角目标 %d 不应被 fanwei1 十字命中，实得 %v", id, ids)
		}
	}
}

// ============================================================================
// 5. 上善 161100：己方玩家单位群体回蓝（restore_mp ×0.33 per-level）
// ============================================================================

// TestBJ161_ShangShan_AllyGroupRestoreMP 守卫 161100 上善：
// desc「己方玩家单位群体回复#f[(#k(iQiangshui)+N)*0.33]法力」，客户端权威表
// scope=fanwei2（己方范围内群体）→ target 为 ally 群体（all 或 area/fanwei2）；
//   - 效果声明是 restore_mp（走 5 法力行，不是治疗）；
//   - 每个己方单位各回同额法力 = round((iQiangshui+N)*0.33)（1611003：round(2282*0.33)=753）。
func TestBJ161_ShangShan_AllyGroupRestoreMP(t *testing.T) {
	d := bjData(t)
	spec := scopeTargetSpec(d.ByID["1611003"])
	if spec == nil || spec.Side != "ally" {
		t.Fatalf("161100 上善 desc 为「己方玩家单位群体」，target side 应为 ally，实得 %+v", spec)
	}
	// 群体形态：全体（all）或范围（area，客户端 scope=fanwei2）；不得落单体。
	isGroup := spec.Selector == "all" || spec.Selector == "area" || spec.Fanwei != ""
	if !isGroup {
		t.Fatalf("161100 上善应是己方群体回蓝（all 或 fanwei2 范围），实得 selector=%q fanwei=%q",
			spec.Selector, spec.Fanwei)
	}
	defs := bjResolvedDefs(t, "1611003")
	if bjDefByType(defs, "restore_mp", "") == nil {
		t.Fatalf("1611003 缺 restore_mp 效果声明（desc 是回复法力，不是治疗）")
	}

	ctx, _ := bjNewCtx(t, "1611003")
	plans := bjResolve(t, ctx, "1611003", 1, 8)
	g := bjFirstGroup(t, plans)
	// 我方 = 100001（施法者）+ 100002（队友），各一条正 mp 行。
	want := int32(753)
	for _, fid := range []int32{100001, 100002} {
		vals := bjTargetValues(g, fid, "mp")
		// 施法者 100001 还有一条扣蓝行（need=mp:...，负值），只断言正的回蓝行。
		found := false
		for _, v := range vals {
			if v == want {
				found = true
			}
		}
		if !found {
			t.Errorf("上善应给己方单位 %d 回复 %d 法力（(iQiangshui+2182)*0.33），实得 mp 行 %v",
				fid, want, vals)
		}
	}
}

// ============================================================================
// 6. 清净 161010：被动回蓝（数据 + 待引擎行为标注）
// ============================================================================

// TestBJ161_QingJing_PassiveRestoreMP 守卫 161010 清净：
// 客户端 desc「被动技能，当你处在蓄力、隐身、封印、中邪状态时，自己回复
// #f[(#k(iQiangshui)+N)*0.33]法力值」；客户端状态表 qingjing 的 desc 进一步给出
// 触发时机「在回合结束时如果此目标处在蓄力、隐身、封印、中邪状态中，则自己回复法力值」。
//
// 数据层断言：1610101~05 为被动（passive=true）、无 CD/耗蓝、各级公式逐级正确；
// 组级 trigger 带 when_state（蓄力/隐身/封印/中邪）与 round_end 事件。
// 行为层（真实回合末入口 fireRoundEndTriggers）：带触发状态时回蓝 = round((iQiangshui+N)*0.33)，
// 不带任何触发状态时不回蓝。
func TestBJ161_QingJing_PassiveRestoreMP(t *testing.T) {
	d := bjData(t)
	adds := []string{"111", "340", "982", "2182", "3273"}
	levels := bjLevels(t, "161010")
	if len(levels) != len(adds) {
		t.Fatalf("161010 清净应有 5 级，实得 %d", len(levels))
	}
	for i, sid := range levels {
		info := d.ByID[sid]
		if info == nil {
			t.Errorf("缺 %s", sid)
			continue
		}
		if !info.Passive {
			t.Errorf("%s 清净是 passive 被动技，数据 passive=false", sid)
		}
		if info.CD != 0 || info.Need != "0" {
			t.Errorf("%s 被动技 CD/need 应为 0，实得 cd=%d need=%q", sid, info.CD, info.Need)
		}
		want := "(#k(iQiangshui)+" + adds[i] + ")*0.33"
		if len(info.Formulas) == 0 || info.Formulas[0] != want {
			got := ""
			if len(info.Formulas) > 0 {
				got = info.Formulas[0]
			}
			t.Errorf("%s 清净回蓝公式应为 %q，实得 %q", sid, want, got)
		}
	}
	// 组级 trigger 必须声明 round_end + when_state 四状态（客户端 qingjing desc 的触发时机与条件）。
	g := d.ByGroup["161010"]
	if g == nil || len(g.EffectDefs) == 0 {
		t.Fatalf("161010 缺组级 effect_defs（应是 on=round_end 的 trigger）")
	}
	trig := g.EffectDefs[0]
	if trig.Type != "trigger" {
		t.Fatalf("161010 组级效果应为 trigger，实得 %q", trig.Type)
	}
	inner := mapOf(trig.Params["params"])
	if inner == nil {
		inner = trig.Params
	}
	if on, _ := inner["on"].(string); on != "round_end" {
		t.Errorf("161010 清净 trigger.on 应为 round_end（客户端 desc：回合结束时），实得 %q", on)
	}
	hasStateGate := map[string]bool{}
	if arr, ok := inner["when_state"].([]any); ok {
		for _, x := range arr {
			if s, ok2 := x.(string); ok2 {
				hasStateGate[s] = true
			}
		}
	}
	for _, s := range []string{"蓄力", "隐身", "封印", "中邪"} {
		if !hasStateGate[s] {
			t.Errorf("161010 清净 trigger.when_state 应含「%s」（desc：蓄力/隐身/封印/中邪）", s)
		}
	}

	// 行为：回合末（真实入口）带「封印」状态 → 回蓝 357（1610103：(100+982)*0.33=357.06）。
	srv, sess, tables := bjCombatSession(t, 1610103)
	fs := sess.battle
	uid := int32(fs.primaryUID())
	fs.Ctx.AddState(uid, &activeState{Key: "封印", Turns: 2})
	soloPlayerForTest(fs).MP = 3000 // 腾出蓝量空间，避免满蓝钳制导致回蓝行被钳成 0
	mpBefore := soloPlayerForTest(fs).MP
	srv.Fight().fireRoundEndTriggers(sess, tables)
	if got, want := soloPlayerForTest(fs).MP-mpBefore, int32(357); got != want {
		t.Errorf("回合末带封印状态时清净应回蓝 %d（(iQiangshui+982)*0.33），实得 %d", want, got)
	}

	// 行为：不带任何触发状态 → 不回蓝。
	srv2, sess2, tables2 := bjCombatSession(t, 1610103)
	fs2 := sess2.battle
	soloPlayerForTest(fs2).MP = 3000
	mpBefore2 := soloPlayerForTest(fs2).MP
	srv2.Fight().fireRoundEndTriggers(sess2, tables2)
	if got := soloPlayerForTest(fs2).MP - mpBefore2; got != 0 {
		t.Errorf("回合末无触发状态（蓄力/隐身/封印/中邪）时清净不应回蓝，实得 %d", got)
	}
}

// ============================================================================
// 7. 反噬 162010：turns=2 / max_layers=4 / 重复叠加刷新
// ============================================================================

// TestBJ162_FanShi_Turns2MaxLayers4 守卫 162010 兵强则灭（desc「反噬状态下的目标
// 每次施放技能都会叠加一层此状态。反噬：每回合对目标造成火伤害，持续2回合，
// 最多叠加4层。每次叠加都会刷新回合数」）：
//   - 数据：dot state=反噬 turns=2 max_layers=4；
//   - 行为（真实 Resolve 登记路径）：重复施放逐层 +1，封顶 4 层，回合数每次刷新为 2；
//   - 50/52 状态行：fanshi 图标带层数参数（客户端 desc_ex「反噬伤害提升%s」）。
func TestBJ162_FanShi_Turns2MaxLayers4(t *testing.T) {
	defs := bjResolvedDefs(t, "1620103")
	dot := bjDefByType(defs, "dot", "反噬")
	if dot == nil {
		t.Fatalf("162010 缺 dot state=反噬 声明")
	}
	if n, _ := effInt(dot.Params, "turns"); n != 2 {
		t.Errorf("反噬 desc「持续2回合」，turns 应为 2，实得 %d", n)
	}
	if n, _ := effInt(dot.Params, "max_layers"); n != 4 {
		t.Errorf("反噬 desc「最多叠加4层」，max_layers 应为 4，实得 %d", n)
	}

	ctx, _ := bjNewCtx(t, "1620103")
	wantLayers := []int32{1, 2, 3, 4, 4} // 第 5 次封顶不再涨
	for i, want := range wantLayers {
		ctx.SetCD(100001, "1620103", 0) // 清 CD 便于连续施放（cd=4）
		plans := bjResolve(t, ctx, "1620103", 2, 13)
		g := bjFirstGroup(t, plans)
		lt := bjFindLinger(ctx, 900001, "反噬")
		if lt == nil {
			t.Fatalf("第 %d 次施放后应有反噬 Linger 登记", i+1)
		}
		if lt.Layers != want {
			t.Errorf("第 %d 次施放后反噬层数应为 %d（desc 最多4层），实得 %d", i+1, want, lt.Layers)
		}
		if lt.Rounds != 2 {
			t.Errorf("第 %d 次施放后反噬回合数应刷新为 2（desc 每次叠加刷新回合数），实得 %d",
				i+1, lt.Rounds)
		}
		if !ctx.HasState(900001, "反噬") {
			t.Errorf("第 %d 次施放后状态表应有「反噬」", i+1)
		}
		// 状态行 wire = fanshi（客户端 info_fight_status 反噬），且带 52 层数参数。
		hasWire, hasLayerParam := false, false
		for _, a := range g.Addons {
			if a.Target == 900001 && a.Key == "fanshi" && !a.Clear {
				hasWire = true
				if len(a.Params) > 0 && a.Params[0] == want {
					hasLayerParam = true
				}
			}
		}
		if !hasWire {
			t.Errorf("第 %d 次施放应发 50,fanshi 状态行，实得 %+v", i+1, g.Addons)
		}
		// 叠层（restack）路径必须发 52 层数行（D10 坑：只发 50 客户端层数不变）；
		// 首挂不强制——引擎全局口径：新登记 dot 只发 50（层数 1 为客户端默认值）。
		if want >= 2 && !hasLayerParam {
			t.Errorf("第 %d 次施放应发 52 层数行（fanshi 层数=%d），客户端层数才可见，实得 %+v",
				i+1, want, g.Addons)
		}
	}
}

// TestBJ162_FanShi_StackOnCast 守卫 desc「反噬状态下的目标每次施放技能都会叠加一层
// 此状态…最多叠加4层。每次叠加都会刷新回合数」：
//   - 数据：162010「兵强则灭」载体 buff 声明 on_cast_stack{state:反噬, kind:dot,
//     add:1, turns:2, max_layers:4}（观察者叠层契约）；
//   - 行为（真实入口 fireStateCastHooks，castPlan 对每次施法统一调用）：带载体状态的
//     单位施放法术后反噬层数 +1、回合刷新为 2、封顶 4 层。
func TestBJ162_FanShi_StackOnCast(t *testing.T) {
	defs := bjResolvedDefs(t, "1620103")
	carrier := bjDefByType(defs, "buff", "兵强则灭")
	if carrier == nil {
		t.Fatalf("162010 缺 buff 载体 state=兵强则灭（on_cast_stack 观察者叠层）")
	}
	ocs := mapOf(carrier.Params["on_cast_stack"])
	if ocs == nil {
		t.Fatalf("兵强则灭载体缺 on_cast_stack（desc：目标每次施放技能叠加一层反噬）")
	}
	if st, _ := effString(ocs, "state"); st != "反噬" {
		t.Errorf("on_cast_stack.state 应为「反噬」，实得 %q", st)
	}
	if k, _ := effString(ocs, "kind"); k != "dot" {
		t.Errorf("on_cast_stack.kind 应为 dot（反噬是持续伤害），实得 %q", k)
	}

	srv, sess, tables := bjCombatSession(t, 1620103)
	fs := sess.battle
	uid := int32(fs.primaryUID())
	enemy := zhanmoFighterID
	// 真实施放入口：1620103 给斩妖怪挂「反噬」+「兵强则灭」载体。
	if _, err := (skillHandler{}).Resolve(fs.Ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1620103", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("1620103 Resolve 失败: %v", err)
	}
	if fs.Ctx.FindState(enemy, "兵强则灭") == nil {
		t.Fatalf("1620103 应给目标挂「兵强则灭」载体状态（on_cast_stack 的来源）")
	}
	lt := bjFindLinger(fs.Ctx, enemy, "反噬")
	if lt == nil {
		t.Fatalf("1620103 应给目标登记「反噬」dot")
	}
	// 目标每次施放技能 → 反噬 +1 层、回合刷新 2，封顶 4 层。
	wantLayers := []int32{2, 3, 4, 4}
	for i, want := range wantLayers {
		// 碎镜 1610403：水系法术（desc「每次施放技能」不区分物理/法术）。
		srv.Fight().fireStateCastHooks(sess, tables, enemy, "1610403")
		lt = bjFindLinger(fs.Ctx, enemy, "反噬")
		if lt == nil {
			t.Fatalf("第 %d 次施法后反噬 Linger 丢失", i+1)
		}
		if lt.Layers != want {
			t.Errorf("第 %d 次施法后反噬层数应为 %d（max_layers=4），实得 %d", i+1, want, lt.Layers)
		}
		if lt.Rounds != 2 {
			t.Errorf("第 %d 次施法后反噬回合数应刷新为 2，实得 %d", i+1, lt.Rounds)
		}
	}
}

// ============================================================================
// 8. 木强则折 162040：木强则折（bout_last=6）+ 迟缓（desc 明文 2 回合）
// ============================================================================

// TestBJ162_MuQiangZeZhe_Turns 守卫 162040 木强则折的双状态回合数：
//   - desc 只给「迟缓…持续2回合」明写回合数 → 迟缓 turns=2（desc 唯一基准）；
//   - 木强则折状态本身 desc 未写回合数 → 按客户端权威表 bout_last=6
//     （交接文档 §0：客户端权威表是回合字段的权威数据源；D9 修法=对齐 bout_last）。
//
// 行为：施放后目标状态表两个状态都在且回合数正确；迟缓发 chihuan 状态行。
func TestBJ162_MuQiangZeZhe_Turns(t *testing.T) {
	defs := bjResolvedDefs(t, "1620403")
	wantTurns := map[string]int32{"木强则折": 6, "迟缓": 2}
	for _, state := range []string{"木强则折", "迟缓"} {
		d := bjDefByType(defs, "debuff", state)
		if d == nil {
			t.Errorf("162040 缺 debuff state=%s 声明（desc 两个状态都要挂）", state)
			continue
		}
		if n, _ := effInt(d.Params, "turns"); n != wantTurns[state] {
			t.Errorf("%s 回合数应为 %d（木强则折=bout_last 6 / 迟缓=desc 明写 2 回合），实得 %d",
				state, wantTurns[state], n)
		}
	}

	// 行为：162040 的「木强则折」命中走 hit_chance 闸（desc 明写命中率公式
	// 「对20/40/60/90/120级目标(抗火…)的命中率」）。命中率按**目标抗性**属性求值
	// （fixture 已给目标设 iQianghuo=8000 → 2000/8000 项只扣 25，命中率饱和），
	// 故直接施放并断言状态/回合，不引入随机重试。
	ctx, _ := bjNewCtx(t, "1620403")
	plans := bjResolve(t, ctx, "1620403", 2, 13)
	g := bjFirstGroup(t, plans)
	for _, state := range []string{"木强则折", "迟缓"} {
		st := ctx.FindState(900001, state)
		if st == nil {
			t.Errorf("施放后目标应有「%s」状态（命中率按目标抗性求值，fixture 已饱和）", state)
			continue
		}
		if st.Turns != wantTurns[state] {
			t.Errorf("「%s」状态回合数应为 %d，实得 %d", state, wantTurns[state], st.Turns)
		}
	}
	// 迟缓 wire = chihuan（客户端 fight_status），必须发 50 行玩家才看得到。
	if !bjAddonHas(g, 900001, "chihuan", false) {
		t.Errorf("迟缓应发 50,chihuan 状态行，实得 %+v", g.Addons)
	}
}

// TestBJ162_MuQiang_StackOnCast 守卫 desc「木强则折状态下每次使用法术都会增加一层
// 迟缓并且刷新迟缓回合数」：
//   - 数据：木强则折 debuff 声明 on_cast_stack{state:迟缓, add:1, turns:2, spell_only:true}
//     （观察者叠层契约；spell_only=只有法术触发，物理技能不叠）；
//   - 行为（真实入口 fireStateCastHooks）：法系技能 → 迟缓 +1 层、回合刷新 2；
//     物理技能（1110103 战击 element=物理）→ 不叠；再次法术 → 2 层。
func TestBJ162_MuQiang_StackOnCast(t *testing.T) {
	defs := bjResolvedDefs(t, "1620403")
	mq := bjDefByType(defs, "debuff", "木强则折")
	if mq == nil {
		t.Fatalf("162040 缺 debuff state=木强则折")
	}
	ocs := mapOf(mq.Params["on_cast_stack"])
	if ocs == nil {
		t.Fatalf("木强则折缺 on_cast_stack（desc：木强则折状态下每次使用法术增加一层迟缓）")
	}
	if st, _ := effString(ocs, "state"); st != "迟缓" {
		t.Errorf("on_cast_stack.state 应为「迟缓」，实得 %q", st)
	}
	if !effBool(ocs, "spell_only") {
		t.Errorf("on_cast_stack.spell_only 应为 true（desc「每次使用法术」）")
	}

	srv, sess, tables := bjCombatSession(t, 1620403)
	fs := sess.battle
	enemy := zhanmoFighterID
	// 模拟目标已被挂上木强则折（带数据里的 on_cast_stack 参数；真实施放路径受
	// 命中率公式闸影响，见 TestBJ162_MuQiangZeZhe_Turns 的说明）。
	fs.Ctx.AddState(enemy, &activeState{Key: "木强则折", Turns: 6, Negative: true, Params: mq.Params})

	// 法系技能（碎镜 1610403，element=水）→ 迟缓 +1 层、回合刷新 2。
	srv.Fight().fireStateCastHooks(sess, tables, enemy, "1610403")
	slow := fs.Ctx.FindState(enemy, "迟缓")
	if slow == nil {
		t.Fatalf("木强则折目标施放法术后应获得「迟缓」")
	}
	if slow.Layers != 1 || slow.Turns != 2 {
		t.Errorf("首次法术应使迟缓 1 层/2 回合，实得 %d 层/%d 回合", slow.Layers, slow.Turns)
	}
	// 物理技能（1110103 战击，element=物理）→ spell_only 不叠。
	srv.Fight().fireStateCastHooks(sess, tables, enemy, "1110103")
	slow = fs.Ctx.FindState(enemy, "迟缓")
	if slow == nil || slow.Layers != 1 {
		t.Errorf("物理技能不应叠迟缓（desc「每次使用法术」），实得 %+v", slow)
	}
	// 再放一次法术 → 2 层。
	srv.Fight().fireStateCastHooks(sess, tables, enemy, "1610403")
	slow = fs.Ctx.FindState(enemy, "迟缓")
	if slow == nil || slow.Layers != 2 {
		t.Errorf("第二次法术应使迟缓 2 层，实得 %+v", slow)
	}
}

// ============================================================================
// 9. 玄之又玄 162050：interrupt 打断 + 冷却 +2（净 +2，不重复叠加）
// ============================================================================

// TestBJ162_XuanZhiYouXuan_InterruptCD 守卫 162050 玄之又玄：
// desc「打断敌方目标施法，并使他的所有主动法术冷却回合数+2」。
//   - 打断：目标身上的蓄力状态被移除（50,self,xuli 姿势由目标侧清）；
//   - CD 净增 +2 且只加一次：数据里 interrupt.add=2 已承担「全部主动法术 CD+2」，
//     不得再叠一个 add=2 的 cd_up（两个原语都会 AddCDAll → +4，desc 是 +2）；
//   - 施法者自身 CD 按 bout_cd=5 登记。
func TestBJ162_XuanZhiYouXuan_InterruptCD(t *testing.T) {
	defs := bjResolvedDefs(t, "1620501")
	interrupt := bjDefByType(defs, "interrupt", "")
	if interrupt == nil {
		t.Fatalf("162050 缺 interrupt 效果声明（desc 打断施法 + 冷却+2）")
	}
	addSum := int32(0)
	if n, _ := effInt(interrupt.Params, "add"); n > 0 {
		addSum += n
	}
	// cd_up 若存在也只允许贡献剩余额度（interrupt.add + cd_up.add 必须恰为 2）。
	if cdUp := bjDefByType(defs, "cd_up", ""); cdUp != nil {
		if n, _ := effInt(cdUp.Params, "add"); n > 0 {
			addSum += n
		}
	}
	if addSum != 2 {
		t.Errorf("desc「所有主动法术冷却回合数+2」：CD 增量原语总和应为 2（不得 interrupt+cd_up 各加 2 叠成 +4），实得 %d", addSum)
	}

	ctx, _ := bjNewCtx(t, "1620501")
	// 目标已有 CD 登记：两个主动法术分别剩 3、1 回合。
	ctx.SetCD(900001, "1620401", 3)
	ctx.SetCD(900001, "1620601", 1)
	// 目标正在蓄力（被打断的对象）。
	ctx.AddState(900001, &activeState{Key: "蓄力", Turns: 1})

	plans := bjResolve(t, ctx, "1620501", 2, 13)
	_ = bjFirstGroup(t, plans)

	if ctx.HasState(900001, "蓄力") {
		t.Errorf("玄之又玄应打断目标蓄力（移除「蓄力」状态），实际仍在状态表")
	}
	if left, _ := ctx.CDLeft(900001, "1620401"); left != 5 {
		t.Errorf("玄之又玄应使目标全部主动法术 CD+2（3→5），实得 1620401 CD=%d"+
			"（若为 7 说明 interrupt 与 cd_up 各加了一次 2）", left)
	}
	if left, _ := ctx.CDLeft(900001, "1620601"); left != 3 {
		t.Errorf("玄之又玄应使目标全部主动法术 CD+2（1→3），实得 1620601 CD=%d", left)
	}
	// 施法者自身 CD 按客户端 bout_cd=5 登记。
	if left, ok := ctx.CDLeft(100001, "1620501"); !ok || left != 5 {
		t.Errorf("玄之又玄自身 CD 应登记 5（客户端 bout_cd=5），实得 %d ok=%v", left, ok)
	}
}

// ============================================================================
// 10. 道生一 161080：cast_skill 逐级碎镜 + 隐身 + 道生一状态
// ============================================================================

// TestBJ161_DaoShengYi_CastSkillPerLevel 守卫 161080 道生一：
// desc「施放2/3/4/5级碎镜同时进入隐身状态，道生一状态下每回合获得一层冲盈状态，
// 持续2回合」→ 1610801 应释放 1610402（2级碎镜）、1610802→1610403、1610803→1610404、
// 1610804→1610405，即 cast_skill 目标技能必须随道生一等级走 per-level；
// 同时施法者获得「隐身」与「道生一」状态。
func TestBJ161_DaoShengYi_CastSkillPerLevel(t *testing.T) {
	// 道生一等级 → 应施放的碎镜等级 + 期望伤害（iQiangshui=100）。
	cases := []struct {
		sid    string
		sub    string
		damage int32
	}{
		{"1610801", "1610402", 100 + 340},
		{"1610802", "1610403", 100 + 982},
		{"1610803", "1610404", 100 + 2182},
		{"1610804", "1610405", 100 + 3273},
	}
	for _, c := range cases {
		ctx, _ := bjNewCtx(t, c.sid)
		plans := bjResolve(t, ctx, c.sid, 2, 13)
		if plans[0].NoCast {
			t.Errorf("%s Resolve 产出姿势组（道生一不是蓄力技）", c.sid)
			continue
		}
		g := bjFirstGroup(t, plans)
		got := bjTargetValues(g, 900001, "hp")
		if len(got) != 1 || got[0] != -c.damage {
			t.Errorf("%s desc「施放%s级碎镜」（cast_skill 应指向 %s）：伤害应为 -%d"+
				"（iQiangshui+%s），实得 %v（检查 cast_skill 是否写死满级 1610405）",
				c.sid, c.sub[len(c.sub)-1:], c.sub, c.damage, c.sub[len(c.sub)-1:], got)
		}
		// 隐身（客户端 yinshen）+ 道生一（daoshengyi）状态行。
		if !ctx.HasState(100001, "隐身") {
			t.Errorf("%s desc「同时进入隐身状态」，施法后状态表应有「隐身」", c.sid)
		}
		if !bjAddonHas(g, 100001, "yinshen", false) {
			t.Errorf("%s 隐身应发 50,yinshen 状态行，实得 %+v", c.sid, g.Addons)
		}
		if !ctx.HasState(100001, "道生一") {
			t.Errorf("%s desc 有「道生一状态」，施法后状态表应有「道生一」", c.sid)
		}
	}
}

// TestBJ161_DaoShengYi_RoundChongYing 守卫 desc「道生一状态下每回合获得一层冲盈状态，
// 持续2回合」：
//   - 数据：道生一 **buff** 声明 per_round_stack{state:冲盈, add:1, max:4, turns:3}；
//     2026-12-03 真机修正：原 control 类型默认 cannot_act，会让施法者自己下一回合
//     无法行动（隐身期间点技能被拒），已改 buff；
//   - 行为（真实入口 settleRoundStateStacks，回合末调用）：道生一持续期间每回合
//     冲盈 +1 层、回合刷新 3、封顶 4 层。
func TestBJ161_DaoShengYi_RoundChongYing(t *testing.T) {
	defs := bjResolvedDefs(t, "1610803")
	d := bjDefByType(defs, "buff", "道生一")
	if d == nil {
		t.Fatalf("161080 缺 buff state=道生一（不能是 control：默认 cannot_act）")
	}
	prs := mapOf(d.Params["per_round_stack"])
	if prs == nil {
		t.Fatalf("道生一缺 per_round_stack（desc：每回合获得一层冲盈，持续2回合）")
	}
	if st, _ := effString(prs, "state"); st != "冲盈" {
		t.Errorf("per_round_stack.state 应为「冲盈」，实得 %q", st)
	}

	srv, sess, tables := bjCombatSession(t, 1610803)
	fs := sess.battle
	uid := int32(fs.primaryUID())
	// 真实施放入口：1610803 释放 4 级碎镜 + 挂「道生一」状态（带 per_round_stack）。
	if _, err := (skillHandler{}).Resolve(fs.Ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1610803", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("1610803 Resolve 失败: %v", err)
	}
	if fs.Ctx.FindState(uid, "道生一") == nil {
		t.Fatalf("道生一施放后施法者应有「道生一」状态")
	}
	// 每回合末自叠：冲盈 1→2→3→4（封顶），回合刷新 3。
	wantLayers := []int32{1, 2, 3, 4, 4}
	for i, want := range wantLayers {
		srv.Fight().settleRoundStateStacks(sess, tables)
		cy := fs.Ctx.FindState(uid, "冲盈")
		if cy == nil {
			t.Fatalf("第 %d 个回合末后应有「冲盈」状态（道生一每回合获得一层）", i+1)
		}
		if cy.Layers != want {
			t.Errorf("第 %d 个回合末后冲盈层数应为 %d（per_round_stack max=4），实得 %d",
				i+1, want, cy.Layers)
		}
		if cy.Turns != 3 {
			t.Errorf("第 %d 个回合末后冲盈回合数应刷新为 3，实得 %d", i+1, cy.Turns)
		}
	}
}

// TestBJ161_DaoShengYi_RoundChongYingAcrossExpiry 守卫真实回合尾时序：
// tickLingers 会在道生一最后一回合先把它到期移除；若收集叠层在 tickLingers
// 之后进行，道生一「持续2回合」只会叠到 1 层、冲盈永远不累计（2026-12-16
// 真机 1610803 复现）。真实顺序必须是 collect→tick→apply，且新叠的冲盈
// 当回合不再被 tick 扣回合。
func TestBJ161_DaoShengYi_RoundChongYingAcrossExpiry(t *testing.T) {
	srv, sess, tables := bjCombatSession(t, 1610803)
	fs := sess.battle
	uid := int32(fs.primaryUID())
	if _, err := (skillHandler{}).Resolve(fs.Ctx, FightCmd{
		OpID: uid, Action: "skill", SkillID: "1610803", Force: 2, Order: 13,
	}); err != nil {
		t.Fatalf("1610803 Resolve 失败: %v", err)
	}
	wantLayers := []int32{1, 2, 2, 2}
	for i, want := range wantLayers {
		pending := collectRoundStateStacks(fs)
		srv.Fight().tickLingers(sess, tables)
		srv.Fight().applyRoundStateStacks(sess, tables, pending)
		cy := fs.Ctx.FindState(uid, "冲盈")
		if cy == nil {
			t.Fatalf("第 %d 回合末后应有冲盈状态（道生一每回合获得一层）", i+1)
		}
		if cy.Layers != want {
			t.Errorf("第 %d 回合末后冲盈层数应为 %d（持续2回合应累计2层），实得 %d",
				i+1, want, cy.Layers)
		}
		if cy.Turns != 3 {
			t.Errorf("第 %d 回合末后冲盈回合数应刷新为 3，实得 %d", i+1, cy.Turns)
		}
	}
}

// ============================================================================
// 11. 冲盈 161030：使用碎镜/无为叠层，3 回合 4 层上限
// ============================================================================

// TestBJ161_ChongYing_ThreeTurnsFourLayers 守卫 161030 冲盈（desc「被动技能，当你使用
// 碎镜,无为技能时，叠加一层此状态并刷新持续回合数…可叠加4次，持续3回合」）：
//   - 数据：冲盈声明必须带 turns=3（不是 2）与 max_layers=4、stack_on_recast；
//   - 行为（真实触发框架 cast 事件）：施放碎镜后施法者获得 1 层冲盈、剩 3 回合；
//     再施放无为 → 2 层、回合刷新为 3。
//
// 说明：161030 是 passive（by_id 无 effect_defs），机制必须由组级 trigger 声明
// （on=cast, when_cast=[碎镜,无为], effects=[buff 冲盈 target=self turns=3
// max_layers=4 stack_on_recast=true]）并被 registerPlayerTriggers 收集。
func TestBJ161_ChongYing_ThreeTurnsFourLayers(t *testing.T) {
	d := bjData(t)
	// 数据层：在 161030/161040/161090/161080 组内声明冲盈 buff（turns=3/max_layers=4）。
	// 只认 type=buff 的状态声明（道生一 per_round_stack 里的 state=冲盈 配置是另一语义，不在此判）。
	found := false
	for _, group := range []string{"161030", "161040", "161090", "161080"} {
		g := d.ByGroup[group]
		if g == nil {
			continue
		}
		for _, def := range g.EffectDefs {
			bjWalkState(def.Params, "冲盈", func(m map[string]any) {
				if typ, _ := m["type"].(string); typ != "buff" {
					return
				}
				found = true
				if n, ok := effInt(m, "turns"); !ok || n != 3 {
					t.Errorf("%s 组内冲盈 buff 声明 turns 应为 3（desc「持续3回合」），实得 %v", group, m["turns"])
				}
				if n, ok := effInt(m, "max_layers"); !ok || n != 4 {
					t.Errorf("%s 组内冲盈 buff 声明 max_layers 应为 4（desc「可叠加4次」），实得 %v", group, m["max_layers"])
				}
				if !effBool(m, "stack_on_recast") {
					t.Errorf("%s 组内冲盈 buff 应声明 stack_on_recast=true（desc：叠加一层并刷新回合数）", group)
				}
			})
		}
	}
	if !found {
		t.Errorf("161030/161040/161090/161080 组内均未声明「冲盈」状态（desc：使用碎镜/无为时叠加一层）")
	}

	// 行为层：按真实触发登记 + cast 事件派发。
	sid := "1610301"
	ctx, src := bjNewCtx(t, sid)
	attrs, _ := ctx.AttrsOf(100001)
	registerPassivesAtStart(ctx, 100001, src.skills[100001], attrs)
	registerPlayerTriggers(ctx, 100001, src.skills[100001])
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1610403", Scope: map[string]uint64{"iQiangshui": 100},
	}}
	// 碎镜（1610403 的技能名=碎镜）→ 冲盈 +1 层，持续 3 回合。
	e.fireTriggers(TriggerCast, 100001, TriggerMeta{Skill: "1610403"})
	st := ctx.FindState(100001, "冲盈")
	if st == nil {
		t.Fatalf("施放碎镜后施法者应获得「冲盈」（desc：使用碎镜/无为时叠加一层）；" +
			"检查 161030 组级 trigger 是否被 collectPlayerTriggers 收集")
	}
	if st.Layers != 1 {
		t.Errorf("首次施放碎镜后冲盈应为 1 层，实得 %d", st.Layers)
	}
	if st.Turns != 3 {
		t.Errorf("冲盈持续回合数应为 3（desc「持续3回合」），实得 %d", st.Turns)
	}
	// 再放无为（1610903 技能名=无为）→ 2 层，回合刷新 3。
	e.env.SkillID = "1610903"
	e.fireTriggers(TriggerCast, 100001, TriggerMeta{Skill: "1610903"})
	st = ctx.FindState(100001, "冲盈")
	if st == nil || st.Layers != 2 {
		t.Errorf("施放碎镜+无为后冲盈应叠到 2 层，实得 %+v", st)
	} else if st.Turns != 3 {
		t.Errorf("叠加后冲盈回合数应刷新为 3，实得 %d", st.Turns)
	}

	// 行为 b：语义修正（2026-12-03 真机反馈）：**碎镜/无为自身只叠层、不消费**
	// ——施放碎镜后冲盈层数保持、伤害不吃自身增伤、不发 51；其他技能（玄牝之门/
	// 水击三千等）才吃「+15%*叠加次数」并消费清层。
	ctx2, src2 := bjNewCtx(t, "1610403", sid)
	attrs2, _ := ctx2.AttrsOf(100001)
	registerPassivesAtStart(ctx2, 100001, src2.skills[100001], attrs2)
	registerPlayerTriggers(ctx2, 100001, src2.skills[100001])
	e2 := &engine{ctx: ctx2, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 100001, SkillID: "1610403", Scope: map[string]uint64{"iQiangshui": 100},
	}}
	e2.fireTriggers(TriggerCast, 100001, TriggerMeta{Skill: "1610403"})
	e2.fireTriggers(TriggerCast, 100001, TriggerMeta{Skill: "1610903"})
	if st = ctx2.FindState(100001, "冲盈"); st == nil || st.Layers != 2 {
		t.Fatalf("前置叠层失败：期望冲盈 2 层，实得 %+v", st)
	}
	plans := bjResolve(t, ctx2, "1610403", 2, 13)
	g2 := bjFirstGroup(t, plans)
	if got := bjTargetValues(g2, 900001, "hp"); len(got) != 1 || got[0] != -1082 {
		t.Errorf("碎镜自身不消费冲盈：伤害应为 (iQiangshui+982)=1082，实得 %v", got)
	}
	if st = ctx2.FindState(100001, "冲盈"); st == nil || st.Layers != 2 {
		t.Errorf("碎镜施放后冲盈应保持 2 层（自身只叠层不消费），实得 %+v", st)
	}
	if bjAddonHas(g2, 100001, "chongying", true) {
		t.Errorf("碎镜施放不应发 51,chongying 清层，实得 %+v", g2.Addons)
	}
}

// ============================================================================
// 12. 无极 162110：速度 per-level（100/180/260/300）+ 5 回合
// ============================================================================

// TestBJ162_WuJi_SpeedPerLevel 守卫 162110 无极：
// 客户端权威表 desc「提高己方范围目标的速度100/180/260/300」（逐级），
// bout_last=5 → 状态持续 5 回合、scope=fanwei2（3×3 含对角，8 邻格）。
// 当前数据 buff value=300 固定（组级满级值污染低级）+ turns=3，属 per-level 偏差。
func TestBJ162_WuJi_SpeedPerLevel(t *testing.T) {
	d := bjData(t)
	spec := scopeTargetSpec(d.ByID["1621102"])
	if spec == nil || spec.Side != "ally" || spec.Selector != "area" {
		t.Fatalf("162110 无极 desc「己方范围目标」，target 应为 ally/area，实得 %+v", spec)
	}

	cases := []struct {
		sid   string
		speed int32
	}{
		{"1621101", 100},
		{"1621102", 180},
		{"1621103", 260},
		{"1621104", 300},
	}
	for _, c := range cases {
		ctx, _ := bjNewCtx(t, c.sid)
		// 点选己方队友 100002（force=1, order=9）；范围 3×3 覆盖施法者 100001(order8)。
		plans := bjResolve(t, ctx, c.sid, 1, 9)
		g := bjFirstGroup(t, plans)
		for _, fid := range []int32{100002, 100001} {
			st := ctx.FindState(fid, "无极")
			if st == nil {
				t.Errorf("%s 施放后己方单位 %d 应有「无极」状态", c.sid, fid)
				continue
			}
			if got := st.Attrs["iSpeed"]; got != c.speed {
				t.Errorf("%s 无极速度应为 %d（客户端 desc 逐级 100/180/260/300），"+
					"单位 %d 实得 %d", c.sid, c.speed, fid, got)
			}
			if st.Turns != 5 {
				t.Errorf("%s 无极持续回合数应为 5（客户端 bout_last=5），单位 %d 实得 %d",
					c.sid, fid, st.Turns)
			}
		}
		// 50,wuji 状态行（客户端 fight_status wuji）。
		if !bjAddonHas(g, 100002, "wuji", false) {
			t.Errorf("%s 应发 50,wuji 状态行，实得 %+v", c.sid, g.Addons)
		}
	}
}

// ============================================================================
// 13. 太上回阳 163080：复活全体己方死亡玩家 + 回血 + 施法者全技能 CD+1
// ============================================================================

// TestBJ163_TaiShangHuiYang_ReviveAll 守卫 163080 太上回阳：
// desc「复活所有的己方死亡玩家单位并恢复#f[(#k(iQiangdi)+N)*1]气血，使用之后你所有
// 技能进入一回合冷却，同时本方所有人太上回阳技能进入冷却」→
//   - 数据必须有 revive 效果（当前只有 cd_up，缺复活 = P0 机制缺失）；
//   - 行为：己方死亡单位被复活并回血（iQiangdi+340=540），发 51,die 清死亡；
//   - 施法者全技能 CD+1。
func TestBJ163_TaiShangHuiYang_ReviveAll(t *testing.T) {
	defs := bjResolvedDefs(t, "1630801")
	if bjDefByType(defs, "revive", "") == nil {
		t.Errorf("163080 太上回阳 desc「复活所有的己方死亡玩家单位」，缺 revive 效果声明")
	}
	if bjDefByType(defs, "cd_up", "") == nil {
		t.Errorf("163080 desc「使用之后你所有技能进入一回合冷却」，缺 cd_up 效果声明")
	}

	ctx, src := bjNewCtx(t, "1630801")
	// 追加一个己方阵亡玩家单位 100003（order10）。
	ctx.RegisterAt(100003, UnitHero, 1, 10)
	src.hps[100003] = [2]int32{0, 10000}
	// 施法者已有一个技能在冷却中（2 回合）：太上回阳后应 +1 → 3。
	ctx.SetCD(100001, "1610403", 2)

	plans := bjResolve(t, ctx, "1630801", 1, 8)
	g := bjFirstGroup(t, plans)
	// 复活回血 = (iQiangdi+340)*1 = 540（1630801 一级）。
	vals := bjTargetValues(g, 100003, "hp")
	found := false
	for _, v := range vals {
		if v == 540 {
			found = true
		}
	}
	if !found {
		t.Errorf("太上回阳应复活己方阵亡单位 100003 并回血 540（(iQiangdi+340)*1），实得 hp 行 %v",
			vals)
	}
	if !bjAddonHas(g, 100003, "die", true) {
		t.Errorf("复活应发 51,die 清死亡状态行，实得 %+v", g.Addons)
	}
	if left, _ := ctx.CDLeft(100001, "1610403"); left != 3 {
		t.Errorf("desc「使用之后你所有技能进入一回合冷却」：施法者全技能 CD+1（2→3），"+
			"实得 1610403 CD=%d", left)
	}
}

// ============================================================================
// 14. 太乙神针 163060：范围治疗 + 元清散条件额外治疗
// ============================================================================

// TestBJ163_TaiYiShenZhen_CondExtraHeal 守卫 163060 太乙神针：
// desc「为范围内的所有单位回复#f[(#k(iQiangdi)+N)*0.5]气血，如果目标处于元清散状态下
// 则获得额外#f[(#k(iQiangdi)+N)*0.33]气血」→
//   - 数据：两条 heal（基础 formula 0 + 条件 formula 1，cond_state 含「元清散」）；
//   - 行为：目标带元清散时两段治疗都出（1630602：iQiangdi=200 →
//     (200+982)*0.5=591 + (200+982)*0.33=390，共 2 条正 hp 行）；
//     目标不带元清散时只有基础一段。
func TestBJ163_TaiYiShenZhen_CondExtraHeal(t *testing.T) {
	defs := bjResolvedDefs(t, "1630602")
	var base, cond *skillpkg.EffectDef
	nHeal := 0
	for i := range defs {
		if defs[i].Type != "heal" {
			continue
		}
		nHeal++
		if defs[i].Params["cond_state"] != nil {
			cond = &defs[i]
		} else {
			base = &defs[i]
		}
	}
	if base == nil {
		t.Fatalf("163060 缺基础 heal 效果（desc「回复…*0.5」）")
	}
	if nHeal < 2 || cond == nil {
		t.Errorf("163060 desc「如果目标处于元清散状态下则获得额外…*0.33」："+
			"应有第二条带 cond_state 的 heal，实得 %d 条 heal", nHeal)
	} else {
		// cond_state 必须含「元清散」（客户端状态名，引擎状态表键）。
		ok := false
		switch v := cond.Params["cond_state"].(type) {
		case []any:
			for _, x := range v {
				if s, _ := x.(string); s == "元清散" {
					ok = true
				}
			}
		case string:
			ok = v == "元清散"
		}
		if !ok {
			t.Errorf("条件 heal 的 cond_state 应含「元清散」，实得 %v", cond.Params["cond_state"])
		}
	}

	// 行为 a：目标 100002 带元清散 → 基础 591 + 额外 390 两段。
	ctx, _ := bjNewCtx(t, "1630602")
	ctx.AddState(100002, &activeState{Key: "元清散", Turns: 3})
	// 点选己方队友 100002（force=1 order=9），范围覆盖施法者 100001（满血，不出治疗行）。
	plans := bjResolve(t, ctx, "1630602", 1, 9)
	g := bjFirstGroup(t, plans)
	vals := bjTargetValues(g, 100002, "hp")
	if len(vals) != 2 || vals[0] != 591 || vals[1] != 390 {
		t.Errorf("目标带元清散时应两段治疗 [591 390]（(iQiangdi+982)*0.5 / *0.33），实得 %v", vals)
	}

	// 行为 b：目标不带元清散 → 只有基础 591 一段。
	ctx2, _ := bjNewCtx(t, "1630602")
	plans = bjResolve(t, ctx2, "1630602", 1, 9)
	g = bjFirstGroup(t, plans)
	vals = bjTargetValues(g, 100002, "hp")
	if len(vals) != 1 || vals[0] != 591 {
		t.Errorf("目标不带元清散时应只有基础治疗 [591]，实得 %v", vals)
	}
}

// ============================================================================
// 15. 资源 per-level（cd / need / xuli）——全系主动组与客户端权威表逐条对齐
// ============================================================================

// TestBJ161_ResourcePerLevel 守卫资源三维的 per-level 正确性（客户端权威表
// bout_cd / need / xuli 是唯一基准）：
//   - need：耗蓝公式逐级不同（iGrade×系数），组级常量化会把低级耗蓝算成满级；
//   - cd：施法后冷却回合数按 bout_cd（含 0=无冷却）；
//   - xuli：只有客户端 xuli=1 的 161050 水击三千是蓄力技；161040 碎镜见
//     TestBJ161_ShuiJing_DamagePerLevel 专项（数据 xuli 待修），其余主动组一律非蓄力。
func TestBJ161_ResourcePerLevel(t *testing.T) {
	d := bjData(t)
	cases := []struct {
		sid  string
		need string
		cd   int
	}{
		// 161040 碎镜：need 逐级 ×1.5/×2.3/×3.4/×5.1，bout_cd=0（1 级为占位脏值不测）。
		{"1610402", "mp:#f[#k(iGrade)*5*1.5]", 0},
		{"1610403", "mp:#f[#k(iGrade)*5*2.3]", 0},
		{"1610404", "mp:#f[#k(iGrade)*5*3.4]", 0},
		{"1610405", "mp:#f[#k(iGrade)*5*5.1]", 0},
		// 161050 水击三千：need ×10 系数，bout_cd=5（各级）。
		{"1610501", "mp:#f[#k(iGrade)*10]", 5},
		{"1610502", "mp:#f[#k(iGrade)*10*1.5]", 5},
		{"1610503", "mp:#f[#k(iGrade)*10*2.3]", 5},
		{"1610504", "mp:#f[#k(iGrade)*10*5.1]", 5},
		// 161090 无为：need ×8 系数，bout_cd=2。
		{"1610901", "mp:#f[#k(iGrade)*8]", 2},
		{"1610902", "mp:#f[#k(iGrade)*8*1.5]", 2},
		{"1610903", "mp:#f[#k(iGrade)*8*2.3]", 2},
		{"1610904", "mp:#f[#k(iGrade)*8*3.4]", 2},
		{"1610905", "mp:#f[#k(iGrade)*8*5.1]", 2},
		// 161100 上善：need ×5 系数，bout_cd=6。
		{"1611001", "mp:#f[#k(iGrade)*5]", 6},
		{"1611002", "mp:#f[#k(iGrade)*5*1.5]", 6},
		{"1611003", "mp:#f[#k(iGrade)*5*2.3]", 6},
		{"1611004", "mp:#f[#k(iGrade)*5*5.1]", 6},
		// 162010 兵强则灭：[#8 系数，bout_cd=4。
		{"1620101", "mp:#f[#k(iGrade)*8]", 4},
		{"1620102", "mp:#f[#k(iGrade)*8*1.5]", 4},
		{"1620103", "mp:#f[#k(iGrade)*8*2.3]", 4},
		{"1620104", "mp:#f[#k(iGrade)*8*3.4]", 4},
		{"1620105", "mp:#f[#k(iGrade)*8*5.1]", 4},
		// 162040 木强则折：need ×8 系数，bout_cd=3。
		{"1620401", "mp:#f[#k(iGrade)*8]", 3},
		{"1620402", "mp:#f[#k(iGrade)*8*1.5]", 3},
		{"1620403", "mp:#f[#k(iGrade)*8*2.3]", 3},
		{"1620404", "mp:#f[#k(iGrade)*8*3.4]", 3},
		{"1620405", "mp:#f[#k(iGrade)*8*5.1]", 3},
		// 162050 玄之又玄：need ×5，bout_cd=5。
		{"1620501", "mp:#f[#k(iGrade)*5]", 5},
		// 161080 道生一：need ×5 系数，bout_cd=6。
		{"1610801", "mp:#f[#k(iGrade)*5]", 6},
		{"1610802", "mp:#f[#k(iGrade)*5*1.5]", 6},
		{"1610803", "mp:#f[#k(iGrade)*5*2.3]", 6},
		{"1610804", "mp:#f[#k(iGrade)*5*5.1]", 6},
		// 162110 无极：need ×5 系数，bout_cd=0。
		{"1621101", "mp:#f[#k(iGrade)*5]", 0},
		{"1621102", "mp:#f[#k(iGrade)*5*1.5]", 0},
		{"1621103", "mp:#f[#k(iGrade)*5*2.3]", 0},
		{"1621104", "mp:#f[#k(iGrade)*5*5.1]", 0},
		// 163080 太上回阳：need ×10 系数，bout_cd=8。
		{"1630801", "mp:#f[#k(iGrade)*10]", 8},
		{"1630802", "mp:#f[#k(iGrade)*10*1.5]", 8},
		{"1630803", "mp:#f[#k(iGrade)*10*2.3]", 8},
		{"1630804", "mp:#f[#k(iGrade)*10*5.1]", 8},
		// 163060 太乙神针：need ×8 系数，bout_cd=2。
		{"1630601", "mp:#f[#k(iGrade)*8]", 2},
		{"1630602", "mp:#f[#k(iGrade)*8*1.5]", 2},
		{"1630603", "mp:#f[#k(iGrade)*8*2.3]", 2},
		{"1630604", "mp:#f[#k(iGrade)*8*5.1]", 2},
	}
	for _, c := range cases {
		info := d.ByID[c.sid]
		if info == nil {
			t.Errorf("%s 不在 skills_data.json", c.sid)
			continue
		}
		if info.Need != c.need {
			t.Errorf("%s need 应为 %q（客户端权威表 need），实得 %q", c.sid, c.need, info.Need)
		}
		if info.CD != c.cd {
			t.Errorf("%s cd 应为 %d（客户端 bout_cd），实得 %d", c.sid, c.cd, info.CD)
		}
	}

	// xuli 语义：客户端 xuli=1 的只有 161050 水击三千；其余主动组均非蓄力技。
	for _, sid := range []string{"1610501", "1610502", "1610503", "1610504"} {
		if !skillIsChargeSkill(sid) {
			t.Errorf("%s 客户端 xuli=1，应判为蓄力技", sid)
		}
	}
	for _, sid := range []string{
		"1610603", "1610703", "1610803", "1610903", "1611003",
		"1620103", "1620403", "1620501", "1620603", "1620703", "1620801", "1620901", "1621103",
		"1630103", "1630203", "1630303", "1630403", "1630503", "1630603", "1630703", "1630803",
		"1630903", "1631003", "1631101",
	} {
		if skillIsChargeSkill(sid) {
			t.Errorf("%s 客户端 xuli=0（普通技），不应判为蓄力技", sid)
		}
	}
}
