package handlers

import (
	"log"
	"sync"
	"time"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/friend_chat.go 是好友私聊链路：发消息(558) / 拉记录(563) / 备注(554) / 分组。
//
// rpc.cfg `module:module/friend/friend` 的相关 fid（arg 布局由 proto.LoadRpcCfg 实测打印，
// ArgList 首位是结构性 ctx 占位，打包从下标 2 起走，故 values 个数 = len(ArgList)-2）：
//
//	rpc_server_friend_message  fid 558 ArgList[ctx,array,int32,string]  → 实参 (uid, msg)
//	rpc_client_friend_message  fid 538 ArgList[ctx,int32,int32,class95] → values (id, message_t)
//	rpc_client_friend_messages fid 539 ArgList[ctx,int32,int32,class95:-1] → values (id, []message_t)
//	rpc_client_msg_arrive      fid 543 ArgList[ctx,int32,int32,int32]   → values (itype, friend_id)
//	rpc_server_msg_fetch       fid 563 ArgList[ctx,array,int32,int32]   → 实参 (itype, friend_id)
//	rpc_server_friend_comment  fid 554 ArgList[ctx,array,int32,string,int32] → 实参 (uid, comment, _)
//	rpc_client_friend_comment  fid 532 ArgList[ctx,int32,int32,string] → values (uid, comment)
//
// class 95 = message_t（iTime / cSender / msg 三个字段）。
//
// 为什么 538 之前必须先推 537：客户端 handler
// `rpc_client_friend_message(ctx, id, arg)`（net/friend.lua.dec:64）第一步是
// `friend.get_friend(ctx, id)`，拿不到 f 就直接 return —— 消息被静默丢弃，
// 聊天框里什么都不出现。所以服务端要保证对方本地好友表里有发送者这一条。
// 537 是幂等 upsert（add_friend 对已存在的 uid 只是覆盖 + 置顶最近联系人）。

const (
	fnServerFriendMessage = "rpc_server_friend_message"  // 558 C2S 发私聊
	fnClientFriendMessage = "rpc_client_friend_message"  // 538 S2C 收到一条私聊
	fnClientFriendMsgs    = "rpc_client_friend_messages" // 539 S2C 历史记录
	fnServerMsgFetch      = "rpc_server_msg_fetch"       // 563 C2S 拉记录
	fnServerFriendComment = "rpc_server_friend_comment"  // 554 C2S 改备注
	fnClientFriendComment = "rpc_client_friend_comment"  // 532 S2C 备注变更
)

// 私聊文本约束。客户端自己也有限制（send_message_panel 的 regx.filter），
// 服务端这层是防绕过：过滤后的长度、空串、给自己发。
const (
	friendMsgMaxLen     = 200 // 单条私聊最大字符数（按 rune 计）
	friendChatMaxPerCon = 100 // 每个会话保留的最大条数（超出丢弃最旧）
	friendMsgItype      = 1   // 563 的 itype：1 = 好友私聊，2 = 系统消息
)

// FriendChatEntry 是一条私聊记录（对应 rpc.cfg class95 message_t 的 3 个字段）。
type FriendChatEntry struct {
	Time   int32  // iTime：unix 秒
	Sender string // cSender：发送者角色名
	Msg    string // msg：正文
}

// FriendChatStore 是进程内的私聊历史，按 (自己, 对方) 双向各存一份。
//
// 为什么不用 PlayerState 存：聊天记录量大、且不需要跟着角色存档走。
// 重启后历史清空是可接受的（客户端本地也有缓存），但**在线期间**必须一致，
// 否则打开聊天窗拉 539 会看到自己刚发的话消失。
//
// 并发：多个 actor goroutine 都会写，必须加锁；History 返回副本，避免调用方
// 在锁外遍历被并发 append 的切片。
type FriendChatStore struct {
	mu   sync.Mutex
	conv map[uint32]map[uint32][]FriendChatEntry
}

func NewFriendChatStore() *FriendChatStore {
	return &FriendChatStore{conv: map[uint32]map[uint32][]FriendChatEntry{}}
}

// Append 往 (self → peer) 这个会话追加一条。
func (s *FriendChatStore) Append(self, peer uint32, e FriendChatEntry) {
	if s == nil || self == 0 || peer == 0 || self == peer {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conv[self] == nil {
		s.conv[self] = map[uint32][]FriendChatEntry{}
	}
	list := append(s.conv[self][peer], e)
	if len(list) > friendChatMaxPerCon {
		list = list[len(list)-friendChatMaxPerCon:]
	}
	s.conv[self][peer] = list
}

// History 取 (self → peer) 的全部记录副本。
func (s *FriendChatStore) History(self, peer uint32) []FriendChatEntry {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.conv[self]
	if m == nil {
		return nil
	}
	list := m[peer]
	if len(list) == 0 {
		return nil
	}
	out := make([]FriendChatEntry, len(list))
	copy(out, list)
	return out
}

// messageTMap 把一条记录排成 rpc.cfg class95 message_t 的 3 字段 map。
func messageTMap(e FriendChatEntry) map[string]interface{} {
	return map[string]interface{}{
		"iTime":   e.Time,
		"cSender": e.Sender,
		"msg":     e.Msg,
	}
}

// FriendMessageHandler 处理 558 rpc_server_friend_message：客户端发一条私聊。
//
// 客户端发送后**本地已经 add_self_message 乐观显示**（send_message_panel.lua.dec:114），
// 所以服务端不需要给自己回显；只需保证对方能收到。
type FriendMessageHandler struct{ FS *FriendService }

func (h FriendMessageHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendMessage, args, 2, 2) {
		return
	}
	target, ok := guardInt32(a, fnServerFriendMessage, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	text, ok := guardString(a, fnServerFriendMessage, args, 1, 4096, true)
	if !ok {
		return
	}
	text = trimRunes(text, friendMsgMaxLen)
	if text == "" {
		return
	}
	if uint32(target) == a.State.UID {
		// 客户端也拦（query_chat_with_player 里提示"您不能给自己发送消息"），服务端兜底。
		log.Printf("friend_chat: 558 拒绝自聊 uid=%d", a.UID)
		return
	}
	if h.FS.Forbids != nil {
		if hit, src := h.FS.Forbids.Hit(text); hit {
			log.Printf("friend_chat: 558 禁词拦截 uid=%d target=%d 命中 %s", a.UID, target, src)
			return
		}
	}

	entry := FriendChatEntry{
		Time:   int32(time.Now().Unix()),
		Sender: a.State.Name,
		Msg:    text,
	}
	// 双向各存一份：发送者下次拉 539 能看到自己说过的话，接收者拉 539 能看到对方说的话。
	if h.FS.Chat != nil {
		h.FS.Chat.Append(a.State.UID, uint32(target), entry)
		h.FS.Chat.Append(uint32(target), a.State.UID, entry)
	}

	other := h.FS.World.ByUID(uint32(target))
	if other == nil || other.Out == nil {
		// 离线：消息已进历史，对方下次登录打开聊天窗由 563 拉出来。
		log.Printf("friend_chat: 558 目标离线，仅存历史 uid=%d target=%d", a.UID, target)
		return
	}

	// 投递给接收者自己的 goroutine 组装并发送：
	// 只有在那里读它自己的 PlayerState（备注/分组）才是无竞态的，
	// 而且 537 与 538 由同一 goroutine 连续写 Out，顺序天然保证。
	if !other.Send(FriendChatRecvMsg{FromUID: a.State.UID, Entry: entry, World: h.FS.World, Cfg: h.FS.Cfg}) {
		log.Printf("friend_chat: 目标 In 满或已下线，消息未投递 uid=%d target=%d", a.UID, target)
	}
}

// FriendChatRecvMsg 是"你收到一条私聊"，投递给接收者自己的 In。
type FriendChatRecvMsg struct {
	FromUID uint32
	Entry   FriendChatEntry
	World   *fs2server.World
	Cfg     *proto.RpcConfig
}

func (m FriendChatRecvMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 || m.Cfg == nil || a == nil {
		return
	}
	// 拉黑后拒收：黑名单只影响"我收对方的消息"，不影响我发给对方。
	// 判定必须在接收者自己的 goroutine 里做（st 是自己的 State，无竞态），
	// 投递侧不读对方好友分组。
	if friendSectionOf(st, m.FromUID) == friendSectionBlack {
		log.Printf("friend_chat: 已拉黑，拒收私聊 to=%d from=%d", a.UID, m.FromUID)
		return
	}
	// 顺序敏感：先 537（friend_t）把发送者写进本地好友表，
	// 否则客户端 handler 的 get_friend 返回 nil，538 会被静默丢弃。
	if fi := m.Cfg.ByName(fnClientFriendInfo); fi != nil {
		arg := friendTFor(m.World, st, m.FromUID, "")
		if err := Send(a, m.Cfg, fi.ID, []interface{}{arg}); err != nil {
			log.Printf("friend_chat: 推 537 失败 to=%d from=%d err=%v", a.UID, m.FromUID, err)
		}
	}
	if fi := m.Cfg.ByName(fnClientFriendMessage); fi != nil {
		vals := []interface{}{int32(m.FromUID), messageTMap(m.Entry)}
		if err := Send(a, m.Cfg, fi.ID, vals); err != nil {
			log.Printf("friend_chat: 推 538 失败 to=%d from=%d err=%v", a.UID, m.FromUID, err)
			return
		}
	}
	log.Printf("friend_chat: 投递私聊 to=%d from=%d len=%d", a.UID, m.FromUID, len([]rune(m.Entry.Msg)))
}

// MsgFetchHandler 处理 563 rpc_server_msg_fetch：拉某个会话的历史记录。
//
// 触发点（客户端）：
//   - 聊天窗 on_open（net/friend.lua.dec:113/127）
//   - "新消息"小窗点开（new_message_panel.lua.dec:79）
//   - 系统消息面板（system_confirm_panel.lua.dec:31，itype=2）
//
// itype=2（系统消息）没有存储，回空数组而不是不回 —— 不回会让客户端面板
// 的 on_open 回调永远等不到数据。
type MsgFetchHandler struct{ FS *FriendService }

func (h MsgFetchHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerMsgFetch, args, 2, 2) {
		return
	}
	itype, ok := guardInt32(a, fnServerMsgFetch, args, 0, friendMsgItype, 2)
	if !ok {
		return
	}
	peer, ok := guardInt32(a, fnServerMsgFetch, args, 1, 1, validate.MaxInt32)
	if !ok {
		return
	}

	fi := h.FS.Cfg.ByName(fnClientFriendMsgs)
	if fi == nil {
		log.Printf("friend_chat: rpc.cfg 缺 %s", fnClientFriendMsgs)
		return
	}

	// 数组元素必须是 map 装在 []interface{} 里：proto.toSlice 只认
	// []interface{}/[]int32/[]byte/map，传 []map[string]interface{} 会被当成单个元素。
	items := []interface{}{}
	if itype == friendMsgItype {
		// 已拉黑对方的会话对拉黑方不可见（包括离线时已存下的消息）。
		// 仍然回一帧空 539，否则客户端聊天窗 on_open 永远等不到数据。
		if friendSectionOf(a.State, uint32(peer)) == friendSectionBlack {
			log.Printf("friend_chat: 563 已拉黑，回空记录 uid=%d peer=%d", a.UID, peer)
		} else {
			for _, e := range h.FS.Chat.History(a.State.UID, uint32(peer)) {
				items = append(items, messageTMap(e))
			}
		}
	}

	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{peer, items}); err != nil {
		log.Printf("friend_chat: 回 539 失败 uid=%d peer=%d err=%v", a.UID, peer, err)
		return
	}
	log.Printf("friend_chat: 563 itype=%d peer=%d 回 539 条数=%d", itype, peer, len(items))
}

// CommentHandler 处理 554 rpc_server_friend_comment：改好友备注。
//
// 客户端 handler（net/friend.lua.dec:317）：
//
//	local friend = friend.get_friend(context, id)
//	if friend then friend.comment = comment; data.add_friend(data, friend) end
//
// 也就是说备注不会自己写进好友表 —— 服务端必须回 532 才会刷新。
// 备注只写 FriendComments（不动 Friends 里的真名），friend_t.name 保持真实角色名。
type CommentHandler struct{ FS *FriendService }

func (h CommentHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendComment, args, 2, 2) {
		return
	}
	target, ok := guardInt32(a, fnServerFriendComment, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	comment, ok := guardString(a, fnServerFriendComment, args, 1, 256, true)
	if !ok {
		return
	}
	comment = trimRunes(comment, 20)

	fs2server.EnsureFriendComments(a.State)
	if comment == "" {
		delete(a.State.FriendComments, uint32(target))
	} else {
		a.State.FriendComments[uint32(target)] = comment
	}

	fi := h.FS.Cfg.ByName(fnClientFriendComment)
	if fi == nil {
		log.Printf("friend_chat: rpc.cfg 缺 %s", fnClientFriendComment)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{target, comment}); err != nil {
		log.Printf("friend_chat: 回 532 失败 uid=%d target=%d err=%v", a.UID, target, err)
		return
	}
	log.Printf("friend_chat: 554 备注 uid=%d target=%d comment=%q", a.UID, target, comment)
}

// peerName 取某个 uid 的角色名：优先在线 State（唯一权威），离线回空串。
// 好友表里存的名字在离线时由调用方自己取，见 friendDisplayName。
func peerName(w *fs2server.World, uid uint32) string {
	if w != nil {
		if act := w.ByUID(uid); act != nil && act.State != nil {
			return act.State.Name
		}
	}
	return ""
}

// trimRunes 按字符（不是字节）截断，避免把一个多字节汉字切成半个。
func trimRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
