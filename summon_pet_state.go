package fs2server

// summon_pet_state.go —— 灵兽列表与天赋草稿状态写入边界。

// RemoveSummonAt 移除指定下标的灵兽实例。
func RemoveSummonAt(st *PlayerState, idx int) {
	if st == nil || idx < 0 || idx >= len(st.Summons) {
		return
	}
	st.Summons = append(st.Summons[:idx], st.Summons[idx+1:]...)
}

// SetSummonTalentDraft 写入灵兽天赋草稿。
func SetSummonTalentDraft(st *PlayerState, draft *SummonTalentDraft) {
	if st == nil {
		return
	}
	st.SummonTalentDraft = draft
}

// ClearFightSummon 若当前出战灵兽为该实例则取消出战。
func ClearFightSummon(st *PlayerState, summonID uint32) {
	if st == nil || st.FightSummonID != summonID {
		return
	}
	st.FightSummonID = 0
}

// AppendSummon 追加一只灵兽实例。
func AppendSummon(st *PlayerState, sum SummonInstance) {
	if st == nil {
		return
	}
	st.Summons = append(st.Summons, sum)
}

// SetFightSummonID 设置当前出战灵兽实例 id（0 表示取消出战）。
func SetFightSummonID(st *PlayerState, id uint32) {
	if st == nil {
		return
	}
	st.FightSummonID = id
}

// SetTrainSummon 设置当前培养中的灵兽与培养类型。
func SetTrainSummon(st *PlayerState, id uint32, trainType uint32) {
	if st == nil {
		return
	}
	st.TrainSummonID = id
	st.TrainType = trainType
}

// SetPetIcon 设置当前展示的灵兽头像下标。
func SetPetIcon(st *PlayerState, icon int32) {
	if st == nil {
		return
	}
	st.PetIcon = icon
}
