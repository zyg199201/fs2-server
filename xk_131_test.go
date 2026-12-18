package fs2server

// xk_131_test.go —— 九黎 131 巫毒系保真修复的守卫测试。
//
// 依据：
//   - 交接流程 docs/门派技能保真修复流程-交接文档.md（阶段 6 守卫测试）
//   - 断言表 tmp/jl_team/03_assertions.md
//
// 覆盖：数据断言（回合/目标形状/被动/倍率）+ 行为断言（传染集合复制、
// 重劫累计、尸爆禁复活、掠骨入账算法、万虫蛊倍率随级）。
// 测试以 desc 与客户端权威表（info_skill_config.lua.dec）为准，不迎合实现。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- 1. 数据保真 ----------

func TestJL131DataFidelity(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 钻心蛊：客户端 bout_last=6（info_skill_config 29350），旧数据 3。
	zx := data.ByGroup["131040"]
	if zx == nil || len(zx.EffectDefs) == 0 {
		t.Fatal("131040 缺 effect_defs")
	}
	if got, _ := zx.EffectDefs[0].Params["turns"].(float64); int(got) != 6 {
		t.Fatalf("131040 钻心蛊 turns=%v，期望 6（bout_last）", zx.EffectDefs[0].Params["turns"])
	}
	// 尸爆：bout_last=2，且 desc「尸爆状态下无法复活」→ block_revive。
	sb := data.ByGroup["131100"]
	if sb == nil {
		t.Fatal("131100 缺 by_group")
	}
	var found bool
	for _, d := range sb.EffectDefs {
		if d.Type != "debuff" || d.Params["state"] != "尸爆" {
			continue
		}
		found = true
		if got, _ := d.Params["turns"].(float64); int(got) != 2 {
			t.Fatalf("131100 尸爆 turns=%v，期望 2", d.Params["turns"])
		}
		if b, _ := d.Params["block_revive"].(bool); !b {
			t.Fatal("131100 尸爆缺 block_revive（desc：此状态下无法被复活）")
		}
	}
	if !found {
		t.Fatal("131100 缺尸爆 debuff 声明")
	}
	// 传染：三级范围不同（左右2单位 / 十字 / 3×3），copy_state 用状态集合。
	want := map[string]struct {
		shape string
		axis  string
		count int
	}{
		"1310901": {"line", "row", 3},
		"1310902": {"cross", "", 5},
		"1310903": {"around", "", 9},
	}
	for sid, w := range want {
		s := data.ByID[sid]
		if s == nil {
			t.Fatalf("%s 缺 by_id", sid)
		}
		if got, _ := s.Target["shape"].(string); got != w.shape {
			t.Fatalf("%s shape=%q，期望 %q", sid, got, w.shape)
		}
		if got, _ := s.Target["axis"].(string); got != w.axis {
			t.Fatalf("%s axis=%q，期望 %q", sid, got, w.axis)
		}
		if got, _ := s.Target["count"].(float64); int(got) != w.count {
			t.Fatalf("%s count=%v，期望 %d", sid, s.Target["count"], w.count)
		}
	}
	var copyDef *skillpkg.EffectDef
	for i := range data.ByGroup["131090"].EffectDefs {
		if data.ByGroup["131090"].EffectDefs[i].Type == "copy_state" {
			copyDef = &data.ByGroup["131090"].EffectDefs[i]
		}
	}
	if copyDef == nil {
		t.Fatal("131090 缺 copy_state")
	}
	states, _ := copyDef.Params["states"].([]any)
	if len(states) != 3 || states[0] != "蝎子蛊" || states[1] != "钻心蛊" || states[2] != "吸血蛊" {
		t.Fatalf("131090 copy_state.states=%v，期望 [蝎子蛊 钻心蛊 吸血蛊]", copyDef.Params["states"])
	}
	// 掠骨/重劫：组级必须存在（旧表缺组级 → 骷髅无来源、重劫不被登记）。
	for _, g := range []string{"131060", "131110"} {
		if data.ByGroup[g] == nil {
			t.Fatalf("%s 缺 by_group", g)
		}
	}
	caps := map[string]string{"1310601": "8", "1310602": "9", "1310603": "10"}
	for sid, wantCap := range caps {
		s := data.ByID[sid]
		if s == nil || s.Formula == nil || *s.Formula != wantCap || !s.Passive {
			t.Fatalf("%s 应为被动且 formula=%s，实得 %+v", sid, wantCap, s)
		}
	}
	pcts := map[string]string{"1311101": "20", "1311102": "25", "1311103": "30"}
	for sid, wantPct := range pcts {
		s := data.ByID[sid]
		if s == nil || s.Formula == nil || *s.Formula != wantPct {
			t.Fatalf("%s formula 期望 %s，实得 %+v", sid, wantPct, s)
		}
		if !s.Passive {
			t.Fatalf("%s 必须 passive=true（旧表 false → 开战不登记被动，机制不生效）", sid)
		}
	}
	// 万虫蛊倍率随级：3.0/3.1/3.3/3.3。
	for _, d := range data.ByGroup["131080"].EffectDefs {
		if d.Type != "damage" {
			continue
		}
		rs, _ := d.Params["resource_scale"].(map[string]any)
		arr, _ := rs["to_by_grade"].([]any)
		if len(arr) != 4 {
			t.Fatalf("131080 to_by_grade=%v，期望 4 档", rs["to_by_grade"])
		}
		for i, want := range []float64{3.0, 3.1, 3.3, 3.3} {
			if arr[i].(float64) != want {
				t.Fatalf("131080 to_by_grade[%d]=%v，期望 %v", i, arr[i], want)
			}
		}
	}
}

// ---------- 2. 传染：按状态集合复制 + 刷新源 ----------

func TestJL131CopyStateCollection(t *testing.T) {
	ctx := newAttackCtx(307)
	g := &ActionGroup{}
	scope := map[string]uint64{"iQiangdi": 100}
	// 点选目标 900001 的蝎子蛊已跳了 3 跳（剩 3 回合），原始登记 6 回合。
	ctx.AddLinger(LingerTick{Target: 900001, Key: "蝎子蛊",
		Formula: "(#k(iQiangdi)+111)*0.3", Rounds: 3, Scope: scope, Layers: 1})
	ctx.AddState(900001, &activeState{Key: "蝎子蛊", Turns: 6, Negative: true})
	// 900002 已经带 1 层蝎子蛊（只剩 2 回合）：传染应只续期，不得叠到 2 层
	// （2026-12-03 真机：叠层后每跳 589→1178，与 desc「获得效果并刷新回合」不符）。
	ctx.AddLinger(LingerTick{Target: 900002, Key: "蝎子蛊",
		Formula: "(#k(iQiangdi)+111)*0.3", Rounds: 2, Scope: scope, Layers: 1})
	ctx.AddState(900002, &activeState{Key: "蝎子蛊", Turns: 6, Negative: true})
	// 源还带吸血蛊（易伤 20%）：传染要把易伤一起传播给周围，且保留 vulnerable
	// 参数（只当纯 dot 复制会丢参数 → 复制出来的易伤不生效）。
	ctx.AddLinger(LingerTick{Target: 900001, Key: "吸血蛊", Rounds: 2, Scope: scope})
	ctx.AddState(900001, &activeState{Key: "吸血蛊", Turns: 4, Negative: true,
		Params: map[string]any{"vulnerable": float64(20)}})
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1310903", Scope: scope, CmdForce: 2, CmdOrder: 13,
		GroupSpec: parseTargetSpec(map[string]any{
			"side": "enemy", "selector": "area", "shape": "around",
			"w": float64(3), "h": float64(3), "count": float64(9),
		}),
	}}
	if err := e.applyCopyState(Effect{Type: "copy_state", Params: map[string]any{
		"states":         []any{"蝎子蛊", "钻心蛊", "吸血蛊"},
		"refresh_source": true,
	}}); err != nil {
		t.Fatalf("applyCopyState: %v", err)
	}
	var copied, src int32
	var copiedLayers int32
	for _, lt := range ctx.Lingers {
		if lt.Key != "蝎子蛊" {
			continue
		}
		switch lt.Target {
		case 900002:
			copied, copiedLayers = lt.Rounds, lt.Layers
		case 900001:
			src = lt.Rounds
		}
	}
	if copied != 6 {
		t.Fatalf("周围目标应获得蝎子蛊且回合刷新为原始 6，实得 %d", copied)
	}
	if copiedLayers != 1 {
		t.Fatalf("已有蝎子蛊的目标只应续期、不得叠层，实得 %d 层", copiedLayers)
	}
	// 吸血蛊（易伤）必须传播且带 vulnerable 参数
	st := ctx.FindState(900002, "吸血蛊")
	if st == nil {
		t.Fatal("传染未把吸血蛊传播给周围单位")
	}
	if v, ok := st.Params["vulnerable"].(float64); !ok || v != 20 {
		t.Fatalf("复制的吸血蛊丢失 vulnerable 参数（实得 %v），易伤不会生效", st.Params)
	}
	if st.Turns != 4 {
		t.Fatalf("吸血蛊回合应刷回原始 4，实得 %d", st.Turns)
	}
	if src != 6 {
		t.Fatalf("refresh_source 应把源刷回 6，实得 %d", src)
	}
}

// ---------- 3. 重劫：伤害累计 + 比例冻结 ----------

func TestJL131ChongjieAccumulate(t *testing.T) {
	ctx := newAttackCtx(307)
	ctx.AddState(900002, &activeState{Key: "重劫", Turns: 1, Negative: true})
	ctx.SetChongjiePct(900002, 20)
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1310701", Scope: map[string]uint64{},
		CmdForce: 2, CmdOrder: 8,
	}}
	e.emitDamage(900002, 50, false) // 900002 血量 100，不死
	acc, pct, ok := ctx.ChongjieAcc(900002)
	if !ok || acc != 50 || pct != 20 {
		t.Fatalf("重劫账本 acc=%d pct=%d ok=%v，期望 50/20", acc, pct, ok)
	}
	if len(ctx.ChongjieTargets()) != 1 {
		t.Fatalf("待结算目标数=%d，期望 1", len(ctx.ChongjieTargets()))
	}
	ctx.ClearChongjie(900002)
	if _, _, ok := ctx.ChongjieAcc(900002); ok {
		t.Fatal("结算后账本应清零，防重复追加")
	}
}

// ---------- 4. 重劫：施法触发必须进包（50 行） ----------

// TestJL131ChongjieCastAddon 守卫「重劫状态行必须随施法组下发」。2026-12-03 真机
// 曾出现：追加伤害 162 正常、客户端却没有重劫图标——根因是 applyChongjieOnCast
// 在 plan.Groups 值拷贝之后才 append Addon。这里断言触发时 g.Addons 含 chongjie。
func TestJL131ChongjieCastAddon(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	ctx := newAttackCtx(307)
	ctx.SetPassives(100001, []string{"1311102"}) // 重劫 2 级：25%
	var hit *ActionGroup
	for i := 0; i < 500 && hit == nil; i++ {
		g := &ActionGroup{Rows: []EffectRow{{Target: 900002, Value: -100, Kind: "hp", Hit: true}}}
		applyChongjieOnCast(ctx, g, 100001, "1310401", data)
		for _, a := range g.Addons {
			if a.Target == 900002 && a.Key == "chongjie" {
				hit = g
				break
			}
		}
	}
	if hit == nil {
		t.Fatal("重劫 500 次未触发（33%）或触发后未下发 50 状态行")
	}
	if !ctx.HasState(900002, "重劫") {
		t.Fatal("重劫状态未登记进服务端状态表")
	}
	if acc, pct, ok := ctx.ChongjieAcc(900002); !ok || acc != 100 || pct != 25 {
		t.Fatalf("重劫账本 acc=%d pct=%d ok=%v，期望 100/25（本次技能伤害计入）", acc, pct, ok)
	}
}

// ---------- 5. 尸爆：不可复活 ----------

func TestJL131BlockRevive(t *testing.T) {
	run := func(blocked bool) *ActionGroup {
		ctx := newAttackCtx(307)
		ctx.src.(*stubUnitSource).hps[100001] = [2]int32{0, 12800}
		if blocked {
			ctx.MarkBlockRevive(100001)
		}
		g := &ActionGroup{}
		e := &engine{ctx: ctx, g: g, env: &EffectEnv{
			Caster: 100001, SkillID: "1320201", Scope: map[string]uint64{},
			CmdForce: 1, CmdOrder: 8,
			GroupSpec: parseTargetSpec(map[string]any{
				"side": "ally", "selector": "single", "include_dead": true,
			}),
		}}
		if err := e.applyRevive(Effect{Type: "revive", Params: map[string]any{"formula": "100"}}); err != nil {
			t.Fatalf("applyRevive: %v", err)
		}
		return g
	}
	if g := run(true); len(g.Rows) != 0 || len(g.Addons) != 0 {
		t.Fatalf("尸爆锁定后不得复活，实得 rows=%d addons=%d", len(g.Rows), len(g.Addons))
	}
	if g := run(false); len(g.Rows) == 0 {
		t.Fatal("未锁定时应正常复活（对照组失效，说明改动误伤正常复活）")
	}
}

// ---------- 5. 掠骨：入账增量与上限 ----------

func TestJL131SkullLedger(t *testing.T) {
	ctx := newAttackCtx(307)
	ctx.SetPassives(100001, []string{"1310603"})
	ctx.SetResourceCap(100001, "skull", 10)
	if got := ctx.HoldersOfPassive("131060"); len(got) != 1 || got[0] != 100001 {
		t.Fatalf("HoldersOfPassive=%v，期望 [100001]", got)
	}
	ctx.NoteDeath(900001, 100001, "1310101") // 本系击杀：+1 基础 +1 击杀
	ctx.NoteDeath(900002, 900999, "9999")    // 他人击杀：+1 基础
	events := ctx.TakeDeaths()
	if len(events) != 2 {
		t.Fatalf("死亡事件=%d，期望 2", len(events))
	}
	if got := skullIncrements(events, 100001); got != 3 {
		t.Fatalf("掠骨入账增量=%d，期望 3（基础 2 + 本系击杀 1）", got)
	}
	if got := skullIncrements(events, 100002); got != 2 {
		t.Fatalf("非击杀者增量=%d，期望 2（仅基础）", got)
	}
	ctx.AddResource(100001, "skull", 3)
	ctx.AddResource(100001, "skull", 20) // 超上限：钳到 cap 10
	if got := ctx.ResourceOf(100001, "skull"); got != 10 {
		t.Fatalf("骷髅上限未收口，实得 %d，期望 10（掠骨 3 级）", got)
	}
	if len(ctx.TakeDeaths()) != 0 {
		t.Fatal("TakeDeaths 应取走并清空，防跨回合重复入账")
	}
}

// ---------- 6. 万虫蛊：倍率随技能等级 ----------

func TestJL131WanchongScale(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 8 骷髅：低级（上限 8，倍率 3.0）应吃满 3.0，而不是固定 3.3。
	ctx := newAttackCtx(307)
	ctx.SetResourceCap(100001, "skull", 8)
	ctx.AddResource(100001, "skull", 8)
	g := &ActionGroup{}
	scope := map[string]uint64{"iQiangdi": 0}
	gd := data.ByGroup["131080"]
	defs, err := skillpkg.ResolveEffectFormulas(gd.EffectDefs, data.ByID["1310801"].Formulas)
	if err != nil {
		t.Fatalf("解析 131080 公式: %v", err)
	}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster: 100001, SkillID: "1310801", Scope: scope, CmdForce: 2, CmdOrder: 13,
		GroupSpec: parseTargetSpec(map[string]any{"side": "enemy", "selector": "single"}),
	}}
	for _, d := range defs {
		if err := e.applyOne(d); err != nil {
			t.Fatalf("apply %s: %v", d.Type, err)
		}
	}
	if len(g.Rows) == 0 {
		t.Fatal("万虫蛊未产出伤害行")
	}
	// 基础 = (0+340)*0.6 = 204；8/8 骷髅 ×3.0 = 612。
	if got := -g.Rows[0].Value; got != 612 {
		t.Fatalf("1 级 8 骷髅伤害=%d，期望 612（base204×3.0，固定 3.3 会得 673）", got)
	}
}

// ============================================================================
// 以下为 A~G 七组独立守卫（测试验证工程师验得明补强）：
// 上面 6 条是 smoke 级覆盖；下面按 team-lead 指派的 A~G 口径逐条验证，
// 重点补：三级范围**行为**、状态条数、发包层、33% 概率、全等级倍率、
// 以及 by_id/by_group 副本一致性。期望值一律从 desc/数据推导。
// ============================================================================

// ---------- A. 数据守卫（独立读原始 JSON，不依赖 Go 结构体字段） ----------

type jl131Effect struct {
	Type          string         `json:"type"`
	State         string         `json:"state"`
	States        []any          `json:"states"` // 其它门派有对象形态声明，守卫只读 131 段
	Turns         *int           `json:"turns"`
	RefreshSource bool           `json:"refresh_source"`
	BlockRevive   bool           `json:"block_revive"`
	ResourceScale *jl131ResScale `json:"resource_scale"`
	OnDeath       []jl131Effect  `json:"on_death"`
}

type jl131ResScale struct {
	Resource  string    `json:"resource"`
	From      float64   `json:"from"`
	To        float64   `json:"to"`
	Max       float64   `json:"max"`
	ToByGrade []float64 `json:"to_by_grade"`
}

type jl131Entry struct {
	Name          string         `json:"name"`
	Passive       *bool          `json:"passive"`
	Formula       *string        `json:"formula"`
	Target        map[string]any `json:"target"`
	EffectDefs    []jl131Effect  `json:"effect_defs"`
	EffectsDetail []jl131Effect  `json:"effects_detail"`
}

type jl131SkillsFile struct {
	ByID    map[string]*jl131Entry `json:"by_id"`
	ByGroup map[string]*jl131Entry `json:"by_group"`
}

func jl131LoadSkills(t *testing.T) *jl131SkillsFile {
	t.Helper()
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/skills_data.json")
	if err != nil {
		t.Fatalf("读 skills_data.json 失败: %v", err)
	}
	var out jl131SkillsFile
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解析 skills_data.json 失败: %v", err)
	}
	return &out
}

func jl131FindEffect(defs []jl131Effect, typ string) *jl131Effect {
	for i := range defs {
		if defs[i].Type == typ {
			return &defs[i]
		}
	}
	return nil
}

func jl131WantInt(v *int) string {
	if v == nil {
		return "<缺失>"
	}
	return strconv.Itoa(*v)
}

// TestJL131DataGuards A1~A5：desc 数据落地守卫（含所有等级副本）。
func TestJL131DataGuards(t *testing.T) {
	data := jl131LoadSkills(t)

	// A1 131040 钻心蛊 bout_last=6（29350 行），逐级副本同步
	t.Run("A1_钻心蛊6回合", func(t *testing.T) {
		g := data.ByGroup["131040"]
		if g == nil {
			t.Fatal("by_group 缺 131040")
		}
		dot := jl131FindEffect(g.EffectDefs, "dot")
		if dot == nil {
			t.Fatalf("131040 缺 dot 声明: %+v", g.EffectDefs)
		}
		if dot.Turns == nil || *dot.Turns != 6 {
			t.Errorf("131040 turns=%s，客户端 bout_last=6", jl131WantInt(dot.Turns))
		}
		n := 0
		for id, e := range data.ByID {
			if !strings.HasPrefix(id, "131040") {
				continue
			}
			n++
			d := jl131FindEffect(e.EffectsDetail, "dot")
			if d == nil {
				t.Errorf("by_id %s effects_detail 缺 dot", id)
				continue
			}
			if d.Turns == nil || *d.Turns != 6 {
				t.Errorf("by_id %s dot.turns=%s，应随组级为 6", id, jl131WantInt(d.Turns))
			}
		}
		if n == 0 {
			t.Fatal("by_id 里没有 131040 级条目")
		}
	})

	// A2 131100 尸爆 bout_last=2 + 禁复活 + 死亡爆炸，逐级副本同步
	t.Run("A2_尸爆2回合禁复活", func(t *testing.T) {
		g := data.ByGroup["131100"]
		if g == nil {
			t.Fatal("by_group 缺 131100")
		}
		db := jl131FindEffect(g.EffectDefs, "debuff")
		if db == nil {
			t.Fatalf("131100 缺 debuff 声明: %+v", g.EffectDefs)
		}
		if db.Turns == nil || *db.Turns != 2 {
			t.Errorf("131100 debuff.turns=%s，客户端 bout_last=2", jl131WantInt(db.Turns))
		}
		if !db.BlockRevive {
			t.Error("131100 缺 block_revive=true（desc「尸爆状态下无法复活」）")
		}
		if jl131FindEffect(db.OnDeath, "damage") == nil {
			t.Errorf("131100 on_death 缺 damage（死亡 3×3 爆炸）: %+v", db.OnDeath)
		}
		for id, e := range data.ByID {
			if !strings.HasPrefix(id, "131100") {
				continue
			}
			d := jl131FindEffect(e.EffectsDetail, "debuff")
			if d == nil {
				t.Errorf("by_id %s effects_detail 缺 debuff", id)
				continue
			}
			if d.Turns == nil || *d.Turns != 2 || !d.BlockRevive {
				t.Errorf("by_id %s debuff turns=%s block_revive=%v，应为 2/true",
					id, jl131WantInt(d.Turns), d.BlockRevive)
			}
		}
	})

	// A3 131090 三级范围（29790/29812/29834）+ copy_state 状态集合
	t.Run("A3_传染三级范围", func(t *testing.T) {
		cases := []struct {
			id, desc, shape, axis string
			count, w, h           float64
		}{
			{"1310901", "左右 2 单位", "line", "row", 3, 0, 0},
			{"1310902", "十字 5 格", "cross", "", 5, 0, 0},
			{"1310903", "3×3 共 9 格", "around", "", 9, 3, 3},
		}
		for _, c := range cases {
			e := data.ByID[c.id]
			if e == nil {
				t.Errorf("by_id 缺 %s（%s）", c.id, c.desc)
				continue
			}
			if got, _ := e.Target["shape"].(string); got != c.shape {
				t.Errorf("%s shape=%q，应为 %q（%s）", c.id, got, c.shape, c.desc)
			}
			if got, _ := e.Target["count"].(float64); got != c.count {
				t.Errorf("%s count=%v，应为 %v（%s）", c.id, e.Target["count"], c.count, c.desc)
			}
			if c.axis != "" {
				if got, _ := e.Target["axis"].(string); got != c.axis {
					t.Errorf("%s axis=%q，应为 %q", c.id, got, c.axis)
				}
			}
			if c.w != 0 {
				if got, _ := e.Target["w"].(float64); got != c.w {
					t.Errorf("%s w=%v，应为 %v", c.id, got, c.w)
				}
				if got, _ := e.Target["h"].(float64); got != c.h {
					t.Errorf("%s h=%v，应为 %v", c.id, got, c.h)
				}
			}
			cp := jl131FindEffect(e.EffectsDetail, "copy_state")
			if cp == nil {
				t.Errorf("%s effects_detail 缺 copy_state", c.id)
				continue
			}
			for _, want := range []string{"蝎子蛊", "钻心蛊"} {
				found := false
				for _, s := range cp.States {
					if name, ok := s.(string); ok && name == want {
						found = true
					}
				}
				if !found {
					t.Errorf("%s copy_state.states=%v 缺 %q", c.id, cp.States, want)
				}
			}
			if len(cp.States) == 0 && cp.State == "巫毒" {
				t.Errorf("%s 仍是旧声明 state=巫毒（客户端无此键 → 效果零生效）", c.id)
			}
		}
	})

	// A4 131060/131110 被动组与逐级 formula（8/9/10、20/25/30）
	t.Run("A4_新增被动", func(t *testing.T) {
		if data.ByGroup["131060"] == nil {
			t.Error("by_group 缺 131060（掠骨）——骷髅无来源")
		}
		if data.ByGroup["131110"] == nil {
			t.Error("by_group 缺 131110（重劫）——机制零生效")
		}
		for _, c := range []struct{ id, cap string }{
			{"1310601", "8"}, {"1310602", "9"}, {"1310603", "10"},
		} {
			e := data.ByID[c.id]
			if e == nil {
				t.Errorf("by_id 缺 %s", c.id)
				continue
			}
			if e.Formula == nil || *e.Formula != c.cap {
				t.Errorf("%s 掠骨 formula=%v，应为 %s（desc 上限 8/9/10）", c.id, e.Formula, c.cap)
			}
			if e.Passive == nil || !*e.Passive {
				t.Errorf("%s 掠骨 passive 应为 true", c.id)
			}
		}
		for _, c := range []struct{ id, pct string }{
			{"1311101", "20"}, {"1311102", "25"}, {"1311103", "30"},
		} {
			e := data.ByID[c.id]
			if e == nil {
				t.Errorf("by_id 缺 %s", c.id)
				continue
			}
			if e.Formula == nil || *e.Formula != c.pct {
				t.Errorf("%s 重劫 formula=%v，应为 %s%%", c.id, e.Formula, c.pct)
			}
			if e.Passive == nil || !*e.Passive {
				t.Errorf("%s 重劫 passive 应为 true（曾误写 false → 开战不登记）", c.id)
			}
		}
	})

	// A5 131080 to_by_grade=[3.0,3.1,3.3,3.3]
	t.Run("A5_万虫蛊倍率档位", func(t *testing.T) {
		want := []float64{3.0, 3.1, 3.3, 3.3}
		g := data.ByGroup["131080"]
		if g == nil {
			t.Fatal("by_group 缺 131080")
		}
		d := jl131FindEffect(g.EffectDefs, "damage")
		if d == nil || d.ResourceScale == nil {
			t.Fatalf("131080 damage 缺 resource_scale: %+v", g.EffectDefs)
		}
		rs := d.ResourceScale
		if rs.Resource != "skull" {
			t.Errorf("resource=%q，应为 skull", rs.Resource)
		}
		if len(rs.ToByGrade) != len(want) {
			t.Fatalf("to_by_grade=%v，应有 %d 档", rs.ToByGrade, len(want))
		}
		for i, w := range want {
			if math.Abs(rs.ToByGrade[i]-w) > 1e-9 {
				t.Errorf("to_by_grade[%d]=%v，desc 为 %v", i, rs.ToByGrade[i], w)
			}
		}
		for id, e := range data.ByID {
			if !strings.HasPrefix(id, "131080") {
				continue
			}
			dd := jl131FindEffect(e.EffectsDetail, "damage")
			if dd == nil || dd.ResourceScale == nil || len(dd.ResourceScale.ToByGrade) != len(want) {
				t.Errorf("by_id %s 的 resource_scale.to_by_grade 缺失或档数不符", id)
			}
		}
	})
}

// ---------- B. 传染 131090：范围随级 + 条数 + 刷新 ----------

const jl131Player = int32(100001)

// fightPosColCount=5：order-1 → (行,列)。以 8 为中心的 3×3 = 2,3,4/7,8,9/12,13,14。
var jl131GridOrders = []int32{2, 3, 4, 7, 8, 9, 12, 13, 14}

func jl131GridID(order int32) int32 { return 900000 + order }

func jl131InfectCtx() *TurnCtx {
	ctx := NewTurnCtx()
	ctx.RegisterAt(jl131Player, UnitHero, 1, 8)
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{
			jl131Player: {"iAttack": 307, "iQiangdi": 120, "iHpMax": 12800, "iMpMax": 100000},
		},
		hps:    map[int32][2]int32{jl131Player: {12800, 12800}},
		mps:    map[int32][2]int32{jl131Player: {100000, 100000}},
		skills: map[int32][]uint32{jl131Player: {1310101, 1310901, 1310902, 1310903}},
	}
	for _, o := range jl131GridOrders {
		id := jl131GridID(o)
		ctx.RegisterAt(id, UnitEnemy, 2, o)
		src.hps[id] = [2]int32{fightEnemyHP, fightEnemyHP}
		src.attrs[id] = map[string]uint64{"iSpeed": 100}
	}
	ctx.SetSource(src)
	return ctx
}

func jl131SeedDot(t *testing.T, ctx *TurnCtx, target int32, key string, turns int32, formula string) {
	t.Helper()
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: jl131Player, SkillID: "1310101", Scope: map[string]uint64{"iAttack": 307},
	}}
	e.applyDotState(target, key, turns, formula, 100, map[string]any{})
}

// 用真实数据执行传染：组级 effect_defs + by_id target（与 skillHandler 同构）。
func jl131CastCopyState(t *testing.T, ctx *TurnCtx, skillID string, centerOrder int32) *ActionGroup {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	info := data.ByID[skillID]
	if info == nil {
		t.Fatalf("by_id 缺 %s", skillID)
	}
	defs := data.EffectDefsOf(skillID)
	if len(defs) == 0 {
		t.Fatalf("%s 无效果声明", skillID)
	}
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: jl131Player, SkillID: skillID, Scope: map[string]uint64{"iAttack": 307},
		CmdForce: 2, CmdOrder: centerOrder, GroupSpec: scopeTargetSpec(info),
	}
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("传染 %s 效果流失败: %v", skillID, err)
	}
	return g
}

func jl131Lingers(ctx *TurnCtx, target int32, key string) []LingerTick {
	var out []LingerTick
	for _, lt := range ctx.Lingers {
		if lt.Target == target && lt.Key == key {
			out = append(out, lt)
		}
	}
	return out
}

func jl131TargetsWithLinger(ctx *TurnCtx, key string) []int32 {
	seen := map[int32]bool{}
	var out []int32
	for _, lt := range ctx.Lingers {
		if lt.Key == key && !seen[lt.Target] {
			seen[lt.Target] = true
			out = append(out, lt.Target)
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func jl131AddonBout(g *ActionGroup, target int32, key string) (bool, int32) {
	for _, a := range g.Addons {
		if a.Target == target && a.Key == key && a.Bout != nil {
			return true, *a.Bout
		}
	}
	return false, 0
}

// TestJL131InfectTargetByLevel：同一 3×3 站位下 1/2/3 级分别覆盖 3/5/9 目标，
// 且每个目标恰好 1 条（不只查命中集合，同时查条数）。
func TestJL131InfectTargetByLevel(t *testing.T) {
	for _, c := range []struct {
		skill, desc string
		want        int
	}{
		{"1310901", "1 级 左右 2 单位", 3},
		{"1310902", "2 级 十字", 5},
		{"1310903", "3 级 3×3", 9},
	} {
		t.Run(c.skill, func(t *testing.T) {
			ctx := jl131InfectCtx()
			src := jl131GridID(8)
			jl131SeedDot(t, ctx, src, "蝎子蛊", 3, "#k(iAttack)*2")
			g := jl131CastCopyState(t, ctx, c.skill, 8)

			hit := jl131TargetsWithLinger(ctx, "蝎子蛊")
			if len(hit) != c.want {
				t.Fatalf("%s（%s）覆盖 %d 个目标，应为 %d：%v", c.skill, c.desc, len(hit), c.want, hit)
			}
			found := false
			for _, id := range hit {
				if id == src {
					found = true
				}
				if n := len(jl131Lingers(ctx, id, "蝎子蛊")); n != 1 {
					t.Errorf("目标 %d 的蝎子蛊条数=%d，应为 1", id, n)
				}
			}
			if !found {
				t.Errorf("%s 命中集合不含点选中心 %d", c.skill, src)
			}
			if n := len(jl131TargetsWithLinger(ctx, "钻心蛊")); n != 0 {
				t.Errorf("%s 凭空复制出钻心蛊（源身上没有）: %d 个目标", c.skill, n)
			}
			seen := map[[2]any]bool{}
			for _, a := range g.Addons {
				k := [2]any{a.Target, a.Key}
				if seen[k] {
					t.Errorf("%s 同组重复挂 %v 到 %d", c.skill, a.Key, a.Target)
				}
				seen[k] = true
			}
		})
	}
}

// TestJL131InfectCopyStatesAndRefresh：集合复制按各状态的**声明回合**；
// refresh_source 刷回源且不新增 Linger 条数。
func TestJL131InfectCopyStatesAndRefresh(t *testing.T) {
	ctx := jl131InfectCtx()
	src := jl131GridID(8)
	const dotFormula = "#k(iAttack)*2"
	jl131SeedDot(t, ctx, src, "蝎子蛊", 3, dotFormula)
	jl131SeedDot(t, ctx, src, "钻心蛊", 6, dotFormula)

	g := jl131CastCopyState(t, ctx, "1310903", 8)

	if len(ctx.Lingers) != 18 {
		t.Fatalf("传染后 Linger 条数=%d，应为 18（9 目标 × 2 状态）", len(ctx.Lingers))
	}
	for key, wantRounds := range map[string]int32{"蝎子蛊": 3, "钻心蛊": 6} {
		targets := jl131TargetsWithLinger(ctx, key)
		if len(targets) != 9 {
			t.Fatalf("%s 覆盖 %d 个目标，应为 9", key, len(targets))
		}
		for _, id := range targets {
			lts := jl131Lingers(ctx, id, key)
			if len(lts) != 1 {
				t.Fatalf("目标 %d 的 %s 条数=%d，应为 1", id, key, len(lts))
			}
			if lts[0].Rounds != wantRounds {
				t.Errorf("目标 %d 的 %s Rounds=%d，应为声明回合 %d（不是剩余值）",
					id, key, lts[0].Rounds, wantRounds)
			}
			if lts[0].Formula != dotFormula || lts[0].Scope["__base"] != 100 {
				t.Errorf("目标 %d 的 %s 未继承源公式快照: %+v", id, key, lts[0])
			}
			if !ctx.HasState(id, key) {
				t.Errorf("目标 %d 状态表缺 %s", id, key)
			}
		}
	}
	if ok, bout := jl131AddonBout(g, src, "xiezigu"); !ok || bout != 3 {
		t.Errorf("缺源刷新行 50,%d,xiezigu,3（ok=%v bout=%d）", src, ok, bout)
	}
	if ok, bout := jl131AddonBout(g, src, "zhuanxingu"); !ok || bout != 6 {
		t.Errorf("缺源刷新行 50,%d,zhuanxingu,6（ok=%v bout=%d）", src, ok, bout)
	}

	for i := range ctx.Lingers {
		ctx.Lingers[i].Rounds = 1 // 模拟已跳过若干回合
	}
	jl131CastCopyState(t, ctx, "1310903", 8)
	for key, want := range map[string]int32{"蝎子蛊": 3, "钻心蛊": 6} {
		lts := jl131Lingers(ctx, src, key)
		if len(lts) != 1 {
			t.Fatalf("刷新后源 %s 条数=%d，应为 1（不得叠层）", key, len(lts))
		}
		if lts[0].Rounds != want {
			t.Errorf("刷新后源 %s Rounds=%d，应刷回 %d", key, lts[0].Rounds, want)
		}
	}
	if len(ctx.Lingers) != 18 {
		t.Errorf("二次传染后 Linger 条数=%d，应为 18（只刷新不新增）", len(ctx.Lingers))
	}
}

// TestJL131InfectExceptions：异常/边界——缺 state 声明必须报错；源无状态时零复制。
func TestJL131InfectExceptions(t *testing.T) {
	t.Run("缺state声明_报错", func(t *testing.T) {
		ctx := jl131InfectCtx()
		jl131SeedDot(t, ctx, jl131GridID(8), "蝎子蛊", 3, "#k(iAttack)*2")
		e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
			Caster: jl131Player, SkillID: "1310903", CmdForce: 2, CmdOrder: 8,
			GroupSpec: &targetSpec{Side: "enemy", Selector: "single"},
		}}
		err := e.applyOne(Effect{Type: "copy_state", Params: map[string]any{}})
		if err == nil {
			t.Fatal("copy_state 缺 state/states 应报错（静默空过＝传染零效果）")
		}
		if !strings.Contains(err.Error(), "state") {
			t.Errorf("错误信息应指出缺 state/states，实得 %v", err)
		}
	})
	t.Run("源无巫毒状态_零复制", func(t *testing.T) {
		ctx := jl131InfectCtx()
		g := jl131CastCopyState(t, ctx, "1310903", 8)
		if len(ctx.Lingers) != 0 || len(g.Addons) != 0 {
			t.Fatalf("源无状态时不应复制：Linger=%d 状态行=%v", len(ctx.Lingers), g.Addons)
		}
	})
}

// ---------- C. 掠骨 131060：开战登记 + 真实入账 + 发包 ----------

func jl131FightSession(t *testing.T, skills ...uint32) (*Server, *session, <-chan []byte, int32) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 3 // 圣巫：131 系
	sess.actor.State.Depart = 11
	sess.actor.State.Skills = skills
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	return srv, sess, ch, int32(sess.actor.State.UID)
}

func jl131HasPassive(ctx *TurnCtx, fid int32, group string) bool {
	for _, sid := range ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			return true
		}
	}
	return false
}

func jl131FrameDump(frames [][]byte) string {
	parts := make([]string, 0, len(frames))
	for _, p := range frames {
		if s := fightMsgPayload(p); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "｜")
}

func TestJL131SkullCapByGrade(t *testing.T) {
	for _, c := range []struct {
		skill uint32
		cap   int32
	}{
		{1310601, 8}, {1310602, 9}, {1310603, 10},
	} {
		ctx := NewTurnCtx()
		registerPassivesAtStart(ctx, jl131Player, []uint32{c.skill}, map[string]uint64{"iAttack": 307})
		if got := ctx.ResourceCap(jl131Player, "skull"); got != c.cap {
			t.Errorf("%d skull 上限=%d，应为 %d（desc 8/9/10）", c.skill, got, c.cap)
		}
		if holders := ctx.HoldersOfPassive("131060"); len(holders) != 1 || holders[0] != jl131Player {
			t.Errorf("%d 未登记为 131060 持有者：%v", c.skill, holders)
		}
	}
	ctx := NewTurnCtx()
	registerPassivesAtStart(ctx, jl131Player, []uint32{1110103}, map[string]uint64{"iAttack": 307})
	if holders := ctx.HoldersOfPassive("131060"); len(holders) != 0 {
		t.Errorf("未学掠骨却有 131060 持有者：%v", holders)
	}
}

// TestJL131SkullOnDeath：走真实 awardSkulls（含 composer 发包），不只测辅助函数。
func TestJL131SkullOnDeath(t *testing.T) {
	srv, sess, ch, uid := jl131FightSession(t, 1110103, 1310603)
	ctx := sess.battle.Ctx
	tables := mustFightTables(t)
	if !jl131HasPassive(ctx, uid, "131060") {
		t.Fatal("开战未登记掠骨被动（技能表含 1310603）")
	}
	if cap := ctx.ResourceCap(uid, "skull"); cap != 10 {
		t.Fatalf("掠骨 3 级骷髅上限=%d，应为 10", cap)
	}

	ctx.NoteDeath(900001, uid, "1310101")   // 本系技击杀：1 + 1
	ctx.NoteDeath(900002, 900002, "990001") // 他人击杀：1
	srv.Fight().awardSkulls(sess, tables)
	if got := ctx.ResourceOf(uid, "skull"); got != 3 {
		t.Fatalf("两条死亡后骷髅=%d，应为 3", got)
	}
	// 入账置脏 → 回合末 flushSkull 下发同步帧。当前 wire 契约是战斗命令 75
	// （不是 50/52）：客户端把 75 硬编码为 kulou + param_list={数量}，
	// fight_turn.go pushSkullCount 注释有 2026-12-03 真机依据。
	if !ctx.TakeSkullDirty() {
		t.Error("掠骨入账后未置骷髅脏标记（回合末补发会漏）")
	}
	srv.Fight().flushSkull(sess, true)
	frames := drainFrames(ch, 60*time.Millisecond)
	if got := ctx.ResourceOf(uid, "skull"); func() bool {
		srv.Fight().awardSkulls(sess, tables)
		return ctx.ResourceOf(uid, "skull") != got
	}() {
		t.Error("没有死亡事件时骷髅不应再变化")
	}
	for i := 0; i < 20; i++ {
		ctx.NoteDeath(int32(910000+i), 900009, "990001")
	}
	srv.Fight().awardSkulls(sess, tables)
	if got := ctx.ResourceOf(uid, "skull"); got != 10 {
		t.Fatalf("22 条死亡后骷髅=%d，应钳在 10（desc「上限10个」）", got)
	}
	srv.Fight().flushSkull(sess, true)
	frames = append(frames, drainFrames(ch, 60*time.Millisecond)...)
	uidStr := strconv.Itoa(int(uid))
	found3, found10 := false, false
	for _, p := range frames {
		payload := fightMsgPayload(p)
		if payload == "" {
			continue
		}
		for _, seg := range strings.Split(payload, ";") {
			switch seg {
			case "75," + uidStr + ",3":
				found3 = true
			case "75," + uidStr + ",10":
				found10 = true
			}
		}
	}
	if !found3 || !found10 {
		t.Errorf("掠骨入账未下发 75,%s,3 / 75,%s,10（实得 found3=%v found10=%v）；帧流：%s",
			uidStr, uidStr, found3, found10, jl131FrameDump(frames))
	}
	ctx.SetPassives(uid, nil)
	ctx.NoteDeath(900003, uid, "1310101")
	before := ctx.ResourceOf(uid, "skull")
	srv.Fight().awardSkulls(sess, tables)
	if got := ctx.ResourceOf(uid, "skull"); got != before {
		t.Errorf("未学掠骨不应获得骷髅：%d → %d", before, got)
	}
}

// ---------- D. 重劫 131110：真结算帧 + 33% 频率 ----------

func TestJL131ChongjieAccumulateAndSettle(t *testing.T) {
	srv, sess, ch, uid := jl131FightSession(t, 1110103, 1311103)
	ctx := sess.battle.Ctx
	tables := mustFightTables(t)
	enemyID := sess.battle.Enemies[0].ID

	// 负例：未带重劫状态不记账
	eNo := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: uid, SkillID: "1310401", Scope: map[string]uint64{"iAttack": 307},
	}}
	eNo.emitDamage(enemyID, 500, false)
	if _, _, ok := ctx.ChongjieAcc(enemyID); ok {
		t.Fatal("未带重劫状态却记账了")
	}

	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: uid, SkillID: "1310401", Scope: map[string]uint64{"iAttack": 307},
	}}
	e.applyState(enemyID, "重劫", 1, true, nil, nil, nil)
	e.applyState(uid, "重劫", 1, true, nil, nil, nil)
	enemyHP, playerHP := sess.battle.Enemies[0].HP, sess.battle.primaryHP()
	if got := e.emitDamage(enemyID, 1000, false); got != 1000 {
		t.Fatalf("敌方实落伤害=%d，应为 1000", got)
	}
	// 玩家作为受击方：属性加成审计第五轮（用户拍板方案 A）后，玩家
	// iFashuKangxing 真实减伤，实落伤害 < 声明伤害。重劫账本记的是**实落**
	// 伤害，故后续结算必须基于实落值而非声明值。
	playerDmg := e.emitDamage(uid, 2000, false)
	if playerDmg <= 0 || playerDmg > 2000 {
		t.Fatalf("玩家实落伤害=%d，应在 (0,2000]（法抗减伤）", playerDmg)
	}
	if acc, _, ok := ctx.ChongjieAcc(enemyID); !ok || acc != 1000 {
		t.Fatalf("敌方账本=%d(ok=%v)，应为 1000", acc, ok)
	}
	if acc, _, ok := ctx.ChongjieAcc(uid); !ok || acc != playerDmg {
		t.Fatalf("玩家账本=%d(ok=%v)，应为实落伤害 %d", acc, ok, playerDmg)
	}

	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	pct := int32(0)
	if pi := data.ByID["1311103"]; pi != nil && pi.Formula != nil {
		if v, err := strconv.ParseUint(*pi.Formula, 10, 32); err == nil {
			pct = int32(v)
		}
	}
	if pct != 30 {
		t.Fatalf("1311103 formula 应为 30，实得 %d", pct)
	}
	ctx.SetChongjiePct(enemyID, pct)
	ctx.SetChongjiePct(uid, 20)
	srv.Fight().settleChongjie(sess, tables)

	wantEnemy, wantPlayer := int32(1000*30/100), int32(playerDmg*20/100)
	if got := sess.battle.Enemies[0].HP; got != enemyHP-wantEnemy {
		t.Errorf("结算后敌方血量=%d，应为 %d", got, enemyHP-wantEnemy)
	}
	if got := sess.battle.primaryHP(); got != playerHP-wantPlayer {
		t.Errorf("结算后玩家血量=%d，应为 %d", got, playerHP-wantPlayer)
	}
	if _, _, ok := ctx.ChongjieAcc(enemyID); ok {
		t.Error("结算后敌方账本未清（会重复追加）")
	}
	if _, _, ok := ctx.ChongjieAcc(uid); ok {
		t.Error("结算后玩家账本未清")
	}

	// wire 层：负 4 行 + 3 受击列表
	frames := drainFrames(ch, 80*time.Millisecond)
	negRows, hitList := map[string]int32{}, map[string]bool{}
	for _, p := range frames {
		payload := fightMsgPayload(p)
		if payload == "" {
			continue
		}
		for _, seg := range strings.Split(payload, ";") {
			parts := strings.Split(seg, ",")
			switch parts[0] {
			case "4":
				if len(parts) >= 3 { // builder 的 4 行末尾带空段（4,target,-value,）
					if v, err := strconv.ParseInt(parts[2], 10, 32); err == nil && v < 0 {
						negRows[parts[1]] = int32(-v)
					}
				}
			case "3":
				for _, id := range parts[1:] {
					hitList[id] = true
				}
			}
		}
	}
	if got := negRows[strconv.Itoa(int(enemyID))]; got != wantEnemy {
		t.Errorf("缺 4,%d,-%d（实得 -%d）；帧流：%s", enemyID, wantEnemy, got, jl131FrameDump(frames))
	}
	if got := negRows[strconv.Itoa(int(uid))]; got != wantPlayer {
		t.Errorf("缺 4,%d,-%d（实得 -%d）", uid, wantPlayer, got)
	}
	if !hitList[strconv.Itoa(int(enemyID))] || !hitList[strconv.Itoa(int(uid))] {
		t.Errorf("结算伤害未进 3 受击列表：%s", jl131FrameDump(frames))
	}
	enemyAfter := sess.battle.Enemies[0].HP
	srv.Fight().settleChongjie(sess, tables)
	if got := sess.battle.Enemies[0].HP; got != enemyAfter {
		t.Errorf("账本已清后再次结算又扣血：%d → %d", enemyAfter, got)
	}
}

// TestJL131ChongjieTriggerRate：33% 频率 + 5 技能限定 + 未学被动不触发。
func TestJL131ChongjieTriggerRate(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	wantPct := int32(0)
	if pi := data.ByID["1311103"]; pi != nil && pi.Formula != nil {
		if v, err := strconv.ParseUint(*pi.Formula, 10, 32); err == nil {
			wantPct = int32(v)
		}
	}
	const trials = 600
	run := func(skillID string, passives []string) (hits int) {
		for i := 0; i < trials; i++ {
			ctx := NewTurnCtx()
			if len(passives) > 0 {
				ctx.SetPassives(jl131Player, passives)
			}
			g := &ActionGroup{Rows: []EffectRow{{Target: 900001, Value: -100, Kind: "hp", Hit: true}}}
			applyChongjieOnCast(ctx, g, jl131Player, skillID, data)
			if ctx.HasState(900001, "重劫") {
				hits++
				if acc, pct, ok := ctx.ChongjieAcc(900001); !ok || acc != 100 || pct != wantPct {
					t.Fatalf("%s 命中后账本=(%d,%d,%v)，应为 (100,%d,true)", skillID, acc, pct, ok, wantPct)
				}
			}
		}
		return hits
	}
	hits := run("1310201", []string{"1311103"}) // 引毒术在 desc 列举的 5 个内
	rate := float64(hits) / trials
	if rate < 0.22 || rate > 0.45 {
		t.Errorf("重劫挂载率=%.3f（%d/%d），desc 为 33%%", rate, hits, trials)
	}
	if h := run("1310101", []string{"1311103"}); h != 0 {
		t.Errorf("蝎子蛊 131010 不在 5 技能内却触发 %d 次", h)
	}
	if h := run("1310201", nil); h != 0 {
		t.Errorf("未学 131110 却触发 %d 次", h)
	}
}

// ---------- E. 尸爆禁复活：数据驱动打标 → revive 全链路 ----------

// 与上面 TestJL131BlockRevive 互补：那个直接 MarkBlockRevive；这个从数据
// block_revive 声明出发，经 cleanupDead 打标后再闸 revive，并带可复活对照组。
func TestJL131BlockReviveFullChain(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载技能表失败: %v", err)
	}
	g := data.ByGroup["131100"]
	if g == nil {
		t.Fatal("by_group 缺 131100")
	}
	var blockRevive bool
	for _, d := range data.EffectDefsOf("131100") {
		if d.Type == "debuff" {
			blockRevive, _ = d.Params["block_revive"].(bool)
		}
	}
	if !blockRevive {
		t.Fatal("131100 debuff 缺 block_revive 声明（数据前置失效）")
	}
	params := map[string]any{"state": "尸爆", "turns": float64(2), "block_revive": true}

	withBomb := newAttackCtx(testIAttack)
	withBomb.src.(*stubUnitSource).hps[900002] = [2]int32{0, 500}
	eng := &engine{ctx: withBomb, g: &ActionGroup{}, env: &EffectEnv{Caster: jl131Player}}
	eng.applyState(900002, "尸爆", 2, true, nil, nil, params)
	cleanupDead(&BattleState{Ctx: withBomb}, 900002)
	if !withBomb.BlockRevive(900002) || withBomb.HasState(900002, "尸爆") {
		t.Fatal("清场应移除尸爆状态并留下独立禁复活标记")
	}
	gBomb := &ActionGroup{}
	if err := applyEffect(withBomb, gBomb, Effect{Type: "revive", Params: map[string]any{"formula": "100"}},
		"1320201", map[string]uint64{}, 900002); err != nil {
		t.Fatalf("revive 执行失败: %v", err)
	}
	if len(gBomb.Addons) != 0 || len(gBomb.Rows) != 0 || len(gBomb.Percents) != 0 {
		t.Errorf("禁复活目标不应产出任何行，实得 addons=%v rows=%v pct=%v",
			gBomb.Addons, gBomb.Rows, gBomb.Percents)
	}

	plain := newAttackCtx(testIAttack)
	plain.src.(*stubUnitSource).hps[900002] = [2]int32{0, 500}
	eng2 := &engine{ctx: plain, g: &ActionGroup{}, env: &EffectEnv{Caster: jl131Player}}
	eng2.applyState(900002, "吸血蛊", 4, true, nil, nil, map[string]any{"state": "吸血蛊"})
	cleanupDead(&BattleState{Ctx: plain}, 900002)
	if plain.BlockRevive(900002) {
		t.Fatal("普通状态死亡不应打禁复活标记（否则所有尸体都不可复活）")
	}
	gPlain := &ActionGroup{}
	if err := applyEffect(plain, gPlain, Effect{Type: "revive", Params: map[string]any{"formula": "100"}},
		"1320201", map[string]uint64{}, 900002); err != nil {
		t.Fatalf("revive 执行失败: %v", err)
	}
	if len(gPlain.Addons) != 1 || gPlain.Addons[0].Key != "die" || !gPlain.Addons[0].Clear {
		t.Errorf("可复活目标应产出 51,die 清除行，实得 %+v", gPlain.Addons)
	}
	if len(gPlain.Rows) != 1 || gPlain.Rows[0].Value != 100 {
		t.Errorf("可复活目标应产出 +100 回血行，实得 %+v", gPlain.Rows)
	}
}

// ---------- F. 万虫蛊：全 4 级倍率（从数据读 to_by_grade，不写死满级） ----------

func jl131SkillCtx(skills ...uint32) *TurnCtx {
	ctx := NewTurnCtx()
	ctx.RegisterAt(jl131Player, UnitHero, 1, 8)
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			jl131Player: {"iAttack": 307, "iQiangdi": 120, "iHpMax": 12800, "iMpMax": 200000},
			900001:      {"iSpeed": 100},
		},
		hps: map[int32][2]int32{
			jl131Player: {12800, 12800},
			900001:      {fightEnemyHP, fightEnemyHP},
		},
		mps:    map[int32][2]int32{jl131Player: {200000, 200000}},
		skills: map[int32][]uint32{jl131Player: skills},
	})
	return ctx
}

func jl131OneSkillDamage(t *testing.T, ctx *TurnCtx, skillID string) int32 {
	t.Helper()
	// 万虫蛊 xuli=1：首Resolve是蓄力姿势组（不执行效果），须置释放阶段
	ctx.ReleasePhase = true
	plans, err := skillHandler{}.Resolve(ctx, FightCmd{
		OpID: jl131Player, Action: "skill", SkillID: skillID, Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("技能 %s 解析失败: %v", skillID, err)
	}
	if len(plans) == 0 || len(plans[0].Groups) == 0 {
		t.Fatalf("技能 %s 未产出动作组", skillID)
	}
	for _, r := range plans[0].Groups[0].Rows {
		if r.Kind == "hp" && r.Value < 0 {
			return -r.Value
		}
	}
	t.Fatalf("技能 %s 未产出伤害行", skillID)
	return 0
}

func TestJL131WanchongMultiplier(t *testing.T) {
	data := jl131LoadSkills(t)
	g := data.ByGroup["131080"]
	if g == nil {
		t.Fatal("by_group 缺 131080")
	}
	d := jl131FindEffect(g.EffectDefs, "damage")
	if d == nil || d.ResourceScale == nil {
		t.Fatal("131080 damage 缺 resource_scale")
	}
	toByGrade := d.ResourceScale.ToByGrade
	for i, c := range []struct {
		grade uint32
		sid   string
		cap   int32
		desc  string
	}{
		{1310801, "1310801", 8, "1 级 上限 8 → *3.0"},
		{1310802, "1310802", 9, "2 级 上限 9 → *3.1"},
		{1310803, "1310803", 10, "3 级 上限 10 → *3.3"},
		{1310804, "1310804", 10, "4 级 上限 10 → *3.3"},
	} {
		lv := i + 1
		if lv > len(toByGrade) {
			t.Fatalf("%s 无 to_by_grade 档位", c.sid)
		}
		wantTo := toByGrade[lv-1]
		base := jl131OneSkillDamage(t, jl131SkillCtx(c.grade), c.sid)
		full := jl131SkillCtx(c.grade)
		full.SetResourceCap(jl131Player, "skull", c.cap)
		full.AddResource(jl131Player, "skull", c.cap)
		got := jl131OneSkillDamage(t, full, c.sid)
		want := int32(math.Round(float64(base) * wantTo))
		if got != want {
			t.Errorf("%s（%s）满骷髅伤害=%d，应为 %d（base %d × %v）",
				c.sid, c.desc, got, want, base, wantTo)
		}
		if ratio := float64(got) / float64(base); math.Abs(ratio-wantTo) > 0.01 {
			t.Errorf("%s 倍率=%.3f，desc 为 %v", c.sid, ratio, wantTo)
		}
		if left := full.ResourceOf(jl131Player, "skull"); left != 0 {
			t.Errorf("%s 施放后应消耗全部骷髅，实剩 %d", c.sid, left)
		}
	}
}

// ---------- G. by_id / by_group 副本一致性（D19 防漂移） ----------

var jl131EffectKeyFields = []string{
	"type", "state", "states", "turns", "target", "resource_scale", "block_revive", "on_death",
}

func jl131SameJSON(a, b any) bool {
	switch av := a.(type) {
	case nil:
		return b == nil
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !jl131SameJSON(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			if !jl131SameJSON(v, bv[k]) {
				return false
			}
		}
		return true
	case float64:
		bv, ok := b.(float64)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func TestJL131CopyConsistency(t *testing.T) {
	raw, err := fs.ReadFile(assets.EmbedAll, "embed/data/skills_data.json")
	if err != nil {
		t.Fatalf("读 skills_data.json 失败: %v", err)
	}
	// 顶层还有 catalog/meta 等异形字段，只解析 by_id/by_group 两棵子树
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("解析 skills_data.json 顶层失败: %v", err)
	}
	file := map[string]map[string]map[string]any{}
	for _, key := range []string{"by_id", "by_group"} {
		var subtree map[string]map[string]any
		if err := json.Unmarshal(top[key], &subtree); err != nil {
			t.Fatalf("解析 skills_data.json.%s 失败: %v", key, err)
		}
		file[key] = subtree
	}
	for _, gid := range []string{"131040", "131080", "131090", "131100"} {
		grp := file["by_group"][gid]
		if grp == nil {
			t.Errorf("by_group 缺 %s", gid)
			continue
		}
		grpDefs, _ := grp["effect_defs"].([]any)
		if len(grpDefs) == 0 {
			t.Errorf("%s 组级 effect_defs 为空", gid)
			continue
		}
		levels := 0
		for id, ent := range file["by_id"] {
			if !strings.HasPrefix(id, gid) {
				continue
			}
			levels++
			det, _ := ent["effects_detail"].([]any)
			if len(det) == 0 {
				continue
			}
			if len(det) != len(grpDefs) {
				t.Errorf("%s effects_detail 条数=%d，组级=%d（副本漂移）", id, len(det), len(grpDefs))
				continue
			}
			for i := range det {
				d, _ := det[i].(map[string]any)
				g, _ := grpDefs[i].(map[string]any)
				for _, k := range jl131EffectKeyFields {
					dv, dok := d[k]
					gv, gok := g[k]
					if !dok && !gok {
						continue
					}
					if !jl131SameJSON(dv, gv) {
						t.Errorf("%s effects_detail[%d].%s=%v 与组级 %v 不一致（效果 %v）",
							id, i, k, dv, gv, g["type"])
					}
				}
			}
		}
		if levels == 0 {
			t.Errorf("by_id 里没有 %s 级条目", gid)
		}
	}
}
