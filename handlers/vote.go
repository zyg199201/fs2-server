package handlers

import (
	"fs2server"
	"fs2server/internal/protocol"
	shajiepkg "fs2server/internal/shajie"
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
	VM  *fs2server.VoteManager
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig // E3：995 广播要封包
	// Sel 可选：E4 的 661 选中项存储（Record 副本权威名/diff/step）。注入后起票时
	// 从 Get(a.UID) 取 Name 写入 VoteSession.CopyName，供 995 的 shajie_name 回填
	// （客户端预贴 loading 图依赖它）。nil = 无权威源，995 shajie_name 留空串。
	Sel *shajiepkg.ShajieSelectionManager
	// Data 可选：副本权威主表。995 的 enable_difficults 从该副本 ExpByDifficulty
	// 的 key 生成；nil 时难度按钮全禁用（真机"无法选择难度"），故生产必须注入。
	Data *fs2server.ShajieDataFile
}

func (h ShajieLeaderSetting) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return // 未组队不能起票
	}
	difficult, rewardMethod, parsedCopyID, ok := parseShajieLeaderSettingArgs(a, "rpc_server_shajie_leader_setting", args)
	if !ok {
		return
	}

	// 真机根因（2026-12-04 21:56）：客户端投票面板点「确认设置」改难度时**也发 999**，
	// 不是重新起票。原实现无条件 StartVote，直接覆盖已有 session → 副本名、copyID
	// 与队员已确认状态全被清空：995 的 shajie_name/enable_difficults 变空（队员看不到
	// 神话难度），998 收票时 name="" 直接拒绝进本（点按钮没反应）。
	// 正确语义：没有进行中的投票才起票；已有投票只更新参数并重新广播 995。
	//
	// 权威名与关卡来自 E4 selection（661 玩家选副本时 Record）；难度优先取
	// 起票面板的 difficult（玩家在投票窗改过的值），否则用 661 查询面板的 Diff。
	// 已有投票时保留其副本名/关卡/copyID，绝不被 999 的参数覆盖成空。
	name, step, oldDiff := h.VM.Selection(team.ID)
	copyID := h.VM.CopyID(team.ID)
	if h.Sel != nil {
		if sel, ok := h.Sel.Get(a.UID); ok && sel.Name != "" {
			if name == "" {
				name = sel.Name
			}
			if step <= 0 {
				step = sel.Step
			}
			if difficult == "" {
				difficult = sel.Diff
			}
		}
	}
	if difficult == "" {
		difficult = oldDiff
	}
	// 【单人杀劫】人数下限由副本权威数据决定：shajie_data.json 的 solo=true 时
	// 1 人队伍也能起票（官方口径「梦境朝歌：单人完成」）；其余副本仍是 2 人。
	// 必须先拿到副本名再起票，否则 999 首次起票（此时 session 还不存在）会把
	// 单人副本误按 2 人下限拒绝。
	minMembers := 2
	if h.Data != nil && h.Data.SoloCopy(name) {
		minMembers = 1
	}
	st := h.VM.State(team.ID)
	if st == fs2server.VoteNotStarted || st == fs2server.VoteFinished {
		if !h.VM.StartVoteWithMin(team.ID, team, minMembers) {
			return // 人数不足（多人副本仍要求 >=2 人）
		}
	}
	if name != "" {
		h.VM.SetCopyName(team.ID, name)
	}
	h.VM.SetSelection(team.ID, step, difficult)
	// 把解析出的 copy_id 落到 session 上，供后续封包/进本使用（兼容旧调用方传 int32 的形状）。
	if parsedCopyID > 0 {
		copyID = parsedCopyID
	}
	if copyID > 0 {
		h.VM.SetCopyID(team.ID, copyID)
	}
	// E3：起票成功后广播 995 给全队（弹投票窗）。Data 提供可用难度列表，
	// 客户端据此 enable 难度按钮（空列表会导致无法选择难度）。
	broadcastPopVoteDialog(h.Cfg, h.TM, h.VM, h.Data, a.UID, difficult, rewardMethod)
}

// MemberConfirm 处理 rpc_server_shajie_member_confirm。
// arg_count 虽写 3，但 UnpackCall 从 ArgList 第 2 项起解，实际只产出
// args[0]=is_use_item、args[1]=is_confirm 两个值；vote 取 1（同意）/ -1（拒绝）/
// 0（客户端点非 agree/refuse 按钮时的撤票），见 shajie_enter_panel 的
// on_agree_event / on_refuse_event / on_confirm_event。
//
// 当前**未实现撤回路径**：vote <= 0 的分支被忽略（直接 return），既不写 Confirm
// 也没有 Unconfirm，投票状态不变。原因是 VoteSession.Confirmed 是单向集合、
// VoteConfirmed 已是终态（vote.go confirmLocked 在该状态下拒绝再次确认），
// 要支持撤票需要新增 Unconfirm 并把状态回拨到 VoteInProgress，属后续任务。
// 也就是说 vote=0 目前对服务端是**无效果**的，而不是"撤回后重新等其余成员"。
type MemberConfirm struct {
	VM  *fs2server.VoteManager
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig // E3：993 广播要封包
}

func (h MemberConfirm) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_shajie_member_confirm", args, 2, 2) {
		return
	}
	if _, ok := guardInt32(a, "rpc_server_shajie_member_confirm", args, 0, 0, 1); !ok {
		return
	}
	// 1000 只上送 (is_use_item, is_confirm) 两参，vote 在 args[1]。
	vote, ok := guardInt32(a, "rpc_server_shajie_member_confirm", args, 1, -1, 1)
	if !ok {
		return
	}
	if vote <= 0 {
		// 拒绝（-1）与撤票（0）：未实现撤票路径，忽略本次包，状态不变。
		// 要真正回退需要撤票路径（Unconfirm + 状态回拨），Task 15 未覆盖，
		// 见报告 concerns。
		return
	}
	if !h.VM.Confirm(a.UID, team.ID) {
		return // 非成员/终态拒绝：确认未生效，不广播
	}
	// E3：确认成功 → 993 广播(player_id=a.UID, result=1) 给全队。
	broadcastMemberConfirm(h.Cfg, h.TM, a.UID, a.UID, 1)
}

// EnterCopyHook 是 998 收票成功后的进本编排扩展点。
// 真正的切场景（991 loading + 28）与开战要操作 Server/场景域，handlers 包
// 不能直接做；由 main.go 注入闭包完成。返回 false 表示编排失败（如副本配置
// 缺失），handler 不重复发 992 之外的包。
type EnterCopyHook func(teamID, leaderUID uint32) bool

// FinishVote 处理 rpc_server_shajie_finish_vote：队长收票。
// E4：收票成功后调 EnterCopyHook 编排进本（客户端 btn_enter 走的就是 998）。
type FinishVote struct {
	VM      *fs2server.VoteManager
	TM      *fs2server.TeamManager
	OnEnter EnterCopyHook
}

func (h FinishVote) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_shajie_finish_vote", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.VM.Finish(a.UID, team.ID) {
		return // 未全员确认/非队长：拒绝，不发任何进本包
	}
	if h.OnEnter != nil {
		h.OnEnter(team.ID, a.UID)
	}
}

// CancelVote 处理 rpc_server_shajie_cancel_vote：只有队长能取消。
type CancelVote struct {
	VM  *fs2server.VoteManager
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig // E3：992 广播要封包
}

func (h CancelVote) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_shajie_cancel_vote", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.VM.Cancel(a.UID, team.ID) {
		return // 非队长/无投票：取消未生效，不广播
	}
	// E3：取消成功 → 992 广播关闭弹窗给全队。
	broadcastCloseVoteDialog(h.Cfg, h.TM, a.UID)
}

// EnterCopy 处理 rpc_client_enter_copy：队长进本，成功后全队切场景。
// 服务端准入（状态 + 全员确认）在 VoteManager.EnterCopy 内完成。
type EnterCopy struct {
	VM  *fs2server.VoteManager
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig // E3：992 广播要封包
}

func (h EnterCopy) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.VM == nil || h.TM == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_client_enter_copy", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.VM.EnterCopy(a.UID, team.ID) {
		return // 非队长 / 未收票 / 未全员确认
	}
	// E3：进本成功 → 992 广播关闭弹窗给全队（投票流程结束）。
	broadcastCloseVoteDialog(h.Cfg, h.TM, a.UID)
	// TODO(P2): 实际切换场景到副本 —— 需要把全队成员的 SceneID 改成副本场景，
	// 并通过各成员 actor 的 In channel 投递场景切换 Msg（不在此处跨 goroutine
	// 直改 State）。CopyID 已落在 VoteSession.CopyID 上。
}

// RegisterVoteHandlers 把 copy/vote 的 5 条协议按名字注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败）。
func RegisterVoteHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, vm *fs2server.VoteManager, tm *fs2server.TeamManager, sel ...*shajiepkg.ShajieSelectionManager) {
	var selMgr *shajiepkg.ShajieSelectionManager
	if len(sel) > 0 {
		selMgr = sel[0]
	}
	RegisterVoteHandlersFull(dispatch, cfg, vm, tm, nil, selMgr, nil)
}

// RegisterVoteHandlersWithData 是带副本权威数据的注册入口（生产用）。
// data 供 995 投票弹窗生成 enable_difficults；nil 时难度按钮全禁用。
// 保留 RegisterVoteHandlers 原签名兼容既有调用与测试。
func RegisterVoteHandlersWithData(dispatch map[int]Handler, cfg *proto.RpcConfig, vm *fs2server.VoteManager, tm *fs2server.TeamManager, data *fs2server.ShajieDataFile, sel ...*shajiepkg.ShajieSelectionManager) {
	var selMgr *shajiepkg.ShajieSelectionManager
	if len(sel) > 0 {
		selMgr = sel[0]
	}
	RegisterVoteHandlersFull(dispatch, cfg, vm, tm, data, selMgr, nil)
}

// RegisterVoteHandlersFull 是完整注册入口：data（995 难度列表）、sel（661
// 选中项快照）、enter（998 进本编排）三者都可在生产接线；nil 时行为退化到
// 旧版本，测试无需改动。
func RegisterVoteHandlersFull(dispatch map[int]Handler, cfg *proto.RpcConfig, vm *fs2server.VoteManager, tm *fs2server.TeamManager, data *fs2server.ShajieDataFile, sel *shajiepkg.ShajieSelectionManager, enter EnterCopyHook) {
	if dispatch == nil || cfg == nil || vm == nil || tm == nil {
		return
	}
	handlers := map[string]Handler{
		"rpc_server_shajie_leader_setting": ShajieLeaderSetting{VM: vm, TM: tm, Cfg: cfg, Sel: sel, Data: data},
		"rpc_server_shajie_member_confirm": MemberConfirm{VM: vm, TM: tm, Cfg: cfg},
		"rpc_server_shajie_finish_vote":    FinishVote{VM: vm, TM: tm, OnEnter: enter},
		"rpc_server_shajie_cancel_vote":    CancelVote{VM: vm, TM: tm, Cfg: cfg},
		"rpc_client_enter_copy":            EnterCopy{VM: vm, TM: tm, Cfg: cfg},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
