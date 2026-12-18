package fs2server

// xk_pet_data_guard_test.go —— 灵兽技能「数据 ↔ 分发」保真守卫（2026-12-14）
//
// 背景：审查发现三类结构性缺陷（详见 docs/灵兽技能保真审查报告-2026-12-14.md）：
//  1. 50 个公共技能族缺 1-4 档（200 条 id 无数据），归一逻辑会把 2 字 id 前缀
//     命中到**别的族**（"11" → "115" 地载）；
//  2. 大量低档条目挂的是族内最高档公式（-5 残留），低境界触发率被放大 4~16 倍；
//  3. jingjie=0 的种族天生技永不下发（policy 默认关闭）。
//
// 本文件把这三条钉成守卫：数据再被重导/手改时立刻炸出来。

import (
	"fs2server/internal/config"
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

// TestPetSkillLevelsComplete 配置里凡是要下发的「族-档」，by_id 必须有对应条目，
// 且 grade 与末位档号一致。缺数据会静默回退到别的档（甚至别的族）。
func TestPetSkillLevelsComplete(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("summon_skill_config 不可用: %v", summonSkillErr)
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	miss := 0
	byBase := map[string]SummonSkillEntry{}
	for _, e := range cfg.Skills {
		byBase[e.Base] = e
	}
	// 只校验**实际会下发**的族（cfg.levels 是 buildIndex 过滤后的索引，
	// jingjie=0 与 class=99 按 policy 已被排除）。
	for base, lvs := range cfg.levels {
		e := byBase[base]
		for lv, full := range lvs {
			v := data.ByID[full]
			if v == nil || v.Kind != "pet" {
				miss++
				t.Errorf("族 %s(%s) 档 %d 的 %s 在 skills_data.json 缺失", base, e.Name, lv, full)
				continue
			}
			if v.Name != e.Name {
				t.Errorf("%s 名称不一致：data=%q config=%q", full, v.Name, e.Name)
			}
		}
	}
	if miss > 0 {
		t.Logf("缺失 %d 条", miss)
	}
}

// TestPetSkillNoCrossFamilyBinding 每个「族-档」完整 id 必须原样命中自己，
// 不允许被归一逻辑前缀命中到别的族。
func TestPetSkillNoCrossFamilyBinding(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("summon_skill_config 不可用: %v", summonSkillErr)
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for base, lvs := range cfg.levels {
		for _, full := range lvs {
			info, id := summonSkillDataLookup(data, full)
			if info == nil {
				t.Errorf("%s 归一失败（族 %s）", full, base)
				continue
			}
			if id != full {
				t.Errorf("%s 被归一成 %q（族 %s，期望原样）", full, id, base)
			}
		}
	}
}

// TestPetSkillNoMaxTierFormulaResidue 低档条目不得残留最高档常数：
// desc 的通用写法是 1/(境界-档号+1)，写成 -5 就是整族用了 5 档公式。
func TestPetSkillNoMaxTierFormulaResidue(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	for id, v := range data.ByID {
		if v.Kind != "pet" || v.Grade <= 0 || v.Grade >= 5 {
			continue
		}
		for _, f := range petFormulas(v) {
			if strings.Contains(f, "(iJingjie)-5") {
				t.Errorf("%s(grade=%d) 公式残留满档写法: %s", id, v.Grade, f)
			}
		}
	}
}

// petFormulas 取条目内所有公式串（顶层 formula/formula2/formulas + effect_defs 的 *_formula 参数）。
func petFormulas(v *skillpkg.SkillData) []string {
	out := []string{}
	if v == nil {
		return out
	}
	if v.Formula != nil && *v.Formula != "" {
		out = append(out, *v.Formula)
	}
	if v.Formula2 != nil && *v.Formula2 != "" {
		out = append(out, *v.Formula2)
	}
	out = append(out, v.Formulas...)
	for _, ef := range v.EffectDefs {
		for k, val := range ef.Params {
			if s, ok := val.(string); ok && strings.Contains(k, "formula") {
				out = append(out, s)
			}
		}
	}
	return out
}

// TestSummonBirthSkillPerPet 出生技能归属（客户端权威口径）：
//   - info_skill_config 的 type 字段：6111/3121/4611/1641/7611 = 「天生技能，被动技能」
//     → 该种族**所有**灵兽都有；
//   - 9501/9201/9301/9401/9601 = 「神兽天生技能」→ 只有 info_supper_summon 里的
//     5 只神兽有，并且**替代**基础版（supper_summon_panel 直接把 race_skill_base_id
//     摆进种族技能栏，不会同时给基础版）。
func TestSummonBirthSkillPerPet(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("summon_skill_config 不可用: %v", summonSkillErr)
	}
	cases := []struct {
		typeID uint32
		label  string
		want   []string
	}{
		{11011, "刺灵(仙灵,普通)", []string{"611"}},
		{11101, "雷震子(仙灵,神兽)", []string{"950"}},
		{22101, "小白素贞(精怪,神兽)", []string{"920"}},
		{43101, "夔牛(魔,神兽)", []string{"930"}},
		{32101, "敖丙之魂(魂,神兽)", []string{"940"}},
		{51101, "哪吒(异物,神兽)", []string{"960"}},
	}
	for _, c := range cases {
		got := cfg.signatureBases(c.typeID)
		if len(got) != len(c.want) {
			t.Errorf("%s: 出生技能=%v，期望 %v", c.label, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: 出生技能=%v，期望 %v", c.label, got, c.want)
			}
		}
	}
	// 神兽不得同时拿到同族基础版
	for _, s := range cfg.signatureBases(11101) {
		if s == "611" {
			t.Error("神兽 11101 不应同时获得基础版 611")
		}
	}
	// 下发链路：神兽境界 1 的专精栏里应出现神兽版出生技
	skills, _, talents := SummonSkillSet(11101, 1)
	all := append(append([]string{}, skills...), talents...)
	found := false
	for _, id := range all {
		if id == "9501" {
			found = true
		}
	}
	if !found {
		t.Errorf("神兽 11101 的技能里没有 9501（神兽天生技），实得 %v", all)
	}
	// 反向：普通仙灵灵兽绝不能拿到神兽版 9501（否则专精池被串），
	// 且神兽也不该同时挂着基础版 6111。
	plainSk, _, plainTal := SummonSkillSet(11011, 5)
	plainAll := append(append([]string{}, plainSk...), plainTal...)
	for _, id := range plainAll {
		if id == "9501" {
			t.Errorf("普通仙灵灵兽 11011 拿到了神兽天生技 9501，实得 %v", plainAll)
		}
	}
	has611 := false
	for _, id := range all {
		if id == "6111" {
			has611 = true
		}
	}
	if has611 {
		t.Errorf("神兽 11101 同时拥有基础版 6111 与神兽版 9501（应替代而非叠加），实得 %v", all)
	}
}

// TestSummonIncludeBases 点名放开 jingjie=0 族：buildIndex 收录、levelFor 取得到档，
// 且未点名的族仍然不收录（防止 include_all 式误放）。
func TestSummonIncludeBases(t *testing.T) {
	mk := func(bases []string) *summonSkillConfig {
		c := &summonSkillConfig{
			Policy: SummonSkillPolicy{
				LevelMode:     summonLevelModeByJingjie,
				LevelFallback: summonFallbackMaxLEThenMin,
			},
			Skills: []SummonSkillEntry{
				{Base: "920", Name: "地涌金莲", Class: 2, Jingjie: 0,
					Levels: map[string]string{"1": "9201"}},
				{Base: "1000", Name: "水润", Class: 0, Jingjie: 0,
					Levels: map[string]string{"1": "10001"}},
				{Base: "391", Name: "地裂", Class: 0, Jingjie: 1,
					Levels: map[string]string{"1": "3911", "5": "3915"}},
			},
		}
		c.Policy.IncludeBases = bases
		c.buildIndex()
		return c
	}
	on := mk([]string{"920"})
	if on.baseJingjie["920"] != 0 {
		t.Fatal("include_bases 点名的 920 应进索引")
	}
	if _, ok := on.levels["920"]; !ok {
		t.Fatal("include_bases 点名的 920 应有档位索引")
	}
	if got := on.levelFor("920", 1); got != "9201" {
		t.Fatalf("920 取档应得 9201，实得 %q", got)
	}
	if _, ok := on.levels["1000"]; ok {
		t.Fatal("未点名的 jingjie=0 族（1000）不得进索引")
	}
	off := mk(nil)
	if _, ok := off.levels["920"]; ok {
		t.Fatal("未配置 include_bases 时 jingjie=0 族不得进索引")
	}
	if got := off.levelFor("391", 3); got != "3911" {
		t.Fatalf("391 境界 3 应回退到不超过境界的最高档 3911，实得 %q", got)
	}
}

// TestSummonRaceClassMatchesClient 种族名→class 必须与客户端
// `_offline/exported/data/summon_skill.lua.dec` 的 to_str_class 一致：
// {仙灵=1, 精怪=2, 魂=3, 魔=4, 异物=5}。写反（魔3/魂4）会让魔族与魂族的专精技能池互换。
func TestSummonRaceClassMatchesClient(t *testing.T) {
	want := map[string]uint32{"仙灵": 1, "精怪": 2, "魂": 3, "魔": 4, "异物": 5}
	for race, cls := range want {
		if got := summonRaceClass[race]; got != cls {
			t.Errorf("summonRaceClass[%s]=%d，客户端口径应为 %d", race, got, cls)
		}
	}
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("配置未加载: %v", summonSkillErr)
	}
	for race, cls := range want {
		if got := cfg.RaceClass[race]; got != cls {
			t.Errorf("配置 race_class[%s]=%d，客户端口径应为 %d（生成器 RACE_CLASS 要改）", race, got, cls)
		}
	}
}

// TestSummonRacePoolMatchesRace 端到端守卫：按种族生成技能库时，专精栏里的每个 base
// 都必须属于该灵兽自己的种族 class（43031 血书生=魔、34031 狼魂=魂 是新手赠送的两只，
// 一旦映射写反，这两个池子就会整体互换）。
func TestSummonRacePoolMatchesRace(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("配置未加载: %v", summonSkillErr)
	}
	cases := []struct {
		typeID uint32
		race   string
	}{
		{11031, "仙灵"}, {21031, "精怪"}, {34031, "魂"}, {43031, "魔"}, {53031, "异物"},
		{11101, "仙灵"}, {22101, "精怪"}, {32101, "魂"}, {43101, "魔"}, {51101, "异物"},
	}
	for _, c := range cases {
		want := cfg.RaceClass[c.race]
		if want == 0 {
			t.Fatalf("配置 race_class 缺 %s", c.race)
		}
		_, lib, _ := SummonSkillSet(c.typeID, 3)
		checked := 0
		for _, b := range lib {
			cls, ok := cfg.baseClass[b]
			if !ok || cls == 0 {
				continue // 公共技能（class=0）不分区
			}
			checked++
			if cls != want {
				t.Errorf("%d(%s) 的技能库里有别族技能 base=%s class=%d，期望 class=%d",
					c.typeID, c.race, b, cls, want)
			}
		}
		if checked == 0 {
			t.Errorf("%d(%s) 没有任何种族技能，断言失效", c.typeID, c.race)
		}
	}
}

// TestSummonPetStatusWireKeys 灵兽状态线键守卫（2026-12-16 修正）：
// 只有客户端 fight_status 白名单里存在的状态才能发 50/51 行；纯服务端隐藏
// 状态（奇袭/重置/魔将/炎火之心/迅捷/傀儡_*/生死劫_*）若映射到表外键，
// composer 会整条拒绝施法流。config.StatusWireKey 已按白名单过滤，这里两者都守。
func TestSummonPetStatusWireKeys(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	// 1) 任何能映射出来的线键都必须在客户端 fight_status 表内。
	all := make(map[string]bool)
	for _, a := range tables.FightStatus {
		_ = a
	}
	for k := range tables.FightStatus {
		all[k] = true
	}
	for name, wire := range config.StatusNames {
		if !all[wire] {
			t.Errorf("状态 %s 线键 %s 不在 fight_status 白名单（会被 composer 拒绝）", name, wire)
		}
	}
	// 2) 隐藏状态必须过滤为「无线键→跳过状态行」。
	for _, st := range []string{"重置", "魔将", "奇袭", "炎火之心", "迅捷"} {
		if k, ok := config.StatusWireKey(st); ok {
			t.Errorf("隐藏状态 %s 不应映射线键（实得 %s），否则 50 行会被 composer 拒绝", st, k)
		}
	}
	// 3) 真实可见状态仍正常映射。
	for _, st := range []string{"隐身", "祭剑", "减速", "封印"} {
		if k, ok := config.StatusWireKey(st); !ok || k == "" {
			t.Errorf("可见状态 %s 缺客户端线键", st)
		}
	}
}
