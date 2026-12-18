package fs2server

// xk_163_test.go —— 八景宫太上系（163）保真守卫（2026-12-03）
//
// 断言全部以客户端权威表 info_skill_config.lua.dec 的 desc / bout_last / need /
// scope 为基准（不迎合旧实现），覆盖本轮落地的数据修复与引擎增强：
//   163010 相忘江湖（自耗血/回血/回蓝/元清散额外回血）
//   163020 玉枢（持续回血 HOT + 元清散状态）
//   163030 回魂丹（复活可选中尸体）
//   163040 元清散（范围回血 + 状态触发回血：施法/受击、每回合 3 次）
//   163060 太乙神针（元清散额外治疗段）
//   163070 太清散（目标+自身双回血）
//   163080 太上回阳（群体复活 + 自身全技能 CD + 本方太上回阳 CD）
//   163090 昭明散（范围显形 + 地伤）
//   163100 两仪散（驱散负面 + 回血；敌方正面驱散分支待拍板）
//   163110 长生散（吸收池 = 强地*3）

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

func bj163Data(t *testing.T) *skillpkg.SkillDataFile {
	t.Helper()
	return bjData(t)
}

// TestBJ163_XiangWangJiangHu 相忘江湖：消耗自己当前气血 30% + 目标回血 1.5 +
// 回蓝 0.5 + 元清散额外回血 1（per-level 公式 3 条）。
func TestBJ163_XiangWangJiangHu(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630101")
	if len(defs) != 3 {
		t.Fatalf("163010 应有 3 段效果（heal/restore_mp/条件 heal），实得 %d", len(defs))
	}
	if got := defs[0].Params["hp_cost_pct"]; got == nil {
		t.Errorf("163010 第一段 heal 应声明 hp_cost_pct（desc「消耗自己当前气血的30%%」）")
	}
	if typ := defs[1].Type; typ != "restore_mp" {
		t.Errorf("163010 第二段应为 restore_mp，实得 %s", typ)
	}
	if got := defs[2].Params["cond_state"]; got == nil {
		t.Errorf("163010 第三段 heal 应声明 cond_state=[元清散]（desc「如果目标处于元清散状态下」）")
	}
	if f := d.ByID["1630101"].Formulas; len(f) != 3 {
		t.Fatalf("1630101 应有 3 条 per-level 公式，实得 %v", f)
	}
}

// TestBJ163_YuShuHot 玉枢：持续回复（HOT heal_from_value）+ 元清散状态 turns=3。
func TestBJ163_YuShuHot(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630201")
	if len(defs) != 1 || defs[0].Type != "buff" {
		t.Fatalf("163020 应为单个 buff（元清散），实得 %+v", defs)
	}
	if !effBool(defs[0].Params, "heal_from_value") {
		t.Errorf("163020 元清散 buff 应声明 heal_from_value（desc「使目标持续回复气血」）")
	}
	if n, _ := effInt(defs[0].Params, "turns"); n != 3 {
		t.Errorf("163020 元清散持续回合应为 3（bout_last=3），实得 %d", n)
	}
}

// TestBJ163_HuiHunDanRevive 回魂丹：复活死亡单位并回血；目标须能选中尸体。
func TestBJ163_HuiHunDanRevive(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630301")
	if len(defs) != 1 || defs[0].Type != "revive" {
		t.Fatalf("163030 应为 revive，实得 %+v", defs)
	}
	spec := scopeTargetSpec(d.ByID["1630301"])
	if spec == nil || !spec.IncludeDead {
		t.Errorf("163030 目标应 include_dead（desc「复活死亡单位」），实得 %+v", spec)
	}
}

// TestBJ163_YuanQingSanTriggerHeal 元清散：范围回血 + 状态触发回血（施法/受击、
// 受击每回合最多 3 次）——数据契约 + 行为（受击 4 次只回 3 次）。
func TestBJ163_YuanQingSanTriggerHeal(t *testing.T) {
	// 用解析后的 defs（组级数字索引 → by_id per-level 公式字符串）。
	defs := bjResolvedDefs(t, "1630401")
	var buff *skillpkg.EffectDef
	for i := range defs {
		if defs[i].Type == "buff" {
			buff = &defs[i]
		}
	}
	if buff == nil {
		t.Fatalf("163040 缺元清散 buff，实得 %+v", defs)
	}
	if got, _ := effString(buff.Params, "on_cast_heal_formula"); got == "" {
		t.Errorf("元清散应声明 on_cast_heal_formula（desc「每次施放技能…会回复气血」）")
	}
	if got, _ := effString(buff.Params, "on_hit_heal_formula"); got == "" {
		t.Errorf("元清散应声明 on_hit_heal_formula（desc「或者受击会回复气血」）")
	}
	if n, _ := effInt(buff.Params, "on_hit_heal_max"); n != 3 {
		t.Errorf("元清散受击回血每回合上限应为 3（desc「每回合最多发动3次」），实得 %d", n)
	}

	// 行为：挂元清散 + 手动受击 4 次，受击回血每回合最多 3 次。
	_, sess, _ := bjCombatSession(t, 1630401)
	fs := sess.battle
	uid := int32(fs.primaryUID())
	enemy := fs.Enemies[0].ID
	st := &activeState{Key: "元清散", Turns: 3, Negative: false,
		Params: map[string]any{
			"on_hit_heal_formula": "100",
			"on_hit_heal_max":     float64(3),
		}}
	fs.Ctx.AddState(uid, st)
	g := &ActionGroup{}
	e := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{Caster: enemy, SkillID: "1110103"}}
	for i := 0; i < 4; i++ {
		e.emitDamage(uid, 100, true)
	}
	healRows := 0
	for _, r := range g.Rows {
		if r.Target == uid && r.Kind == "hp" && r.Value > 0 {
			healRows++
		}
	}
	if healRows != 3 {
		t.Errorf("元清散受击回血应每回合最多 3 次，实得 %d 次", healRows)
	}
}

// TestBJ163_TaiYiShenZhen 太乙神针：范围回血 + 元清散额外回血（cond_state）。
func TestBJ163_TaiYiShenZhen(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630601")
	if len(defs) != 2 || defs[0].Type != "heal" || defs[1].Type != "heal" {
		t.Fatalf("163060 应为两段 heal，实得 %+v", defs)
	}
	if got := defs[1].Params["cond_state"]; got == nil {
		t.Errorf("163060 第二段 heal 应声明 cond_state=[元清散]（desc「如果目标处于元清散状态下」）")
	}
}

// TestBJ163_TaiQingSan 太清散：友方目标回血 + 自己获得相同气血（第二段 target self）。
func TestBJ163_TaiQingSan(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630701")
	if len(defs) != 2 {
		t.Fatalf("163070 应为两段 heal，实得 %+v", defs)
	}
	spec := parseTargetSpec(mapOf(defs[1].Params["target"]))
	if spec == nil || spec.Side != "self" {
		t.Errorf("163070 第二段 heal 目标应为 self（desc「同时自己获得相同气血」），实得 %+v", spec)
	}
}

// TestBJ163_TaiShangHuiYang 太上回阳：群体复活 + 自身全技能 CD+1 + 本方所有人
// 太上回阳 CD（cd_set_group 8 回合）。
func TestBJ163_TaiShangHuiYang(t *testing.T) {
	d := bj163Data(t)
	defs := d.EffectDefsOf("1630801")
	types := map[string]bool{}
	for _, def := range defs {
		types[def.Type] = true
	}
	for _, want := range []string{"revive", "cd_up", "cd_set_group"} {
		if !types[want] {
			t.Errorf("163080 缺 %s 段（desc「复活所有己方死亡玩家 + 所有技能进入一回合冷却 + 本方所有人太上回阳进入冷却」）", want)
		}
	}
	spec := scopeTargetSpec(d.ByID["1630801"])
	if spec == nil || spec.Side != "ally" || spec.Selector != "all" {
		t.Errorf("163080 目标应为 ally/all（所有己方死亡玩家），实得 %+v", spec)
	}
}

// TestBJ163_ZhaoMingSan 昭明散：范围显形 + 地伤，客户端 scope=fanwei2。
func TestBJ163_ZhaoMingSan(t *testing.T) {
	d := bj163Data(t)
	spec := scopeTargetSpec(d.ByID["1630901"])
	if spec == nil || spec.Side != "enemy" || spec.Fanwei != "fanwei2" {
		t.Errorf("163090 目标应为 enemy/area/fanwei2，实得 %+v", spec)
	}
	types := map[string]bool{}
	for _, def := range d.EffectDefsOf("1630901") {
		types[def.Type] = true
	}
	if !types["reveal"] || !types["damage"] {
		t.Errorf("163090 应含 reveal+damage（desc「使隐身单位现身并受到地伤害」），实得 %v", types)
	}
}

// TestBJ163_LiangYiSan 两仪散：驱散负面 + 回血；敌方正面驱散/按驱散数递增
// 待拍板（desc 未给数值），此处守卫已落地部分。
func TestBJ163_LiangYiSan(t *testing.T) {
	d := bj163Data(t)
	types := map[string]bool{}
	for _, def := range d.EffectDefsOf("1631001") {
		types[def.Type] = true
	}
	if !types["purge"] || !types["heal"] {
		t.Errorf("163100 应含 purge+heal（desc「驱散己方负面状态并回复气血」），实得 %v", types)
	}
}

// TestBJ163_ChangShengSan 长生散：吸收池 = 强地*3，turns 对齐 bout_last=2。
func TestBJ163_ChangShengSan(t *testing.T) {
	defs := bjResolvedDefs(t, "1631101")
	if len(defs) != 1 || defs[0].Type != "shield" {
		t.Fatalf("163110 应为 shield，实得 %+v", defs)
	}
	if got, _ := effString(defs[0].Params, "formula"); got != "#k(iQiangdi)*3" {
		t.Errorf("163110 吸收上限公式应为 #k(iQiangdi)*3（desc「吸收伤害上限 强地*3」），实得 %q", got)
	}
	if n, _ := effInt(defs[0].Params, "turns"); n != 2 {
		t.Errorf("163110 turns 应为 2（bout_last=2），实得 %d", n)
	}
}
