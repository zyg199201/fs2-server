package fs2server

// longyu_state.go —— 龙玉淬炼状态写入边界。
// handler 只负责投递与回包，进度推进与奖励入账统一收口到这里。

const (
	// LongyuTotalTimeDefault 待真机调：一轮淬炼总时长（秒）。
	LongyuTotalTimeDefault uint32 = 3600
	// LongyuGainStep 待真机调：领取淬炼收益推进的时长（秒 / tick）。
	LongyuGainStep uint32 = 60
	// LongyuQuickenStep 待真机调：加速推进的时长（秒，5 tick）。
	LongyuQuickenStep uint32 = 300
	// LongyuJinghuaItemKey 待真机调：领取收益入账的精华物品 key。
	LongyuJinghuaItemKey = "longyu_jinghua"
	// LongyuJinghuaGain 待真机调：每次领取的精华数量。
	LongyuJinghuaGain uint32 = 10
)

// LongyuEnsureStarted 保证有一轮淬炼在进行中；老档 total_time=0 时补默认值。
func LongyuEnsureStarted(st *PlayerState) {
	if st == nil || st.LongyuTotalTime != 0 {
		return
	}
	st.LongyuTotalTime = LongyuTotalTimeDefault
}

// LongyuAdvance 推进 time_past，封顶在 total_time，避免进度越界回绕。
func LongyuAdvance(st *PlayerState, step uint32) {
	if st == nil || st.LongyuTimePast >= st.LongyuTotalTime {
		return
	}
	next := st.LongyuTimePast + step
	if next < st.LongyuTimePast || next > st.LongyuTotalTime {
		next = st.LongyuTotalTime // 溢出或超界都夹到终点
	}
	st.LongyuTimePast = next
}

// LongyuGrantJinghua 给玩家发放一次淬炼精华收益（待真机调数值）。
func LongyuGrantJinghua(st *PlayerState) {
	if st == nil {
		return
	}
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	st.Items[LongyuJinghuaItemKey] += LongyuJinghuaGain
}
