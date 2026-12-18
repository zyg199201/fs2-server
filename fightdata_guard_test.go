package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
	"time"
)

// TestSkillHitFormulaTargetResistance 数据守卫（2026-12-14 口径统一）：
// 控制系命中率一律按客户端 desc 的权威写法——常数基数 100 减去「目标实际抗性 /
// 施法者强度 ×100」，再加法术穿透成长项；不得再退回「示例目标抗性常数
// （200/680/…）+ 施法者强度」的旧写法。
// 历史：2026-12-06 曾按 300/600/800/1250/1500 抗性基准重标定，该口径已废弃。
func TestSkillHitFormulaTargetResistance(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	tail := "+#k(iFashuChuantou)^0.67/(20+#k(iGrade)*1.5)*100"
	// ① 展示形态：by_id.formula 必须逐字等于客户端权威 desc 的 #f[...] 原文（含示例抗性常数）。
	cases := []struct {
		id, want, descFrag, sample string
	}{
		{"1120301", "70+100-200/#k(iQiangfeng)*100-70" + tail, "抗风200，法术抗性等级210", "200/#k(iQiangfeng)"},
		{"1120302", "70+100-680/#k(iQiangfeng)*100-70" + tail, "抗风680，法术抗性等级420", "680/#k(iQiangfeng)"},
		{"1120303", "70+100-2000/#k(iQiangfeng)*100-70" + tail, "抗风2000，法术抗性等级680", "2000/#k(iQiangfeng)"},
		{"1120304", "70+100-4000/#k(iQiangfeng)*100-70" + tail, "抗风4000，法术抗性等级980", "4000/#k(iQiangfeng)"},
		{"1120305", "70+100-10000/#k(iQiangfeng)*100-70" + tail, "抗风10000，法术抗性等级1660", "10000/#k(iQiangfeng)"},
	}
	for _, tc := range cases {
		info := data.ByID[tc.id]
		if info == nil {
			t.Fatalf("by_id 缺 %s", tc.id)
		}
		if info.Formula == nil || *info.Formula != tc.want {
			t.Fatalf("%s formula=%v 应为客户端原文 %q", tc.id, info.Formula, tc.want)
		}
		if len(info.Formulas) == 0 || info.Formulas[0] != tc.want {
			t.Fatalf("%s formulas=%v 应为 %q", tc.id, info.Formulas, tc.want)
		}
		if !strings.Contains(info.Desc, tc.descFrag) {
			t.Fatalf("%s desc 应含 %q，实得: %s", tc.id, tc.descFrag, info.Desc)
		}
		if !strings.Contains(info.Desc, tc.sample) {
			t.Fatalf("%s desc 应保留客户端示例常数 %q，实得: %s", tc.id, tc.sample, info.Desc)
		}
	}
	// ② 结算形态：控制类 defs 的 hit_chance_formula 必须按"目标实际抗性"求值
	// （裁决 2026-12-14：控制率统一用目标抗性，不再用示例常数）。
	wantRate := "100-#k(iKangfeng)/#k(iQiangfeng)*100" + tail
	g := data.ByGroup["112080"]
	if g == nil || len(g.EffectDefs) == 0 {
		t.Fatal("缺 by_group.112080（剑指亡魂）")
	}
	found := false
	for _, d := range g.EffectDefs {
		if st, _ := d.Params["state"].(string); st == "亡魂" {
			f, _ := d.Params["hit_chance_formula"].(string)
			found = strings.Contains(f, "#k(iKangfeng)")
			if found && f != wantRate {
				t.Fatalf("112080 亡魂命中率应为 %q，实得 %q", wantRate, f)
			}
		}
	}
	if !found {
		t.Fatal("112080 亡魂缺按目标抗性求值的 hit_chance_formula")
	}
	for _, sid := range []string{"1230101", "1230201"} {
		info := data.ByID[sid]
		if info == nil || len(info.EffectDefs) == 0 {
			t.Fatalf("by_id 缺 %s defs", sid)
		}
		ok := false
		for _, d := range info.EffectDefs {
			st, _ := d.Params["state"].(string)
			f, _ := d.Params["hit_chance_formula"].(string)
			if st == "中邪" && strings.Contains(f, "#k(iKangfeng)") {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s 中邪缺按目标抗性求值的 hit_chance_formula", sid)
		}
	}
}

// TestFabaoPerLevelFormulas 数据守卫（#66/#67）：kind=fabao 且有 effect_defs 的
// 条目，defs 中引用的公式表达式必须属于该条目自身的 Formulas per-level 权威表
// （1 级 +340 / 2~4 级 +2182 实证）——防管道回归「统一 base 一口价公式」。
// 例外：desc 本无 #f 公式段的近似口径条目（181060 水镜 / 181080 夺魄 /
// 181110 风驰 / 181120 不可侵犯 / 181090 乾坤清定），其近似公式不走 per-level 表。
func TestFabaoPerLevelFormulas(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	approx := map[string]bool{
		"181060": true, "181080": true, "181110": true,
		"181120": true, "181090": true,
	}
	n := 0
	for sid, info := range data.ByID {
		if info.Kind != "fabao" || len(info.EffectDefs) == 0 {
			continue
		}
		if approx[sid[:len(sid)-1]] {
			continue
		}
		n++
		own := map[string]bool{}
		for _, f := range info.Formulas {
			own[f] = true
		}
		for _, d := range info.EffectDefs {
			for _, key := range []string{"formula", "value_formula"} {
				expr, _ := d.Params[key].(string)
				if expr != "" && !own[expr] {
					t.Errorf("fabao 技 %s defs 公式 %q 不在自身 per-level 表 %v（管道回退了 base 一口价？）",
						sid, expr, info.Formulas)
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("未找到带 effect_defs 的 fabao 条目——数据挂载丢失")
	}
}

// TestFabaoShentongDebuff 数据守卫（#66）：1810101 神通降魔 desc「降低其速度300」
// —— defs 必须含 debuff 段（iSpeed 300），防 catalog 漏段回归。
func TestFabaoShentongDebuff(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	info := data.ByID["1810101"]
	if info == nil {
		t.Fatal("by_id 缺 1810101")
	}
	for _, d := range info.EffectDefs {
		if d.Type != "debuff" {
			continue
		}
		if attr, _ := d.Params["attr"].(string); attr != "iSpeed" {
			t.Fatalf("1810101 debuff attr=%v，want iSpeed", attr)
		}
		if v, _ := d.Params["value"].(float64); v != 300 {
			t.Fatalf("1810101 debuff value=%v，want 300", v)
		}
		return
	}
	t.Fatal("1810101 defs 缺 debuff 降速段（#66 回归）")
}

// TestFabaoSkillIDsTypeRange 数据守卫（#73）：fabaoSkillIDs 覆盖 info_fabao_config
// 全部 TypeID（实测 101..110）——旧范围 101..109 漏 110 招妖幡（skill1..4=
// 1811001..1811004 万妖降服，战斗技能表永不返回 → 技能失效）。
func TestFabaoSkillIDsTypeRange(t *testing.T) {
	for _, tc := range []struct {
		typeID uint32
		want   []uint32
	}{
		{101, []uint32{1810101, 1810102, 1810103, 1810104}},
		{104, []uint32{1810401, 1810402, 1810403, 1810404}},
		{110, []uint32{1811001, 1811002, 1811003, 1811004}},
		{111, nil},
		{100, nil},
	} {
		got := fabaoSkillIDs(tc.typeID)
		if len(got) != len(tc.want) {
			t.Fatalf("fabaoSkillIDs(%d) = %v，want %v", tc.typeID, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("fabaoSkillIDs(%d)[%d] = %d，want %d", tc.typeID, i, got[i], tc.want[i])
			}
		}
	}
	// 110 招妖幡技能在 skills_data.json 有结构化声明（万妖降服 buff）
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	if defs := data.EffectDefsOf("1811001"); len(defs) == 0 {
		t.Fatal("1811001 缺 effect_defs——110 号法宝技能无法执行")
	}
}

// TestAuditedBuffFamilies_GumaiYinshenJinxianzhen 人工审核批次守卫（2026-12-02
// AUDIT：固脉/云归/金仙阵三族 11 条）。校验声明结构与客户端权威字段一致：
// 持续回合 = info_skill_config.bout_last（固脉/金仙阵 5、云归 3）；固脉
// attr=iHpMax 走逐级公式；金仙阵 attr 数组同值（iDefence+iKang*，灵公显圣
// 口径）。任何一条丢失/变形都会让对应技能静默回退单体口径。
func TestAuditedBuffFamilies_GumaiYinshenJinxianzhen(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	type wantDef struct {
		state string
		turns int32
		attrs []string
		hasFm bool
		sid   string
	}
	for _, tc := range []wantDef{
		{state: "gumai", turns: 5, attrs: []string{"iHpMax"}, hasFm: true, sid: "1231201"},
		{state: "gumai", turns: 5, attrs: []string{"iHpMax"}, hasFm: true, sid: "1231204"},
		{state: "yinshen", turns: 3, attrs: nil, hasFm: false, sid: "1231001"},
		{state: "yinshen", turns: 3, attrs: nil, hasFm: false, sid: "1231003"},
		{state: "jinxianzhen", turns: 5,
			attrs: []string{"iDefence", "iKangdi", "iKangshui", "iKangfeng", "iKanghuo"},
			hasFm: true, sid: "1531301"},
		{state: "jinxianzhen", turns: 5,
			attrs: []string{"iDefence", "iKangdi", "iKangshui", "iKangfeng", "iKanghuo"},
			hasFm: true, sid: "1531304"},
	} {
		defs := data.EffectDefsOf(tc.sid)
		if len(defs) != 1 {
			t.Fatalf("%s 应恰 1 条 buff 声明，实得 %d 条", tc.sid, len(defs))
		}
		p := defs[0].Params
		if st, _ := p["state"].(string); st != tc.state {
			t.Fatalf("%s state=%v，want %s", tc.sid, p["state"], tc.state)
		}
		if tv, _ := p["turns"].(float64); int32(tv) != tc.turns {
			t.Fatalf("%s turns=%v，want %d", tc.sid, p["turns"], tc.turns)
		}
		// attr：单键或数组都归一成集合比对
		var gotAttrs []string
		switch av := p["attr"].(type) {
		case string:
			gotAttrs = []string{av}
		case []any:
			for _, x := range av {
				if s, ok := x.(string); ok {
					gotAttrs = append(gotAttrs, s)
				}
			}
		}
		if len(gotAttrs) != len(tc.attrs) {
			t.Fatalf("%s attr=%v，want %v", tc.sid, p["attr"], tc.attrs)
		}
		for i := range tc.attrs {
			if gotAttrs[i] != tc.attrs[i] {
				t.Fatalf("%s attr[%d]=%s，want %s", tc.sid, i, gotAttrs[i], tc.attrs[i])
			}
		}
		if tc.hasFm {
			if fm, ok := p["value_formula"].(string); !ok || fm == "" {
				t.Fatalf("%s 缺 value_formula 公式", tc.sid)
			}
		}
	}
}

// TestFenghanTargetTop4Speed 真机修复回归（2026-12-02 录像 10:37：风寒只打 1
// 个目标）：desc「对敌方速度最高的4个单位造成持续风伤害」与星落同语义——
// 审核源 _why 注记写明 sort by speed desc count4，但 target 字段误写成
// single（注记与字段不一致的手误）。守卫声明结构 + sort 分支真实命中数。
func TestFenghanTargetTop4Speed(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	g := data.ByGroup["141010"]
	if g == nil {
		t.Fatal("缺 141010 风寒组")
	}
	tgt := g.Target
	if tgt == nil {
		t.Fatal("141010 组级 target 缺失")
	}
	if sel, _ := tgt["selector"].(string); sel != "sort" {
		t.Fatalf("141010 selector=%v，want sort", tgt["selector"])
	}
	if by, _ := tgt["by"].(string); by != "speed" {
		t.Fatalf("141010 by=%v，want speed", tgt["by"])
	}
	if c, _ := tgt["count"].(float64); int(c) != 4 {
		t.Fatalf("141010 count=%v，want 4", tgt["count"])
	}

	// resolveSkill 端到端：6 敌施放风寒，4 目标各挂 fenghan dot
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for i, order := range []int32{13, 8, 18, 12, 14, 7} {
		ctx.RegisterAt(int32(900001+i), UnitEnemy, 2, order)
	}
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangfeng": 982, "iHpMax": 12800, "iMpMax": 6400},
		},
		hps: map[int32][2]int32{
			100001: {12800, 12800},
			900001: {5000, 5000}, 900002: {5000, 5000}, 900003: {5000, 5000},
			900004: {5000, 5000}, 900005: {5000, 5000}, 900006: {5000, 5000},
		},
		mps:    map[int32][2]int32{100001: {6000, 6400}},
		skills: map[int32][]uint32{100001: {1410103}},
	})
	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1410103", Force: 2, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	got := map[int32]bool{}
	for _, a := range plans[0].Groups[0].Addons {
		if a.Key == "fenghan" && !a.Clear {
			got[a.Target] = true
		}
	}
	if len(got) != 4 {
		t.Fatalf("风寒应命中 4 目标（速度 top4），实得 %d: %v", len(got), got)
	}
}

// TestFenghanSpeedSelectorRegression 修复回归（2026-12-02）：风寒/星落
// 「敌方速度最高 4」曾因敌方无属性表退化成「站位号最小 4」——Attr 对敌方
// 返回 (0,false)，全部 key=0 并列后按站位号升序兜底（fighttargets.go:525），
// 录像实得 {900006,900002,900004,900001}。敌方唯一可用的速度代理是站位号
// Order（见 enemyAttrs），改后应取站位号最高 4 个。
//
// 注意 TestFenghanTargetTop4Speed 走测试 stub，不覆盖生产路径，故本测试直接用
// *BattleState 作 source。
func TestFenghanSpeedSelectorRegression(t *testing.T) {
	fs := newSoloBattleStateForTest(100001)
	hero := soloPlayerForTest(fs)
	hero.HP, hero.MaxHP, hero.MP, hero.MaxMP = 12800, 12800, 6400, 6400
	hero.St = &PlayerState{
		UID:    100001,
		Attrs:  map[string]uint64{"iQiangfeng": 982, "iHpMax": 12800, "iMpMax": 6400},
		Skills: []uint32{1410103},
	}
	fs.Active, fs.Turn = true, 1
	fs.Enemies = []*FightEnemy{
		{ID: 900001, Name: "刀客", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 13},
		{ID: 900002, Name: "剑客", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 8},
		{ID: 900003, Name: "道士", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 18},
		{ID: 900004, Name: "和尚", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 12},
		{ID: 900005, Name: "妖狐", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 14},
		{ID: 900006, Name: "山贼", HP: 5000, MaxHP: 5000, MP: 2500, MaxMP: 2500, Order: 7},
	}
	want := map[int32]uint64{900001: 13, 900002: 8, 900003: 18, 900004: 12, 900005: 14, 900006: 7}
	for id, w := range want {
		if v, ok := fs.Attr(id, "iSpeed"); !ok || v != w {
			t.Fatalf("Attr(%d,\"iSpeed\")=(%d,%v)，want (%d,true)", id, v, ok, w)
		}
	}
	if _, ok := fs.Attr(900001, "iQiangfeng"); ok {
		t.Fatal("敌方不应有 iQiangfeng（enemyAttrs 只暴露 iSpeed）")
	}

	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for _, e := range fs.Enemies {
		ctx.RegisterAt(e.ID, UnitEnemy, 2, e.Order)
	}
	ctx.SetSource(fs)
	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1410103", Force: 2, Order: 13}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	got := map[int32]bool{}
	for _, a := range plans[0].Groups[0].Addons {
		if a.Key == "fenghan" && !a.Clear {
			got[a.Target] = true
		}
	}
	// 站位号（现速度代理）降序 top4 = 900003(18)/900005(14)/900001(13)/900004(12)
	if len(got) != 4 || !got[900003] || !got[900005] || !got[900001] || !got[900004] {
		t.Fatalf("风寒应命中站位号最高 4 个 {900003,900005,900001,900004}，实得 %v", got)
	}
	if got[900006] || got[900002] {
		t.Fatalf("站位号最小的 900006/900002 不应被选中，实得 %v", got)
	}

	// 即时伤害（用户规则 2026-12-02：所有 Dot 均有直接伤害+持续伤害）：
	// instant=true 使施放当回合每个目标多一条 5 伤害行。
	// 1410103 是 3 级风寒，per-level 公式 (强风+982)/3 → (982+982)/3 = 654.67
	// → 引擎取 655。只数 hp 行：同组还有一条 Kind="mp" 的 -471 是耗蓝
	// （need="mp:#f[#k(iGrade)*5*2.3]" = 41*5*2.3 = 471），不是伤害。
	rows := map[int32]int32{}
	for _, r := range plans[0].Groups[0].Rows {
		if r.Value < 0 && r.Kind == "hp" {
			rows[r.Target] = r.Value
		}
	}
	if len(rows) != 4 {
		t.Fatalf("风寒应出 4 条即时伤害行，实得 %d: %v", len(rows), rows)
	}
	// (982+982)/3 = 654.67：整数除得 -654，引擎浮点后取整得 -655，两者都合法
	for id, v := range rows {
		if v > -654 || v < -655 {
			t.Fatalf("风寒即时伤害 %d = %d，want -654..-655（(982+982)/3）", id, v)
		}
	}
}

// TestXueyiJingtianSealConsistency 校正守卫（2026-12-02 用户裁决）：
// ① 雪衣 142090 是己方防御技——target.side=ally，desc 标注「使己方一个单位…无法被
//
//	攻击到」，effect_defs 隐身 buff 必须带 traits untargetable（缺 trait 则隐身后
//	仍可被敌方 resolveTargets 选中攻击，说明与生效逻辑脱节——修复前实机把敌方
//	900002 弄隐身的录像 18-12-16 回合8 即 enemy 侧误配实证）。
//
// ② 镜天 142070 desc 标注「封印」——effect_defs 镜天 buff 带 traits untargetable；
//
//	状态键保持「镜天」不并入冰冻的「seal」（AddState 同键合并会 turns 覆盖/到期
//	清除连坐），无客户端映射按基线口径跳 50 行。
func TestXueyiJingtianSealConsistency(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	// ① 雪衣：组级 + by_id 双查
	g := data.ByGroup["142090"]
	if g == nil {
		t.Fatal("缺 142090 雪衣组")
	}
	if side, _ := g.Target["side"].(string); side != "ally" {
		t.Fatalf("雪衣组 target.side=%v，want ally（防御技）", g.Target["side"])
	}
	if len(g.EffectDefs) != 1 {
		t.Fatalf("雪衣应恰 1 条 buff 声明，实得 %d", len(g.EffectDefs))
	}
	p := g.EffectDefs[0].Params
	if st, _ := p["state"].(string); st != "隐身" {
		t.Fatalf("雪衣 state=%v，want 隐身", p["state"])
	}
	if tv, _ := p["turns"].(float64); int(tv) != 2 {
		t.Fatalf("雪衣 turns=%v，want 2", p["turns"])
	}
	hasUT := false
	if tr, ok := p["traits"].([]any); ok {
		for _, x := range tr {
			if s, _ := x.(string); s == "untargetable" {
				hasUT = true
			}
		}
	}
	if !hasUT {
		t.Fatal("雪衣 effect_defs 缺 traits untargetable——隐身单位仍可被选中攻击")
	}
	for _, sid := range []string{"1420901"} {
		info := data.ByID[sid]
		if info == nil || side2(info.Target) != "ally" {
			t.Fatalf("雪衣 by_id %s target.side 应 ally", sid)
		}
	}
	// ② 镜天：desc 标注封印 + 运行时 traits untargetable + 状态键独立
	for _, sid := range []string{"1420701", "1420702", "1420703", "1420704"} {
		info := data.ByID[sid]
		if info == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		if !containsSub(info.Desc, "封印") {
			t.Fatalf("镜天 %s desc 未标注「封印」", sid)
		}
	}
	gt := data.ByGroup["142070"]
	if gt == nil || len(gt.EffectDefs) == 0 {
		t.Fatal("缺 142070 镜田组 effect_defs")
	}
	gp := gt.EffectDefs[0].Params
	if st, _ := gp["state"].(string); st != "镜天" {
		t.Fatalf("镜天状态键=%v，want 镜天（不并入 seal 防同键合并）", gp["state"])
	}
	ut := false
	if tr, ok := gp["traits"].([]any); ok {
		for _, x := range tr {
			if s, _ := x.(string); s == "untargetable" {
				ut = true
			}
		}
	}
	if !ut {
		t.Fatal("镜天 effect_defs 缺 traits untargetable——「无法被攻击到」不生效")
	}
}

// TestXueyiAllyUntargetable 端到端回归：施放雪衣 1420901 选己方单位 → 目标
// 置 FlagUntargetable（修复前 enemy 侧 + 无 trait，敌方照常被点名）；50 行走
// 客户端映射 yinshen；不产生任何指向敌方的行。
func TestXueyiAllyUntargetable(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	for i, order := range []int32{13, 8, 18, 12, 14, 7} {
		ctx.RegisterAt(int32(900001+i), UnitEnemy, 2, order)
	}
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangshui": 982, "iHpMax": 12800, "iMpMax": 6400},
		},
		hps: map[int32][2]int32{
			100001: {8000, 12800},
			900001: {5000, 5000}, 900002: {5000, 5000}, 900003: {5000, 5000},
			900004: {5000, 5000}, 900005: {5000, 5000}, 900006: {5000, 5000},
		},
		mps:    map[int32][2]int32{100001: {6000, 6400}},
		skills: map[int32][]uint32{100001: {1420901}},
	})
	// 点选己方 (force1, order8) = 玩家自己
	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1420901", Force: 1, Order: 8}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if !ctx.HasFlag(100001, FlagUntargetable) {
		t.Fatal("雪衣隐身后目标未置 FlagUntargetable——仍可被敌方选中（说明/生效不一致）")
	}
	rows := plans[0].Groups[0].Addons
	if len(rows) != 1 || rows[0].Key != "yinshen" || rows[0].Target != 100001 {
		t.Fatalf("雪衣应发 1 条 yinshen 50 行给己方，实得 %+v", rows)
	}
	if rows[0].Bout == nil || *rows[0].Bout != 2 {
		t.Fatalf("yinshen 行 bout=%v，want 2", rows[0].Bout)
	}
	for _, r := range plans[0].Groups[0].Rows {
		if r.Target/100000 == 9 {
			t.Fatalf("雪衣不应产生指向敌方的行: %+v", r)
		}
	}
}

// TestJingtianUntargetableSkipWire 端到端回归：施放镜天 → 己方目标置
// FlagUntargetable + 首跳回血；「镜天」无客户端状态映射，按基线口径跳 50 行
// （addons 为空——发中文键会被 composer 白名单拒整条施法流）。
func TestJingtianUntargetableSkipWire(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(100002, UnitHero, 1, 18)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangshui": 982, "iHpMax": 12800, "iMpMax": 6400},
			100002: {"iHpMax": 12800},
		},
		hps: map[int32][2]int32{
			100001: {8000, 12800}, 100002: {8000, 12800},
		},
		mps:    map[int32][2]int32{100001: {6000, 6400}},
		skills: map[int32][]uint32{100001: {1420703}},
	})
	// 点选己方队友 (force1, order18) = 100002
	plans, err := resolveSkill(ctx, FightCmd{OpID: 100001, Action: "skill",
		SkillID: "1420703", Force: 1, Order: 18}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	if !ctx.HasFlag(100002, FlagUntargetable) {
		t.Fatal("镜天封印未置 FlagUntargetable——「无法被攻击到」不生效")
	}
	// 2026-12-02 校正：镜天应冰封己方目标——状态键保持服务端独立「镜天」（防与
	// 冰冻 seal 同键合并），wire 行经 wireOverrides 映射到客户端 seal（冰封图标
	// +倒计时可见，到期 51 清除）。
	g := plans[0].Groups[0]
	if len(g.Addons) != 1 || g.Addons[0].Key != "seal" || g.Addons[0].Target != 100002 {
		t.Fatalf("镜天应发 1 条 seal 状态行给己方目标，实得 addons=%+v", g.Addons)
	}
	if g.Addons[0].Bout == nil || *g.Addons[0].Bout != 2 {
		t.Fatalf("镜天 seal 行 bout=%v，want 2", g.Addons[0].Bout)
	}
	// 回血/回蓝 per-level 正确性（2026-12-02 镜天改单 buff：cast 期不再即时回血，
	// 回血回蓝都由 tick 每回合承担——断言登记的 Linger 公式按 per-level 求值：
	// 回血 (982+2182)/2=1582、回蓝 (982+2182)/4=791；2128/1064 = 组级满级污染）。
	var healFormula, mpFormula string
	for _, lt := range ctx.Lingers {
		if lt.Target == 100002 && lt.Key == "镜天" {
			healFormula, mpFormula = lt.Formula, lt.MPFormula
		}
	}
	if healFormula == "" {
		t.Fatal("镜天应登记持续回血 Linger（每回合回血）")
	}
	if v, err := evalSkillExpr(healFormula, map[string]uint64{"iQiangshui": 982}); err != nil || v != 1582 {
		t.Fatalf("镜天回血公式=%q 求值=%d(err=%v)，want 1582（(982+2182)/2 per-level；2128=组级满级污染）",
			healFormula, v, err)
	}
	if mpFormula == "" {
		t.Fatal("镜天应登记持续回蓝公式（MPFormula，每回合法力）")
	}
	if v, err := evalSkillExpr(mpFormula, map[string]uint64{"iQiangshui": 982}); err != nil || v != 791 {
		t.Fatalf("镜天回蓝公式=%q 求值=%d(err=%v)，want 791（(982+2182)/4 per-level；1064=组级满级污染）",
			mpFormula, v, err)
	}
	// 服务端状态表照常登记（跳行≠不生效）
	if !ctx.HasState(100002, "镜天") {
		t.Fatal("镜天状态未登记——跳行不应影响服务端生效")
	}
}

// side2/containsSub 测试助手：读 target.side；子串包含。
func side2(tgt map[string]interface{}) string {
	if tgt == nil {
		return ""
	}
	s, _ := tgt["side"].(string)
	return s
}

func containsSub(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOfSub(s, sub) >= 0)
}

func indexOfSub(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestLingerDedupeResealRefresh 同键重施刷新而非叠加（2026-12-02 录像 18-59-07
// 回合 2 实证回归：900003 被凌梦封 2 回合、当回合又被六棱封 4 回合——旧实现
// AddLinger append 叠加双 linger，旧者到期 RemoveState 把新封印连坐删除（51 提前
// 解封）且 keep-check 把 FlagNoAct 卡死）。修复后：同键原地替换，重施=刷新回合。
func TestLingerDedupeResealRefresh(t *testing.T) {
	ctx := newEffectCtx(311)
	g1 := &ActionGroup{}
	if err := applyEffect(ctx, g1, Effect{Type: "control", Params: map[string]any{
		"state": "封印", "turns": float64(2), "traits": []any{"untargetable"}}},
		"142010", nil, 900001); err != nil {
		t.Fatalf("第一次封印: %v", err)
	}
	g2 := &ActionGroup{}
	if err := applyEffect(ctx, g2, Effect{Type: "control", Params: map[string]any{
		"state": "封印", "turns": float64(4), "traits": []any{"untargetable"}}},
		"142030", nil, 900001); err != nil {
		t.Fatalf("第二次封印: %v", err)
	}
	if len(ctx.Lingers) != 1 {
		t.Fatalf("同键重施应原地替换（1 条 linger），实得 %d", len(ctx.Lingers))
	}
	if ctx.Lingers[0].Rounds != 4 {
		t.Fatalf("重施后 linger rounds=%d，want 4（刷新）", ctx.Lingers[0].Rounds)
	}
	if st := ctx.FindState(900001, "封印"); st == nil || st.Turns != 4 {
		t.Fatalf("重施后 state turns=%v，want 4", st)
	}
	// 封印=无法行动+不会被攻击到（applyControl 恒 cannot_act + 配置 traits）
	if !ctx.HasFlag(900001, FlagNoAct) || !ctx.HasFlag(900001, FlagUntargetable) {
		t.Fatal("封印应同时置 FlagNoAct + FlagUntargetable（desc「无法行动，但是也不会被攻击到」）")
	}
}

// TestBuffExpiryClearsUntargetableFlag 标记泄漏回归（2026-12-02 录像 18-59-07
// 实证：镜天 turns=2 到期后 FlagUntargetable 永不清——heal/buff 类 LingerTick.Flag
// 为空，旧到期路径只按 lt.Flag 清标记 → 玩家永久不可被选中，敌方全员空过）。
// buff（traits untargetable）走两轮 tickLingers 到期后必须清 FlagUntargetable。
func TestBuffExpiryClearsUntargetableFlag(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	g := &ActionGroup{}
	if err := applyEffect(sess.battle.Ctx, g, Effect{Type: "buff", Params: map[string]any{
		"state": "镜天", "turns": float64(2), "traits": []any{"untargetable"}}},
		"142070", nil, uid); err != nil {
		t.Fatalf("镜天登记: %v", err)
	}
	if !sess.battle.Ctx.HasFlag(uid, FlagUntargetable) {
		t.Fatal("镜天施加应置 FlagUntargetable")
	}
	tables := mustFightTables(t)
	// 两轮 settle：施加当回合尾 2→1，下回合尾 1→0 到期
	srv.Fight().tickLingers(sess, tables)
	srv.Fight().tickLingers(sess, tables)
	if sess.battle.Ctx.HasState(uid, "镜天") {
		t.Fatal("镜天 turns=2 两轮结算后应到期移除")
	}
	if sess.battle.Ctx.HasFlag(uid, FlagUntargetable) {
		t.Fatal("镜天到期必须清 FlagUntargetable（标记泄漏→敌方永久空过的根因）")
	}
	drainFrames(ch, 50*time.Millisecond)
}

// TestAllySideIgnoresUntargetable 己方侧目标不过滤 untargetable（2026-12-02
// 录像 18-59-07 回合 4 实证：玩家带镜天封印时给自己施放雪衣被拦成 0 目标——
// 13 施法包正常、扣蓝正常、状态行消失）。己方增益技目标封印单位属合法操作。
func TestAllySideIgnoresUntargetable(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(100001, UnitHero, 1, 8)
	ctx.RegisterAt(100002, UnitHero, 1, 18)
	ctx.SetFlag(100002, FlagUntargetable) // 100002 带封印/隐身
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			100001: {"iQiangshui": 982, "iHpMax": 12800, "iMpMax": 6400},
			100002: {"iHpMax": 12800},
		},
		hps: map[int32][2]int32{100001: {8000, 12800}, 100002: {8000, 12800}},
		mps: map[int32][2]int32{100001: {6000, 6400}},
	})
	spec := &targetSpec{Side: "ally", Selector: "single"}
	got := resolveTargets(ctx, spec, 100001, 1, 18)
	if len(got) != 1 || got[0] != 100002 {
		t.Fatalf("己方侧点选被封印队友应返回 [100002]，实得 %v", got)
	}
	// 敌方侧过滤不放松：被封印敌人不可被攻击选中
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	ctx.SetFlag(900001, FlagUntargetable)
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{100001: {"iAttack": 100}},
		hps:   map[int32][2]int32{900001: {5000, 5000}},
	})
	espec := &targetSpec{Side: "enemy", Selector: "single"}
	eg := resolveTargets(ctx, espec, 100001, 2, 13)
	if len(eg) != 0 {
		t.Fatalf("敌方侧点选被封印单位应被过滤，实得 %v", eg)
	}
}
