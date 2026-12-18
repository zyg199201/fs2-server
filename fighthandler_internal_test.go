package fs2server

// fighthandler_internal_test.go —— ActionHandler 注册表与空过 handler 的单测（Task 3.1）。

import (
	"strings"
	"testing"
	"time"
)

// TestActionHandlersCoverWhitelist 注册表键集合必须与 325 白名单十值完全一致，
// 防止后续增删指令时两边漂移。
func TestActionHandlersCoverWhitelist(t *testing.T) {
	if len(actionHandlers) != len(fightCmdWhitelist) {
		t.Fatalf("注册表键数 %d 与白名单键数 %d 不一致", len(actionHandlers), len(fightCmdWhitelist))
	}
	for k := range fightCmdWhitelist {
		if _, ok := actionHandlers[k]; !ok {
			t.Errorf("白名单指令 %q 未注册 handler", k)
		}
	}
	for k := range actionHandlers {
		if !fightCmdWhitelist[k] {
			t.Errorf("注册表指令 %q 不在白名单内", k)
		}
	}
}

// TestHoldResolveEmpty hold/auto 空过：返回零 CastPlan、无 error，
// 消费方（T4.2 回合引擎）据此跳过施法流、回合照常推进。
func TestHoldResolveEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"hold", "auto"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestPassThroughHandlersEmpty item/catch 空过：返回零 CastPlan、无 error。
// summon 已在 §5.5 接入出手，见 TestSummonAttackPlan。
func TestPassThroughHandlersEmpty(t *testing.T) {
	ctx := NewTurnCtx()
	for _, action := range []string{"item", "catch"} {
		h, ok := actionHandlers[action]
		if !ok {
			t.Fatalf("指令 %q 未注册", action)
		}
		plans, err := h.Resolve(ctx, FightCmd{OpID: 325, Action: action})
		if err != nil {
			t.Errorf("%s Resolve 返回 error: %v", action, err)
		}
		if len(plans) != 0 {
			t.Errorf("%s Resolve 应返回零 CastPlan，实际 %d 个", action, len(plans))
		}
	}
}

// TestFabaoRoutesToSkillHandler fabao 防呆（T3.1 评审要求，T3.3 落地）：
// 注册表 fabao 键必须是 skillHandler（复用同一 handler，设计 §4.2——客户端
// 发包前已把 op 换成法宝 fighter_id，服务端按 UnitOf(op) 路由）；且法宝单位
// 走到它时返回"未接入"error（M5 法宝技能目录就位前不静默空过）。
func TestFabaoRoutesToSkillHandler(t *testing.T) {
	h, ok := actionHandlers["fabao"]
	if !ok {
		t.Fatal("指令 fabao 未注册")
	}
	sh, ok := h.(skillHandler)
	if !ok {
		t.Fatalf("注册表 fabao 键应为 skillHandler 类型，实得 %T", h)
	}
	_ = sh // 类型断言即防呆目的；编译期未用变量安抚
	ctx := NewTurnCtx()
	ctx.Register(888001, UnitFabao)
	plans, err := h.Resolve(ctx, FightCmd{OpID: 888001, Action: "fabao", SkillID: "1130303"})
	if err == nil {
		t.Fatalf("fabao（UnitFabao）应返回未接入 error，实得 plan=%+v", plans)
	}
	if len(plans) != 0 {
		t.Fatalf("fabao 未接入时不应有 CastPlan，实得 %d 个", len(plans))
	}
}

// ---------- skillHandler（T3.3，设计 §3.2/§4.3）----------

// TestSkillResolveFormulaFlow 合法单体单公式技（战击 1110103，真实表内数据）：
// 伤害公式 "#k(iAttack)+982"、耗蓝 "mp:#f[#k(iGrade)*5*2.3]"、grade=41、cd=0。
// 期望：伤害 307+982=1289（4 行 hit=true）、血条 (5000-1289)*100/5000=74、
// 耗蓝 round(41*5*2.3)=471（Python oracle 同值）、5 加法 -471 行（不进 3 受击）、
// 蓝条 (1000-471)*100/2000=26、CD 登记 0（无冷却也登记，T4.3 发 42 用）。
func TestSkillResolveFormulaFlow(t *testing.T) {
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("技能应产出 1 个 CastPlan，实得 %d 个", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != "1110103" ||
		plan.Force != 2 || plan.Order != 13 {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	if len(plan.Groups) != 1 {
		t.Fatalf("技能应单动作组，实得 %d 组", len(plan.Groups))
	}
	g := plan.Groups[0]
	if len(g.Rows) != 2 {
		t.Fatalf("应有 2 条行（4 伤害 + 5 扣蓝），实得 %d 条", len(g.Rows))
	}
	dmg := g.Rows[0]
	if dmg.Target != 900001 || dmg.Value != -(testIAttack+982) || dmg.Kind != "hp" || dmg.Crit || !dmg.Hit {
		t.Fatalf("负 4 行不符（hit=true 应进 3 受击）: %+v", dmg)
	}
	cost := g.Rows[1]
	if cost.Target != 100001 || cost.Value != -471 || cost.Kind != "mp" || cost.Crit || cost.Hit {
		t.Fatalf("5 扣蓝行不符（hit=false 不进 3 受击）: %+v", cost)
	}
	if len(g.Percents) != 4 {
		t.Fatalf("应有 4 条 15 行（血量绝对值 + 血条 + 法力绝对值 + 蓝条），实得 %d 条", len(g.Percents))
	}
	hpAbs := g.Percents[0]
	if hpAbs.Target != 900001 || hpAbs.Prop != "iHp" || hpAbs.Value != 5000-(testIAttack+982) {
		t.Fatalf("血量绝对值行不符（5000-1289=3711）: %+v", hpAbs)
	}
	hpPct := g.Percents[1]
	if hpPct.Target != 900001 || hpPct.Prop != "iHpPercent" || hpPct.Value != testHpPct(testIAttack+982) {
		t.Fatalf("血条行不符（(5000-1289)*100/5000=74）: %+v", hpPct)
	}
	mpAbs := g.Percents[2]
	if mpAbs.Target != 100001 || mpAbs.Prop != "iMp" || mpAbs.Value != 1000-471 {
		t.Fatalf("法力绝对值行不符（1000-471=529）: %+v", mpAbs)
	}
	mpPct := g.Percents[3]
	if mpPct.Target != 100001 || mpPct.Prop != "iMpPercent" || mpPct.Value != 26 {
		t.Fatalf("蓝条行不符（(1000-471)*100/2000=26）: %+v", mpPct)
	}
	// CD 登记：1110103 cd=0，也登记（T4.3 diff 发 42,uid,skill,0 用）
	if left, ok := ctx.CDLeft(100001, "1110103"); !ok || left != 0 {
		t.Fatalf("施法后应登记 CD 0，实得 (%d,%v)", left, ok)
	}
}

// TestSkillResolveGradeFromID iGrade 注入口径（calcDamage 同款）：info.Grade=41
// 优先于 id 末两位（末两位 03=3 会算出 34，与本测试的 471 不同，可区分两者）。
func TestSkillResolveGradeFromID(t *testing.T) {
	if got := gradeFromID("1110103"); got != 3 {
		t.Fatalf("gradeFromID(\"1110103\") 应为 3，实得 %d", got)
	}
	if got := gradeFromID("11xx0x"); got != 0 {
		t.Fatalf("非数字末两位应为 0，实得 %d", got)
	}
}

// TestSkillResolveInvalidFallsBackToDefense 表外技能按 defense 处理（设计 §3.2）：
// 零 CastPlan、无 error、FlagDefending 置位（敌方结算据此减半，回合照常推进）。
func TestSkillResolveInvalidFallsBackToDefense(t *testing.T) {
	for _, skillID := range []string{"9999999", "not-a-skill", ""} {
		ctx := newSkillCtx()
		plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: skillID, Force: 2, Order: 13})
		if err != nil {
			t.Fatalf("表外技能 %q 应回退 defense 而非 error: %v", skillID, err)
		}
		if len(plans) != 0 {
			t.Fatalf("表外技能 %q 应零 CastPlan，实得 %d 个", skillID, len(plans))
		}
		if !ctx.HasFlag(100001, FlagDefending) {
			t.Fatalf("表外技能 %q 应回退 defense（置 FlagDefending）", skillID)
		}
	}
}

// TestSkillResolveCDReject CD 中拒绝：登记剩余 2 回合后再施放应 error
// （错误信息带剩余回合数），且不产出 CastPlan、不重置 CD（防续杯）。
func TestSkillResolveCDReject(t *testing.T) {
	ctx := newSkillCtx()
	ctx.SetCD(100001, "1110103", 2)
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13})
	if err == nil {
		t.Fatalf("CD 中应拒绝施放，实得 plan=%+v", plans)
	}
	if !strings.Contains(err.Error(), "冷却") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("错误信息应带剩余回合数，实际 %q", err.Error())
	}
	if len(plans) != 0 {
		t.Fatalf("CD 拒绝时不应有 CastPlan，实得 %d 个", len(plans))
	}
	if left, _ := ctx.CDLeft(100001, "1110103"); left != 2 {
		t.Fatalf("被拒的施法不应重置 CD，实得 %d", left)
	}
}

// TestSkillResolveUnsupportedGates 效果闸（M5 后语义更新）：群体技（1110203
// aoe=4）与区间技（1110801 formula2）已由效果引擎全量支持——施放成功且产出
// 多目标 CastPlan；被动技（1110601）无施放语义，按 defense 兜底（零 CastPlan
// + FlagDefending，敌方结算据此减半）。原"三类一律 error"闸已在 M5 拆除，
// 本测试改为锁定新行为防回归。
func TestSkillResolveUnsupportedGates(t *testing.T) {
	// 群体技 1110203：多目标伤害行（敌方 900001/900002 各一条）
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110203", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("群体技 1110203 应施放成功: %v", err)
	}
	hpTargets := map[int32]bool{}
	for _, p := range plans {
		for _, g := range p.Groups {
			for _, r := range g.Rows {
				if r.Kind == "hp" {
					hpTargets[r.Target] = true
				}
			}
		}
	}
	if !hpTargets[900001] || !hpTargets[900002] {
		t.Fatalf("群体技 1110203 应对 900001/900002 各有一条 hp 行，实得 %v", hpTargets)
	}

	// 区间技 1110801：同样产出 CastPlan
	ctx = newSkillCtx()
	plans, err = skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110801", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("区间技 1110801 应施放成功: %v", err)
	}
	if len(plans) == 0 {
		t.Fatal("区间技 1110801 应产出 CastPlan")
	}

	// 被动技 1110601：无施放语义 → defense 兜底（零 CastPlan + FlagDefending）
	ctx = newSkillCtx()
	plans, err = skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110601", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("被动技 1110601 应 defense 兜底而非 error: %v", err)
	}
	if len(plans) != 0 {
		t.Fatalf("被动技 1110601 兜底不应有 CastPlan，实得 %d 个", len(plans))
	}
	if !ctx.HasFlag(100001, FlagDefending) {
		t.Fatal("被动技 1110601 兜底应置 FlagDefending")
	}
}

// TestSkillResolveRoutingAndErrors 路由与异常（一律 error，不静默兜底）：
// summon/enemy 单位类型未接入（M5）、施法者未登记、缺技能表、缺属性表、
// 缺法力信息、蓝量不足、目标寻址失败、目标已死亡。
func TestSkillResolveRoutingAndErrors(t *testing.T) {
	okCmd := FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13}
	cases := []struct {
		name string
		ctx  func() *TurnCtx
		cmd  FightCmd
	}{
		{"灵兽未接入", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(6455, UnitSummon, 1, 7)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			return ctx
		}, FightCmd{OpID: 6455, Action: "skill", SkillID: "645501", Force: 2, Order: 13}},
		{"敌方单位未接入", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			return ctx
		}, FightCmd{OpID: 900001, Action: "skill", SkillID: "900001", Force: 2, Order: 13}},
		{"施法者未登记", func() *TurnCtx { return newSkillCtx() },
			FightCmd{OpID: 777777, Action: "skill", SkillID: "1110103", Force: 2, Order: 13}},
		{"缺技能表", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{})
			return ctx
		}, okCmd},
		{"缺属性表", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{
				hps:    map[int32][2]int32{900001: {5000, 5000}},
				skills: map[int32][]uint32{100001: {1110103}},
			})
			return ctx
		}, okCmd},
		{"缺法力信息", func() *TurnCtx {
			ctx := newSkillCtx()
			ctx.src.(*stubUnitSource).mps = map[int32][2]int32{}
			return ctx
		}, okCmd},
		{"蓝量不足", func() *TurnCtx {
			ctx := newSkillCtx()
			ctx.src.(*stubUnitSource).mps = map[int32][2]int32{100001: {100, 2000}}
			return ctx
		}, okCmd},
		{"目标寻址失败", func() *TurnCtx { return newSkillCtx() },
			FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 99}},
		{"目标已死亡", func() *TurnCtx {
			ctx := newSkillCtx()
			// 原目标与备用目标都死亡：无可改向目标，仍应报错。
			ctx.src.(*stubUnitSource).hps[900001] = [2]int32{0, 5000}
			ctx.src.(*stubUnitSource).hps[900002] = [2]int32{0, 500}
			return ctx
		}, okCmd},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans, err := skillHandler{}.Resolve(tc.ctx(), tc.cmd)
			if err == nil {
				t.Fatalf("%s 应返回 error，实得 plan=%+v", tc.name, plans)
			}
			if len(plans) != 0 {
				t.Fatalf("%s 出错时不应有 CastPlan，实得 %d 个", tc.name, len(plans))
			}
		})
	}
}

// TestSkillOracleLoop 解码回环（设计 §4.7-B）：skillHandler 产出的 CastPlan →
// ComposeCast（真实 client_skill 白名单校验 1110103）→ 321 串行化 → 解码 →
// compareWithPlan 逐项比对应全绿（含 4 伤害行与 5 扣蓝行）。
func TestSkillOracleLoop(t *testing.T) {
	ctx := newSkillCtx()
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	msg := planToMsg(t, &plans[0])
	if err := compareWithPlan(&plans[0], msg); err != nil {
		t.Fatalf("技能回环比对应通过: %v", err)
	}
	casts := CastsIn(DecodeMsgs(msg))
	if len(casts) != 1 || casts[0].Skill != "1110103" {
		t.Fatalf("解码 13 放法不符: %+v", casts)
	}
	// 施法者自身扣蓝**不显示飘字**（用户口径 2026-12-03）：组内无 5 行，
	// 15 iMpPercent 仍更新头上 MP 条；CastPlan 里的扣蓝意图保留（-471）。
	damages := DamagesIn(DecodeMsgs(msg))
	for i := range damages {
		if damages[i].Cmd == 5 {
			t.Fatalf("施法者自身扣蓝不应发 5 行（客户端会弹 -XXX 数字），实得 %+v", damages[i])
		}
	}
	var charged bool
	for _, r := range plans[0].Groups[0].Rows {
		if r.Kind == "mp" && r.Target == 100001 && r.Value == -471 {
			charged = true
		}
	}
	if !charged {
		t.Fatalf("施法扣蓝意图仍应保留在 CastPlan（-471），实得 %+v", plans[0].Groups[0].Rows)
	}
}

// TestSkillResolveCostZero cost==0 分支（T3.3 打磨项）：热血沸腾 1131201（真实表内
// need="0"，CostExpr 为空串）——零耗蓝：不产 5 扣蓝行与 iMpPercent 行，蓝量不动；
// cd=0 照常登记（T4.3 发 42 用）。
// 注：原样本是 1510201 火种；2026-12-14 起 151020 按客户端 skill_type 改为被动（不可
// 施放），零耗蓝样本改用同为 need="0" 的 1131201。
func TestSkillResolveCostZero(t *testing.T) {
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1131201}

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1131201", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatalf("零耗蓝技能应产出动作组，实得 %+v", plans)
	}
	g := plans[0].Groups[0]
	for _, r := range g.Rows {
		if r.Kind == "mp" {
			t.Fatalf("零耗蓝不应有扣蓝行: %+v", r)
		}
	}
	for _, p := range g.Percents {
		if p.Prop == "iMpPercent" {
			t.Fatalf("零耗蓝不应下发 iMpPercent: %+v", p)
		}
	}
	if left, ok := ctx.CDLeft(100001, "1131201"); !ok || left != 0 {
		t.Fatalf("施法后应登记 CD 0，实得 (%d,%v)", left, ok)
	}
}

// TestSkillResolveDamageClamp dmg 钳制用例（T3.3 打磨项）：1110301 伤害公式
// "#k(iAttack)+111"，iAttack 抬到 500 万使求值远超 skillMaxDamage——伤害应封顶
// 100 万（钳制后必 < MaxInt32，int32 收窄安全），血条钳 0。
func TestSkillResolveDamageClamp(t *testing.T) {
	ctx := newSkillCtx()
	src := ctx.src.(*stubUnitSource)
	src.skills[100001] = []uint32{1110301} // 祭剑：伤害公式 "#k(iAttack)+111"
	src.attrs[100001]["iAttack"] = 5000000

	plans, err := skillHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "skill", SkillID: "1110301", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	g := plans[0].Groups[0]
	if g.Rows[0].Value != -int32(skillMaxDamage) {
		t.Fatalf("伤害应封顶 skillMaxDamage=%d，实得 %d", skillMaxDamage, -g.Rows[0].Value)
	}
	if g.Percents[0].Value != 0 {
		t.Fatalf("溢出血量血条应钳 0，实得 %d", g.Percents[0].Value)
	}
}

// ---------- attackHandler（T3.2，设计 §3.2）----------

// stubUnitSource 单测桩：map 存属性与血量，模拟 BattleState 的实时状态源
// （T3.3 扩展：法力/整套属性/技能表，skillHandler 用）。
type stubUnitSource struct {
	attrs  map[int32]map[string]uint64 // 单键查（Attr）与整套取（Attrs）共用
	hps    map[int32][2]int32          // fighter_id -> {hp, maxHP}
	mps    map[int32][2]int32          // fighter_id -> {mp, maxMP}
	skills map[int32][]uint32          // fighter_id -> 技能表
}

func (s *stubUnitSource) Attr(id int32, key string) (uint64, bool) {
	m := s.attrs[id]
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	return v, ok
}

func (s *stubUnitSource) Attrs(id int32) (map[string]uint64, bool) {
	m := s.attrs[id]
	if m == nil {
		return nil, false
	}
	return m, true
}

func (s *stubUnitSource) HPInfo(id int32) (int32, int32, bool) {
	p, ok := s.hps[id]
	if !ok {
		return 0, 0, false
	}
	return p[0], p[1], true
}

func (s *stubUnitSource) MPInfo(id int32) (int32, int32, bool) {
	p, ok := s.mps[id]
	if !ok {
		return 0, 0, false
	}
	return p[0], p[1], true
}

func (s *stubUnitSource) SkillList(id int32) ([]uint32, bool) {
	sk, ok := s.skills[id]
	return sk, ok
}

// testIAttack 测试玩家攻击力常量（T4.2 评审项：常量收拢）：newAttackCtx /
// newSkillCtx fixture 与各测试的期望伤害/血条统一从它推导，防改一处漏一处。
const testIAttack = 307

// testHpPct 血条百分比推导：与 handler 同一口径 —— 伤害后剩余血量，
// 走 battlePct 单一真值源（四舍五入 + 钳 0..100）。fightEnemyHP=5000：
// dmg=307 → 94、dmg=1289 → 74。
func testHpPct(dmg int32) int32 {
	remain := fightEnemyHP - dmg
	if remain < 0 {
		remain = 0
	}
	return battlePct(remain, fightEnemyHP)
}

// newAttackCtx 构造寻址与状态源就绪的上下文：玩家 100001（我方 order 8，
// 攻击力 playerAtk）、敌 900001（敌方 order 13，血 5000/5000）、
// 敌 900002（敌方 order 8，血 100/500）。站位口径与 StartFight 的 62 下发一致。
func newAttackCtx(playerAtk uint64) *TurnCtx {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.RegisterAt(900002, UnitEnemy, 2, 8)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iAttack": playerAtk}},
		hps: map[int32][2]int32{
			100001: {12800, 12800},
			900001: {5000, 5000},
			900002: {100, 500},
		},
	})
	return ctx
}

// newSkillCtx 在寻址与状态源就绪的基础上补齐 skillHandler 所需数据：
// 玩家 100001 技能表 [1110103 1110203 1110601 1110801]（真实 id：单公式/群体/
// 被动/区间各一，见 test/skills_data_test.go）、法力 1000/2000、
// 属性 iAttack=307/iHpMax=12800/iMpMax=2000。
func newSkillCtx() *TurnCtx {
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	src.skills = map[int32][]uint32{100001: {1110103, 1110203, 1110601, 1110801}}
	src.mps = map[int32][2]int32{100001: {1000, 2000}}
	src.attrs[100001]["iHpMax"] = 12800
	src.attrs[100001]["iMpMax"] = 2000
	return ctx
}

// TestAttackResolvePlan 普攻解析：13 用 1110101、单动作组、负 4 行 + 15 iHpPercent 行
// 成对（§4.7① damage 模板），血条按伤害后百分比（iAttack=307 打 5000 血 → 93）。
func TestAttackResolvePlan(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("普攻应产出 1 个 CastPlan，实得 %d", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != "1110101" ||
		plan.Force != 2 || plan.Order != 13 {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	if len(plan.Groups) != 1 {
		t.Fatalf("普攻应单动作组，实得 %d 组", len(plan.Groups))
	}
	g := plan.Groups[0]
	if len(g.Rows) != 1 {
		t.Fatalf("应恰 1 条 4 行，实得 %d 条", len(g.Rows))
	}
	row := g.Rows[0]
	if row.Target != 900001 || row.Value != -testIAttack || row.Kind != "hp" || row.Crit || !row.Hit {
		t.Fatalf("负 4 行不符（hit=true 应进 3 受击）: %+v", row)
	}
	if len(g.Percents) != 2 {
		t.Fatalf("应恰 2 条 15 行（iHp+iHpPercent，§4.7① damage 模板），实得 %d 条", len(g.Percents))
	}
	hpAbs := g.Percents[0]
	if hpAbs.Target != 900001 || hpAbs.Prop != "iHp" || hpAbs.Value != 5000-testIAttack {
		t.Fatalf("aHp 绝对血量行不符（5000-307=4693）: %+v", hpAbs)
	}
	pct := g.Percents[1]
	if pct.Target != 900001 || pct.Prop != "iHpPercent" || pct.Value != testHpPct(testIAttack) {
		t.Fatalf("血条行不符（(5000-307)*100/5000=93）: %+v", pct)
	}
}

// TestAttackPercentFloor 伤害溢出血量：血条钳 0 下限（负数先钳再乘 100，防溢出）。
func TestAttackPercentFloor(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 8})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	g := plans[0].Groups[0]
	if g.Percents[0].Value != 0 || g.Rows[0].Value != -testIAttack {
		t.Fatalf("100 血打 307 伤害应剩 0 血条: %+v", g)
	}
}

// TestAttackResolveErrors 异常目标/缺数据一律 error，不静默改打别的目标：
// 寻址失败（无效 order / 打我方无效位）、状态源未注入、缺 iAttack、
// 缺血量信息、目标已死亡。
func TestAttackResolveErrors(t *testing.T) {
	cases := []struct {
		name string
		ctx  func() *TurnCtx
		cmd  FightCmd
	}{
		{"无效 order", func() *TurnCtx { return newAttackCtx(testIAttack) },
			FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 99}},
		{"我方无效位", func() *TurnCtx { return newAttackCtx(testIAttack) },
			FightCmd{OpID: 100001, Action: "attack", Force: 1, Order: 13}},
		{"状态源未注入", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"缺 iAttack", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{ // 无 attrs 条目
				hps: map[int32][2]int32{900001: {5000, 5000}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"缺血量信息", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{
				attrs: map[int32]map[string]uint64{100001: {"iAttack": testIAttack}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
		{"目标已死亡", func() *TurnCtx {
			ctx := NewTurnCtx()
			ctx.RegisterAt(100001, UnitHero, 1, 8)
			ctx.RegisterAt(900001, UnitEnemy, 2, 13)
			ctx.SetSource(&stubUnitSource{
				attrs: map[int32]map[string]uint64{100001: {"iAttack": testIAttack}},
				hps:   map[int32][2]int32{900001: {0, 5000}},
			})
			return ctx
		}, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans, err := attackHandler{}.Resolve(tc.ctx(), tc.cmd)
			if err == nil {
				t.Fatalf("%s 应返回 error，实得 plan=%+v", tc.name, plans)
			}
			if len(plans) != 0 {
				t.Fatalf("%s 出错时不应有 CastPlan，实得 %d 个", tc.name, len(plans))
			}
		})
	}
}

// TestAttackOracleLoop 解码回环（设计 §4.7-B）：attackHandler 产出的 CastPlan →
// ComposeCast（真实 client_skill 白名单校验 1110101）→ 321 串行化 → 解码 →
// compareWithPlan 逐项比对应全绿。
func TestAttackOracleLoop(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "attack", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	msg := planToMsg(t, &plans[0])
	if err := compareWithPlan(&plans[0], msg); err != nil {
		t.Fatalf("普攻回环比对应通过: %v", err)
	}
	// 13 放法确实用 1110101（compareWithPlan 比对 plan 侧字段，此处再锁客户端视角）
	casts := CastsIn(DecodeMsgs(msg))
	if len(casts) != 1 || casts[0].Skill != "1110101" {
		t.Fatalf("解码 13 放法不符: %+v", casts)
	}
}

// ---------- defenseHandler / escapeHandler（T3.4，设计 §3.2）----------

// TestDefenseResolveFlagAndNoPlan 防御：设计 §3.2"无动作组"——不产出任何 CastPlan，
// 只在 TurnCtx 给施法者置本回合免伤标志，敌方结算（enemyTurn）据此把伤害减半。
func TestDefenseResolveFlagAndNoPlan(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := defenseHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "defense"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 0 {
		t.Fatalf("防御无动作组，应返回零 CastPlan，实得 %d 个", len(plans))
	}
	if !ctx.HasFlag(100001, FlagDefending) {
		t.Fatal("防御后施法者应带 FlagDefending 免伤标志")
	}
}

// TestEscapeResolvePlanAndFlag 逃跑：动作组内 83,uid（客户端有逃跑演出），
// CastPlan.SkillID 用内置键 "escape"（fight_protocol.lua.dec:49 客户端自己的
// escape 操作项就带 skill 键 escape，与 hold→xuli 同构），落点同敌方反击的
// 自施法口径（force=1, order=fightSelfOrder）；同时置 FlagEscapeRequested
// 供收场结算触发 FinishFight（不记斩妖，T4.2 回合引擎消费）。
func TestEscapeResolvePlanAndFlag(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := escapeHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "escape"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("逃跑应产出 1 个 CastPlan，实得 %d 个", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 100001 || plan.SkillID != "escape" ||
		plan.Force != 1 || plan.Order != fightSelfOrder {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	if len(plan.Groups) != 1 {
		t.Fatalf("逃跑应单动作组，实得 %d 组", len(plan.Groups))
	}
	g := plan.Groups[0]
	if len(g.Escapes) != 1 || g.Escapes[0] != 100001 {
		t.Fatalf("动作组应为 [83,施法者]：%+v", g.Escapes)
	}
	if len(g.Rows) != 0 || len(g.Percents) != 0 || len(g.Dies) != 0 || len(g.Quits) != 0 {
		t.Fatalf("逃跑组不应带伤害/血条/死亡/离场行: %+v", g)
	}
	if !ctx.HasFlag(100001, FlagEscapeRequested) {
		t.Fatal("逃跑后施法者应带 FlagEscapeRequested 收场标记")
	}
}

// TestEscapeOracleLoop 解码回环（设计 §4.7-B）：escapeHandler 产出的 CastPlan →
// ComposeCast（内置键 escape 过白名单）→ 321 串行化 → 解码 → compareWithPlan
// 逐项比对全绿，且客户端视角确有 [83,uid]。
func TestEscapeOracleLoop(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	plans, err := escapeHandler{}.Resolve(ctx, FightCmd{OpID: 100001, Action: "escape"})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	msg := planToMsg(t, &plans[0])
	if err := compareWithPlan(&plans[0], msg); err != nil {
		t.Fatalf("逃跑回环比对应通过: %v", err)
	}
	escapes := EscapesIn(DecodeMsgs(msg))
	if len(escapes) != 1 || escapes[0] != 100001 {
		t.Fatalf("解码 83 逃跑应为 [100001]，实得 %v", escapes)
	}
}

// TestFightCtxWiredForAttack StartFight 接线守卫：开战后 TurnCtx 带站位与实时状态源，
// FighterAt 按（force,order）寻址到 62 下发的同一批单位，属性/血量可查。
func TestFightCtxWiredForAttack(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	ctx := sess.battle.Ctx
	enemy, ok := ctx.FighterAt(2, 13)
	if !ok || enemy != zhanmoFighterID {
		t.Fatalf("FighterAt(2,13) 应寻址斩妖怪 %d，实得 (%d,%v)", zhanmoFighterID, enemy, ok)
	}
	self, ok := ctx.FighterAt(1, 8)
	if !ok || self != 100002 {
		t.Fatalf("FighterAt(1,8) 应寻址玩家 100002，实得 (%d,%v)", self, ok)
	}
	atk, ok := ctx.AttrOf(100002, "iAttack")
	if !ok || atk != testIAttack {
		t.Fatalf("玩家 iAttack 应为 testIAttack（实时引用 PlayerState.Attrs），实得 (%d,%v)", atk, ok)
	}
	hp, maxHP, ok := ctx.HPInfoOf(zhanmoFighterID)
	if !ok || hp != fightEnemyHP || maxHP != fightEnemyHP {
		t.Fatalf("怪血量应为 %d/%d，实得 (%d,%d,%v)", fightEnemyHP, fightEnemyHP, hp, maxHP, ok)
	}
	if _, _, ok := ctx.HPInfoOf(12345); ok {
		t.Fatal("未登记单位不应查到血量")
	}
}

// ---------- §5.5 灵兽/法宝出手与技能路由 ----------

// newSummonBattleCtx 用真实 BattleState 作 UnitStateSource（而非 stub），
// 验证实例字段映射端到端生效。灵兽 Att=300、QiangHuo=100，技能表含一只
// 宠物技（405）、一只 hero 技（1110103，验 Kind 闸）。
func newSummonBattleCtx() *BattleState {
	su := NewSummonInstance(77, 11011)
	su.HP, su.MaxHP, su.MP, su.MaxMP = 500, 1000, 500, 1000
	su.Att, su.QiangHuo = 300, 100
	su.Skills = []string{"405", "1110103"}
	fs := newSoloBattleStateForTest(100001)
	hero := soloPlayerForTest(fs)
	hero.St = &PlayerState{
		SummonState: SummonState{Summons: []SummonInstance{su}},
		Attrs:       map[string]uint64{"iAttack": testIAttack},
	}
	fs.Enemies = []*FightEnemy{{ID: 900001, HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500}}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(100001, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(77, UnitSummon, 1, fightSummonOrder)
	fs.Ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	fs.Ctx.SetSource(fs)
	return fs
}

// TestSummonAttackPlan 灵兽出手（无 SkillID）：按实例 Att 走 attackHandler
// 同口径，产出单组负 4 行 + 15 血条；13 用 client_skill 白名单里的 1110101，
// 经 ComposeCast 得到完整 7…8 动作流（设计 §5.5）。
func TestSummonAttackPlan(t *testing.T) {
	fs := newSummonBattleCtx()
	plans, err := summonHandler{}.Resolve(fs.Ctx, FightCmd{OpID: 77, Action: "summon", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("灵兽普攻 Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("灵兽普攻应产出 1 个 CastPlan，实得 %d", len(plans))
	}
	plan := plans[0]
	if plan.CasterID != 77 || plan.SkillID != attackSkillID || plan.Force != 2 || plan.Order != 13 {
		t.Fatalf("CastPlan 顶层字段不符: %+v", plan)
	}
	g := plan.Groups[0]
	if len(g.Rows) != 1 || g.Rows[0].Target != 900001 || g.Rows[0].Value != -300 || !g.Rows[0].Hit {
		t.Fatalf("灵兽伤害应按实例 Att=300 落 4 行（hit=true）: %+v", g.Rows)
	}
	if len(g.Percents) != 2 || g.Percents[0].Prop != "iHp" || g.Percents[0].Value != 4700 ||
		g.Percents[1].Prop != "iHpPercent" || g.Percents[1].Value != testHpPct(300) {
		t.Fatalf("血条应按伤害后绝对值与百分比成对计算: %+v", g.Percents)
	}
	msg := planToMsg(t, &plan)
	if !strings.Contains(msg, "7,"+attackSkillID) || !strings.Contains(msg, "1;13,77,") || !strings.Contains(msg, ";8") {
		t.Fatalf("未得到完整 7…8 动作流: %s", msg)
	}

	// 非灵兽单位走 summon 指令一律 error（不静默空过）
	if _, err := (summonHandler{}).Resolve(fs.Ctx, FightCmd{OpID: 100001, Action: "summon", Force: 2, Order: 13}); err == nil {
		t.Fatal("玩家 op 走 summon 指令应报错")
	}
}

// TestSummonSkillRoutesByKind 灵兽技能路径：技能表按 SkillList 校验、公式
// 仍取 skills_data.json（405 = pet 技，公式 #k(iQianghuo)+1670*3/2）。
// hero 技与含未支持算子的宠物技分别被 Kind 闸/效果闸拒绝。
func TestSummonSkillRoutesByKind(t *testing.T) {
	fs := newSummonBattleCtx()
	cmd := FightCmd{OpID: 77, Action: "skill", SkillID: "405", Force: 2, Order: 13}
	plans, err := skillHandler{}.Resolve(fs.Ctx, cmd)
	if err != nil {
		t.Fatalf("灵兽宠物技 Resolve 失败: %v", err)
	}
	if len(plans) != 1 || plans[0].CasterID != 77 || plans[0].SkillID != "405" {
		t.Fatalf("应产出 1 个灵兽技能 CastPlan: %+v", plans)
	}
	if got := plans[0].Groups[0].Rows[0].Value; got != -2605 { // (100+1670*3/2)=2605
		t.Fatalf("宠物技伤害应按 skills_data 公式计算为 2605，实得 %d", -got)
	}
	if left, ok := fs.Ctx.CDLeft(77, "405"); !ok || left != 0 {
		t.Fatalf("宠物技应照常登记 CD，实得 (%d,%v)", left, ok)
	}

	for _, tc := range []struct{ skillID, why string }{
		{"1110103", "hero 技不得被灵兽借用"},
	} {
		t.Run(tc.skillID, func(t *testing.T) {
			fs := newSummonBattleCtx()
			plans, err := skillHandler{}.Resolve(fs.Ctx,
				FightCmd{OpID: 77, Action: "skill", SkillID: tc.skillID, Force: 2, Order: 13})
			if err == nil {
				t.Fatalf("%s：应拒绝，实得 plan=%+v", tc.why, plans)
			}
			if len(plans) != 0 {
				t.Fatalf("%s：拒绝时不应有 CastPlan", tc.why)
			}
		})
	}
}

// TestFabaoSkillNotUnwired 法宝指令（复用 skillHandler）：按实例 TypeID 取
// skill1..4（104=黑风袋 → 1810401），公式取 skills_data.json 的 kind=fabao
// 行，零耗蓝不再误查 MPInfo；不再返回"未接入"。
func TestFabaoSkillNotUnwired(t *testing.T) {
	fa := NewFabaoInstance(104)
	fa.FabaoID = 88
	fa.Props[5] = 120 // iQianghuo → (120+340)*4/10=184
	// T7 C3：Ctx/op 用编码后的 fighter_id，实例 id 仅用于状态源反解。
	fid := fabaoFighterID(100001, 88)
	fs := newSoloBattleStateForTest(100001)
	hero := soloPlayerForTest(fs)
	hero.St = &PlayerState{FabaoState: FabaoState{FabaoList: []FabaoInstance{fa}}}
	fs.Enemies = []*FightEnemy{{ID: 900001, HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500}}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(100001, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(fid, UnitFabao, 1, fightFabaoOrder)
	fs.Ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	fs.Ctx.SetSource(fs)

	cmd := FightCmd{OpID: fid, Action: "fabao", SkillID: "1810401", Force: 2, Order: 13}
	plans, err := actionHandlers["fabao"].Resolve(fs.Ctx, cmd)
	if err != nil {
		t.Fatalf("fabao 指令不应再报未接入: %v", err)
	}
	if len(plans) != 1 || plans[0].Groups[0].Rows[0].Value != -184 {
		t.Fatalf("法宝技应按 skills_data 公式打 184 伤害: %+v", plans)
	}
	if left, ok := fs.Ctx.CDLeft(fid, "1810401"); !ok || left != 3 {
		t.Fatalf("法宝技 CD 应为 3（tick 前），实得 (%d,%v)", left, ok)
	}

	// Kind 闸：法宝不得施放 hero 技（直接走 resolveUnitSkill 注入表外技能表）
	ctx := NewTurnCtx()
	ctx.RegisterAt(fid, UnitFabao, 1, fightFabaoOrder)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		skills: map[int32][]uint32{fid: {1110103}},
		attrs:  map[int32]map[string]uint64{fid: {"iAttack": 300}},
		hps:    map[int32][2]int32{900001: {5000, 5000}},
	})
	if _, err := resolveUnitSkill(ctx,
		FightCmd{OpID: fid, Action: "fabao", SkillID: "1110103", Force: 2, Order: 13}, UnitFabao); err == nil {
		t.Fatal("法宝施放 hero 技应按 Kind 闸拒绝")
	}
}

// TestSummonPassivesRegistration 灵兽被动组登记（体感修复 #68）：
// SkillLib ∪ Skills 双集合、pet 短 id 归一（base 直接命中）、同组去重；
// 非被动技能不进列表。
func TestSummonPassivesRegistration(t *testing.T) {
	ctx := NewTurnCtx()
	registerSummonPassives(ctx, 100003, []string{
		"9601", // 生死劫：主动+被动混合技（passive=false），不进被动组
		"3305", // 反震 passive_trigger
		"7611", // 傀儡 passive_immune
		"15",   // 养生 passive_stat（2 位）
		"275",  // 气贯
		"9501", // 天神下凡：主动+被动混合技（passive=false），不进被动组
		"8005", // 高级减速（special 类，passive=false）——不得登记
	})
	list := ctx.PassivesOf(100003)
	if len(list) == 0 {
		t.Fatal("灵兽被动组登记为空——SkillLib 归一或过滤失效")
	}
	want := map[string]bool{"3305": true, "7611": true, "15": true, "275": true}
	for _, sid := range list {
		if !want[sid] {
			t.Fatalf("意外的被动组 %s（全表 %v）", sid, list)
		}
	}
	if len(list) != len(want) {
		t.Fatalf("被动组登记不齐：%v", list)
	}
}

// TestResolveSkill_FanweiScopeAOE 真机修复回归（2026-12-02 录像 09:13：火海
// 无涯只打 1 个目标）：1510103 无审核 target、scope=fanwei1——resolveSkill
// 须经 scopeTargetSpec 兜底成 enemy/area/count5，十字中心+上下左右 5 个目标
// 全部产出 4 伤害行；范围外的敌人不吃波及。
func TestResolveSkill_FanweiScopeAOE(t *testing.T) {
	ctx := NewTurnCtx()
	// 玩家 order8（我方），敌 6 只：13=(2,2) 十字中心，8/12/14/18 为四臂，
	// 7=(1,1) 在十字之外。
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for i, order := range []int32{13, 8, 12, 14, 18, 7} {
		ctx.RegisterAt(int32(900001+i), UnitEnemy, 2, order)
	}
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iAttack": testIAttack, "iHpMax": 12800, "iMpMax": 2000},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800},
			900001: {5000, 5000}, 900002: {5000, 5000}, 900003: {5000, 5000},
			900004: {5000, 5000}, 900005: {5000, 5000}, 900006: {5000, 5000},
		},
		mps:    map[int32][2]int32{100001: {1000, 2000}},
		skills: map[int32][]uint32{100001: {1510103}},
	})

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1510103", Force: 2, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("应 1 个 CastPlan，实得 %d", len(plans))
	}
	hits := map[int32]bool{}
	for _, g := range plans[0].Groups {
		for _, r := range g.Rows {
			// 只数 hp 伤害行；5 行是自身扣蓝（Kind=mp），不算命中
			if r.Value < 0 && r.Kind == "hp" {
				hits[r.Target] = true
			}
		}
	}
	if len(hits) != 5 {
		t.Fatalf("火海无涯 fanwei1 应命中 5 个目标（中心+十字四臂），实得 %d: %v", len(hits), hits)
	}
	for _, id := range []int32{900001, 900002, 900003, 900004, 900005} {
		if !hits[id] {
			t.Fatalf("十字臂内目标 %d 未被命中: %v", id, hits)
		}
	}
	if hits[900006] {
		t.Fatal("十字范围外 900006 不应被波及")
	}
}

// TestResolveSkill_DianGuangShiHuo_Huozhong 真机修复回归（2026-12-02 录像
// 09:46：电光石火 1510403 只出伤害行，火种状态全程没挂上）：desc「必定产生
// 一粒火种」——15 系 legacy 技无审核 effect_defs，回退流此前只合成 damage
// 单条，状态效果全部丢失。修复后必须：①点选目标产出伤害行；②同一目标产
// 出 50 火种状态行（fight_status 有 huozhong 映射），持续 4 回合。
func TestResolveSkill_DianGuangShiHuo_Huozhong(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iAttack": testIAttack, "iQianghuo": 200, "iHpMax": 12800, "iMpMax": 2000},
		},
		hps:    map[int32][2]int32{100001: {12800, 12800}, 900001: {5000, 5000}},
		mps:    map[int32][2]int32{100001: {1000, 2000}},
		skills: map[int32][]uint32{100001: {1510403}},
	})

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1510403", Force: 2, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("应 1 个 CastPlan，实得 %d", len(plans))
	}
	g := plans[0].Groups[0]

	// ① 点选目标伤害行（desc：火伤害 #k(iQianghuo)+982）
	dmg := false
	for _, r := range g.Rows {
		if r.Target == 900001 && r.Value < 0 {
			dmg = true
		}
	}
	if !dmg {
		t.Fatal("电光石火应产出点选目标伤害行")
	}
	// ② 火种状态行：50,900001,huozhong,4（AddonRow.Key 经 config.StatusWireKey 校验）
	found := false
	for _, a := range g.Addons {
		if a.Target == 900001 && a.Key == "huozhong" && !a.Clear &&
			a.Bout != nil && *a.Bout == 4 {
			found = true
		}
	}
	if !found {
		t.Fatalf("电光石火必应挂 huozhong 状态（4 回合），实得 Addons=%+v", g.Addons)
	}
	// ③ 服务端状态表登记（后续回合自燃/到期清除的数据底座）
	if st := ctx.FindState(900001, "火种"); st == nil || st.Turns != 4 {
		t.Fatalf("火种状态应登记且 Turns=4，实得 %+v", st)
	}
}

// TestResolveSkill_Jinxianzhen_AreaAllyBuff 金仙阵端到端（2026-12-02 AUDIT
// 批次回归）：1531301 己方范围(fanwei1) buff——scope 兜底生成 ally/area/count5，
// 十字中心+四臂 5 个己方目标全部挂 jinxianzhen 状态（5 回合、五属性同值
// (iQiangfeng+340)/3），范围外目标不吃，且产出 50 状态行。
func TestResolveSkill_Jinxianzhen_AreaAllyBuff(t *testing.T) {
	ctx := NewTurnCtx()
	// 我方：玩家 order8（施法者，同时是中心13的十字臂），队友占满十字，7 号在范围外
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for i, order := range []int32{13, 12, 14, 18} {
		ctx.RegisterAt(int32(100002+i), UnitHero, 1, order)
	}
	ctx.RegisterAt(100006, UnitHero, 1, 7)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangfeng": 1000, "iHpMax": 12800, "iMpMax": 2000},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800}, 100002: {9000, 9000}, 100003: {9000, 9000},
			100004: {9000, 9000}, 100005: {9000, 9000}, 100006: {9000, 9000},
		},
		mps:    map[int32][2]int32{100001: {1000, 2000}},
		skills: map[int32][]uint32{100001: {1531301}},
	})

	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1531301", Force: 1, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if len(plans) != 1 || len(plans[0].Groups) != 1 {
		t.Fatalf("应 1 组 CastPlan，实得 %+v", plans)
	}
	g := plans[0].Groups[0]

	// ① 状态行：50,目标,jinxianzhen,5 逐目标产出
	got := map[int32]bool{}
	for _, a := range g.Addons {
		if a.Key == "jinxianzhen" && !a.Clear && a.Bout != nil && *a.Bout == 5 {
			got[a.Target] = true
		}
	}
	for _, id := range []int32{100001, 100002, 100003, 100004, 100005} {
		if !got[id] {
			t.Fatalf("十字内己方 %d 未获 jinxianzhen 状态行: %v", id, got)
		}
	}
	if got[100006] {
		t.Fatal("范围外 100006 不应获得状态")
	}
	// ② 服务端登记：5 回合、五属性同值 (1000+340)/3
	for _, id := range []int32{100001, 100002, 100005} {
		st := ctx.FindState(id, "jinxianzhen")
		if st == nil || st.Turns != 5 {
			t.Fatalf("%d jinxianzhen 应登记且 Turns=5，实得 %+v", id, st)
		}
		for _, k := range []string{"iDefence", "iKangdi", "iKangshui", "iKangfeng", "iKanghuo"} {
			v, ok := st.Attrs[k]
			if !ok || v < 400 || v > 460 {
				t.Fatalf("%d 状态 attr %s 应=(1000+340)/3≈446，实得 %d (ok=%v)", id, k, v, ok)
			}
		}
	}
}
