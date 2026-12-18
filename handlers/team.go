package handlers

import (
	"fmt"
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
	"log"

	"fs2server"
)

// handlers/team.go 是 P2 组队层的 rpc fid → 业务处理分派。
//
// rpc.cfg 里 module:module/team 的 C2S 函数（fid 由 proto 载入时确定，
// 这里只按名字注册，不改编号）：
//
//	rpc_server_create_team      fid 347, arg_count 1
//	rpc_server_join_team        fid 351, arg_count 2  (target_uid)
//	rpc_server_leave_team       fid 353, arg_count 1
//	rpc_server_accept_player    fid 343, arg_count 2  (target_uid)
//	rpc_server_refuse_player    fid 355, arg_count 2  (target_uid)
//
// S2C 反馈走 rpc_server_team_member_pos (fid 362) 与 rpc_client_team_*，
// 广播报文在 Task 15+ 由本文件补（当前 handler 只做状态变更，不发反馈包）。

// Handler 是 rpc fid → 处理函数的分派接口。
// Task 15+ 的其他玩法（杀劫、战斗、聊天、好友）复用同一接口，
// 主循环只需一张 map[int]Handler。
type Handler interface {
	Handle(a *fs2server.PlayerActor, args []interface{})
}

// TeamCreate 处理 rpc_server_create_team（347）。
// 348 create_team_with_info 走 TeamCreateWithInfo——cfg 里 348 的首个声明参
// （arg_type:3）位于 ArgList[1]，PackCall/UnpackCall 都从下标 2 起步跳过，
// codec 不需要任何改动（S0-6 冻结保持完好）。
type TeamCreate struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamCreate) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_create_team", args, 0, 0) {
		return
	}
	t := h.TM.HandleCreate(a.UID)
	if t == nil {
		return // 已在队/离线：创建失败，无广播
	}
	// S1-9/S1-10：建队成功即给全队（此刻只有队长）刷新 339 + 341。
	uids := []uint32{a.UID}
	broadcastTeamInfo(h.Cfg, h.TM, t.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
}

// TeamCreateWithInfo 处理 rpc_server_create_team_with_info（348）。
// 线上三参（ArgList[2..]，首声明参 arg_type:3 是两端都跳过的 ctx 槽位）：
// args[0]=name(string)、args[1]=main_type(int32)、args[2]=sub_type(int32)。
// 已用客户端 team_edit_panel 的 edit_team_name/main_type/sub_type 三处取值核对。
type TeamCreateWithInfo struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamCreateWithInfo) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_create_team_with_info", args, 3, 3) {
		return
	}
	name, okName := guardString(a, "rpc_server_create_team_with_info", args, 0, 64, true)
	if !okName {
		return
	}
	main, okMain := guardInt32(a, "rpc_server_create_team_with_info", args, 1, validate.MinInt32, validate.MaxInt32)
	if !okMain {
		return
	}
	sub, okSub := guardInt32(a, "rpc_server_create_team_with_info", args, 2, validate.MinInt32, validate.MaxInt32)
	if !okSub {
		return
	}
	t := h.TM.HandleCreateWithInfo(a.UID, name, main, sub)
	if t == nil {
		log.Printf("team: create_with_info 被拒 uid=%d name=%q main=%d sub=%d（已在队/已达上限）",
			a.UID, name, main, sub)
		return
	}
	log.Printf("team: create_with_info 成功 uid=%d teamid=%d name=%q main=%d sub=%d 队伍总数=%d",
		a.UID, t.ID, name, main, sub, h.TM.TeamCount())
	uids := []uint32{a.UID}
	broadcastTeamInfo(h.Cfg, h.TM, t.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
}

// TeamJoin 处理 rpc_server_join_team。args[0] = 目标（通常队长）uid。
type TeamJoin struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamJoin) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_join_team", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_join_team", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	if !h.TM.HandleJoin(a.UID, uint32(target)) {
		return
	}
	// S1-11：入队成功 → 全队（含新成员）刷新 339 + 341。
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)

	// B 方案：不锁定，只驱动自动寻路。291 lock=1 会让客户端 is_following
	// 拦掉 goto_dest 的 fastarrunaction（真机：494 已到但角色不动），所以改为
	// 主动解锁 + 494 跟随；暂离时发 0 的语义保持不变（本行就是幂等解锁）。
	sendPlayerLockTo(a, h.Cfg, 0)
	if leader := h.TM.World.ByUID(team.LeaderUID); leader != nil {
		sendGotoLeader(a, h.Cfg, leader)
	}
	log.Printf("team: 291 lock=0 uid=%d reason=join_unlock", a.UID)
}

// TeamLeave 处理 rpc_server_leave_team（353）。
type TeamLeave struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamLeave) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_leave_team", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	old := h.TM.MemberUIDs(a.UID)
	h.TM.HandleLeave(a.UID)
	// 离队即解锁：离开队伍后不再被跟随系统驱动，恢复自由行动。
	sendPlayerLockTo(a, h.Cfg, 0)
	log.Printf("team: 291 lock=%d uid=%d reason=leave", 0, a.UID)
	// S1-13 前半：334 先发（含离队者本人——客户端要关面板/播动画），
	// 339/341 刷新只给仍在队的成员。
	broadcastLeaveTeam(h.Cfg, h.TM, a.UID, old)
	if h.TM.TeamByID(team.ID) == nil {
		return // 全队走光：队伍已销毁，339 无从刷新
	}
	// 离队者本人不发 339——他的队伍已不存在。
	rest := make([]uint32, 0, len(old))
	for _, uid := range old {
		if uid != a.UID {
			rest = append(rest, uid)
		}
	}
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, rest)
	broadcastTeamMemberPos(h.Cfg, h.TM, rest)
}

// TeamAccept 处理 rpc_server_accept_player（343）。args[0] = 申请者 uid。
// 当前 351 是免审批直入，343 只在邀请流（350 invite_member，后续卡）下可达；
// 接线保持与 join 对称，邀请流落地后无需再改。
type TeamAccept struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamAccept) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_accept_player", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_accept_player", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	if !h.TM.HandleAccept(a.UID, uint32(target)) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)

	// 被接受者入队走与 351 相同的 B 方案：解锁 + 494 自动寻路跟随。
	if tActor := h.TM.World.ByUID(uint32(target)); tActor != nil {
		sendPlayerLockTo(tActor, h.Cfg, 0)
		if leader := h.TM.World.ByUID(team.LeaderUID); leader != nil {
			sendGotoLeader(tActor, h.Cfg, leader)
		}
		log.Printf("team: 291 lock=0 uid=%d reason=accept_unlock", uint32(target))
	}
}

// TeamRefuse 处理 rpc_server_refuse_player。args[0] = 申请者 uid。
// 拒绝只影响 Pending，不改队伍成员表，无需广播。
type TeamRefuse struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamRefuse) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_refuse_player", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_refuse_player", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	h.TM.HandleRefuse(a.UID, uint32(target))
}

// 339 / 341 的构造入口（S1-6 / S1-7）。只负责"组包 + 发给指定 actor"，
// 广播给谁由上层（sendToUIDs / 各 handler）按 tm.MemberUIDs 决定——
// handlers 包拿不到 Server 内部的 byUID，也不该拿：下行出口是 actor.Out（Send），
// 组队层与 Server 通过 *PlayerActor 解耦；uid → actor 的解析走 TeamManager
// 持有的 World（NewTeamManager 注入，与 Scene 一张表）。
const (
	teamInfoFIDName         = "rpc_client_team_info"       // 339
	teamMemberPosFIDName    = "rpc_client_team_member_pos" // 341
	teamLeaveFIDName        = "rpc_client_leave_team"      // 334
	teamTempLeaveFIDName    = "rpc_client_temp_leave"      // 342
	teamFetchPageFIDName    = "rpc_client_team_fetch_page" // 338
	teamReqListFIDName      = "rpc_client_req_list"        // 336
	teamPlayerLockFIDName   = "rpc_client_player_lock"     // 291
	teamGotoPositionFIDName = "rpc_client_goto_position"   // 494
	// 第二批补的 3 个 S2C：
	teamCaptainFIDName     = "rpc_client_on_captain_recommanded" // 335
	teamReturnPanelFIDName = "rpc_client_return_team"            // 337
	teamMemberBuffFIDName  = "rpc_client_team_member_buff_info"  // 340
)

// returnTeamItemCType 是 357 归队消耗的道具：千里土行符（info_other_item ZH00414）。
const returnTeamItemCType = "ZH00414"

// sendPlayerLockTo 给 a 下发 291 player_lock（cmd/user，单 int32 实参）：
// 1=锁定本机角色（禁止自由移动，由服务端 494 驱动），0=解锁（暂离/离队后自由
// 行动）。客户端 lock==1 时 player.stand() + server_lock()，is_following() 为真
// 会拦住点击地面自由移动。
func sendPlayerLockTo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, lock int32) {
	if a == nil || cfg == nil {
		return
	}
	fi := cfg.ByName(teamPlayerLockFIDName)
	if fi == nil {
		return
	}
	_ = Send(a, cfg, fi.ID, []interface{}{lock})
}

// sendGotoLeader 给 a 发一次 494 goto_position，让客户端自动走向队长坐标。
// pid 传队长 uid（客户端 rpc_client_goto_position 实际忽略 pid，只对本机角色
// 调 goto_dest 寻路），scene/x/y 取队长 State；任一 State 缺失则跳过。
func sendGotoLeader(a *fs2server.PlayerActor, cfg *proto.RpcConfig, leader *fs2server.PlayerActor) {
	if a == nil || cfg == nil || leader == nil || leader.State == nil {
		return
	}
	fi := cfg.ByName(teamGotoPositionFIDName)
	if fi == nil {
		return
	}
	l := leader.State
	_ = Send(a, cfg, fi.ID, []interface{}{int32(l.UID), l.SceneID, l.PosX, l.PosY})
}

// replyPlayerList 给 a 回 336 req_list（349 的应答 / 346 清空后的面板刷新）：
// players = msg_player_t[]（class 49，3 字段 id/detail_version/zhenyuangu，
// 后两个当前无数据源，恒 0）。
func replyPlayerList(a *fs2server.PlayerActor, cfg *proto.RpcConfig, uids []uint32) error {
	if a == nil || cfg == nil {
		return fmt.Errorf("replyPlayerList: 入参不完整")
	}
	fi := cfg.ByName(teamReqListFIDName)
	if fi == nil {
		return fmt.Errorf("replyPlayerList: rpc.cfg 缺 %s", teamReqListFIDName)
	}
	players := make([]interface{}, 0, len(uids))
	for _, uid := range uids {
		players = append(players, map[string]interface{}{
			"id":             int32(uid),
			"detail_version": fs2server.PlayerDetailVersion, // 同 339：> 占位 290 的 0，逼客户端拉 315
			"zhenyuangu":     int32(0),
		})
	}
	return Send(a, cfg, fi.ID, []interface{}{map[string]interface{}{
		"players": players,
	}})
}

// TeamBattleHooks 是暂离/召唤/归队（S1-15/16/17）需要的 Server 能力注入
// （S1-18/19 解耦：handlers 包不引用 Server 内部的 session/battle）。
// nil 回调 = 能力不可用：IsInBattle 视为"不在战斗"（校验放行，单测无 Server 时用），
// ReenterSceneFor 视为"不切场景"（召唤只回状态、目标留在原地）。
type TeamBattleHooks struct {
	IsInBattle      func(uid uint32) bool
	ReenterSceneFor func(uid uint32, sceneID, x, y int32) bool
	// IsFlying 由 main 注入 TeamManager.IsFlying：飞行中的成员不能被跟随/召回
	// 直接改坐标（真机 bug 2026-12-07：飞行降落后卡在 549,195）。
	// nil 视为"不在飞行"，测试与无组队场景安全。
	IsFlying func(uid uint32) bool
	// SendFlyEnd 由 main 注入：给目标下发 784 让他先落地（客户端 do_landing）。
	// 召回遇到飞行中的成员时调用它，而不是硬切场景。
	SendFlyEnd func(target *fs2server.PlayerActor)
	// ReenterSceneForAfter 是 ReenterSceneFor 的「传送成功后再做事」版本：
	// after 在该玩家自己的 actor goroutine 内、写完权威坐标并重建实体之后执行
	// （main 注入 Server.ReenterSceneForAsync）。必须用它而不是同步版的原因：
	// handler 本身就跑在目标玩家的 actor goroutine 里，同步版会向自己的 In 队列
	// 投递而死等 2s 超时，传送恒为失败——真机 356「点回归队伍回归不了」、
	// 344 召回「面板不变」都是这条路径。nil 时退化为同步版（仅测试用）。
	ReenterSceneForAfter func(uid uint32, sceneID, x, y int32, after func()) bool
}

// flying 用钩子判定 uid 是否飞行中；钩子为 nil 时视为不在飞行。
func (h TeamBattleHooks) flying(uid uint32) bool {
	return h.IsFlying != nil && h.IsFlying(uid)
}

// inBattle 用钩子判定 uid 是否战斗中；钩子为 nil 时放行（视为不在战斗）。
func (h TeamBattleHooks) inBattle(uid uint32) bool {
	return h.IsInBattle != nil && h.IsInBattle(uid)
}

// reenterAfter 发起一次"传送 + 传送完成后执行 after"。
// 优先用非阻塞的 ReenterSceneForAfter（handler 在 actor goroutine 内，同步版
// 必然自投递超时）；只有测试/旧注入没有它时，才退化为同步版并在原地执行 after
// （此时 after 里的广播会随场景重建丢帧，仅够单测断言状态）。
func (h TeamBattleHooks) reenterAfter(uid uint32, sceneID, x, y int32, after func()) bool {
	if h.ReenterSceneForAfter != nil {
		return h.ReenterSceneForAfter(uid, sceneID, x, y, after)
	}
	if h.ReenterSceneFor == nil || !h.ReenterSceneFor(uid, sceneID, x, y) {
		return false
	}
	after()
	return true
}

// sendTeamInfo 给 a 发 339 team_info（S1-6）。
// 包体直接取 TeamManager.Snapshot（msg_team_info_t：顶层 8 字段 + member_t 9 字段，
// 字段名与顺序逐字对 embed/rpc.cfg class 48/47），proto 侧按名字回填，不拼字节。
func sendTeamInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32) error {
	if a == nil || cfg == nil || tm == nil {
		return fmt.Errorf("sendTeamInfo: 入参不完整")
	}
	fi := cfg.ByName(teamInfoFIDName)
	if fi == nil {
		return fmt.Errorf("sendTeamInfo: rpc.cfg 缺 %s", teamInfoFIDName)
	}
	team := tm.TeamByID(teamID)
	if team == nil {
		return fmt.Errorf("sendTeamInfo: 队伍 %d 不存在", teamID)
	}
	// 先推成员详情 290，再发 339：客户端 339 的 set_player 靠 prop 缓存填头像/名字，
	// 290 不发或晚发，格子就是空 fchar（真机白块）。详见 sendMemberDetails 注释。
	sendMemberDetails(a, cfg, tm, team)
	return Send(a, cfg, fi.ID, []interface{}{tm.Snapshot(team)})
}

// sendTeamMemberPos 给 a 发 341 member_pos（S1-7）：a 所在队伍里与 sceneID
// 同场景的成员坐标（team_member_pos_s{ x_array, y_array }，两数组等长同序）。
// 顺序 = tm.MemberPositions 的顺序 = MemberUIDs 的 pos 序，与 339 的 members[]
// 同源，客户端 smap_panel 按数组下标画蓝点。
// 362 请求带的就是"我所在场景"，所以按 sceneID 过滤是协议本意（非同场景的队友
// 不该出现在我的小地图上）；sceneID<=0 时不过滤。
func sendTeamMemberPos(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, sceneID int32) error {
	if a == nil || cfg == nil || tm == nil {
		return fmt.Errorf("sendTeamMemberPos: 入参不完整")
	}
	fi := cfg.ByName(teamMemberPosFIDName)
	if fi == nil {
		return fmt.Errorf("sendTeamMemberPos: rpc.cfg 缺 %s", teamMemberPosFIDName)
	}
	xs, ys := tm.MemberPositions(a.UID, sceneID) // 坐标是格，不是像素
	return Send(a, cfg, fi.ID, []interface{}{map[string]interface{}{
		"x_array": xs,
		"y_array": ys,
	}})
}

// broadcastTeamInfo 给 uids 里每个在线成员发 339（S1-9/S1-10 接线层）。
// uids 由调用方按事件语义取（MemberUIDs / 离队场景的旧成员表-本人）；
// 单人发失败只丢自己那一帧——339 是刷新帧，下一次队伍事件会带最新快照补上，
// 不值得为它中断整个广播。
func broadcastTeamInfo(cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32, uids []uint32) {
	if cfg == nil || tm == nil || tm.World == nil {
		return
	}
	for _, uid := range uids {
		a := tm.World.ByUID(uid)
		if a == nil {
			continue // 离线成员（掉线/未注册）：无下行出口，跳过
		}
		if err := sendTeamInfo(a, cfg, tm, teamID); err != nil {
			log.Printf("team: 339 发送失败 uid=%d team=%d: %v", uid, teamID, err)
		}
	}
}

// broadcastTeamMemberPos 给每个成员发 341，sceneID 取成员**自己的**当前场景——
// 341 的过滤语义是"我的小地图只画我同场景的队友"（与 362 一致），
// 不是把一张全队坐标表发给所有人。
func broadcastTeamMemberPos(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uids []uint32) {
	if cfg == nil || tm == nil || tm.World == nil {
		return
	}
	for _, uid := range uids {
		a := tm.World.ByUID(uid)
		if a == nil || a.State == nil {
			continue
		}
		_ = sendTeamMemberPos(a, cfg, tm, a.State.SceneID)
	}
}

// BroadcastTeamMemberPos 是 broadcastTeamMemberPos 的导出包装，供根包
// （server.go 的 TeamPosPush 钩子 / main.go 的定时推送）调用——handlers 不能
// 反向被根包 import 的私有符号引用，必须经这个导出入口。
func BroadcastTeamMemberPos(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uids []uint32) {
	broadcastTeamMemberPos(cfg, tm, uids)
}

// broadcastLeaveTeam 给 uids 里每个在线成员发 334 leave_team（S1-13 前半）。
// 334 的语义是"有成员离开了队伍"，收件人按事件语义由调用方定：离队/被踢的
// 本人也在旧成员表里，客户端要靠这帧关面板/播离队动画，所以**含本人**。
func broadcastLeaveTeam(cfg *proto.RpcConfig, tm *fs2server.TeamManager, leaveUID uint32, uids []uint32) {
	if cfg == nil || tm == nil || tm.World == nil {
		return
	}
	fi := cfg.ByName(teamLeaveFIDName)
	if fi == nil {
		return
	}
	for _, uid := range uids {
		a := tm.World.ByUID(uid)
		if a == nil {
			continue
		}
		_ = Send(a, cfg, fi.ID, []interface{}{map[string]interface{}{
			"leaveid": int32(leaveUID), // msg_leave_team_s（class 51）单字段
		}})
	}
}

// broadcastTempLeave 给 uids 里每个在线成员发 342 temp_leave（S1-15）。
// 包形与 334 完全同构：msg_leave_team_s（class 51）单字段 leaveid（rpc.cfg:1955）。
// 客户端 342 handler（net/team.lua.dec:64-85）只读 arg.leaveid：隐藏该 uid 的
// 队标、stand/unlock（解除跟随表现），队伍状态本身靠 339 的 member_t.state。
// **只在暂离方向发**：归队（344/356）若发 342 会错误重放"解除跟随"动画。
func broadcastTempLeave(cfg *proto.RpcConfig, tm *fs2server.TeamManager, leaveUID uint32, uids []uint32) {
	if cfg == nil || tm == nil || tm.World == nil {
		return
	}
	fi := cfg.ByName(teamTempLeaveFIDName)
	if fi == nil {
		return
	}
	for _, uid := range uids {
		a := tm.World.ByUID(uid)
		if a == nil {
			continue
		}
		_ = Send(a, cfg, fi.ID, []interface{}{map[string]interface{}{
			"leaveid": int32(leaveUID),
		}})
	}
}

// sendCaptainRecommandedTo 给单个玩家发 335（无实参）。
// 客户端据此按最新 team_data 重刷“设为队长/自荐队长”按钮。
func sendCaptainRecommandedTo(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || cfg == nil {
		return
	}
	fi := cfg.ByName(teamCaptainFIDName)
	if fi == nil {
		return
	}
	_ = Send(a, cfg, fi.ID, nil)
}

// broadcastCaptainRecommanded 给 uids 里每个在线成员发 335。
func broadcastCaptainRecommanded(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uids []uint32) {
	if cfg == nil || tm == nil {
		return
	}
	for _, uid := range uids {
		sendCaptainRecommandedTo(tm.World.ByUID(uid), cfg)
	}
}

// sendReturnTeamPanel 给 a 发 337 远程归队面板（C2：356 传送失败时）。
// 参数 = (队长名, 场景, x, y, 队伍人数)，客户端 return_team_panel.set_dest 使用。
func sendReturnTeamPanel(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager) error {
	if a == nil || cfg == nil || tm == nil {
		return fmt.Errorf("sendReturnTeamPanel: 入参不完整")
	}
	if tm.ByUID(a.UID) == nil {
		return fmt.Errorf("sendReturnTeamPanel: uid=%d 不在队伍", a.UID)
	}
	fi := cfg.ByName(teamReturnPanelFIDName)
	if fi == nil {
		return fmt.Errorf("sendReturnTeamPanel: rpc.cfg 缺 %s", teamReturnPanelFIDName)
	}
	var name string
	var scene, x, y int32
	if leader := tm.World.ByUID(tm.LeaderOf(a.UID)); leader != nil && leader.State != nil {
		name = leader.State.Name
		scene, x, y = leader.State.SceneID, leader.State.PosX, leader.State.PosY
	}
	return Send(a, cfg, fi.ID, []interface{}{
		name, scene, x, y, int32(len(tm.MemberUIDs(a.UID))),
	})
}

// sendMemberBuffInfo 给 a 发 340（成员增益剩余时间）。memberID 是客户端
// member_windows 的 1 基槽位（361 原样带回的 site），timeleft 当前固定 0。
func sendMemberBuffInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, memberID, buffType, timeleft int32) error {
	if a == nil || cfg == nil {
		return fmt.Errorf("sendMemberBuffInfo: 入参不完整")
	}
	fi := cfg.ByName(teamMemberBuffFIDName)
	if fi == nil {
		return fmt.Errorf("sendMemberBuffInfo: rpc.cfg 缺 %s", teamMemberBuffFIDName)
	}
	return Send(a, cfg, fi.ID, []interface{}{memberID, buffType, timeleft})
}

// TeamKick 处理 rpc_server_kick_member（352）。args[0] = 被踢者 uid。
// 只有队长能踢（HandleKick 内校验）；334 发给被踢前的全部旧成员（含被踢者，
// 客户端要关面板），339/341 刷新只给仍在队成员。
type TeamKick struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamKick) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_kick_member", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_kick_member", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	old := h.TM.MemberUIDs(a.UID)
	if !h.TM.HandleKick(a.UID, uint32(target)) {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastLeaveTeam(h.Cfg, h.TM, uint32(target), old)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
	// 被踢者解锁：离开队伍后恢复自由行动。
	if tActor := h.TM.World.ByUID(uint32(target)); tActor != nil {
		sendPlayerLockTo(tActor, h.Cfg, 0)
		log.Printf("team: 291 lock=%d uid=%d reason=kick", 0, uint32(target))
	}
}

// TeamTempLeave 处理 rpc_server_temp_leave（364，S1-15）：成员暂离（templeave）。
// arg_count 1，无实参（ArgList[1] 是两端都跳过的 ctx 槽位）。
// 暂离者保持在线、位置不动；广播 342（leaveid=本人，全队含本人——客户端要解除
// 自己的跟随表现）+ 339 刷新（全队看到 state=-1）。战斗校验留待 S4-6。
type TeamTempLeave struct {
	TM    *fs2server.TeamManager
	Cfg   *proto.RpcConfig
	Hooks TeamBattleHooks // S4-6：战斗中不得用 364 切成暂离（否则参战集合不一致）
}

func (h TeamTempLeave) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_temp_leave", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	// 战斗中不允许通过 364 切成暂离：TeamManager 会标 state=-1，但玩家仍留在
	// fs.Participants / TurnOps / 324 等待集合里，会导致回合卡死或被继续结算。
	// 要退出战斗必须走 352 逃跑（S4-6 的 exitPlayerFromFight），不是暂离。
	if h.Hooks.inBattle(a.UID) {
		log.Printf("team: 364 拒绝 uid=%d 战斗中不可暂离（请用逃跑退出）", a.UID)
		return
	}
	if !h.TM.HandleTempLeave(a.UID) {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTempLeave(h.Cfg, h.TM, a.UID, uids)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	// 暂离即解锁：暂离者不再自动跟随队长，恢复自由行动。
	sendPlayerLockTo(a, h.Cfg, 0)
	log.Printf("team: 291 lock=%d uid=%d reason=temp_leave", 0, a.UID)
}

// TeamCallBackMember 处理 rpc_server_call_back_member（344，S1-16）：队长召回
// 暂离成员。args[0] = 目标 uid。
// 校验：仅队长；目标本队成员且 State==templeave；双方都不在战斗中（经注入的
// IsInBattle，战斗语义 S4-6 才接，这里先挡状态切换）；目标在线（离线无法切场景）。
// 成功后目标 State=0，并把目标客户端切到队长身边（ReenterSceneFor，队长的
// State.SceneID/PosX/PosY，读取口径与 teamMemberOf 一致），全队刷新 339+341。
type TeamCallBackMember struct {
	TM    *fs2server.TeamManager
	Cfg   *proto.RpcConfig
	Hooks TeamBattleHooks
}

func (h TeamCallBackMember) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_call_back_member", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_call_back_member", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil || team.LeaderUID != a.UID {
		return // 不在队 / 非队长
	}
	tuid := uint32(target)
	if h.Hooks.inBattle(a.UID) || h.Hooks.inBattle(tuid) {
		return // 召回者或目标在战斗中：先不接战斗语义（S4-6）
	}
	// 目标还在飞行：客户端的设计是「先落地、再由 on_hero_enter_scene 回调发 344」
	//（panel2/team/return_team_panel.lua.dec:46-58 的 toggle_fly 分支）。
	// 若服务端此时强行 ReenterSceneFor，会与客户端飞行轨迹打架，
	// 出现"落地后卡在固定坐标"（真机 2026-12-07，uid=100003 卡在 549,195）。
	// 处理：只把 784 发回去让客户端落地，本次召回放弃；落地后客户端会重发 344。
	if h.Hooks.flying(tuid) {
		if h.Hooks.SendFlyEnd != nil {
			if tActor := h.TM.World.ByUID(tuid); tActor != nil {
				h.Hooks.SendFlyEnd(tActor)
			}
		}
		log.Printf("team: 344 召回 leader=%d target=%d 目标飞行中，先下发 784 让其落地", a.UID, tuid)
		return
	}
	// 召回目标必须在线（离线成员无法被切场景）；队长位置取自其 actor State。
	leader := h.TM.World.ByUID(team.LeaderUID)
	if leader == nil || leader.State == nil {
		return
	}
	tActor := h.TM.World.ByUID(tuid)
	if tActor == nil || tActor.State == nil {
		return
	}
	if !h.TM.HandleCallBackMember(a.UID, tuid) {
		log.Printf("team: 344 召回 leader=%d target=%d ok=false（目标不存在/非暂离）", a.UID, tuid)
		return
	}
	// 成员在 HandleCallBackMember 里已经算归队，剩下的只是「把他搬到队长身边 +
	// 让全队面板更新」。这两件事必须等传送落地再做：after 在目标自己的 actor
	// goroutine 内、场景重建完才跑，339 才不会被 28 序列吃掉（真机 344 点完
	// 面板不更新）。传送投递失败也照样广播：状态已归队，人留在原地，后续
	// 队长移动的 494 会继续驱动跟随。
	finish := func() {
		uids := h.TM.MemberUIDs(a.UID)
		broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
		broadcastTeamMemberPos(h.Cfg, h.TM, uids)
		// 召回后同样不锁定（B 方案）：传送到位后由队长后续移动的 494 继续驱动跟随。
		sendPlayerLockTo(tActor, h.Cfg, 0)
		log.Printf("team: 291 lock=0 uid=%d reason=call_back_unlock", tuid)
	}
	if h.Hooks.ReenterSceneForAfter != nil {
		if h.Hooks.ReenterSceneForAfter(tuid, leader.State.SceneID, leader.State.PosX, leader.State.PosY, finish) {
			log.Printf("team: 344 召回 leader=%d target=%d ok=true 已投递传送 scene=%d pos=(%d,%d)",
				a.UID, tuid, leader.State.SceneID, leader.State.PosX, leader.State.PosY)
			return
		}
		log.Printf("team: 344 召回 leader=%d target=%d 传送投递失败（状态已归队，原地广播）", a.UID, tuid)
		finish()
		return
	}
	// 旧注入（仅同步版，测试用）：传送结果只影响人是否在场，状态已经改了。
	_ = h.Hooks.ReenterSceneFor(tuid, leader.State.SceneID, leader.State.PosX, leader.State.PosY)
	finish()
}

// TeamReturnTeam 处理 rpc_server_return_team（356，S1-17）：暂离成员自行归队。
// arg_count 1，无实参。校验：自己 State==templeave 且不在战斗中；不做距离校验
// （客户端自己走到队长身边才发）、不切场景。成功后 State=0，全队刷新 339+341。
type TeamReturnTeam struct {
	TM    *fs2server.TeamManager
	Cfg   *proto.RpcConfig
	Hooks TeamBattleHooks
}

func (h TeamReturnTeam) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_return_team", args, 0, 0) {
		return
	}
	if h.Hooks.inBattle(a.UID) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	// 只有暂离成员才允许归队；先于传送校验，避免普通成员误发 356 时被白送一次切场景。
	if st, ok := h.TM.MemberStateOf(a.UID); !ok || st != fs2server.TeamMemberTempLeave {
		log.Printf("team: 356 归队 uid=%d ok=false（非暂离/不在队）", a.UID)
		return
	}
	// C2：跨场景或距离 >5 格先尝试传送；传送失败才回 337 远程归队面板，
	// 并保持暂离状态（玩家可选跑/飞/千里土行符）。已在身边（同场景 ≤5 格）
	// 则走原有路径，不白白重建 600ms。
	// 5 格 = 客户端 return_team_panel 的 distance 阈值。
	// finish 是「归队落地」：状态切换 + 全队 339/341 + 解锁。抽出来是因为
	// 跨场景要先传送，必须等 after（客户端已在新场景）再跑这一整套，否则
	// 339 会被 28 的场景重建序列吃掉，队员端看着仍是暂离。
	finish := func() {
		if !h.TM.HandleReturnTeam(a.UID) {
			log.Printf("team: 356 归队 uid=%d ok=false（非暂离/不在队）", a.UID)
			return
		}
		log.Printf("team: 356 归队 uid=%d ok=true", a.UID)
		uids := h.TM.MemberUIDs(a.UID)
		broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
		broadcastTeamMemberPos(h.Cfg, h.TM, uids)
		// 归队后同样不锁定（B 方案）。
		sendPlayerLockTo(a, h.Cfg, 0)
		log.Printf("team: 291 lock=0 uid=%d reason=return_team_unlock", a.UID)
	}
	if h.TM.World != nil && a.State != nil {
		if leader := h.TM.World.ByUID(team.LeaderUID); leader != nil && leader.State != nil {
			dx := int64(a.State.PosX - leader.State.PosX)
			dy := int64(a.State.PosY - leader.State.PosY)
			if a.State.SceneID != leader.State.SceneID || dx*dx+dy*dy > 25 {
				// 传送必须走非阻塞版：本 handler 就在 a 自己的 actor goroutine 里，
				// 同步版 ReenterSceneFor 是「自己给自己投递」，恒定 2s 超时返回 false
				// → 每次点回归都被回 337 面板，玩家体感就是「回归不了」。
				if !h.Hooks.reenterAfter(a.UID, leader.State.SceneID, leader.State.PosX, leader.State.PosY, finish) {
					if err := sendReturnTeamPanel(a, h.Cfg, h.TM); err != nil {
						log.Printf("team: 356 回 337 失败 uid=%d err=%v", a.UID, err)
					}
					log.Printf("team: 356 远端归队 uid=%d 传送投递失败，已回 337 面板（保持暂离）", a.UID)
				} else {
					log.Printf("team: 356 远端归队 uid=%d 已投递传送（归队在 after 内完成）scene=%d pos=(%d,%d)",
						a.UID, leader.State.SceneID, leader.State.PosX, leader.State.PosY)
				}
				return
			}
		}
	}
	finish()
}

// TeamMemberPos 处理 rpc_server_team_member_pos（362）。args[0] = 请求方场景 id。
// 客户端打开小地图时主动拉一次（S1-20）；队伍事件下的主动推送走
// broadcastTeamMemberPos，两者共用 sendTeamMemberPos 组包。
type TeamMemberPos struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamMemberPos) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_member_pos", args, 1, 1) {
		return
	}
	sceneID, ok := guardInt32(a, "rpc_server_team_member_pos", args, 0, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}
	_ = sendTeamMemberPos(a, h.Cfg, h.TM, sceneID)
}

// TeamFetchPage 处理 rpc_server_team_fetch_page（360）。
// 线上两参：(main_type, sub_type)，0 = 不过滤（客户端 task_type_info 缺省给 0）。
// 应答 338 team_task_info_t[]（class 55，7 字段：teamid/teamName/leaderId/
// leaderName/teamUserCnt/mainType/subType），客户端 updata_list 渲染列表。
type TeamFetchPage struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamFetchPage) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_fetch_page", args, 2, 2) {
		return
	}
	main, okMain := guardInt32(a, "rpc_server_team_fetch_page", args, 0, validate.MinInt32, validate.MaxInt32)
	sub, okSub := guardInt32(a, "rpc_server_team_fetch_page", args, 1, validate.MinInt32, validate.MaxInt32)
	if !okMain || !okSub {
		return
	}
	fi := h.Cfg.ByName(teamFetchPageFIDName)
	if fi == nil {
		log.Printf("team: fetch_page 找不到 %s (rpc.cfg 版本不符)", teamFetchPageFIDName)
		return
	}
	entries := h.TM.FetchTeamPage(main, sub)
	// 诊断口径：队伍总数=内存里的队伍，应答条目=过滤后的可上架条目。
	// 列表为空时先看这两个数，能立刻区分"没队伍"/"被 main/sub 过滤掉"/"发不出去"。
	log.Printf("team: fetch_page uid=%d main=%d sub=%d 队伍总数=%d 应答条目=%d",
		a.UID, main, sub, h.TM.TeamCount(), len(entries))
	if err := Send(a, h.Cfg, fi.ID, []interface{}{entries}); err != nil {
		log.Printf("team: fetch_page 发送失败 uid=%d fid=%d: %v", a.UID, fi.ID, err)
	}
}
