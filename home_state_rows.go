package fs2server

// home_state_rows.go —— 建筑行与采集提交（由 home_state.go 拆分，仅文件组织调整，语义不变）。

import (
	"strings"
)

// HomeBuildingRows 组装 1154 建筑列表（handler 与登录共用）。
func (st *PlayerState) HomeBuildingRows() []interface{} {
	rows := make([]interface{}, 0, len(st.Home.Buildings))
	for _, b := range st.Home.Buildings {
		rows = append(rows, map[string]interface{}{
			"buildingid": int32(b.ID),
			"type":       b.Type,
		})
	}
	return rows
}

// HomeResearchRows 组装 1176：进行中的任务按起止时间下发；无任务建筑补一条
// pass=finish=now 的占位行，客户端据此才能点开建造/拆除面板。
func (st *PlayerState) HomeResearchRows(now int64) []interface{} {
	tick := int32(1)
	if r := HomeRule(); r != nil {
		tick = int32(r.ClientTickPerSec)
	}
	rows := make([]interface{}, 0, len(st.Home.Tasks)+len(st.Home.Buildings))
	hasTask := map[uint32]bool{}
	for _, t := range st.Home.Tasks {
		hasTask[t.BuildingID] = true
		// tick 域必须是「相对任务起点」而非 unix 绝对秒，理由三处：
		//  1. 进度条 pgr_exp:set_range(finish_tick)+pos_to(pass_tick)（construct_create.lua.dec:94-95）
		//     把两值当 max/current；用 unix 秒时进度恒为 99.9999%。
		//  2. 倒计时 (finish-pass)/tick_per_sec 用差值，相对值同样得剩余秒。
		//  3. 字段是 int32，unix 秒 2038 溢出（实测 start=2^31 时下发为负数）。
		// pass=已过秒、finish=总秒；StartAt 缺失时退化为 0，保证 finish>=pass。
		start := t.StartAt
		if start <= 0 || start > now {
			start = now
		}
		passed := now - start
		if passed < 0 {
			passed = 0
		}
		total := t.FinishAt - start
		if total < passed {
			total = passed
		}
		rows = append(rows, map[string]interface{}{
			"buildingid":   int32(t.BuildingID),
			"research":     t.Research,
			"pass_tick":    int32(passed),
			"finish_tick":  int32(total),
			"tick_per_sec": tick,
		})
	}
	for _, b := range st.Home.Buildings {
		if hasTask[b.ID] {
			continue
		}
		rows = append(rows, map[string]interface{}{
			"buildingid":   int32(b.ID),
			"research":     b.Type,
			"pass_tick":    int32(0),
			"finish_tick":  int32(0),
			"tick_per_sec": tick,
		})
	}
	return rows
}

// HomeScienceValues 组装 1177 已学科技列表。
func (st *PlayerState) HomeScienceValues() []interface{} {
	out := make([]interface{}, 0, len(st.Home.Learned))
	for _, s := range st.Home.Learned {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// HomeGatherPreview 校验某块灵材可否采集，返回收获物品 cType 与数量。
// 只读，不修改状态；真正发放在 handler 完成物品发放后调用 HomeGatherCommit。
func (st *PlayerState) HomeGatherPreview(buildingID uint32, now int64) (string, int32, string) {
	if st == nil {
		return "", 0, "家园系统未就绪"
	}
	b := st.homeBuilding(buildingID)
	if b == nil || !strings.HasPrefix(b.Type, "L") {
		return "", 0, "该地块不存在"
	}
	t := st.homeTask(buildingID, HomeTaskPlant)
	if t == nil {
		return "", 0, "该地块没有种植"
	}
	if !t.Ripe && now < t.FinishAt {
		return "", 0, "灵材尚未成熟"
	}
	req, ok := HomeLingcai(b.Type)
	if !ok {
		return "", 0, "灵材配置缺失"
	}
	item, count, ok := HomeHarvestItem(b.Type)
	if !ok || item == "" || count <= 0 {
		return "", 0, "灵材收获产物缺失"
	}
	if st.Home.Lingqi < req.Lingqi {
		return "", 0, "灵气不足，无法继续种植"
	}
	return item, count, ""
}

// HomeGatherCommit 收获后扣灵气/加经验/重置为下一轮生长。
func (st *PlayerState) HomeGatherCommit(buildingID uint32, now int64) {
	if st == nil {
		return
	}
	b := st.homeBuilding(buildingID)
	if b == nil {
		return
	}
	req, ok := HomeLingcai(b.Type)
	if !ok {
		return
	}
	t := st.homeTask(buildingID, HomeTaskPlant)
	if t == nil {
		return
	}
	st.Home.Lingqi -= req.Lingqi
	if st.Home.Lingqi < 0 {
		st.Home.Lingqi = 0
	}
	st.Home.Exp += HomeRule().GatherExp
	st.Home.TodayGather++
	t.Ripe = false
	t.StartAt = now
	t.FinishAt = now + homeScaleDuration(HomeRule().PlantGrowSec, st.HomePlantSpeedPct())
	st.checkHomeLevelUp()
}
