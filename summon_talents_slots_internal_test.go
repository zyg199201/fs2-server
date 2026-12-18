package fs2server

// summon_talents_slots_internal_test.go —— 专精栏（TalentSkills / 客户端 tRaceSkillList）
// 「只两项」语义守卫（2026-12-16）。
//
// 玩家反馈：「灵兽的技能奖励怎么会是技能呢？」——面板左列两格是
// uitemplate2/summon/灵兽.lua 的 control62「天生技能」/ control63「技能奖励」，
// 数据源是 net/summon.lua 的 tRaceSkillList = 本字段 TalentSkills。
// 客户端语义（panel2/summon/summon_main_panel.lua:1461-1516、
// change_supper_summon_panel.lua:252-296）只认两项：
//
//	① 出生技（SUMMON_CONST.BIRTH_SKILL 族）           → 「天生技能」
//	② 类型技能（SUMMON_CONST.TYPE_TO_SKILL，攻43/法44/血45/敏46；
//	   神兽 info_supper_summon.type_skill_base_id 910-913）→ 「技能奖励」
//
// ② 在 info_skill_config 里 type 文案就是「技能收集奖励，被动技能」。
// 列表不足两项时客户端自己补一个 locked 的 `achieve_id.."1"`（攻型=431
// 锋芒毕露）当占位，所以「还没到第一档」不发 ② 是对的。
//
// 历史口径把整库（按境界取档的 full id，如花 41 项）都塞进这里，客户端只取
// 前两格 → 第二格变成第一个非出生技（精怪 3143 隐身），于是玩家看到
// 「技能奖励」格子里是一个普通专精主动技能。

import (
	"testing"
)

func talentBases(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, baseOfSkillID(id))
	}
	return out
}

func hasPrefixBase(ids []string, bases ...string) int {
	n := 0
	for _, id := range ids {
		b := baseOfSkillID(id)
		for _, want := range bases {
			if b == want {
				n++
			}
		}
	}
	return n
}

// TestSummonTalentsOnlyBirthPlusCollectReward 正常灵兽：专精栏 = 出生技 + 收集奖励技。
func TestSummonTalentsOnlyBirthPlusCollectReward(t *testing.T) {
	cases := []struct {
		label        string
		typeID       uint32
		jj           uint32
		libCount     int
		birthBase    string // 客户端 BIRTH_SKILL 族
		rewardFamily string // 客户端 TYPE_TO_SKILL 族
	}{
		{"如花(精怪攻)", 21031, 3, 41, "312", "43"},
		{"刺灵(仙灵攻)", 11011, 4, 51, "611", "43"},
		{"小白素贞(精怪神兽)", 22101, 3, 41, "920", "912"},
		{"雷震子(仙灵神兽)", 11101, 3, 41, "950", "911"},
	}
	for _, c := range cases {
		s := &SummonInstance{TypeID: c.typeID, Jingjie: c.jj}
		s.SkillLib = make([]string, c.libCount)
		for i := range s.SkillLib {
			s.SkillLib[i] = "9999" // 只用于凑收集奖励档位，内容不参与语义
		}
		got := summonTalentsForPayload(s)
		if len(got) != 2 {
			t.Fatalf("%s：专精栏应为 2 项（天生技能+技能奖励），实得 %v", c.label, got)
		}
		if n := hasPrefixBase(got[:1], c.birthBase); n != 1 {
			t.Fatalf("%s：第 1 项应为出生技族 %s，实得 %v", c.label, c.birthBase, got)
		}
		if n := hasPrefixBase(got[1:], c.rewardFamily); n != 1 {
			t.Fatalf("%s：第 2 项应为收集奖励族 %s，实得 %v", c.label, c.rewardFamily, got)
		}
	}
}

// TestSummonTalentsIgnoresDirtyLegacyStore 老档（整库塞进 TalentSkills）也必须纠正：
// 下发不信任存档内容，直接按语义重建。
func TestSummonTalentsIgnoresDirtyLegacyStore(t *testing.T) {
	dirty := []string{"3143", "3193", "3303", "3103", "3153", "3363", "3413", "3453",
		"3163", "3173", "3213", "3283", "3433", "3493", "13", "33", "393", "403", "413",
		"423", "73", "113", "133", "153", "173", "193", "253", "333", "373", "53", "93",
		"103", "23", "203", "213", "233", "273", "293", "313", "353", "43", "3121"}
	s := &SummonInstance{TypeID: 21012, Jingjie: 3, TalentSkills: dirty,
		SkillLib: make([]string, 41)}
	got := summonTalentsForPayload(s)
	if len(got) != 2 {
		t.Fatalf("脏存档也要纠正成 2 项，实得 %v", got)
	}
	// 3143 隐身（精怪专精主动）绝不能再出现在专精栏 —— 那是玩家看到的错误来源。
	for _, id := range got {
		if baseOfSkillID(id) == "314" {
			t.Fatalf("专精栏仍含 3143 隐身：%v", got)
		}
	}
	// 实例上的存档切片不得被改写（迁移由 ReissueSummonSkills 负责，这里只发不写）。
	if len(s.TalentSkills) != len(dirty) {
		t.Fatalf("下发不得改写实例 TalentSkills，长度 %d → %d", len(dirty), len(s.TalentSkills))
	}
}

// TestSummonTalentsSkipsRewardBeforeFirstTier 收集数没到第一档：只发出生技，
// 第二格交给客户端的 locked 占位（achieved_id.."1"，攻型=431 锋芒毕露）。
func TestSummonTalentsSkipsRewardBeforeFirstTier(t *testing.T) {
	s := &SummonInstance{TypeID: 21031, Jingjie: 3, SkillLib: []string{"1", "2"}}
	got := summonTalentsForPayload(s)
	if len(got) != 1 {
		t.Fatalf("未到第一档应只发出生技，实得 %v", got)
	}
	if baseOfSkillID(got[0]) != "312" {
		t.Fatalf("应发精怪出生技族 312，实得 %v", got)
	}
}

// TestSummonSkillSetTalentsSameSemantics 新生成（兽笼/蛋/建号）落库的 TalentSkills
// 与下发改写口径一致：出生技 + 收集奖励，不再整库。
func TestSummonSkillSetTalentsSameSemantics(t *testing.T) {
	_, lib, talents := SummonSkillSet(21031, 3)
	if len(talents) != 2 {
		t.Fatalf("SummonSkillSet 专精栏应为 2 项，实得 %v（lib %d 项）", talents, len(lib))
	}
	if baseOfSkillID(talents[0]) != "312" {
		t.Fatalf("第 1 项应为精怪出生技族 312，实得 %v", talents)
	}
	if hasPrefixBase(talents[1:], "43") != 1 {
		t.Fatalf("第 2 项应为收集奖励族 43，实得 %v", talents)
	}
	// 技能册（SkillLib）仍然是完整点亮列表：收口只针对专精栏，别把点亮库削了。
	if len(lib) < 10 {
		t.Fatalf("SkillLib 不应被收口影响（应保留点亮库），实得 %d 项", len(lib))
	}
}
