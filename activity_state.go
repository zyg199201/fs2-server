package fs2server

// activity_state.go —— 活动/赏金状态写入边界。

// AppendLiliangClaimed 记录已领取的赏金档位。
func AppendLiliangClaimed(st *PlayerState, tier int32) {
	if st == nil {
		return
	}
	st.LiliangClaimed = append(st.LiliangClaimed, tier)
}

// DeductLiliangTotal 扣除累计活跃（调用方已校验足够时使用）。
func DeductLiliangTotal(st *PlayerState, cost uint64) bool {
	if st == nil || st.LiliangTotal < cost {
		return false
	}
	st.LiliangTotal -= cost
	return true
}
