package fs2server

// pet_skill_cost_fidelity_internal_test.go —— 灵兽技能「面板=实际」保真守卫
// （2026-12-16 用户拍板口径 A）。
//
// 真机现象：刺灵（等级 70 / 境界 4 / Skills=["6381",…] / 攻击 3780 / 法力 754）
// 施放明鉴，客户端面板写【技能消耗】mp:280、伤害 3188，实际扣 102、打 6007。
//
// 根因是两处口径都不一样：
//   - 取档：服务端按「灵兽等级 clamp 1..5」拿 6385（满级），面板拿持有的 6381；
//   - #k(iGrade)：服务端用数据条目 grade（5），客户端 tips/灰化判定用灵兽等级（70）。
// 880 = 70×4（6381 need `#k(iGrade)*4`），102 = 5×4×1.5×3.4（6385 need）。
//
// 本测试同时锁两条：取档按持有档、iGrade 按灵兽等级 —— 拍板 A 的判据是
// 「面板写多少就扣多少、打多少」，所以期望值直接取面板数字（280 / 3188）。

import "testing"

// TestPetSkillCostMatchesPanel 明鉴：耗蓝 280、伤害 3188（面板数字）。
func TestPetSkillCostMatchesPanel(t *testing.T) {
	const (
		uid      = uint32(100005)
		summonID = int32(10000501)
		enemyID  = int32(900001)
	)
	su := SummonInstance{
		SummonID: uint32(summonID), TypeID: 11011, Name: "刺灵",
		Grade: 70, Jingjie: 4,
		HP: 4075, MaxHP: 4075, MP: 754, MaxMP: 754,
		Att: 3780, Spe: 909, Def: 2501,
		Skills: []string{"6381", "6451"},
	}
	fs := newSoloBattleStateForTest(uid)
	hero := soloPlayerForTest(fs)
	hero.St = &PlayerState{UID: uid, SummonState: SummonState{Summons: []SummonInstance{su}}}
	fs.Enemies = []*FightEnemy{{ID: enemyID, HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 13}}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(int32(uid), UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(summonID, UnitSummon, 1, fightSummonOrder)
	fs.Ctx.RegisterAt(enemyID, UnitEnemy, 2, 13)
	fs.Ctx.SetSummonGrade(summonID, int32(su.Grade))
	fs.Ctx.SetSource(fs)

	h := actionHandlers["skill"]
	plans, err := h.Resolve(fs.Ctx, FightCmd{
		OpID: summonID, Action: "skill", SkillID: "6381", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("明鉴施放失败: %v", err)
	}
	if len(plans) != 1 || len(plans[0].Groups) == 0 {
		t.Fatalf("明鉴应产出 1 个含动作组的 CastPlan，实得 %+v", plans)
	}
	g := plans[0].Groups[0]

	// ① 耗蓝：6381 的 need `mp:#f[#k(iGrade)*4]` × 灵兽等级 70 = 280。
	var cost int32
	for _, r := range g.Rows {
		if r.Kind == "mp" && r.Target == summonID && r.Value < 0 {
			cost = -r.Value
		}
	}
	if cost != 280 {
		t.Errorf("明鉴耗蓝=%d，面板写 280（6381 × 灵兽等级70），必须一致", cost)
	}
	// 15 iMpPercent：754-280=474 → 63%
	wantPct := battlePct(754-280, 754)
	var gotPct int32 = -1
	for _, p := range g.Percents {
		if p.Target == summonID && p.Prop == "iMpPercent" {
			gotPct = p.Value
		}
	}
	if gotPct != wantPct {
		t.Errorf("iMpPercent=%d，期望 %d（与 280 扣蓝自洽）", gotPct, wantPct)
	}

	// ② 伤害：6381 的 `(#k(iAttack)+205)*0.8` × 攻击 3780 = 3188（面板数字）。
	var dmg int32
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value < 0 {
			dmg = -r.Value
		}
	}
	if dmg != 3188 {
		t.Errorf("明鉴伤害=%d，面板写 3188（(#k(iAttack)+205)*0.8，攻击3780），必须一致", dmg)
	}
}

// TestPetMingjianEmptyCellTarget 明鉴（6381–6385）顶层 target=null、只有
// 效果级 target=area/fanwei1；点敌方空位时不能落进单体严格校验报「目标寻址
// 失败」。真机日志 2026-12-16 18:53:48：6383 force=2 order=9（空位）被拒。
func TestPetMingjianEmptyCellTarget(t *testing.T) {
	const (
		uid      = uint32(100005)
		summonID = int32(10000501)
		enemyID  = int32(900001)
	)
	su := SummonInstance{
		SummonID: uint32(summonID), TypeID: 11011, Name: "刺灵",
		Grade: 70, Jingjie: 4,
		HP: 4075, MaxHP: 4075, MP: 754, MaxMP: 754,
		Att: 3780, Spe: 909, Def: 2501,
		Skills: []string{"6383", "6453"},
	}
	fs := newSoloBattleStateForTest(uid)
	hero := soloPlayerForTest(fs)
	hero.St = &PlayerState{UID: uid, SummonState: SummonState{Summons: []SummonInstance{su}}}
	// 敌人站在 order14（第 3 行第 4 列）；灵兽点空位 order9，十字范围含 8/4/10/14。
	fs.Enemies = []*FightEnemy{{ID: enemyID, HP: 50000, MaxHP: 50000, MP: 2500, MaxMP: 2500, Order: 14}}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(int32(uid), UnitHero, 1, 8)
	fs.Ctx.RegisterAt(summonID, UnitSummon, 1, 3)
	fs.Ctx.RegisterAt(enemyID, UnitEnemy, 2, 14)
	fs.Ctx.SetSummonGrade(summonID, int32(su.Grade))
	fs.Ctx.SetSource(fs)

	plans, err := actionHandlers["skill"].Resolve(fs.Ctx, FightCmd{
		OpID: summonID, Action: "skill", SkillID: "6383", Force: 2, Order: 9,
	})
	if err != nil {
		t.Fatalf("明鉴点空位不应被单体严格校验拒绝: %v", err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatalf("明鉴点空位应产出施法计划，实得 %+v", plans)
	}
	hit := false
	for _, g := range plans[0].Groups {
		for _, r := range g.Rows {
			if r.Kind == "hp" && r.Target == enemyID && r.Value < 0 {
				hit = true
			}
		}
	}
	if !hit {
		t.Fatalf("明鉴十字范围应命中 order14 的敌人，实得 %+v", plans[0].Groups)
	}
}

// TestPetSkillUsesOwnedTier 持有档权威：同一只灵兽持有 6385 时按 5 级算，
// 不再因为「等级 70 → 拉满」把 1 级的技能当 5 级用。
func TestPetSkillUsesOwnedTier(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.SetSummonGrade(77701, 70) // 等级远超 5，但取档与等级无关了
	for _, c := range []struct{ raw, want string }{
		{"6381", "6381"},
		{"6385", "6385"},
		{"6451", "6451"},
	} {
		if got := petSkillDataID(ctx, 77701, c.raw); got != c.want {
			t.Errorf("持有 %s 应取 %s，实得 %s", c.raw, c.want, got)
		}
	}
	// 数据缺口才兜底：族内没有的 6389 → 按等级 clamp 5 → 6385
	if got := petSkillDataID(ctx, 77701, "6389"); got != "6385" {
		t.Errorf("6389 缺档应按兜底取 6385，实得 %s", got)
	}
}
