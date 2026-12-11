package handlers

import (
	"testing"

	"fs2server"
)

// TestOpenShoulongUsesRaceAndQuality 验证兽笼开宠按新规则：
// 魔族兽笼只开魔族灵兽、品质按描述/S 后缀（LS03054S 是 S=稀有）、
// 技能随机激活且不超过 5 个。
func TestOpenShoulongUsesRaceAndQuality(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons = nil
	f.st.FightSummonID = 0
	// LS03054S：grow=3（成长档）· 灵虚 · 魔族 · S 后缀（稀有品质）。
	f.st.Items["LS03054S"] = 1
	if f.st.ItemInst == nil {
		f.st.ItemInst = map[string]uint32{}
	}
	f.st.ItemInst["LS03054S"] = 9001

	openShoulong(f.st, f.actor, summonHandler{Cfg: f.cfg}, 9001)
	if len(f.st.Summons) != 1 {
		t.Fatalf("应开出一只灵兽，实得 %d", len(f.st.Summons))
	}
	s := &f.st.Summons[0]
	prop := fs2server.SummonProp(s.TypeID)
	if prop.Race != "魔" {
		t.Fatalf("魔族兽笼开出了 race=%q 的灵兽（typeid=%d）", prop.Race, s.TypeID)
	}
	if prop.Rarity != 2 {
		t.Fatalf("稀有兽笼开出了 rarity=%d 的灵兽（typeid=%d），期望 2", prop.Rarity, s.TypeID)
	}
	if s.Grow != 3 {
		t.Fatalf("成长档应写入 Grow=3，实得 %d", s.Grow)
	}
	// 等级/境界按灵兽自身图鉴境界（旋照笼也可能开出灵虚物种）。
	wantGrade := fs2server.SummonGradeByJingjie(prop.Jingjie)
	if s.Grade != wantGrade || s.Jingjie != prop.Jingjie {
		t.Fatalf("等级应=图鉴境界起始 %d/%d，实得 grade=%d jingjie=%d",
			wantGrade, prop.Jingjie, s.Grade, s.Jingjie)
	}
	// 点亮 ≠ 装孔：上方点亮列表非空、下方技能孔为空。
	if len(s.SkillLib) == 0 {
		t.Fatal("点亮列表为空，开出的灵兽没有学会任何技能")
	}
	maxJj := uint32(0)
	for _, base := range s.SkillLib {
		if jj, ok := fs2server.SummonSkillJingjie(base); ok && jj > maxJj {
			maxJj = jj
		}
	}
	if maxJj != prop.Jingjie {
		t.Fatalf("点亮技能最高境界=%d，应等于灵兽境界 %d（否则孔位无法解锁）", maxJj, prop.Jingjie)
	}
	if len(s.Skills) != 0 {
		t.Fatalf("技能孔应初始为空（由玩家按境界/品质自行放入），实得 %d 个", len(s.Skills))
	}
}
