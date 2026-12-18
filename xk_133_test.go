package fs2server

// xk_133_test.go —— 九黎 133 木正系实现侧冒烟测试（Lead 自测，与 QA 守卫
// xk_133_guard_test.go 分文件，避免同文件冲突；依据交接文档 §10.18 分文件纪律）。
//
// 覆盖分三层：
//  1. 被动钩子直调（当前应绿）：战神 / 狂血 / 绝境 / 神明 的纯函数语义；
//  2. 数据契约（数据补丁落地后转绿）：by_group 11 组、target、by_grade 参数；
//  3. 伤害咽喉集成（fighteffect.go 插桩后转绿）：emitDamage 内被动生效。
//
// 口径来源：tmp/xk_team/133_assertions.md §4、tmp/xk_team/133_engine_gap.md §1。

import (
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

const (
	jl133LeadPlayer = int32(100001)
	jl133LeadEnemy  = int32(900001)
)

// jl133LeadCtx 标准站位：玩家 100001（force1 order8，hp 12800/12800，
// iQiangfeng=982）与敌人 900001（force2 order13）。玩家已学四被动最高级。
func jl133LeadCtx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs: map[int32]map[string]uint64{
			jl133LeadPlayer: {"iQiangfeng": 982, "iAttack": 307},
			jl133LeadEnemy:  {"iSpeed": 100},
		},
		hps: map[int32][2]int32{
			jl133LeadPlayer: {12800, 12800},
			jl133LeadEnemy:  {5000, 5000},
		},
	}
	ctx.RegisterAt(jl133LeadPlayer, UnitHero, 1, 8)
	ctx.RegisterAt(jl133LeadEnemy, UnitEnemy, 2, 13)
	ctx.SetSource(src)
	ctx.SetPassives(jl133LeadPlayer, []string{"1330105", "1330205", "1330903", "1331101"})
	return ctx, src
}

func jl133LeadEngine(ctx *TurnCtx, caster int32, skill string) *engine {
	return &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{
		Caster: caster, SkillID: skill,
		Scope: map[string]uint64{"iAttack": 307},
	}}
}

// TestJL133LeadPassiveHooks 四被动纯函数语义（不依赖 emitDamage 插桩，当前应绿）。
func TestJL133LeadPassiveHooks(t *testing.T) {
	t.Run("战神_超过50%上限回血", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		e.applyZhanShen(jl133LeadPlayer, 7000) // 7000 > 12800*50%
		if len(e.g.Rows) != 1 {
			t.Fatalf("战神应产 1 条回血行，实得 %d", len(e.g.Rows))
		}
		// (iQiangfeng 982 + 3273)*1 = 4255
		if got := e.g.Rows[0].Value; got != 4255 {
			t.Fatalf("战神回血=%d，期望 (982+3273)*1=4255", got)
		}
	})
	t.Run("战神_未超过50%不触发", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		e.applyZhanShen(jl133LeadPlayer, 6400) // 恰 50%，严格大于才触发
		if len(e.g.Rows) != 0 {
			t.Fatalf("战神在恰 50%% 时不应回血，实得 %d 行", len(e.g.Rows))
		}
	})
	t.Run("狂血_上限提升等于回复量", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		e.applyKuangXue(jl133LeadPlayer)
		// (982+3273)/2.4 = 1772.9 → round 1773
		if len(e.g.Rows) != 1 || e.g.Rows[0].Value != 1773 {
			t.Fatalf("狂血回血行=%+v，期望 1 行 1773", e.g.Rows)
		}
		st := ctx.FindState(jl133LeadPlayer, "狂血上限")
		if st == nil {
			t.Fatal("狂血应登记内部状态「狂血上限」承载 iHpMax")
		}
		if got := st.Attrs["iHpMax"]; got != 1773 {
			t.Fatalf("狂血上限提升=%d，期望等于回复量 1773（用户拍板）", got)
		}
	})
	t.Run("绝境_跨20%线失效且CD8/7/6", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		// 12800 → 1800，跌破 2560（20%）→ 失效
		if !e.tryJueJing(jl133LeadPlayer, 11000) {
			t.Fatal("绝境应使跨 20% 线的伤害失效")
		}
		if left, _ := ctx.CDLeft(jl133LeadPlayer, "passive:133090"); left != 6 {
			t.Fatalf("绝境 3 级内置 CD 应=6，实得 %d", left)
		}
		if e.tryJueJing(jl133LeadPlayer, 11000) {
			t.Fatal("绝境 CD 内不应再次生效")
		}
	})
	t.Run("绝境_不跨20%线不触发", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		// 12800 → 10000，仍在 2560 以上
		if e.tryJueJing(jl133LeadPlayer, 2800) {
			t.Fatal("绝境不应拦截未跨 20% 线的伤害")
		}
	})
	t.Run("绝境_2级CD7_1级CD8", func(t *testing.T) {
		for _, tc := range []struct {
			sid  string
			want int32
		}{{"1330901", 8}, {"1330902", 7}} {
			ctx, _ := jl133LeadCtx()
			ctx.SetPassives(jl133LeadPlayer, []string{tc.sid})
			e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
			if !e.tryJueJing(jl133LeadPlayer, 11000) {
				t.Fatalf("%s 绝境未生效", tc.sid)
			}
			if left, _ := ctx.CDLeft(jl133LeadPlayer, "passive:133090"); left != tc.want {
				t.Fatalf("%s 绝境 CD 应=%d，实得 %d", tc.sid, tc.want, left)
			}
		}
	})
	t.Run("神明_减免25%", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		if got := e.shenMingDamage(jl133LeadPlayer, 1000); got != 750 {
			t.Fatalf("神明 1000 → %d，期望 750", got)
		}
		// 未学者不变
		if got := e.shenMingDamage(jl133LeadEnemy, 1000); got != 1000 {
			t.Fatalf("未学神明者不应减免，实得 %d", got)
		}
	})
}

// TestJL133LeadDataContract 数据契约（数据补丁落地后转绿；当前预期红）。
func TestJL133LeadDataContract(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 11 组组级齐全（含被动组卫生条目）
	for _, g := range []string{"133010", "133020", "133030", "133040", "133050",
		"133060", "133070", "133080", "133090", "133100", "133110"} {
		if data.ByGroup[g] == nil {
			t.Errorf("by_group 缺 %s（数据补丁 D-E）", g)
		}
	}
	// 一线斩：客户端 teshu1 同列 5 格
	for _, sid := range []string{"1330401", "1330402", "1330403", "1330404", "1330405"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id %s", sid)
		}
		if got, _ := info.Target["fanwei"].(string); got != "teshu1" {
			t.Errorf("%s target.fanwei=%q，期望 teshu1（数据补丁 D-A）", sid, got)
		}
	}
	// 一夫当关：上限百分比按级
	for i, sid := range []string{"1330601", "1330602", "1330603", "1330604"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id %s", sid)
		}
		var found bool
		for _, eff := range data.EffectDefsOf(sid) {
			if eff.Type != "buff" || eff.Params["state"] != "一夫当关" {
				continue
			}
			found = true
			arr, _ := eff.Params["hp_max_percent_by_grade"].([]any)
			want := []float64{20, 22, 24, 26}[i]
			if len(arr) < i+1 {
				t.Errorf("%s 缺 hp_max_percent_by_grade", sid)
			} else if f, _ := arr[i].(float64); f != want {
				t.Errorf("%s hp_max_percent_by_grade[%d]=%v，期望 %v", sid, i, f, want)
			}
		}
		if !found {
			t.Errorf("%s 缺一夫当关 buff 声明", sid)
		}
	}
	// 护持：回合按级
	for i, sid := range []string{"1330701", "1330702", "1330703"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id %s", sid)
		}
		var found bool
		for _, eff := range data.EffectDefsOf(sid) {
			if eff.Type != "buff" || eff.Params["state"] != "护持" {
				continue
			}
			found = true
			arr, _ := eff.Params["turns_by_grade"].([]any)
			want := []float64{2, 3, 4}[i]
			if len(arr) < i+1 {
				t.Errorf("%s 缺 turns_by_grade（数据补丁 D-D）", sid)
			} else if f, _ := arr[i].(float64); f != want {
				t.Errorf("%s turns_by_grade[%d]=%v，期望 %v", sid, i, f, want)
			}
		}
		if !found {
			t.Errorf("%s 缺护持 buff 声明", sid)
		}
	}
	// 挑衅：降攻取负标记
	for _, sid := range []string{"1330801", "1330802", "1330803", "1330804", "1330805"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id %s", sid)
		}
		var found bool
		for _, eff := range data.EffectDefsOf(sid) {
			if eff.Type != "debuff" || eff.Params["attr"] != "iAttack" {
				continue
			}
			found = true
			if b, _ := eff.Params["attr_negative"].(bool); !b {
				t.Errorf("%s 挑衅 debuff 缺 attr_negative（数据补丁 D-B）", sid)
			}
		}
		if !found {
			t.Errorf("%s 缺挑衅 debuff", sid)
		}
	}
	// 蚩尤之力：客户端 fanwei3
	for _, sid := range []string{"1331001", "1331002", "1331003", "1331004"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("缺 by_id %s", sid)
		}
		if got, _ := info.Target["fanwei"].(string); got != "fanwei3" {
			t.Errorf("%s target.fanwei=%q，期望 fanwei3（数据补丁 D-I）", sid, got)
		}
	}
	// 苦行：池单倍（数据保留 shared_cap，引擎侧单倍）
	kuxing := data.ByGroup["133030"]
	if kuxing == nil || len(kuxing.EffectDefs) == 0 {
		t.Fatal("133030 缺 effect_defs")
	}
	if b, _ := kuxing.EffectDefs[0].Params["shared_cap"].(bool); !b {
		t.Error("133030 苦行应由 shared_cap 表达单份总量池")
	}
	if _, ok := kuxing.EffectDefs[0].Params["absorb_cap_formula"]; !ok {
		t.Error("133030 苦行缺 absorb_cap_formula")
	}
}

// TestJL133LeadWiring 伤害咽喉集成（fighteffect.go 插桩后转绿；当前预期红）。
// 断言的是「经 emitDamage 的真实路径」：绝境失效、神明减伤、战神回血、狂血暴击。
func TestJL133LeadWiring(t *testing.T) {
	t.Run("绝境_emitDamage整次失效", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		if got := e.emitDamage(jl133LeadPlayer, 11000, false); got != 0 {
			t.Fatalf("绝境应使经 emitDamage 的致命伤害整次失效，实得 %d", got)
		}
	})
	t.Run("神明_emitDamage减伤25%", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		if got := e.emitDamage(jl133LeadPlayer, 1000, false); got != 750 {
			t.Fatalf("神明应使 emitDamage 1000 → 750，实得 %d", got)
		}
	})
	t.Run("战神_emitDamage后回血", func(t *testing.T) {
		ctx, src := jl133LeadCtx()
		// 玩家非满血：回血 4255 才能有效落血（满血不产治疗行）。
		src.hps[jl133LeadPlayer] = [2]int32{5000, 12800}
		// 只学战神：若同时学神明，7000 会先被 ×0.75 降到 5250、不足 50% 上限，
		// 与「原始伤害超 50%」的判定产生歧义（desc 未定义，按实际承伤判定）。
		ctx.SetPassives(jl133LeadPlayer, []string{"1330105"})
		e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
		e.emitDamage(jl133LeadPlayer, 7000, false)
		var heal int32
		for _, r := range e.g.Rows {
			if r.Kind == "hp" && r.Target == jl133LeadPlayer && r.Value > 0 {
				heal = r.Value
			}
		}
		if heal != 4255 {
			t.Fatalf("战神应在受击后回血 4255，实得 %d（行=%+v）", heal, e.g.Rows)
		}
	})
	t.Run("狂血_暴击后上限与回血", func(t *testing.T) {
		ctx, _ := jl133LeadCtx()
		// 攻击者带暴击率，使 emitDamage 掷出暴击
		ctx.SetSource(&stubUnitSource{
			attrs: map[int32]map[string]uint64{
				jl133LeadPlayer: {"iQiangfeng": 982},
				jl133LeadEnemy:  {"iWuliBaoji": 100000}, // 暴击率封顶 75%
			},
			hps: map[int32][2]int32{
				jl133LeadPlayer: {12800, 12800},
				jl133LeadEnemy:  {5000, 5000},
			},
		})
		ctx.SetPassives(jl133LeadPlayer, []string{"1330205"})
		// 暴击掷骰是随机的（BaojiRate 封顶 75%），循环若干次直到暴击触发。
		var st *activeState
		for i := 0; i < 30 && st == nil; i++ {
			e := jl133LeadEngine(ctx, jl133LeadEnemy, "1000000")
			e.emitDamage(jl133LeadPlayer, 1000, true) // 物理轨
			st = ctx.FindState(jl133LeadPlayer, "狂血上限")
		}
		if st == nil || st.Attrs["iHpMax"] != 1773 {
			t.Fatalf("被暴击应登记狂血上限 1773，实得 %+v", st)
		}
	})
}

// TestJL133LeadNoWireNoise 内部状态键不得映射到客户端图标（防 50 行噪声）。
func TestJL133LeadNoWireNoise(t *testing.T) {
	for _, name := range []string{"狂血上限", jl133KuangXueState} {
		if key, ok := config.StatusWireKey(name); ok {
			t.Fatalf("%q 不应有 wire 映射，实得 %q（会每次暴击发图标）", name, key)
		}
	}
	if !strings.Contains(jl133JueJingCDKey, "133090") {
		t.Fatalf("绝境 CD 键 %q 应含组前缀 133090", jl133JueJingCDKey)
	}
}
