// fly.go —— 飞行系统 6 条 C2S（789–794）与登录回放。
//
// S2C（rpc.cfg:3559-3577）：
//
//	784 rpc_client_fly_end        [targets:int32[], x:int32, y:int32]
//	785 rpc_client_fly_panel_info msg_panel_info_t{cur_tool:string, tools:[{type:string,time:int32}]}
//	786 rpc_client_fly_start      [target_infos:[{target:int32,aircraftid:int32}], speed:int32]
//	788 rpc_client_set_auto_fly   [flg:int32]
//
// C2S：
//
//	789 rpc_server_fly_end（玩家落地后客户端回报，与 793 同样回 784）
//	790 rpc_server_fly_panel_req（打开面板 → 785）
//	791 rpc_server_set_auto_fly(flg)（→ 788 回执）
//	792 rpc_server_set_fly_tool(cur_tool)（切换坐骑 → 落盘 + 785 刷新）
//	793 rpc_server_try_fly_end（→ 784 落地）
//	794 rpc_server_try_fly_start（→ 786 起飞，aircraftid 取配置 fly_tool_id）
//
// 客户端源码依据：_offline/exported/game/net/fly.lua.dec、
// scene/fly.lua.dec（do_flight 的 aircraft 参数是 info_fly_item.fly_tool_id，
// 由 fly_panel.lua.dec 的 char:set_aircraft(item_info.fly_tool_id) 实证）。
// 飞行器不进背包，拥有数据在 PlayerState.FlyTools；本模块不实现真元周期扣除。

package handlers

import (
	proto "fs2server/internal/protocol"
	worldcfg "fs2server/internal/world"
	"log"

	"fs2server"
)

const (
	fnClientFlyEnd       = "rpc_client_fly_end"
	fnClientFlyPanelInfo = "rpc_client_fly_panel_info"
	fnClientFlyStart     = "rpc_client_fly_start"
	fnClientSetAutoFly   = "rpc_client_set_auto_fly"
)

type flyHandler struct {
	Cfg *proto.RpcConfig
	// IsInBattle 由 main 注入 Server.IsInBattle，战斗中禁止起飞。
	IsInBattle func(uid uint32) bool
	// SetFlying 由 main 注入 TeamManager.SetFlying：把"飞行中"告诉组队层，
	// 让跟随逻辑在此期间不要下发 494/30 把角色拖走（真机 bug：飞行降落后
	// 卡在 549,195）。nil 时静默跳过（测试/无组队场景安全）。
	SetFlying func(uid uint32, flying bool) bool
	// IsFlying 由 main 注入 TeamManager.IsFlying：用于 794 的幂等保护。
	// 客户端会重复发 try_fly_start（快速连点、自动飞行、状态回调重入），
	// 若每次都回 786，客户端会对同一个 fchar 反复执行 do_flight，
	// 飞行轨迹被反复重置 —— 真机表现为"起飞后彻底卡死、一个包都不再发"
	//（2026-12-07 11:15:37，日志显示 31 次起飞中 5 次进入该状态，且都发生在
	//  5 秒内连续起降之后）。nil 时退化为不防护。
	IsFlying func(uid uint32) bool
}

func (h flyHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("fly: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("fly: pack %s err=%v", name, err)
	}
}

// sendPanel 下发 785：当前选中 + 全部飞行器（客户端据此刷新飞行面板）。
func (h flyHandler) sendPanel(a *fs2server.PlayerActor, st *fs2server.PlayerState) {
	if st == nil {
		return
	}
	tools := make([]interface{}, 0, len(st.FlyTools))
	for _, t := range st.FlyTools {
		tools = append(tools, map[string]interface{}{"type": t.Type, "time": t.Time})
	}
	h.reply(a, fnClientFlyPanelInfo, []interface{}{map[string]interface{}{
		"cur_tool": st.CurFlyTool,
		"tools":    tools,
	}})
}

func flyToolOwned(st *fs2server.PlayerState, cType string) bool {
	if st == nil || cType == "" {
		return false
	}
	for _, t := range st.FlyTools {
		if t.Type == cType {
			return true
		}
	}
	return false
}

// flySpeedPercentCap 是「飞行速度」百分比的合理上限。desc 解析异常（例如把
// 1800% 误记成 180%）时不能直接把客户端推成几十倍速；当前配置最大 240%。
const flySpeedPercentCap int32 = 1000

// flyMoveSpeed 把「飞行速度 220%」换算成 786 的 speed 字段（格/秒）。
//
// 客户端 do_flight 把这个值**直接**写进 fchar+0x334（= get_fly_speed()），
// 与 get_run_speed()（fchar+0x328）同一单位（C++ 0xA4DAFD `fild [speed]`
// → 0xA4DB03 `fstp [fchar+0x334]`），所以正确公式就是：
//
//	飞行速度 = 走路速度 × 百分比
//
// 走路速度与 applyMovePath 同源（FS2_MOVE_SPEED，默认 600 = 6 格/秒，来自
// 「走 25 格共 4 包」的真机实测）；四舍五入到整格/秒：
// 180%→11、220%→13、240%→14。
//
// 旧实现把基数写死为 3（speed×3/100），只有真实走速的一半，飞起来比跑步还慢。
func flyMoveSpeed(percent int32) int32 {
	if percent <= 0 {
		percent = 100
	}
	if percent > flySpeedPercentCap {
		percent = flySpeedPercentCap
	}
	// walkSpeed 单位 0.01 格/秒：×percent/100 后仍是 0.01 格/秒，+5000 再 /10000 为四舍五入。
	speed := (fs2server.MoveSpeedHundredths()*percent + 5000) / 10000
	if speed < 1 {
		speed = 1
	}
	return speed
}

// sendFlyStart 下发 786：target 是玩家 uid，aircraftid 是配置 fly_tool_id，
// speed 是客户端 fchar.do_flight 的移动速度（格/秒），由 flyMoveSpeed 换算。
// 直接下发百分比（220）会让客户端以约 40 倍速瞬移，随即触发落地并卡住。
func (h flyHandler) sendFlyStart(a *fs2server.PlayerActor, st *fs2server.PlayerState) bool {
	if st == nil || !flyToolOwned(st, st.CurFlyTool) {
		return false
	}
	cfg, ok := worldcfg.FlyItemConfigByType(st.CurFlyTool)
	if !ok || cfg.FlyToolID <= 0 {
		return false
	}
	speed := flyMoveSpeed(cfg.Speed)
	// 记下本次飞行速度：飞行中客户端按这个速度推进，服务端 37 积分必须同速，
	// 否则坐标落后（见 PlayerState.FlySpeed 注释与 quest.go HandleMove）。
	fs2server.SetFlySpeed(st, speed)
	h.reply(a, fnClientFlyStart, []interface{}{
		[]interface{}{map[string]interface{}{
			"target":     int32(st.UID),
			"aircraftid": cfg.FlyToolID,
		}},
		speed,
	})
	return true
}

// SendFlyEnd 下发 784：让客户端把该玩家放到 (PosX, PosY) 并结束飞行。
// 导出供组队层在"召回遇到飞行中成员"时调用（先落地再归队）。
// 注意：784 之后客户端会走 do_landing 并回 789，届时飞行标记才清除。
func SendFlyEnd(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	flyHandler{Cfg: cfg}.sendFlyEnd(a, a.State)
}

// sendFlyEnd 下发 784：让客户端把该玩家放到 (PosX, PosY) 并结束飞行。
func (h flyHandler) sendFlyEnd(a *fs2server.PlayerActor, st *fs2server.PlayerState) {
	if st == nil {
		return
	}
	h.reply(a, fnClientFlyEnd, []interface{}{
		[]int32{int32(st.UID)},
		st.PosX,
		st.PosY,
	})
}

// FlyPanelReq 处理 rpc_server_fly_panel_req(790)。
type FlyPanelReq struct{ flyHandler }

func (h FlyPanelReq) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_fly_panel_req", args, 0, 0) {
		return
	}
	h.sendPanel(a, a.State)
}

// SetFlyTool 处理 rpc_server_set_fly_tool(792)，args = [cur_tool]。
type SetFlyTool struct{ flyHandler }

func (h SetFlyTool) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_set_fly_tool", args, 1, 1) {
		return
	}
	cType, ok := guardString(a, "rpc_server_set_fly_tool", args, 0, 64, false)
	if !ok {
		return
	}
	st := a.State
	if !flyToolOwned(st, cType) {
		reject(a, "rpc_server_set_fly_tool", "unowned fly tool")
		log.Printf("fly: uid=%d 切换未拥有的飞行器 %q", st.UID, cType)
		return
	}
	fs2server.SetCurFlyTool(st, cType)
	SaveAfter(a)
	// 客户端 cFlyTool_change 监听会刷新面板；再回 785 兼容面板尚未打开的场景。
	h.sendPanel(a, st)
	log.Printf("fly: uid=%d 切换坐骑 %s", st.UID, cType)
}

// TryFlyStart 处理 rpc_server_try_fly_start(794)：校验后下发 786。
type TryFlyStart struct{ flyHandler }

func (h TryFlyStart) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_try_fly_start", args, 0, 0) {
		return
	}
	st := a.State
	log.Printf("fly: uid=%d 收到起飞请求 cur=%q tools=%d", st.UID, st.CurFlyTool, len(st.FlyTools))
	if h.IsInBattle != nil && h.IsInBattle(st.UID) {
		log.Printf("fly: uid=%d 战斗中禁止起飞", st.UID)
		return
	}
	// 幂等保护：已经在飞行中就不再下发第二个 786。
	// 客户端会对同一个 fchar 重复执行 do_flight（覆盖 fchar+0x334 与飞行轨迹），
	// 这是"起飞后卡死"的直接诱因。已在下发 786 后幂等处理，无需再发。
	if h.IsFlying != nil && h.IsFlying(st.UID) {
		log.Printf("fly: uid=%d 已在飞行中，忽略重复起飞请求", st.UID)
		return
	}
	if !h.sendFlyStart(a, st) {
		log.Printf("fly: uid=%d 无可用坐骑（cur=%q）", st.UID, st.CurFlyTool)
		return
	}
	// 告诉组队层：该玩家开始飞行。跟随逻辑据此跳过，避免 494/30 反复打断飞行
	//（真机 bug 2026-12-07：uid=100003 飞行降落后卡在 549,195）。
	if h.SetFlying != nil {
		h.SetFlying(st.UID, true)
	}
	if cfg, ok := worldcfg.FlyItemConfigByType(st.CurFlyTool); ok {
		log.Printf("fly: uid=%d 起飞 下发786 aircraftid=%d speed=%d（配置 %d%% × 走速 %d.%02d 格/秒）",
			st.UID, cfg.FlyToolID, flyMoveSpeed(cfg.Speed), cfg.Speed,
			fs2server.MoveSpeedHundredths()/100, fs2server.MoveSpeedHundredths()%100)
	}
}

// TryFlyEnd 处理 rpc_server_try_fly_end(793)：下发 784 落地。
type TryFlyEnd struct{ flyHandler }

func (h TryFlyEnd) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_try_fly_end", args, 0, 0) {
		return
	}
	log.Printf("fly: uid=%d 请求降落 pos=(%d,%d)", a.State.UID, a.State.PosX, a.State.PosY)
	// 793 是"我要降落"，落地动画随即开始；此时清除飞行标记与飞行速度，
	// 让跟随在落地后恢复（789 到达时再清一次是幂等的）。
	// 下面 sendFlyEnd 的坐标就是 st.PosX/PosY：客户端 do_landing 会
	// char.force_to 到该格，所以它必须尽量等于客户端真实位置
	//（见 quest.go HandleMove 的飞行速度积分）。
	if h.SetFlying != nil {
		h.SetFlying(a.State.UID, false)
	}
	fs2server.SetFlySpeed(a.State, 0)
	h.sendFlyEnd(a, a.State)
}

// FlyEnd 处理 rpc_server_fly_end(789)：客户端落地动画完成后的回报。
// 这里不能再回 784：客户端收到 784 会重新执行 do_landing，落地结束又发 789，
// 形成 789↔784 循环，表现为落地后卡住。只记录坐标并清除飞行标记。
type FlyEnd struct{ flyHandler }

func (h FlyEnd) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_fly_end", args, 0, 0) {
		return
	}
	// 落地完成：清除飞行标记与飞行速度，跟随逻辑恢复，37 恢复按走速积分。
	if h.SetFlying != nil {
		h.SetFlying(a.State.UID, false)
	}
	fs2server.SetFlySpeed(a.State, 0)
	log.Printf("fly: uid=%d 落地完成 pos=(%d,%d)", a.State.UID, a.State.PosX, a.State.PosY)
}

// SetAutoFly 处理 rpc_server_set_auto_fly(791)，args = [flg]；原样回 788。
type SetAutoFly struct{ flyHandler }

func (h SetAutoFly) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_set_auto_fly", args, 1, 1) {
		return
	}
	flg, ok := guardInt32(a, "rpc_server_set_auto_fly", args, 0, 0, 1)
	if !ok {
		return
	}
	h.reply(a, fnClientSetAutoFly, []interface{}{flg})
}

// ReplayFlyTools 登录后主动下发 785，客户端飞行面板打开即有数据。
func ReplayFlyTools(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil {
		return
	}
	flyHandler{Cfg: cfg}.sendPanel(a, a.State)
}

// RegisterFlyHandlers 把 6 条飞行 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
func RegisterFlyHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig,
	isInBattle func(uid uint32) bool,
	setFlying func(uid uint32, flying bool) bool,
	isFlying func(uid uint32) bool) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := flyHandler{Cfg: cfg, IsInBattle: isInBattle, SetFlying: setFlying, IsFlying: isFlying}
	handlers := map[string]Handler{
		"rpc_server_fly_end":       FlyEnd{base},
		"rpc_server_fly_panel_req": FlyPanelReq{base},
		"rpc_server_set_auto_fly":  SetAutoFly{base},
		"rpc_server_set_fly_tool":  SetFlyTool{base},
		"rpc_server_try_fly_end":   TryFlyEnd{base},
		"rpc_server_try_fly_start": TryFlyStart{base},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
