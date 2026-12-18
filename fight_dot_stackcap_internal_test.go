package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"testing"
	"time"
)

// 九黎 131 巫毒系回归（2026-12-15 用户报告）：
//   1. 蝎子蛊对**已中该状态**的目标补发时，既没有 instant 首跳、也不刷新回合数；
//   2. 钻心蛊层数/伤害无上限，无限翻倍叠加。
// 用户口径：层数上限默认取 desc 写的最大持续回合数（turns），数据显式
// max_layers 时以它为准；不管刷新几次都不得突破。

// TestDotRecastEmitsInstantAndRefreshesTurns 蝎子蛊：目标已带同名 dot 时补发
// 必须 (a) 结算 instant 首跳（产生伤害行）、(b) 把 linger.Rounds 与状态表
// turns 一起刷回满回合。
func TestDotRecastEmitsInstantAndRefreshesTurns(t *testing.T) {
	ctx := newEffectCtx(307)
	// 与 skills_data.json 1310101~1310105 一致：dot / 蝎子蛊 / turns=3 / instant。
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "蝎子蛊", "turns": float64(3), "instant": true,
	}}
	scope := map[string]uint64{"iAttack": 307}
	g1 := &ActionGroup{}
	if err := applyEffect(ctx, g1, eff, "1310101", scope, 900001); err != nil {
		t.Fatalf("首次施放: %v", err)
	}
	if len(g1.Rows) == 0 {
		t.Fatal("首次施放应有 instant 首跳伤害行")
	}
	// 模拟「快到期时补一发」
	ctx.Lingers[0].Rounds = 1
	ctx.FindState(900001, "蝎子蛊").Turns = 1

	g2 := &ActionGroup{}
	if err := applyEffect(ctx, g2, eff, "1310101", scope, 900001); err != nil {
		t.Fatalf("补发: %v", err)
	}
	if dmg := dotRowsDamage(*g2); dmg <= 0 {
		t.Fatalf("补发应有 instant 首跳伤害（实得 %d 行）", len(g2.Rows))
	}
	lt := ctx.Lingers[0]
	if lt.Rounds != 3 {
		t.Fatalf("补发后 linger.Rounds=%d，want 3（续期）", lt.Rounds)
	}
	st := ctx.FindState(900001, "蝎子蛊")
	if st == nil || st.Turns != 3 {
		t.Fatalf("补发后状态表 turns=%v，want 3（传染/驱散按它判定）", st)
	}
}

// TestDotLayerCapDefaultsToTurns 蝎子蛊 turns=3 且数据无 max_layers：连打 8 次
// 层数最多 3 层（旧实现每发 +1 层，跳伤按层数乘 → 表现成无限叠加）。
func TestDotLayerCapDefaultsToTurns(t *testing.T) {
	ctx := newEffectCtx(307)
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "蝎子蛊", "turns": float64(3), "instant": true,
	}}
	scope := map[string]uint64{"iAttack": 307}
	for i := 0; i < 8; i++ {
		if err := applyEffect(ctx, &ActionGroup{}, eff, "1310101", scope, 900001); err != nil {
			t.Fatalf("第 %d 次施放: %v", i+1, err)
		}
	}
	if got := ctx.Lingers[0].Layers; got != 3 {
		t.Fatalf("蝎子蛊层数封顶 turns=3，实得 %d", got)
	}
}

// TestDotMaxLayersOverridesTurns 反噬 desc「最多叠加4层」而 turns=2：显式
// max_layers 优先于默认的 turns 上限。
func TestDotMaxLayersOverridesTurns(t *testing.T) {
	ctx := newEffectCtx(307)
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*1", "state": "反噬", "turns": float64(2), "max_layers": float64(4),
	}}
	scope := map[string]uint64{"iAttack": 307}
	for i := 0; i < 8; i++ {
		if err := applyEffect(ctx, &ActionGroup{}, eff, "1320301", scope, 900001); err != nil {
			t.Fatalf("第 %d 次施放: %v", i+1, err)
		}
	}
	if got := ctx.Lingers[0].Layers; got != 4 {
		t.Fatalf("反噬 max_layers=4 应封顶 4 层，实得 %d", got)
	}
}

// TestDotLayerUpNoMult 钻心蛊按用户口径（2026-12-15）：「每跳伤害 = 基值 ×
// 层数」，层数由回合驱动（每回合 +1、封顶 6），不再有翻倍乘数。补发只续期，
// 既不额外加层也不把层数打回 1，乘数恒为 0。
func TestDotLayerUpNoMult(t *testing.T) {
	ctx := newEffectCtx(307)
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "钻心蛊", "turns": float64(6), "instant": true,
		"layer_up_per_turn": float64(1),
	}}
	scope := map[string]uint64{"iAttack": 307}
	for i := 0; i < 10; i++ {
		if err := applyEffect(ctx, &ActionGroup{}, eff, "1310401", scope, 900001); err != nil {
			t.Fatalf("第 %d 次施放: %v", i+1, err)
		}
	}
	lt := ctx.Lingers[0]
	if lt.Layers != 1 {
		t.Fatalf("层数由回合驱动，补发不应加层（want 1），实得 %d", lt.Layers)
	}
	if !lt.LayerUp || lt.LayerCap != 6 {
		t.Fatalf("应登记 LayerUp 且上限 6，实得 LayerUp=%v LayerCap=%d", lt.LayerUp, lt.LayerCap)
	}
	if lt.Growth != 0 || lt.MaxMult != 0 {
		t.Fatalf("钻心蛊不应再有递增乘数，实得 Growth=%v MaxMult=%v", lt.Growth, lt.MaxMult)
	}
}

// TestDotLayerUpRampPerRound 回合末每跳 = 基值 × 层数：第 1 跳 1 倍、第 2 跳
// 2 倍……第 6 跳 6 倍，层数封顶 6 后不再增长。
func TestDotLayerUpRampPerRound(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	fs := sess.battle
	// 目标血量拉高，保证 6 跳不会被打死（本用例只验证层数与每跳倍率）。
	fs.Enemies[0].HP = 100000000
	fs.Enemies[0].MaxHP = 100000000

	g := &ActionGroup{}
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "钻心蛊", "turns": float64(6), "instant": true,
		"layer_up_per_turn": float64(1),
	}}
	if err := applyEffect(fs.Ctx, g, eff, "1310401", map[string]uint64{"iAttack": 307}, int32(fs.Enemies[0].ID)); err != nil {
		t.Fatalf("钻心蛊登记: %v", err)
	}

	tables := mustFightTables(t)
	target := int32(fs.Enemies[0].ID)
	var dmgs []int64
	var layers []int32
	for i := 0; i < 8; i++ {
		p := srv.Fight().tickLingers(sess, tables)
		if p == nil || len(p.Groups) == 0 {
			break
		}
		d, _ := xkRowsHP(p.Groups[0])
		dmgs = append(dmgs, d)
		st := fs.Ctx.FindState(target, "钻心蛊")
		if st == nil {
			break
		}
		layers = append(layers, st.Layers)
	}
	if len(dmgs) < 6 {
		t.Fatalf("应至少跳 6 次，实得 %d（damage=%v layers=%v）", len(dmgs), dmgs, layers)
	}
	// 第 n 跳 = 基值 × n，层数每回合 +1 且封顶 6。
	for i := 0; i < 6; i++ {
		want := dmgs[0] * int64(i+1)
		if dmgs[i] != want {
			t.Fatalf("第 %d 跳应为基值×%d=%d，实得 %d（全量 %v）", i+1, i+1, want, dmgs[i], dmgs)
		}
	}
	for i, l := range layers {
		want := int32(i + 2)
		if want > 6 {
			want = 6
		}
		if l != want {
			t.Fatalf("第 %d 跳后层数应为 %d，实得 %d（全量 %v）", i+1, want, l, layers)
		}
	}
}

// TestDotLayerUpData 数据口径守卫：钻心蛊 131040 必须声明 layer_up_per_turn=1
// 且不再带 growth（每跳 = 基值 × 层数，层数每回合 +1、上限 = turns=6）。
func TestDotLayerUpData(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	zx := data.ByGroup["131040"]
	if zx == nil || len(zx.EffectDefs) == 0 {
		t.Fatal("131040 缺 effect_defs")
	}
	p := zx.EffectDefs[0].Params
	if v, ok := effInt(p, "layer_up_per_turn"); !ok || v != 1 {
		t.Fatalf("钻心蛊应 layer_up_per_turn=1，实得 %v", p["layer_up_per_turn"])
	}
	if v, ok := p["growth"]; ok {
		t.Fatalf("钻心蛊不应再有 growth（每跳只按层数乘），实得 %v", v)
	}
	if got, _ := p["turns"].(float64); int(got) != 6 {
		t.Fatalf("钻心蛊 turns=%v，期望 6（层数上限）", p["turns"])
	}
}

// TestDotGrowthSingleInstance 乘数型 dot（通幽 desc「每回合提高50%」）：单实例
// 不叠层，跳伤只走乘数（封顶 Growth^(turns-1)），避免「层数 × 乘数」双算。
func TestDotGrowthSingleInstance(t *testing.T) {
	ctx := newEffectCtx(307)
	eff := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*1", "state": "通幽", "turns": float64(5), "instant": true,
		"growth": 1.5,
	}}
	scope := map[string]uint64{"iAttack": 307}
	for i := 0; i < 6; i++ {
		if err := applyEffect(ctx, &ActionGroup{}, eff, "1210801", scope, 900001); err != nil {
			t.Fatalf("第 %d 次施放: %v", i+1, err)
		}
	}
	lt := ctx.Lingers[0]
	if lt.Layers != 1 {
		t.Fatalf("乘数型 dot 不叠层（want 1），实得 %d", lt.Layers)
	}
	want := 1.0
	for i := 0; i < 4; i++ {
		want *= 1.5
	}
	if lt.MaxMult < want-0.001 || lt.MaxMult > want+0.001 {
		t.Fatalf("通幽乘数上限应为 1.5^4≈%.2f，实得 %v", want, lt.MaxMult)
	}
}

// TestDotLowerTierRecastKeepsLayers 见血封喉叠到 5 层的毒箭，被百步穿杨（同状态、
// 数据无 max_layers、turns=3）补发时保持 5 层，只是不再继续涨，不能被"打回 3 层"。
func TestDotLowerTierRecastKeepsLayers(t *testing.T) {
	ctx := newEffectCtx(307)
	scope := map[string]uint64{"iAttack": 307}
	deep := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)/3", "state": "毒箭", "turns": float64(3), "max_layers": float64(5),
	}}
	for i := 0; i < 6; i++ {
		if err := applyEffect(ctx, &ActionGroup{}, deep, "1430601", scope, 900001); err != nil {
			t.Fatalf("见血封喉第 %d 次: %v", i+1, err)
		}
	}
	if got := ctx.Lingers[0].Layers; got != 5 {
		t.Fatalf("见血封喉应叠到 5 层，实得 %d", got)
	}
	plain := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)/3", "state": "毒箭", "turns": float64(3),
	}}
	if err := applyEffect(ctx, &ActionGroup{}, plain, "1430101", scope, 900001); err != nil {
		t.Fatalf("百步穿杨补发: %v", err)
	}
	if got := ctx.Lingers[0].Layers; got != 5 {
		t.Fatalf("低档补发不应把 5 层打回（want 5），实得 %d", got)
	}
}

// TestDotAddonLayerRows 客户端「叠加层数：%s」靠 52 行 param_list 渲染：
//   - 首挂要带一条 52（否则右键单位只看到回合数）；
//   - 补发要 50 + 52 各一条（合成一条会被 composer 当 Params-only，50 被吞 →
//     回合数不刷新）；
//   - 乘数型 dot（通幽，desc_ex 是星图文案）不得发 52。
func TestDotAddonLayerRows(t *testing.T) {
	countAddons := func(g *ActionGroup) (fifty, fiftyTwo int) {
		for _, a := range g.Addons {
			switch {
			case a.Clear:
			case len(a.Params) > 0:
				fiftyTwo++
			default:
				fifty++
			}
		}
		return
	}
	ctx := newEffectCtx(307)
	scope := map[string]uint64{"iAttack": 307}
	dot := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*2", "state": "蝎子蛊", "turns": float64(3), "instant": true,
	}}
	g1 := &ActionGroup{}
	if err := applyEffect(ctx, g1, dot, "1310101", scope, 900001); err != nil {
		t.Fatalf("首挂: %v", err)
	}
	if f, ft := countAddons(g1); ft != 1 || f != 1 {
		t.Fatalf("首挂应 1 条 50 + 1 条 52，实得 50=%d 52=%d", f, ft)
	}
	g2 := &ActionGroup{}
	if err := applyEffect(ctx, g2, dot, "1310101", scope, 900001); err != nil {
		t.Fatalf("补发: %v", err)
	}
	if f, ft := countAddons(g2); f != 1 || ft != 1 {
		t.Fatalf("补发应 1 条 50（续期）+ 1 条 52（层数），实得 50=%d 52=%d", f, ft)
	}

	// 通幽（growth 乘数型）：不应发 52，否则客户端把层数填进星图文案。
	ctx2 := newEffectCtx(307)
	ty := Effect{Type: "dot", Params: map[string]any{
		"formula": "#k(iAttack)*1", "state": "通幽", "turns": float64(5), "instant": true,
		"growth": 1.5,
	}}
	g3 := &ActionGroup{}
	if err := applyEffect(ctx2, g3, ty, "1210801", scope, 900001); err != nil {
		t.Fatalf("通幽: %v", err)
	}
	if _, ft := countAddons(g3); ft != 0 {
		t.Fatalf("乘数型 dot 不应发 52 层数行，实得 %d 条", ft)
	}
}

// dotRowsDamage 汇总一个动作组的伤害合计（hp 行负值）。
func dotRowsDamage(g ActionGroup) int64 {
	dmg, _ := xkRowsHP(g)
	return dmg
}
