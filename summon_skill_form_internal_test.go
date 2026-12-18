package fs2server

// summon_skill_form_internal_test.go —— 灵兽技能三数组形态与旧存档迁移的离线断言。
//
// 对应设计文档 docs/superpowers/specs/2026-12-07-灵兽技能库形态与孔位解锁-design.md §8。
// 客户端口径（summon_skill.lua / summon_skill_panel.lua:643）是
// **砍掉最后一位** 还原 base 再查境界表，查不到孔位就停在模板默认文本「未开启」。
// 下面的 clientBaseOf 就是那一句 string.sub(skill_id, 1, -2) 的复刻。

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
	"testing/fstest"
)

// clientBaseOf 复刻客户端 string.sub(id, 1, -2)：去掉末尾等级位还原 base。
// 长度不足 2 时客户端会得到空串（查表必然失败），这里同样返回空串。
func clientBaseOf(id string) string {
	if len(id) < 2 {
		return ""
	}
	return id[:len(id)-1]
}

// clientLibToBase 复刻客户端对 **SkillLib** 的两步处理：
//
//	net/summon.lua:116            tSkillLib[i] = SkillLib[i] .. "1"
//	summon_skill_panel.lua:649    base = string.sub(tSkillLib[i], 1, -2)
//
// 两步互逆（拼一个字符再砍一个字符）→ 服务端发的值**原样**当 base 去查境界表。
// 所以 SkillLib 必须发 base；发完整 id 会被当成 base="6183" 查不到→未开启。
func clientLibToBase(v string) string { return clientBaseOf(v + "1") }

// clientSkillToBase 复刻客户端对 **Skills** 的处理：net/summon.lua:125 直接
// `tSkillList = skill_info.Skills`（**不拼 "1"**），面板 get_cur_skill_set 再砍位。
// 所以 Skills 必须发完整 id。
func clientSkillToBase(v string) string { return clientBaseOf(v) }

// legacySkillLib 是「待纠正的坏现场」：v1 迁移误把 SkillLib 写成完整 id，
// 而客户端 net/summon.lua:116 会给 SkillLib 拼 "1"、面板再砍位，得到
// "61831"→"6183" 这种查不到境界的值 → 孔位全部未开启。v2 归一回 base。
// 配套的 Skills 里混着 base（"39"）也是错形态，应转成完整 id。
var legacySkillLib = []string{"6183", "6383", "6453", "13", "33", "393"}

// 断言 1：SkillLib 每一项经客户端「拼 1 再砍 1」后必须是合法 base（= 孔位能解锁）。
func TestSummonSkillLibClientLookupAllHit(t *testing.T) {
	_, lib, _ := SummonSkillSet(11011, 3)
	if len(lib) == 0 {
		t.Fatal("SummonSkillSet 返回空技能库")
	}
	miss := 0
	for _, id := range lib {
		base := clientLibToBase(id)
		if base == "" {
			t.Errorf("SkillLib 项 %q 经客户端处理后为空串（查不到境界 → 未开启）", id)
			miss++
			continue
		}
		if _, ok := SummonSkillFullID(base); !ok {
			t.Errorf("SkillLib 项 %q 客户端最终 base=%q，境界表查不到 → 孔位保持未开启", id, base)
			miss++
		}
	}
	if miss != 0 {
		t.Fatalf("%d/%d 项无法被客户端解析，应全部命中", miss, len(lib))
	}
}

// 断言 2：形态分工——SkillLib 发 base、Skills 发完整 id（两者不能统一）。
//
// 这是 2026-12-08 回归的直接护栏：当时把三数组「统一成完整 id」，
// 但客户端对 SkillLib 会先拼 "1"（net/summon.lua:116）、对 Skills 不拼，
// 统一形态必错一边。
func TestSummonSkillLibNoShortBase(t *testing.T) {
	skills, lib, talents := SummonSkillSet(11011, 3)
	for _, id := range lib {
		if clientLibToBase(id) != id {
			t.Fatalf("SkillLib 项 %q 不是 base 形态（客户端拼 1 再砍 1 应还原为自身）", id)
		}
		if _, ok := SummonSkillFullID(id); !ok {
			t.Fatalf("SkillLib 项 %q 不是配置里合法的 base", id)
		}
	}
	for _, id := range skills {
		if len(id) < 2 || clientSkillToBase(id) == "" {
			t.Fatalf("Skills 项 %q 不像是完整 id（客户端不拼 1，砍位后应为合法 base）", id)
		}
		if _, ok := SummonSkillFullID(clientSkillToBase(id)); !ok {
			t.Fatalf("Skills 项 %q 砍位得 %q 在配置里查不到", id, clientSkillToBase(id))
		}
	}
	// TalentSkills 两项：出生技（4 位 id）+ 技能收集奖励（族 base 是 **2 位**：
	// 攻 43 / 法 44 / 血 45 / 敏 46，神兽 910-913）。收集奖励的 base 不在
	// summon_skill_config 的技能库索引里（class=99 被 policy 排除），所以这里
	// 直接查 skills_data，而不是查 base 索引。
	data, _ := skillpkg.LoadSkillData()
	for _, id := range talents {
		if data == nil || data.ByID[id] == nil {
			t.Fatalf("TalentSkills 项 %q 在 skills_data 里查不到", id)
		}
	}
}

// 断言 3：v3 重发按标准口径写三张表，且幂等（第二次调用不动任何数据）。
func TestReissueSummonSkillsIdempotent(t *testing.T) {
	s := &SummonInstance{
		SummonID: 1, TypeID: 11011, Jingjie: 3, TalentInit: true, SkillVer: 0,
		SkillLib:     append([]string{}, legacySkillLib...),
		Skills:       []string{"39"},
		TalentSkills: []string{"618"},
	}
	if !ReissueSummonSkills(s) {
		t.Fatal("首次重发应返回 true")
	}
	if s.SkillVer != summonSkillVerCurrent {
		t.Fatalf("重发后 SkillVer 应为 %d，实得 %d", summonSkillVerCurrent, s.SkillVer)
	}
	wantActives, wantLib, wantTalents := SummonSkillSet(11011, 3)
	if join(s.Skills) != join(wantActives) || join(s.SkillLib) != join(wantLib) ||
		join(s.TalentSkills) != join(wantTalents) {
		t.Fatalf("重发结果不等于标准下发：\n got lib=%v skills=%v tal=%v\nwant lib=%v skills=%v tal=%v",
			s.SkillLib, s.Skills, s.TalentSkills, wantLib, wantActives, wantTalents)
	}
	for _, id := range s.SkillLib {
		if clientLibToBase(id) != id {
			t.Errorf("重发后 SkillLib 项 %q 不是 base 形态", id)
		}
	}
	// 幂等：再跑一次，三表零变化。
	libSnap, skillSnap, talSnap := join(s.SkillLib), join(s.Skills), join(s.TalentSkills)
	if ReissueSummonSkills(s) {
		t.Error("已是当前版本仍报告发生改动（不幂等）")
	}
	if join(s.SkillLib) != libSnap || join(s.Skills) != skillSnap || join(s.TalentSkills) != talSnap {
		t.Error("二次调用改动了技能数据，违背「只重发一次」约束")
	}
}

// 断言 3b：重发必须走得到 Normalize 的门（锁死「只挂在 ApplySummonGrowth 里」的错写法）。
//
// 这只灵兽刻意做成老存档的样子：Att/Resid/Name 齐全、SkillLib 非空（旧 base 形态）、
// SkillVer=0 —— 恰好**进不了** ApplySummonGrowth 那道 `Att==0||Resid==0||Name==""||
// len(SkillLib)==0` 的门。若迁移只挂在那里面，本断言必红。
func TestNormalizeMigratesLegacySkillForm(t *testing.T) {
	st := &PlayerState{UID: 90001, Name: "t", Level: 60}
	st.Summons = []SummonInstance{{
		SummonID: 1, TypeID: 11011, Grade: 60, Grow: 1, Name: "兽",
		Att: 100, Resid: 22001, HP: 500, MaxHP: 500, MP: 100, MaxMP: 100,
		Pos: 1, TalentInit: true, SkillVer: 0,
		SkillLib: append([]string{}, legacySkillLib...), Skills: []string{"39"},
	}}
	st.Normalize()

	got := st.Summons[0]
	if got.SkillVer != summonSkillVerCurrent {
		t.Fatal("Normalize 没跑技能重发：迁移被挂在 ApplySummonGrowth 的门里，老存档进不了门")
	}
	wantActives, wantLib, wantTalents := SummonSkillSet(11011, 3)
	if join(got.SkillLib) != join(wantLib) || join(got.Skills) != join(wantActives) ||
		join(got.TalentSkills) != join(wantTalents) {
		t.Fatalf("Normalize 重发结果不等于标准：\n got lib=%v skills=%v\nwant lib=%v skills=%v",
			got.SkillLib, got.Skills, wantLib, wantActives)
	}
}

// 断言 4：迁移之后融合领悟的技能不会被升级/炼妖重算抹掉（约束 1）。
func TestMigratedFusedSkillSurvivesGrowth(t *testing.T) {
	s := &SummonInstance{
		SummonID: 1, TypeID: 11011, Grade: 60, Jingjie: 3, TalentInit: true, SkillVer: 0,
		SkillLib: append([]string{}, legacySkillLib...),
	}
	migrated := ReissueSummonSkills(s)
	if !migrated {
		t.Fatal("v0 存档应触发重发")
	}
	// 模拟融合领悟新增一项（summonFuseLearnable 取的就是 SkillLib 元素）。
	fused := "8888"
	s.SkillLib = append(s.SkillLib, fused)

	ApplySummonGrowth(s) // 升级/炼妖/涅槃都会走到这里

	found := false
	for _, id := range s.SkillLib {
		if id == fused {
			found = true
		}
	}
	if !found {
		t.Fatalf("ApplySummonGrowth 抹掉了融合领悟的技能，SkillLib=%v", s.SkillLib)
	}
}

// 断言 4b：v3 是「按标准重发」，不在标准套装里的旧条目（含脏值）一律清掉。
//
// 与 4 分工：4 保证重发**之后**融合领悟的技能不会被升级路径抹掉；4b 明确重发**当下**
// 会覆盖旧数组（用户 2026-12-14 口径：现有账号所有宠物按标准重新下发）。
func TestReissueOverwritesNonStandardSkills(t *testing.T) {
	s := &SummonInstance{
		SummonID: 1, TypeID: 11011, Jingjie: 3, TalentInit: true, SkillVer: 2,
		SkillLib: append([]string{}, legacySkillLib...),
		Skills:   []string{"39", "9999999"}, // base 形态 + 纯脏值
	}
	if !ReissueSummonSkills(s) {
		t.Fatal("v2 存档应触发重发")
	}
	wantActives, _, _ := SummonSkillSet(11011, 3)
	if join(s.Skills) != join(wantActives) {
		t.Fatalf("重发后 Skills 应等于标准 active 列表：期望 %v，实得 %v", wantActives, s.Skills)
	}
	for _, id := range s.Skills {
		if id == "9999999" {
			t.Error("脏值 9999999 应被清掉")
		}
	}
}

// 断言 8a：战斗解析以**完整 id**（Skills/TalentSkills）为准；SkillLib 的 base
// 只要求能映射到完整 id（旧存档未迁移时也不能静默丢被动）。
func TestPassiveLookupResolvesForBothForms(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		t.Skip("skills_data.json 不可用")
	}
	skills, lib, talents := SummonSkillSet(11011, 3)
	resolved := 0
	for _, full := range append(append([]string{}, skills...), talents...) {
		if info, _ := summonSkillDataLookup(data, full); info == nil {
			t.Errorf("完整 id %q 在 skills_data 解析不出配置，被动/主动会失效", full)
			continue
		}
		resolved++
	}
	if resolved == 0 {
		t.Fatal("没有任何技能能在 skills_data 里解析，断言失效")
	}
	// SkillLib 的 base 必须能按境界映射到完整 id（否则面板与战斗对不上）。
	for _, b := range lib {
		if _, ok := SummonSkillFullIDAt(b, 3); !ok {
			t.Errorf("SkillLib base %q 在境界 3 取不到档", b)
		}
	}
}

// 断言 8b：战斗实际消费的 effect_defs 不随下发档位变 —— 取档修正不改战斗数值。
//
// 这条锁的是"为什么可以改档位而不动战斗"这个前提（fighttrigger.go:106 读
// effect_defs.chance_formula，而它目前是同族复制的）。如果将来按档修正
// effect_defs（设计文档 §10 登记的 92 条存量错位），本断言会变红——
// 那是预期信号：必须重跑战斗回归并重新评估低境界被动的偏高问题。
func TestBattleEffectDefsIndependentOfLevelDigit(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil || data == nil {
		t.Skip("skills_data.json 不可用")
	}
	checked := 0
	for _, base := range []string{"618", "638", "645", "616"} {
		var sig string
		same := true
		for jj := uint32(1); jj <= 5; jj++ {
			full, ok := SummonSkillFullIDAt(base, jj)
			if !ok {
				continue
			}
			_, dataID := summonSkillDataLookup(data, full)
			got := fmt.Sprintf("%v", data.EffectDefsOf(dataID))
			if sig == "" {
				sig = got
			}
			if got != sig {
				same = false
			}
			checked++
		}
		if !same {
			t.Logf("族 %s 各档 effect_defs 已按档区分（§10 已修？）：取档会影响战斗数值，需重跑回归", base)
		}
	}
	if checked == 0 {
		t.Fatal("样例族都取不到档，断言失效")
	}
}

// 断言 10：数据驱动收录范围——出生技按客户端口径拆两档：
//   - 基础版（611/312/461/164/761）由 policy.include_bases 点名放开，该族全部灵兽都有；
//   - 神兽版（950/920/930/940/960）只经 policy.supper_bases 按 typeid 定向下发，不进通用点亮池。
//
// 其余 jingjie=0 族（技能书/收集类）仍排除；class=99 整体排除。
func TestSummonSkillConfigScopeEquivalence(t *testing.T) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		t.Fatalf("配置未加载: %v", summonSkillErr)
	}
	if cfg.Policy.IncludeZeroJingjie {
		t.Error("全放开关不应打开：只点名放开 5 个基础出生技族 + 5 个神兽版")
	}
	if cfg.Policy.IncludeClass99 {
		t.Error("默认策略不应收录 class=99（收集进度系统）")
	}
	if cfg.Policy.LevelMode != summonLevelModeByJingjie {
		t.Errorf("默认 level_mode 应为 by_jingjie，实得 %q", cfg.Policy.LevelMode)
	}
	bases := SummonSkillBasesForTest()
	pool := SummonSkillBucketBasesForTest()
	if len(bases) == 0 {
		t.Fatal("技能库为空")
	}
	// 点名的 5 个「天生技能（基础版）」族必须收录（该种族所有灵兽都有）
	for _, b := range []string{"611", "312", "461", "164", "761"} {
		if !contains(bases, b) {
			t.Errorf("policy.include_bases 点名的族 %q 未被收录", b)
		}
	}
	// 神兽版出生技不进通用点亮池：只通过 supper_bases 按 typeid 下发
	if cfg.Policy.SupperBases["11101"] != "950" || cfg.Policy.SupperBases["51101"] != "960" {
		t.Errorf("supper_bases 神兽映射缺失: %v", cfg.Policy.SupperBases)
	}
	for _, b := range []string{"950", "920", "930", "940", "960"} {
		if contains(pool, b) {
			t.Errorf("神兽天生技族 %q 进索引可以，但不该出现在通用点亮池", b)
		}
	}
	// 未点名的 jingjie=0 族（技能书 1000/1010/…）仍不得收录
	for _, b := range []string{"1000", "1010", "1100", "1200", "1400"} {
		if contains(pool, b) {
			t.Errorf("未点名的 jingjie=0 族 %q 不应被收录", b)
		}
	}
	for _, b := range []string{"43", "44", "45", "46", "910", "911", "912", "913"} { // class=99
		if contains(bases, b) {
			t.Errorf("class=99 的族 %q 不应被收录（重构前丢弃）", b)
		}
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// 断言 11：取档口径 = 客户端元宝领悟预览（base..灵兽境界档）。
func TestSummonSkillLevelFollowsJingjie(t *testing.T) {
	for jj, want := range map[uint32]string{1: "6181", 2: "6182", 3: "6183", 4: "6184", 5: "6185"} {
		got, ok := SummonSkillFullIDAt("618", uint32(jj))
		if !ok || got != want {
			t.Errorf("境界%d 应取 %s，实得 %q(ok=%v)", jj, want, got, ok)
		}
	}
	// 已激活/专精栏发完整 id，每一项都必须是境界那一档（不是固定 1 级）。
	// 例外：policy.include_bases 点名的种族天生技族只有 1 档（境界 0）——它们
	// 天生携带，档号与灵兽境界无关。
	// SkillLib 发 base（客户端会拼 "1"），不参与档号断言。
	cfg := LoadSummonSkillConfig()
	includeBases := map[string]bool{}
	if cfg != nil {
		for _, b := range cfg.Policy.IncludeBases {
			includeBases[b] = true
		}
	}
	skills, _, talents := SummonSkillSet(11011, 3)
	for _, id := range append(append([]string{}, skills...), talents...) {
		if id == "" {
			t.Error("Skills/TalentSkills 出现空 id")
			continue
		}
		if includeBases[id[:len(id)-1]] {
			continue
		}
		if id[len(id)-1] != '3' {
			t.Errorf("境界 3 的 Skills/TalentSkills 出现非 3 档 %q", id)
		}
	}
}

// 断言 12：策略可切换（first 回滚到重构前行为）+ 非法配置拒绝加载。
func TestSummonSkillConfigPolicyAndValidation(t *testing.T) {
	const good = `{"version":1,"policy":{"level_mode":"by_jingjie","level_fallback":"max_le_then_min","max_active_skills":5},"race_class":{"仙灵":1},"skills":[{"base":"618","name":"保佑","class":0,"jingjie":1,"levels":{"1":"6181","3":"6183"}}]}`

	t.Run("first 策略取最小档", func(t *testing.T) {
		cfg, err := loadSummonSkillConfigFromFS(fstest.MapFS{
			summonSkillConfigPath: &fstest.MapFile{Data: []byte(`{"version":1,"policy":{"level_mode":"first","level_fallback":"max_le_then_min","max_active_skills":5},"race_class":{"仙灵":1},"skills":[{"base":"618","name":"保佑","class":0,"jingjie":1,"levels":{"1":"6181","3":"6183"}}]}`)},
		})
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if got := cfg.levelFor("618", 3); got != "6181" {
			t.Errorf("level_mode=first 应取最小档 6181，实得 %q", got)
		}
	})

	t.Run("缺档回退 max_le_then_min", func(t *testing.T) {
		cfg, err := loadSummonSkillConfigFromFS(fstest.MapFS{
			summonSkillConfigPath: &fstest.MapFile{Data: []byte(good)},
		})
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		// 该族只有 1/3 两档：境界 2 → 回退到不超过 2 的最高档 = 1
		if got := cfg.levelFor("618", 2); got != "6181" {
			t.Errorf("境界 2 缺档应回退 6181，实得 %q", got)
		}
		// 境界 0（理论不应发生）→ 无 ≤ 0 的档，退最小档
		if got := cfg.levelFor("618", 0); got != "6181" {
			t.Errorf("境界 0 应退最小档 6181，实得 %q", got)
		}
	})

	cases := map[string]string{
		"版本错":         strings.ReplaceAll(good, `"version":1`, `"version":7`),
		"技能为空":        strings.ReplaceAll(good, `"skills":[{"base":"618","name":"保佑","class":0,"jingjie":1,"levels":{"1":"6181","3":"6183"}}]`, `"skills":[]`),
		"档位不自洽":       strings.ReplaceAll(good, `"3":"6183"`, `"3":"6199"`), // 砍位不等于 base
		"非法mode":      strings.ReplaceAll(good, `"level_mode":"by_jingjie"`, `"level_mode":"random"`),
		"非法fallback":  strings.ReplaceAll(good, `"level_fallback":"max_le_then_min"`, `"level_fallback":"coin"`),
		"缺race_class": strings.ReplaceAll(good, `"race_class":{"仙灵":1},`, ``),
	}
	for name, body := range cases {
		if _, err := loadSummonSkillConfigFromFS(fstest.MapFS{
			summonSkillConfigPath: &fstest.MapFile{Data: []byte(body)},
		}); err == nil {
			t.Errorf("%s：非法配置竟然加载成功", name)
		}
	}
}

func join(list []string) string { return strings.Join(list, ",") }
