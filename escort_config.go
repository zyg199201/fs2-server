package fs2server

// escort_config.go —— 灵隐护送玩法的静态配置（2026-12-09）。
//
// 权威来源：
//   - 客户端 panel/huodong/escort_task_panel.lua 的四档 task_cfg（橙/紫/蓝/绿）；
//   - embed/mission/cg_hscheng|cg_hszi|cg_hslan|cg_hslv.lua.dec 的任务 ID 与背景；
//   - embed/info/info_fs2_view_activity.lua.dec 第 67 条（护送任务：act_acount=2、
//     liliang_point=15、act_level=28、act_npcid=263）；
//   - 用户 2026-12-09 拍板：经验按升级所需经验的比例（绿 35/蓝 45/紫 55/橙 65）。
//
// 目的地坐标只用于客户端任务追踪/寻路；服务端完成判定只看场景 ID
//（见 EscortOnSceneEntered），坐标可随真机寻路微调，不影响验收。

const (
	// 活动下标常量 ActivityEscort=67 在 activity_daily.go 的 Activity* 常量组里
	//（897/882 按那个下标读写，与玄关/斩妖同一口径）。

	// EscortDailyMax 每日免费护送次数（act_acount=2）。
	EscortDailyMax int32 = 2
	// EscortFreeRefreshDefault 每日免费刷新次数（面板文案「VIP每天免费刷新3次」，
	// 私服不建模 VIP，所有人统一 3 次）。
	EscortFreeRefreshDefault int32 = 3
	// EscortOrangeCost 召唤橙色对象的元宝价（面板提示「花费2#996」）。
	EscortOrangeCost uint64 = 2
	// EscortLiliangPerDay 每日完成 2 次护送的一次性赏金（liliang_point=15）。
	EscortLiliangPerDay uint64 = 15
	// EscortMinLevel 活动等级门槛（act_level=28）。
	EscortMinLevel uint32 = 28
	// EscortStoneType 相生石 cType（与 equip_rules.json strengthen.stoneType 一致）。
	EscortStoneType = "ZH00029"
)

// EscortTarget 是一档护送对象。
type EscortTarget struct {
	Index     int32  // 面板 task_cfg 下标（0..3）
	Quality   string // 品质文案（橙/紫/蓝/绿）
	TaskID    string // 客户端 const_task_table 里的任务 ID
	Name      string // 护送对象名（与面板 txt_task_name 一致）
	Scene     int32  // 目的地场景
	SceneName string // 目的地场景名（追踪文案/坐标用）
	X, Y      int32  // 目的地坐标（追踪标记，客户端可点击寻路）
	Percent   uint32 // 经验占 ExpNextForLevel(level) 的百分比
	// CharID 是客户端 escort_task_panel.task_cfg 里的 char_id（角色外观资源），
	// 场景实体用它做 icon，显示成护送对象而不是玩家形象。
	CharID int32
}

// EscortTargets 按面板 task_cfg 的顺序排列：橙 → 紫 → 蓝 → 绿。
var EscortTargets = []EscortTarget{
	{Index: 0, Quality: "橙", TaskID: "cg_hschengM001", Name: "重生后的靖公主", Scene: 1011, SceneName: "崇城", X: 202, Y: 325, Percent: 65, CharID: 107661},
	{Index: 1, Quality: "紫", TaskID: "cg_hsziM001", Name: "千年美狐小唯", Scene: 1007, SceneName: "首阳山", X: 250, Y: 100, Percent: 55, CharID: 129701},
	{Index: 2, Quality: "蓝", TaskID: "cg_hslanM001", Name: "精灵雀儿", Scene: 1009, SceneName: "黄花山", X: 120, Y: 150, Percent: 45, CharID: 127699},
	{Index: 3, Quality: "绿", TaskID: "cg_hslvM001", Name: "被毁容的靖公主", Scene: 1001, SceneName: "安阳", X: 100, Y: 100, Percent: 35, CharID: 127685},
}

// EscortTargetByTask 按任务 ID 查档位（完成/交任务时校验用）。
func EscortTargetByTask(taskID string) (EscortTarget, bool) {
	for i := range EscortTargets {
		if EscortTargets[i].TaskID == taskID {
			return EscortTargets[i], true
		}
	}
	return EscortTarget{}, false
}

// EscortTargetByIndex 按下标查档位；越界返回第一档。
func EscortTargetByIndex(index int32) EscortTarget {
	if index < 0 || int(index) >= len(EscortTargets) {
		return EscortTargets[0]
	}
	return EscortTargets[index]
}

// clientToServerEscortIndex 把客户端面板索引（1..4）转成服务端下标（0..3）。
//
// 客户端 escort_task_panel.task_cfg 顺序为：1 绿、2 蓝、3 紫、4 橙；
// 服务端 EscortTargets 顺序为：0 橙、1 紫、2 蓝、3 绿。两者完全相反。
func clientToServerEscortIndex(client int32) (int32, bool) {
	if client < 1 || client > int32(len(EscortTargets)) {
		return 0, false
	}
	return int32(len(EscortTargets)) - client, true
}

// serverToClientEscortIndex 把服务端下标（0..3）转成客户端面板索引（1..4）。
func serverToClientEscortIndex(server int32) int32 {
	n := int32(len(EscortTargets))
	if server < 0 || server >= n {
		return n
	}
	return n - server
}

// EscortExp 返回某档位在玩家当前等级下的经验：ExpNextForLevel(level) × Percent%。
func EscortExp(st *PlayerState, index int32) uint32 {
	if st == nil {
		return 0
	}
	t := EscortTargetByIndex(index)
	return uint32(uint64(ExpNextForLevel(st.Level)) * uint64(t.Percent) / 100)
}

// 星灵任务线（用户 2026-12-09 指定：送到黄花山传送门附近即可完成）。
const (
	EscortXgshTask    = "xgshM001"
	EscortXgshScene   = int32(1009)
	EscortXgshX       = int32(43)
	EscortXgshY       = int32(185)
	EscortXgshName    = "黄花山传送门"
	EscortXgshPct     = uint32(45) // 蓝档口径；我的决定，可改
	EscortXgshGainMin = 1          // 随机元宝下限
	EscortXgshGainMax = 3          // 随机元宝上限
)

// EscortXgshExp 返回星灵任务在当前等级下的经验。
func EscortXgshExp(st *PlayerState) uint32 {
	if st == nil {
		return 0
	}
	return uint32(uint64(ExpNextForLevel(st.Level)) * uint64(EscortXgshPct) / 100)
}
