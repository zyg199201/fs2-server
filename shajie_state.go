package fs2server

// shajie_state.go —— 杀劫（暗界）副本局内状态写入边界。
// handler 层只读字段做判定，所有字段变更统一经由本文件的语义化 API 完成。

// EnsureShajieAchieveMaps 惰性初始化成就统计表与已完成表。
func EnsureShajieAchieveMaps(st *PlayerState) {
	if st == nil {
		return
	}
	if st.AchieveStats == nil {
		st.AchieveStats = map[int32]int32{}
	}
	if st.AchieveDone == nil {
		st.AchieveDone = map[int32]int64{}
	}
}

// SetShajieCopy 写入当前杀劫副本上下文（空副本名表示不在副本中）。
func SetShajieCopy(st *PlayerState, name string, step int32, diff string) {
	if st == nil {
		return
	}
	st.ShajieCopyName = name
	st.ShajieStep = step
	st.ShajieDifficulty = diff
}

// ResetShajieRun 重置一局杀劫的局内累计与按人玩法状态。
// startUnix 为计时起点；resetDisguise 为 true 时同时清除乔装外形。
func ResetShajieRun(st *PlayerState, startUnix int64, resetDisguise bool) {
	if st == nil {
		return
	}
	st.ShajieEnergyUsed = 0
	st.ShajieExpGranted = 0
	st.ShajieStartUnix = startUnix
	if resetDisguise {
		st.ShajieDisguise = 0
	}
	st.ShajieDogSpotted = false
	st.ShajieCraftKills = 0
	st.ShajieDriveTimes = nil
	st.ShajieItemDone = nil
	st.ShajieItemCount = 0
	st.ShajieItemBig = false
	st.ShajieItemQuest = ""
	st.ShajieUnderground = false
	st.ShajieBudCut = 0
	st.ShajieBudRepaired = false
	st.ShajieHiddenCount = 0
	st.ShajiePearlCount = 0
	st.ShajiePearlStartUnix = 0
	st.ShajiePearlFast = false
	st.ShajieIceCrystal = 0
	st.ShajieCountdownStart = 0
	st.ShajieCountdownFired = false
	st.ShajieRepairUnix = 0
	st.ShajieRepairKilled = nil
	st.ShajieHazardHit = false
	st.ShajieRewardQuest = ""
}

// AddShajieExpGranted 累加本局已发经验。
func AddShajieExpGranted(st *PlayerState, exp int32) {
	if st == nil {
		return
	}
	st.ShajieExpGranted += exp
}

// SetShajieExpGranted 设置本局已发经验。
func SetShajieExpGranted(st *PlayerState, exp int32) {
	if st == nil {
		return
	}
	st.ShajieExpGranted = exp
}

// AddShajieEnergyUsed 累加本局已扣精力。
func AddShajieEnergyUsed(st *PlayerState, energy int32) {
	if st == nil {
		return
	}
	st.ShajieEnergyUsed += energy
}

// SetShajieDisguise 设置当前乔装外形（0 表示取消乔装）。
func SetShajieDisguise(st *PlayerState, icon int32) {
	if st == nil {
		return
	}
	st.ShajieDisguise = icon
}

// SetShajieDogSpotted 设置本局是否被刍狗撞见。
func SetShajieDogSpotted(st *PlayerState, spotted bool) {
	if st == nil {
		return
	}
	st.ShajieDogSpotted = spotted
}

// IncShajieCraftKills 累加本局秒杀的修狗工匠数。
func IncShajieCraftKills(st *PlayerState) {
	if st == nil {
		return
	}
	st.ShajieCraftKills++
}

// AppendShajieDriveTime 追加一名官兵被赶走的时间戳。
func AppendShajieDriveTime(st *PlayerState, now int64) {
	if st == nil {
		return
	}
	st.ShajieDriveTimes = append(st.ShajieDriveTimes, now)
}

// AddShajieCounter 累加本局可选实体玩法计数，自动初始化计数表。
func AddShajieCounter(st *PlayerState, key string, delta int32) {
	if st == nil {
		return
	}
	if st.ShajieCounters == nil {
		st.ShajieCounters = map[string]int32{}
	}
	st.ShajieCounters[key] += delta
}

// ResetShajieItemNode 重置当前 item_use 节点的按人进度并清掉上一节点上下文。
func ResetShajieItemNode(st *PlayerState) {
	if st == nil {
		return
	}
	st.ShajieItemDone = nil
	st.ShajieItemCount = 0
	st.ShajieCountdownStart = 0
	st.ShajieCountdownFired = false
	st.ShajieRepairUnix = 0
	st.ShajieRewardQuest = ""
}

// SetShajieItemQuest 设置当前 item_use 进度所属任务 id。
func SetShajieItemQuest(st *PlayerState, quest string) {
	if st == nil {
		return
	}
	st.ShajieItemQuest = quest
}

// SetShajieItemDone 写入当前节点已完成作用点列表（nil 表示清空）。
func SetShajieItemDone(st *PlayerState, done []string) {
	if st == nil {
		return
	}
	st.ShajieItemDone = done
}

// SetShajieItemCount 设置当前节点已达成次数。
func SetShajieItemCount(st *PlayerState, count int32) {
	if st == nil {
		return
	}
	st.ShajieItemCount = count
}

// DecShajieItemCount 当前节点已达成次数减一（不低于 0）。
func DecShajieItemCount(st *PlayerState) {
	if st == nil || st.ShajieItemCount <= 0 {
		return
	}
	st.ShajieItemCount--
}

// AppendShajieItemDone 追加一个已完成作用点 key。
func AppendShajieItemDone(st *PlayerState, key string) {
	if st == nil {
		return
	}
	st.ShajieItemDone = append(st.ShajieItemDone, key)
}

// SetShajiePearlCount 设置本局挖到的珍珠数。
func SetShajiePearlCount(st *PlayerState, count int32) {
	if st == nil {
		return
	}
	st.ShajiePearlCount = count
}

// SetShajiePearlStartUnix 设置本局首次挖到珍珠的时刻。
func SetShajiePearlStartUnix(st *PlayerState, start int64) {
	if st == nil {
		return
	}
	st.ShajiePearlStartUnix = start
}

// SetShajiePearlFast 设置本局是否在时限内完成东海拾贝。
func SetShajiePearlFast(st *PlayerState, fast bool) {
	if st == nil {
		return
	}
	st.ShajiePearlFast = fast
}

// SetShajieItemBig 设置本局是否挖到过大珍珠。
func SetShajieItemBig(st *PlayerState, big bool) {
	if st == nil {
		return
	}
	st.ShajieItemBig = big
}

// SetShajieCountdownStart 设置幻化倒计时起点（0 表示未启动）。
func SetShajieCountdownStart(st *PlayerState, start int64) {
	if st == nil {
		return
	}
	st.ShajieCountdownStart = start
}

// SetShajieCountdownFired 设置本轮幻化倒计时是否已触发。
func SetShajieCountdownFired(st *PlayerState, fired bool) {
	if st == nil {
		return
	}
	st.ShajieCountdownFired = fired
}

// SetShajieRepairUnix 设置上次蚌精修复嫩芽的时刻。
func SetShajieRepairUnix(st *PlayerState, unix int64) {
	if st == nil {
		return
	}
	st.ShajieRepairUnix = unix
}

// SetShajieBudRepaired 设置本局是否有嫩芽被蚌精修复过。
func SetShajieBudRepaired(st *PlayerState, repaired bool) {
	if st == nil {
		return
	}
	st.ShajieBudRepaired = repaired
}

// SetShajieBudCut 设置本局已掐断的嫩芽数。
func SetShajieBudCut(st *PlayerState, n int32) {
	if st == nil {
		return
	}
	st.ShajieBudCut = n
}

// SetShajieUnderground 设置当前是否入土。
func SetShajieUnderground(st *PlayerState, on bool) {
	if st == nil {
		return
	}
	st.ShajieUnderground = on
}

// SetShajieHazardHit 设置本轮入土是否已被掘土龟拉出。
func SetShajieHazardHit(st *PlayerState, hit bool) {
	if st == nil {
		return
	}
	st.ShajieHazardHit = hit
}

// AppendShajieRepairKilled 追加本局已秒杀的有形修复者标记。
func AppendShajieRepairKilled(st *PlayerState, tag string) {
	if st == nil {
		return
	}
	st.ShajieRepairKilled = append(st.ShajieRepairKilled, tag)
}

// SetShajieRewardQuest 设置已领取奖励实体的任务 id（空串表示清空）。
func SetShajieRewardQuest(st *PlayerState, quest string) {
	if st == nil {
		return
	}
	st.ShajieRewardQuest = quest
}
