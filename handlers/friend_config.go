package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/friend_config.go 是好友设置(556) / 好友验证(553) / 举报消息(557)。
//
//	rpc_server_friend_config_set  fid 556 [ctx,array,int32,int32,int32,string,int32,int32]
//	                               实参 (auth, noStrangerMsg, onlyFindById, autoReplyMsg, noAgentPay, noGroupInvite)
//	rpc_client_friend_config_set  fid 534 同上 6 值回显
//	rpc_server_friend_auth_confirm fid 553 [ctx,array,int32,string,int32] 实参 (uid, input, action)
//	rpc_client_friend_auth_confirm fid 531 [ctx,int32] values (uid) —— 弹"输入验证信息"框
//	rpc_server_friend_forbidmsg   fid 557 [ctx,array,int32,string] 实参 (uid, msg)，无 S2C
//
// 534 的参数顺序是**位置敏感**的，客户端按固定位置读（net/friend.lua.dec:297）：
// option1=验证方式 / option2=拒收陌生人消息 / option3=仅ID查找 /
// auto_reply=自动回复内容 / no_agent_pay=拒绝代付 / no_group_invite=拒绝组队邀请。
// 顺序错了不会报错，只会把开关错位地打开 —— 所以这里逐位对应，不做"跳过空值"的优化。

const (
	fnServerFriendConfigSet = "rpc_server_friend_config_set"   // 556 C2S
	fnClientFriendConfigSet = "rpc_client_friend_config_set"   // 534 S2C
	fnServerFriendAuth      = "rpc_server_friend_auth_confirm" // 553 C2S
	fnClientFriendAuth      = "rpc_client_friend_auth_confirm" // 531 S2C 弹输入框
	fnServerFriendForbidMsg = "rpc_server_friend_forbidmsg"    // 557 C2S 举报诈骗话术
)

// 验证方式取值（friend_data.lua.dec:34-36 的三个局部变量注释）。
const (
	friendAuthAllow  int32 = 0 // 允许所有人加好友
	friendAuthNeed   int32 = 1 // 需要验证信息
	friendAuthReject int32 = 2 // 不允许被加好友
)

// 文本长度上限：自动回复 80 字（friend_setting_panel.lua.dec 的
// set_input_len_limit(80)）；验证信息按 527 确认框可读长度取 60。
const (
	friendAutoReplyMaxLen = 80
	friendAuthMsgMaxLen   = 60
)

// FriendConfigHandler 处理 556：保存好友设置并回 534。
type FriendConfigHandler struct{ FS *FriendService }

func (h FriendConfigHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendConfigSet, args, 6, 6) {
		return
	}
	auth, ok := guardInt32(a, fnServerFriendConfigSet, args, 0, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}
	// 旧客户端可能上报未知验证方式：保持既有的归一为 0 语义，不把越界值写入存档。
	if auth < friendAuthAllow || auth > friendAuthReject {
		auth = friendAuthAllow
	}
	noStranger, ok := guardInt32(a, fnServerFriendConfigSet, args, 1, 0, 1)
	if !ok {
		return
	}
	onlyID, ok := guardInt32(a, fnServerFriendConfigSet, args, 2, 0, 1)
	if !ok {
		return
	}
	reply, ok := guardString(a, fnServerFriendConfigSet, args, 3, 4096, true)
	if !ok {
		return
	}
	noAgentPay, ok := guardInt32(a, fnServerFriendConfigSet, args, 4, 0, 1)
	if !ok {
		return
	}
	noGroupInvite, ok := guardInt32(a, fnServerFriendConfigSet, args, 5, 0, 1)
	if !ok {
		return
	}

	reply = trimRunes(reply, friendAutoReplyMaxLen)

	fs2server.SetFriendConfig(a.State, fs2server.FriendConfig{
		Authentication:   auth,
		NoStrangerMsg:    boolInt32(noStranger),
		OnlyFindByID:     boolInt32(onlyID),
		AutoReplyMessage: reply,
		NoAgentPay:       boolInt32(noAgentPay),
		NoGroupInvite:    boolInt32(noGroupInvite),
	})

	fi := h.FS.Cfg.ByName(fnClientFriendConfigSet)
	if fi == nil {
		log.Printf("friend_config: rpc.cfg 缺 %s", fnClientFriendConfigSet)
		return
	}
	// 回显必须用**规范化之后**的持久值，而不是原样回传实参：
	// 客户端会拿这 6 个值重写本地 config（net/friend.lua.dec:297-315），
	// 回原样会把非法值（比如 auth=7）种进客户端状态。
	c := a.State.FriendConfig
	vals := []interface{}{
		c.Authentication, c.NoStrangerMsg, c.OnlyFindByID,
		c.AutoReplyMessage, c.NoAgentPay, c.NoGroupInvite,
	}
	if err := Send(a, h.FS.Cfg, fi.ID, vals); err != nil {
		log.Printf("friend_config: 回 534 失败 uid=%d err=%v", a.UID, err)
		return
	}
	log.Printf("friend_config: 556 保存 uid=%d auth=%d noStranger=%d onlyId=%d replyLen=%d",
		a.UID, c.Authentication, c.NoStrangerMsg, c.OnlyFindByID, len([]rune(c.AutoReplyMessage)))
}

// boolInt32 把客户端开关（任意非 0 视为开）归一成 0/1，避免把 2、3 之类的杂值存档。
func boolInt32(v int32) int32 {
	if v != 0 {
		return 1
	}
	return 0
}

// AuthConfirmHandler 处理 553：玩家在"输入验证信息"弹框里点了发送/关闭。
//
// 客户端两处调用（net/friend.lua.dec:371/376）：
//
//	rpc_server_friend_auth_confirm(context, uid, input, 1)   -- 点"发送"
//	rpc_server_friend_auth_confirm(context, uid, "", 0)      -- 点"关闭"
//
// action=1 时把 input 作为验证信息重新走一次申请（会带上 527 弹窗正文）；
// action=0 只记日志 —— 取消不需要通知对方，避免对方看到一个空弹窗。
type AuthConfirmHandler struct{ FS *FriendService }

func (h AuthConfirmHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendAuth, args, 3, 3) {
		return
	}
	uid, ok := guardInt32(a, fnServerFriendAuth, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	input, ok := guardString(a, fnServerFriendAuth, args, 1, 4096, true)
	if !ok {
		return
	}
	action, ok := guardInt32(a, fnServerFriendAuth, args, 2, 0, 1)
	if !ok {
		return
	}
	if action != 1 {
		log.Printf("friend_config: 553 取消验证 uid=%d target=%d", a.UID, uid)
		return
	}
	if uint32(uid) == a.State.UID {
		return
	}
	// 客户端输入框限 80 字（friend.lua.dec 的 show_input_dialog 未显式设限，
	// 这里按 527 弹窗可读长度截断，防止超长正文把确认框撑爆）。
	post(a, FriendApplyOutMsg{
		TargetUID: uint32(uid),
		Message:   trimRunes(input, friendAuthMsgMaxLen),
		World:     h.FS.World,
		Cfg:       h.FS.Cfg,
		// 目标离线时申请要落盘（U01）；漏传目录会让带验证信息的申请静默丢失。
		Dir: h.FS.PlayersDir,
	})
}

// FriendAuthAskMsg 是"对方要求你先填验证信息"，投递给**申请者**自己的 In。
//
// 为什么必须绕一圈投递：目标方的 goroutine 里不能直接往申请者的 Out 写
// （会和申请者自己的发送序列交错），也不该跨 goroutine 读申请者的 State。
// 投递到 In 后由申请者自己的 goroutine 发 531，顺序安全。
type FriendAuthAskMsg struct {
	TargetUID  uint32 // 申请的目标（客户端弹框后原样带回 553）
	TargetName string // 仅用于日志
	Cfg        *proto.RpcConfig
}

func (m FriendAuthAskMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.TargetUID == 0 || m.Cfg == nil || a == nil {
		return
	}
	fi := m.Cfg.ByName(fnClientFriendAuth)
	if fi == nil {
		log.Printf("friend_config: rpc.cfg 缺 %s", fnClientFriendAuth)
		return
	}
	if err := Send(a, m.Cfg, fi.ID, []interface{}{int32(m.TargetUID)}); err != nil {
		log.Printf("friend_config: 推 531 失败 to=%d target=%d err=%v", a.UID, m.TargetUID, err)
		return
	}
	log.Printf("friend_config: 推 531 请求验证信息 to=%d target=%d(%s)", a.UID, m.TargetUID, m.TargetName)
}

// ForbidMsgHandler 处理 557：客户端检测到疑似诈骗话术时自动上报。
//
// 触发点（send_message_panel.lua.dec:546）：收到含"加QQ/视频/文件"等
// `regx.is_precaution_string` 命中的消息后，客户端自己弹防骗提示，
// 并把 (好友uid, 原文) 上报一次。原版服务端拿它做风控统计，没有回包；
// 这里落日志 + 计数，足够运维排查，也不需要给客户端任何响应。
type ForbidMsgHandler struct{ FS *FriendService }

func (h ForbidMsgHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendForbidMsg, args, 2, 2) {
		return
	}
	target, ok := guardInt32(a, fnServerFriendForbidMsg, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	text, ok := guardString(a, fnServerFriendForbidMsg, args, 1, 4096, true)
	if !ok {
		return
	}
	if h.FS != nil && h.FS.Forbids != nil {
		// 不拦自己的消息（已经发出去了），只记录；顺手标出命中的规则便于排查。
		if hit, src := h.FS.Forbids.Hit(text); hit {
			log.Printf("friend_config: 557 举报 uid=%d target=%d 规则=%s 原文=%q",
				a.UID, target, src, trimRunes(text, 60))
			return
		}
	}
	log.Printf("friend_config: 557 举报（未命中本地规则，仍记录）uid=%d target=%d 原文=%q",
		a.UID, target, trimRunes(text, 60))
}
