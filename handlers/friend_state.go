package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/friend_state.go 是好友在线状态：561 查询 + 上下线主动广播。
//
//	rpc_server_friend_state fid 561 [ctx,array,int32]  args=(uid)
//	rpc_client_friend_state fid 541 [ctx,int32,int32]  values=(uid, state)
//
// state 语义（实测自客户端，**0 才是在线**，不要按直觉反着写）：
//
//	friend_window.lua.dec:359  if friend.state == 0 or section_id == TEMP then img_head:enable(true)
//	main_panel.lua.dec:107     if v.state == 0 then count = count + 1   -- 分组标题的 (在线/总数)
//	give_follower_message_panel.lua.dec:123  if friend_info.state == 0 then  -- 只有在线能收花
//	friend_window.lua.dec:341  if vip_level > 0 and friend.state == 0 then 名字用亮金色 #fffdf8bf
//
// 即：0 = 在线（头像可点、名字亮、计入在线数），非 0 = 离线（灰名、头像禁用）。
// 曾经把线上写 1 是反的 —— 表现就是"在线的人名字不亮"。
//
// 客户端**没有** 561 的调用点，原版的在线状态靠服务端主动推 541 维护：
// 好友上线/下线时给在线好友各发一帧。所以这里既提供 561 的查询入口
// （协议完整，便于将来客户端补调用），也提供 BroadcastFriendState 供
// Server 在 spawnActor / logout 两个时点调用。

const (
	fnServerFriendState = "rpc_server_friend_state" // 561 C2S
	fnClientFriendState = "rpc_client_friend_state" // 541 S2C
)

const (
	// 0 = 在线，1 = 离线。依据见上方注释（friend_window.lua.dec:341/359、
	// main_panel.lua.dec:107、give_follower_message_panel.lua.dec:123 三处一致）。
	friendStateOnline  int32 = 0
	friendStateOffline int32 = 1
)

// FriendStateHandler 处理 561：查某个好友（或全部好友）的在线状态。
type FriendStateHandler struct{ FS *FriendService }

func (h FriendStateHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendState, args, 0, 1) {
		return
	}
	if argLen(args) == 0 {
		// 没带 uid：把全部好友的状态刷一遍（幂等，客户端只是逐条覆盖 state）。
		h.pushAll(a)
		return
	}
	uid, ok := guardInt32(a, fnServerFriendState, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	h.pushOne(a, uint32(uid))
}

func (h FriendStateHandler) pushAll(a *fs2server.PlayerActor) {
	for uid := range a.State.Friends {
		h.pushOne(a, uid)
	}
	log.Printf("friend_state: 561 全量刷新 uid=%d friends=%d", a.UID, len(a.State.Friends))
}

func (h FriendStateHandler) pushOne(a *fs2server.PlayerActor, uid uint32) {
	fi := h.FS.Cfg.ByName(fnClientFriendState)
	if fi == nil {
		log.Printf("friend_state: rpc.cfg 缺 %s", fnClientFriendState)
		return
	}
	state := friendStateOffline
	if h.FS.World != nil && h.FS.World.ByUID(uid) != nil {
		state = friendStateOnline
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{int32(uid), state}); err != nil {
		log.Printf("friend_state: 回 541 失败 uid=%d target=%d err=%v", a.UID, uid, err)
	}
}

// FriendStatePushMsg 是"你的好友上下线了"，投递给好友自己的 In。
type FriendStatePushMsg struct {
	UID   uint32
	State int32
	Cfg   *proto.RpcConfig
}

func (m FriendStatePushMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.UID == 0 || m.Cfg == nil || a == nil {
		return
	}
	// 只给仍是好友的人推：登录/下线与删除好友并发时，避免给已删的关系推状态。
	if st != nil {
		if _, still := st.Friends[m.UID]; !still {
			return
		}
	}
	fi := m.Cfg.ByName(fnClientFriendState)
	if fi == nil {
		return
	}
	if err := Send(a, m.Cfg, fi.ID, []interface{}{int32(m.UID), m.State}); err != nil {
		log.Printf("friend_state: 推 541 失败 to=%d uid=%d err=%v", a.UID, m.UID, err)
	}
}

// BroadcastFriendState 在某个玩家上线（online=true）或下线（online=false）时，
// 把它本身的新状态推给**它自己的在线好友**。
//
// 调用时点（由 cmd/fs2server 注入到 Server.FriendStatePush）：
//   - spawnActor 里 World.Register 之后：好友看到它上线
//   - logout 里 World.Unregister 之前：好友看到它下线（此时 ByUID 还查得到自己）
//
// st 由调用方直接传入而不是 World.ByUID 反查：下线路径上它可能已被注销，
// 反查会拿到 nil；而调用方手里本来就握着自己的 State（且在同一 goroutine 里读，无竞态）。
func BroadcastFriendState(w *fs2server.World, cfg *proto.RpcConfig, st *fs2server.PlayerState, online bool) {
	if w == nil || cfg == nil || st == nil || st.UID == 0 {
		return
	}
	state := friendStateOffline
	if online {
		state = friendStateOnline
	}
	sent := 0
	for uid := range st.Friends {
		if uid == st.UID {
			continue
		}
		peer := w.ByUID(uid)
		if peer == nil || peer.In == nil {
			continue
		}
		if peer.Send(FriendStatePushMsg{UID: st.UID, State: state, Cfg: cfg}) {
			sent++
		} else {
			log.Printf("friend_state: 好友 In 满或已下线，状态未推送 uid=%d to=%d", st.UID, uid)
		}
	}
	if sent > 0 {
		log.Printf("friend_state: 广播上下线 uid=%d online=%v 推给 %d 个在线好友", st.UID, online, sent)
	}
}
