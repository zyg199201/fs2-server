package fs2server

// skill_learn_state.go —— 技能学习结果写入边界。

// SetSkills 写入玩家已学技能列表。
func SetSkills(st *PlayerState, skills []uint32) {
	if st == nil {
		return
	}
	st.Skills = skills
}
