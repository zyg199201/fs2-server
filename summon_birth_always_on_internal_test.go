package fs2server

import (
	"testing"
)

// 天生技「常驻生效、不占技能孔位」口径（用户 2026-12-14）的三条守卫：
//  1. 出生技不进 Skills（5 个已激活孔位留给普通技能），但必须在 TalentSkills 里
//     （客户端种族技能栏 tRaceSkillList 用它渲染）；
//  2. 战斗/面板的生效源 = SummonEffectiveSkills（Skills + 天生技），且去重；
//  3. 实际打得出来：被动版（1641 血魔之躯 防御 +50%）开战即生效；
//     主动版（9501 天神下凡）不在孔位也能通过 325 施法校验（SkillList 含它）。

// birthBattleFixture 造一只只带天生技（Skills 为空）的灵兽上场。
func birthBattleFixture(t *testing.T, typeID uint32, jj uint32) (*BattleState, *SummonInstance) {
	t.Helper()
	st := &PlayerState{
		UID: 1,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID: 7101, TypeID: typeID, Grade: 60, Jingjie: jj,
			Att: 1000, Def: 400, Spe: 50, MaxHP: 1000, MaxMP: 500, HP: 1000, MP: 500,
			Name: "天生技灵兽", TalentInit: true,
		}}},
	}
	fs := &BattleState{Ctx: NewTurnCtx()}
	p := &FightPlayer{UID: 1, St: st}
	fs.addPlayer(p)
	registerSummonUnit(fs, p, &st.Summons[0], 1)
	return fs, &st.Summons[0]
}

// TestSummonBirthSkillOccupiesNoSlot 天生技不得出现在 Skills（孔位），但要在专精栏。
func TestSummonBirthSkillOccupiesNoSlot(t *testing.T) {
	cases := []struct {
		label  string
		typeID uint32
		want   string
	}{
		{"11011 刺灵(仙灵普通)", 11011, "6111"},
		{"11101 雷震子(仙灵神兽)", 11101, "9501"},
		{"22101 小白素贞(精怪神兽)", 22101, "9201"},
		{"32101 敖丙之魂(魂神兽)", 32101, "9401"},
		{"43101 夔牛(魔神兽)", 43101, "9301"},
		{"51101 哪吒(异物神兽)", 51101, "9601"},
		{"43034 灭鼎(魔普通)", 43034, "1641"},
		{"51023 画意(异物普通)", 51023, "7611"},
	}
	for _, c := range cases {
		for _, jj := range []uint32{1, 3, 4} {
			skills, _, talents := SummonSkillSet(c.typeID, jj)
			inst := &SummonInstance{TypeID: c.typeID, Jingjie: jj}
			birth := SummonBirthSkills(inst)
			if len(birth) != 1 || birth[0] != c.want {
				t.Fatalf("%s 境界 %d：SummonBirthSkills=%v，期望 [%s]", c.label, jj, birth, c.want)
			}
			wantBase := baseOfSkillID(c.want)
			for _, id := range skills {
				if baseOfSkillID(id) == wantBase {
					t.Errorf("%s 境界 %d：天生技 %s 占用了技能孔位，skills=%v", c.label, jj, id, skills)
				}
			}
			hasTalent := false
			for _, id := range talents {
				if id == c.want {
					hasTalent = true
				}
			}
			if !hasTalent {
				t.Errorf("%s 境界 %d：专精栏缺天生技 %s，talents=%v", c.label, jj, c.want, talents)
			}
			if len(skills) > summonMaxActiveSkillsForTest() {
				t.Errorf("%s 境界 %d：孔位超发 %d > %d", c.label, jj, len(skills), summonMaxActiveSkillsForTest())
			}
		}
	}
}

// TestSummonEffectiveSkillsMergesBirth 生效源必须并入天生技，且同 id 去重。
func TestSummonEffectiveSkillsMergesBirth(t *testing.T) {
	s := &SummonInstance{TypeID: 11011, Jingjie: 4}
	eff := SummonEffectiveSkills(s)
	if len(eff) != 1 || eff[0] != "6111" {
		t.Fatalf("空孔位时应只有天生技 6111，实得 %v", eff)
	}
	// 神兽出生技若残留在 Skills（v3 老档），合并后只能出现一次，否则被动加两遍。
	dup := &SummonInstance{TypeID: 11101, Jingjie: 4, Skills: []string{"9501", "391"}}
	eff = SummonEffectiveSkills(dup)
	n := 0
	for _, id := range eff {
		if id == "9501" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("9501 在生效源里出现 %d 次（应去重为 1），eff=%v", n, eff)
	}
}

// TestBirthSkillPassiveAppliesInBattle 被动天生技开战即生效（1641 血魔之躯：防御 +50%）。
func TestBirthSkillPassiveAppliesInBattle(t *testing.T) {
	fs, s := birthBattleFixture(t, 43034, 4)
	fid := int32(s.SummonID)
	base := summonAttrs(s)["iDefence"]
	attrs, ok := fs.Attrs(fid)
	if !ok {
		t.Fatal("灵兽未登记进战斗属性表")
	}
	want := base + base*50/100
	if attrs["iDefence"] != want {
		t.Fatalf("iDefence=%d，期望 %d（基础 %d + 天生技 50%%）", attrs["iDefence"], want, base)
	}
	// 被动组也要登记，否则触发型天生技（下凡/梦魇/傀儡）不会响应。
	found := false
	for _, g := range fs.Ctx.PassivesOf(fid) {
		if g == "1641" {
			found = true
		}
	}
	if !found {
		t.Fatalf("天生技 1641 未进被动组，passives=%v", fs.Ctx.PassivesOf(fid))
	}
	// 面板同源：否则又会出现「面板加了、战斗没加」。
	mods := SummonPanelAttrs(s)
	if mods["iDefence"] != int64(base*50/100) {
		t.Fatalf("面板 iDefence 增量=%d，期望 %d", mods["iDefence"], base*50/100)
	}
}

// TestBirthSkillActiveCastableNoSlot 神兽主动天生技不进孔位，但要能施放（325 校验看 SkillList）。
func TestBirthSkillActiveCastableNoSlot(t *testing.T) {
	fs, s := birthBattleFixture(t, 11101, 4)
	fid := int32(s.SummonID)
	list, ok := fs.SkillList(fid)
	if !ok {
		t.Fatal("灵兽没有技能表")
	}
	has := false
	for _, id := range list {
		if id == 9501 {
			has = true
		}
	}
	if !has {
		t.Fatalf("SkillList 缺神兽天生技 9501（施法校验会拒），list=%v", list)
	}
	// 被动版不能混进施法表（普通灵兽的 6111）。
	fs2, s2 := birthBattleFixture(t, 11011, 4)
	for _, id := range mustSkillList(t, fs2, int32(s2.SummonID)) {
		if id == 6111 {
			t.Fatalf("被动天生技 6111 混进了施法表：%v", mustSkillList(t, fs2, int32(s2.SummonID)))
		}
	}
}

func mustSkillList(t *testing.T, fs *BattleState, fid int32) []uint32 {
	t.Helper()
	list, ok := fs.SkillList(fid)
	if !ok {
		t.Fatal("灵兽没有技能表")
	}
	return list
}

// summonMaxActiveSkillsForTest 读配置里的孔位数（防手写 5 与配置漂移）。
func summonMaxActiveSkillsForTest() int {
	if cfg := LoadSummonSkillConfig(); cfg != nil && cfg.Policy.MaxActiveSkills > 0 {
		return cfg.Policy.MaxActiveSkills
	}
	return 5
}
