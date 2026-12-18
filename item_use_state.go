package fs2server

// item_use_state.go —— 物品使用结果（宠物蛋等）状态写入边界。

// EnsureEggPets 惰性初始化宠物蛋孵化结果表。
func EnsureEggPets(st *PlayerState) {
	if st == nil || st.EggPets != nil {
		return
	}
	st.EggPets = map[uint32][]ShoulongRoll{}
}
