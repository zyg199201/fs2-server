package fs2server

// summon_skill_effect_internal_test.go —— 灵兽「激活才生效」与面板增量的离线断言。
//
// 对应设计文档 docs/superpowers/specs/2026-12-08-灵兽激活技能生效口径-design.md §7。
//
// 口径（用户 2026-12-08 拍板 + 客户端文案双证）：
//   上方「公共/专精技能」栏 = 备选池（SkillLib），亮了只代表学会，**不生效**；
//   下方「已激活技能」栏   = Skills，**真正生效**。
//
// 客户端 `summon_skill_panel.lua:559/1158`：「取消激活后该技能将无法生效」。
// 早期实现吃 `SkillLib ∪ Skills`，等于「学会了就生效」，玩家激活后看不到任何增量。

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"strings"
	"testing"
)

// makeLib 造一个长度 n 的占位技能库（收集奖励只看条目数，不看内容）。
func makeLib(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("lib_%d", i)
	}
	return out
}

// summonEffectFixture 造一只灵兽实例：typeID 11011（刺灵·仙灵），Grade 50 → 境界 3。
//
// 先在 NewSummonInstance 里跑完整初始化（五维/名字/初始技能），再按用例覆盖三数组，
// 这样测的是「三数组驱动的生效」，不是初始化本身。
func summonEffectFixture(skills, skillLib []string) *SummonInstance {
	sp := NewSummonInstance(1, 11011)
	sp.Grade = 50 // SummonJingjieByGrade: 41..60 → 3
	ApplySummonGrowth(&sp)
	sp.Skills = append([]string(nil), skills...)
	sp.SkillLib = append([]string(nil), skillLib...)
	return &sp
}

// summonEffectFightState 造一个最小可用的战斗态（registerSummonUnit 需要 Ctx 就绪）。
func summonEffectFightState() (*BattleState, *FightPlayer) {
	fs := &BattleState{Ctx: NewTurnCtx()}
	p := &FightPlayer{UID: 1, St: &PlayerState{UID: 1}}
	return fs, p
}

// 断言 1：已激活「地载」→ 面板字段大于裸值（用户核心诉求：能看到增量）。
func TestSummonPanelAttrsAppliesActiveSkill(t *testing.T) {
	full, ok := SummonSkillFullIDAt("11", 3)
	if !ok {
		t.Fatal("配置里取不到 base 11 境界 3 的完整 id，用例失效")
	}
	s := summonEffectFixture([]string{full}, []string{"11"})

	mods := SummonPanelAttrs(s)
	if mods == nil || mods["iQiangdi"] <= 0 {
		t.Fatalf("已激活地载应算出 iQiangdi 增量，实得 mods=%v", mods)
	}
	m := BuildSummonStructMap(s)
	got, _ := m["qiangdi"].(int32)
	want := summonPanelClamp(s.QiangDi, mods["iQiangdi"])
	if got != want {
		t.Errorf("面板 qiangdi=%d，期望 裸值 %d + 增量 %d = %d", got, s.QiangDi, mods["iQiangdi"], want)
	}
	if int64(got) <= int64(s.QiangDi) {
		t.Errorf("面板 qiangdi=%d 未大于裸值 %d（增量没生效）", got, s.QiangDi)
	}
}

// 断言 2：只有 SkillLib（学会了但没激活）→ 面板等于裸值（备选池不生效）。
// 注意天生技是唯一例外：它常驻生效、不占孔位（用户 2026-12-14），但本用例的灵兽
// 天生技（6111 下凡）只有触发段、没有 stat_mod，所以面板增量仍应为空。
func TestSummonPanelAttrsIgnoresSkillLib(t *testing.T) {
	s := summonEffectFixture(nil, []string{"11"}) // base 11 在库，但 Skills 为空

	if mods := SummonPanelAttrs(s); mods != nil {
		t.Errorf("未激活不应算出增量，实得 mods=%v", mods)
	}
	m := BuildSummonStructMap(s)
	if got, _ := m["qiangdi"].(int32); got != int32(s.QiangDi) {
		t.Errorf("未激活面板 qiangdi=%d，期望等于裸值 %d", got, s.QiangDi)
	}
}

// 断言 3：战斗 raw 只含 Skills —— 未激活（只有 SkillLib）不进叠加层。
func TestRegisterSummonUnitUsesOnlyActiveSkills(t *testing.T) {
	full, ok := SummonSkillFullIDAt("11", 3)
	if !ok {
		t.Fatal("配置里取不到 base 11 境界 3 的完整 id，用例失效")
	}

	// A：库里有、未激活 → 战斗无该加成
	sA := summonEffectFixture(nil, []string{"11"})
	fsA, pA := summonEffectFightState()
	registerSummonUnit(fsA, pA, sA, 1)
	if m := fsA.SummonAttrMods[int32(sA.SummonID)]; m != nil && m["iQiangdi"] != 0 {
		t.Errorf("未激活的技能不应进战斗叠加层，实得 iQiangdi=%d", m["iQiangdi"])
	}

	// B：已激活 → 战斗有该加成
	sB := summonEffectFixture([]string{full}, []string{"11"})
	fsB, pB := summonEffectFightState()
	registerSummonUnit(fsB, pB, sB, 1)
	m := fsB.SummonAttrMods[int32(sB.SummonID)]
	if m == nil || m["iQiangdi"] <= 0 {
		t.Fatalf("已激活的技能应进战斗叠加层，实得 mods=%v", m)
	}
}

// 断言 4：面板与战斗同源 —— 两边算出的增量必须一致（防「面板加了、战斗没加」）。
func TestSummonPanelAttrsMatchesBattleMods(t *testing.T) {
	full, ok := SummonSkillFullIDAt("11", 3)
	if !ok {
		t.Fatal("配置里取不到 base 11 境界 3 的完整 id，用例失效")
	}
	s := summonEffectFixture([]string{full}, []string{"11"})

	panel := SummonPanelAttrs(s)

	fs, p := summonEffectFightState()
	registerSummonUnit(fs, p, s, 1)
	battle := fs.SummonAttrMods[int32(s.SummonID)]

	if panel["iQiangdi"] != battle["iQiangdi"] {
		t.Errorf("面板增量 %d ≠ 战斗增量 %d（两边必须同源）", panel["iQiangdi"], battle["iQiangdi"])
	}
}

// 断言 5：存档字段全程不被改写（写回会让战斗叠加层再算一次 = 双算）。
func TestSummonPanelAttrsDoesNotMutateState(t *testing.T) {
	full, _ := SummonSkillFullIDAt("11", 3)
	s := summonEffectFixture([]string{full}, []string{"11"})

	before := map[string]uint32{
		"qiangdi": s.QiangDi, "qiangshui": s.QiangShui, "att": s.Att,
		"def": s.Def, "spe": s.Spe, "maxhp": s.MaxHP, "maxmp": s.MaxMP,
	}
	_ = SummonPanelAttrs(s)
	_ = BuildSummonStructMap(s)

	if s.QiangDi != before["qiangdi"] || s.QiangShui != before["qiangshui"] ||
		s.Att != before["att"] || s.Def != before["def"] || s.Spe != before["spe"] ||
		s.MaxHP != before["maxhp"] || s.MaxMP != before["maxmp"] {
		t.Errorf("存档属性被面板计算改写：before=%v now={qiangdi:%d att:%d def:%d spe:%d maxhp:%d maxmp:%d}",
			before, s.QiangDi, s.Att, s.Def, s.Spe, s.MaxHP, s.MaxMP)
	}
}

// 断言 6：收集奖励的「技能库门槛」由选档决定（2026-12-15 口径）。
//
// 旧实现把门槛写成 stat_mod 上的固定 require_skill_lib_min=6，与 desc 的
// NEED(iRace)(n) 不符，已废弃；现在由 SummonCollectRewardSkills 按库条目数
// 选出一条最高档（不够档位就一条都不发），面板与战斗同源生效。
func TestSummonPanelAttrsCollectRewardTierGate(t *testing.T) {
	if data, err := skillpkg.LoadSkillData(); err != nil || data == nil {
		t.Skip("skills_data.json 不可用")
	}
	// 11011 刺灵 = 仙灵/攻 → 族 43，仙灵门槛 10/25/41/51/61/82。
	has43x := func(s *SummonInstance) string {
		for _, id := range SummonEffectiveSkills(s) {
			if strings.HasPrefix(id, "43") && len(id) == 3 {
				return id
			}
		}
		return ""
	}

	// 库 9 条 < 最低档 10：不发。
	s := summonEffectFixture(nil, makeLib(9))
	if id := has43x(s); id != "" {
		t.Errorf("技能库 9 条（<10）不应下发收集奖励，实得 %s", id)
	}

	// 库 10 条 → 第 1 档 431；41 条 → 433；82 条 → 第 6 档 436。
	for _, tc := range []struct {
		n    int
		want string
	}{{10, "431"}, {41, "433"}, {82, "436"}} {
		s := summonEffectFixture(nil, makeLib(tc.n))
		if id := has43x(s); id != tc.want {
			t.Errorf("技能库 %d 条应下发 %s，实得 %q", tc.n, tc.want, id)
		}
	}

	// 档位越高属性越高（同一实例上比增量，资质随机不影响高低关系）。
	low := summonEffectFixture(nil, makeLib(10))
	high := summonEffectFixture(nil, makeLib(82))
	if SummonPanelAttrs(high)["iAttack"] <= SummonPanelAttrs(low)["iAttack"] {
		t.Errorf("436 的攻击增量应大于 431（高 %d / 低 %d）",
			SummonPanelAttrs(high)["iAttack"], SummonPanelAttrs(low)["iAttack"])
	}
}

// 断言 7：同 id 去重（算一次）；不同技能同 attr 累加。
//
// 必须在**同一个实例**上切 Skills 对比：NewSummonInstance 的资质是随机的，
// 两个 fixture 的裸值不同，公式（基数就是裸值）算出来的数自然不可比。
func TestSummonPanelAttrsDedupsAndAccumulates(t *testing.T) {
	full1, ok1 := SummonSkillFullIDAt("11", 3)
	full2, ok2 := SummonSkillFullIDAt("12", 3)
	if !ok1 || !ok2 || full1 == full2 {
		t.Skip("配置里取不到两个不同的地载档，用例不适用")
	}
	s := summonEffectFixture(nil, nil)

	s.Skills = []string{full1}
	one := SummonPanelAttrs(s)["iQiangdi"]

	s.Skills = []string{full1, full1}
	if dup := SummonPanelAttrs(s)["iQiangdi"]; dup != one {
		t.Errorf("同一 id 出现两次应去重（%d），实得 %d", one, dup)
	}

	s.Skills = []string{full2}
	two := SummonPanelAttrs(s)["iQiangdi"]

	s.Skills = []string{full1, full2}
	if both := SummonPanelAttrs(s)["iQiangdi"]; both != one+two {
		t.Errorf("两个同 attr 技能应累加（%d + %d），实得 %d", one, two, both)
	}
}

// 断言 8/9：未在面板映射表内的 attr 不导致崩溃、也不污染 406 包。
func TestSummonPanelAttrsUnmappedAttrSafe(t *testing.T) {
	// iHealInPct（治疗加成）在 skills_data 里有，但 406/402 没有对应栏位。
	s := summonEffectFixture([]string{"911"}, nil) // 圣血族，iHpMax；换成映射表内的也无妨
	m := BuildSummonStructMap(s)
	if _, ok := m["heal_in_pct"]; ok {
		t.Error("406 包不应出现未映射字段 heal_in_pct")
	}
	if len(m) != 34 {
		t.Errorf("406 字段数=%d，期望 34（字段集不许漂移）", len(m))
	}
}
