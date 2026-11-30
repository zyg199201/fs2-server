package handlers

import (
	"fs2server"
	"fs2server/proto"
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

// argInt32 取 args 里第 i 个 int32 参数，缺失或类型不符时返回缺省值。
// UnpackCall 对 arg_type:0 一律产出 int32，这里再做一次防御性转换。
func argInt32(args []interface{}, i int) (int32, bool) {
	if i < 0 || i >= len(args) {
		return 0, false
	}
	v, ok := args[i].(int32)
	return v, ok
}

// TeamCreate 处理 rpc_server_create_team。
type TeamCreate struct{ TM *fs2server.TeamManager }

func (h TeamCreate) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	_ = args // arg_count 1，无有效参数
	h.TM.HandleCreate(a.UID)
	// TODO(P2): 广播给同场景 rpc_server_team_member_pos / rpc_client_team_info。
	// 位置与队伍快照的推送要走目标 actor 的 In/Out channel，不在此处跨 goroutine 直调 Scene。
}

// TeamJoin 处理 rpc_server_join_team。args[0] = 目标（通常队长）uid。
type TeamJoin struct{ TM *fs2server.TeamManager }

func (h TeamJoin) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	target, ok := argInt32(args, 0)
	if !ok {
		return
	}
	h.TM.HandleJoin(a.UID, uint32(target))
	// TODO(P2): rpc_server_team_member_pos 位置同步（供 A 客户端看到 B 的坐标）。
}

// TeamLeave 处理 rpc_server_leave_team。
type TeamLeave struct{ TM *fs2server.TeamManager }

func (h TeamLeave) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	h.TM.HandleLeave(a.UID)
}

// TeamAccept 处理 rpc_server_accept_player。args[0] = 申请者 uid。
type TeamAccept struct{ TM *fs2server.TeamManager }

func (h TeamAccept) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	target, ok := argInt32(args, 0)
	if !ok {
		return
	}
	h.TM.HandleAccept(a.UID, uint32(target))
}

// TeamRefuse 处理 rpc_server_refuse_player。args[0] = 申请者 uid。
type TeamRefuse struct{ TM *fs2server.TeamManager }

func (h TeamRefuse) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || a == nil {
		return
	}
	target, ok := argInt32(args, 0)
	if !ok {
		return
	}
	h.TM.HandleRefuse(a.UID, uint32(target))
}

// RegisterTeamHandlers 把组队相关 handler 按名字注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败）。
func RegisterTeamHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, tm *fs2server.TeamManager) {
	if dispatch == nil || cfg == nil || tm == nil {
		return
	}
	handlers := map[string]Handler{
		"rpc_server_create_team":   TeamCreate{TM: tm},
		"rpc_server_join_team":     TeamJoin{TM: tm},
		"rpc_server_leave_team":    TeamLeave{TM: tm},
		"rpc_server_accept_player": TeamAccept{TM: tm},
		"rpc_server_refuse_player": TeamRefuse{TM: tm},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
