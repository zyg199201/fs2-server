package handlers

import (
	"fs2server"
	"fs2server/proto"
)

// handlers/vote.go 是 P2 杀劫投票层的 rpc fid → 业务处理分派。
//
// embed/rpc.cfg 里 module:copy/vote 的 991–1000。brief 给的短名
// （shajie_leader_setting / member_confirm / ...）**不带 rpc_ 前缀，cfg.ByName
// 一条都匹配不上**，这里按 rpc.cfg 的实际 function_name 注册：
//
//	rpc_server_shajie_leader_setting   fid 999, arg_count 2  (copy_id, struct:178)
//	rpc_server_shajie_member_confirm  fid 1000, arg_count 3 (is_use_item, 0, vote)
//	rpc_server_shajie_finish_vote     fid 998, arg_count 1  (无有效参数)
//	rpc_server_shajie_cancel_vote     fid 997, arg_count 1  (无有效参数)
//	rpc_client_enter_copy             fid 991, arg_count 2  (服务端驱动的成员进本)
//
// 另有三条本文件不接的：
//	rpc_client_shajie_close_vote_dialog  fid 992（纯客户端收窗口）
//	rpc_client_shajie_member_confirm     fid 993（客户端侧回显）
//	rpc_client_shajie_pop_vote_dialog    fid 995（弹出投票窗口）
//	rpc_server_shajie_agent_buy          fid 996（代理人购买，属商城/道具域，
//	                                       需要物品与背包层，Task 15 只做投票状态机）
//
// S2C 反馈（rpc_client_shajie_member_confirm 993 / pop_vote_dialog 995 的广播）
// 与 Task 14 的 I3 同源：当前 handler 只做状态变更，不发反馈包。

// ShajieLeaderSetting 处理 rpc_server_shajie_leader_setting：队长设置副本参数并起票。
// args[0] = copy_id（info_shajiecopy 的副本编号）；args[1] 是 struct class_index:178，
// 尚未解包（难度/掉落模式），先只取 copy_id。
type ShajieLeaderSetting struct {
	VM *fs2server.VoteManager
	TM *fs2server.TeamManager
}

func (h ShajieLeaderSetting) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return // 未组队不能起票
	}
	if !h.VM.StartVote(team.ID, team) {
		return // 单人队被 StartVote 拒绝（杀劫需 >=2 人）
	}
	// 把 copy_id 落到 session 上，供后续封包/进本使用。
	if id, ok := argInt32(args, 0); ok {
		h.VM.SetCopyID(team.ID, id)
	}
	// TODO(P2): 广播 rpc_client_shajie_pop_vote_dialog (995) 给全队。
}

// MemberConfirm 处理 rpc_server_shajie_member_confirm。
// args = (is_use_item, 0, vote)；vote 取 1（同意）/ -1（拒绝）/ 0（客户端点
// 非 agree/refuse 按钮时的撤票），见 shajie_enter_panel 的
// on_agree_event / on_refuse_event / on_confirm_event。
//
// 当前**未实现撤回路径**：vote <= 0 的分支被忽略（直接 return），既不写 Confirm
// 也没有 Unconfirm，投票状态不变。原因是 VoteSession.Confirmed 是单向集合、
// VoteConfirmed 已是终态（vote.go confirmLocked 在该状态下拒绝再次确认），
// 要支持撤票需要新增 Unconfirm 并把状态回拨到 VoteInProgress，属后续任务。
// 也就是说 vote=0 目前对服务端是**无效果**的，而不是"撤回后重新等其余成员"。
type MemberConfirm struct {
	VM *fs2server.VoteManager
	TM *fs2server.TeamManager
}

func (h MemberConfirm) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	vote, ok := argInt32(args, 2)
	if ok && vote <= 0 {
		// 拒绝（-1）与撤票（0）：未实现撤票路径，忽略本次包，状态不变。
		// 要真正回退需要撤票路径（Unconfirm + 状态回拨），Task 15 未覆盖，
		// 见报告 concerns。
		return
	}
	h.VM.Confirm(a.UID, team.ID)
	// TODO(P2): 广播 rpc_client_shajie_member_confirm (993) 给全队。
}

// FinishVote 处理 rpc_server_shajie_finish_vote：队长收票。
type FinishVote struct {
	VM *fs2server.VoteManager
	TM *fs2server.TeamManager
}

func (h FinishVote) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	h.VM.Finish(a.UID, team.ID)
}

// CancelVote 处理 rpc_server_shajie_cancel_vote：只有队长能取消。
type CancelVote struct {
	VM *fs2server.VoteManager
	TM *fs2server.TeamManager
}

func (h CancelVote) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	h.VM.Cancel(a.UID, team.ID)
	// TODO(P2): 广播 rpc_client_shajie_close_vote_dialog (992) 给全队。
}

// EnterCopy 处理 rpc_client_enter_copy：队长进本，成功后全队切场景。
// 服务端准入（状态 + 全员确认）在 VoteManager.EnterCopy 内完成。
type EnterCopy struct {
	VM *fs2server.VoteManager
	TM *fs2server.TeamManager
}

func (h EnterCopy) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.VM.EnterCopy(a.UID, team.ID) {
		return // 非队长 / 未收票 / 未全员确认
	}
	// TODO(P2): 实际切换场景到副本 —— 需要把全队成员的 SceneID 改成副本场景，
	// 并通过各成员 actor 的 In channel 投递场景切换 Msg（不在此处跨 goroutine
	// 直改 State）。CopyID 已落在 VoteSession.CopyID 上。
}

// RegisterVoteHandlers 把 copy/vote 的 5 条协议按名字注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败）。
func RegisterVoteHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, vm *fs2server.VoteManager, tm *fs2server.TeamManager) {
	if dispatch == nil || cfg == nil || vm == nil || tm == nil {
		return
	}
	handlers := map[string]Handler{
		"rpc_server_shajie_leader_setting": ShajieLeaderSetting{VM: vm, TM: tm},
		"rpc_server_shajie_member_confirm": MemberConfirm{VM: vm, TM: tm},
		"rpc_server_shajie_finish_vote":    FinishVote{VM: vm, TM: tm},
		"rpc_server_shajie_cancel_vote":    CancelVote{VM: vm, TM: tm},
		"rpc_client_enter_copy":            EnterCopy{VM: vm, TM: tm},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
