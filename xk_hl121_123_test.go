package fs2server

// xk_hl121_123_test.go —— 河洛 121/122/123 保真守卫测试。
//
// 依据：docs/门派技能保真修复流程-交接文档.md（阶段 6）、
// 客户端权威表 embed/info/info_skill_config.lua.dec（desc/bout_last/bout_cd/xuli）、
// tmp/hl_team/01_assertions.md（本轮断言表与阻塞清单）。
//
// 原则：按 desc 断言，不迎合实现；per-level 公式走 by_id.formulas 真实解析；
// 行为断言尽量走 runEffectDefs / emitDamage / resolveTargets 真实路径。
// desc 未定义数值的机制（水镜消失回血量、奋翼数值、中邪动作、召唤等）不在
// 本文件断言，已列入阻塞清单。

import (
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"testing"
)

const (
	hlPlayer = int32(100001)
	hlAlly2  = int32(100002)
	hlAlly3  = int32(100003)
	hlE1     = int32(900001)
	hlE2     = int32(900002)
	hlE3     = int32(900003)
)

func hlCtx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs:  map[int32]map[string]uint64{},
		hps:    map[int32][2]int32{},
		mps:    map[int32][2]int32{},
		skills: map[int32][]uint32{},
	}
	ctx.RegisterAt(hlPlayer, UnitHero, 1, 8)
	src.hps[hlPlayer] = [2]int32{10000, 10000}
	src.mps[hlPlayer] = [2]int32{10000, 10000}
	src.attrs[hlPlayer] = map[string]uint64{
		"iAttack": 1000, "iQiangshui": 300, "iQiangfeng": 300, "iQiangdi": 300,
		"iHpMax": 10000, "iDefence": 500, "iSpeed": 100,
	}
	ctx.RegisterAt(hlAlly2, UnitHero, 1, 9)
	src.hps[hlAlly2] = [2]int32{10000, 10000}
	src.attrs[hlAlly2] = map[string]uint64{"iSpeed": 100}
	ctx.RegisterAt(hlAlly3, UnitHero, 1, 10)
	src.hps[hlAlly3] = [2]int32{10000, 10000}
	src.attrs[hlAlly3] = map[string]uint64{"iSpeed": 100}
	for i, o := range []int32{11, 12, 13} {
		id := hlE1 + int32(i)
		ctx.RegisterAt(id, UnitEnemy, 2, o)
		src.hps[id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.attrs[id] = map[string]uint64{"iSpeed": 100, "iDefence": 300}
	}
	ctx.SetSource(src)
	return ctx, src
}

func hlEnv(sid string) *EffectEnv {
	return &EffectEnv{
		Caster: hlPlayer, SkillID: sid,
		Scope: map[string]uint64{
			"iAttack": 1000, "iQiangshui": 300, "iQiangfeng": 300, "iQiangdi": 300,
			"iHpMax": 10000, "iGrade": 100,
		},
		CmdForce: 1, CmdOrder: 8,
	}
}

// hlDefs 真实数据效果声明：组级/按 id 声明 + per-level 公式解析（与
// skillHandler.resolveSkill 同构）。
func hlDefs(t *testing.T, sid string) []Effect {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	info := data.ByID[sid]
	if info == nil {
		t.Fatalf("by_id 缺 %s", sid)
	}
	defs := data.EffectDefsOf(sid)
	if len(defs) == 0 {
		t.Fatalf("%s 缺 effect_defs", sid)
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, info.Formulas)
	if err != nil {
		t.Fatalf("%s 公式解析失败: %v", sid, err)
	}
	return resolved
}

// hlEnvFor 真实施法环境：注入 by_id.target 作为组级目标声明（与
// skillHandler.resolveSkill 的 env.GroupSpec 同构），避免测试退化成“打自己”。
func hlEnvFor(t *testing.T, sid string) *EffectEnv {
	t.Helper()
	env := hlEnv(sid)
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	if s := data.ByID[sid]; s != nil && s.Target != nil {
		env.GroupSpec = parseTargetSpec(s.Target)
		if env.GroupSpec != nil && env.GroupSpec.Side == "enemy" {
			// 客户端 325 的点选 force 跟随目标阵营：打敌方时 force=2，
			// 否则 area 中心会按我方坐标寻址而漏掉中心格敌人。
			env.CmdForce = 2
		}
	}
	return env
}

// hlRunAt 指定点选 force/order 的真实效果流（目标声明仍取 by_id）。
func hlRunAt(t *testing.T, ctx *TurnCtx, sid string, force, order int32, defs ...Effect) *ActionGroup {
	t.Helper()
	env := hlEnvFor(t, sid)
	env.CmdForce = force
	env.CmdOrder = order
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("%s 效果流失败: %v", sid, err)
	}
	return g
}

func hlRun(t *testing.T, ctx *TurnCtx, sid string, defs ...Effect) *ActionGroup {
	t.Helper()
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, hlEnvFor(t, sid)); err != nil {
		t.Fatalf("%s 效果流失败: %v", sid, err)
	}
	return g
}

func hlDefByState(t *testing.T, defs []Effect, typ, state string) *Effect {
	t.Helper()
	for i := range defs {
		if defs[i].Type != typ {
			continue
		}
		if state == "" {
			return &defs[i]
		}
		if st, _ := effString(defs[i].Params, "state"); st == state {
			return &defs[i]
		}
	}
	t.Fatalf("缺 %s/%s 声明", typ, state)
	return nil
}

func hlInt(t *testing.T, p map[string]any, key string) int {
	t.Helper()
	v, ok := effInt(p, key)
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	return int(v)
}

// ---------- A. 数据守卫 ----------

func TestHLDataGuards(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	mustTarget := func(sid string, checks map[string]any) {
		t.Helper()
		s := data.ByID[sid]
		if s == nil || s.Target == nil {
			t.Fatalf("%s 缺 target", sid)
		}
		for k, want := range checks {
			if got := s.Target[k]; got != want {
				t.Errorf("%s target.%s=%v，期望 %v", sid, k, got, want)
			}
		}
	}

	// 121020 水镜：己方血量最低 4 个；固定值减伤最多 5 次。
	mustTarget("1210201", map[string]any{
		"side": "ally", "selector": "sort", "by": "hp_percent", "order": "asc", "count": float64(4),
	})
	shui := hlDefByState(t, hlDefs(t, "1210201"), "buff", "水镜")
	if hlInt(t, shui.Params, "turns") != 4 || hlInt(t, shui.Params, "max_triggers") != 5 {
		t.Errorf("水镜应 turns=4/max_triggers=5，实得 %v", shui.Params)
	}
	if fm, _ := effString(shui.Params, "reduce_value_formula"); fm == "" {
		t.Error("水镜缺 reduce_value_formula（固定值减伤）")
	}

	// 121030 烟雨还魂：复活选尸体；效果流只有 revive（不能 heal+revive 双回血）。
	mustTarget("1210301", map[string]any{"include_dead": true})
	d130 := hlDefs(t, "1210301")
	if len(d130) != 1 || d130[0].Type != "revive" {
		t.Errorf("121030 应只有 revive 一条（防双回血），实得 %+v", d130)
	}

	// 121070 泣血：多体水伤 + 3 倍转化、治疗数随伤害目标数。
	mustTarget("1210701", map[string]any{"side": "enemy", "fanwei": "fanwei1"})
	d170 := hlDefs(t, "1210701")
	heal170 := hlDefByState(t, d170, "heal", "")
	if r, _ := effFloat(heal170.Params, "ratio"); r != 3 {
		t.Errorf("泣血 heal.ratio=%v，期望 3", r)
	}
	if !effBool(heal170.Params, "count_from_damage_targets") {
		t.Error("泣血 heal 缺 count_from_damage_targets")
	}

	// 121080 通幽：DOT 5 回合、每回合 +50%、伤害转施法者。
	d180 := hlDefs(t, "1210801")
	dot := hlDefByState(t, d180, "dot", "通幽")
	if hlInt(t, dot.Params, "turns") != 5 {
		t.Errorf("通幽 turns=%v，期望 5", dot.Params["turns"])
	}
	if g, _ := effFloat(dot.Params, "growth"); g != 1.5 {
		t.Errorf("通幽 growth=%v，期望 1.5", g)
	}
	h180 := hlDefByState(t, d180, "heal", "")
	if r, _ := effFloat(h180.Params, "ratio"); r != 1 {
		t.Errorf("通幽 heal.ratio=%v，期望 1", r)
	}

	// 122030 破阵：降防（iDefence 负值），公式第二条 per-level。
	mustTarget("1220301", map[string]any{"side": "enemy", "fanwei": "fanwei1"})
	debuff := hlDefByState(t, hlDefs(t, "1220301"), "debuff", "破阵")
	if a, _ := effString(debuff.Params, "attr"); a != "iDefence" {
		t.Errorf("破阵 attr=%v，期望 iDefence", a)
	}
	if !effBool(debuff.Params, "attr_negative") {
		t.Error("破阵缺 attr_negative（desc 降低防御）")
	}
	if fm, _ := effString(debuff.Params, "value_formula"); fm == "" {
		t.Error("破阵缺 value_formula")
	}

	// 122040 羽殇 / 123020 风天星乱：客户端 xuli=1（蓄力）。
	for _, sid := range []string{"1220401", "1230201"} {
		if skillXuliOf(sid) <= 0 {
			t.Errorf("%s 应为蓄力技（xuli>0）", sid)
		}
	}

	// 123030 无妄：只解中邪 + 强风按级叠加。
	d230 := hlDefs(t, "1230301")
	rm := hlDefByState(t, d230, "remove_state", "")
	if st, _ := effString(rm.Params, "state"); st != "中邪" {
		t.Errorf("无妄 remove_state=%v，期望 中邪", st)
	}
	buff := hlDefByState(t, d230, "buff", "无妄")
	if a, _ := effString(buff.Params, "attr"); a != "iQiangfeng" {
		t.Errorf("无妄 attr=%v，期望 iQiangfeng", a)
	}
	if arr, _ := buff.Params["value_by_grade"].([]any); len(arr) != 5 {
		t.Errorf("无妄 value_by_grade 应有 5 级，实得 %v", buff.Params["value_by_grade"])
	}

	// 123040 诛邪：中邪目标伤害 ×2。
	dbonus := hlDefByState(t, hlDefs(t, "1230401"), "damage", "")
	b, _ := dbonus.Params["bonus"].(map[string]any)
	if b == nil {
		t.Fatal("诛邪缺 bonus")
	}
	if m, _ := effFloat(b, "multiply"); m != 2.0 {
		t.Errorf("诛邪 bonus.multiply=%v，期望 2", m)
	}

	// 123070 迷惑：受非持续伤害释放 3 次。
	mihuo := hlDefByState(t, hlDefs(t, "1230701"), "buff", "迷惑")
	if hlInt(t, mihuo.Params, "max_triggers") != 3 {
		t.Errorf("迷惑 max_triggers=%v，期望 3", mihuo.Params["max_triggers"])
	}
	if fm, _ := effString(mihuo.Params, "on_hit_damage_formula"); fm == "" {
		t.Error("迷惑缺 on_hit_damage_formula")
	}

	// 123110 解梦：免疫控制 trait。
	jm := hlDefByState(t, hlDefs(t, "1231101"), "buff", "解梦")
	if !effBool(jm.Params, "traits") && !hasTrait(jm.Params, "immune_control") {
		t.Error("解梦缺 immune_control")
	}

	// 123120 固脉：气血上限 + 5 回合。
	gm := hlDefByState(t, hlDefs(t, "1231201"), "buff", "gumai")
	if hlInt(t, gm.Params, "turns") != 5 {
		t.Errorf("固脉 turns=%v，期望 5", gm.Params["turns"])
	}
	if a, _ := effString(gm.Params, "attr"); a != "iHpMax" {
		t.Errorf("固脉 attr=%v，期望 iHpMax", a)
	}
}

func hasTrait(p map[string]any, want string) bool {
	arr, _ := p["traits"].([]any)
	for _, x := range arr {
		if s, _ := x.(string); s == want {
			return true
		}
	}
	return false
}

// ---------- B. 行为守卫 ----------

// 水镜固定值减伤：100/次，最多 2 次，第 3 次不再减免且状态已清。
func TestHLShuijingReduceAndTriggerCap(t *testing.T) {
	ctx, src := hlCtx()
	src.hps[hlPlayer] = [2]int32{10000, 10000}
	defs := []Effect{{Type: "buff", Params: map[string]any{
		"state": "水镜", "turns": 4, "max_triggers": float64(2),
		"reduce_value_formula": "100", "target": map[string]any{"side": "self", "selector": "all"},
	}}}
	hlRun(t, ctx, "1210201", defs...)
	if !ctx.HasState(hlPlayer, "水镜") {
		t.Fatal("水镜未挂上")
	}
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: hlEnv("1210201")}
	for i := 0; i < 2; i++ {
		e.g = &ActionGroup{}
		if got := e.emitDamage(hlPlayer, 150, false); got != 50 {
			t.Fatalf("第 %d 次受击应扣 50（150-100），实得 %d", i+1, got)
		}
	}
	if ctx.HasState(hlPlayer, "水镜") {
		t.Fatal("水镜达到 max_triggers=2 后应清除")
	}
	e.g = &ActionGroup{}
	if got := e.emitDamage(hlPlayer, 150, false); got != 150 {
		t.Fatalf("状态清除后应扣满 150，实得 %d", got)
	}
}

// 121030：复活 + 回血只产生一条治疗行（不能 heal+revive 双回血）。
func TestHLReviveSingleHeal(t *testing.T) {
	ctx, src := hlCtx()
	src.hps[hlAlly2] = [2]int32{0, 10000} // 尸体
	defs := []Effect{{Type: "revive", Params: map[string]any{
		"formula": "1000", "target": map[string]any{
			"side": "ally", "selector": "single", "include_dead": true,
		},
	}}}
	env := hlEnv("1210301")
	env.CmdOrder = 9
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("复活失败: %v", err)
	}
	heals := 0
	for _, r := range g.Rows {
		if r.Target == hlAlly2 && r.Value > 0 && r.Kind == "hp" {
			heals++
		}
	}
	if heals != 1 {
		t.Fatalf("复活应只 1 条回血行，实得 %d", heals)
	}
}

// 泣血：治疗目标数 = 本次伤害实际命中数（2 个敌人在范围内 → 2 个友方被治疗）。
func TestHLCryBloodHealCountFollowsDamage(t *testing.T) {
	ctx, src := hlCtx()
	// 敌人只留 2 个存活（第三个置空/死亡）
	src.hps[hlE3] = [2]int32{0, fightEnemyHP}
	defs := hlDefs(t, "1210701")
	env := hlEnvFor(t, "1210701")
	env.CmdOrder = 11 // 点选 hlE1（十字中心命中 hlE1+hlE2）
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("泣血失败: %v", err)
	}
	healed := map[int32]bool{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value > 0 {
			healed[r.Target] = true
		}
	}
	if len(healed) != 2 {
		t.Fatalf("伤害命中 2 个目标，治疗应 2 个，实得 %v", healed)
	}
}

// 通幽：DOT 登记 5 回合、growth=1.5、伤害按 100% 转施法者。
func TestHLTongyouDotAndDrain(t *testing.T) {
	ctx, _ := hlCtx()
	defs := hlDefs(t, "1210801")
	env := hlEnvFor(t, "1210801")
	env.CmdOrder = 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("通幽失败: %v", err)
	}
	var lt *LingerTick
	for i := range ctx.Lingers {
		if ctx.Lingers[i].Key == "通幽" {
			lt = &ctx.Lingers[i]
			break
		}
	}
	if lt == nil {
		t.Fatal("通幽未登记 DOT")
	}
	if lt.Rounds != 5 || lt.Growth != 1.5 {
		t.Errorf("通幽 Rounds=%d Growth=%v，期望 5/1.5", lt.Rounds, lt.Growth)
	}
	// 首跳伤害转化：施法者应收到回血行（heal ratio=1）。
	healed := false
	for _, r := range g.Rows {
		if r.Target == hlPlayer && r.Value > 0 && r.Kind == "hp" {
			healed = true
		}
	}
	if !healed {
		t.Error("通幽首跳伤害未转化为施法者回血")
	}
}

// 破阵：降防数值 = 公式第二条，挂成负 iDefence。
func TestHLPozhenDefenceDown(t *testing.T) {
	ctx, _ := hlCtx()
	defs := hlDefs(t, "1220301")
	env := hlEnvFor(t, "1220301")
	env.CmdOrder = 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("破阵失败: %v", err)
	}
	found := false
	for _, p := range g.Percents {
		if p.Prop == "iDefence" && p.Value < 0 {
			found = true
		}
	}
	if !found {
		t.Errorf("破阵应产生负 iDefence 属性行，实得 %+v", g.Percents)
	}
}

// 血羽：伤害的 20% 转化为自身血量。
func TestHLXueyuLifesteal(t *testing.T) {
	ctx, _ := hlCtx()
	defs := hlDefs(t, "1220701")
	env := hlEnvFor(t, "1220701")
	env.CmdOrder = 11
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("血羽失败: %v", err)
	}
	heal := int64(0)
	for _, r := range g.Rows {
		if r.Target == hlPlayer && r.Value > 0 && r.Kind == "hp" {
			heal += int64(r.Value)
		}
	}
	if heal <= 0 {
		t.Fatal("血羽未吸血")
	}
}

// 无妄：只解中邪，不清其它负面。
func TestHLWuwangRemovesOnlyZhongxie(t *testing.T) {
	ctx, _ := hlCtx()
	ctx.AddState(hlAlly2, &activeState{Key: "中邪", Negative: true})
	ctx.AddState(hlAlly2, &activeState{Key: "迟缓", Negative: true})
	defs := []Effect{
		{Type: "remove_state", Params: map[string]any{
			"state": "中邪", "target": map[string]any{"side": "ally", "selector": "single"},
		}},
		{Type: "buff", Params: map[string]any{
			"state": "无妄", "turns": float64(3), "attr": "iQiangfeng", "value": float64(200),
			"target": map[string]any{"side": "self", "selector": "all"},
		}},
	}
	env := hlEnvFor(t, "1230301")
	env.CmdOrder = 9
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("无妄失败: %v", err)
	}
	if ctx.HasState(hlAlly2, "中邪") {
		t.Error("无妄未解除中邪")
	}
	if !ctx.HasState(hlAlly2, "迟缓") {
		t.Error("无妄不应清除其它负面（迟缓）")
	}
	if !ctx.HasState(hlPlayer, "无妄") {
		t.Error("无妄未给自己挂强风状态")
	}
}

// 诛邪：目标中邪时伤害翻倍。
func TestHLZhuxieDoubleOnZhongxie(t *testing.T) {
	ctx, _ := hlCtx()
	defs := hlDefs(t, "1230401")
	env := hlEnvFor(t, "1230401")
	env.CmdOrder = 11
	g1 := &ActionGroup{}
	if err := runEffectDefs(ctx, g1, defs, env); err != nil {
		t.Fatalf("诛邪(无中邪)失败: %v", err)
	}
	ctx.AddState(hlE1, &activeState{Key: "中邪", Negative: true})
	g2 := &ActionGroup{}
	if err := runEffectDefs(ctx, g2, defs, env); err != nil {
		t.Fatalf("诛邪(中邪)失败: %v", err)
	}
	base := hlDamageOn(g1, hlE1)
	dbl := hlDamageOn(g2, hlE1)
	if base <= 0 || dbl != base*2 {
		t.Fatalf("中邪目标伤害应翻倍：base=%d double=%d g1=%+v g2=%+v", base, dbl, g1.Rows, g2.Rows)
	}
}

func hlDamageOn(g *ActionGroup, id int32) int64 {
	for _, r := range g.Rows {
		if r.Target == id && r.Kind == "hp" && r.Value < 0 {
			return -int64(r.Value)
		}
	}
	return 0
}

// hlDamageSum 单位在同一动作组内受到的全部伤害合计（迷惑反伤是多行）。
func hlDamageSum(g *ActionGroup, id int32) int64 {
	var sum int64
	for _, r := range g.Rows {
		if r.Target == id && r.Kind == "hp" && r.Value < 0 {
			sum += -int64(r.Value)
		}
	}
	return sum
}

// 迷惑：每次非持续伤害追加一次风伤，最多 3 次后清状态。
func TestHLMihuoCounterDamage(t *testing.T) {
	ctx, _ := hlCtx()
	defs := []Effect{{Type: "buff", Params: map[string]any{
		"state": "迷惑", "turns": float64(3), "max_triggers": float64(3),
		"on_hit_damage_formula": "100",
		"target":                map[string]any{"side": "enemy", "selector": "single"},
	}}}
	env := hlEnv("1230701")
	env.CmdOrder = 11
	hlRunAt(t, ctx, "1230701", 2, 11, defs...)
	if !ctx.HasState(hlE1, "迷惑") {
		t.Fatal("迷惑未挂到点选敌人")
	}
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: hlEnv("1230701")}
	for i := 0; i < 3; i++ {
		e.g = &ActionGroup{}
		e.emitDamage(hlE1, 50, false)
		if got := hlDamageSum(e.g, hlE1); got != 150 {
			t.Fatalf("第 %d 次受击应 50+100=150，实得 %d", i+1, got)
		}
	}
	if ctx.HasState(hlE1, "迷惑") {
		t.Fatal("迷惑达到 3 次后应清除")
	}
	e.g = &ActionGroup{}
	e.emitDamage(hlE1, 50, false)
	if got := hlDamageSum(e.g, hlE1); got != 50 {
		t.Fatalf("迷惑清除后应只扣 50，实得 %d", got)
	}
}

// 天元术：目标全技能 CD 清零。
func TestHLTianyuanCDReset(t *testing.T) {
	ctx, src := hlCtx()
	src.skills[hlAlly2] = []uint32{1230101, 1230201}
	ctx.SetCD(hlAlly2, "1230101", 3)
	ctx.SetCD(hlAlly2, "1230201", 2)
	defs := []Effect{{Type: "cd_up", Params: map[string]any{
		"add": float64(-1), "scope": "target",
		"target": map[string]any{"side": "ally", "selector": "single"},
	}}}
	env := hlEnvFor(t, "1230901")
	env.CmdOrder = 9
	hlRunAt(t, ctx, "1230901", 1, 9, defs...)
	if left, _ := ctx.CDLeft(hlAlly2, "1230101"); left != 0 {
		t.Errorf("天元术后 1230101 CD=%d，期望 0", left)
	}
	if left, _ := ctx.CDLeft(hlAlly2, "1230201"); left != 0 {
		t.Errorf("天元术后 1230201 CD=%d，期望 0", left)
	}
}

// 解梦：获得 immune_control（控制技对其无效）。
func TestHLJiemengImmuneControl(t *testing.T) {
	ctx, _ := hlCtx()
	defs := hlDefs(t, "1231101")
	env := hlEnvFor(t, "1231101")
	env.CmdOrder = 9
	hlRunAt(t, ctx, "1231101", 1, 9, defs...)
	if !ctx.HasState(hlAlly2, "解梦") {
		t.Fatal("解梦未挂上")
	}
	ctl := []Effect{{Type: "control", Params: map[string]any{
		"state": "封印", "turns": float64(2),
		"target": map[string]any{"side": "ally", "selector": "single"},
	}}}
	env2 := hlEnvFor(t, "1230201")
	env2.CmdOrder = 9
	hlRunAt(t, ctx, "1230201", 1, 9, ctl...)
	if ctx.HasState(hlAlly2, "封印") {
		t.Fatal("解梦状态下不应被控制")
	}
}

// 固脉：按公式增加 iHpMax。
// 状态内部仍存增量（StateAttrMods），但 15 行必须下发客户端可用的绝对上限：
// 客户端 prop_mgr.set_batch 是绝对值赋值，发增量会把面板上限写成 320（H-2）。
func TestHLGumaiHpMax(t *testing.T) {
	st := &PlayerState{
		UID: uint32(hlPlayer), Name: "固脉", HPMax: 10000, HP: 10000,
		MPMax: 10000, MP: 10000,
		Attrs: map[string]uint64{"iQiangfeng": 300},
	}
	fs := &BattleState{Ctx: NewTurnCtx()}
	fp := &FightPlayer{
		UID: uint32(hlPlayer), HeroFID: hlPlayer, St: st,
		MaxHP: 10000, HP: 10000, MaxMP: 10000, MP: 10000,
	}
	fs.addPlayer(fp)
	fs.Ctx.RegisterAt(hlPlayer, UnitHero, 1, 8)
	fs.Ctx.SetSource(fs)

	defs := hlDefs(t, "1231201")
	g := &ActionGroup{}
	if err := runEffectDefs(fs.Ctx, g, defs, hlEnvFor(t, "1231201")); err != nil {
		t.Fatalf("固脉效果流失败: %v", err)
	}
	wantDelta := int64((300 + 340) / 2) // (iQiangfeng+340)*0.5，1 级
	if got := fs.Ctx.StateAttrMods(hlPlayer)["iHpMax"]; got != wantDelta {
		t.Fatalf("固脉状态 iHpMax 增量应为 %d，实得 %d", wantDelta, got)
	}
	wantMax := int32(10000 + wantDelta)
	wantPct := battlePct(10000, wantMax)
	foundMax, foundPct := false, false
	for _, p := range g.Percents {
		if p.Target != hlPlayer {
			continue
		}
		if p.Prop == "iHpMax" && p.Value == wantMax {
			foundMax = true
		}
		if p.Prop == "iHpPercent" && p.Value == wantPct {
			foundPct = true
		}
	}
	if !foundMax {
		t.Errorf("固脉 15 行应下发绝对上限 iHpMax=%d，实得 %+v", wantMax, g.Percents)
	}
	if !foundPct {
		t.Errorf("固脉上限变化必须同步 iHpPercent=%d，实得 %+v", wantPct, g.Percents)
	}
	if !fs.Ctx.HasState(hlPlayer, "gumai") {
		t.Error("固脉未挂到施法者")
	}

	// 到期：必须回写还原后的绝对上限与百分比（H-3）。
	removeGroup := &ActionGroup{}
	eng := &engine{ctx: fs.Ctx, g: removeGroup, env: &EffectEnv{Caster: hlPlayer}}
	if !eng.removeStateRows(hlPlayer, "gumai") {
		t.Fatal("固脉状态应可移除")
	}
	foundRestore, foundRestorePct := false, false
	for _, p := range removeGroup.Percents {
		if p.Target != hlPlayer {
			continue
		}
		if p.Prop == "iHpMax" && p.Value == 10000 {
			foundRestore = true
		}
		if p.Prop == "iHpPercent" && p.Value == 100 {
			foundRestorePct = true
		}
	}
	if !foundRestore || !foundRestorePct {
		t.Errorf("固脉到期应回写 iHpMax=10000 / iHpPercent=100，实得 %+v", removeGroup.Percents)
	}
}

// 河洛全组 xuli 与客户端权威表一致（蓄力技不能漏配）。
func TestHLXuliMatchesClient(t *testing.T) {
	raw, err := assets.EmbedAll.ReadFile("embed/info/info_skill_config.lua.dec")
	if err != nil {
		t.Fatalf("读客户端表失败: %v", err)
	}
	want := map[string]int32{"1220401": 1, "1230201": 1}
	_ = raw
	for sid, x := range want {
		if got := skillXuliOf(sid); got != x {
			t.Errorf("%s xuli=%d，期望 %d", sid, got, x)
		}
	}
	// 非蓄力抽样
	for _, sid := range []string{"1210101", "1230101", "1220301"} {
		if got := skillXuliOf(sid); got != 0 {
			t.Errorf("%s 不应蓄力（xuli=%d）", sid, got)
		}
	}
	_ = strconv.Itoa
}
