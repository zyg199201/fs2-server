package fs2server

// summon_collect_internal_test.go —— 灵兽「技能收集奖励 / 神兽技能奖励」结算守卫。
//
// 背景（2026-12-15 审查）：这 8 个 class=99 的族原本被 policy.include_class_99=false
// 整族排除，既不在 SkillLib 也不在生效源，收集奖励一点属性都没加；skills_data.json
// 里还缺 43/44/45/46 的 1-5 档、910-913 六档全写成 6 档数值。以下测试同时钉住
// 「门槛按种族」「档位按技能库条目数」「数据 48 条齐全且不带固定门槛」。

import (
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"testing"
)

// collectPet 造一只指定 typeid / 技能库条数 / 境界 / 等级的灵兽。
func collectPet(typeID uint32, libLen int, jingjie, grade uint32) *SummonInstance {
	lib := make([]string, 0, libLen)
	for i := 0; i < libLen; i++ {
		lib = append(lib, "L"+string(rune('A'+i%26))+string(rune('a'+i/26)))
	}
	return &SummonInstance{TypeID: typeID, Jingjie: jingjie, Grade: grade, SkillLib: lib}
}

// TestSummonCollectNeedTable 门槛表必须与客户端 data/summon_skill.lua 的
// max_skill_count 完全一致（逐种族六档）。
func TestSummonCollectNeedTable(t *testing.T) {
	want := map[uint32][6]int{
		1: {10, 25, 41, 51, 61, 82},
		2: {10, 25, 41, 50, 58, 78},
		3: {10, 25, 41, 51, 61, 82},
		4: {10, 25, 42, 52, 61, 82},
		5: {10, 25, 42, 52, 61, 82},
	}
	for cls, arr := range want {
		if got := summonCollectNeedByClass[cls]; got != arr {
			t.Fatalf("class %d 门槛表=%v，期望 %v", cls, got, arr)
		}
	}
}

// TestSummonCollectRewardTier 银月仙子（仙灵/攻）按技能库条目数逐档升级：
// 9 条未到第一档 → 不发；10/41/82 条 → 431/433/436。
func TestSummonCollectRewardTier(t *testing.T) {
	cases := []struct {
		lib  int
		want string
	}{
		{0, ""}, {9, ""}, {10, "431"}, {25, "432"}, {40, "432"},
		{41, "433"}, {51, "434"}, {61, "435"}, {82, "436"}, {200, "436"},
	}
	for _, c := range cases {
		got := SummonCollectRewardSkills(collectPet(11014, c.lib, 3, 60))
		if c.want == "" {
			if len(got) != 0 {
				t.Fatalf("技能库 %d 条不该有收集奖励，实得 %v", c.lib, got)
			}
			continue
		}
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("技能库 %d 条期望 %s，实得 %v", c.lib, c.want, got)
		}
	}
}

// TestSummonCollectRewardRaceNeeds 门槛逐种族不同：魔（class 4）第 3 档要 42 条，
// 41 条时还停在第 2 档。用魔/法系普通灵兽 42051 验证，顺带钉住「不是所有族都 41」。
func TestSummonCollectRewardRaceNeeds(t *testing.T) {
	const typeID = 42051 // 魔 / 法
	if p := summonpkg.SummonProp(typeID); p.Race != "魔" || p.Type != "法" {
		t.Skipf("42051 已不是魔/法系（race=%q type=%q），请换样本", p.Race, p.Type)
	}
	if got := SummonCollectRewardSkills(collectPet(typeID, 41, 3, 60)); len(got) != 1 || got[0] != "442" {
		t.Fatalf("魔 41 条期望 442（第 2 档），实得 %v", got)
	}
	if got := SummonCollectRewardSkills(collectPet(typeID, 42, 3, 60)); len(got) != 1 || got[0] != "443" {
		t.Fatalf("魔 42 条期望 443（第 3 档），实得 %v", got)
	}
	// 精怪（class 2）第 5 档只要 58 条，魔要 61 条：57/58 条时精怪已是第 5 档、魔仍是第 4 档。
	const jgType = 24051 // 精怪 / 敏 → 46 刹那光电
	if got := SummonCollectRewardSkills(collectPet(jgType, 58, 3, 60)); len(got) != 1 || got[0] != "465" {
		t.Fatalf("精怪 58 条期望 465（第 5 档），实得 %v", got)
	}
	if got := SummonCollectRewardSkills(collectPet(typeID, 58, 3, 60)); len(got) != 1 || got[0] != "444" {
		t.Fatalf("魔 58 条期望 444（第 4 档，第 5 档要 61），实得 %v", got)
	}
}

// TestSummonCollectRewardSupper 神兽走 info_supper_summon 的 type_skill_base_id：
// 夔牛（43101 魔/血）→ 910 圣血；小白素贞（22101 精怪/法）→ 912 灵佑。
func TestSummonCollectRewardSupper(t *testing.T) {
	cases := []struct {
		typeID uint32
		lib    int
		want   string
	}{
		{43101, 42, "9103"}, // 魔：10/25/42 → 第 3 档
		{43101, 41, "9102"},
		{22101, 25, "9122"}, // 精怪：10/25 → 第 2 档
		{51101, 82, "9116"}, // 异物：10/25/42/52/61/82 → 第 6 档
	}
	for _, c := range cases {
		got := SummonCollectRewardSkills(collectPet(c.typeID, c.lib, 3, 60))
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("神兽 %d 技能库 %d 条期望 %s，实得 %v", c.typeID, c.lib, c.want, got)
		}
	}
}

// TestSummonCollectFamilyByType 普通灵兽按 info_summon_prop.type 分族。
func TestSummonCollectFamilyByType(t *testing.T) {
	want := map[string]string{"攻": "43", "法": "44", "血": "45", "敏": "46"}
	for typ, fam := range want {
		if got := summonCollectFamilyByType[typ]; got != fam {
			t.Fatalf("type %s 期望族 %s，实得 %s", typ, fam, got)
		}
	}
	// 神兽表必须给到 910-913，而不是普通族的 43-46。
	if got := summonCollectFamilyOf(43101); got != "910" {
		t.Fatalf("夔牛应走神兽族 910，实得 %s", got)
	}
	if got := summonCollectFamilyOf(11101); got != "911" {
		t.Fatalf("雷震子应走神兽族 911，实得 %s", got)
	}
}

// TestSummonEffectiveSkillsIncludesCollectReward 收集奖励必须进生效源（战斗/面板同源），
// 且不与已激活技能/天生技重复。
func TestSummonEffectiveSkillsIncludesCollectReward(t *testing.T) {
	s := collectPet(11014, 41, 3, 60)
	s.Skills = []string{"6383", "6453"}
	got := SummonEffectiveSkills(s)
	has := map[string]bool{}
	for _, id := range got {
		if has[id] {
			t.Fatalf("生效源出现重复 id %s: %v", id, got)
		}
		has[id] = true
	}
	if !has["433"] {
		t.Fatalf("41 条技能库应并入收集奖励 433，实得 %v", got)
	}
	if !has["6383"] || !has["6453"] {
		t.Fatalf("已激活技能被覆盖: %v", got)
	}
}

// TestSummonPanelAttrsAppliesCollectReward 面板属性必须真的加上收集奖励数值
// （431 第 1 档 desc：攻击总共提升 117）。
func TestSummonPanelAttrsAppliesCollectReward(t *testing.T) {
	s := collectPet(11014, 10, 1, 20)
	mods := SummonPanelAttrs(s)
	if mods["iAttack"] != 117 {
		t.Fatalf("431 攻击加成应为 117，实得 %d（mods=%v）", mods["iAttack"], mods)
	}
	// 未达门槛（9 条）时一条都不该加。
	if m := SummonPanelAttrs(collectPet(11014, 9, 1, 20)); m["iAttack"] != 0 {
		t.Fatalf("9 条技能库不该有收集奖励，实得 %v", m)
	}
}

// TestSummonCollectRewardDataComplete 8 族 × 6 档共 48 条技能数据必须齐全，
// 且不能再挂固定 require_skill_lib_min（门槛由发哪一档决定，逐种族不同）。
func TestSummonCollectRewardDataComplete(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	fams := []string{"43", "44", "45", "46", "910", "911", "912", "913"}
	for _, fam := range fams {
		for n := 1; n <= 6; n++ {
			id := fam + string(rune('0'+n))
			info := data.ByID[id]
			if info == nil {
				t.Fatalf("收集奖励技能 %s 缺数据", id)
			}
			if len(info.EffectDefs) == 0 {
				t.Fatalf("%s 没有 effect_defs", id)
			}
			for _, def := range info.EffectDefs {
				if _, ok := def.Params["require_skill_lib_min"]; ok {
					t.Fatalf("%s 仍带固定 require_skill_lib_min（门槛应逐种族按档位算）", id)
				}
			}
		}
	}
	// 逐档数值必须递增（desc 是「总共提升」，同族高一档一定更大）。
	for _, fam := range fams {
		var last int64
		for n := 1; n <= 6; n++ {
			id := fam + string(rune('0'+n))
			var v int64
			for _, def := range data.ByID[id].EffectDefs {
				if f, ok := def.Params["value"].(float64); ok {
					v += int64(f)
				}
			}
			if n > 1 && v <= last {
				t.Fatalf("%s 数值未递增：%d 档 %d ≤ 上一档 %d", fam, n, v, last)
			}
			last = v
		}
	}
}
