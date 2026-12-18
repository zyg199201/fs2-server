package fs2server

// economy_state.go —— 货币字段写入边界。
// 所有扣费/入账先做余额校验，handler 不再直接改 Cash/Yuanbao。

// DeductCash 扣除金币；余额不足或状态为空返回 false 且不改状态。
func DeductCash(st *PlayerState, amount uint64) bool {
	if st == nil || st.Cash < amount {
		return false
	}
	st.Cash -= amount
	return true
}

// AddCash 增加金币（退款/奖励入账）。
func AddCash(st *PlayerState, amount uint64) {
	if st == nil {
		return
	}
	st.Cash += amount
}

// DeductYuanbao 扣除元宝；余额不足或状态为空返回 false 且不改状态。
func DeductYuanbao(st *PlayerState, amount uint64) bool {
	if st == nil || st.Yuanbao < amount {
		return false
	}
	st.Yuanbao -= amount
	return true
}

// AddYuanbao 增加元宝（退款/奖励入账）。
func AddYuanbao(st *PlayerState, amount uint64) {
	if st == nil {
		return
	}
	st.Yuanbao += amount
}
