package fs2server

// home_dianhua.go —— 他人家园灵物点化核心规则（设计文档 §12）。
//
// 点化是访问者对被访者灵物地块的一次社交操作：访问者获得灵气
// （base + 自身点化科技加成），被访者的地块点化次数 +1；被访者不获收益。
// 本文件只做纯状态变更，不含跨 actor 投递/存档 IO —— 那部分在 handler 层。

import "fmt"

// Dianhua 执行一次点化。
//
// 参数：
//   visitor —— 访问者（获得灵气，用其科技表算加成）
//   host    —— 被访者家园（其灵物被点化，计数 +1；灵气不变）
//   buildingID —— 被点化的建筑 id
//
// 返回 (本次奖励灵气, 错误消息)；错误消息非空表示拒绝且不做任何变更。
func Dianhua(visitor, host *PlayerState, buildingID uint32) (int64, string) {
	if visitor == nil || host == nil {
		return 0, "家园数据异常"
	}
	rules := HomeRule()
	if rules == nil {
		return 0, "家园配置未加载"
	}
	building := host.HomeBuildingByID(buildingID)
	if building == nil {
		return 0, "灵物不存在"
	}
	// 只有已建成的 L 类灵物地块可被点化。
	if len(building.Type) == 0 || building.Type[0] != 'L' {
		return 0, "该建筑不是灵物"
	}
	if building.State != 0 {
		return 0, "灵物尚未成熟"
	}
	// 跨天惰性清零当日次数（在线快照不走 NormalizeHome，必须在这里兜底）。
	today := activityToday()
	if host.Home.DianhuaDay != today {
		host.Home.DianhuaCount = map[uint32]int32{}
		host.Home.DianhuaDay = today
	}
	if host.Home.DianhuaCount == nil {
		host.Home.DianhuaCount = map[uint32]int32{}
	}
	// 每日上限：每个灵物每天最多被点化 N 次。
	if limit := rules.DianhuaDailyLimit; limit > 0 && host.Home.DianhuaCount[buildingID] >= limit {
		return 0, fmt.Sprintf("该灵物今日已被点化 %d 次，明日再来", limit)
	}
	// 奖励 = 基础值 + 访问者点化科技加成。
	reward := rules.DianhuaBaseLingqi + visitor.HomeDianhuaLingqiBonus()
	if reward < 0 {
		reward = 0
	}
	before := visitor.Home.Lingqi
	visitor.Home.Lingqi += reward
	if visitor.Home.Lingqi > visitor.Home.LingqiMax {
		visitor.Home.Lingqi = visitor.Home.LingqiMax
	}
	// 实际到账（封顶后可能小于 reward）。
	granted := visitor.Home.Lingqi - before
	host.Home.DianhuaCount[buildingID]++
	return granted, ""
}

// homeDianhuaTip 生成点化成功提示文案。
func homeDianhuaTip(granted int64) string {
	return fmt.Sprintf("点化成功，获得 %d 点灵气", granted)
}

// HomeVisitSnapshot 为目标玩家家园做一份可安全跨 goroutine 读写的快照。
// 只拷贝点化/展示所需字段（Buildings/Tasks/Learned/DianhuaCount），不碰在线玩家的原件。
func HomeVisitSnapshot(src *PlayerState) *PlayerState {
	if src == nil {
		return nil
	}
	cp := &PlayerState{UID: src.UID, Name: src.Name, Level: src.Level}
	cp.Home = src.Home
	// 注：DianhuaDay/DianhuaCount 下面的深拷贝会覆盖浅拷贝的引用。
	cp.Home.Buildings = append([]HomeBuilding(nil), src.Home.Buildings...)
	cp.Home.Tasks = append([]HomeTask(nil), src.Home.Tasks...)
	cp.Home.Learned = append([]string(nil), src.Home.Learned...)
	cp.Home.DianhuaCount = make(map[uint32]int32, len(src.Home.DianhuaCount))
	for k, v := range src.Home.DianhuaCount {
		cp.Home.DianhuaCount[k] = v
	}
	return cp
}

// HomeDianhuaApplyMsg 在目标玩家 actor goroutine 内覆盖点化计数并存档。
// 在线被访者用 Apply 投递，避免跨 goroutine 直接改其 State；携带的值已是快照的最新值。
type HomeDianhuaApplyMsg struct {
	DianhuaCount map[uint32]int32
	DianhuaDay   string
	Dir          string
}

func (m HomeDianhuaApplyMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil {
		return
	}
	st.Home.DianhuaCount = m.DianhuaCount
	st.Home.DianhuaDay = m.DianhuaDay
	dir := m.Dir
	if dir == "" && a != nil {
		dir = a.PlayersDir
	}
	if dir != "" {
		_ = SavePlayer(dir, st.UID, st)
	}
}
