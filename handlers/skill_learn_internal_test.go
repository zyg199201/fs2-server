package handlers

import (
	"testing"

	"fs2server"
)

// TestLearnSkillAddsAndReplaces 验证 645：学习新等级会替换同 base 旧等级，且回包。
func TestLearnSkillAddsAndReplaces(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:    100009,
		Level:  10,
		Skills: []uint32{6451}, // 秘法1级
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	SkillLearn{Cfg: cfg}.Handle(a, []interface{}{"6452", int32(0)})

	if len(st.Skills) != 1 || st.Skills[0] != 6452 {
		t.Fatalf("学习后技能应为 [6452]，实得 %v", st.Skills)
	}
	// Out 里应至少有一帧（493 删旧 / 490 加新 / 497 列表）。
	if len(a.Out) == 0 {
		t.Fatal("学习后没有任何回包帧")
	}
}
