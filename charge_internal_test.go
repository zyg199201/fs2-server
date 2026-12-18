package fs2server

// charge_internal_test.go —— engine-turn 自测（计划 Task 3 / 设计块 B/C/D/G）：
//   - 蓄力技姿势组形状（无 13/12、50 self xuli 999）与释放计划（Release +
//     51,self,xuli）；composer 输出无 13/12 壳；
//   - 回合末释放：按速度降序、目标已死剥行、整组打空去 13/12 保 51；
//   - 3 受击列表只收伤害目标（治疗行 Hit=true 也不进 3）；
//   - DOT 跳伤累计（DealtTotal）与到期 heal ratio=0.3 转化（口径 A）；
//   - 风怒属性叠加：BattleState.Attr/Attrs 叠加 activeState.Attrs 且不污染存档；
//   - settleTurn 排序：非蓄力速度降序 → 蓄力速度降序；
//   - 玩家触发登记按组去重（1410701-04 只登记 1 条风怒 cast 触发）。

import (
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math"
	"testing"
	"time"
)

// chargeCtx 构造技能上下文：玩家 100001（iAttack/iQiangfeng/iSpeed 齐全，
// 蓝 3000/4000——凌梦 1420803 的 need 按 iGrade 算约 1656，留足余量）技能表由
// 参数指定；敌 900001/900002 带速度与血量（newAttackCtx 已含血量/寻址）。
// 用于 skillHandler 的蓄力路径验证。
func chargeCtx(skills ...uint32) *TurnCtx {
	ctx := newAttackCtx(testIAttack)
	src := ctx.src.(*stubUnitSource)
	src.skills = map[int32][]uint32{100001: skills}
	src.mps = map[int32][2]int32{100001: {3000, 4000}}
	src.attrs[100001]["iHpMax"] = 12800
	src.attrs[100001]["iMpMax"] = 4000
	src.attrs[100001]["iQiangfeng"] = 982
	src.attrs[100001]["iSpeed"] = 10
	src.attrs[900001] = map[string]uint64{"iSpeed": 18}
	src.attrs[900002] = map[string]uint64{"iSpeed": 12}
	return ctx
}

// TestChargeSkillPoseAndReleasePlans 蓄力技两阶段 Resolve（2026-12-02 蓄力时机
// 修正：效果必须延迟到敌方行动之后，否则封印类蓄力技在敌方行动前生效）：
//   - 姿势阶段：1 条姿势计划（NoCast、仅 50,self,xuli,999），指令缓存到
//     PendingChargeCmds，**不执行效果、不扣蓝、不登记 CD**；
//   - 释放阶段（ReleasePhase=true）：1 条释放计划（效果行 + 51,self,xuli
//     Clear 行），此时效果/扣蓝/CD 才生效；
//   - 非蓄力技仍只产 1 条普通计划（姿势分支不影响常规技能）。
func TestChargeSkillPoseAndReleasePlans(t *testing.T) {
	ctx := chargeCtx(1420803, 1110103)
	cmd := FightCmd{OpID: 100001, Action: "skill", SkillID: "1420803", Force: 2, Order: 13}
	plans, err := skillHandler{}.Resolve(ctx, cmd)
	if err != nil {
		t.Fatalf("蓄力技姿势阶段 Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("蓄力技姿势阶段应产出 1 条姿势计划，实得 %d 条", len(plans))
	}
	pose := plans[0]
	if !pose.NoCast || pose.Release {
		t.Fatalf("姿势组应 NoCast=true 且 Release=false: %+v", pose)
	}
	if pose.SkillID != "1420803" || pose.CasterID != 100001 {
		t.Fatalf("姿势组顶层字段不符: %+v", pose)
	}
	if len(pose.Groups) != 1 {
		t.Fatalf("姿势组应单动作组，实得 %d 组", len(pose.Groups))
	}
	pg := pose.Groups[0]
	if len(pg.Rows) != 0 || len(pg.Percents) != 0 || len(pg.Dies) != 0 {
		t.Fatalf("姿势组不得含伤害/血条/死亡行: %+v", pg)
	}
	if len(pg.Addons) != 1 {
		t.Fatalf("姿势组应恰 1 条 50 行，实得 %d 条: %+v", len(pg.Addons), pg.Addons)
	}
	a := pg.Addons[0]
	if a.Target != 100001 || a.Key != chargeStateKey || a.Clear || a.Bout == nil || *a.Bout != chargePoseBout {
		t.Fatalf("姿势组应为 50,self,xuli,999（实得 %+v）", a)
	}
	// 姿势阶段不得执行效果：指令缓存、蓝量/CD 未动
	if len(ctx.PendingChargeCmds) != 1 || ctx.PendingChargeCmds[0].SkillID != "1420803" {
		t.Fatalf("姿势阶段应缓存 1 条待释放指令，实得 %+v", ctx.PendingChargeCmds)
	}
	if mp, _, ok := ctx.MPInfoOf(100001); !ok || mp != 3000 {
		t.Fatalf("姿势阶段不应扣蓝（实得 mp=%d）", mp)
	}
	if left, ok := ctx.CDLeft(100001, "1420803"); ok && left > 0 {
		t.Fatalf("姿势阶段不应登记 CD（实得 %d）", left)
	}
	// 释放阶段：重新 Resolve 执行完整效果并产出释放计划
	ctx.ReleasePhase = true
	releases, err := skillHandler{}.Resolve(ctx, ctx.PendingChargeCmds[0])
	ctx.ReleasePhase = false
	if err != nil {
		t.Fatalf("蓄力释放阶段 Resolve 失败: %v", err)
	}
	if len(releases) != 1 {
		t.Fatalf("释放阶段应产出 1 条释放计划，实得 %d 条", len(releases))
	}
	release := releases[0]
	if release.NoCast {
		t.Fatalf("释放组不应 NoCast: %+v", release)
	}
	cleared := false
	for _, ra := range release.Groups[0].Addons {
		if ra.Clear && ra.Key == chargeStateKey && ra.Target == 100001 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("释放组必须含 51,self,xuli 清蓄力状态: %+v", release.Groups[0].Addons)
	}
	// 释放阶段才登记 CD（凌梦 142080 cd=4）
	if left, ok := ctx.CDLeft(100001, "1420803"); !ok || left != 4 {
		t.Fatalf("释放阶段应登记 CD=4，实得 (%d,%v)", left, ok)
	}
	// 非蓄力技：单计划、不缓存
	ctx2 := chargeCtx(1420803, 1110103)
	plans2, err := skillHandler{}.Resolve(ctx2,
		FightCmd{OpID: 100001, Action: "skill", SkillID: "1110103", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("非蓄力技 Resolve 失败: %v", err)
	}
	if len(plans2) != 1 || plans2[0].Release || plans2[0].NoCast {
		t.Fatalf("非蓄力技应产 1 条普通计划，实得 %+v", plans2)
	}
}

// TestComposeChargePoseNoCast 姿势组经 composer 落成命令流：7,skill / 1 /
// 50,self,xuli,999 / 2 / 8，**绝不含 13/12/11**（客户端契约：蓄力特效来自
// xuli 状态本身，带 13 会重播施法动作）。
func TestComposeChargePoseNoCast(t *testing.T) {
	tables := mustFightTables(t)
	plan := chargePosePlan(FightCmd{OpID: 100001, Action: "skill", SkillID: "1420803", Force: 2, Order: 13})
	cmds, err := ComposePose(&plan, tables)
	if err != nil {
		t.Fatalf("ComposePose 失败: %v", err)
	}
	has50, hasBa := false, false
	for _, c := range cmds {
		if len(c) == 0 {
			continue
		}
		switch c[0] {
		case 13, 12, 11:
			t.Fatalf("姿势组不得带 11/12/13，实得命令 %v", c)
		case 50:
			if len(c) == 4 && c[1] == int32(100001) && c[2] == "xuli" && c[3] == chargePoseBout {
				has50 = true
			}
		case 8:
			hasBa = true
		}
	}
	if !has50 || !hasBa {
		t.Fatalf("姿势组应含 50,100001,xuli,999 与结尾 8，实得 %v", cmds)
	}
}

// TestComposeHealRowNotInHits 受击列表只收伤害目标（设计块 C 第 2 点）：
// 治疗行即使 Hit=true（效果引擎 emitHeal 的默认标记）也不得进 3——否则
// 客户端把受击/施法动画挂到治疗目标（星落挂回自己）身上。
func TestComposeHealRowNotInHits(t *testing.T) {
	tables := mustFightTables(t)
	plan := &CastPlan{
		CasterID: 100001, SkillID: "1110101", Force: 1, Order: 8,
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: 100001, Value: 500, Kind: "hp", Hit: true},  // 治疗（Hit=true 干扰项）
				{Target: 900001, Value: -300, Kind: "hp", Hit: true}, // 真伤害
			},
			Percents: []PercentRow{
				{Target: 100001, Prop: "iHpPercent", Value: 100},
				{Target: 900001, Prop: "iHpPercent", Value: 94},
			},
		}},
	}
	cmds, err := ComposeCast(plan, tables)
	if err != nil {
		t.Fatalf("ComposeCast 失败: %v", err)
	}
	for _, c := range cmds {
		if len(c) == 0 || c[0] != 3 {
			continue
		}
		for _, x := range c[1:] {
			if x == int32(100001) {
				t.Fatalf("治疗目标不得进入 3 受击列表，实得命令 %v", c)
			}
			if x != int32(900001) {
				t.Fatalf("3 受击列表只应收伤害目标 900001，实得 %v", c)
			}
		}
	}
}

// TestDropDeadChargeRows 蓄力释放前剥死目标行（基线 _charge_drop_dead_targets
// 1:1）：指向已阵亡单位（900002）的 4/15/50 行整行剥掉；存活目标（900001）
// 行保留；自身 51,self,xuli 不受影响（施法者没死）。整组仍打空时
// planHasRealHit=false、只剩自身扣蓝行。
func TestDropDeadChargeRows(t *testing.T) {
	// 血量源要同时覆盖玩家分支（FightPlayer.HP）与敌方分支（Enemies）——HPInfo
	// 对玩家取参战者血量，对怪查 Enemies 表；只塞 stub 会两边都判不到。
	fs := newSoloBattleStateForTest(100001)
	hero := soloPlayerForTest(fs)
	hero.HP, hero.MaxHP = 12800, 12800
	fs.Ctx = NewTurnCtx()
	fs.Enemies = []*FightEnemy{
		{ID: 900001, HP: 5000, MaxHP: 5000},
		{ID: 900002, HP: 0, MaxHP: 5000},
	}
	fs.Ctx.RegisterAt(100001, UnitHero, 1, 8)
	fs.Ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	fs.Ctx.RegisterAt(900002, UnitEnemy, 2, 12)
	fs.Ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iAttack": testIAttack}},
		hps:   map[int32][2]int32{100001: {12800, 12800}, 900001: {5000, 5000}, 900002: {0, 5000}},
		mps:   map[int32][2]int32{100001: {1000, 2000}},
	})
	deadPlan := &CastPlan{
		CasterID: 100001, SkillID: "1420803", Force: 2, Order: 13, Release: true,
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: 900002, Value: -327, Kind: "hp", Hit: true}, // 尸体：剥
				{Target: 900001, Value: -327, Kind: "hp", Hit: true}, // 活：留
				{Target: 100001, Value: -102, Kind: "mp"},            // 扣蓝：留
			},
			Percents: []PercentRow{
				{Target: 900002, Prop: "iHpPercent", Value: 0},  // 尸体：剥
				{Target: 900001, Prop: "iHpPercent", Value: 93}, // 活：留
				{Target: 100001, Prop: "iMpPercent", Value: 94}, // 自身：留
			},
			Addons: []AddonRow{
				{Target: 900002, Key: "fenghan"},                   // 尸体：剥
				{Target: 100001, Key: chargeStateKey, Clear: true}, // 自身清蓄力：留
			},
		}},
	}
	dropped := dropDeadChargeRows(fs, deadPlan)
	if dropped != 3 {
		t.Fatalf("应剥掉 3 条指向尸体的行，实得 %d", dropped)
	}
	if !planHasRealHit(deadPlan) {
		t.Fatal("存活目标 900001 的负伤害行仍在，应仍算真打")
	}

	// 目标全死：只剩自身扣蓝（mp）与 51，无真打 → 释放组不能带 13/12
	emptyPlan := &CastPlan{
		CasterID: 100001, SkillID: "1420803", Force: 2, Order: 13, Release: true,
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: 900002, Value: -327, Kind: "hp", Hit: true},
				{Target: 100001, Value: -102, Kind: "mp"},
			},
			Addons: []AddonRow{{Target: 100001, Key: chargeStateKey, Clear: true}},
		}},
	}
	dropDeadChargeRows(fs, emptyPlan)
	if planHasRealHit(emptyPlan) {
		t.Fatalf("目标全死后只剩自身扣蓝，不应算真打: %+v", emptyPlan.Groups[0].Rows)
	}
}

// TestSettleTurnOrderNonChargeThenCharge 结算执行顺序（设计块 B 规则 3）：
// 非蓄力单位速度降序 → 蓄力单位速度降序。构造 玩家(蓄力,速度10)/灵兽A(速度20)/
// 灵兽B(速度30)：正常段应为 [B, A]，蓄力段 [玩家]。
func TestSettleTurnOrderNonChargeThenCharge(t *testing.T) {
	fs := newSoloBattleStateForTest(100001)
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(100001, UnitHero, 1, 8)
	fs.Ctx.RegisterAt(100003, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(100004, UnitSummon, 1, 10)
	fs.Ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iSpeed": 10},
			100003: {"iSpeed": 20},
			100004: {"iSpeed": 30},
		},
	})
	ops := []int32{100001, 100003, 100004}
	cmds := map[int32]FightCmd{
		100001: {OpID: 100001, Action: "skill", SkillID: "1420803"},
		100003: {OpID: 100003, Action: "attack"},
		100004: {OpID: 100004, Action: "attack"},
	}
	normal, charge := fs.settleTurnOrder(ops, cmds)
	if len(normal) != 2 || normal[0] != 100004 || normal[1] != 100003 {
		t.Fatalf("非蓄力段应按速度降序 [100004,100003]，实得 %v", normal)
	}
	if len(charge) != 1 || charge[0] != 100001 {
		t.Fatalf("蓄力段应只含玩家 100001，实得 %v", charge)
	}
}

// TestTickLingersDealtTotalConvert DOT 每跳即时转化（用户真机口径调整，已获确认）：
// 登记风寒 dot（turns=2，__base=327，scope 带 __caster/__skillid=1410203）——
//   - 第 1 次 tick：跳 -327、DealtTotal 累计 327、剩 1 回合；**本跳**按 heal
//     ratio=0.3 即时转化 round(327×0.3)=98 给血量比例最低的己方；
//   - 第 2 次 tick：跳 -327、到期并 51 清状态；本跳再转化 98（不再是到期一次结
//     的 196）。
func TestTickLingersDealtTotalConvert(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	enemy := sess.battle.Enemies[0].ID

	sess.battle.Ctx.AddLinger(LingerTick{
		Target: enemy, Key: "风寒", Formula: "327", Rounds: 2,
		Scope: map[string]uint64{
			"__base":    327,
			"__caster":  uint64(uid),
			"__skillid": 1410203,
		},
	})

	plan := srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("第 1 次 tick 应产出计划")
	}
	if len(sess.battle.Ctx.Lingers) != 1 {
		t.Fatalf("第 1 次 tick 后应仍存活 1 项，实得 %d", len(sess.battle.Ctx.Lingers))
	}
	lt := sess.battle.Ctx.Lingers[0]
	if lt.Rounds != 1 || lt.DealtTotal != 327 || lt.Owner != uid {
		t.Fatalf("第 1 次 tick 后应 Rounds=1 DealtTotal=327 Owner=%d，实得 %+v", uid, lt)
	}
	// 第 1 跳就应即时转化 98
	if got := healRowValue(plan.Groups[0], uid); got != 98 {
		t.Fatalf("第 1 跳应即时转化 round(327×0.3)=98，实得 %d（行 %+v）", got, plan.Groups[0].Rows)
	}

	plan = srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("第 2 次 tick（到期）应产出计划")
	}
	if len(sess.battle.Ctx.Lingers) != 0 {
		t.Fatalf("到期项应移除，实得 %+v", sess.battle.Ctx.Lingers)
	}
	g := plan.Groups[0]
	// 到期下一跳的 4 伤害行：-327
	dmgRows := 0
	for _, r := range g.Rows {
		if r.Target == enemy && r.Kind == "hp" && r.Value == -327 {
			dmgRows++
		}
	}
	if dmgRows != 1 {
		t.Fatalf("到期 tick 伤害行不符（应 1 条 -327），实得 %+v", g.Rows)
	}
	// 每跳即时转化：到期那跳也只结本跳 327×0.3=98，不是累计 654×0.3=196
	if got := healRowValue(g, uid); got != 98 {
		t.Fatalf("到期跳转化治疗应 round(327×0.3)=98（每跳即时结，不累计到 196），实得 %d（行 %+v）", got, g.Rows)
	}
	// 51 清状态行仍在（到期）
	cleared := false
	for _, a := range g.Addons {
		if a.Clear && a.Target == enemy {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("到期项应发 51 清除行，实得 %+v", g.Addons)
	}
}

// healRowValue 取组内对某目标的治疗行（正 hp 值），无则 0（tick 转化断言用）。
func healRowValue(g ActionGroup, target int32) int32 {
	for _, r := range g.Rows {
		if r.Target == target && r.Kind == "hp" && r.Value > 0 {
			return r.Value
		}
	}
	return 0
}

// TestTickLingersInstantStillTicks instant dot 的 tick 不再跳过（用户真机口径：
// 施放回合即时 1 跳 + 之后每回合末各 1 跳，turns=4 → 共 5 跳）。
// `InstantSettled` 字段保留但只作登记标记、不再抑制跳伤：构造 turns=2 +
// InstantSettled=true，第 1 次 tick 仍发 -327 跳伤行、Rounds=1、DealtTotal=327，
// 且本跳即时转化 round(327×0.3)=98；第 2 次 tick 再跳 -327 并到期。
func TestTickLingersInstantStillTicks(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	enemy := sess.battle.Enemies[0].ID

	sess.battle.Ctx.AddLinger(LingerTick{
		Target: enemy, Key: "风寒", Formula: "327", Rounds: 2, InstantSettled: true,
		Scope: map[string]uint64{
			"__base":    327,
			"__caster":  uint64(uid),
			"__skillid": 1410203,
		},
	})

	plan := srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("第 1 次 tick 应产出计划")
	}
	dmg := 0
	for _, r := range plan.Groups[0].Rows {
		if r.Target == enemy && r.Kind == "hp" && r.Value == -327 {
			dmg++
		}
	}
	if dmg != 1 {
		t.Fatalf("InstantSettled 不再抑制跳伤：首次 tick 应发 1 条 -327，实得 %+v", plan.Groups[0].Rows)
	}
	if got := healRowValue(plan.Groups[0], uid); got != 98 {
		t.Fatalf("首次 tick 应即时转化 round(327×0.3)=98，实得 %d", got)
	}
	if len(sess.battle.Ctx.Lingers) != 1 {
		t.Fatalf("首次 tick 后应仍存活 1 项，实得 %d", len(sess.battle.Ctx.Lingers))
	}
	lt := sess.battle.Ctx.Lingers[0]
	if lt.Rounds != 1 || lt.DealtTotal != 327 {
		t.Fatalf("首次 tick 后应 Rounds=1 DealtTotal=327，实得 %+v", lt)
	}

	plan = srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("第 2 次 tick（到期）应产出计划")
	}
	if len(sess.battle.Ctx.Lingers) != 0 {
		t.Fatalf("到期项应移除，实得 %+v", sess.battle.Ctx.Lingers)
	}
	// 到期那跳同样跳伤 + 即时转化（每跳 98，不累计到 196）
	if got := healRowValue(plan.Groups[0], uid); got != 98 {
		t.Fatalf("到期跳转化应 round(327×0.3)=98，实得 %d", got)
	}
	dmg = 0
	for _, r := range plan.Groups[0].Rows {
		if r.Target == enemy && r.Kind == "hp" && r.Value == -327 {
			dmg++
		}
	}
	if dmg != 1 {
		t.Fatalf("到期 tick 应跳 1 条 -327，实得 %+v", plan.Groups[0].Rows)
	}
}

// TestBattleStateAttrStateMods 风怒属性叠加（设计块 G 第 3 点）：BattleState
// Attr/Attrs 叠加单位状态表 activeState.Attrs 的增量（iQiangfeng +500），
// 且 Attrs 返回拷贝——绝不能把增量写回存档实时属性。
func TestBattleStateAttrStateMods(t *testing.T) {
	fs := newSoloBattleStateForTest(100001)
	heroStForTest(fs).Attrs = map[string]uint64{"iQiangfeng": 982, "iAttack": testIAttack}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.AddState(100001, &activeState{Key: "风怒", Attrs: map[string]int32{"iQiangfeng": 500}})
	fs.Ctx.AddState(100001, &activeState{Key: "风怒2", Attrs: map[string]int32{"iQiangfeng": 500}})

	if v, ok := fs.Attr(100001, "iQiangfeng"); !ok || v != 982+500+500 {
		t.Fatalf("状态属性应叠加到 Attr（982+500+500=1982），实得 (%d,%v)", v, ok)
	}
	attrs, ok := fs.Attrs(100001)
	if !ok {
		t.Fatal("Attrs 应查得到")
	}
	if attrs["iQiangfeng"] != 1982 {
		t.Fatalf("Attrs 应叠加状态属性 1982，实得 %d", attrs["iQiangfeng"])
	}
	// 返回必须是拷贝：改写不得污染存档实时属性
	attrs["iQiangfeng"] = 0
	if v := heroStForTest(fs).Attrs["iQiangfeng"]; v != 982 {
		t.Fatalf("Attrs 不得把状态增量写回存档属性，实得 %d", v)
	}
	if v, _ := fs.Attr(100001, "iQiangfeng"); v != 1982 {
		t.Fatalf("改写返回 map 不应影响再次查询，实得 %d", v)
	}
}

// TestRegisterPlayerTriggersGroupDedup 玩家触发登记按组去重（设计块 G 第 2 点，
// effect-target collectPlayerTriggers 口径）：玩家同时学 1410701-04 时风怒
// cast 触发只登记 1 条——否则一次西风烈叠 4 层（上限 3 瞬间打满）。
func TestRegisterPlayerTriggersGroupDedup(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	registerPlayerTriggers(ctx, 100001, []uint32{1410701, 1410702, 1410703, 1410704})
	defs := ctx.TriggersOf(100001, TriggerCast)
	if len(defs) != 1 {
		t.Fatalf("1410701-04 同组 trigger 应只登记 1 条，实得 %d 条: %+v", len(defs), defs)
	}
	if defs[0].On != TriggerCast || len(defs[0].WhenCast) == 0 {
		t.Fatalf("风怒触发应是 cast + when_cast 声明，实得 %+v", defs[0])
	}
	found := false
	for _, n := range defs[0].WhenCast {
		if n == "西风烈" {
			found = true
		}
	}
	if !found {
		t.Fatalf("风怒触发 when_cast 应含「西风烈」，实得 %v", defs[0].WhenCast)
	}
	// 无技能/无触发的单位不登记
	ctx2 := NewTurnCtx()
	registerPlayerTriggers(ctx2, 100002, nil)
	if len(ctx2.TriggersOf(100002, TriggerCast)) != 0 {
		t.Fatal("空技能表不应登记触发")
	}
}

// TestStarDotInstantTicksEqualTurnsPlusOne instant dot 总跳数 = turns+1（用户
// 真机口径：施放回合即时 1 跳 + 之后每回合末各 1 跳；turns=4 → 5 跳，取消
// "首跳后 tick 跳过"的旧口径）。真实施放星落 1410203（dot turns=4 + instant +
// heal ratio=0.3 count:1）：
//   - 施放回合：instant 首跳 1 次 + 回合末 tick 1 次（不再跳过）→ DealtTotal=base、
//     剩余 3 回合；
//   - 之后 3 次 tick 各跳 1 次 → tick 跳伤共 4 次，加 instant 首跳 = 5 = turns+1；
//   - 每跳都即时转化 round(base×0.3)（不再等到期一次结）。
func TestStarDotInstantTicksEqualTurnsPlusOne(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	uid := int32(sess.actor.State.UID)
	// 星落 1410203 不在 fightSession 默认技能表：追加后 325 才能通过技能表校验
	sess.actor.State.Skills = append(sess.actor.State.Skills, 1410203)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	enemy := sess.battle.Enemies[0].ID
	// 抬高血量：星落即时+tick 共约 5 跳，默认 5000 会被打死提前收场
	sess.battle.Enemies[0].HP = 50000
	sess.battle.Enemies[0].MaxHP = 50000

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1410203", "2", "13"))
	drainFrames(ch, 200*time.Millisecond)

	ls := sess.battle.Ctx.Lingers
	if len(ls) != 1 {
		t.Fatalf("施放后应恰 1 条星落 dot 登记，实得 %d 条: %+v", len(ls), ls)
	}
	base := int64(ls[0].Scope["__base"])
	if base <= 0 {
		t.Fatalf("dot 应冻结 __base 快照，实得 %d", base)
	}
	// 施放回合末 tick 不再跳过：已跳 1 次并累计 DealtTotal=base
	if ls[0].DealtTotal != base {
		t.Fatalf("施放回合末 tick 应跳 1 次并累计 DealtTotal=%d（新口径不跳过首轮 tick），实得 %d",
			base, ls[0].DealtTotal)
	}
	rounds := ls[0].Rounds
	if rounds != 3 {
		t.Fatalf("turns=4 经施放回合末 tick 递减应剩 3 回合，实得 %d", rounds)
	}

	// 剩余 3 次 tick 各跳 1 次 + 每跳即时转化 round(base×0.3)：
	// tick 跳伤共 1(施放回合末)+3 = 4 次，加 instant 首跳 = 5 = turns+1。
	wantHeal := int32(math.Round(float64(base) * 0.3))
	tickHits := 0
	for i := int32(0); i < rounds; i++ {
		plan := srv.Fight().tickLingers(sess, tables)
		if plan == nil {
			t.Fatalf("第 %d 次 tick 应产出计划", i+1)
		}
		hit := false
		for _, r := range plan.Groups[0].Rows {
			if r.Target == enemy && r.Kind == "hp" && r.Value < 0 {
				hit = true
			}
		}
		if !hit {
			t.Fatalf("第 %d 次 tick（新口径每回合末都跳）应发跳伤行，实得 %+v", i+1, plan.Groups[0].Rows)
		}
		tickHits++
		if got := healRowValue(plan.Groups[0], uid); got != wantHeal {
			t.Fatalf("第 %d 次 tick 应即时转化 round(%d×0.3)=%d，实得 %d",
				i+1, base, wantHeal, got)
		}
	}
	totalTicks := tickHits + 1 // + 施放回合末那次（已在 325 结算流程内执行）
	if totalTicks != int(rounds)+1 {
		t.Fatalf("tick 跳伤应 %d 次，实得 %d", rounds+1, totalTicks)
	}
	if len(sess.battle.Ctx.Lingers) != 0 {
		t.Fatalf("全部 tick 走完后 dot 应到期移除，实得 %+v", sess.battle.Ctx.Lingers)
	}
}

// TestSpendResourceWithoutTable 无资源表时扣资源不 panic（P0 回归：万虫蛊
// 131080 的 spend-all 对没有 skull 资源表的玩家会走 SpendResource(fid,"skull",0)
// → 旧实现对 nil map 赋值崩服务端）。扣 0 直接成功且不建表；扣正数在无资源时
// 返回 false（gating 语义）。
func TestSpendResourceWithoutTable(t *testing.T) {
	ctx := NewTurnCtx()
	// 无资源表：扣 0（spend-all 在资源为 0 时的入参）应成功且不 panic
	if !ctx.SpendResource(100001, "skull", 0) {
		t.Fatal("无资源表时扣 0 应直接成功")
	}
	if ctx.res[100001] != nil {
		t.Fatalf("扣 0 不应为无资源单位建表，实得 %+v", ctx.res[100001])
	}
	// 扣正数：资源视为 0，不足返回 false 且不 panic
	if ctx.SpendResource(100001, "skull", 5) {
		t.Fatal("无资源时扣正数应返回 false（gating）")
	}
	// 有资源后正常扣减
	ctx.AddResource(100001, "skull", 10)
	if !ctx.SpendResource(100001, "skull", 4) {
		t.Fatal("资源足够时应扣减成功")
	}
	if got := ctx.ResourceOf(100001, "skull"); got != 6 {
		t.Fatalf("扣减后应剩 6，实得 %d", got)
	}
}

// TestTickPerTurnDispelDataDriven 629/630 除秽：数据声明 dispel_per_turn trait，
// 引擎每回合按 value_formula 概率驱散目标身上一枚负面状态（不驱散增益自身）。
func TestTickPerTurnDispelDataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for _, k := range []string{"6295", "6305"} {
		found := false
		for _, d := range data.ByID[k].EffectDefs {
			if st, _ := d.Params["state"].(string); st != "除秽" {
				continue
			}
			if f, _ := d.Params["value_formula"].(string); f == "" {
				t.Errorf("%s 除秽缺几率公式 value_formula", k)
			}
			if tr, ok := d.Params["traits"].([]any); ok {
				for _, x := range tr {
					if s, ok := x.(string); ok && s == "dispel_per_turn" {
						found = true
					}
				}
			}
		}
		if !found {
			t.Errorf("%s 除秽状态缺 dispel_per_turn trait", k)
		}
	}
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	ctx := sess.battle.Ctx
	// 100% 概率公式（数值守卫已验证权威 desc 公式来自数据）
	ctx.AddState(uid, &activeState{Key: "除秽", Turns: 3,
		Traits: []string{"dispel_per_turn"}, Params: map[string]any{"value_formula": "100"}})
	ctx.AddState(uid, &activeState{Key: "蝎子蛊", Turns: 3, Negative: true})
	ctx.AddLinger(LingerTick{Target: uid, Key: "除秽", Rounds: 3, Scope: map[string]uint64{}})
	plan := srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("tick 应产出计划")
	}
	if ctx.FindState(uid, "蝎子蛊") != nil {
		t.Error("除秽每回合应驱散一个负面状态")
	}
	if ctx.FindState(uid, "除秽") == nil {
		t.Error("除秽自身是增益，不应被驱散")
	}
	wire, _ := config.StatusWireKey("蝎子蛊")
	cleared := false
	for _, a := range plan.Groups[0].Addons {
		if a.Target == uid && a.Key == wire && a.Clear {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("被驱散状态应发 51 清除行，实得 addons=%+v", plan.Groups[0].Addons)
	}
}
