package fs2server

// xk_132_audit_test.go —— 九黎圣巫系（组前缀 132）**行为级**守卫测试（独立审核）。
//
// 背景：上一轮报告 docs/圣巫132保真修复报告.md 与 tmp/sw_132/ 被用户判定不可信，
// 其断言不得采信。本文件完全从客户端权威表 desc
// （info_skill_config.lua.dec:30098-31021，132 系 42 条）独立推导期望值，
// 不参考 xk_132_test.go / xk_132_targets_test.go 的任何断言，也不迎合当前实现。
//
// 纪律：
//   - 走真实 session（fightSession + srv.Fight().StartFight）构造战斗上下文；
//   - 效果流走 runEffectDefs（LoadSkillData 真实 effect_defs + resolveEffectFormulas
//     逐级解析公式），不 mock 掉效果引擎关键路径；
//   - 不注入 __scope 掩盖问题（仅按 skillHandler 口径注入 __caster/__skillid，
//     这是真实环境本来就有的键）；
//   - 数值一律从 desc 公式推导：iqs=#k(iQiangshui)=100，代入各组公式。
//
// 站位（与 xk_132_test.go 脚手架同构，但只用真实 session）：
//   玩家（施法者）= fs.primaryUID()（UID 100002），order8（fightSelfOrder）
//   友方 77 / 78（灵兽 summon）            ，order9 / order10
//   敌方 fs.Enemies[0]（斩妖，299999）     ，order13
//
// 公式期望值（iqs=100）：
//   132010 水明决 (100+N)*0.6: N=111→127 / 340→264 / 982→649 / 2182→1369 / 3273→2024
//   132020 泥偶术 (100+N)*0.6: N=111→127（复活回血 + 持续回血 2 回合）
//   132030 雨泽咒 (100+N)*0.3: N=111→63（HOT 4 回合，每回合末跳血）
//   132040 清源咒 (100+N)/6:   N=111→35（回蓝 + 刷新 + 耗 1 灵魂）
//   132050 露华引 (100+N)*0.4: N=340→176（3×3 内 4 个血最低，4 回合，耗 1 灵魂）
//   132060 春冰咒 (100+N)*1..2: N=340→440..880（per_positive 0.2，吞噬增益提升）
//   132070 空灵决 (100+N):      N=340→440（清所有负面 + 回血）
//   132080 化魄：why_impl 标注阈值 10000 有效治疗 +1 灵魂、cap=10；本系复活 +1 灵魂
//   132090 圣巫: 耗 2 灵魂；清控清负面；3 个血最低回 100；无敌+圣巫 2 回合；+50% 治疗；
//              其余人圣巫技能 CD 8 回合（exclude_caster）；50 行 shengwu_wudi
//   132100 回魂咒: 复活数=灵魂数（1:1，cap10）；复活回 440；本方所有人 CD 5 回合；0 灵魂复活 1 个
//   132110 同袍: 3×3 护盾吸收上限 1465（(100+340)*3.33）；+1 灵魂；打爆全员雨泽咒；3 回合到期撤池

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
	"time"
)

// ---------- 脚手架：真实 session + 友方灵兽注册（仅构造，无断言） ----------

// auditSW132Setup 构造真实战斗 session（fightSession + srv.Fight().StartFight，zhanmo=true 单敌）。
// 注入水强度 iQiangshui=100（desc 公式 #k(iQiangshui)），注册友方灵兽 77/78（order9/10）。
// 玩家（施法者）留 10000/12800 血缺口，友方 77=6000/12800、78=100/12800（便于验证血量排序）。
func auditSW132Setup(t *testing.T, skills ...uint32) (*Server, *session, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	// 132 系属九黎（School=3）圣巫系（Depart=12）：被动（化魄 132080 等）按当前
	// 系过滤登记，未声明系别会被 skillsForDepart 剔掉。
	sess.actor.State.School = 3
	sess.actor.State.Depart = 12
	sess.actor.State.Skills = skills
	sess.actor.State.Attrs["iQiangshui"] = 100
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	fs := sess.battle
	soloPlayerForTest(fs).HP = 10000
	soloPlayerForTest(fs).MP = 6000 // 蓝留缺口：清源咒回蓝 (iqs+N)/6 有真实增量
	fs.Summons = map[int32]*SummonInstance{}
	fs.Summons[77] = &SummonInstance{SummonID: 77, Name: "友方A", TypeID: 1001,
		HP: 6000, MaxHP: 12800, MP: 6000, MaxMP: 6400, Att: 200, Spe: 100, Def: 100, QiangShui: 100}
	fs.Summons[78] = &SummonInstance{SummonID: 78, Name: "友方B", TypeID: 1002,
		HP: 100, MaxHP: 12800, MP: 6000, MaxMP: 6400, Att: 200, Spe: 100, Def: 100, QiangShui: 100}
	fs.Ctx.RegisterAt(77, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(78, UnitSummon, 1, 10)
	return srv, sess, fs
}

// auditSW132Run 用真实技能表跑真实效果流（LoadSkillData 组级 effect_defs +
// resolveEffectFormulas 逐级公式解析 → runEffectDefs），与 skillHandler 同构。
// env.Scope 按 skillHandler 口径注入（施法者属性 + iGrade + __caster/__skillid）。
func auditSW132Run(t *testing.T, fs *BattleState, skillID string, order int32) (*ActionGroup, error) {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	info := data.ByID[skillID]
	if info == nil {
		t.Fatalf("by_id 缺 %s", skillID)
	}
	defs := data.EffectDefsOf(skillID)
	if len(defs) == 0 {
		t.Fatalf("%s 无效果声明（审核表缺 effect_defs）", skillID)
	}
	defs, err = skillpkg.ResolveEffectFormulas(defs, info.Formulas)
	if err != nil {
		t.Fatalf("解析 %s 公式索引: %v", skillID, err)
	}
	caster := int32(fs.primaryUID())
	attrs, ok := fs.Ctx.AttrsOf(caster)
	if !ok {
		t.Fatalf("施法者 %d 无属性表", caster)
	}
	scope := make(map[string]uint64, len(attrs)+3)
	for k, v := range attrs {
		scope[k] = v
	}
	scope["iGrade"] = uint64(info.Grade)
	scope["__caster"] = uint64(caster)
	if sid, err := strconv.ParseUint(skillID, 10, 64); err == nil {
		scope["__skillid"] = sid
	}
	env := &EffectEnv{Caster: caster, SkillID: skillID, Scope: scope,
		CmdForce: 1, CmdOrder: order, GroupSpec: scopeTargetSpec(info)}
	g := &ActionGroup{}
	err = runEffectDefs(fs.Ctx, g, defs, env)
	return g, err
}

// auditSW132Apply 模拟 skillHandler 的数值落库（castPlan → applyPlan）：把效果流产出
// 的 hp/mp 行写回 BattleState（玩家/灵兽/敌方），与真实结算引擎同一函数。
func auditSW132Apply(fs *BattleState, g *ActionGroup) {
	applyPlan(fs, &CastPlan{Groups: []ActionGroup{*g}})
}

// auditSW132Engine 独立引擎句柄（吸收池/单效果原语验证用），环境与 run 同构。
func auditSW132Engine(t *testing.T, fs *BattleState, skillID string) *engine {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	info := data.ByID[skillID]
	caster := int32(fs.primaryUID())
	attrs, _ := fs.Ctx.AttrsOf(caster)
	scope := make(map[string]uint64, len(attrs)+3)
	for k, v := range attrs {
		scope[k] = v
	}
	scope["iGrade"] = uint64(info.Grade)
	scope["__caster"] = uint64(caster)
	if sid, err := strconv.ParseUint(skillID, 10, 64); err == nil {
		scope["__skillid"] = sid
	}
	return &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: caster, SkillID: skillID,
		Scope: scope, CmdForce: 1, CmdOrder: fightSelfOrder, GroupSpec: scopeTargetSpec(info)}}
}

// auditHealOf 取某目标第一条正治疗行（未命中返回 -1）。
func auditHealOf(g *ActionGroup, target int32) int32 {
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Target == target && r.Value > 0 {
			return r.Value
		}
	}
	return -1
}

// auditFindLinger 按 (target,key) 找挂账效果。
func auditFindLinger(ctx *TurnCtx, target int32, key string) *LingerTick {
	for i := range ctx.Lingers {
		if ctx.Lingers[i].Target == target && ctx.Lingers[i].Key == key {
			return &ctx.Lingers[i]
		}
	}
	return nil
}

// auditHpTargets 按产出顺序列出正治疗目标（Kind=hp && Value>0）。
func auditHpTargets(g *ActionGroup) []int32 {
	out := []int32{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value > 0 {
			out = append(out, r.Target)
		}
	}
	return out
}

// ---------- 1. 132010 水明决 ----------

// 水明决：为己方 4 个血量最少单位回复 (iqs+N)*0.6。友方只有 3 个（玩家+77+78），
// 全部入选；每目标治疗量按等级公式；点选目标（玩家）占首席。
func TestAuditSW132Shuimingjue(t *testing.T) {
	cases := []struct {
		sid  string
		want int32
	}{
		{"1320101", 127}, {"1320102", 264}, {"1320103", 649}, {"1320104", 1369}, {"1320105", 2024},
	}
	for _, c := range cases {
		_, _, fs := auditSW132Setup(t, 1320101)
		g, err := auditSW132Run(t, fs, c.sid, fightSelfOrder)
		if err != nil {
			t.Errorf("%s 效果流失败: %v", c.sid, err)
			continue
		}
		targets := auditHpTargets(g)
		if len(targets) != 3 {
			t.Errorf("%s 治疗目标数=%d，期望 3（友方全员）；实际 %v", c.sid, len(targets), targets)
			continue
		}
		for i, id := range targets {
			got := auditHealOf(g, id)
			if got != c.want {
				t.Errorf("%s 目标 %d(%d) 治疗=%d，期望 %d（desc 公式 (100+N)*0.6）", c.sid, i, id, got, c.want)
			}
		}
		// 点选目标（玩家 order8）占首席；其余按血量百分比升序（78 最低 → 77 次低）。
		if targets[0] != int32(fs.primaryUID()) {
			t.Errorf("%s 首目标=%d，期望点选玩家 %d（include_selected 占席）", c.sid, targets[0], int32(fs.primaryUID()))
		}
		wantOrder := []int32{int32(fs.primaryUID()), 78, 77}
		for i := range wantOrder {
			if targets[i] != wantOrder[i] {
				t.Errorf("%s 目标顺序 %v，期望 %v（血量升序+点选占席）", c.sid, targets, wantOrder)
				break
			}
		}
	}
}

// ---------- 2. 132020 泥偶术 ----------

// 泥偶术：复活一个已死单位并给持续回血 (iqs+N)*0.6 效果 2 回合；只复活尸体。
func TestAuditSW132Nidou(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320801)
	caster := int32(fs.primaryUID())
	fs.Summons[77].HP = 0 // 尸体

	g, err := auditSW132Run(t, fs, "1320201", 9)
	if err != nil {
		t.Fatalf("1320201 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 复活回血 127（(100+111)*0.6=126.6→127）。
	if got := auditHealOf(g, 77); got != 127 {
		t.Errorf("复活回血=%d，期望 127", got)
	}
	// 51,die 清死亡图标。
	dieClear := false
	for _, a := range g.Addons {
		if a.Target == 77 && a.Key == "die" && a.Clear {
			dieClear = true
		}
	}
	if !dieClear {
		t.Errorf("复活未发 51,die 清死亡图标")
	}
	// 复活后 hp>0（applyPlan 落库）。
	if fs.Summons[77].HP != 127 {
		t.Errorf("复活后 77.HP=%d，期望 127", fs.Summons[77].HP)
	}
	// 持续回血 2 回合：状态 + Linger(Heal, Rounds=2)。
	if st := fs.Ctx.FindState(77, "泥偶术"); st == nil || st.Turns != 2 {
		t.Errorf("复活单位应挂 泥偶术 状态 Turns=2，实得 %+v", st)
	}
	lt := auditFindLinger(fs.Ctx, 77, "泥偶术")
	if lt == nil || lt.Rounds != 2 || !lt.Heal {
		t.Fatalf("应登记 泥偶术 HOT Rounds=2 Heal=true，实得 %+v", lt)
	}
	// 每回合末跳血 127，2 跳后到期清状态。
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if fs.Summons[77].HP != 254 {
		t.Errorf("第 1 跳后 77.HP=%d，期望 254（127+127）", fs.Summons[77].HP)
	}
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if fs.Summons[77].HP != 381 {
		t.Errorf("第 2 跳后 77.HP=%d，期望 381", fs.Summons[77].HP)
	}
	if fs.Ctx.FindState(77, "泥偶术") != nil {
		t.Errorf("2 回合后 泥偶术 状态未到期清除")
	}

	// 只复活尸体：点选活单位（78，hp=100>0）→ revive 不应产治疗行。
	_, _, fs2 := auditSW132Setup(t, 1320801)
	g2, err := auditSW132Run(t, fs2, "1320201", 10)
	if err != nil {
		t.Fatalf("1320201(活体) 效果流失败: %v", err)
	}
	if got := auditHealOf(g2, 78); got != -1 {
		t.Errorf("点选活单位 78 不应复活（只复活尸体），实得治疗 %d", got)
	}
	_ = caster
}

// ---------- 3. 132030 雨泽咒 ----------

// 雨泽咒：十字 5 格内目标获得每回合回血 (iqs+N)*0.3=63 的 HOT，持续 4 回合，
// 施放当回合即时跳 1 次，随后每回合末跳血。
func TestAuditSW132Yuze(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320301)
	caster := int32(fs.primaryUID())

	g, err := auditSW132Run(t, fs, "1320301", fightSelfOrder)
	if err != nil {
		t.Fatalf("1320301 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 十字 5 格以玩家为心：友方 77(1,3) 在十字内、78(1,4) 在十字外。
	for _, id := range []int32{caster, 77} {
		if st := fs.Ctx.FindState(id, "雨泽咒"); st == nil || st.Turns != 4 {
			t.Errorf("目标 %d 应挂 雨泽咒 Turns=4，实得 %+v", id, st)
		}
		lt := auditFindLinger(fs.Ctx, id, "雨泽咒")
		if lt == nil || lt.Rounds != 4 || !lt.Heal {
			t.Errorf("目标 %d 应登记 雨泽咒 HOT Rounds=4，实得 %+v", id, lt)
		}
	}
	if fs.Ctx.FindState(78, "雨泽咒") != nil {
		t.Errorf("十字外 78 不应获 雨泽咒")
	}
	// 施放即时跳血 63。
	if got := auditHealOf(g, 77); got != 63 {
		t.Errorf("施放即时跳血(77)=%d，期望 63", got)
	}
	// 每回合末跳血 63（第一跳后 77.HP = 6000 + 63(即时) + 63(tick)）。
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if fs.Summons[77].HP != 6000+63+63 {
		t.Errorf("第 1 回合末 77.HP=%d，期望 %d", fs.Summons[77].HP, 6000+63+63)
	}
}

// ---------- 4. 132040 清源咒 ----------

// 清源咒：范围目标回蓝 (iqs+N)/6=35，刷新目标身上雨泽咒/露华引到 4 回合，耗 1 灵魂；
// 灵魂不足时施放被拒（spend 前置不足返回 error）。
func TestAuditSW132Qingyuan(t *testing.T) {
	_, _, fs := auditSW132Setup(t, 1320401)
	caster := int32(fs.primaryUID())
	fs.Ctx.AddResource(caster, "soul", 1)
	// 预置 77 身上雨泽咒只剩 1 回合。
	fs.Ctx.AddState(77, &activeState{Key: "雨泽咒", Turns: 1})
	fs.Ctx.AddLinger(LingerTick{Target: 77, Key: "雨泽咒", Rounds: 1, Heal: true,
		Formula: "(#k(iQiangshui)+111)*0.3", Scope: map[string]uint64{"iQiangshui": 100}})

	g, err := auditSW132Run(t, fs, "1320401", fightSelfOrder)
	if err != nil {
		t.Fatalf("1320401 效果流失败: %v", err)
	}
	// 耗 1 灵魂。
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 0 {
		t.Errorf("清源咒后灵魂=%d，期望 0（耗 1）", got)
	}
	// 回蓝 35/目标（范围 3×5 内玩家+77+78）。
	mpRows := 0
	for _, r := range g.Rows {
		if r.Kind == "mp" && r.Value > 0 {
			if r.Value != 35 {
				t.Errorf("回蓝=%d，期望 35", r.Value)
			}
			mpRows++
		}
	}
	if mpRows != 3 {
		t.Errorf("回蓝目标数=%d，期望 3（玩家+77+78）", mpRows)
	}
	// 刷新 77 的雨泽咒到 4 回合（状态 + Linger 同步）。
	if st := fs.Ctx.FindState(77, "雨泽咒"); st == nil || st.Turns != 4 {
		t.Errorf("77 雨泽咒 Turns=%v，期望刷新为 4", st)
	}
	if lt := auditFindLinger(fs.Ctx, 77, "雨泽咒"); lt == nil || lt.Rounds != 4 {
		t.Errorf("77 雨泽咒 Linger.Rounds=%v，期望 4（HOT 提前停跳修复）", lt)
	}
	// 露华引刷新：预置 77 露华引剩 1 回合 → 应刷到 4。
	fs.Ctx.AddState(77, &activeState{Key: "露华引", Turns: 1})
	fs.Ctx.AddLinger(LingerTick{Target: 77, Key: "露华引", Rounds: 1, Heal: true,
		Formula: "(#k(iQiangshui)+340)*0.4", Scope: map[string]uint64{"iQiangshui": 100}})
	fs.Ctx.AddResource(caster, "soul", 1) // 再补 1 灵魂
	if _, err := auditSW132Run(t, fs, "1320401", fightSelfOrder); err != nil {
		t.Fatalf("1320401 二跑失败: %v", err)
	}
	if st := fs.Ctx.FindState(77, "露华引"); st == nil || st.Turns != 4 {
		t.Errorf("77 露华引 Turns=%v，期望刷新为 4", st)
	}

	// 灵魂不足：soul=0 → spend 拒绝，整条效果流返回 error。
	_, _, fs2 := auditSW132Setup(t, 1320401)
	if _, err := auditSW132Run(t, fs2, "1320401", fightSelfOrder); err == nil {
		t.Errorf("0 灵魂清源咒应被拒（spend 前置不足），实得无 error")
	}
}

// ---------- 5. 132050 露华引 ----------

// 露华引：3×3 范围内血量最低 4 个获得持续回血 (iqs+N)*0.4=176 4 回合 + 耗 1 灵魂；
// 范围外全场血量最低者不得入选（78 在 3×3 外且全场最低）。
func TestAuditSW132Luhuayin(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320501)
	caster := int32(fs.primaryUID())
	fs.Ctx.AddResource(caster, "soul", 1)

	g, err := auditSW132Run(t, fs, "1320501", fightSelfOrder)
	if err != nil {
		t.Fatalf("1320501 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 耗 1 灵魂。
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 0 {
		t.Errorf("露华引后灵魂=%d，期望 0", got)
	}
	// 范围外全场最低的 78 不入选；3×3 内 玩家+77 入选（77 血更低排序在前）。
	if fs.Ctx.FindState(78, "露华引") != nil {
		t.Errorf("范围外血量最低的 78 不应入选露华引")
	}
	if fs.Ctx.FindState(77, "露华引") == nil || fs.Ctx.FindState(caster, "露华引") == nil {
		t.Errorf("3×3 内 玩家+77 应获露华引")
	}
	// 排序：77(46.9%) < 玩家(78.1%)，HOT 挂载顺序 77 在前。
	first := int32(-1)
	for _, a := range g.Addons {
		if a.Key == "luhuayin" && a.Target == 77 && !a.Clear {
			first = 77
			break
		}
		if a.Key == "luhuayin" && a.Target == int32(fs.primaryUID()) && !a.Clear {
			first = int32(fs.primaryUID())
			break
		}
	}
	if first != 77 {
		t.Errorf("露华引首目标=%d，期望 77（3×3 内血量最低排序）", first)
	}
	// 施放即时跳血 176。
	if got := auditHealOf(g, 77); got != 176 {
		t.Errorf("露华引即时跳血(77)=%d，期望 176", got)
	}
	// 每回合末跳血 176。
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if fs.Summons[77].HP != 6000+176+176 {
		t.Errorf("第 1 回合末 77.HP=%d，期望 %d", fs.Summons[77].HP, 6000+176+176)
	}
}

// ---------- 6. 132060 春冰咒 ----------

// 春冰咒：相邻十字 5 格回复 (iqs+N)*1=440 基础，吞噬目标增益提升回复量（per_positive
// 0.2，上限 (iqs+N)*2=880）；清除目标所有增益。
func TestAuditSW132Chunbing(t *testing.T) {
	for _, n := range []int{0, 1, 5, 6} {
		_, _, fs := auditSW132Setup(t, 1320601)
		for i := 0; i < n; i++ {
			fs.Ctx.AddState(77, &activeState{Key: fmt.Sprintf("增益%d", i), Negative: false})
		}
		g, err := auditSW132Run(t, fs, "1320601", fightSelfOrder)
		if err != nil {
			t.Fatalf("1320601(n=%d) 效果流失败: %v", n, err)
		}
		// desc 上限 (iqs+N)*2=880；per_positive=0.2 每增益 +20%。
		want := int32(440 * (100 + 20*n) / 100)
		if want > 880 {
			want = 880
		}
		got := auditHealOf(g, 77)
		if got != want {
			t.Errorf("n=%d 增益 77治疗=%d，期望 %d（desc 区间 440..880，per_positive 0.2）", n, got, want)
		}
		// 吞噬清除目标所有增益。
		if fs.Ctx.FindState(77, "增益0") != nil {
			t.Errorf("n=%d 春冰咒未吞噬清除 77 的增益状态", n)
		}
	}
}

// ---------- 7. 132070 空灵决 ----------

// 空灵决：清除目标所有负面状态并回复 (iqs+N)=440；正面状态不受影响。
func TestAuditSW132Kongling(t *testing.T) {
	_, _, fs := auditSW132Setup(t, 1320701)
	fs.Ctx.AddState(77, &activeState{Key: "毒箭", Negative: true})
	fs.Ctx.AddState(77, &activeState{Key: "封印", Negative: true, Traits: []string{"cannot_act"}})
	fs.Ctx.AddState(77, &activeState{Key: "增益测试", Negative: false})

	g, err := auditSW132Run(t, fs, "1320701", 9)
	if err != nil {
		t.Fatalf("1320701 效果流失败: %v", err)
	}
	// 清除所有负面，保留正面。
	if fs.Ctx.FindState(77, "毒箭") != nil {
		t.Errorf("空灵决未清除 77 的 毒箭 负面状态")
	}
	if fs.Ctx.FindState(77, "封印") != nil {
		t.Errorf("空灵决未清除 77 的 封印 负面状态")
	}
	if fs.Ctx.FindState(77, "增益测试") == nil {
		t.Errorf("空灵决误清正面状态（增益测试）")
	}
	// 回复 440。
	if got := auditHealOf(g, 77); got != 440 {
		t.Errorf("空灵决回复=%d，期望 440", got)
	}
}

// ---------- 8. 132080 化魄 ----------

// 化魄（被动）：本系技能复活 +1 灵魂；有效治疗每满 10000（why_impl 标注阈值）+1 灵魂，
// cap=10；有效治疗按实际落血量（满血 0、缺口钳制）。
func TestAuditSW132Huapo(t *testing.T) {
	// a) 本系技能（132020）复活尸体 → +1 灵魂。
	srv, sess, fs := auditSW132Setup(t, 1320801)
	caster := int32(fs.primaryUID())
	fs.Summons[77].HP = 0
	if _, err := auditSW132Run(t, fs, "1320201", 9); err != nil {
		t.Fatalf("1320201 效果流失败: %v", err)
	}
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 1 {
		t.Errorf("本系复活应 +1 灵魂，实得 %d", got)
	}
	_ = srv
	_ = sess

	// b) 有效治疗累计：阈值 10000（why_impl 标注），cap=10。
	srv2, sess2, fs2 := auditSW132Setup(t, 1320801)
	c2 := int32(fs2.primaryUID())
	if cap := fs2.Ctx.ResourceCap(c2, "soul"); cap != 10 {
		t.Errorf("化魄应登记 soul cap=10（why_impl 标注），实得 %d", cap)
	}
	fs2.Ctx.AddHealAcc(c2, 12000)
	srv2.Fight().settleHealAcc(sess2, mustFightTables(t))
	if got := fs2.Ctx.ResourceOf(c2, "soul"); got != 1 {
		t.Errorf("12000 有效治疗应结算 +1 灵魂，实得 %d", got)
	}
	fs2.Ctx.AddHealAcc(c2, 25000)
	srv2.Fight().settleHealAcc(sess2, mustFightTables(t))
	if got := fs2.Ctx.ResourceOf(c2, "soul"); got != 3 {
		t.Errorf("25000 应整数除法结算 +2（1→3），实得 %d", got)
	}
	// cap 满：不再入账。
	fs2.Ctx.AddResource(c2, "soul", 7) // 3 → 10（cap）
	fs2.Ctx.AddHealAcc(c2, 10000)
	srv2.Fight().settleHealAcc(sess2, mustFightTables(t))
	if got := fs2.Ctx.ResourceOf(c2, "soul"); got != 10 {
		t.Errorf("soul cap=10 时不应再入账，实得 %d", got)
	}

	// c) 有效治疗口径：满血目标 0 入账；缺口 100 时 heal 6000 只按 100 计。
	srv3, sess3, fs3 := auditSW132Setup(t, 1320801)
	c3 := int32(fs3.primaryUID())
	// 满血目标 78（hp=maxHP=12800）：heal 100 全溢出。
	fs3.Summons[78].HP = 12800
	auditSW132Apply(fs3, &ActionGroup{}) // 触发一次 applyPlan 无行
	g1 := &ActionGroup{}
	e1 := auditSW132Engine(t, fs3, "1320901")
	_ = e1 // 占位：用 runEffectDefs 构造 heal 效果
	_ = g1
	if err := runEffectDefs(fs3.Ctx, g1, []Effect{{Type: "heal", Params: map[string]any{
		"formula": "100",
		"target":  map[string]any{"side": "ally", "selector": "single"},
	}}}, &EffectEnv{Caster: c3, SkillID: "1320901", Scope: map[string]uint64{"iQiangshui": 100, "__caster": uint64(c3)},
		CmdForce: 1, CmdOrder: 10}); err != nil {
		t.Fatalf("满血 heal 效果流失败: %v", err)
	}
	if acc := fs3.Ctx.TakeHealAcc(c3); acc != 0 {
		t.Errorf("满血目标有效治疗应 0，实得 %d", acc)
	}
	// 缺口 100：77 hp=12700（12800-100），heal 6000 → 有效 100。
	fs3.Summons[77].HP = 12700
	g2 := &ActionGroup{}
	if err := runEffectDefs(fs3.Ctx, g2, []Effect{{Type: "heal", Params: map[string]any{
		"formula": "6000",
		"target":  map[string]any{"side": "ally", "selector": "single"},
	}}}, &EffectEnv{Caster: c3, SkillID: "1320901", Scope: map[string]uint64{"iQiangshui": 100, "__caster": uint64(c3)},
		CmdForce: 1, CmdOrder: 9}); err != nil {
		t.Fatalf("缺口 heal 效果流失败: %v", err)
	}
	if acc := fs3.Ctx.TakeHealAcc(c3); acc != 100 {
		t.Errorf("缺口 100 时有效治疗应 100（按实际落血量），实得 %d", acc)
	}
	_ = srv3
	_ = sess3
}

// ---------- 9. 132090 圣巫 ----------

// 圣巫：耗 2 灵魂；清控+清负面；场上血最低 3 单位回 iQiangshui=100（圣巫形态 ×1.5=150）；
// 自身变圣巫形态+无敌 2 回合；该形态治疗 +50%（即时 + HOT）；本方其余人圣巫技能进 CD 8
// 回合（exclude_caster）；50 行发 shengwu_wudi 而非通用 wudi；服务端状态键保持"无敌"。
func TestAuditSW132Shengwu(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320901)
	caster := int32(fs.primaryUID())
	fs.Ctx.AddResource(caster, "soul", 2)
	fs.Ctx.AddState(caster, &activeState{Key: "毒箭", Negative: true})
	fs.Ctx.AddState(caster, &activeState{Key: "封印", Negative: true, Traits: []string{"cannot_act"}})

	g, err := auditSW132Run(t, fs, "1320901", fightSelfOrder)
	if err != nil {
		t.Fatalf("1320901 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 耗 2 灵魂。
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 0 {
		t.Errorf("圣巫后灵魂=%d，期望 0（耗 2）", got)
	}
	// 清控 + 清负面。
	if fs.Ctx.FindState(caster, "毒箭") != nil {
		t.Errorf("圣巫未清除自身 毒箭 负面")
	}
	if fs.Ctx.FindState(caster, "封印") != nil {
		t.Errorf("圣巫未清除自身 封印 控制")
	}
	// 圣巫形态 + 无敌各 2 回合，挂施法者自身。
	if st := fs.Ctx.FindState(caster, "圣巫"); st == nil || st.Turns != 2 {
		t.Errorf("圣巫形态 Turns=%v，期望 2", st)
	}
	if st := fs.Ctx.FindState(caster, "无敌"); st == nil || st.Turns != 2 {
		t.Errorf("无敌 Turns=%v，期望 2（服务端状态键=无敌）", st)
	}
	// 50 行 shengwu_wudi（非通用 wudi）。
	wudiFound := false
	genericWudi := false
	for _, a := range g.Addons {
		if a.Target == caster && a.Key == "shengwu_wudi" && !a.Clear {
			wudiFound = true
		}
		if a.Key == "wudi" {
			genericWudi = true
		}
	}
	if !wudiFound {
		t.Errorf("无敌状态未发 50,shengwu_wudi（应映射圣巫专属键）")
	}
	if genericWudi {
		t.Errorf("无敌状态误发通用 wudi 键（应 shengwu_wudi）")
	}
	// 治疗 3 个血最低单位：base 100 × 圣巫形态 1.5 = 150。
	healed := 0
	for _, id := range []int32{int32(fs.primaryUID()), 77, 78} {
		if got := auditHealOf(g, id); got != 150 {
			t.Errorf("血最低目标 %d 治疗=%d，期望 150（100×1.5，圣巫+50%%）", id, got)
		} else {
			healed++
		}
	}
	if healed != 3 {
		t.Errorf("圣巫应治疗 3 个血最低单位，实得 %d", healed)
	}
	// 本方其余人圣巫技能进 CD 8 回合（exclude_caster）。
	for _, id := range []int32{77, 78} {
		if left, ok := fs.Ctx.CDLeft(id, "1320901"); !ok || left != 8 {
			t.Errorf("队友 %d 圣巫技能 CD=(%d,%v)，期望 (8,true)", id, left, ok)
		}
	}
	if _, ok := fs.Ctx.CDLeft(caster, "1320901"); ok {
		t.Errorf("exclude_caster=true 时施法者自身不应进圣巫 CD")
	}
	// HOT +50%（按 Owner=施法者圣巫形态）：露华引 176×1.5=264。
	fs.Ctx.AddLinger(LingerTick{Target: 77, Key: "露华引", Rounds: 2, Heal: true,
		Formula: "(#k(iQiangshui)+340)*0.4", Owner: caster,
		Scope: map[string]uint64{"iQiangshui": 100, "__caster": uint64(caster)}})
	before := fs.Summons[77].HP // 6150（6000+150 即时治疗）
	srv.Fight().tickLingers(sess, mustFightTables(t))
	if fs.Summons[77].HP != before+264 {
		t.Errorf("圣巫形态 HOT 跳血=%d（%d→%d），期望 264（176×1.5）", fs.Summons[77].HP-before, before, fs.Summons[77].HP)
	}
}

// ---------- 10. 132100 回魂咒 ----------

// 回魂咒：耗所有灵魂；复活数=灵魂数（1:1，cap10）；复活恢复 (iqs+N)=440；本方所有人
// 回魂咒进 CD 5 回合（含施法者）；0 灵魂按数据口径（count_resource min=1 → 复活 1 个，
// 不扣资源）。
func TestAuditSW132Huihun(t *testing.T) {
	_, _, fs := auditSW132Setup(t, 1321001)
	caster := int32(fs.primaryUID())
	fs.Summons[77].HP = 0
	fs.Summons[78].HP = 0
	fs.Ctx.AddResource(caster, "soul", 3)

	g, err := auditSW132Run(t, fs, "1321001", fightSelfOrder)
	if err != nil {
		t.Fatalf("1321001 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 3 灵魂：复活数 = min(灵魂数, 尸体数) = 2（只有 77/78 两具尸体），各回 440。
	if fs.Summons[77].HP != 440 {
		t.Errorf("77 复活后 HP=%d，期望 440", fs.Summons[77].HP)
	}
	if fs.Summons[78].HP != 440 {
		t.Errorf("78 复活后 HP=%d，期望 440", fs.Summons[78].HP)
	}
	// 耗所有灵魂（3→0）。
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 0 {
		t.Errorf("回魂咒后灵魂=%d，期望 0（耗全部）", got)
	}
	// 本方所有人回魂咒进 CD 5 回合（含施法者）——desc「使用后本方所有人回魂咒技能进入冷却」。
	for _, id := range []int32{caster, 77, 78} {
		if left, ok := fs.Ctx.CDLeft(id, "1321001"); !ok || left != 5 {
			t.Errorf("回魂咒后 %d CD=(%d,%v)，期望 5（本方所有人，含施法者）", id, left, ok)
		}
	}

	// 0 灵魂：数据口径 count_resource min=1 → 恰好复活 1 个（77），不扣资源。
	_, _, fs2 := auditSW132Setup(t, 1321001)
	c2 := int32(fs2.primaryUID())
	fs2.Summons[77].HP = 0
	fs2.Summons[78].HP = 0
	g2, err := auditSW132Run(t, fs2, "1321001", fightSelfOrder)
	if err != nil {
		t.Fatalf("1321001(0魂) 效果流失败: %v", err)
	}
	auditSW132Apply(fs2, g2)
	if fs2.Summons[77].HP != 440 {
		t.Errorf("0 灵魂应复活 1 个（77），HP=%d，期望 440", fs2.Summons[77].HP)
	}
	if fs2.Summons[78].HP != 0 {
		t.Errorf("0 灵魂只复活 1 个，78 不应被复活（HP=%d）", fs2.Summons[78].HP)
	}
	if got := fs2.Ctx.ResourceOf(c2, "soul"); got != 0 {
		t.Errorf("0 灵魂施放不得扣资源，实得 %d", got)
	}
}

// ---------- 11. 132110 同袍 ----------

// 同袍：3×3 护盾吸收覆盖范围内所有伤害，上限 (iqs+N)*3.33=1465；施放后 +1 灵魂；
// 盾被打爆时盾内全员获雨泽咒；3 回合到期静默撤池不触发雨泽咒；非中心成员挨打也吸收。
func TestAuditSW132Tongpao(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320301, 1321101)
	caster := int32(fs.primaryUID())

	g, err := auditSW132Run(t, fs, "1321101", fightSelfOrder)
	if err != nil {
		t.Fatalf("1321101 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)

	// 护盾池：3×3 内玩家+77（78 在矩形外），Amount=1465。
	pool := fs.Ctx.ShieldPool("同袍")
	if pool == nil {
		t.Fatalf("同袍护盾池未建立")
	}
	if pool.Amount != 1465 {
		t.Errorf("同袍护盾吸收上限=%d，期望 1465（(100+340)*3.33）", pool.Amount)
	}
	if !pool.Members[caster] || !pool.Members[77] {
		t.Errorf("同袍池应覆盖 玩家+77，实得 %v", pool.Members)
	}
	if pool.Members[78] {
		t.Errorf("同袍池不应覆盖 3×3 外的 78")
	}
	// 中心（玩家）挂状态发 50 行，非中心 77 不挂。
	if fs.Ctx.FindState(caster, "同袍") == nil {
		t.Errorf("中心玩家应挂 同袍 状态")
	}
	if fs.Ctx.FindState(77, "同袍") != nil {
		t.Errorf("非中心 77 不应挂 同袍 状态（shared 只画一个罩子）")
	}
	// 施放后 +1 灵魂。
	if got := fs.Ctx.ResourceOf(caster, "soul"); got != 1 {
		t.Errorf("同袍施放应 +1 灵魂，实得 %d", got)
	}
	// 非中心成员（77）挨打也走同一池。
	e := auditSW132Engine(t, fs, "1321101")
	if left := e.absorbAndReduce(77, 400, false); left != 0 {
		t.Errorf("非中心 77 受 400 伤害未被池吸收，剩余 %d", left)
	}
	if pool.Amount != 1065 {
		t.Errorf("吸收 400 后池余量=%d，期望 1065", pool.Amount)
	}
	// 打爆：吸剩余 1065 → 池移除，盾内全员获雨泽咒。
	e.absorbAndReduce(77, 1065, false)
	if fs.Ctx.ShieldPool("同袍") != nil {
		t.Errorf("池打爆后未移除")
	}
	// 盾破雨泽咒 HOT：每回合回血应遵循雨泽咒技能公式 (iqs+111)*0.3=63。
	lt := auditFindLinger(fs.Ctx, 77, "雨泽咒")
	if lt == nil {
		t.Errorf("盾破后 77 未获雨泽咒 HOT")
	} else {
		before := fs.Summons[77].HP // 6000（未被治疗）
		srv.Fight().tickLingers(sess, mustFightTables(t))
		got := fs.Summons[77].HP - before
		if got != 63 {
			t.Errorf("盾破雨泽咒每跳=%d，期望 63（雨泽咒公式 (100+111)*0.3），实得 %d（可能误用同袍公式）", got, got)
		}
	}

	// 3 回合到期静默撤池（不触发雨泽咒）。
	srv2, sess2, fs2 := auditSW132Setup(t, 1320301, 1321101)
	c2 := int32(fs2.primaryUID())
	g2, err := auditSW132Run(t, fs2, "1321101", fightSelfOrder)
	if err != nil {
		t.Fatalf("1321101(到期) 效果流失败: %v", err)
	}
	auditSW132Apply(fs2, g2)
	if fs2.Ctx.ShieldPool("同袍") == nil {
		t.Fatalf("到期测试前池应存在")
	}
	for i := 0; i < 3; i++ {
		srv2.Fight().tickLingers(sess2, mustFightTables(t))
	}
	if fs2.Ctx.ShieldPool("同袍") != nil {
		t.Errorf("3 回合到期后同袍池未撤（仍在吸收）")
	}
	if fs2.Ctx.FindState(c2, "同袍") != nil {
		t.Errorf("到期后中心状态未清")
	}
	if lt := auditFindLinger(fs2.Ctx, c2, "雨泽咒"); lt != nil {
		t.Errorf("到期撤池不得触发雨泽咒（desc：没打爆不给）")
	}
	_ = sess
}
