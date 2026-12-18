package handlers

// team_join.go —— 入队与处理器注册（由 team.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	proto "fs2server/internal/protocol"
	"fs2server/internal/validate"
	"log"
	"strings"

	"fs2server"
)

// TeamTryJoin 处理 rpc_server_team_try_join_team（363）。args[0] = **teamid**
// （客户端 teampanel 送 `self._team_task_info[select_id+1].teamid`，不是队长 uid）。
// 申请语义：写入 Pending 等队长 343/355 审批；无独立应答帧（申请人是否入队
// 由 343 后的 339 广播体现）。重复申请/满员/已在队静默拒绝。
//
// 真机修正（2026-12-04）：客户端点「申请」后只发 363、**本地没有任何反馈**，
// 申请是否到达全看服务端。原实现只写 Pending 不通知任何人，队长端也收不到 ——
// 表现就是"点了没反应、另一个号收不到申请"。这里补两件事：
//  1. 申请成功 → 主动把最新 336 推给队长：客户端 rpc_client_req_list 会触发
//     request_list_change 监听（panel2/team/teampanel.lua.dec:1100），自动弹
//     friend.new_team_message_panel 并打开申请列表；
//  2. 无论成功/失败都给申请人一条 CHANNEL_MSG 弹窗提示（同客户端
//     "请选择一支队伍"用的 channel/poptype），让点击有确定反馈。
type TeamTryJoin struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamTryJoin) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_try_join_team", args, 1, 1) {
		return
	}
	teamID, ok := guardInt32(a, "rpc_server_team_try_join_team", args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	okAdd := h.TM.AddPending(uint32(teamID), a.UID)
	log.Printf("team: try_join uid=%d teamid=%d 结果=%v（false=队伍不存在/已满/已在队/重复申请）",
		a.UID, teamID, okAdd)

	if !okAdd {
		sendTeamTip(a, h.Cfg, "申请失败：队伍不存在、已满员，或你已在队伍中。")
		return
	}
	sendTeamTip(a, h.Cfg, "已提交入队申请，等待队长审批。")

	// 推 336 给队长（不是给申请人）。队伍可能刚被解散，取不到就跳过。
	//
	// 但只推 336 不够：客户端的 request_list_change 监听器注册在
	// request_list_panel.init 里，而该面板只在队长**首次点开申请列表**时才
	// 实例化。也就是说队长还没开过申请面板时，336 只会静默写进 team_data，
	// 界面上毫无提示——真机表现就是"另一个号收不到入队申请"。
	// 所以再补一条弹窗级 chat 提示，保证队长第一次也能感知。
	if t := h.TM.TeamByID(uint32(teamID)); t != nil {
		if leader := h.TM.World.ByUID(t.LeaderUID); leader != nil {
			if err := replyPlayerList(leader, h.Cfg, h.TM.PendingList(t.LeaderUID)); err != nil {
				log.Printf("team: try_join 推 336 给队长失败 teamid=%d leader=%d err=%v",
					teamID, t.LeaderUID, err)
			}
			name := ""
			if a.State != nil {
				name = a.State.Name
			}
			if name == "" {
				name = fmt.Sprintf("玩家%d", a.UID)
			}
			sendTeamTip(leader, h.Cfg, name+" 申请加入你的队伍，打开队伍面板可审批。")
		}
	}
}

// sendTeamTip 给单个玩家发一条弹窗级系统提示。
// 走 S2C 387 rpc_client_chat（chat_t 5 字段），channel=12（CHANNEL_MSG）、
// poptype=1 —— 与客户端本地 `rpc_client_chat(ctx, {... poptype = 1, channel = CHANNEL_MSG})`
// 的"请选择一支队伍"完全同款，保证只弹提示、不污染聊天频道。
func sendTeamTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, msg string) {
	if a == nil || cfg == nil || msg == "" {
		return
	}
	fi := cfg.ByName("rpc_client_chat")
	if fi == nil {
		return
	}
	_ = Send(a, cfg, fi.ID, []interface{}{chatTMap(ChatMsg{
		Channel: ChannelMsg,
		PopType: 1,
	}, msg)})
}

// TeamGetReqList 处理 rpc_server_get_req_list（349）。arg_count 1 无实参；
// 队长打开申请面板时拉取，应答 336 req_list（players 升序）。
type TeamGetReqList struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamGetReqList) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_get_req_list", args, 0, 0) {
		return
	}
	_ = replyPlayerList(a, h.Cfg, h.TM.PendingList(a.UID))
}

// TeamClearReqList 处理 rpc_server_clear_req_list（346）。arg_count 1 无实参；
// 清空 Pending 后回一帧空 336，让面板的申请列表确定性地清零。
type TeamClearReqList struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamClearReqList) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_clear_req_list", args, 0, 0) {
		return
	}
	h.TM.ClearPending(a.UID)
	_ = replyPlayerList(a, h.Cfg, nil)
}

// RegisterTeamHandlers 把组队相关 handler 按名字注册进 dispatch 表。
// hooks 注入暂离/召唤/归队需要的 Server 能力（S1-18/19；nil 回调=能力不可用，
// 见 TeamBattleHooks）。找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败）。
// BroadcastTeamState 给 uid 所在队伍广播 342 暂离 + 339 队伍面板（S4-6）。
// 供根包在"战斗中逃跑/掉线退出"后经 Server.TeamStatePush 注入钩子调用——
// 根包不能反向 import handlers，339/342 的封包与广播只在本包有。
func BroadcastTeamState(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uid uint32) {
	if cfg == nil || tm == nil {
		return
	}
	team := tm.ByUID(uid)
	if team == nil {
		return
	}
	uids := tm.MemberUIDs(uid)
	broadcastTempLeave(cfg, tm, uid, uids)
	broadcastTeamInfo(cfg, tm, team.ID, uids)
}

// ReplayTeamInfo 登录后把玩家所在队伍的 290+339 补发给本人，并补 341/335。
// 客户端重登后 team_data 是空的，不补发就队伍面板空白、队员头像不显示、
// 队长按钮状态错误；同时刷新成员快照并通知队友，保证名字/等级/坐标最新。
// 由根包 Server.TeamReplay 注入调用（根包不能反向 import handlers）。
func ReplayTeamInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager) {
	if a == nil || cfg == nil || tm == nil {
		return
	}
	team := tm.ByUID(a.UID)
	if team == nil {
		return
	}
	// 重登后先用最新 State 刷新快照，再补发面板：离线期间名字/等级/坐标可能已被
	// 存档改写，339 读的是 TeamMember 而不是 State。
	tm.RefreshMember(a.UID)
	if err := sendTeamInfo(a, cfg, tm, team.ID); err != nil {
		log.Printf("team: 登录补发 339 失败 uid=%d teamid=%d err=%v", a.UID, team.ID, err)
	}
	if a.State != nil {
		_ = sendTeamMemberPos(a, cfg, tm, a.State.SceneID)
	}
	sendCaptainRecommandedTo(a, cfg)
	// 队友侧刷新：让他们的队伍面板看到重登者的最新名字/等级/坐标。
	for _, uid := range tm.MemberUIDs(a.UID) {
		if uid == a.UID {
			continue
		}
		if other := tm.World.ByUID(uid); other != nil {
			if err := sendTeamInfo(other, cfg, tm, team.ID); err != nil {
				log.Printf("team: 登录刷新队友 339 失败 uid=%d err=%v", uid, err)
			}
		}
	}
}

// TeamChangeLeader 处理 rpc_server_change_leader（345）。args[0] = 新队长 uid。
// 仅当前队长可发；成功后全队刷新 339，再发 335 让客户端切换“设为队长/自荐”按钮。
type TeamChangeLeader struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamChangeLeader) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_change_leader", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_change_leader", args, 0, 1, validate.MaxInt32)
	if !ok || uint32(target) == a.UID {
		return
	}
	if !h.TM.TransferLeader(a.UID, uint32(target)) {
		log.Printf("team: 345 变更队长被拒 uid=%d target=%d（非队长/目标不在队）", a.UID, target)
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastCaptainRecommanded(h.Cfg, h.TM, uids)
	log.Printf("team: 345 队长变更 uid=%d -> %d team=%d", a.UID, target, team.ID)
}

// TeamInvite 处理 rpc_server_invite_member（350）。args[0] = 目标 uid。
// 仅队长可发；目标必须在线、不在任何队伍、本队未满，且没有开启“拒绝组队邀请”
// （556/534 的 no_group_invite）。客户端没有普通组队的接受弹窗，该开关是目标方
// 唯一的准入控制，不能无视。
type TeamInvite struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamInvite) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_invite_member", args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, "rpc_server_invite_member", args, 0, 1, validate.MaxInt32)
	if !ok || uint32(target) == a.UID {
		return
	}
	tuid := uint32(target)
	team := h.TM.ByUID(a.UID)
	if team == nil || !h.TM.IsLeader(a.UID) {
		sendTeamTip(a, h.Cfg, "只有队长可以邀请队员。")
		return
	}
	tActor := h.TM.World.ByUID(tuid)
	if tActor == nil || tActor.State == nil {
		sendTeamTip(a, h.Cfg, "对方不在线，无法邀请。")
		return
	}
	if h.TM.ByUID(tuid) != nil {
		sendTeamTip(a, h.Cfg, "对方已在队伍中。")
		return
	}
	if len(h.TM.MemberUIDs(a.UID)) >= fs2server.TeamMaxSize {
		sendTeamTip(a, h.Cfg, "队伍已满，无法邀请。")
		return
	}
	if tActor.State.FriendConfig.NoGroupInvite != 0 {
		sendTeamTip(a, h.Cfg, "对方已开启“拒绝组队邀请”。")
		return
	}
	if !h.TM.HandleJoin(tuid, a.UID) {
		sendTeamTip(a, h.Cfg, "邀请失败：对方无法加入队伍。")
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
	sendPlayerLockTo(tActor, h.Cfg, 0)
	if leader := h.TM.World.ByUID(team.LeaderUID); leader != nil {
		sendGotoLeader(tActor, h.Cfg, leader)
	}
	targetName := tActor.State.Name
	if targetName == "" {
		targetName = fmt.Sprintf("玩家%d", tuid)
	}
	inviterName := ""
	if a.State != nil {
		inviterName = a.State.Name
	}
	if inviterName == "" {
		inviterName = fmt.Sprintf("玩家%d", a.UID)
	}
	sendTeamTip(a, h.Cfg, "已邀请 "+targetName+" 加入队伍。")
	sendTeamTip(tActor, h.Cfg, inviterName+" 邀请你加入了队伍。")
	log.Printf("team: 350 邀请入队 leader=%d target=%d team=%d", a.UID, tuid, team.ID)
}

// TeamRecommendCaptain 处理 rpc_server_recommand_captain（354）。
// B1：队长离线或暂离时，自荐者直接继任；队长在线且正常时只把 335/提示发给
// 队长，由其用 345 决定。客户端“自荐队长”按钮在暂离成员上会被禁用，服务端
// 仍做完整校验，防伪造包。
type TeamRecommendCaptain struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamRecommendCaptain) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_recommand_captain", args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if h.TM.IsLeader(a.UID) {
		sendTeamTip(a, h.Cfg, "你已经是队长。")
		return
	}
	if st, ok := h.TM.MemberStateOf(a.UID); !ok || st != fs2server.TeamMemberNormal {
		sendTeamTip(a, h.Cfg, "暂离状态不能自荐队长。")
		return
	}
	leaderUID := h.TM.LeaderOf(a.UID)
	leaderState, leaderInTeam := h.TM.MemberStateOf(leaderUID)
	leaderOffline := h.TM.World.ByUID(leaderUID) == nil
	leaderTemp := leaderInTeam && leaderState == fs2server.TeamMemberTempLeave
	if leaderOffline || leaderTemp {
		if !h.TM.TransferLeader(leaderUID, a.UID) {
			sendTeamTip(a, h.Cfg, "自荐失败，请稍后重试。")
			return
		}
		uids := h.TM.MemberUIDs(a.UID)
		broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
		broadcastTeamMemberPos(h.Cfg, h.TM, uids)
		broadcastCaptainRecommanded(h.Cfg, h.TM, uids)
		sendPlayerLockTo(a, h.Cfg, 0)
		sendTeamTip(a, h.Cfg, "队长已离线/暂离，你已成为队长。")
		log.Printf("team: 354 自荐继任 uid=%d 原队长=%d team=%d", a.UID, leaderUID, team.ID)
		return
	}
	if leader := h.TM.World.ByUID(leaderUID); leader != nil {
		sendCaptainRecommandedTo(leader, h.Cfg)
		name := ""
		if a.State != nil {
			name = a.State.Name
		}
		if name == "" {
			name = fmt.Sprintf("玩家%d", a.UID)
		}
		sendTeamTip(leader, h.Cfg, name+" 自荐担任队长，可在队伍面板设为队长。")
	}
	sendTeamTip(a, h.Cfg, "已通知队长。")
}

// TeamChangePos 处理 rpc_server_team_change_pos（358）。
// 参数 (teamid, from_pos, to_pos)，客户端已把界面槽位减 1。仅队长可操作。
type TeamChangePos struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamChangePos) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_change_pos", args, 3, 3) {
		return
	}
	teamID, okID := guardInt32(a, "rpc_server_team_change_pos", args, 0, 1, validate.MaxInt32)
	from, okFrom := guardInt32(a, "rpc_server_team_change_pos", args, 1, 0, int32(fs2server.TeamMaxSize)-1)
	to, okTo := guardInt32(a, "rpc_server_team_change_pos", args, 2, 0, int32(fs2server.TeamMaxSize)-1)
	if !okID || !okFrom || !okTo {
		return
	}
	if !h.TM.SwapMemberPos(a.UID, uint32(teamID), from, to) {
		log.Printf("team: 358 换位被拒 uid=%d team=%d from=%d to=%d", a.UID, teamID, from, to)
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
	log.Printf("team: 358 换位 uid=%d team=%d %d<->%d", a.UID, teamID, from, to)
}

// TeamChangeTaskInfo 处理 rpc_server_team_change_team_task_info（359）。
// 参数 (main_type, sub_type, name)；仅队长可改，名称去首尾空格后 1..32 字符。
type TeamChangeTaskInfo struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamChangeTaskInfo) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_change_team_task_info", args, 3, 3) {
		return
	}
	main, okMain := guardInt32(a, "rpc_server_team_change_team_task_info", args, 0, validate.MinInt32, validate.MaxInt32)
	sub, okSub := guardInt32(a, "rpc_server_team_change_team_task_info", args, 1, validate.MinInt32, validate.MaxInt32)
	name, okName := guardString(a, "rpc_server_team_change_team_task_info", args, 2, 256, true)
	if !okMain || !okSub || !okName {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		sendTeamTip(a, h.Cfg, "队伍名称不能为空。")
		return
	}
	if len([]rune(name)) > 32 {
		sendTeamTip(a, h.Cfg, "队伍名称不能超过 32 个字。")
		return
	}
	if !h.TM.UpdateTeamInfo(a.UID, name, main, sub) {
		sendTeamTip(a, h.Cfg, "只有队长可以修改队伍信息。")
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, h.TM.MemberUIDs(a.UID))
	log.Printf("team: 359 修改队伍信息 uid=%d team=%d name=%q main=%d sub=%d",
		a.UID, team.ID, name, main, sub)
}

// TeamMemberBuffInfo 处理 rpc_server_team_member_buff_info（361）。
// 参数 (site 1..5, buff_type)；site 直接对应客户端 member_windows 下标。
// 当前没有真元蛊/任我行/逍遥游的剩余时间数据源，timeleft 恒 0，仅保证 tooltip
// 链路可走通；后续有数据时只改这里。
type TeamMemberBuffInfo struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h TeamMemberBuffInfo) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_team_member_buff_info", args, 2, 2) {
		return
	}
	site, okSite := guardInt32(a, "rpc_server_team_member_buff_info", args, 0, 1, int32(fs2server.TeamMaxSize))
	buffType, okType := guardInt32(a, "rpc_server_team_member_buff_info", args, 1, 0, validate.MaxInt32)
	if !okSite || !okType {
		return
	}
	if _, ok := h.TM.MemberAtPos(a.UID, site-1); !ok {
		return
	}
	if err := sendMemberBuffInfo(a, h.Cfg, site, buffType, 0); err != nil {
		log.Printf("team: 340 发送失败 uid=%d site=%d type=%d err=%v", a.UID, site, buffType, err)
	}
}

// TeamReturnTeamItem 处理 rpc_server_return_team_item（357）：暂离成员消耗
// 千里土行符（ZH00414）瞬间归队。先校验道具再传送，传送成功后才扣道具，
// 避免扣了道具却卡在旧场景。
type TeamReturnTeamItem struct {
	TM    *fs2server.TeamManager
	Cfg   *proto.RpcConfig
	Hooks TeamBattleHooks
}

func (h TeamReturnTeamItem) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_return_team_item", args, 0, 0) {
		return
	}
	if h.Hooks.inBattle(a.UID) {
		sendTeamTip(a, h.Cfg, "战斗中无法归队。")
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil || h.TM.IsLeader(a.UID) {
		return
	}
	if st, ok := h.TM.MemberStateOf(a.UID); !ok || st != fs2server.TeamMemberTempLeave {
		sendTeamTip(a, h.Cfg, "当前不在暂离状态。")
		return
	}
	a.State.NormalizeBag()
	var have uint32
	for _, stack := range a.State.BagStacks {
		if stack.CType == returnTeamItemCType {
			have += stack.Amount
		}
	}
	if have == 0 {
		sendTeamTip(a, h.Cfg, "千里土行符不足。")
		return
	}
	leader := h.TM.World.ByUID(h.TM.LeaderOf(a.UID))
	if leader == nil || leader.State == nil {
		sendTeamTip(a, h.Cfg, "队长不在线，无法归队。")
		return
	}
	if h.Hooks.ReenterSceneFor == nil ||
		!h.Hooks.ReenterSceneFor(a.UID, leader.State.SceneID, leader.State.PosX, leader.State.PosY) {
		sendTeamTip(a, h.Cfg, "归队失败，请稍后重试。")
		return
	}
	if err := ConsumeItem(a, h.Cfg, returnTeamItemCType, 1); err != nil {
		log.Printf("team: 357 扣土行符失败 uid=%d err=%v", a.UID, err)
	}
	if !h.TM.HandleReturnTeam(a.UID) {
		return
	}
	uids := h.TM.MemberUIDs(a.UID)
	broadcastTeamInfo(h.Cfg, h.TM, team.ID, uids)
	broadcastTeamMemberPos(h.Cfg, h.TM, uids)
	sendPlayerLockTo(a, h.Cfg, 0)
	sendTeamTip(a, h.Cfg, "千里土行符生效，已回到队长身边。")
	log.Printf("team: 357 土行符归队 uid=%d team=%d", a.UID, team.ID)
}

func RegisterTeamHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, tm *fs2server.TeamManager, hooks TeamBattleHooks) {
	if dispatch == nil || cfg == nil || tm == nil {
		return
	}
	handlers := map[string]Handler{
		"rpc_server_create_team":           TeamCreate{TM: tm, Cfg: cfg},
		"rpc_server_create_team_with_info": TeamCreateWithInfo{TM: tm, Cfg: cfg},
		"rpc_server_join_team":             TeamJoin{TM: tm, Cfg: cfg},
		"rpc_server_leave_team":            TeamLeave{TM: tm, Cfg: cfg},
		"rpc_server_accept_player":         TeamAccept{TM: tm, Cfg: cfg},
		"rpc_server_refuse_player":         TeamRefuse{TM: tm, Cfg: cfg},
		"rpc_server_kick_member":           TeamKick{TM: tm, Cfg: cfg},
		"rpc_server_team_member_pos":       TeamMemberPos{TM: tm, Cfg: cfg},
		"rpc_server_temp_leave":            TeamTempLeave{TM: tm, Cfg: cfg, Hooks: hooks},
		"rpc_server_call_back_member":      TeamCallBackMember{TM: tm, Cfg: cfg, Hooks: hooks},
		"rpc_server_return_team":           TeamReturnTeam{TM: tm, Cfg: cfg, Hooks: hooks},
		"rpc_server_team_fetch_page":       TeamFetchPage{TM: tm, Cfg: cfg},
		"rpc_server_team_try_join_team":    TeamTryJoin{TM: tm, Cfg: cfg},
		"rpc_server_get_req_list":          TeamGetReqList{TM: tm, Cfg: cfg},
		"rpc_server_clear_req_list":        TeamClearReqList{TM: tm, Cfg: cfg},
		// 第二批：组队核心补全
		"rpc_server_change_leader":              TeamChangeLeader{TM: tm, Cfg: cfg},
		"rpc_server_invite_member":              TeamInvite{TM: tm, Cfg: cfg},
		"rpc_server_recommand_captain":          TeamRecommendCaptain{TM: tm, Cfg: cfg},
		"rpc_server_return_team_item":           TeamReturnTeamItem{TM: tm, Cfg: cfg, Hooks: hooks},
		"rpc_server_team_change_pos":            TeamChangePos{TM: tm, Cfg: cfg},
		"rpc_server_team_change_team_task_info": TeamChangeTaskInfo{TM: tm, Cfg: cfg},
		"rpc_server_team_member_buff_info":      TeamMemberBuffInfo{TM: tm, Cfg: cfg},
		// 组队阵法（module/fight/lineup）：阵法面板 1071/1072 → 1070/1069，
		// 队长改阵同时更新队伍阵法并广播 339。
		"rpc_server_lineup_info":        LineupInfo{Cfg: cfg},
		"rpc_server_lineup_set_default": LineupSetDefault{TM: tm, Cfg: cfg},
	}
	for name, h := range handlers {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
