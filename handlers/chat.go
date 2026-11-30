package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/chat.go 是 P4 聊天层的 rpc fid → 业务处理分派。
//
// rpc.cfg `module:cmd/chat` 的 8 条函数（fid 由 proto 载入时确定，这里只按名字注册）：
//
//	rpc_client_broadcast       fid 386, arg_count 2  [int, chat_t]      C2S  只登记，不实现
//	rpc_client_chat            fid 387, arg_count 2  [int, chat_t]      C2S  本任务实现（入口）
//	rpc_client_hide_npc_say    fid 388, arg_count 2  [int, int]         C2S  只登记，不实现
//	rpc_client_npc_say         fid 389, arg_count 4  [int,int,string,int] C2S 只登记，不实现
//	rpc_client_reward_broadcast fid 390, arg_count 3 [int,string,int]   C2S  只登记，不实现
//	rpc_client_vip_npc_say     fid 391, arg_count 4  [int,string,int,...] C2S 只登记，不实现
//	rpc_server_broadcast       fid 392, arg_count 2  [array, string]    S2C  本任务实现（出口，禁词命中时改发）
//	rpc_server_chat            fid 393, arg_count 3  [array, int, string] S2C 本任务实现（出口）
//
// 为什么不实现 386/388/389/390/391：与 Task 14 `Pending` 无写入路径、Task 16
// `RegisterFightHandlers` 空函数同一处理方式 —— 骨架登记 + 注释，不臆造协议语义。
// 这些 fid 需要 NPC 实例表 / 奖励上下文等本任务范围外的设施。
//
// 帧布局的实测依据（不是猜的）：
//   rpc.cfg 里 392 的 arg_count 2 与 393 的 arg_count 3 都多一个前置的 arg_type:3
//   （全表唯一的 "array" 类型槽位）。客户端 `panel/main/chat_input_panel.lua` 的
//   调用点恰好是 `rpc_server_broadcast(ctx, msg)`（1 个值）与
//   `rpc_server_chat(ctx, channel, msg)`（2 个值）—— 即 arg_type:3 那个槽位
//   就是框架注入的 ctx，不上线。proto.PackCall 从 ArgList 下标 2 起打包，
//   正好跳过该槽位，因此 393 传 (channel, message)、392 传 (message) 即可。
//   这条与 Task 8 记账的 "C2 wire 从 i:=2 起打会漏 1 参" 是同一处布局问题的镜像。

// 频道号，原文取自 `data/logic_const.lua.dec`（客户端常量表，非本服务端定义）。
const (
	ChannelTeam      int32 = 0
	ChannelPrivate   int32 = 1
	ChannelWorld     int32 = 2
	ChannelCurrent   int32 = 3
	ChannelSystem    int32 = 4
	ChannelTips      int32 = 5
	ChannelGroup     int32 = 6
	ChannelFaction   int32 = 7
	ChannelBroadcast int32 = 9
	ChannelMsg       int32 = 12
)

// rpc 函数名，按名字注册，不硬编码编号。
const (
	fnClientChat      = "rpc_client_chat"
	fnServerChat      = "rpc_server_chat"
	fnServerBroadcast = "rpc_server_broadcast"
)

// ChatMsg 是一条聊天消息的业务表示。
type ChatMsg struct {
	UID     uint32
	Name    string
	Channel int32
	PopType int32
	Message string
}

// ChatService 是聊天层的门面。World 提供"发言者所在场景"，Cfg 提供帧封包，
// Forbids 提供禁词过滤。
type ChatService struct {
	World   *fs2server.World
	Cfg     *proto.RpcConfig
	Forbids *fs2server.ForbidFilter
}

// HandleClientChat 处理 rpc_client_chat(387)：把发言广播给同场景其他所有玩家。
//
// 步骤：解析入参 → 取发言者所在场景 → 禁词判定 → 广播 rpc_server_chat(393)。
// 禁词命中时改为广播 rpc_server_broadcast(392) 且消息体为空（原文不回显），并 log。
func (cs *ChatService) HandleClientChat(a *fs2server.PlayerActor, args []interface{}) {
	if cs == nil || cs.World == nil || cs.Cfg == nil || a == nil || a.State == nil {
		return
	}
	m, ok := parseChatMsg(args, a)
	if !ok || m.Message == "" {
		return
	}
	// 只广播给同场景：没有场景索引就没有广播目标，直接丢弃。
	sc := cs.World.SceneOf(a.State.UID)
	if sc == nil {
		return
	}
	if cs.Forbids != nil {
		if hit, src := cs.Forbids.Hit(m.Message); hit {
			log.Printf("chat: 禁词拦截 uid=%d name=%q 命中 %s", a.State.UID, m.Name, src)
			// 禁词命中：改发 392，消息体留空
			cs.scenePack(sc, a, fnServerBroadcast, []interface{}{""})
			return
		}
	}
	cs.scenePack(sc, a, fnServerChat, []interface{}{m.Channel, m.Message})
}

// HandleServerChat 把服务端主动发起的一条聊天行投递给单个 actor（系统提示、NPC 行等）。
//
// args 按 rpc_server_chat(393) 的有效负载排列 [array, int, string]：
// 取其中的 int32 作频道、最后一个 string 作正文；array 槽位是 ctx 占位（见文件头）。
// 与 HandleClientChat 的区别：这里不遍历场景成员，直投目标 actor 的 Out。
func (cs *ChatService) HandleServerChat(a *fs2server.PlayerActor, args []interface{}) {
	if cs == nil || cs.Cfg == nil || a == nil || a.Out == nil {
		return
	}
	var channel int32
	var msg string
	for _, v := range args {
		switch x := v.(type) {
		case int32:
			channel = x
		case string:
			msg = x
		}
	}
	if msg == "" {
		return
	}
	if cs.Forbids != nil {
		if hit, src := cs.Forbids.Hit(msg); hit {
			log.Printf("chat: 禁词拦截(单发) uid=%d 命中 %s", a.State.UID, src)
			return
		}
	}
	fi := cs.Cfg.ByName(fnServerChat)
	if fi == nil {
		log.Printf("chat: rpc.cfg 缺 %s", fnServerChat)
		return
	}
	// 走 handler 层通用出口：PackCall + Out 非阻塞投递
	if err := Send(a, cs.Cfg, fi.ID, []interface{}{channel, msg}); err != nil {
		log.Printf("chat: pack %s err=%v", fnServerChat, err)
	}
}

// scenePack 封包并经 Scene.Broadcast 投递给同场景其他人。
// excludeUID 传 a.UID —— 与 Scene.Members 的键（scene.go:49 用 a.UID）对齐；
// 登录路径须保证 a.UID == a.State.UID（Task 12 I1 确立的约定）。
func (cs *ChatService) scenePack(sc *fs2server.Scene, sender *fs2server.PlayerActor, fnName string, values []interface{}) {
	fi := cs.Cfg.ByName(fnName)
	if fi == nil {
		log.Printf("chat: rpc.cfg 缺 %s", fnName)
		return
	}
	pak, err := proto.PackCall(cs.Cfg, fi.ID, values)
	if err != nil {
		log.Printf("chat: pack %s err=%v", fnName, err)
		return
	}
	sc.Broadcast(sender, sender.UID, pak.Bytes())
}

// parseChatMsg 从 UnpackCall 的 args 里取出 ChatMsg。
//
// rpc.cfg 声明 rpc_client_chat(387) 为 [int, chat_t]，但客户端真实调用点
// （`net/chat.lua`、`panel2/main_ui/main.lua` 等十几处）只传 chat_t 表本身，
// 即与 392/393 相同的"前置槽位被框架吃掉"布局。因此这里按"args 里找 chat_t 表"
// 为主路径，找不到表时退化为 [int, string] 直取，两种布局都能吃到。
func parseChatMsg(args []interface{}, a *fs2server.PlayerActor) (ChatMsg, bool) {
	m := ChatMsg{
		UID:     a.State.UID,
		Name:    a.State.Name,
		Channel: ChannelWorld,
	}
	var ct map[string]interface{}
	for _, v := range args {
		if mm, ok := v.(map[string]interface{}); ok {
			ct = mm
			break
		}
	}
	if ct == nil {
		for _, v := range args {
			switch x := v.(type) {
			case int32:
				m.Channel = x
			case string:
				m.Message = x
			}
		}
		return m, m.Message != ""
	}
	if uid, ok := chatInt32(ct, "uid"); ok && uid > 0 {
		m.UID = uint32(uid)
	}
	if name := chatString(ct, "name"); name != "" {
		m.Name = name
	}
	if ch, ok := chatInt32(ct, "channel"); ok {
		m.Channel = ch
	} else if v, ok := args[0].(int32); ok {
		m.Channel = v
	}
	if pt, ok := chatInt32(ct, "poptype"); ok {
		m.PopType = pt
	}
	m.Message = chatString(ct, "message")
	return m, true
}

// chatString 取 chat_t 的 string 字段；unpack 对 field_type:1 产出 string。
func chatString(ct map[string]interface{}, key string) string {
	s, _ := ct[key].(string)
	return s
}

// chatInt32 取 chat_t 的 int 字段。返回 false 表示该字段不存在（非 int32）。
func chatInt32(ct map[string]interface{}, key string) (int32, bool) {
	if v, ok := ct[key].(int32); ok {
		return v, true
	}
	return 0, false
}

// ClientChat 把 ChatService 适配成 Handler 接口，注册进 dispatch 表。
type ClientChat struct{ CS *ChatService }

func (h ClientChat) Handle(a *fs2server.PlayerActor, args []interface{}) {
	h.CS.HandleClientChat(a, args)
}

// RegisterChatHandlers 把聊天相关的 C2S fid 注册进 dispatch 表。
//
// 只注册 rpc_client_chat(387)。386/388/389/390/391 见文件头的"只登记不实现"清单；
// 392/393 是 S2C 出口，不进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），与组队层同策略。
func RegisterChatHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, cs *ChatService) {
	if dispatch == nil || cfg == nil || cs == nil {
		return
	}
	if fi := cfg.ByName(fnClientChat); fi != nil {
		dispatch[fi.ID] = ClientChat{CS: cs}
	}
}
