package fs2server

import (
	"encoding/json"
	dungeoncfg "fs2server/internal/dungeon"
	skillpkg "fs2server/internal/skill"
	"os"
	"testing"
)

// xuanguan_enemy_internal_test.go —— 玄关敌方职业化（2026-12-06 设计）验收。

// TestXuanGuanEnemyRulesLoad 规则加载：5 段、曲线端点衔接。
func TestXuanGuanEnemyRulesLoad(t *testing.T) {
	rules := LoadXuanGuanEnemyRules()
	if rules == nil {
		t.Fatal("敌方规则加载失败")
	}
	if len(rules.Segments) != 5 {
		t.Fatalf("应有 5 个境界段，实际 %d", len(rules.Segments))
	}
	want := []struct {
		from, to            int32
		hp, atk, def, grade int32
	}{
		// def 列为 2026-12-09 重标定后的线性基准值（旧 10/150/400/800/1200
		// 按 20000·v/(2000+v) 等效折算，减伤手感不变，见 TestXuanguanDefenceRescaled）。
		{1, 20, 100, 60, 100, 10},
		{21, 40, 3000, 400, 1395, 30},
		{41, 60, 12000, 900, 3333, 60},
		{61, 80, 35000, 1500, 5714, 90},
		{81, 100, 80000, 2200, 7500, 120},
	}
	for i, w := range want {
		s := rules.Segments[i]
		if s.From != w.from || s.To != w.to {
			t.Fatalf("第 %d 段区间 (%d-%d)，want (%d-%d)", i+1, s.From, s.To, w.from, w.to)
		}
		if s.HP[0] != w.hp || s.Attack[0] != w.atk || s.Defence[0] != w.def || s.Grade[0] != w.grade {
			t.Fatalf("第 %d 段起点属性不符: hp=%d atk=%d def=%d grade=%d",
				i+1, s.HP[0], s.Attack[0], s.Defence[0], s.Grade[0])
		}
		if i > 0 {
			prev := rules.Segments[i-1]
			if prev.To+1 != s.From {
				t.Fatalf("第 %d/%d 段层号不衔接: %d→%d", i, i+1, prev.To, s.From)
			}
			if prev.HP[1] != s.HP[0] || prev.Attack[1] != s.Attack[0] ||
				prev.Defence[1] != s.Defence[0] || prev.Grade[1] != s.Grade[0] {
				t.Fatalf("第 %d/%d 段属性端点不衔接", i, i+1)
			}
		}
	}
	if len(rules.Schools) != 6 || len(rules.Races) != 5 {
		t.Fatalf("门派/种族数量不符: schools=%d races=%d", len(rules.Schools), len(rules.Races))
	}
}

// TestBuildXuanGuanEnemiesLayer100 第 100 层：3–5 只、以人形为主、曲线终点属性。
func TestBuildXuanGuanEnemiesLayer100(t *testing.T) {
	lvl := dungeoncfg.GetXuanGuanLevel(100)
	if lvl == nil {
		t.Fatal("第100层配置为空")
	}
	rules := LoadXuanGuanEnemyRules()
	enemies := buildXuanGuanEnemies(lvl)
	if len(enemies) < 3 || len(enemies) > 5 {
		t.Fatalf("第100层敌人数量应在 3-5，实际 %d", len(enemies))
	}
	humans := 0
	for _, e := range enemies {
		if e.Faction != "" {
			humans++
		}
		if e.Name == "首领·"+rules.Boss.Name {
			if e.Grade != 225 {
				t.Errorf("第100层首领 grade 应为 150×1.5=225，实际 %d", e.Grade)
			}
			if e.Attack != 4500 {
				t.Errorf("首领攻击应为 3000×1.5=4500，实际 %d", e.Attack)
			}
			if e.HP != 225000 {
				t.Errorf("首领气血应为 150000×1.5=225000，实际 %d", e.HP)
			}
			continue
		}
		if e.Grade != 150 {
			t.Errorf("第100层 grade 应为 150，实际 %d", e.Grade)
		}
		if e.HP != 150000 {
			t.Errorf("第100层 HP 应为 150000，实际 %d", e.HP)
		}
		if e.Attack != 3000 {
			t.Errorf("第100层攻击应为 3000，实际 %d", e.Attack)
		}
	}
	if humans*2 <= len(enemies) {
		t.Errorf("灵虚段应以人形为主，实际人形 %d/%d", humans, len(enemies))
	}
}

// TestXuanGuanEnemyFixedSeed 同层固定种子：连续两次生成完全一致。
func TestXuanGuanEnemyFixedSeed(t *testing.T) {
	lvl := dungeoncfg.GetXuanGuanLevel(66)
	a := buildXuanGuanEnemies(lvl)
	b := buildXuanGuanEnemies(lvl)
	if len(a) != len(b) || len(a) == 0 {
		t.Fatalf("两次生成数量不一致: %d vs %d", len(a), len(b))
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Name != y.Name || x.Shape != y.Shape || x.Faction != y.Faction ||
			x.Race != y.Race || x.Role != y.Role ||
			x.HP != y.HP || x.Attack != y.Attack || x.Defence != y.Defence {
			t.Fatalf("第 %d 只生成不一致: %+v vs %+v", i, x, y)
		}
		if len(x.Skills) != len(y.Skills) {
			t.Fatalf("第 %d 只技能数量不一致: %d vs %d", i, len(x.Skills), len(y.Skills))
		}
		for j := range x.Skills {
			if x.Skills[j].ID != y.Skills[j].ID {
				t.Fatalf("第 %d 只技能 %d 不一致: %s vs %s", i, j, x.Skills[j].ID, y.Skills[j].ID)
			}
		}
	}
}

// TestXuanGuanBossLayer 首领层：每 20 层存在「玄关首席」、4 技能、属性 ×1.5。
func TestXuanGuanBossLayer(t *testing.T) {
	rules := LoadXuanGuanEnemyRules()
	if rules == nil {
		t.Fatal("敌方规则加载失败")
	}
	for _, level := range []int32{20, 40, 60, 80, 100} {
		lvl := dungeoncfg.GetXuanGuanLevel(level)
		enemies := buildXuanGuanEnemies(lvl)
		var boss *FightEnemy
		var base *FightEnemy
		for _, e := range enemies {
			if e.Name == "首领·"+rules.Boss.Name {
				boss = e
				continue
			}
			if base == nil {
				base = e
			}
		}
		if boss == nil {
			t.Fatalf("第%d层缺少首领单位", level)
		}
		if len(boss.Skills) != 4 {
			t.Errorf("第%d层首领应有 4 个技能，实际 %d", level, len(boss.Skills))
		}
		if base == nil {
			continue
		}
		wantHP := int32(float64(base.HP)*rules.Boss.Scale + 0.5)
		if boss.HP != wantHP {
			t.Errorf("第%d层首领气血应为同层 %.2f 倍（%d），实际 %d",
				level, rules.Boss.Scale, wantHP, boss.HP)
		}
	}
}

// TestEnemySkillPools 技能池：人形六门派、怪物五种族 × 五境界均能取到技能。
func TestEnemySkillPools(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		t.Fatalf("技能数据加载失败: %v", err)
	}
	for school := int32(1); school <= 6; school++ {
		if pool := humanEnemySkillPool(data, school, 150); len(pool) == 0 {
			t.Errorf("门派 %s 无主动技能池", SCHOOL_NAMES[school])
		}
	}
	for _, race := range []string{"仙灵", "精怪", "魔", "魂", "异物"} {
		for jj := uint32(1); jj <= 5; jj++ {
			if pool := SummonRaceSkillIDs(race, jj); len(pool) == 0 {
				t.Errorf("种族 %s 境界 %d 无技能池", race, jj)
			}
		}
	}
}

// TestEnemySkillRoles 生成结果的定位/技能数量约束。
func TestEnemySkillRoles(t *testing.T) {
	for _, level := range []int32{41, 70} {
		enemies := buildXuanGuanEnemies(dungeoncfg.GetXuanGuanLevel(level))
		hasDamage := false
		for _, e := range enemies {
			if e.Role == "damage" {
				hasDamage = true
			}
			if e.Name == "首领·"+LoadXuanGuanEnemyRules().Boss.Name {
				if len(e.Skills) > 4 {
					t.Errorf("第%d层首领技能超过 4 个: %d", level, len(e.Skills))
				}
				continue
			}
			if len(e.Skills) > 3 {
				t.Errorf("第%d层普通敌人技能超过 3 个: %d", level, len(e.Skills))
			}
			for _, sk := range e.Skills {
				switch sk.Category {
				case "damage", "control", "support":
				default:
					t.Errorf("第%d层技能 %s 定位非法: %q", level, sk.ID, sk.Category)
				}
				if sk.CD < 1 {
					t.Errorf("技能 %s 冷却应至少 1，实际 %d", sk.ID, sk.CD)
				}
			}
		}
		if !hasDamage {
			t.Errorf("第%d层队伍应至少 1 个 damage 定位", level)
		}
	}
}

// TestChooseEnemySkillMPAndCD AI 选技：蓝量不足剔除、CD 未好剔除。
func TestChooseEnemySkillMPAndCD(t *testing.T) {
	srv := NewServer(nil)
	fs := &BattleState{Ctx: NewTurnCtx()}
	e := &FightEnemy{
		ID: 900001,
		MP: 10,
		Skills: []EnemySkill{
			{ID: "skill_a", Category: "damage", MPNeed: 10, CD: 1},
			{ID: "skill_b", Category: "damage", MPNeed: 999, CD: 1},
		},
	}
	sk := srv.XuanGuan().chooseEnemySkill(fs, e)
	if sk == nil || sk.ID != "skill_a" {
		t.Fatalf("应选中蓝量足够的 skill_a，实际 %+v", sk)
	}
	fs.setEnemySkillCD(e.ID, "skill_a", 1)
	if sk := srv.XuanGuan().chooseEnemySkill(fs, e); sk != nil {
		t.Fatalf("唯一可用技能在 CD 中时应返回 nil，实际 %+v", sk)
	}
	fs.tickEnemyCDs()
	if left := fs.enemySkillCDLeft(e.ID, "skill_a"); left != 0 {
		t.Fatalf("回合末 CD 应递减到 0，实际 %d", left)
	}
	e.MP = 0
	if sk := srv.XuanGuan().chooseEnemySkill(fs, e); sk != nil {
		t.Fatalf("蓝量不足时应返回 nil，实际 %+v", sk)
	}
}

// TestEnemyDamageReduction 防御/抗性减伤按「目标有非零快照即生效」结算。
//
// 口径变更（属性加成审计第五轮，用户拍板方案 A）：旧实现用 IsEnemyUnit 闸住，
// 玩家/灵兽的 iDefence / iFashuKangxing 不提供任何通用减免（iFashuKangxing
// 更是彻底死键：skills_data 里 #k(iFashuKangxing) 引用 0 处）。现改为
// 非零快照即减伤，敌我同口径；快照为 0 的普通遇敌/杀劫敌人仍不减伤。
func TestEnemyDamageReduction(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(100002, UnitHero, 1, 9)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			900001: {"iDefence": 2000, "iFashuKangxing": 2000},
			100001: {"iDefence": 2000, "iFashuKangxing": 2000},
			100002: {}, // 无防御/法抗快照：不应减伤
		},
		hps: map[int32][2]int32{
			900001: {100000, 100000},
			100001: {100000, 100000},
			100002: {100000, 100000},
		},
	})
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{Caster: 100001, SkillID: "test"}}
	// 防御 2000 → 线性基准 2000×100/20000=10% → 900（统一公式，敌我同口径）。
	if got := e.emitDamage(900001, 1000, true); got != 900 {
		t.Fatalf("敌方物理减伤后应为 900，实际 %d", got)
	}
	if got := e.emitDamage(900001, 1000, false); got != 900 {
		t.Fatalf("敌方法术减伤后应为 900，实际 %d", got)
	}
	// 玩家目标同样按快照减伤（敌我同口径）。
	if got := e.emitDamage(100001, 1000, true); got != 900 {
		t.Fatalf("玩家物理减伤后应为 900，实际 %d", got)
	}
	if got := e.emitDamage(100001, 1000, false); got != 900 {
		t.Fatalf("玩家法术减伤后应为 900，实际 %d", got)
	}
	// 无快照的目标不减伤（普通遇敌/杀劫敌人快照为 0 的既有行为不变）。
	if got := e.emitDamage(100002, 1000, true); got != 1000 {
		t.Fatalf("无防御快照的目标物理伤害应不减伤，实际 %d", got)
	}
	if got := e.emitDamage(100002, 1000, false); got != 1000 {
		t.Fatalf("无法抗快照的目标法术伤害应不减伤，实际 %d", got)
	}
}

// TestDamageReductionBasis 统一线性基准（2026-12-09 用户拍板）：
// 减伤% = 值×100/20000，封顶 75%。全体系（玄关敌方/灵兽/玩家）共用。
func TestDamageReductionBasis(t *testing.T) {
	if err := LoadCombatRules(); err != nil {
		t.Fatalf("LoadCombatRules: %v", err)
	}
	cases := []struct {
		def  uint64
		want int64
	}{
		{0, 0}, {300, 1}, {750, 3}, {2000, 10},
		{4247, 21}, {7500, 37}, {15000, 75},
		{16000, 75}, {20000, 75}, {999999, 75},
	}
	for _, c := range cases {
		if got := DamageReductionPct(c.def); got != c.want {
			t.Errorf("DamageReductionPct(%d)=%d，期望 %d", c.def, got, c.want)
		}
	}
}

// TestXuanguanDefenceRescaled 玄关防御/法抗数值必须已重标定到线性基准：
// JSON 端点应等于旧双曲线曲线端点（下表）按 conv(v)=round(20000·v/(2000+v))
// 的折算值，且新旧公式减伤差 ≤1%（整数截断容差）。
// 防止「改了公式忘了改数值」导致玄关战斗难度漂移。
func TestXuanguanDefenceRescaled(t *testing.T) {
	if err := LoadCombatRules(); err != nil {
		t.Fatalf("LoadCombatRules: %v", err)
	}
	raw, err := os.ReadFile("internal/assets/embed/data/xuanguan_enemy_rules.json")
	if err != nil {
		t.Fatalf("读 xuanguan_enemy_rules.json: %v", err)
	}
	var doc struct {
		Segments []struct {
			Jingjie int32    `json:"jingjie"`
			Defence [2]int32 `json:"defence"`
			Kang    [2]int32 `json:"kang"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("解析: %v", err)
	}
	// 重标定前的旧曲线端点（旧双曲线 2000/(2000+def) 的校准区间）。
	oldSegs := map[int32]struct {
		defence [2]int32
		kang    [2]int32
	}{
		1: {[2]int32{10, 150}, [2]int32{0, 100}},
		2: {[2]int32{150, 400}, [2]int32{100, 300}},
		3: {[2]int32{400, 800}, [2]int32{300, 600}},
		4: {[2]int32{800, 1200}, [2]int32{600, 900}},
		5: {[2]int32{1200, 1600}, [2]int32{900, 1200}},
	}
	// conv 把旧值折算为新基准下的等效值：新减伤 def'/200 ≈ 旧减伤 def/(2000+def)。
	conv := func(v int32) int32 {
		if v <= 0 {
			return 0
		}
		return int32(float64(v)*20000/float64(2000+v) + 0.5)
	}
	// 旧减伤%（整数向下取整口径）。
	oldRate := func(v int32) int64 { return int64(v) * 100 / (2000 + int64(v)) }
	for _, seg := range doc.Segments {
		old, ok := oldSegs[seg.Jingjie]
		if !ok {
			t.Fatalf("境界%d 不在旧曲线对照表里，表需同步更新", seg.Jingjie)
		}
		for _, pair := range []struct {
			name string
			got  [2]int32
			want [2]int32
		}{{"defence", seg.Defence, old.defence}, {"kang", seg.Kang, old.kang}} {
			for i, ov := range pair.want {
				nv := pair.got[i]
				if want := conv(ov); nv != want {
					t.Errorf("境界%d %s[%d]=%d，期望折算值 %d（旧值 %d）",
						seg.Jingjie, pair.name, i, nv, want, ov)
				}
				if ov > 0 {
					o, n := oldRate(ov), DamageReductionPct(uint64(nv))
					if n < o-1 || n > o+1 {
						t.Errorf("境界%d %s[%d]：新减伤 %d%% 与旧口径 %d%% 偏差超容差",
							seg.Jingjie, pair.name, i, n, o)
					}
				}
			}
		}
	}
}
