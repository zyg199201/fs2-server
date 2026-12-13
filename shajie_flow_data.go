package fs2server

import (
	"encoding/json"
	"fmt"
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
	// SplitBoomRatio 死亡爆炸：对全体参战玩家各扣 MaxHP*ratio（原服 10%）。
	// (0,1]；0 = 不爆炸。
	SplitBoomRatio float64 `json:"split_boom_ratio"`
	// Split 死亡分裂出的新单位列表（40 即时添加战士）。空 = 不分裂。
	Split []ShajieFlowSplitUnit `json:"split"`
	// Invincible 无敌（白眼娘，用户 2026-12-05 拍板）：全程不吃任何伤害，
	// 不计入「必须击杀」；玩家清完全部分裂小怪后由 surrender 逃跑判胜。
	Invincible bool `json:"invincible"`
	// Difficulties：只在这些难度出现（器魂数量差异）。空 = 全难度。
	Difficulties []string `json:"difficulties"`
	// Aura：存活时给 BOSS 的增益（器魂）。
	Aura   *ShajieFlowAura `json:"aura"`
	Atk    int32           `json:"atk"`    // 普攻/法强基准（0 = fightEnemyATK）
	Def    int32           `json:"def"`    // 物理减伤（0 = 不减伤）
	Speed  int32           `json:"speed"`  // 出手顺序覆盖（0 = 沿用 Order）
	Grade  int32           `json:"grade"`  // iGrade 口径（0 = 60）
	Skills []string        `json:"skills"` // 技能 id 列表（空 = 用 Skill 单技能）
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
	DeathBubble string            `json:"death_bubble"`
	HPBubble    []ShajieFlowBubble `json:"hp_bubble"`
	// RallyBubble 同伴阵亡喊话：本单位存活时，任一**其他**敌方单位阵亡则喊一次
	// （李艮「少了半边翅膀，也要拖你们下水！」/ 敖丙「……护我之物，竟碎了。」）。
	// 全场只喊一次——那是「第一次被拆」的反馈，重复喊就成了碎碎念。
	RallyBubble string `json:"rally_bubble"`
	// SupportOnly 只挂增益、不出手（器魂口径）：存活即通过 aura 强化 BOSS，
	// 自身不施放任何技能也不普攻。原版它们不是打手，是柱子。
	SupportOnly bool `json:"support_only"`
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
	return LoadShajieFlowDataFromFS(embedAll)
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

// validateShajieFlowCopy 在启动期拦下脏配置：节点缺 quest、kind 非法、
// interact_all 没有实体、reach 没有区域、实体 action 非法或 key 重复。
func validateShajieFlowCopy(c *ShajieFlowCopy) error {
	seen := map[string]bool{}
	for i, n := range c.Nodes {
		if n.Quest == "" {
			return fmt.Errorf("第 %d 个节点缺 quest", i+1)
		}
		if seen[n.Quest] {
			return fmt.Errorf("任务 %q 在同一副本重复出现", n.Quest)
		}
		seen[n.Quest] = true
		switch n.Kind {
		case ShajieNodeInteractAll:
			if len(n.Entities) == 0 {
				return fmt.Errorf("任务 %q 是 interact_all 但没有实体", n.Quest)
			}
			if len(n.Entities) > ShajieStageGroupMaxCount {
				return fmt.Errorf("任务 %q 实体数 %d 超过动态实体 id 段上限 %d", n.Quest, len(n.Entities), ShajieStageGroupMaxCount)
			}
			keys := map[string]bool{}
			hasDrive := false
			for _, e := range n.Entities {
				if e.Key == "" || e.Name == "" {
					return fmt.Errorf("任务 %q 有实体缺 key/name", n.Quest)
				}
				if keys[e.Key] {
					return fmt.Errorf("任务 %q 实体 key %q 重复", n.Quest, e.Key)
				}
				keys[e.Key] = true
				switch e.Action {
				case ShajieEntityTalk, ShajieEntityFight, ShajieEntityKill, ShajieEntityDrive, ShajieEntityTeleport:
				default:
					return fmt.Errorf("任务 %q 实体 %q 的 action=%q 非法", n.Quest, e.Key, e.Action)
				}
				// 传送阵必须有落点，否则点了没反应（玩家永远上不了城楼）。
				if e.Action == ShajieEntityTeleport {
					if e.TeleportTo == nil {
						return fmt.Errorf("任务 %q 实体 %q 是 teleport 但缺 teleport_to 落点", n.Quest, e.Key)
					}
					if e.TeleportTo.X < 0 || e.TeleportTo.X > 999 || e.TeleportTo.Y < 0 || e.TeleportTo.Y > 999 {
						return fmt.Errorf("任务 %q 实体 %q 的 teleport_to 坐标越界 (%d,%d)",
							n.Quest, e.Key, e.TeleportTo.X, e.TeleportTo.Y)
					}
				}
				if e.Action == ShajieEntityDrive {
					hasDrive = true
					if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
						return fmt.Errorf("任务 %q 实体 %q 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
					}
				}
			}
			// 驱赶必须先乔装（§5.5）：没有乔装配置的 drive 节点永远推不动，直接拦下。
			if hasDrive {
				if n.Disguise == nil || n.Disguise.Icon == 0 {
					return fmt.Errorf("任务 %q 含 drive 实体但缺 disguise 乔装配置（玩家永远赶不走官兵）", n.Quest)
				}
				if n.Zone == nil || n.Zone.Radius <= 0 {
					return fmt.Errorf("任务 %q 含 drive 实体但缺 zone 监斩区配置", n.Quest)
				}
				for _, e := range n.Entities {
					if e.Action != ShajieEntityDrive {
						continue
					}
					if !n.Zone.Contains(e.X, e.Y) {
						return fmt.Errorf("任务 %q 实体 %q (%d,%d) 不在监斩区 %q 内", n.Quest, e.Key, e.X, e.Y, n.Zone.Name)
					}
				}
			}
		case ShajieNodeReach:
			if n.Area == nil || n.Area.Radius <= 0 {
				return fmt.Errorf("任务 %q 是 reach 但缺区域或半径", n.Quest)
			}
			// reach 节点可以挂传送阵实体（通路，非完成条件）；其它 action 无意义，
			// 因为 reach 节点没有「处理完所有实体」这条完成路径。
			for _, e := range n.Entities {
				if e.Key == "" || e.Name == "" {
					return fmt.Errorf("任务 %q 有实体缺 key/name", n.Quest)
				}
				if e.Action != ShajieEntityTeleport {
					return fmt.Errorf("任务 %q 是 reach，其实体 %q 的 action=%q 只能为 teleport",
						n.Quest, e.Key, e.Action)
				}
				if e.TeleportTo == nil {
					return fmt.Errorf("任务 %q 实体 %q 是 teleport 但缺 teleport_to 落点", n.Quest, e.Key)
				}
				if e.TeleportTo.X < 0 || e.TeleportTo.X > 999 || e.TeleportTo.Y < 0 || e.TeleportTo.Y > 999 {
					return fmt.Errorf("任务 %q 实体 %q 的 teleport_to 坐标越界 (%d,%d)",
						n.Quest, e.Key, e.TeleportTo.X, e.TeleportTo.Y)
				}
			}
		case ShajieNodeItemUse:
			if err := validateShajieItemUse(n); err != nil {
				return err
			}
		case ShajieNodeBoss, ShajieNodeAuto:
		default:
			return fmt.Errorf("任务 %q 的 kind=%q 非法", n.Quest, n.Kind)
		}
		if n.Disguise != nil && n.Disguise.Icon == 0 {
			return fmt.Errorf("任务 %q 的 disguise 缺 icon", n.Quest)
		}
		if n.DefendWinTurns < 0 || n.GuardTimeoutSec < 0 {
			return fmt.Errorf("任务 %q 的 defend_win_turns/guard_timeout_sec 不能为负", n.Quest)
		}
		if n.GuardTimeoutSec > 0 && n.GuardFight == "" {
			return fmt.Errorf("任务 %q 配了 guard_timeout_sec 但缺 guard_fight 编成 key", n.Quest)
		}
		if err := validateShajieFlowPatrols(n); err != nil {
			return fmt.Errorf("任务 %q: %w", n.Quest, err)
		}
	}
	seenFight := map[string]bool{}
	for _, f := range c.Fights {
		if f.Quest == "" {
			return fmt.Errorf("战斗编成缺 quest")
		}
		if seenFight[f.Quest] {
			return fmt.Errorf("任务 %q 的战斗编成重复", f.Quest)
		}
		seenFight[f.Quest] = true
		if err := validateShajieFlowFight(f); err != nil {
			return fmt.Errorf("任务 %q 的战斗编成: %w", f.Quest, err)
		}
	}
	// guard_fight 引用存在性：超时守卫战指向不存在的编成会在超时瞬间打不出战斗。
	for _, n := range c.Nodes {
		if n.GuardTimeoutSec > 0 && !seenFight[n.GuardFight] {
			return fmt.Errorf("任务 %q 的 guard_fight=%q 无对应编成", n.Quest, n.GuardFight)
		}
	}
	// 坐标传送点（城门上下）：缺区域/落点会让玩家走到死点；unlock_after 必须是
	// 本副本的任务 id，否则永远不解锁（传送阵永远不生效）。
	for _, p := range c.Portals {
		if p.Name == "" {
			return fmt.Errorf("传送点缺 name")
		}
		if p.From == nil || p.From.Radius <= 0 {
			return fmt.Errorf("传送点 %q 缺触发区域或半径", p.Name)
		}
		if p.From.X < 0 || p.From.X > 999 || p.From.Y < 0 || p.From.Y > 999 {
			return fmt.Errorf("传送点 %q 的触发区域坐标越界 (%d,%d)", p.Name, p.From.X, p.From.Y)
		}
		if p.To == nil {
			return fmt.Errorf("传送点 %q 缺落点", p.Name)
		}
		if p.To.X < 0 || p.To.X > 999 || p.To.Y < 0 || p.To.Y > 999 {
			return fmt.Errorf("传送点 %q 的落点坐标越界 (%d,%d)", p.Name, p.To.X, p.To.Y)
		}
		if p.UnlockAfter != "" && !seen[p.UnlockAfter] {
			return fmt.Errorf("传送点 %q 的 unlock_after=%q 不是本副本的任务 id", p.Name, p.UnlockAfter)
		}
		if p.StaySec < 0 {
			return fmt.Errorf("传送点 %q 的 stay_sec 不能为负 (%d)", p.Name, p.StaySec)
		}
	}
	return nil
}

// validateShajieItemUse 校验 item_use 节点配置。
//
// 拦下的都是「玩家会卡在节点里出不来」或「判定会误命中」的脏配置：
//   - 缺道具配置 / 缺作用点 / 容差非正 → 383 永远无法推进；
//   - 同节点内作用点间隔 < 2×tolerance → 就近匹配歧义，会挖错点；
//   - 坐标越界 → 玩家永远走不到；
//   - 作用点 key 重复 → 计数错乱。
func validateShajieItemUse(n ShajieFlowNode) error {
	iu := n.ItemUse
	if iu == nil {
		return fmt.Errorf("任务 %q 是 item_use 但缺 item_use 配置", n.Quest)
	}
	if len(iu.Tools) == 0 {
		return fmt.Errorf("任务 %q 是 item_use 但没有道具组", n.Quest)
	}
	if iu.Count < 0 {
		return fmt.Errorf("任务 %q 的 item_use count 为负 (%d)", n.Quest, iu.Count)
	}
	// 作用点间隔只在**同一道具组内**校验：383 就近匹配是按工具组各自的作用点算的
	// （nearestPendingTarget 只看该工具的 targets），跨工具组之间不会误命中。
	seenKey := map[string]bool{}
	for _, t := range iu.Tools {
		if t.Item == "" {
			return fmt.Errorf("任务 %q 有工具缺 item 类型串", n.Quest)
		}
		if t.Tolerance <= 0 {
			return fmt.Errorf("任务 %q 工具 %q 的 tolerance 必须为正 (=%d)", n.Quest, t.Item, t.Tolerance)
		}
		if len(t.Targets) == 0 {
			return fmt.Errorf("任务 %q 工具 %q 没有作用点", n.Quest, t.Item)
		}
		switch t.OnUse {
		case "", "pearl", "bud", "drive":
		default:
			return fmt.Errorf("任务 %q 工具 %q 的 on_use=%q 非法", n.Quest, t.Item, t.OnUse)
		}
		for _, tg := range t.Targets {
			if tg.Key == "" {
				return fmt.Errorf("任务 %q 工具 %q 有作用点缺 key", n.Quest, t.Item)
			}
			if seenKey[tg.Key] {
				return fmt.Errorf("任务 %q 作用点 key %q 重复", n.Quest, tg.Key)
			}
			seenKey[tg.Key] = true
			if tg.X < 0 || tg.X > 999 || tg.Y < 0 || tg.Y > 999 {
				return fmt.Errorf("任务 %q 作用点 %q 坐标越界 (%d,%d)", n.Quest, tg.Key, tg.X, tg.Y)
			}
			switch tg.Grade {
			case "", ShajieTargetBig, ShajieTargetSmall:
			default:
				return fmt.Errorf("任务 %q 作用点 %q 的 grade=%q 非法", n.Quest, tg.Key, tg.Grade)
			}
		}
		// 就近匹配的歧义防线：同一工具组内任意两点间隔 ≥ 2×tolerance。
		for i := 0; i < len(t.Targets); i++ {
			for j := i + 1; j < len(t.Targets); j++ {
				a, b := t.Targets[i], t.Targets[j]
				d := maxInt32(absInt32(a.X-b.X), absInt32(a.Y-b.Y))
				need := 2 * t.Tolerance
				if d < need {
					return fmt.Errorf("任务 %q 作用点 %q 与 %q 间隔 %d 格 < %d（就近匹配会歧义）",
						n.Quest, a.Key, b.Key, d, need)
				}
			}
		}
	}
	if iu.Entry != nil {
		// Auto 入口是坐标触发，不生成实体，不需要 icon。
		if iu.Entry.Key == "" || (!iu.Entry.Auto && iu.Entry.Icon == 0) {
			return fmt.Errorf("任务 %q 的 item_use entry 缺 key 或 icon", n.Quest)
		}
		if iu.Entry.X < 0 || iu.Entry.X > 999 || iu.Entry.Y < 0 || iu.Entry.Y > 999 {
			return fmt.Errorf("任务 %q 的 item_use entry 坐标越界 (%d,%d)", n.Quest, iu.Entry.X, iu.Entry.Y)
		}
		for _, g := range iu.Entry.Grants {
			if g.Item == "" || g.Amount <= 0 {
				return fmt.Errorf("任务 %q 的 entry 发放非法 (%q×%d)", n.Quest, g.Item, g.Amount)
			}
		}
	}
	if iu.Exit != nil {
		if iu.Exit.Key == "" || iu.Exit.Icon == 0 {
			return fmt.Errorf("任务 %q 的 item_use exit 缺 key 或 icon", n.Quest)
		}
		if iu.Exit.X < 0 || iu.Exit.X > 999 || iu.Exit.Y < 0 || iu.Exit.Y > 999 {
			return fmt.Errorf("任务 %q 的 item_use exit 坐标越界 (%d,%d)", n.Quest, iu.Exit.X, iu.Exit.Y)
		}
	}
	for _, r := range iu.Repairers {
		if r.Key == "" || r.IntervalSec <= 0 {
			return fmt.Errorf("任务 %q 有修复者缺 key/interval_sec", n.Quest)
		}
		if r.X < 0 || r.X > 999 || r.Y < 0 || r.Y > 999 {
			return fmt.Errorf("任务 %q 修复者 %q 坐标越界 (%d,%d)", n.Quest, r.Key, r.X, r.Y)
		}
		if !hasToolItem(iu.Tools, r.TargetTool) {
			return fmt.Errorf("任务 %q 修复者 %q 的 target_tool=%q 不存在", n.Quest, r.Key, r.TargetTool)
		}
		if r.DisabledBy != "" && !seenKey[r.DisabledBy] {
			return fmt.Errorf("任务 %q 修复者 %q 的 disabled_by=%q 不是作用点 key", n.Quest, r.Key, r.DisabledBy)
		}
	}
	if iu.Countdown != nil {
		c := iu.Countdown
		if c.Sec <= 0 {
			return fmt.Errorf("任务 %q 的 countdown.sec 必须为正", n.Quest)
		}
		if c.Hostile.Name == "" || c.Hostile.Icon == 0 {
			return fmt.Errorf("任务 %q 的 countdown.hostile 缺 name/icon", n.Quest)
		}
	}
	if iu.RewardEntity != nil {
		e := iu.RewardEntity
		if e.Key == "" || e.Name == "" || e.Icon == 0 {
			return fmt.Errorf("任务 %q 的 reward_entity 缺 key/name/icon", n.Quest)
		}
		if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
			return fmt.Errorf("任务 %q 的 reward_entity 坐标越界 (%d,%d)", n.Quest, e.X, e.Y)
		}
		for _, g := range e.Grants {
			if g.Item == "" || g.Amount <= 0 {
				return fmt.Errorf("任务 %q 的 reward_entity 发放非法 (%q×%d)", n.Quest, g.Item, g.Amount)
			}
		}
	}
	for _, h := range iu.Hazards {
		if h.Key == "" {
			return fmt.Errorf("任务 %q 有危险区缺 key", n.Quest)
		}
		if h.Radius <= 0 {
			return fmt.Errorf("任务 %q 危险区 %q 的 radius 必须为正", n.Quest, h.Key)
		}
		if h.X < 0 || h.X > 999 || h.Y < 0 || h.Y > 999 {
			return fmt.Errorf("任务 %q 危险区 %q 坐标越界 (%d,%d)", n.Quest, h.Key, h.X, h.Y)
		}
	}
	for _, g := range iu.CompleteGrants {
		if g.Item == "" {
			return fmt.Errorf("任务 %q 有完成发放缺 item 类型串", n.Quest)
		}
		if g.Amount <= 0 {
			return fmt.Errorf("任务 %q 完成发放 %q 的 amount 必须为正 (=%d)", n.Quest, g.Item, g.Amount)
		}
	}
	for _, e := range iu.CompleteSpawn {
		if e.Key == "" || e.Name == "" {
			return fmt.Errorf("任务 %q 有完成刷出实体缺 key/name", n.Quest)
		}
		if e.Icon == 0 {
			return fmt.Errorf("任务 %q 完成刷出实体 %q 缺 icon", n.Quest, e.Key)
		}
		if e.X < 0 || e.X > 999 || e.Y < 0 || e.Y > 999 {
			return fmt.Errorf("任务 %q 完成刷出实体 %q 坐标越界 (%d,%d)", n.Quest, e.Key, e.X, e.Y)
		}
	}
	return nil
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// hasToolItem 判断工具组里是否存在指定道具类型。
func hasToolItem(tools []ShajieFlowTool, item string) bool {
	if item == "" {
		return false
	}
	for _, t := range tools {
		if t.Item == item {
			return true
		}
	}
	return false
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// validateShajieFlowPatrols 在启动期拦下脏巡逻配置：key 重复、缺路径/视野/速度、
// 路径点或工匠坐标越界、工匠缺修复时长。
func validateShajieFlowPatrols(n ShajieFlowNode) error {
	if len(n.Patrols) > ShajieStageGroupMaxCount {
		return fmt.Errorf("巡逻实体数 %d 超过动态实体 id 段上限 %d", len(n.Patrols), ShajieStageGroupMaxCount)
	}
	keys := map[string]bool{}
	for _, p := range n.Patrols {
		if p.Key == "" || p.Name == "" || p.Icon == 0 {
			return fmt.Errorf("巡逻实体缺 key/name/icon")
		}
		if keys[p.Key] {
			return fmt.Errorf("巡逻实体 key %q 重复", p.Key)
		}
		keys[p.Key] = true
		if p.Vision <= 0 || p.Speed <= 0 {
			return fmt.Errorf("巡逻实体 %q 的 vision/speed 必须为正", p.Key)
		}
		if len(p.Path) < 2 {
			return fmt.Errorf("巡逻实体 %q 的 path 至少要两个点", p.Key)
		}
		for _, pt := range p.Path {
			if pt.X < 0 || pt.X > 999 || pt.Y < 0 || pt.Y > 999 {
				return fmt.Errorf("巡逻实体 %q 的路径点越界 (%d,%d)", p.Key, pt.X, pt.Y)
			}
		}
		if p.Repairer == nil {
			continue
		}
		r := p.Repairer
		if r.Key == "" || r.Name == "" || r.Icon == 0 || r.RepairSec <= 0 {
			return fmt.Errorf("巡逻实体 %q 的工匠缺 key/name/icon/repair_sec", p.Key)
		}
		if r.X < 0 || r.X > 999 || r.Y < 0 || r.Y > 999 {
			return fmt.Errorf("巡逻实体 %q 的工匠坐标越界 (%d,%d)", p.Key, r.X, r.Y)
		}
	}
	return nil
}

// Contains 判断格坐标是否落在区域内（切比雪夫距离，与 reach 区域判定同口径）。
func (z *ShajieFlowZone) Contains(x, y int32) bool {
	if z == nil || z.Radius <= 0 {
		return false
	}
	dx, dy := x-z.X, y-z.Y
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	return dx <= z.Radius && dy <= z.Radius
}

// validateShajieFlowFight 在启动期拦下脏编成：缺单位、单位字段缺失、站位重复、
// HP 口径多写/漏写、比例单位没有 boss 基准、整场没有可击杀的敌方单位。
// validateSplitUnits 递归校验死亡分裂编成（支持小宝 → 小小宝的嵌套）：
// 每个单位必须有 name/shape/hp，order 全局唯一（客户端按 order 定位战斗格），
// 爆炸比例在 [0,1]，嵌套不超过 3 层（防止数据写环）。
func validateSplitUnits(parent string, splits []ShajieFlowSplitUnit, orders map[int32]bool, depth int) error {
	if depth > 3 {
		return fmt.Errorf("单位 %q 的分裂嵌套超过 3 层", parent)
	}
	for j, sp := range splits {
		if sp.Name == "" || sp.Shape == 0 || sp.HP <= 0 {
			return fmt.Errorf("单位 %q 的第 %d 个分裂单位缺 name/shape/hp", parent, j+1)
		}
		if sp.Order <= 0 || orders[sp.Order] {
			return fmt.Errorf("单位 %q 的分裂单位 %q order=%d 非法或与编成重复", parent, sp.Name, sp.Order)
		}
		orders[sp.Order] = true
		if sp.SplitBoomRatio < 0 || sp.SplitBoomRatio > 1 {
			return fmt.Errorf("分裂单位 %q 的 split_boom_ratio=%v 必须在 [0,1] 内", sp.Name, sp.SplitBoomRatio)
		}
		if err := validateSplitUnits(sp.Name, sp.Split, orders, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateShajieFlowFight(f ShajieFlowFight) error {
	if len(f.Units) == 0 {
		return fmt.Errorf("没有单位")
	}
	var seen []ShajieFlowUnit
	hasBoss, hasEnemy := false, false
	for i, u := range f.Units {
		if u.Name == "" || u.Shape == 0 {
			return fmt.Errorf("第 %d 个单位缺 name/shape", i+1)
		}
		if u.Order <= 0 {
			return fmt.Errorf("单位 %q 的 order=%d 非法", u.Name, u.Order)
		}
		// 站位号只需在「会同时出现」的单位间唯一：同一副本不同难度的器魂
		// 配置可以复用同一站位（它们不会同时上场）。
		for _, p := range seen {
			if p.Order == u.Order && difficultySetsOverlap(u.Difficulties, p.Difficulties) {
				return fmt.Errorf("单位 %q 的 order=%d 与 %q 重复（同难度会同时出现）", u.Name, u.Order, p.Name)
			}
		}
		seen = append(seen, u)
		switch u.Role {
		case ShajieUnitEnemy, ShajieUnitProtected:
		default:
			return fmt.Errorf("单位 %q 的 role=%q 非法", u.Name, u.Role)
		}
		if u.Role == ShajieUnitEnemy {
			hasEnemy = true
		}
		if u.Boss {
			hasBoss = true
		}
		src := 0
		if u.HP > 0 {
			src++
		}
		if len(u.HPByDifficulty) > 0 {
			src++
		}
		if u.HPRatioOfBoss > 0 {
			src++
		}
		if src != 1 {
			return fmt.Errorf("单位 %q 的 HP 口径必须恰好写一种（hp / hp_by_difficulty / hp_ratio_of_boss），实得 %d 种", u.Name, src)
		}
		if u.HPRatioOfBoss > 0 && u.Boss {
			return fmt.Errorf("单位 %q 不能既是 boss 又是按 boss 比例", u.Name)
		}
		if t := u.Transform; t != nil {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 transform 只能配在可击杀的敌方单位上", u.Name)
			}
			if t.ResID <= 0 {
				return fmt.Errorf("单位 %q 的 transform 缺 res_id", u.Name)
			}
			if t.HPRatio <= 0 || t.HPRatio > 1 {
				return fmt.Errorf("单位 %q 的 transform.hp_ratio=%v 必须在 (0,1] 内", u.Name, t.HPRatio)
			}
		}
		if u.Surrender {
			if u.Role != ShajieUnitEnemy {
				return fmt.Errorf("单位 %q 的 surrender 只能配在敌方单位上", u.Name)
			}
		}
		if u.SplitBoomRatio < 0 || u.SplitBoomRatio > 1 {
			return fmt.Errorf("单位 %q 的 split_boom_ratio=%v 必须在 [0,1] 内", u.Name, u.SplitBoomRatio)
		}
		if u.Invincible && u.Role != ShajieUnitEnemy {
			return fmt.Errorf("单位 %q 的 invincible 只能配在敌方单位上", u.Name)
		}
		if err := validateSplitUnits(u.Name, u.Split, map[int32]bool{}, 1); err != nil {
			return err
		}
	}
	// 阶段增援会与主编成同时上场：站位同样不能撞，否则后入场的单位会顶掉别人，
	// 客户端看到的是「增援来了但少了一个」，成就判定也会失真。
	phaseSeen := seen
	for pi, ph := range f.Phases {
		if ph.HPRatio <= 0 || ph.HPRatio >= 1 {
			return fmt.Errorf("阶段 %d 的 hp_ratio=%v 必须在 (0,1) 内", pi+1, ph.HPRatio)
		}
		for i, u := range ph.Spawn {
			if u.Name == "" || u.Shape == 0 {
				return fmt.Errorf("阶段 %d 第 %d 个增援缺 name/shape", pi+1, i+1)
			}
			if u.Order < 7 || u.Order > 36 {
				return fmt.Errorf("阶段 %d 增援 %q 的 order=%d 越界（有效段 7-36）", pi+1, u.Name, u.Order)
			}
			for _, p := range phaseSeen {
				if p.Order == u.Order && difficultySetsOverlap(u.Difficulties, p.Difficulties) {
					return fmt.Errorf("阶段 %d 增援 %q 的 order=%d 与 %q 重复（同难度会同时上场）", pi+1, u.Name, u.Order, p.Name)
				}
			}
			phaseSeen = append(phaseSeen, u)
			src := 0
			if u.HP > 0 {
				src++
			}
			if len(u.HPByDifficulty) > 0 {
				src++
			}
			if u.HPRatioOfBoss > 0 {
				src++
			}
			if src != 1 {
				return fmt.Errorf("阶段 %d 增援 %q 的 HP 口径必须恰好写一种，实得 %d 种", pi+1, u.Name, src)
			}
			if u.HPRatioOfBoss > 0 && !hasBoss {
				return fmt.Errorf("阶段 %d 增援 %q 按 boss 比例取 HP，但本场没有 boss 单位", pi+1, u.Name)
			}
		}
	}
	if !hasEnemy {
		return fmt.Errorf("整场没有可击杀的敌方单位（玩家永远打不赢）")
	}
	for _, u := range f.Units {
		if u.HPRatioOfBoss > 0 && !hasBoss {
			return fmt.Errorf("单位 %q 按 boss 比例取 HP，但本场没有 boss 单位", u.Name)
		}
	}
	// 服输型主怪至多一只：两只要求击杀的判定会互相矛盾（都不要求击杀→谁全灭
	// 触发谁？语义不清）。
	surrenders := 0
	for _, u := range f.Units {
		if u.Surrender {
			surrenders++
		}
	}
	if surrenders > 1 {
		return fmt.Errorf("服输型（surrender）主怪至多一只，实得 %d 只", surrenders)
	}
	return nil
}

// difficultySetsOverlap 判断两个单位的难度集合是否有交集；空集合 = 全难度。
func difficultySetsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// Copy 按副本名取阶段流程；无数据返回 nil（不臆造）。
func (d *ShajieFlowDataFile) Copy(name string) *ShajieFlowCopy {
	if d == nil {
		return nil
	}
	return d.byName[name]
}

// Portals 按副本名取坐标传送点；无配置返回 nil（不影响正常流程）。
func (d *ShajieFlowDataFile) Portals(name string) []ShajieFlowPortal {
	c := d.Copy(name)
	if c == nil {
		return nil
	}
	return c.Portals
}

// Node 按副本名 + 任务 id 取节点配置与下标；找不到返回 (零值, -1, false)。
func (d *ShajieFlowDataFile) Node(name, questID string) (ShajieFlowNode, int, bool) {
	c := d.Copy(name)
	if c == nil || questID == "" {
		return ShajieFlowNode{}, -1, false
	}
	for i, n := range c.Nodes {
		if n.Quest == questID {
			return n, i, true
		}
	}
	return ShajieFlowNode{}, -1, false
}

// EntityByKey 按 key 取节点内实体与下标。
func (n ShajieFlowNode) EntityByKey(key string) (ShajieFlowEntity, int, bool) {
	for i, e := range n.Entities {
		if e.Key == key {
			return e, i, true
		}
	}
	return ShajieFlowEntity{}, -1, false
}

// PatrolByKey 按 key 取节点内巡逻实体与下标。
func (n ShajieFlowNode) PatrolByKey(key string) (ShajieFlowPatrol, int, bool) {
	for i, p := range n.Patrols {
		if p.Key == key {
			return p, i, true
		}
	}
	return ShajieFlowPatrol{}, -1, false
}

// Fight 按副本名 + 任务 id 取战斗编成；无配置返回 ok=false（调用方回退通用模板，
// 不臆造编成）。
func (d *ShajieFlowDataFile) Fight(name, questID string) (ShajieFlowFight, bool) {
	c := d.Copy(name)
	if c == nil || questID == "" {
		return ShajieFlowFight{}, false
	}
	for _, f := range c.Fights {
		if f.Quest == questID {
			return f, true
		}
	}
	return ShajieFlowFight{}, false
}

// UnitHP 解析某单位在指定难度下的 HP；口径见 ShajieFlowUnit。
// 难度缺配置或比例基准缺失时返回 ok=false，调用方不得用猜测值兜底。
func (f ShajieFlowFight) UnitHP(u ShajieFlowUnit, difficulty string) (int32, bool) {
	if len(u.HPByDifficulty) > 0 {
		hp, ok := u.HPByDifficulty[difficulty]
		if !ok || hp <= 0 {
			return 0, false
		}
		return hp, true
	}
	if u.HPRatioOfBoss > 0 {
		for _, b := range f.Units {
			if !b.Boss {
				continue
			}
			base, ok := f.UnitHP(b, difficulty)
			if !ok {
				return 0, false
			}
			hp := int32(float64(base) * u.HPRatioOfBoss)
			if hp < 1 {
				hp = 1
			}
			return hp, true
		}
		return 0, false
	}
	if u.HP > 0 {
		return u.HP, true
	}
	return 0, false
}
