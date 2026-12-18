package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

// handlers/friend_profile.go 是个性签名：559 C2S → 540 S2C。
//
//	rpc_server_friend_profile fid 559 [ctx,array,string]        args=(profile)
//	rpc_client_friend_profile fid 540 [ctx,?,int32,string]      values=(uid, profile)
//
// 客户端行为（net/friend.lua.dec:330）：
//
//	if id == context.get_id(context) then data.set_profile(profile)
//	else 更新 friend.profile 并 fire_event("friend_profile_change") end
//
// 所以**自己那一侧也要回一帧**（id=自己 uid），否则改完签名面板不会刷新；
// 同时要把新签名推给在线好友，他们打开好友信息面板才能看到最新内容。
//
// 输入框长度限制 30 字符（main_panel.lua.dec:363 make_edit_able(..., 30, ...)），
// 服务端按 rune 截断做防绕过。

const (
	fnServerFriendProfile = "rpc_server_friend_profile" // 559 C2S 改签名
	fnClientFriendProfile = "rpc_client_friend_profile" // 540 S2C 签名变更
)

const friendProfileMaxLen = 30

// ProfileHandler 处理 559：保存个性签名并广播。
type ProfileHandler struct{ FS *FriendService }

func (h ProfileHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendProfile, args, 1, 1) {
		return
	}
	text, ok := guardString(a, fnServerFriendProfile, args, 0, 4096, true)
	if !ok {
		return
	}
	text = trimRunes(text, friendProfileMaxLen)
	fs2server.SetProfile(a.State, text)

	// 1) 回自己：客户端据此 set_profile 刷新面板。
	h.pushProfile(a, a.State.UID, text)

	// 2) 推在线好友：只投递"新签名已变"，由各自 goroutine 发帧。
	for uid := range a.State.Friends {
		if uid == a.State.UID {
			continue
		}
		other := h.FS.World.ByUID(uid)
		if other == nil || other.In == nil {
			continue
		}
		if !other.Send(FriendProfilePushMsg{FromUID: a.State.UID, Profile: text, Cfg: h.FS.Cfg}) {
			log.Printf("friend_profile: 好友 In 满或已下线，签名未推送 uid=%d target=%d", a.UID, uid)
		}
	}
	log.Printf("friend_profile: 559 改签名 uid=%d len=%d", a.UID, len([]rune(text)))
}

// pushProfile 发一帧 540 rpc_client_friend_profile(uid, profile)。
func (h ProfileHandler) pushProfile(a *fs2server.PlayerActor, uid uint32, profile string) {
	fi := h.FS.Cfg.ByName(fnClientFriendProfile)
	if fi == nil {
		log.Printf("friend_profile: rpc.cfg 缺 %s", fnClientFriendProfile)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{int32(uid), profile}); err != nil {
		log.Printf("friend_profile: 回 540 失败 uid=%d err=%v", a.UID, err)
	}
}

// FriendProfilePushMsg 是"你的好友改了签名"，投递给好友自己的 In。
type FriendProfilePushMsg struct {
	FromUID uint32
	Profile string
	Cfg     *proto.RpcConfig
}

func (m FriendProfilePushMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 || m.Cfg == nil || a == nil {
		return
	}
	fi := m.Cfg.ByName(fnClientFriendProfile)
	if fi == nil {
		return
	}
	if err := Send(a, m.Cfg, fi.ID, []interface{}{int32(m.FromUID), m.Profile}); err != nil {
		log.Printf("friend_profile: 推 540 失败 to=%d from=%d err=%v", a.UID, m.FromUID, err)
	}
}
