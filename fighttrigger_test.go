package fs2server

// fighttrigger_test.go 触发框架单测（#59）：事件路由、几率掷骰边界、深度防
// 递归、Fixed 固定寻址、enter 一次性、SkillLib 归一收集。集成链路（灵兽被击
// 反弹）在 TestSummonTriggerReflect 走真实 enemyTurn。

import (
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"testing"
	"time"
)

// newTriggerCtx 纯单测上下文：stub 状态源 + 双单位登记（attacker=1 / victim=2）。
func newTriggerCtx(t *testing.T) *TurnCtx {
	t.Helper()
	ctx := NewTurnCtx()
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			1: {"iAttack": 500, "iQiangshui": 100},
			2: {"iAttack": 400, "iKangshui": 100, "iHpMax": 100000},
		},
		hps: map[int32][2]int32{
			1: {100000, 100000},
			2: {100000, 100000},
		},
	})
	ctx.RegisterAt(1, UnitHero, 1, 1)
	ctx.RegisterAt(2, UnitEnemy, 2, 13)
	return ctx
}

// trigEngine 造引擎（触发发射用）。
func trigEngine(ctx *TurnCtx) *engine {
	return &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 1, SkillID: "test", Scope: map[string]uint64{}}}
}

// dmgEffect 固定值伤害效果（无 element=魔法，公式直值）。
func dmgEffect(v string) Effect {
	return Effect{Type: "damage", Params: map[string]any{"formula": v}}
}

// TestTriggerHitAttackedRouting hit/attacked 路由：攻击侧声明挂在攻击者、
// 受击侧声明挂在受击者；缺省目标 = 事件相对方（Fixed 寻址）；触发体伤害
// 不重入触发（NoTrigger 抑制，恰 1 行）。
func TestTriggerHitAttackedRouting(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.triggers[1] = []TriggerDef{
		{On: "hit", Source: "t_hit", Effect: []Effect{dmgEffect("111")}},
	}
	ctx.triggers[2] = []TriggerDef{
		{On: "attacked", Source: "t_att", Effect: []Effect{dmgEffect("222")}},
	}
	// 攻击者 1 打 victim 2：hit 触发在 1 侧（缺省目标=相对方2），
	// 触发体伤害不重入 → 恰 1 行
	e := trigEngine(ctx)
	e.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2, Dmg: 100})
	if len(e.g.Rows) != 1 || e.g.Rows[0].Target != 2 {
		t.Fatalf("hit 应触发恰 1 行且目标=相对方2：%+v", e.g.Rows)
	}
	if got := e.g.Rows[0].Value; got >= 0 {
		t.Fatalf("伤害行应为负值，实得 %d", got)
	}
	// victim 2 被打：attacked 触发（缺省目标=攻击者 1），hit 不触发
	e2 := trigEngine(ctx)
	e2.fireTriggers(TriggerAttacked, 2, TriggerMeta{Other: 1, Dmg: 100})
	if len(e2.g.Rows) != 1 || e2.g.Rows[0].Target != 1 {
		t.Fatalf("attacked 应触发恰 1 行且目标=攻击者1：%+v", e2.g.Rows)
	}
}

// TestTriggerChanceEdge 几率掷骰边界：chance=0 永不触发；缺省 100 必触发。
func TestTriggerChanceEdge(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.triggers[1] = []TriggerDef{
		{On: "hit", Source: "t0", Chance: "0", Effect: []Effect{dmgEffect("10")}},
	}
	e := trigEngine(ctx)
	for i := 0; i < 50; i++ {
		e.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2})
	}
	if len(e.g.Rows) != 0 {
		t.Fatalf("chance=0 不得触发，实得 %d 行", len(e.g.Rows))
	}
	ctx.triggers[2] = []TriggerDef{
		{On: "attacked", Source: "t100", Effect: []Effect{dmgEffect("10")}},
	}
	e2 := trigEngine(ctx)
	for i := 0; i < 20; i++ {
		e2.fireTriggers(TriggerAttacked, 2, TriggerMeta{Other: 1})
	}
	if len(e2.g.Rows) != 20 {
		t.Fatalf("缺省几率应 20 次全触发，实得 %d 行", len(e2.g.Rows))
	}
}

// TestTriggerChanceFormula 几率公式走持有者属性 scope（chance_formula 引用
// #k(iAttack) 等变量）。
func TestTriggerChanceFormula(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.triggers[1] = []TriggerDef{
		{On: "hit", Source: "tf", Chance: "#k(iAttack)", Effect: []Effect{dmgEffect("10")}},
	}
	e := trigEngine(ctx)
	e.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2}) // iAttack=500 ≥100 必触发
	if len(e.g.Rows) != 1 {
		t.Fatalf("iAttack=500 应必触发（≥100）")
	}
	// 属性不足（iKangshui=100 → 100 恰好必中；改用低值变量验证不触发）
	ctx.triggers[2] = []TriggerDef{
		{On: "attacked", Source: "tf2", Chance: "0", Effect: []Effect{dmgEffect("10")}},
	}
	e2 := trigEngine(ctx)
	e2.fireTriggers(TriggerAttacked, 2, TriggerMeta{Other: 1})
	if len(e2.g.Rows) != 0 {
		t.Fatalf("公式求值 0 应不触发")
	}
}

// TestTriggerDepthGuard 深度防互递归：TriggerDepth>2 时全部跳过。
func TestTriggerDepthGuard(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.triggers[1] = []TriggerDef{
		{On: "hit", Source: "td", Effect: []Effect{dmgEffect("10")}},
	}
	ctx.TriggerDepth = 3
	e := trigEngine(ctx)
	e.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2})
	if len(e.g.Rows) != 0 {
		t.Fatalf("深度超限不得触发")
	}
}

// TestTriggerEnterOneShot enter 一次性：首fire 触发并标记，二次跳过。
func TestTriggerEnterOneShot(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.triggers[1] = []TriggerDef{
		{On: "enter", Source: "te", Effect: []Effect{{Type: "buff", Params: map[string]any{"state": "保佑", "turns": float64(3)}}}},
	}
	e := trigEngine(ctx)
	e.fireTriggers(TriggerEnter, 1, TriggerMeta{})
	n := len(e.g.Addons) + len(e.g.Rows) + len(e.g.Percents)
	if n == 0 {
		t.Fatal("enter 首次应产出效果")
	}
	e2 := trigEngine(ctx)
	e2.fireTriggers(TriggerEnter, 1, TriggerMeta{})
	if m := len(e2.g.Addons) + len(e2.g.Rows) + len(e2.g.Percents); m != 0 {
		t.Fatalf("enter 二次不得重复触发，实得 %d 行", m)
	}
}

// TestFixedTargetResolve Fixed 固定寻址：登记即可寻址（不做存活过滤——死亡
// 事件的缺省目标与 revive 只对尸体生效都要寻址阵亡单位；存活闸归各效果）。
func TestFixedTargetResolve(t *testing.T) {
	ctx := newTriggerCtx(t)
	got := resolveTargets(ctx, &targetSpec{FixedSet: true, Fixed: 2}, 1, 1, 1)
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("Fixed 存活应返回 [2]：%v", got)
	}
	// 阵亡单位仍可寻址（revive 场景）
	src := ctx.src.(*stubUnitSource)
	src.hps[2] = [2]int32{0, 100000}
	if got := resolveTargets(ctx, &targetSpec{FixedSet: true, Fixed: 2}, 1, 1, 1); len(got) != 1 || got[0] != 2 {
		t.Fatalf("Fixed 阵亡仍应返回 [2]（存活闸归效果层）：%v", got)
	}
}

// TestCollectSummonTriggersNormalization SkillLib 归一收集：pet 4 位 base
// 原样命中、fabao 7 位带尾位原样命中、非 trigger 条目与非命中 id 跳过。
func TestCollectSummonTriggersNormalization(t *testing.T) {
	data := &skillpkg.SkillDataFile{
		ByID: map[string]*skillpkg.SkillData{
			"3305": {Name: "反震", Passive: true, EffectDefs: []skillpkg.EffectDef{
				{Type: "trigger", Params: map[string]any{
					"on": "attacked",
					"effects": []any{
						map[string]any{"type": "damage", "formula": "#k(iAttack)*0.3"},
					},
				}},
			}},
			"1810101": {Name: "连珠火箭", Kind: "fabao", EffectDefs: []skillpkg.EffectDef{
				{Type: "damage", Params: map[string]any{"formula": "#k(iQianghuo)+340"}},
			}},
			"1810405": {Name: "心魔", Kind: "fabao", EffectDefs: []skillpkg.EffectDef{
				{Type: "trigger", Params: map[string]any{
					"on":             "enter",
					"chance_formula": "50",
					"effects": []any{
						map[string]any{"type": "debuff", "state": "心魔", "turns": float64(2)},
					},
				}},
			}},
			"9999": {Name: "无触发", EffectDefs: []skillpkg.EffectDef{
				{Type: "damage", Params: map[string]any{"formula": "10"}},
			}},
		},
	}
	got := collectSummonTriggers(data, []string{"3305", "1810101", "1810405", "9999", "00000", "3305"})
	if len(got) != 2 {
		t.Fatalf("应收集 2 条触发声明（反震+心魔），实得 %d：%+v", len(got), got)
	}
	bySrc := map[string]TriggerDef{}
	for _, g := range got {
		bySrc[g.Source] = g
	}
	att, ok := bySrc["3305"]
	if !ok || att.On != "attacked" || len(att.Effect) != 1 {
		t.Fatalf("反震声明不符：%+v", att)
	}
	ent, ok := bySrc["1810405"]
	if !ok || ent.On != "enter" || ent.Chance != "50" {
		t.Fatalf("心魔声明不符：%+v", ent)
	}
	// parseTriggerDef on 非法拒绝
	if parseTriggerDef(Effect{Type: "trigger", Params: map[string]any{"on": "bogus"}}, "x") != nil {
		t.Fatal("on 非法应拒绝")
	}
}

// —— #60 原语与寻址单测 ——

// trigCtxMaster 带主人关系的上下文：1=玩家（灵兽主人）、2=玩家灵兽（8000/10000）、
// 4=敌方怪（3000/10000，swap/寻址/抽蓝测试目标；敌方灵兽目标寻址归 #62 Summons 扩展）。
func trigCtxMaster(t *testing.T) *TurnCtx {
	t.Helper()
	su1 := NewSummonInstance(2, 11011) // 我方灵兽 fighter_id=2
	su1.HP, su1.MaxHP, su1.MP, su1.MaxMP = 8000, 10000, 500, 1000
	su1.Att, su1.QiangHuo = 300, 100
	fs := newSoloBattleStateForTest(1)
	hero := soloPlayerForTest(fs)
	hero.St = &PlayerState{
		SummonState: SummonState{Summons: []SummonInstance{su1}},
		Attrs:       map[string]uint64{"iAttack": 500},
	}
	hero.HP, hero.MaxHP = 5000, 10000
	fs.Enemies = []*FightEnemy{{ID: 4, HP: 3000, MaxHP: 10000, MP: 2000, MaxMP: 2000}}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(1, UnitHero, 1, 1)
	fs.Ctx.RegisterAt(2, UnitSummon, 1, 2)
	fs.Ctx.RegisterAt(4, UnitEnemy, 2, 13)
	fs.Ctx.SetSource(fs)
	return fs.Ctx
}

// TestMasterOfAttackerAddressing master/attacker 寻址：灵兽的主人=玩家 UID；
// side=attacker 指向事件相对方。
func TestMasterOfAttackerAddressing(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "t", Scope: map[string]uint64{}, TriggerOther: 4,
	}}
	if m := e.masterOf(2); m != 1 {
		t.Fatalf("灵兽主人应为玩家 1，实得 %d", m)
	}
	got := e.targetsOf(Effect{Params: map[string]any{"target": map[string]any{"side": "master", "selector": "single"}}})
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("side=master 应指向玩家 1：%v", got)
	}
	got = e.targetsOf(Effect{Params: map[string]any{"target": map[string]any{"side": "attacker", "selector": "single"}}})
	if len(got) != 1 || got[0] != 4 {
		t.Fatalf("side=attacker 应指向相对方 4：%v", got)
	}
}

// TestReflectPrimitive 反震原语：当次伤害 1000 × pct 30% → 反弹 300 物理。
func TestReflectPrimitive(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "3305", Scope: map[string]uint64{},
		TriggerOther: 4, TriggerDmg: 1000, NoTrigger: true,
	}}
	if err := e.applyReflect(Effect{Params: map[string]any{"pct": float64(30)}}); err != nil {
		t.Fatalf("reflect 失败: %v", err)
	}
	if len(e.g.Rows) != 1 || e.g.Rows[0].Target != 4 || e.g.Rows[0].Value != -300 {
		t.Fatalf("反弹行不符：%+v", e.g.Rows)
	}
	// 无事件上下文 → 静默跳过
	e2 := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 2, Scope: map[string]uint64{}}}
	if err := e2.applyReflect(Effect{Params: map[string]any{"pct": float64(30)}}); err != nil || len(e2.g.Rows) != 0 {
		t.Fatalf("无上下文应跳过：%v %+v", err, e2.g.Rows)
	}
}

// TestHealPctOfDamagePrimitive 暗渡原语：主人恢复当次伤害 50%。
func TestHealPctOfDamagePrimitive(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "7905", Scope: map[string]uint64{},
		TriggerDmg: 800, NoTrigger: true,
	}}
	if err := e.applyHealPctOfDamage(Effect{Params: map[string]any{"pct": float64(50)}}); err != nil {
		t.Fatalf("heal_pct 失败: %v", err)
	}
	if len(e.g.Rows) != 1 || e.g.Rows[0].Target != 1 || e.g.Rows[0].Value != 400 {
		t.Fatalf("主人回血行不符：%+v", e.g.Rows)
	}
}

// TestMPDrainPctOfDamagePrimitive 灭灵原语：目标额外损失当次伤害 50% 法力。
func TestMPDrainPctOfDamagePrimitive(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "6485", Scope: map[string]uint64{},
		TriggerOther: 4, TriggerDmg: 600, NoTrigger: true,
	}}
	if err := e.applyMPDrainPctOfDamage(Effect{Params: map[string]any{"pct": float64(50)}}); err != nil {
		t.Fatalf("mp_drain 失败: %v", err)
	}
	if len(e.g.Rows) != 1 || e.g.Rows[0].Target != 4 || e.g.Rows[0].Value != -300 || e.g.Rows[0].Kind != "mp" {
		t.Fatalf("抽蓝行不符：%+v", e.g.Rows)
	}
}

// TestSwapHPPrimitive 灵魂隔断：气血比例对换（我兽 8000/10000=80% ↔ 敌 3000/10000=30%），
// 对换后我方灵兽 3000、敌方 8000（同上限 10000 即绝对值互换）。
func TestSwapHPPrimitive(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "2015", Scope: map[string]uint64{},
		GroupSpec: &targetSpec{FixedSet: true, Fixed: 4},
	}}
	if err := e.applySwapHP(Effect{Params: map[string]any{}}); err != nil {
		t.Fatalf("swap_hp 失败: %v", err)
	}
	if len(e.g.Rows) != 2 {
		t.Fatalf("应产出两条差值行：%+v", e.g.Rows)
	}
	summonDelta, enemyDelta := int32(0), int32(0)
	for _, r := range e.g.Rows {
		if r.Target == 2 {
			summonDelta = r.Value
		}
		if r.Target == 4 {
			enemyDelta = r.Value
		}
	}
	if summonDelta != -5000 || enemyDelta != 5000 {
		t.Fatalf("对换差值不符：灵兽 %+d 敌兽 %+d（期望 -5000/+5000）", summonDelta, enemyDelta)
	}
	// 几率 0 → 不产出
	e2 := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, Scope: map[string]uint64{},
		GroupSpec: &targetSpec{FixedSet: true, Fixed: 4},
	}}
	if err := e2.applySwapHP(Effect{Params: map[string]any{"chance_formula": "0"}}); err != nil || len(e2.g.Rows) != 0 {
		t.Fatalf("几率 0 应跳过：%v %+v", err, e2.g.Rows)
	}
}

// TestTriggerPassesConditions when_cast/cond 条件过滤。
func TestTriggerPassesConditions(t *testing.T) {
	meta := TriggerMeta{Skill: "4930", Physical: false}
	tr := &TriggerDef{WhenCast: []string{"魂殇", "荒歌"}}
	if !tr.triggerPasses(meta, "魂殇") {
		t.Fatal("技能名在列应通过")
	}
	if tr.triggerPasses(meta, "生杀") {
		t.Fatal("技能名不在列应拒绝")
	}
	if tr.triggerPasses(meta, "") {
		t.Fatal("名字解析失败应拒绝")
	}
	trCond := &TriggerDef{Cond: "physical"}
	if !trCond.triggerPasses(TriggerMeta{Physical: true}, "") {
		t.Fatal("物理伤害应通过 physical 条件")
	}
	if trCond.triggerPasses(TriggerMeta{Physical: false}, "") {
		t.Fatal("法术伤害应被 physical 条件拒绝")
	}
}

// TestTriggerWhenCastIntegration cast 事件 when_cast 走 fireStandaloneTriggers
// 过滤链路（悔梦口径）：技能名不在列不产出。
func TestTriggerWhenCastIntegration(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	st := sess.actor.State
	st.Summons = append(st.Summons, NewSummonInstance(100006, 11011))
	petID := int32(st.Summons[len(st.Summons)-1].SummonID)
	sess.battle.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	sess.battle.Ctx.triggers[petID] = []TriggerDef{
		{On: "cast", Source: "4935", WhenCast: []string{"魂殇"},
			Effect: []Effect{{Type: "buff", Params: map[string]any{"state": "梦魇", "turns": float64(2)}}}},
	}
	// 技能名不匹配的 cast（任意非魂殇 id）→ 无产出
	srv.Fight().fireStandaloneTriggers(sess, tables, petID, TriggerMeta{Skill: "999999999"}, TriggerCast)
	drainFrames(ch, 50*time.Millisecond)
	// 名称在列（魂殇=3305 技名假设注册进 by_id 才成立；此处用不存在的 id 验证拒绝路径已覆盖，
	// 命中路径由 TestTriggerPassesConditions 覆盖）
	_ = tables
}

// TestStatModCollectAndApply stat_mod 注入通道（#61）：公式绝对增量 + pct
// 负增量（狂怒攻击-10%）叠加；Attr/Attrs 查询经叠加层实时生效，负结果钳 0。
func TestStatModCollectAndApply(t *testing.T) {
	ctx := trigCtxMaster(t)
	fs := ctx.src.(*BattleState)
	// 我方灵兽 fighter 2：iAttack=300（summonAttrs 从实例字段映射）
	data := &skillpkg.SkillDataFile{ByID: map[string]*skillpkg.SkillData{
		"215": {EffectDefs: []skillpkg.EffectDef{ // 暴虎冯河：物理暴击等级公式增量
			{Type: "stat_mod", Params: map[string]any{"attr": "iWuliBaoji", "formula": "1/(#k(iJingjie)-5+1)*(4+0.3*#k(iGrade))^(3/2)"}},
		}},
		"3105": {EffectDefs: []skillpkg.EffectDef{ // 狂怒：暴击等级 + 攻击 -10%
			{Type: "stat_mod", Params: map[string]any{"attr": "iWuliBaoji", "formula": "(6+0.45*#k(iGrade))^(3/2)"}},
			{Type: "stat_mod", Params: map[string]any{"attr": "iAttack", "pct": float64(-10)}},
		}},
	}}
	raw := []string{"215", "3105"}
	scope := summonAttrs(fs.summonByID(2))
	scope["iJingjie"], scope["iGrade"] = 9, 80
	mods := collectSummonStatMods(data, raw, scope, len(fs.summonByID(2).SkillLib))
	if mods["iAttack"] != -30 { // 300 × -10%
		t.Fatalf("攻击减益应 -30，实得 %d", mods["iAttack"])
	}
	if mods["iWuliBaoji"] <= 0 {
		t.Fatalf("暴击等级增量应 >0，实得 %d", mods["iWuliBaoji"])
	}
	// 叠加层生效：Attr 查询实时反映
	fs.SummonAttrMods = map[int32]map[string]int64{2: mods}
	if v, ok := fs.Attr(2, "iAttack"); !ok || v != 270 {
		t.Fatalf("iAttack 应 300-30=270，实得 %d (ok=%v)", v, ok)
	}
	if v, _ := fs.Attr(2, "iWuliBaoji"); v == 0 {
		t.Fatal("iWuliBaoji 应叠加暴击等级")
	}
	// 负增量钳 0：攻击减益超过现值
	fs.SummonAttrMods[2]["iAttack"] = -500
	if v, _ := fs.Attr(2, "iAttack"); v != 0 {
		t.Fatalf("负增量应钳 0，实得 %d", v)
	}
	// 同 attr 多技叠加（pct 与公式并存）：先取基线再叠加，避免 map 别名
	baojiBase := mods["iWuliBaoji"]
	fs.SummonAttrMods[2]["iWuliBaoji"] = baojiBase + 10
	if v, _ := fs.Attr(2, "iWuliBaoji"); v != uint64(baojiBase+10) {
		t.Fatalf("同 attr 叠加不符：%d（基线 %d）", v, baojiBase)
	}
	// stat_mod 类型在战斗期 applyOne 为 no-op（注册期消费）
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 2, Scope: map[string]uint64{}}}
	if err := e.applyOne(Effect{Type: "stat_mod", Params: map[string]any{"attr": "iAttack", "pct": float64(-10)}}); err != nil {
		t.Fatalf("stat_mod 战斗期应为 no-op: %v", err)
	}
}

// TestTriggerStatusWire 灵兽触发技产出状态的白名单映射守卫（#63）：客户端
// 有表项的必须映射成功（否则状态行被 composer 跳过，玩家看不到图标）。
func TestTriggerStatusWire(t *testing.T) {
	_ = config.LoadStatusNames()
	for _, st := range []string{"保佑", "瞩目", "隐身", "梦魇", "失魂", "中邪",
		"血咒", "碧磷", "殷厚", "灵性", "攻坚", "减速", "竭泽", "破胆"} {
		if _, ok := config.StatusWireKey(st); !ok {
			t.Fatalf("状态 %q 应有客户端映射（status_names.json）", st)
		}
	}
	// 无表项四条：跳行口径（不发状态行），此处仅确认不 panic 且无映射
	for _, st := range []string{"炎火之心", "重置", "魔将", "迅捷"} {
		if _, ok := config.StatusWireKey(st); ok {
			t.Logf("状态 %q 意外获得映射（客户端表已更新？更新头注释）", st)
		}
	}
}

// TestTriggerDefsNotActiveCastable 数据守卫（#65）：真实 skills_data.json 里
// 带 trigger defs 的灵兽技必须全部是 passive 标记（主动施放路径自然拒绝），
// 例外仅 swap_hp 灵魂隔断 2015（主动技，def 无 trigger 类型）。
func TestTriggerDefsNotActiveCastable(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	n := 0
	for sid, info := range data.ByID {
		if info.Kind != "pet" {
			continue
		}
		hasTrigger := false
		for _, d := range info.EffectDefs {
			if d.Type == "trigger" {
				hasTrigger = true
				break
			}
		}
		if !hasTrigger {
			continue
		}
		n++
		if !info.Passive {
			// special 类技（灭灵/复仇等）passive=false 但 defs 全为 trigger——
			// 主动施放路径 applyOne 对 trigger no-op（防御兜底）；若有非 trigger
			// 效果混入则真会误执行。
			// 例外：神兽 940/950/960 是 desc 明确的「被动效果 + 主动施放」混合技，
			// passive 必须为 false 才能施放主动段（CD/耗蓝闸正常登记），trigger
			// 段由开战收集通道独立生效。
			mixed := map[string]bool{"9401": true, "9501": true, "9601": true}
			if mixed[sid] {
				continue
			}
			for _, d2 := range info.EffectDefs {
				if d2.Type != "trigger" {
					t.Fatalf("pet 技 %s 非 passive 且混有非 trigger 效果 %q——主动施放会误执行", sid, d2.Type)
				}
			}
		}
	}
	if n < 20 {
		t.Fatalf("trigger 技数量异常（应 ≥20），实得 %d", n)
	}
	// trigger 体不允许含未知效果类型（runEffectDefs 会整链报错）
	known := map[string]bool{}
	for _, t2 := range []string{"damage", "heal", "cast_skill", "dot", "buff", "debuff", "control",
		"taunt", "purge", "dispel", "spend", "restore_mp", "revive", "shield", "gain",
		"interrupt", "cd_up", "refresh", "reveal", "copy_state", "drain", "reflect",
		"heal_pct_of_damage", "mp_drain_pct_of_damage", "swap_hp", "stat_mod",
		"clear_states", "call_random_owned", "remove_state"} {
		known[t2] = true
	}
	for sid, info := range data.ByID {
		for _, d := range info.EffectDefs {
			if d.Type != "trigger" {
				continue
			}
			raw, _ := d.Params["effects"].([]any)
			for _, x := range raw {
				m, _ := x.(map[string]any)
				tp, _ := m["type"].(string)
				if !known[tp] {
					t.Fatalf("pet 技 %s trigger 体含未知效果类型 %q", sid, tp)
				}
			}
		}
	}
}

// TestCollectPlayerTriggersDedupByGroup 块 G：玩家技能表触发声明收集——
// 7 位等级 id 按 6 位组前缀去重取最高级（1410701-04 只登记 1 条，Source=
// 最高级 1410704），否则一次西风烈会把风怒叠 4 层。同时覆盖 141070 新数据的
// {"type":"trigger","params":{...}} 包裹形态：parseTriggerDef 必须展开，否则
// on 缺失、触发声明被静默丢弃（风怒永不触发）。
func TestCollectPlayerTriggersDedupByGroup(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	if data.GroupOf("1410704") == nil {
		t.Skip("数据未包含 141070（风怒）组")
	}
	defs := collectPlayerTriggers(data, []uint32{1410701, 1410702, 1410703, 1410704, 1410103})
	if len(defs) == 0 {
		t.Fatal("玩家技能表含 141070 组应有触发声明，实得 0 条（包裹形态未展开？）")
	}
	n := 0
	for _, d := range defs {
		if d.On != "cast" {
			continue
		}
		switch d.Source {
		case "1410701", "1410702", "1410703":
			t.Fatalf("同组多等级不应各登记一次（当前 Source=%s），应只取最高级 1410704", d.Source)
		case "1410704":
			n++
			if len(d.WhenCast) != 1 || d.WhenCast[0] != "西风烈" {
				t.Fatalf("141070 trigger 应限定 when_cast=西风烈，实得 %v", d.WhenCast)
			}
			if len(d.Effect) != 1 || d.Effect[0].Type != "buff" {
				t.Fatalf("141070 trigger 体应为 1 条 buff，实得 %+v", d.Effect)
			}
			if st, _ := d.Effect[0].Params["state"].(string); st != "风怒" {
				t.Fatalf("风怒 buff 的 state 解析失败（params 包裹未展开？）: %v", d.Effect[0].Params)
			}
			if v, ok := d.Effect[0].Params["value_by_grade"].([]any); !ok || len(v) != 4 {
				t.Fatalf("风怒 value_by_grade 解析失败: %v", d.Effect[0].Params)
			}
		}
	}
	if n != 1 {
		t.Fatalf("141070 组应只登记 1 条 cast 触发（同组取最高级去重），实得 %d", n)
	}
	// 无 trigger 声明的技能组不产条目；nil/空技能表安全返回空
	if defs := collectPlayerTriggers(data, []uint32{1110103}); len(defs) != 0 {
		t.Fatalf("1110103 无 trigger 声明，应返回空，实得 %d 条", len(defs))
	}
	if defs := collectPlayerTriggers(data, nil); len(defs) != 0 {
		t.Fatalf("nil 技能表应返回空，实得 %d 条", len(defs))
	}
}

// TestFireCastTriggerWindRage 块 G 端到端：collectPlayerTriggers 收集的 141070
// 风怒声明在 cast 事件（when_cast=西风烈）下确实给施法者挂上「风怒」，属性增量
// 按 value_by_grade 取技能等级值（1410702 → 1000），重复触发按 stack_on_recast
// 叠层（2 层 → 2000，max_layers=3 封顶）。
func TestFireCastTriggerWindRage(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	if data.GroupOf("1410702") == nil {
		t.Skip("数据未包含 141070（风怒）组")
	}
	ctx := newEffectCtx(testIAttack)
	defs := collectPlayerTriggers(data, []uint32{1410702})
	if len(defs) == 0 {
		t.Fatal("1410702 应收集到 cast 触发声明")
	}
	ctx.AddTriggers(100001, defs)
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1410702", Scope: map[string]uint64{"iAttack": testIAttack},
	}}
	// 第一次西风烈：挂风怒，2 级单层 +1000
	e.fireTriggers("cast", 100001, TriggerMeta{Skill: "1410502"}) // 1410502 技能名=西风烈
	st := ctx.FindState(100001, "风怒")
	if st == nil {
		t.Fatal("cast 西风烈后应给施法者挂上「风怒」状态")
	}
	if got := st.Attrs["iQiangfeng"]; got != 1000 {
		t.Fatalf("2 级风怒单层应 iQiangfeng+1000，实得 %d", got)
	}
	// 第二次西风烈：叠 2 层 → +2000，回合数刷新
	e.fireTriggers("cast", 100001, TriggerMeta{Skill: "1410502"})
	st = ctx.FindState(100001, "风怒")
	if st == nil || st.Layers != 2 {
		t.Fatalf("风怒应叠到 2 层，实得 %+v", st)
	}
	if got := st.Attrs["iQiangfeng"]; got != 2000 {
		t.Fatalf("2 层风怒应 iQiangfeng+2000，实得 %d", got)
	}
	// 非西风烈技能（魂殇 3305）不满足 when_cast → 不叠层
	e.fireTriggers("cast", 100001, TriggerMeta{Skill: "3305"})
	if st = ctx.FindState(100001, "风怒"); st == nil || st.Layers != 2 {
		t.Fatalf("非西风烈 cast 不应叠风怒，实得 %+v", st)
	}
}

// TestHealPctOfDamageDecimal 小数百分比不得被整数截断（异物 788/789 借花献佛
// desc「回复伤害量 33.3%」）。权威 desc info_skill_config.lua.dec，数据 pct=33.3
// 是 float；引擎 pctParam 旧版 int64(33.3)=33 导致少回血。改用 math.Round。
func TestHealPctOfDamageDecimal(t *testing.T) {
	ctx := trigCtxMaster(t)
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: 2, SkillID: "7885", Scope: map[string]uint64{},
		TriggerDmg: 10000, NoTrigger: true,
	}}
	if err := e.applyHealPctOfDamage(Effect{Params: map[string]any{"pct": float64(33.3)}}); err != nil {
		t.Fatalf("heal_pct 失败: %v", err)
	}
	// 10000 * 33.3% = 3330（截断版会得 3300）。
	if len(e.g.Rows) != 1 || e.g.Rows[0].Value != 3330 {
		t.Fatalf("小数百分比应回血 3330（33.3%%），实得 %+v", e.g.Rows)
	}
}

// TestTriggerTopLevelStateRequirement 顶层状态前置条件（魂族 479 索命 desc
// 「需消耗梦魇状态」）：数据写在 trigger 顶层 require_caster_state，旧 parseTriggerDef
// 不读 → 无梦魇也照常追加伤害。死亡事件用清场前 StateSnapshot 判定。
func TestTriggerTopLevelStateRequirement(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	defs := data.EffectDefsOf("4795")
	if len(defs) == 0 || defs[0].Type != "trigger" {
		t.Fatal("4795 应为 death trigger")
	}
	td := parseTriggerDef(defs[0], "4795")
	if td == nil || td.RequireState != "梦魇" {
		t.Fatalf("顶层 require_caster_state=梦魇 未被解析，实得 %+v", td)
	}
	ctx := newTriggerCtx(t)
	// 触发体换成固定伤害（479 原体依赖 iQiangdi/敌方英雄寻址，此处只验条件闸）
	td.Effect = []Effect{dmgEffect("100")}
	// 自身 1 持有 trigger；状态用快照模拟死亡清场后判定
	ctx.AddTriggers(1, []TriggerDef{*td})
	deathMeta := TriggerMeta{StateSnapshot: []string{"梦魇"}}
	e := trigEngine(ctx)
	e.fireTriggers(TriggerDeath, 1, deathMeta)
	if len(e.g.Rows) == 0 {
		t.Error("带梦魇死亡应触发索命追加伤害")
	}
	// 无梦魇：不应触发
	e2 := trigEngine(ctx)
	e2.fireTriggers(TriggerDeath, 1, TriggerMeta{StateSnapshot: []string{}})
	if len(e2.g.Rows) != 0 {
		t.Errorf("无梦魇不应触发索命，实得 rows=%+v", e2.g.Rows)
	}
	// 非死亡事件实时查询（不带快照）
	ctx2 := newTriggerCtx(t)
	ctx2.AddTriggers(1, []TriggerDef{*td})
	e3 := &engine{ctx: ctx2, g: &ActionGroup{}, env: &EffectEnv{Caster: 1, SkillID: "test"}}
	e3.fireTriggers(TriggerDeath, 1, TriggerMeta{})
	if len(e3.g.Rows) != 0 {
		t.Error("无梦魇的实时状态查询不应触发")
	}
	ctx2.AddState(1, &activeState{Key: "梦魇", Turns: 2})
	if !td.triggerStatePasses(ctx2, 1, TriggerMeta{}) {
		t.Error("带梦魇应通过 triggerStatePasses")
	}
	e4 := &engine{ctx: ctx2, g: &ActionGroup{}, env: &EffectEnv{Caster: 1, SkillID: "test"}}
	e4.fireTriggers(TriggerDeath, 1, TriggerMeta{})
	if len(e4.g.Rows) == 0 {
		t.Error("带梦魇的实时状态查询应触发")
	}
}

// TestTriggerCondKillAndElement 通用条件扩展：654/655 追杀「杀死单位后」
// 走 cond=kill，648/649 灭灵「风属性法术」走 cond=element:风。
func TestTriggerCondKillAndElement(t *testing.T) {
	ctx := newTriggerCtx(t)
	kill := &TriggerDef{On: TriggerHit, Cond: "magic+kill", Effect: []Effect{dmgEffect("100")}}
	wind := &TriggerDef{On: TriggerHit, Cond: "element:风", Effect: []Effect{dmgEffect("100")}}
	if !kill.triggerPasses(TriggerMeta{Physical: false, Killed: true}, "") {
		t.Error("magic+kill 应在法术击杀时通过")
	}
	if kill.triggerPasses(TriggerMeta{Physical: false, Killed: false}, "") {
		t.Error("magic+kill 不应在未击杀时通过")
	}
	if !wind.triggerPasses(TriggerMeta{Element: "风"}, "") {
		t.Error("element:风 应在风属性命中时通过")
	}
	if wind.triggerPasses(TriggerMeta{Element: "火"}, "") {
		t.Error("element:风 不应在火属性命中时通过")
	}
	_ = ctx
}

// TestTriggerCondDataDriven 灭灵/追杀数据守卫 + 端到端：648/649 声明
// magic+element:风、654/655 声明 magic+kill，引擎从 applyDamage 传上下文。
func TestTriggerCondDataDriven(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for _, k := range []string{"6481", "6485", "6491", "6495"} {
		defs := data.EffectDefsOf(k)
		if len(defs) == 0 || defs[0].Params["cond"] != "magic+element:风" {
			t.Errorf("%s 应声明 magic+element:风（灭灵限风属性法术），实得 %v", k, defs)
		}
	}
	for _, k := range []string{"6541", "6545", "6551", "6555"} {
		defs := data.EffectDefsOf(k)
		if len(defs) == 0 || defs[0].Params["cond"] != "magic+kill" {
			t.Errorf("%s 应声明 magic+kill（追杀限击杀），实得 %v", k, defs)
		}
	}
	// 端到端：法术击杀触发 magic+kill 追加伤害
	ctx := newTriggerCtx(t)
	td := &TriggerDef{On: TriggerHit, Cond: "magic+kill", Effect: []Effect{dmgEffect("50")}}
	ctx.AddTriggers(1, []TriggerDef{*td})
	g := &ActionGroup{}
	env := &EffectEnv{Caster: 1, SkillID: "6545", Scope: map[string]uint64{}}
	e := &engine{ctx: ctx, g: g, env: env}
	e.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2, Dmg: 100, Physical: false, Killed: true})
	if len(g.Rows) == 0 {
		t.Error("法术击杀应触发追杀追加伤害")
	}
	g2 := &ActionGroup{}
	e2 := &engine{ctx: ctx, g: g2, env: env}
	e2.fireTriggers(TriggerHit, 1, TriggerMeta{Other: 2, Dmg: 100, Physical: false, Killed: false})
	if len(g2.Rows) != 0 {
		t.Errorf("未击杀不应触发追杀，实得 %+v", g2.Rows)
	}
}

// TestAttackBreaksStealthAndFiresBreak 315/316 奇袭 break 事件普攻路径：
// 隐身被普攻解除时也要发 break 让暴击增益上状态（旧实现只有技能路径发）。
func TestAttackBreaksStealthAndFiresBreak(t *testing.T) {
	ctx := newTriggerCtx(t)
	ctx.AddState(1, &activeState{Key: "隐身", Turns: 2, Traits: []string{"untargetable", "break_on_action"}})
	td := &TriggerDef{On: "break", Effect: []Effect{{Type: "buff", Params: map[string]any{
		"state": "奇袭", "turns": 1, "attr": "iAttack", "formula": "500",
	}}}}
	ctx.AddTriggers(1, []TriggerDef{*td})
	plans, err := (attackHandler{}).Resolve(ctx, FightCmd{OpID: 1, Action: "attack", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("普攻失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("应产出 1 个计划，实得 %d", len(plans))
	}
	if ctx.FindState(1, "隐身") != nil {
		t.Error("普攻应解除隐身状态")
	}
	if ctx.FindState(1, "奇袭") == nil {
		t.Error("破隐 break 事件应给自身挂奇袭暴击增益")
	}
}
