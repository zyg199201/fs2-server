package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
)

// shajie_flow_data.go —— 杀劫副本「任务链阶段流程」数据层。
//
// 权威源与自定边界（见 docs/superpowers/specs/2026-12-05-午门法场副本流程-design.md）：
//   - quest / kind：任务链节点与完成条件类型，任务 id 取客户端
//     data/info/mission/sj_*.lua.dec 的 const_task_table；
//   - entities / area：节点所需实体与到达区域。客户端**没有**这些实体与坐标的
//     权威定义，属设计方案 §9 A1 审批通过的自定值；
//   - say：客户端 const_string_table 原文（sj_wmfc*）。
//
// 数据驱动纪律：Go 侧只按 kind / action 分派，**不写死副本名与任务 id**；
// 新增副本只需追加 JSON，代码零改动。

// 节点完成条件类型。
const (
	// ShajieNodeInteractAll：节点内全部实体被处理（对话 / 战斗胜利 / 攻击指令 / 驱赶）后完成。
	ShajieNodeInteractAll = "interact_all"
	// ShajieNodeReach：玩家坐标进入 area 后完成（服务端从 37/498 落点判定）。
	ShajieNodeReach = "reach"
	// ShajieNodeBoss：主表 Process[].Quest 锚点，击败对应 BOSS 后完成。
	ShajieNodeBoss = "boss"
	// ShajieNodeAuto：进入即完成（用于「取消变身」这类无交互的收尾节点）。
	ShajieNodeAuto = "auto"
	// ShajieNodeItemUse：道具使用节点。
	// 玩家在指定坐标使用指定道具达成 count 次后完成（东海挖珍珠 / 罩护幻化点 / 掐断嫩芽）。
	// 判定用「就近匹配 + 单一容差」—— 服务端坐标是 37 包按 FS2_MOVE_STEP 推算的值，
	// 不精确（见 quest.go applyMovePath 注释），不能用「半径内唯一命中」。
	ShajieNodeItemUse = "item_use"
)

// 作用点分级（挖珍珠用；客户端权威依据：sj_dhM0012「这些珍珠看来都太小颗了」）。
const (
	// ShajieTargetBig：大珍珠。挖到即同时满足 M001 与 M0012。
	ShajieTargetBig = "big"
	// ShajieTargetSmall：小珍珠。
	ShajieTargetSmall = "small"
)

// 实体交互方式。
const (
	// ShajieEntityTalk：点击菜单对话即处理。
	ShajieEntityTalk = "talk"
	// ShajieEntityFight：点击菜单开战，胜利才处理（失败可无限重试）。
	ShajieEntityFight = "fight"
	// ShajieEntityKill：ALT+A 攻击指令（307 rpc_server_do_kill_npc）或菜单攻击即处理。
	ShajieEntityKill = "kill"
	// ShajieEntityDrive：乔装后驱赶（菜单或 307）即处理。
	ShajieEntityDrive = "drive"
	// ShajieEntityTeleport：点击菜单把玩家送到 Dest（副本内传送阵，如午门法场
	// M003 放行后「登上城楼」）。**不计入节点完成条件**——传送阵只是通路，
	// 真正的完成条件由后续 reach 节点按落点判定（OnStageMove 自动捕获）。
	// 必须配 teleport_to，否则启动期校验拦下。
	ShajieEntityTeleport = "teleport"
)

// 战斗编成里的单位角色。
const (
	// ShajieUnitEnemy：可被玩家击杀的敌方单位，计入「敌方全灭」胜利判定。
	ShajieUnitEnemy = "enemy"
	// ShajieUnitProtected：保护单位（殿下）——玩家单体不可选中、敌方 AI 不以其
	// 为目标、本身不出手；只有玩家范围技按格子波及；死亡判负。
	ShajieUnitProtected = "protected"
)

// ShajieFlowEntity 是节点内的一个动态实体。
type ShajieFlowEntity struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	Icon   int32  `json:"icon"`
	X      int32  `json:"x"`
	Y      int32  `json:"y"`
	Action string `json:"action"`
	Enemy  string `json:"enemy"` // action=fight 时的战斗敌人显示名
	Say    string `json:"say"`   // 处理完成后的权威台词（可为空）
	// Menu 菜单文案（可为空）：官方口径「点击对话解救线人」这类语义，
	// 空 = 按 action 默认（talk→说说话 / fight→挑战 / kill→攻击 / drive→驱赶）。
	Menu string `json:"menu"`
	// TeleportTo：action=teleport 时的落点（格坐标，同场景）。
	// nil = 非法（启动期校验拦下）；非 teleport 动作忽略本字段。
	TeleportTo *ShajieFlowPoint `json:"teleport_to"`
	// AutoFightRadius：靠近即开战的半径（切比雪夫距离，格），0 = 不启用。
	// 用于客户端渲染不到的实体（如被俘线人）兜底：玩家走进半径即等同点击
	// 「解救 / 挑战」，不依赖实体是否可见、能否 ALT+A 选中。
	AutoFightRadius int32 `json:"auto_fight_radius"`
	// ApplyDisguise：点击该实体时套用所属节点的 disguise 乔装（如 M006「点击白眼娘变身」）。
	// 该实体不消耗、不计入节点完成条件，白眼娘会留在原地可反复点击。
	ApplyDisguise bool `json:"apply_disguise"`
	// Optional：可选实体（冰冻岐山冰原的 8 商兵 / 4 百姓）。
	// 处理它只按人记计数（count_key），**不计入节点完成条件**、也不阻塞任务链；
	// 节点本身靠 reach/auto 完成。启动期校验要求 optional 必须配 count_key。
	Optional bool `json:"optional"`
	// Tool：处理该实体必须持有的道具类型串（RW01140 火符 / RW01141 水符）。
	// 空 = 不需要道具。持有即放行，**不扣数量**（A4 限次不消耗口径）。
	Tool string `json:"tool"`
	// CountKey：处理成功后按人累加的玩法计数键（写入 PlayerState.ShajieCounters）。
	// 空 = 不计数。实例：bdqs_soldier_frozen / bdqs_civil_saved。
	CountKey string `json:"count_key"`
}

// ShajieFlowPoint 是一个格坐标点（巡逻路径点）。
type ShajieFlowPoint struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

// ShajieFlowDisguise 是进入节点时套用的乔装配置（设计方案 §5.3）。
//
//   - Icon：乔装后的外形（权威源：info_world_npc 里对应 NPC 的 icon）；
//   - Say：乔装说明台词（const_string_table 原文）；
//   - Rebuild：是否走 del_char(41) + add_player(17) 换 icon 重建同一 id。
//     客户端能否重建同一 id 需真机验证（§5.3），验证失败时把该字段置 false
//     即降级为纯逻辑层乔装（PlayerState.ShajieDisguise + 389 喊话），Go 侧零改动。
type ShajieFlowDisguise struct {
	Icon    int32  `json:"icon"`
	Say     string `json:"say"`
	Rebuild bool   `json:"rebuild"`
}

// ShajieFlowZone 是驱赶类节点的判定区域（监斩区，§9 A4）。
// 区域内的 drive 实体才能被赶走；赶走表现的目标点由区域中心与半径推算，不另立坐标。
type ShajieFlowZone struct {
	Name   string `json:"name"`
	X      int32  `json:"x"`
	Y      int32  `json:"y"`
	Radius int32  `json:"radius"`
}

// ShajieFlowRepairer 是修狗工匠（§5.4）：刍狗被破坏后出现，RepairSec 秒后把刍狗修好；
// 玩家用 307 攻击指令可将其秒杀（即死判定，计入 31027 所需计数）。
type ShajieFlowRepairer struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Title     string `json:"title"`
	Icon      int32  `json:"icon"`
	X         int32  `json:"x"`
	Y         int32  `json:"y"`
	Say       string `json:"say"`
	RepairSec int32  `json:"repair_sec"`
}

// ShajieFlowPatrol 是巡逻实体（刍狗，§5.4 + §9 A2）：
// 沿 Path 往返巡逻，玩家进入 Vision（切比雪夫距离，格）即开战（明雷怪）。
type ShajieFlowPatrol struct {
	Key      string              `json:"key"`
	Name     string              `json:"name"`
	Title    string              `json:"title"`
	Icon     int32               `json:"icon"`
	Enemy    string              `json:"enemy"` // 开战时的战斗敌人显示名
	Say      string              `json:"say"`   // 权威喊话（可为空）
	Vision   int32               `json:"vision"`
	Speed    int32               `json:"speed"` // 每 tick 移动的格数
	Path     []ShajieFlowPoint   `json:"path"`
	Repairer *ShajieFlowRepairer `json:"repairer"`
	// Fight 是撞见该巡逻实体时的战斗编成 key（fights[].quest 复用）。
	// 空 = 通用模板（老行为，午门法场的刍狗沿用）。玲珑塔的「大傀儡」在这里
	// 指向 sj_lltM101 的娃娃守护编成，才能在明雷战里带上邪视锁人与阶段。
	Fight string `json:"fight"`
}

// ShajieFlowArea 是 reach 节点的到达区域（切比雪夫距离，格坐标）。
type ShajieFlowArea struct {
	Name   string `json:"name"`
	X      int32  `json:"x"`
	Y      int32  `json:"y"`
	Radius int32  `json:"radius"`
}

// Contains 判断格坐标是否落在区域内（切比雪夫距离，与移动判定口径一致）。
func (a ShajieFlowArea) Contains(x, y int32) bool {
	dx, dy := x-a.X, y-a.Y
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	return dx <= a.Radius && dy <= a.Radius
}

// ShajieFlowPortal 是副本内的坐标传送点（午门法场城门上下双向传送）。
//
// 【为什么不是 NPC 实体】官方玩法里传送阵是场景通路：客户端不渲染实体，
// 玩家走到城门坐标附近即切到城楼；再用 ALT+A / 点击都摸不到。因此走
// OnStageMove 的落点判定，全队一起传送。
//
//   - From：触发区域（切比雪夫半径）；
//   - To：落点（同场景坐标，走 EnterScene 重建场景实体）；
//   - UnlockAfter：解锁前置任务 id（该任务完成前不生效，防止进本/前期误触发）；
//     空 = 一直生效；
//   - StaySec：站定秒数（0 = 进入即传）。城楼上的下城门点配 2 秒，避免玩家
//     在城楼上走动时路过触发点被误传下去。
type ShajieFlowPortal struct {
	Name        string           `json:"name"`
	From        *ShajieFlowArea  `json:"from"`
	To          *ShajieFlowPoint `json:"to"`
	UnlockAfter string           `json:"unlock_after"`
	StaySec     int32            `json:"stay_sec"`
}

// ShajieFlowNode 是一个任务链节点的阶段配置。
type ShajieFlowNode struct {
	Quest    string             `json:"quest"`
	Kind     string             `json:"kind"`
	Area     *ShajieFlowArea    `json:"area"`
	Entities []ShajieFlowEntity `json:"entities"`
	// Disguise：进入节点即套用乔装（§5.3）。含 drive 实体的节点必须配置，
	// 否则驱赶条件永远不成立（启动期校验拦下，避免卡链）。
	Disguise *ShajieFlowDisguise `json:"disguise"`
	// Undisguise：节点完成时解除乔装（用于「取消变身」这类收尾节点）。
	Undisguise bool `json:"undisguise"`
	// Zone：drive 实体的判定区域（监斩区，§9 A4）。
	Zone *ShajieFlowZone `json:"zone"`
	// Patrols：节点内的巡逻实体（刍狗，§5.4）。巡逻实体不是节点完成条件，
	// 只是潜行玩法的明雷怪：被撞见只开战并记「未避开」，不影响任务链推进。
	Patrols []ShajieFlowPatrol `json:"patrols"`
	// ItemUse：item_use 节点的道具配置（东海挖珍珠 / 罩护幻化点 / 掐断嫩芽）。
	// kind=item_use 时必填。
	ItemUse *ShajieFlowItemUse `json:"item_use"`
	// DefendWinTurns 智取门槛（官方 2011-05 玩法口径 + 2026-12-05 用户拍板）：
	// 本节点实体战斗中，全队操作者**主动防御**连续该回合数 → 守卫放行，战斗判胜。
	// 0 = 不启用（M003「守卫的抉择」配 2）。
	DefendWinTurns int32 `json:"defend_win_turns"`
	// GuardTimeoutSec 驱赶类节点的倒计时（官方 2011-05 玩法口径 + 2026-12-05
	// 用户补充：乔装后 30 秒内赶不走守卫 → 触发守卫战斗）。0 = 不启用。
	GuardTimeoutSec int32 `json:"guard_timeout_sec"`
	// GuardFight 超时守卫战的编成 key（fights[].quest 字段复用为 key）。
	// GuardFight 超时守卫战的编成 key（fights[].quest 字段复用为 key）。
	GuardFight string `json:"guard_fight"`
	// SetStates / ClearStates：节点完成时置位 / 清除的 PlayerState 状态（如入土/出土）。
	SetStates   []string `json:"set_states"`
	ClearStates []string `json:"clear_states"`
	// GrantOnComplete：节点完成时一次性发放的道具（如 M0022 的遁袭）。
	GrantOnComplete []ShajieFlowGrant `json:"grant_on_complete"`
	// EnterSay：进入节点时自动弹出的 NPC 对话（任务提醒，避免玩家进本后一脸懵）。
	EnterSay string `json:"enter_say"`
	// PanelDesc 节点级任务面板模板（649）：支持 {n} = 进度计数。空 = 沿用旧描述。
	PanelDesc string `json:"panel_desc"`
	// PanelState 推 panel_desc 时带给客户端的 state 整数（进度区高亮用，0 = 无）。
	PanelState int32 `json:"panel_state"`
	// RequireItems：挑战本节点前必须持有的道具（如 M007 的冰晶 ≥1）。
	RequireItems []ShajieFlowGrant `json:"require_items"`
	// ConsumeItems：挑战本节点时按人扣除的道具（如 M007 每人扣 1 颗冰晶）。
	ConsumeItems []ShajieFlowGrant `json:"consume_items"`
	// SpeedCheck：本节点完成时做一次限时判定（如 31037 的 45 秒拾贝）。
	SpeedCheck *ShajieFlowSpeedCheck `json:"speed_check"`
}

// ShajieStageOccupiedCoords 返回该场景里"杀劫流程会自己推动态实体"的坐标集合。
//
// 用途（2026-12-15 玩家反馈"副本内 NPC 刷新坐标重叠"）：副本场景的静态 NPC
// （npcs.json sub_type=副本）与流程动态实体本来就在同一格——静态那份没有菜单、
// 不能交互，却会渲染成第二个模型，和可点的动态实体叠在一起。进场景推静态 NPC
// 时用本函数把这类坐标的静态条目跳过，只保留动态实体。
//
// 只对 shajie_flow_data.json 里配置过的副本场景生效；其余场景返回 nil（零影响）。
// 注意不能无脑隐藏所有 sub_type=副本 的静态 NPC：梦境朝歌/玲珑塔的 boss
// （妲己化身、李靖等）没有动态实体接管，仍要靠静态 NPC 可点。
func ShajieStageOccupiedCoords(sceneID int32) map[[2]int32]bool {
	flow, err := LoadShajieFlowData()
	if err != nil || flow == nil {
		return nil
	}
	data, err := LoadShajieData()
	if err != nil || data == nil {
		return nil
	}
	for _, c := range flow.Copies {
		cp := data.CopyByName(c.Name)
		if cp == nil || len(cp.InitPos) < 3 || cp.InitPos[0] != sceneID {
			continue
		}
		out := make(map[[2]int32]bool, 32)
		for _, n := range c.Nodes {
			for _, e := range n.Entities {
				out[[2]int32{e.X, e.Y}] = true
			}
			for _, p := range n.Patrols {
				for _, pt := range p.Path {
					out[[2]int32{pt.X, pt.Y}] = true
				}
			}
		}
		return out
	}
	return nil
}

// ShajieFlowSpeedCheck 是节点完成时的限时判定。
type ShajieFlowSpeedCheck struct {
	// FromPearl：起点取本局首次挖到珍珠的时刻。
	FromPearl bool  `json:"from_pearl"`
	WindowSec int32 `json:"window_sec"`
}

// ShajieFlowItemUse 是 item_use 节点的完整配置。
//
// 【为什么用三段式而不是单 item + 单 targets】
// 单道具结构表达不了 M0021「连根拔起」：它需要「点实体入土（entry）+ 两道具各管一组目标
// （tools）+ 危险区打断（hazards）」。且「每次达成都发奖励」会导致 M004 发出 3 颗冰晶，
// 因此奖励必须挂在**节点完成**上（complete_grants）而非每次达成。
type ShajieFlowItemUse struct {
	// Tools：本节点要投放的道具与各自的作用点。
	// 一个节点可有多组道具（遁袭 + 小刃），每组管自己的一批作用点。
	Tools []ShajieFlowTool `json:"tools"`
	// Entry：入土等前置实体（点它进入特殊状态）。nil = 无前置。
	Entry *ShajieFlowEntry `json:"entry"`
	// Exit：出土等出口实体（点它清状态并完成节点）。nil = 无出口。
	Exit *ShajieFlowEntry `json:"exit"`
	// Hazards：危险区（掘土龟视野）。玩家在区内会被打断出特殊状态。
	Hazards []ShajieFlowHazard `json:"hazards"`
	// Repairers：修复者（蚌精）。未驱赶时按间隔恢复一个已完成的嫩芽作用点。
	Repairers []ShajieFlowItemRepairer `json:"repairers"`
	// Countdown：幻化倒计时（M004）。超时在未完成作用点刷敌对实体，击败后重置。
	Countdown *ShajieFlowCountdown `json:"countdown"`
	// RewardEntity：完成工具后刷出的领奖实体（M004 的龙女侍卫）。点它才发奖励并完成节点。
	RewardEntity *ShajieFlowRewardEntity `json:"reward_entity"`
	// CompleteGrants：节点**完成时**一次性发放的道具（如 M004 的冰晶 ×1）。
	CompleteGrants []ShajieFlowGrant `json:"complete_grants"`
	// CompleteSpawn：节点**完成时**刷出的实体（如 M004 的龙女侍卫）。
	CompleteSpawn []ShajieFlowEntity `json:"complete_spawn"`
	// Count：需要达成的次数。0 = 各工具的作用点全部达成即完成。
	Count int32 `json:"count"`
}

// ShajieFlowItemRepairer 是 item_use 节点内的修复者（蚌精）：
// 玩家未用遁袭驱赶它时，每隔 IntervalSec 秒把 TargetTool 的一个已完成作用点恢复。
type ShajieFlowItemRepairer struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	X           int32  `json:"x"`
	Y           int32  `json:"y"`
	IntervalSec int32  `json:"interval_sec"`
	TargetTool  string `json:"target_tool"` // 恢复哪个道具组的作用点（按 item 匹配）
	DisabledBy  string `json:"disabled_by"` // 该作用点完成后本修复者失效（如被驱赶的蚌精 key）
	Say         string `json:"say"`
	// Icon / Title：修复者是否在场上有形（玲珑塔「裂隙萤火」）。
	// 0 = 纯计时器（东海的蚌精，玩家看不见，只能把作用点做完让它停）；
	// >0 = 在场上推一个可见实体，ALT+A 一击即死并让本局它彻底失效。
	Icon  int32  `json:"icon"`
	Title string `json:"title"`
	// KillSay：被 ALT+A 秒杀时的喊话（空 = 不喊）。
	KillSay string `json:"kill_say"`
}

// ShajieFlowCountdown 是 item_use 节点的倒计时（M004 幻化）：
// 到期仍有未完成作用点时，在这些点上刷 Hostile 敌对实体；击败后该点与倒计时重置。
type ShajieFlowCountdown struct {
	Sec     int32            `json:"sec"`
	Hostile ShajieFlowEntity `json:"hostile"`
	// Fight：敌对侍卫的战斗编成 key（fights[].quest 复用）；空则用通用模板首只。
	Fight string `json:"fight"`
	Say   string `json:"say"`
}

// ShajieFlowRewardEntity 是完成工具后刷出的领奖实体（龙女侍卫）：
// 点击它才发 Grants（冰晶），然后完成节点。
type ShajieFlowRewardEntity struct {
	Key    string            `json:"key"`
	Name   string            `json:"name"`
	Title  string            `json:"title"`
	Icon   int32             `json:"icon"`
	X      int32             `json:"x"`
	Y      int32             `json:"y"`
	Say    string            `json:"say"`
	Grants []ShajieFlowGrant `json:"grants"`
}

// ShajieFlowTool 是一组道具及其作用点。
type ShajieFlowTool struct {
	// Item：道具类型串（RW01041 等）。客户端右键的必须是它。
	Item string `json:"item"`
	// Name：显示名（话术用）。
	Name string `json:"name"`
	// Tolerance：容差（格，切比雪夫）。判定用「最近未完成作用点 + 单一容差」。
	// 硬约束：同一节点内各作用点间隔必须 ≥ 2×tolerance，否则就近匹配会歧义。
	Tolerance int32 `json:"tolerance"`
	// Requires：使用前置状态（如 underground）。不满足时拒绝并提示。
	Requires string `json:"requires"`
	// OnUse：达成时置位的玩法计数（pearl / bud / drive）。空 = 只记完成作用点。
	OnUse string `json:"on_use"`
	// Optional：本组作用点不参与节点完成判定（如 M0021 的驱赶蚌精）。
	Optional bool `json:"optional"`
	// NoGrant：进入节点时不投放本道具（如 M004 的避水珠来自 BOSS 掉落、
	// M0021 的遁袭在入土时发放）。
	NoGrant bool `json:"no_grant"`
	// BlindPatrols：达成一次作用点时让本节点的巡逻实体失明 N 秒（玲珑塔真眼识破
	// 大傀儡）。0 = 不影响巡逻。只在**本节点有 patrols** 时有意义，校验会拦下空配。
	BlindPatrols int32 `json:"blind_patrols"`
	// Targets：作用点列表。
	Targets []ShajieFlowTarget `json:"targets"`
}

// ShajieFlowTarget 是一个作用点。
type ShajieFlowTarget struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Icon：作用点实体外形（0 = 默认 32009 战斗士卒）。
	Icon int32 `json:"icon"`
	X    int32 `json:"x"`
	Y    int32 `json:"y"`
	// Grade：分级（big / small），空 = 不分级。挖珍珠用。
	Grade string `json:"grade"`
}

// ShajieFlowEntry 是入土等前置实体：玩家点它进入特殊状态（遁袭 / 小刃的门控）。
type ShajieFlowEntry struct {
	// Key：实体 key（用于按人派生动态实体 id）。
	Key string `json:"key"`
	// Name：显示名。
	Name string `json:"name"`
	// Title：NPC 标题。
	Title string `json:"title"`
	// Icon：图标。
	Icon int32 `json:"icon"`
	// X / Y：坐标。
	X int32 `json:"x"`
	Y int32 `json:"y"`
	// Radius：自动触发半径（Auto=true 时生效，切比雪夫距离）。
	Radius int32 `json:"radius"`
	// Auto：坐标自动触发，不再生成可点击实体（如东海沙土漩涡）。
	Auto bool `json:"auto"`
	// Say：点它时给的权威台词。
	Say string `json:"say"`
	// State：进入后置位的状态标记（写入 PlayerState）。空 = 不置位。
	State string `json:"state"`
	// Grants：点击入口时一次性发放的道具（如入土后发遁袭）。
	Grants []ShajieFlowGrant `json:"grants"`
}

// ShajieFlowHazard 是危险区：玩家在区内会被打断（拉出沙土）。
type ShajieFlowHazard struct {
	// Key：危险区 key。
	Key string `json:"key"`
	// Name：显示名。
	Name string `json:"name"`
	// X / Y：区域中心。
	X int32 `json:"x"`
	Y int32 `json:"y"`
	// Radius：切比雪夫半径（格）。
	Radius int32 `json:"radius"`
	// Say：被打断时给的权威台词。
	Say string `json:"say"`
	// ClearState：打断时清掉的状态标记（PlayerState.ShajieUnderground）。
	ClearState string `json:"clear_state"`
}

// ShajieFlowGrant 是一次性发放的道具。
type ShajieFlowGrant struct {
	// Item：道具类型串。
	Item string `json:"item"`
	// Name：显示名。
	Name string `json:"name"`
	// Amount：数量。
	Amount int32 `json:"amount"`
}

// ShajieFlowTransform 是战斗内变身配置（2026-12-05 用户拍板：给刽子手加变身状态）。
//
// 触发口径（自定，客户端无权威）：单位气血首次降到 MaxHP*HPRatio 及以下时，
// 在它**下一次出手**的动作组里发一条 80「变身」指令换外形（res_id），
// 同时置该单位 Transformed=true。成就 31031 要求「刽子手在不变身情况下死亡」，
// 判定数据即这个标记。变身只换表现，不改数值（不引入自造属性加成）。
type ShajieFlowTransform struct {
	ResID   int32   `json:"res_id"`
	HPRatio float64 `json:"hp_ratio"`
}

// ShajieFlowSplitUnit 是死亡分裂出的新单位（40「即时添加战士」入场编成）。
// 官方 2011-05 玩法口径 + 用户 2026-12-05 补充：大宝死亡 → 分裂出小宝（爆炸扣
// 全体玩家 10% 气血）；小宝再死 → 分裂出小小宝（同样爆炸）。
// Split 支持嵌套（小宝 → 小小宝）；SplitBoomRatio 只爆炸不分裂（小小宝）。
type ShajieFlowSplitUnit struct {
	Name           string                `json:"name"`
	Shape          int32                 `json:"shape"`
	HP             int32                 `json:"hp"`
	Order          int32                 `json:"order"`
	Skill          string                `json:"skill"`
	SplitBoomRatio float64               `json:"split_boom_ratio"`
	Split          []ShajieFlowSplitUnit `json:"split"`
}

// ShajieFlowUnit 是战斗编成里的一个参战单位。
//
// HP 三选一（校验期拦下多写/漏写）：
//   - hp_by_difficulty：按难度给绝对值（BOSS 用主表 Process[].ExpByDifficulty 同源数值）；
//   - hp_ratio_of_boss：本场 boss 单位 HP 的比例（用户 2026-12-05 拍板按 BOSS 比例）；
//   - hp：与难度无关的固定值。
type ShajieFlowUnit struct {
	Name           string               `json:"name"`
	Shape          int32                `json:"shape"`
	Role           string               `json:"role"`
	Boss           bool                 `json:"boss"`
	Order          int32                `json:"order"`
	Skill          string               `json:"skill"`
	HP             int32                `json:"hp"`
	HPByDifficulty map[string]int32     `json:"hp_by_difficulty"`
	HPRatioOfBoss  float64              `json:"hp_ratio_of_boss"`
	Transform      *ShajieFlowTransform `json:"transform"`
	// Surrender 服输/逃跑型主怪（官方 2011-05 玩法口径）：白眼娘「清光所有宝后
	// 服输」、监斩官「不用打，最后会逃跑」。不要求击杀；其余敌方全灭后由战斗
	// 引擎发 83 逃跑并判胜。
	Surrender bool `json:"surrender"`
	// SurrenderDelayTurns 服输后的延迟回合数（T5 消费）：0 = 立即逃跑（既有口径）；
	// >0 = 所有应击杀敌人清空后先愣住 N 回合再发 83 逃跑。零值兼容。
	SurrenderDelayTurns int32 `json:"surrender_delay_turns"`
	// SplitBoomRatio 死亡爆炸：对全体参战玩家各扣 MaxHP*ratio（原服 10%）。
	// (0,1]；0 = 不爆炸。
	SplitBoomRatio float64 `json:"split_boom_ratio"`
	// Split 死亡分裂出的新单位列表（40 即时添加战士）。空 = 不分裂。
	Split []ShajieFlowSplitUnit `json:"split"`
	// Invincible 无敌（白眼娘，用户 2026-12-05 拍板）：全程不吃任何伤害，
	// 不计入「必须击杀」；玩家清完全部分裂小怪后由 surrender 逃跑判胜。
	Invincible bool `json:"invincible"`
	// InvincibleWhile 未解无敌（玲珑塔「遁龙桩锁着木吒」）：填本场另一个单位的 name，
	// 只要那个单位还活着，本单位就挂「无敌」状态（emitDamage 全免）；它一死立即解除。
	// 与 Invincible（永久无敌）互斥；指向不存在的单位、指向自己都在启动期拦下。
	InvincibleWhile string `json:"invincible_while"`
	// LinkDeathSpawn 死亡刷怪（玲珑塔「遁龙桩碎了，宝剑小怪出鞘」）：本单位阵亡时
	// 立刻刷出的**完整单位**（走 40 即时添加战士，属性/技能/喊话一次带全，避免
	// 「有血无攻」的白板增援）。只支持一层：刷出来的单位不再配 link_death_spawn。
	LinkDeathSpawn []ShajieFlowUnit `json:"link_death_spawn"`
	// Difficulties：只在这些难度出现（器魂数量差异）。空 = 全难度。
	Difficulties []string `json:"difficulties"`
	// Aura：存活时给 BOSS 的增益（器魂）。
	Aura *ShajieFlowAura `json:"aura"`
	// DeathEnrage 阵亡时给本场存活 BOSS 的永久加成（「黏蛭被拆→本体发狂」）：
	// stat 只允许 atk/def/speed，多条同队累积。零值 = 不触发。
	DeathEnrage *ShajieFlowAura `json:"death_enrage"`
	Atk         int32           `json:"atk"`    // 普攻/法强基准（0 = fightEnemyATK）
	Def         int32           `json:"def"`    // 物理减伤（0 = 不减伤）
	Speed       int32           `json:"speed"`  // 出手顺序覆盖（0 = 沿用 Order）
	Grade       int32           `json:"grade"`  // iGrade 口径（0 = 60）
	Skills      []string        `json:"skills"` // 技能 id 列表（空 = 用 Skill 单技能）
	// AtkByDifficulty / DefByDifficulty / SpeedByDifficulty 按难度分档的三围。
	// 设计 §8.3 要求小怪攻击/防御随难度 ±20% 递增（李艮 1800/2200/2600、墨灵
	// 0.70×BOSS…），而 atk/def/speed 是单值字段表达不了。缺该难度键 = 回退单值；
	// 单值与字典同时缺 = 走引擎既有缺省（攻击 500 / 不减伤 / 沿用 Order）。
	AtkByDifficulty   map[string]int32 `json:"atk_by_difficulty"`
	DefByDifficulty   map[string]int32 `json:"def_by_difficulty"`
	SpeedByDifficulty map[string]int32 `json:"speed_by_difficulty"`
	// QiangByDifficulty 按难度的四系强法（键与 Qiang 相同：iQiangshui 等）。
	// 技能公式吃的是强法而非常规攻击，单值会让三档伤害曲线一起平移。
	QiangByDifficulty map[string]map[string]int32 `json:"qiang_by_difficulty"`
	// Qiang 四系强法（iQianghuo/iQiangshui/iQiangfeng/iQiangdi）。零值 = enemySkillScope
	// 回退 attack*2（既有口径；普通遇敌与既有杀劫战不受影响）。
	Qiang map[string]int32 `json:"qiang"`
	// Kangxing 法术抗性（iFashuKangxing + 四系抗）。零值 = 不吃额外减伤。
	Kangxing map[string]int32 `json:"kangxing"`
	// Chuantou 法术穿透（iFashuChuantou）。零值 = 不穿透。
	Chuantou int32 `json:"chuantou"`
	// Bubble 开场喊话：开战时该单位头顶喊一句（由 SendBattleSays 0.8s 错开广播）。
	// 原版口径「说现象不说解法」——只宣布自己要干什么，破法由玩家判断。
	Bubble string `json:"bubble"`
	// DeathBubble 死亡喊话；HPBubble 血量跌破阈值时喊一次（每档只喊一次）。
	DeathBubble string             `json:"death_bubble"`
	HPBubble    []ShajieFlowBubble `json:"hp_bubble"`
	// RallyBubble 同伴阵亡喊话：本单位存活时，任一**其他**敌方单位阵亡则喊一次
	// （李艮「少了半边翅膀，也要拖你们下水！」/ 敖丙「……护我之物，竟碎了。」）。
	// 全场只喊一次——那是「第一次被拆」的反馈，重复喊就成了碎碎念。
	RallyBubble string `json:"rally_bubble"`
	// SupportOnly 只挂增益、不出手（器魂口径）：存活即通过 aura 强化 BOSS，
	// 自身不施放任何技能也不普攻。原版它们不是打手，是柱子。
	SupportOnly bool `json:"support_only"`
	// ProtectDrain 保护单位每回合流失气血（梦境朝歌「心防」）：BOSS 存活且本回合
	// 未被控制时，回合末让本场 protected 单位扣这么多；归零即判负。零值 = 不流失，
	// 其它副本完全不受影响。
	ProtectDrain *ShajieFlowDrain `json:"protect_drain"`
	// Devour 吞噬己方单位（梦境朝歌病魔「每三回合吞掉一名邪恶双子」）。
	Devour *ShajieFlowDevour `json:"devour"`

	// —— 临潼关（sj_ltg）玩法机制（2026-12-14 用户拍板）——
	//
	// ReviveTurns / ReviveTimes：死亡后 N 回合满血原地复活（原服「小怪快速复活」）。
	// ReviveTurns=0 不启用；ReviveTimes=0 表示无限复活，>0 为次数上限。
	// 难度差异走 ReviveTimesByDifficulty（普通 1 次、困难/神话无限）。
	ReviveTurns             int32            `json:"revive_turns"`
	ReviveTimes             int32            `json:"revive_times"`
	ReviveTimesByDifficulty map[string]int32 `json:"revive_times_by_difficulty"`
	// SoulOnDeath：本单位阵亡时，给本场带 soul 配置的 BOSS 累加几层魂能
	// （噬魂魔的魂魄：杀一只喂一层，大招就更疼——用户 2026-12-14 拍板保留）。
	SoulOnDeath int32 `json:"soul_on_death"`
	// Soul：BOSS 的魂能配置（临潼关噬魂魔）。nil = 本场无魂能机制。
	Soul *ShajieFlowSoul `json:"soul"`
	// FleeAtHPRatio：气血跌到该比例即逃跑（不经击杀，原服「最没有义气」）。
	FleeAtHPRatio float64 `json:"flee_at_hp"`
	// FleeOnlyIfPeerAlive：只有其它 BOSS 还活着才跑（先杀雷开 → 殷破败背水不逃）。
	FleeOnlyIfPeerAlive bool `json:"flee_only_if_peer_alive"`
	// FleeBuffAtk / FleeBuffSpeed：某一 BOSS 逃跑时给存活 BOSS 的永久加成比例。
	FleeBuffAtk   float64 `json:"flee_buff_atk"`
	FleeBuffSpeed float64 `json:"flee_buff_speed"`
	// PartyExtraFrom / PartyOrders：人数缩放（原服「满队遇敌更多」，用户已拍板补）。
	// 在场人数达到 PartyExtraFrom 后，每多一人追加一个复制体，站位取 PartyOrders。
	PartyExtraFrom int32   `json:"party_extra_from"`
	PartyOrders    []int32 `json:"party_orders"`

	// —— 冰冻岐山（sj_bdqs）机制 ——
	// Object 场景物件型敌方（营前火堆）：可被攻击、不计入击杀；必须同时配
	// surrender（友军清空后发 83 逃跑），否则这场永远收不掉。
	Object bool `json:"object"`
	// PurgeOnHit 被伤害命中时解全队封印（cannot_act）并按比例回血，每回合一次。
	PurgeOnHit bool `json:"purge_on_hit"`
	// PurgeHealRatio 解封回血比例（自身 max_hp 口径，0 = 默认 6%）。
	PurgeHealRatio float64 `json:"purge_heal_ratio"`
	// PurgeBubble 解封喊话（389，火堆自己喊）。
	PurgeBubble string `json:"purge_bubble"`

	// HatchTurns 定时孵化（冰冻岐山蛛卵）：>0 时从第 HatchTurns 回合起，每逢
	// HatchTurns 的整数倍回合，本单位「孵出」HatchUnits 并自行退场。
	// 零值 = 不孵化（普通编成行为完全不变）。
	HatchTurns int32 `json:"hatch_turns"`
	// HatchUnits 孵化出的单位编成（沿用 split 的结构：name/shape/hp/order/skill）。
	// 顺序即入场顺序；站位由数据给定，校验期拦下 7-36 之外的 order。
	HatchUnits []ShajieFlowSplitUnit `json:"hatch_units"`
	// HatchLimit 场上同类孵化物上限（按 HatchUnits[0].Name 计数，0 = 不限）。
	// 冰冻岐山口径是 12：卵再多也不会把屏铺满。
	HatchLimit int32 `json:"hatch_limit"`
	// HatchBubble 孵化喊话（389，卵自己喊）。
	HatchBubble string `json:"hatch_bubble"`
}

// ShajieFlowSoul 是一场 BOSS 战的「魂能」配置（临潼关噬魂魔）。
//
// 口径（2026-12-14 用户拍板）：初始 Start 层（困难/神话 StartByDifficulty 覆盖），
// 每只配 soul_on_death 的魂魄阵亡 +PerKill，另每 PerTurns 回合 +1，上限 Max。
// 服务端实现是**攻击加成**：BOSS 攻击 ×(1+AtkPerStack×层数)，等价于「魂越多、
// 灵魂冲击越疼」；面板 {k} 直接显示当前层数。
// 气血跌到 FeastHPRatio 时吞掉全部魂能，每层回 FeastHealPerStack 的最大气血（一次）。
type ShajieFlowSoul struct {
	Start             int32            `json:"start"`
	StartByDifficulty map[string]int32 `json:"start_by_difficulty"`
	PerKill           int32            `json:"per_kill"`
	PerTurns          int32            `json:"per_turns"`
	Max               int32            `json:"max"`
	AtkPerStack       float64          `json:"atk_per_stack"`
	FeastHPRatio      float64          `json:"feast_hp_ratio"`
	FeastHealPerStack float64          `json:"feast_heal_per_stack"`
}

// ShajieFlowDrain 是保护单位每回合流失配置（心防）。
//   - base / by_difficulty：流失值，缺该难度键回退 base；
//   - unit：指定受影响的保护单位名（空 = 本场全部 protected 单位一起流失）。
type ShajieFlowDrain struct {
	Base         int32            `json:"base"`
	ByDifficulty map[string]int32 `json:"by_difficulty"`
	Unit         string           `json:"unit"`
}

// ShajieFlowDevour 是 BOSS 吞噬己方单位配置。
//   - every_turns：每 N 回合吞一只（0 = 不触发）；
//   - target：被吞单位的名字（按名字找，避免依赖站位 order）；
//   - heal_pct / atk_pct：吞噬后回 MaxHP*heal_pct、攻击提升 atk_pct（比例）。
type ShajieFlowDevour struct {
	EveryTurns int32   `json:"every_turns"`
	Target     string  `json:"target"`
	HealPct    float64 `json:"heal_pct"`
	AtkPct     float64 `json:"atk_pct"`
}

// ShajieFlowBubble 是血量阈值喊话档：Pct 为血条百分比（(0,1]），跌破即喊一次。
type ShajieFlowBubble struct {
	Pct  float64 `json:"pct"`
	Text string  `json:"text"`
}

// ShajieFlowAura 是器魂给 BOSS 的增益。
//   - stat = atk / def / speed：按比例提升 BOSS 对应属性；
//   - stat = heal：每回合为 BOSS 回复固定气血。
type ShajieFlowAura struct {
	Stat  string  `json:"stat"`
	Value float64 `json:"value"`
	// ByDifficulty 按难度覆盖 Value（冰冻岐山尸巫：普通 3%、神话 5% 的
	// BOSS 气血上限，换算成绝对值后不能用同一个 value）。缺该难度键回退 Value。
	ByDifficulty map[string]float64 `json:"by_difficulty"`
}

// ShajieFlowAlly 是玩家侧 NPC 助战（哪吒）：每回合固定伤害，不可操作。
type ShajieFlowAlly struct {
	Name   string `json:"name"`
	Shape  int32  `json:"shape"`
	Damage int32  `json:"damage"`
}

// ShajieFlowPhase 是 BOSS 战的分阶段配置：BOSS 气血降到 hp_ratio 及以下时触发。
type ShajieFlowPhase struct {
	HPRatio   float64              `json:"hp_ratio"`
	Spawn     []ShajieFlowUnit     `json:"spawn"`
	Transform *ShajieFlowTransform `json:"transform"`
	Ally      *ShajieFlowAlly      `json:"ally"`
	// Bubble 阶段切换喊话（BOSS 头顶）：宣布这一阶段战场发生了什么。
	Bubble string `json:"bubble"`
	// Skills 阶段切技能组：非空时 BOSS 本阶段改用这组技能（P2 换横扫+无为、
	// P3 换凌梦）。空 = 沿用开战技能组。
	Skills []string `json:"skills"`
}

// ShajieFlowFight 是一场副本战斗的敌方编成，按任务 id 索引（BOSS 节点与
// action=fight 的实体战斗都可用）。
type ShajieFlowFight struct {
	Quest string           `json:"quest"`
	Units []ShajieFlowUnit `json:"units"`
	// WinMode：胜利口径。"" = 敌方全灭；"boss" = 主怪死亡即胜，其余逃跑。
	WinMode string `json:"win_mode"`
	// Drops：战斗胜利后按人各发一份。
	Drops []ShajieFlowGrant `json:"drops"`
	// Phases：按 BOSS 血量比例触发的阶段。
	Phases []ShajieFlowPhase `json:"phases"`
	// PanelDesc 战斗内任务追踪面板模板（649 rpc_client_group_update_task_desc）：
	// 支持 {p} = BOSS 当前血量百分比、{k} = 存活器魂数。空 = 不推送面板。
	// 客户端只有一段文本 + 一个 state 整数，不做多行排版，控制在 28 字内。
	PanelDesc string `json:"panel_desc"`
	// AllyDamage：阶段 3 的哪吒每回合助战伤害（由 phases[].ally 汇总到战斗实例）。
	AllyDamage int32 `json:"-"`
	// ArrowDamage：复活事件触发的雷箭伤害（临潼关雷震子「汝儿确实蛮有能耐」）。
	// 任一配了 revive_turns 的敌方单位复活时，射一箭打到存活 BOSS 身上。
	ArrowDamage int32 `json:"arrow_damage"`
}

// ShajieFlowCopy 是一个副本的完整阶段流程。
type ShajieFlowCopy struct {
	Name    string             `json:"name"`
	Source  string             `json:"source"`
	Nodes   []ShajieFlowNode   `json:"nodes"`
	Fights  []ShajieFlowFight  `json:"fights"`
	Portals []ShajieFlowPortal `json:"portals"`
	// StrictOrder：BOSS 必须先推进到自己的 boss 节点才可挑战。
	// 东海这类「BOSS 之间还有大量玩法节点」的副本必须开启，否则玩家点后一个
	// BOSS 会跳过中间节点；午门法场保持默认 false（保留旧的兜底补齐行为）。
	StrictOrder bool `json:"strict_order"`
}

// ShajieFlowDataFile 是 shajie_flow_data.json 的顶层结构。
type ShajieFlowDataFile struct {
	Meta struct {
		Source string `json:"source"`
		Note   string `json:"note"`
		Count  int    `json:"count"`
	} `json:"meta"`
	Copies []*ShajieFlowCopy `json:"copies"`

	byName map[string]*ShajieFlowCopy
}

// LoadShajieFlowData 从 embed 加载阶段流程配置。
func LoadShajieFlowData() (*ShajieFlowDataFile, error) {
	return LoadShajieFlowDataFromFS(assets.EmbedAll)
}

// LoadShajieFlowDataFromFS 从给定 FS 加载（测试可注入内存 FS）。
func LoadShajieFlowDataFromFS(fsys fs.FS) (*ShajieFlowDataFile, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/shajie_flow_data.json")
	if err != nil {
		return nil, fmt.Errorf("读 shajie_flow_data.json: %w", err)
	}
	var d ShajieFlowDataFile
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 shajie_flow_data.json: %w", err)
	}
	d.byName = make(map[string]*ShajieFlowCopy, len(d.Copies))
	for _, c := range d.Copies {
		if c == nil || c.Name == "" {
			continue
		}
		if err := validateShajieFlowCopy(c); err != nil {
			return nil, fmt.Errorf("shajie_flow_data.json 副本 %q: %w", c.Name, err)
		}
		d.byName[c.Name] = c
	}
	return &d, nil
}
