package fs2server

// newuid_pet_internal_test.go —— 新建角色的默认等级与灵兽赠送回归守卫。

import (
	"fs2server/internal/config"
	summonpkg "fs2server/internal/summon"
	"testing"
)

func TestNewCharacterDefaultSummons(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()

	uid, err := srv.NewCharacter("petacct", 10001, "宠物测试")
	if err != nil {
		t.Fatalf("建号失败: %v", err)
	}
	st := srv.PlayerOf(uid)
	if st == nil {
		t.Fatalf("建号后找不到 uid=%d", uid)
	}
	if st.Level != 60 {
		t.Fatalf("新角色等级=%d，期望 60", st.Level)
	}
	if len(st.Summons) != 5 {
		t.Fatalf("新角色灵兽数=%d，期望 5", len(st.Summons))
	}

	races := map[string]bool{}
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.Grade != 60 {
			t.Fatalf("灵兽 %d 等级=%d，期望 60", i, s.Grade)
		}
		if s.Pos != int32(i+1) {
			t.Fatalf("灵兽 %d 栏位=%d，期望 %d", i, s.Pos, i+1)
		}
		if len(s.Skills) == 0 || len(s.SkillLib) == 0 {
			t.Fatalf("灵兽 %d(%s) 技能未激活: skills=%v lib=%v", i, s.Name, s.Skills, s.SkillLib)
		}
		races[summonpkg.SummonProp(s.TypeID).Race] = true
	}
	if len(races) != 5 {
		t.Fatalf("灵兽种族=%v，期望 5 种不同种族", races)
	}
	if st.FightSummonID != st.Summons[0].SummonID {
		t.Fatalf("默认出战灵兽=%d，期望首只 %d", st.FightSummonID, st.Summons[0].SummonID)
	}
}
