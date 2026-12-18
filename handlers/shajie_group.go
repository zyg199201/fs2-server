package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/shajie_group.go —— 乙阶段 E2（copy/group 646-659）+ E3 广播工具。
//
// 方向（rpc.cfg module:copy/group 与 module:copy/vote，客户端事实已逐包核对）：
//
//	S2C（下发，不进 dispatch）：
//	  646 rpc_client_group_invite_info      arg_count=2 → wire 1：group_invite_info_t(class117)
//	  647 rpc_client_group_update_energy    arg_count=3 → wire 2：(remain, total)
//	  648 rpc_client_group_update_info      arg_count=2 → wire 1：msg_group_info_t(class110)
//	  649 rpc_client_group_update_task_desc arg_count=3 → wire 2：(desc:string, state:int32)
//	  650 rpc_client_group_update_time      arg_count=2 → wire 1：(time:int32)
//	C2S（上行，注册到 dispatch）：
//	  655 rpc_server_group_invite_reponse   arg_count=5 → wire 4：(copy_id, leader_id, agree, is_check)
//	  656 rpc_server_group_invite_requset   arg_count=2 → wire 1：(target_uid)
//	  657 rpc_server_group_kick_member      arg_count=2 → wire 1：(target_uid)
//	  658 rpc_server_group_leave            arg_count=1 → wire 0（无实参）
//	  659 rpc_server_group_set_leader       arg_count=2 → wire 1：(target_uid)
//
// 函数名里的 reponse / requset 是 rpc.cfg 原样拼写（客户端与 cfg 一致），不可"纠正"。
//
// wire 值数 = arg_count-1（LoadRpcCfg 补 ctx 占位，PackCall/UnpackCall 从下标 2 起，
// 见 handlers/chat.go:32-47 / proto/rpc_codec.go:20-27）。struct 一律用 map 构造
// （packStruct 只接 map[string]interface{}，见 proto/rpc_codec.go:95-100）。
//
// 权威口径（绝不臆造）：
//   - 648 group_info 的 group_leader / members 取 TeamManager 快照；
//   - 646 invite_info 的 leader / members(uid/name/school) 取 TeamManager + World；
//   - 副本名（copy_name）、精力（update_energy）、任务描述（update_task_desc）、
//     时间（update_time）在玩家/队伍数据层没有权威源，回空串/0 并标注"待接入后续批次"；
//   - 994 member_susha_st（速通状态）无权威源，跳过不广播（见 shajie_vote 广播工具注释）。

const (
	fnClientGroupInviteInfo     = "rpc_client_group_invite_info"      // 646
	fnClientGroupUpdateEnergy   = "rpc_client_group_update_energy"    // 647
	fnClientGroupUpdateInfo     = "rpc_client_group_update_info"      // 648
	fnClientGroupUpdateTask     = "rpc_client_group_update_task_desc" // 649
	fnClientGroupUpdateTaskDesc = "rpc_client_group_update_task_desc" // 649（同义，测试引用）
	fnClientGroupUpdateTime     = "rpc_client_group_update_time"      // 650
	fnServerGroupInviteRsp      = "rpc_server_group_invite_reponse"   // 655
	fnServerGroupInviteResponse = "rpc_server_group_invite_reponse"   // 655（同义，测试引用）
	fnServerGroupInviteReq      = "rpc_server_group_invite_requset"   // 656
	fnServerGroupInviteRequest  = "rpc_server_group_invite_requset"   // 656（同义，测试引用）
	fnServerGroupKick           = "rpc_server_group_kick_member"      // 657
	fnServerGroupKickMember     = "rpc_server_group_kick_member"      // 657（同义，测试引用）
	fnServerGroupLeave          = "rpc_server_group_leave"            // 658
	fnServerGroupSetLeader      = "rpc_server_group_set_leader"       // 659

	// E3 广播（module:copy/vote）
	fnClientPopVoteDialog   = "rpc_client_shajie_pop_vote_dialog"   // 995
	fnClientMemberConfirm   = "rpc_client_shajie_member_confirm"    // 993
	fnClientCloseVoteDialog = "rpc_client_shajie_close_vote_dialog" // 992
)

// groupMemberMaps 按 339 Snapshot 同源的 pos 序（tm.MemberUIDs）构造
// class109 group_member_t[]（uid/state/detail_version）。state 取 TeamManager
// 权威成员状态，detail_version 与 339 一致（> 占位 0，逼客户端拉真详情）。
func groupMemberMaps(tm *fs2server.TeamManager, leaderUID uint32) []interface{} {
	uids := tm.MemberUIDs(leaderUID)
	out := make([]interface{}, 0, len(uids))
	for _, uid := range uids {
		state, ok := tm.MemberStateOf(uid)
		if !ok {
			state = fs2server.TeamMemberNormal
		}
		out = append(out, map[string]interface{}{
			"uid":            int32(uid),
			"state":          state,
			"detail_version": fs2server.PlayerDetailVersion,
		})
	}
	return out
}

// groupInviteMemberMaps 构造 class116 group_invite_member_t[]（uid/name/school）。
// name/school 取 World 的 PlayerState（权威）；school 用 SCHOOL_NAMES 映射为中文门派名。
// 成员离线或状态缺失时留空串——邀请面板展示用，不臆造门派。
func groupInviteMemberMaps(tm *fs2server.TeamManager, leaderUID uint32) []interface{} {
	uids := tm.MemberUIDs(leaderUID)
	out := make([]interface{}, 0, len(uids))
	for _, uid := range uids {
		name, school := "", ""
		if tm.World != nil {
			if a := tm.World.ByUID(uid); a != nil && a.State != nil {
				name = a.State.Name
				school = fs2server.SCHOOL_NAMES[a.State.School]
			}
		}
		out = append(out, map[string]interface{}{
			"uid":    int32(uid),
			"name":   name,
			"school": school,
		})
	}
	return out
}

// sendGroupInfo 给 a 发 648 group_update_info（wire 1 值：msg_group_info_t class110）。
// 字段：group_leader / members（权威）；copy_name 无权威源 → 空串，待接入后续批次。
func sendGroupInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32) error {
	return SendGroupInfoWithCopy(a, cfg, tm, teamID, "")
}

// SendGroupInfoWithCopy 是 648 的带副本名版本（E4 进本后刷新杀劫团面板）。
// copyName 来自 VoteSession/权威主表；空串时与 sendGroupInfo 完全等价。
func SendGroupInfoWithCopy(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32, copyName string) error {
	if a == nil || cfg == nil || tm == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateInfo)
	if fi == nil {
		return logMissing(fnClientGroupUpdateInfo)
	}
	team := tm.TeamByID(teamID)
	if team == nil {
		return nil
	}
	info := map[string]interface{}{
		"group_leader": int32(team.LeaderUID),
		"members":      groupMemberMaps(tm, team.LeaderUID),
		"copy_name":    copyName,
	}
	return Send(a, cfg, fi.ID, []interface{}{info})
}

// broadcastGroupInfo 给 uids 里每个在线成员发 648（刷新杀劫团面板成员列表）。
// 单人发失败只丢自己那帧，与 broadcastTeamInfo 同风格。
func broadcastGroupInfo(cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32, uids []uint32) {
	BroadcastGroupInfoWithCopy(cfg, tm, teamID, uids, "")
}

// BroadcastGroupInfoWithCopy 给 uids 每人发一帧带副本名的 648（E4 进本后用）。
func BroadcastGroupInfoWithCopy(cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32, uids []uint32, copyName string) {
	if cfg == nil || tm == nil || tm.World == nil {
		return
	}
	for _, uid := range uids {
		a := tm.World.ByUID(uid)
		if a == nil {
			continue
		}
		if err := SendGroupInfoWithCopy(a, cfg, tm, teamID, copyName); err != nil {
			log.Printf("shajie_group: 648 发送失败 uid=%d team=%d: %v", uid, teamID, err)
		}
	}
}

// SendGroupInfoEmpty 给离队者本人发一帧"空队伍"的 648（members 空数组、leader=0、
// copy_name 空串）。客户端 net/group.lua.dec:25-43 按 648.members 长度写 iInShajie，
// 离队者必须收到 members 为空的 648 才能把 iInShajie 清 0、主界面退本按钮消失。
// 字段口径与 sendGroupInfo 一致，导出供 E5 在 GroupLeaveHook / 跨包接线直接调用，
// 避免在 main 里用 handlers.Send 重复拼 map 造成字段漂移。
func SendGroupInfoEmpty(a *fs2server.PlayerActor, cfg *proto.RpcConfig) error {
	if a == nil || cfg == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateInfo)
	if fi == nil {
		return logMissing(fnClientGroupUpdateInfo)
	}
	info := map[string]interface{}{
		"group_leader": int32(0),
		"members":      []interface{}{}, // 空数组：客户端据此把 iInShajie 清 0
		"copy_name":    "",              // 无权威源，与 sendGroupInfo 口径一致
	}
	return Send(a, cfg, fi.ID, []interface{}{info})
}

// sendGroupUpdateEnergy / sendGroupUpdateTaskDesc / sendGroupUpdateTime 是 647/649/650
// 的封包入口，当前无权威源（回 0/空串，见各自注释），**不在组队状态变更时高频广播**：
// 客户端 set_time 会启动 2400 tick 倒计时循环（team_shajie.lua.dec:778），无权威的
// 0 值反复下发会重置/干扰它。等后续批次接入精力/任务/副本时限的权威源后，由明确的
// 事件（进本、副本结算、消耗精力）显式调用这三个入口，而不是搭 648 的广播车。

// sendGroupInviteInfo 给被邀请人 a 发 646 group_invite_info（wire 1 值：class117）。
// leader/members/name/school 是权威源；jingli/difficult/reward_method/process/
// can_use_haitang/CopyId/copy_name 在队伍数据层没有权威源，回 0/空串待接入后续批次。
func sendGroupInviteInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, teamID uint32) error {
	if a == nil || cfg == nil || tm == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupInviteInfo)
	if fi == nil {
		return logMissing(fnClientGroupInviteInfo)
	}
	team := tm.TeamByID(teamID)
	if team == nil {
		return nil
	}
	info := map[string]interface{}{
		"copy_name":       "", // 无权威源，待接入后续批次
		"jingli":          int32(0),
		"difficult":       "",
		"reward_method":   "",
		"leader":          int32(team.LeaderUID),
		"can_use_haitang": int32(0),
		"process":         "",
		"CopyId":          "",
		"members":         groupInviteMemberMaps(tm, team.LeaderUID),
	}
	return Send(a, cfg, fi.ID, []interface{}{info})
}

// sendGroupUpdateEnergy 647：(remain, total) 无副本上下文时的降级包装 → 0/0。
// 有副本权威数据时改用 SendGroupUpdateEnergyWithData（见下）。
func sendGroupUpdateEnergy(a *fs2server.PlayerActor, cfg *proto.RpcConfig) error {
	return SendGroupUpdateEnergyWithData(a, cfg, nil, "")
}

// SendGroupUpdateEnergyWithData 647：(remain, total)。
// 权威源：shajie_data.json 的 condition.energy（副本入场精力门槛，如冰冻岐山 30）作 total。
// remain = total - PlayerState.ShajieEnergyUsed（每关胜利按 Process[].Energy 累计扣减，
// 见 shajie_flow.go consumeEnergy），钳到 0 下限；旧档无该字段时为零值 = 满精力。
// data/copyName 任一缺失（起票路径尚未确定副本）→ 0/0 降级，不臆造。
func SendGroupUpdateEnergyWithData(a *fs2server.PlayerActor, cfg *proto.RpcConfig, data *fs2server.ShajieDataFile, copyName string) error {
	if a == nil || cfg == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateEnergy)
	if fi == nil {
		return logMissing(fnClientGroupUpdateEnergy)
	}
	remain, total := int32(0), int32(0)
	if copy := data.CopyByName(copyName); copy != nil {
		total = copy.Condition.Energy
		remain = total
		if a.State != nil {
			remain = total - a.State.ShajieEnergyUsed
			if remain < 0 {
				remain = 0
			}
		}
	}
	return Send(a, cfg, fi.ID, []interface{}{remain, total})
}

// sendGroupUpdateTaskDesc 649：(desc, state) 无副本/step 上下文时 → 空串/0。
func sendGroupUpdateTaskDesc(a *fs2server.PlayerActor, cfg *proto.RpcConfig) error {
	return SendGroupUpdateTaskDescWithData(a, cfg, nil, "", 0)
}

// SendGroupUpdateTaskDescWithData 649：(desc, state)。
// desc 权威源本可取 process[step-1].boss / quest，但 step 是 E4 ShajieSelection 的
// 选中关卡（E2 不持有）；无 step 上下文时不猜关卡 → 空串/0，注明来源缺失待接入。
// state=1 表示"完成"（客户端 set_task_info 只认 ==1），未完成恒 0。
func SendGroupUpdateTaskDescWithData(a *fs2server.PlayerActor, cfg *proto.RpcConfig, data *fs2server.ShajieDataFile, copyName string, step int32) error {
	if a == nil || cfg == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateTask)
	if fi == nil {
		return logMissing(fnClientGroupUpdateTask)
	}
	desc, state := "", int32(0)
	// step 缺失时不下发描述：不猜"当前第几关"，待 E4 selection 接线。
	if copy := data.CopyByName(copyName); copy != nil && copy.HasStep(step) {
		desc = copy.Process[step-1].Boss
	}
	return Send(a, cfg, fi.ID, []interface{}{desc, state})
}

// SendGroupUpdateTaskDescWithValues 是 649 的直接值版本（E4 逐关推进用）。
// desc 由权威 Process[step-1].Boss 或完成提示给出，state=1 表示本关完成
// （客户端 set_task_info 只认 ==1）。
func SendGroupUpdateTaskDescWithValues(a *fs2server.PlayerActor, cfg *proto.RpcConfig, desc string, state int32) error {
	if a == nil || cfg == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateTask)
	if fi == nil {
		return logMissing(fnClientGroupUpdateTask)
	}
	return Send(a, cfg, fi.ID, []interface{}{desc, state})
}

// sendGroupUpdateTime 650：(time) 无副本上下文 → 0。
func sendGroupUpdateTime(a *fs2server.PlayerActor, cfg *proto.RpcConfig) error {
	return SendGroupUpdateTimeWithData(a, cfg, nil, "")
}

// SendGroupUpdateTimeWithData 650：(time)。
// 权威源：shajie_data.json 的 time（副本限时，单位分钟，如冰冻岐山 240）。
// 客户端 set_time 会启动 2400 tick 倒计时并"先 stop 旧 timer 再建新"，重复下发只重置、
// 不叠加，故此处可安全回真值；data/copyName 缺失 → 0 降级。
func SendGroupUpdateTimeWithData(a *fs2server.PlayerActor, cfg *proto.RpcConfig, data *fs2server.ShajieDataFile, copyName string) error {
	if a == nil || cfg == nil {
		return nil
	}
	fi := cfg.ByName(fnClientGroupUpdateTime)
	if fi == nil {
		return logMissing(fnClientGroupUpdateTime)
	}
	minutes := int32(0)
	if copy := data.CopyByName(copyName); copy != nil {
		minutes = copy.Time
	}
	return Send(a, cfg, fi.ID, []interface{}{minutes})
}

// logMissing 统一记录 rpc.cfg 缺函数的错误（版本差异不硬失败）。
func logMissing(name string) error {
	log.Printf("shajie_group: rpc.cfg 缺 %s", name)
	return nil
}

// ---- C2S handler（655-659，桥接 TeamManager 现有状态方法） ----

// GroupInviteResponse 处理 655：被邀请人响应邀请。
// wire 4 值：args[0]=copy_id(string 未用)、args[1]=leader_id、args[2]=agree、args[3]=is_check。
// agree=1 → HandleJoin(a.UID, leader_id) 入队成功后全队刷 648；
// agree=0 → HandleRefuse 清 Pending（拒绝不改队伍成员表）。
type GroupInviteResponse struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h GroupInviteResponse) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerGroupInviteResponse, args, 4, 4) {
		return
	}
	if _, ok := guardString(a, fnServerGroupInviteResponse, args, 0, 128, true); !ok {
		return
	}
	leader, okL := guardInt32(a, fnServerGroupInviteResponse, args, 1, 1, validate.MaxInt32)
	agree, okA := guardInt32(a, fnServerGroupInviteResponse, args, 2, 0, 1)
	if _, ok := guardInt32(a, fnServerGroupInviteResponse, args, 3, validate.MinInt32, validate.MaxInt32); !ok {
		return
	}
	if !okL || !okA {
		return
	}
	if agree != 1 {
		h.TM.HandleRefuse(uint32(leader), a.UID)
		return
	}
	if !h.TM.HandleJoin(a.UID, uint32(leader)) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	broadcastGroupInfo(h.Cfg, h.TM, team.ID, h.TM.MemberUIDs(a.UID))
}

// GroupInviteRequest 处理 656：队长邀请目标入杀劫团。
// wire 1 值：args[0]=target_uid。桥接 AddPending（写入待响应队列）+ 给目标发 646 邀请面板。
// 现有 TeamManager 无独立"邀请"表，Pending 是邀请/申请的权威待办队列（见 team.go:109）。
type GroupInviteRequest struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h GroupInviteRequest) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerGroupInviteRequest, args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, fnServerGroupInviteRequest, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	tuid := uint32(target)
	if !h.TM.AddPending(team.ID, tuid) {
		return // 已在队/满员/重复邀请：不弹面板
	}
	if invitee := h.TM.World.ByUID(tuid); invitee != nil {
		if err := sendGroupInviteInfo(invitee, h.Cfg, h.TM, team.ID); err != nil {
			log.Printf("shajie_group: 646 邀请面板发送失败 uid=%d: %v", tuid, err)
		}
	}
}

// GroupKickMember 处理 657：队长踢人。wire 1 值：args[0]=target_uid。
// 语义等价 352（TeamKick），但 fid 不同——杀劫团面板走 657，必须独立注册；
// 底层复用 HandleKick，成功后刷 648 给剩余成员。
type GroupKickMember struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h GroupKickMember) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerGroupKickMember, args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, fnServerGroupKickMember, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.TM.HandleKick(a.UID, uint32(target)) {
		return
	}
	broadcastGroupInfo(h.Cfg, h.TM, team.ID, h.TM.MemberUIDs(a.UID))
}

// GroupLeaveHook 是 658 后的可选扩展点（回城用）。
// 需把玩家送回副本 ExitPos（pid=28），属 Server/场景域，handlers 不能直接
// 操作；由接线层注入回调（拿到玩家 actor + 队伍快照后自行处理），nil = 不启用。
// 真退队与副本内暂离共用此签名，但语义由接线层区分：
//   - OnLeave（真退队，非副本）：清副本进度 + 回 ExitPos；
//   - OnTempLeave（副本内暂离）：只回 ExitPos，**不清副本进度**。
type GroupLeaveHook func(a *fs2server.PlayerActor, team *fs2server.Team)

// GroupLeave 处理 658：成员离队。wire 0 值（无实参，不读 args）。
//
// 三条互斥分支（用户拍板方案，服务端按「该玩家是否在副本中 + 是否已暂离」判断）：
//   - 在副本中且**未暂离**：改**暂离**语义——不删队伍成员（只把成员状态置 -1）、
//     不清副本进度，回 ExitPos；队长暂离时把队长位交给 2P（见
//     TransferLeaderOnTempLeave）。客户端 iInShajie 由 648.members 数量决定
//     （net/group.lua.dec:34-38），成员仍在则退本按钮保留，点杨戬可重进。
//   - 在副本中且**已暂离**：真退出——清副本进度 + 退队 + 空 648。
//     即「在副本内必须先暂离，处于暂离状态才能真正退出副本」。
//   - 不在副本中：保持原「真退队」行为（等价 353），HandleLeave + 空 648。
//
// 未组队时拒绝并给弹窗提示，避免客户端按钮仍在却静默无反应。
type GroupLeave struct {
	TM      *fs2server.TeamManager
	Cfg     *proto.RpcConfig
	OnLeave GroupLeaveHook // 真退队回城扩展点（清进度 + ExitPos），nil 时跳过
	// OnTempLeave 是副本内暂离的回城扩展点：只送回 ExitPos，保留副本进度。
	// nil 时暂离仍然生效（仅状态变更），便于未接线环境测试。
	OnTempLeave GroupLeaveHook
}

// inShajieCopy 判断离开请求的发起者当前是否拥有副本身份。
// PlayerState.ShajieCopyName 是服务端持久化的权威字段：进本由 persistState 落库，
// 暂离刻意不清，所以「暂离后仍在副本中」也靠它识别（配合成员状态区分暂离/真退出）。
func (h GroupLeave) inShajieCopy(a *fs2server.PlayerActor) bool {
	return a != nil && a.State != nil && a.State.ShajieCopyName != ""
}

// isTempLeave 判断 uid 当前是否处于暂离（-1）状态。
func (h GroupLeave) isTempLeave(uid uint32) bool {
	state, ok := h.TM.MemberStateOf(uid)
	return ok && state == fs2server.TeamMemberTempLeave
}

func (h GroupLeave) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerGroupLeave, args, 0, 0) {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		// 未组队（含真退队后又点退本）时禁止退出副本，给明确提示而非静默返回。
		sendTeamTip(a, h.Cfg, "当前未组队，无法退出副本。")
		return
	}
	h.leaveWithTeam(a, team)
}

// leaveWithTeam 是 658 与「副本执事 / 副本出口」331 菜单**共用**的离开决策，
// 保证两个入口语义永不漂移（用户反馈的正是"从执事/出口离开后重进被拒"）。
func (h GroupLeave) leaveWithTeam(a *fs2server.PlayerActor, team *fs2server.Team) {
	teamID := team.ID
	if h.inShajieCopy(a) {
		if h.isTempLeave(a.UID) {
			// 已暂离 → 真退出（清进度 + 退队）。进度在服务端已保留过一次，
			// 这次是玩家明确要放弃，按真退本处理。
			log.Printf("shajie_group: 暂离中再点离开 → 真退出副本 uid=%d team=%d", a.UID, teamID)
			h.realLeave(a, team)
			return
		}
		// 未暂离 → 暂离：保留队伍关系，只把成员状态拨到 -1。
		if !h.TM.SetTempLeave(a.UID, true) {
			return
		}
		// 队长暂离必须交出队长位：客户端对队长禁用暂离按钮，队长位空着整队
		// 没人能起票/收票（998 只认 session.LeaderUID）。
		if h.TM.IsLeader(a.UID) {
			if newLeader, ok := h.TM.TransferLeaderOnTempLeave(a.UID); ok {
				log.Printf("shajie_group: 队长暂离移交 uid=%d → %d team=%d", a.UID, newLeader, teamID)
			}
		}
		// 回城 hook 只做 pid=28 切图，绝不调 ClearActive：副本进度留服务端。
		if h.OnTempLeave != nil {
			h.OnTempLeave(a, team)
		}
		// 暂离者仍在队伍，648 必须带全部成员（含自己），不能发空 648：
		// 否则客户端 iInShajie 清 0、退本按钮消失，玩家就找不到重进入口了。
		copyName := ""
		if a.State != nil {
			copyName = a.State.ShajieCopyName
		}
		uids := h.TM.MemberUIDs(a.UID)
		BroadcastGroupInfoWithCopy(h.Cfg, h.TM, teamID, uids, copyName)
		// 普通队伍面板同样要刷新：342 解除跟随表现、339 带上新队长与 -1 状态。
		broadcastTempLeave(h.Cfg, h.TM, a.UID, uids)
		broadcastTeamInfo(h.Cfg, h.TM, teamID, uids)
		// 暂离即解锁：人已回城，不再被跟随系统驱动。
		sendPlayerLockTo(a, h.Cfg, 0)
		return
	}
	// 非副本：原真退队行为完全不变。
	h.realLeave(a, team)
}

// realLeave 真退出：回城 hook（清副本进度）+ 退队 + 离队者空 648 + 剩余成员刷新。
func (h GroupLeave) realLeave(a *fs2server.PlayerActor, team *fs2server.Team) {
	// 回城 hook 在 HandleLeave 之前拿队伍快照（此刻 team 还含离队者，ExitPos 等副本
	// 上下文可从 team/外部状态取）；hook 只做 pid=28 回 ExitPos + ShajieRun 清理。
	if h.OnLeave != nil {
		h.OnLeave(a, team)
	}
	leaveTeamAfterRealExit(h.Cfg, h.TM, a, team)
}

// leaveTeamAfterRealExit 是真退本后的退队广播（原 GroupLeave.realLeave 后半段，逐帧口径不变）：
// HandleLeave → 离队者空 648 → 剩余成员刷新 648/339（全队走光时跳过）。
func leaveTeamAfterRealExit(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, team *fs2server.Team) {
	teamID := team.ID
	tm.HandleLeave(a.UID)
	// 离队者本人必须收到 members 为空的 648，客户端据此把 iInShajie 清 0
	// （net/group.lua.dec:25-43），主界面退本按钮才会消失。这是空 648 的唯一
	// 一帧：GroupLeaveHook 不要再调 SendGroupInfoEmpty，避免离队者收到两帧。
	if err := SendGroupInfoEmpty(a, cfg); err != nil {
		log.Printf("shajie_group: 658 离队者空 648 发送失败 uid=%d: %v", a.UID, err)
	}
	// 用离队后的队长 uid 反查剩余成员（离队者若非队长，队长 uid 仍在队；
	// 若离队者是队长，HandleLeave 已自动转让，LeaderOf 取新队长）。
	newLeader := tm.LeaderOf(a.UID)
	if newLeader == 0 {
		newLeader = team.LeaderUID
	}
	if tm.TeamByID(teamID) == nil {
		return // 全队走光：队伍已销毁，无从刷新
	}
	rest := tm.MemberUIDs(newLeader)
	if len(rest) == 0 {
		return
	}
	broadcastGroupInfo(cfg, tm, teamID, rest)
	broadcastTeamInfo(cfg, tm, teamID, rest)
}

// ShajieAbandonLeave 是 483 放弃杀劫任务时的「真退出副本 + 同时离队」入口。
// 与 658/331 的两段式（先暂离再离开）不同：跳过暂离，直接真退本 + 退队。
// exitCopy 先执行（清副本进度 + 异步切图）；返回 false 时不动队伍、不发帧并返回 false。
// 无队伍时只发空 648（与 ShajieLeaveFromMenu 无队伍兜底同口径）。
func ShajieAbandonLeave(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, exitCopy func(a *fs2server.PlayerActor, team *fs2server.Team) bool) bool {
	if cfg == nil || tm == nil || a == nil || exitCopy == nil {
		return false
	}
	team := tm.ByUID(a.UID)
	if !exitCopy(a, team) {
		return false
	}
	if team == nil {
		if err := SendGroupInfoEmpty(a, cfg); err != nil {
			log.Printf("shajie_group: 放弃杀劫离队者空 648 发送失败 uid=%d: %v", a.UID, err)
		}
		return true
	}
	sendPlayerLockTo(a, cfg, 0)
	leaveTeamAfterRealExit(cfg, tm, a, team)
	return true
}

// ShajieLeaveFromMenu 是「副本执事 / 副本出口」NPC 菜单（331）的统一离开入口。
// 与 658 共用 leaveWithTeam 的同一套决策，差别只在**无队伍**时：临时执事本来就是
// 给"无队伍 / 场景不一致 / 脏档"兜底的出口，此时保持原行为（清进度回城 + 空 648）。
func ShajieLeaveFromMenu(cfg *proto.RpcConfig, tm *fs2server.TeamManager, a *fs2server.PlayerActor, realLeave, tempLeave GroupLeaveHook) {
	if a == nil || cfg == nil || tm == nil {
		return
	}
	h := GroupLeave{TM: tm, Cfg: cfg, OnLeave: realLeave, OnTempLeave: tempLeave}
	team := tm.ByUID(a.UID)
	if team == nil {
		if realLeave != nil {
			realLeave(a, nil)
		}
		if err := SendGroupInfoEmpty(a, cfg); err != nil {
			log.Printf("shajie_group: 临时出口空 648 发送失败 uid=%d: %v", a.UID, err)
		}
		return
	}
	h.leaveWithTeam(a, team)
}

// GroupSetLeader 处理 659：队长转让给指定成员。wire 1 值：args[0]=target_uid。
// 复用 TeamManager.TransferLeader（新增的指定目标转让，见 team.go）——现有
// TransferLeaderOnExit 是战斗退出时转给任意成员，不接受 target，不能满足"设为团长"。
type GroupSetLeader struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h GroupSetLeader) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TM == nil || h.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerGroupSetLeader, args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, fnServerGroupSetLeader, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	team := h.TM.ByUID(a.UID)
	if team == nil {
		return
	}
	if !h.TM.TransferLeader(a.UID, uint32(target)) {
		log.Printf("shajie_group: 659 转让失败 uid=%d target=%d（非队长/目标不在队）", a.UID, target)
		return
	}
	broadcastGroupInfo(h.Cfg, h.TM, team.ID, h.TM.MemberUIDs(a.UID))
}

// RegisterShajieGroupHandlers 按 rpc.cfg 函数名把 5 条 C2S 注册进 dispatch。
// 只注册 655-659，不覆盖已有的 352/353（语义等价但 fid 不同，各自服务不同面板）。
// leaveHook 可选（可变参，兼容现有 3/4 参调用）：
//   - leaveHook[0]：真退队回城 hook（清副本进度 + pid=28 回 ExitPos）；
//   - leaveHook[1]：副本内暂离回城 hook（只回 ExitPos，保留进度）。
func RegisterShajieGroupHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, tm *fs2server.TeamManager, leaveHook ...GroupLeaveHook) {
	if dispatch == nil || cfg == nil || tm == nil {
		return
	}
	var realLeave, tempLeave GroupLeaveHook
	if len(leaveHook) > 0 {
		realLeave = leaveHook[0]
	}
	if len(leaveHook) > 1 {
		tempLeave = leaveHook[1]
	}
	reg := map[string]Handler{
		fnServerGroupInviteRsp: GroupInviteResponse{TM: tm, Cfg: cfg},
		fnServerGroupInviteReq: GroupInviteRequest{TM: tm, Cfg: cfg},
		fnServerGroupKick:      GroupKickMember{TM: tm, Cfg: cfg},
		fnServerGroupLeave:     GroupLeave{TM: tm, Cfg: cfg, OnLeave: realLeave, OnTempLeave: tempLeave},
		fnServerGroupSetLeader: GroupSetLeader{TM: tm, Cfg: cfg},
	}
	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("shajie_group: rpc.cfg 缺 %s", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}

// ---- E3 投票广播（995 / 993 / 992；994 跳过） ----
//
// 广播范围：队伍每个成员的 actor.Out（与 broadcastTeamInfo 同范式），uid → actor
// 走 TeamManager.World.ByUID（World 是 handler 层与 Server 解耦的唯一出口）。
// 994 rpc_client_shajie_member_susha_st（速通状态 susha_st）在 VoteSession /
// PlayerState 里都没有权威口径，按"无权威源不臆造"跳过，不写广播函数。
// 其字段位在 995 vote_info_t.members[].susha_st 与 993 之外恒填 0（见下）。

// voteMemberMaps 构造 class176 vote_member_t[]（uid/name/school/vote_result/susha_st）。
// 权威字段：uid 取队伍 pos 序成员，name/school 取 World.PlayerState + SCHOOL_NAMES，
// vote_result 取 VoteSession.Confirmed（1=已确认，客户端 set_vote_info 只认 ==1）。
// susha_st 无权威源 → 0（994 跳过的同一口径）。
func voteMemberMaps(tm *fs2server.TeamManager, vm *fs2server.VoteManager, teamID uint32) []interface{} {
	team := tm.TeamByID(teamID)
	if team == nil {
		return []interface{}{}
	}
	uids := tm.MemberUIDs(team.LeaderUID)
	// 用快照而不是 Session() 活引用：Confirmed 受 vm.mu 保护，跨 goroutine 裸读
	// 同一张 map 会 data race（Confirm 在别的 goroutine 写）。快照是 vm.mu 下拷贝，只读安全。
	confirmed := vm.ConfirmedSnapshot(teamID)
	out := make([]interface{}, 0, len(uids))
	for _, uid := range uids {
		name, school := "", ""
		if tm.World != nil {
			if a := tm.World.ByUID(uid); a != nil && a.State != nil {
				name = a.State.Name
				school = fs2server.SCHOOL_NAMES[a.State.School]
			}
		}
		voteResult := int32(0)
		if confirmed[uid] {
			voteResult = 1
		}
		out = append(out, map[string]interface{}{
			"uid":         int32(uid),
			"name":        name,
			"school":      school,
			"vote_result": voteResult,
			"susha_st":    int32(0), // 速通状态无权威源
		})
	}
	return out
}

// BroadcastPopVoteDialog 是 995 广播的跨包导出入口。
// 根包 Server 的 NPC 菜单「进入副本」起票后需要通知全队弹投票窗，但根包不能
// 反向 import handlers；main.go 把本函数包成闭包注入 Server 的 hook 字段即可。
// data 供 enable_difficults 生成可用难度列表；仅做转发，字段口径与
// broadcastPopVoteDialog 完全一致（见下方注释）。
func BroadcastPopVoteDialog(cfg *proto.RpcConfig, tm *fs2server.TeamManager, vm *fs2server.VoteManager, data *fs2server.ShajieDataFile, uid uint32, difficult, rewardMethod string) {
	broadcastPopVoteDialog(cfg, tm, vm, data, uid, difficult, rewardMethod)
}

// broadcastPopVoteDialog 995：起票成功后给全队弹投票窗。
// wire 3 值：vote_info_t(class177) + is_speed_mode(int32) + agent_yb(int32)。
// vote_info_t 字段来源：
//   - shajie_name：取 VoteSession.CopyName（起票路径写入的副本权威名，供预贴 loading）；
//     未写入时留空串（不臆造），E4 在 661/998 接线时经 SetCopyName 落库
//   - difficult / reward_method：客户端 999 上送的起票副本参数（权威）
//   - leader / members：TeamManager + VoteSession（权威）
//   - enable_difficults：取该副本 ExpByDifficulty 的 key 并集（权威数据）；客户端
//     set_enable_level_setting_button 只 enable 列表内的难度按钮，空列表会导致
//     "无法选择难度"（真机实证），故这里必须按数据填，绝不能回空数组。
//   - jingli / can_use_haitang：无权威源 → 0 / 0
//   - is_speed_mode / agent_yb：无权威源 → 0 / 0
func broadcastPopVoteDialog(cfg *proto.RpcConfig, tm *fs2server.TeamManager, vm *fs2server.VoteManager, data *fs2server.ShajieDataFile, uid uint32, difficult, rewardMethod string) {
	if cfg == nil || tm == nil || vm == nil {
		return
	}
	fi := cfg.ByName(fnClientPopVoteDialog)
	if fi == nil {
		log.Printf("shajie_group: rpc.cfg 缺 %s", fnClientPopVoteDialog)
		return
	}
	team := tm.ByUID(uid)
	if team == nil {
		return
	}
	// shajie_name 取 VoteSession.CopyName（起票路径写入的副本权威名）。
	// 客户端 task.lua.dec:172-181 用它拼 "新ui/loading/<name>_N.fsi" 预贴 loading 贴图；
	// 起票路径尚未写入时（如 999 RPC 的 class178 暂不带名字）留空串——不臆造。
	copyName := vm.CopyName(team.ID)
	// 可用难度来自权威主表该副本的 ExpByDifficulty key 并集。客户端按此列表
	// enable 难度按钮；查不到副本时回空（按钮禁用，符合"无数据不臆造"）。
	difficulties := []interface{}{}
	if data != nil {
		if cp := data.CopyByName(copyName); cp != nil {
			for _, d := range cp.Difficulties() {
				difficulties = append(difficulties, d)
			}
		}
	}
	// 起票路径（NPC 菜单）没有客户端 999 参数，difficult 会是空串；客户端
	// _difficult_type_chk_list[""] 为 nil 导致一个难度都不预勾选。用数据里的
	// 首个难度作为默认值（来自权威表，不是硬编码枚举），保证面板有选中态。
	if difficult == "" && len(difficulties) > 0 {
		difficult, _ = difficulties[0].(string)
	}
	voteInfo := map[string]interface{}{
		"shajie_name":       copyName,
		"jingli":            int32(0),
		"difficult":         difficult,
		"reward_method":     rewardMethod,
		"enable_difficults": difficulties,
		"leader":            int32(team.LeaderUID),
		"can_use_haitang":   int32(0), // 无权威源
		"members":           voteMemberMaps(tm, vm, team.ID),
	}
	for _, memberUID := range tm.MemberUIDs(uid) {
		a := tm.World.ByUID(memberUID)
		if a == nil {
			continue
		}
		if err := Send(a, cfg, fi.ID, []interface{}{voteInfo, int32(0), int32(0)}); err != nil {
			log.Printf("shajie_group: 995 发送失败 uid=%d: %v", memberUID, err)
		}
	}
}

// broadcastMemberConfirm 993：成员确认成功后给全队回显确认状态。
// wire 2 值：player_id(int32) + result(int32)；客户端 set_member_statue 只认 result==1。
func broadcastMemberConfirm(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uid, playerUID uint32, result int32) {
	if cfg == nil || tm == nil {
		return
	}
	fi := cfg.ByName(fnClientMemberConfirm)
	if fi == nil {
		log.Printf("shajie_group: rpc.cfg 缺 %s", fnClientMemberConfirm)
		return
	}
	for _, memberUID := range tm.MemberUIDs(uid) {
		a := tm.World.ByUID(memberUID)
		if a == nil {
			continue
		}
		if err := Send(a, cfg, fi.ID, []interface{}{int32(playerUID), result}); err != nil {
			log.Printf("shajie_group: 993 发送失败 uid=%d: %v", memberUID, err)
		}
	}
}

// broadcastCloseVoteDialog 992：取消/进本后给全队关闭投票窗。
// wire 0 值（arg_count=1，只有 ctx 占位），Send 传空 values。
func broadcastCloseVoteDialog(cfg *proto.RpcConfig, tm *fs2server.TeamManager, uid uint32) {
	if cfg == nil || tm == nil {
		return
	}
	fi := cfg.ByName(fnClientCloseVoteDialog)
	if fi == nil {
		log.Printf("shajie_group: rpc.cfg 缺 %s", fnClientCloseVoteDialog)
		return
	}
	for _, memberUID := range tm.MemberUIDs(uid) {
		a := tm.World.ByUID(memberUID)
		if a == nil {
			continue
		}
		if err := Send(a, cfg, fi.ID, []interface{}{}); err != nil {
			log.Printf("shajie_group: 992 发送失败 uid=%d: %v", memberUID, err)
		}
	}
}
