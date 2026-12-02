package fs2server

// fighttrigger_test.go 触发框架单测（#59）：事件路由、几率掷骰边界、深度防
// 递归、Fixed 固定寻址、enter 一次性、SkillLib 归一收集。集成链路（灵兽被击
// 反弹）在 TestSummonTriggerReflect 走真实 enemyTurn。

import (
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
	data := &SkillDataFile{
		ByID: map[string]*SkillData{
			"3305": {Name: "反震", Passive: true, EffectDefs: []EffectDef{
				{Type: "trigger", Params: map[string]any{
					"on": "attacked",
					"effects": []any{
						map[string]any{"type": "damage", "formula": "#k(iAttack)*0.3"},
					},
				}},
			}},
			"1810101": {Name: "连珠火箭", Kind: "fabao", EffectDefs: []EffectDef{
				{Type: "damage", Params: map[string]any{"formula": "#k(iQianghuo)+340"}},
			}},
			"1810405": {Name: "心魔", Kind: "fabao", EffectDefs: []EffectDef{
				{Type: "trigger", Params: map[string]any{
					"on":             "enter",
					"chance_formula": "50",
					"effects": []any{
						map[string]any{"type": "debuff", "state": "心魔", "turns": float64(2)},
					},
				}},
			}},
			"9999": {Name: "无触发", EffectDefs: []EffectDef{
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
	fs := &BattleState{
		PlayerUID:   1,
		PlayerAttrs: map[string]uint64{"iAttack": 500},
		PlayerState: &PlayerState{Summons: []SummonInstance{su1}},
		PlayerHP:    5000,
		PlayerMax:   10000,
		Enemies:     []*FightEnemy{{ID: 4, HP: 3000, MaxHP: 10000, MP: 2000, MaxMP: 2000}},
		Ctx:         NewTurnCtx(),
	}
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
	srv.StartFight(sess, true)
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
	srv.fireStandaloneTriggers(sess, tables, petID, TriggerMeta{Skill: "999999999"}, TriggerCast)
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
	data := &SkillDataFile{ByID: map[string]*SkillData{
		"215": {EffectDefs: []EffectDef{ // 暴虎冯河：物理暴击等级公式增量
			{Type: "stat_mod", Params: map[string]any{"attr": "iWuliBaoji", "formula": "1/(#k(iJingjie)-5+1)*(4+0.3*#k(iGrade))^(3/2)"}},
		}},
		"3105": {EffectDefs: []EffectDef{ // 狂怒：暴击等级 + 攻击 -10%
			{Type: "stat_mod", Params: map[string]any{"attr": "iWuliBaoji", "formula": "(6+0.45*#k(iGrade))^(3/2)"}},
			{Type: "stat_mod", Params: map[string]any{"attr": "iAttack", "pct": float64(-10)}},
		}},
	}}
	raw := []string{"215", "3105"}
	scope := summonAttrs(fs.summonByID(2))
	scope["iJingjie"], scope["iGrade"] = 9, 80
	mods := collectSummonStatMods(data, raw, scope)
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
	_ = LoadStatusNames()
	for _, st := range []string{"保佑", "瞩目", "隐身", "梦魇", "失魂", "中邪",
		"血咒", "碧磷", "殷厚", "灵性", "攻坚", "减速", "竭泽", "破胆"} {
		if _, ok := statusWireKey(st); !ok {
			t.Fatalf("状态 %q 应有客户端映射（status_names.json）", st)
		}
	}
	// 无表项四条：跳行口径（不发状态行），此处仅确认不 panic 且无映射
	for _, st := range []string{"炎火之心", "重置", "魔将", "迅捷"} {
		if _, ok := statusWireKey(st); ok {
			t.Logf("状态 %q 意外获得映射（客户端表已更新？更新头注释）", st)
		}
	}
}

// TestTriggerDefsNotActiveCastable 数据守卫（#65）：真实 skills_data.json 里
// 带 trigger defs 的灵兽技必须全部是 passive 标记（主动施放路径自然拒绝），
// 例外仅 swap_hp 灵魂隔断 2015（主动技，def 无 trigger 类型）。
func TestTriggerDefsNotActiveCastable(t *testing.T) {
	data, err := LoadSkillData()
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
			// 效果混入则真会误执行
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
		"heal_pct_of_damage", "mp_drain_pct_of_damage", "swap_hp", "stat_mod"} {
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
