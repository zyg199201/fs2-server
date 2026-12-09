package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/chat.go 是 P4 聊天层的 rpc fid → 业务处理分派。
//
// 方向约定（客户端反编译证据，见 .superpowers/sdd/progress.md 的"协议方向全局约定"）：
//
//	rpc_server_* = C2S（客户端主动调用，服务端处理）
//	rpc_client_* = S2C（服务端推给客户端，客户端装 handler）
//
// rpc.cfg `module:cmd/chat` 的 8 条函数：
//
//	rpc_client_broadcast        fid 386, arg_count 2  [int, chat_t]         S2C  本任务实现（禁词命中时改发）
//	rpc_client_chat             fid 387, arg_count 2  [int, chat_t]         S2C  本任务实现（普通聊天出口）
//	rpc_client_hide_npc_say     fid 388, arg_count 2  [int, int]            S2C  只登记，不实现
//	rpc_client_npc_say          fid 389, arg_count 4  [int, int, string, int] S2C 只登记，不实现
//	rpc_client_reward_broadcast fid 390, arg_count 3  [int, string, int]    S2C  只登记，不实现
//	rpc_client_vip_npc_say      fid 391, arg_count 4  [int, int, string, int] S2C 只登记，不实现
//	rpc_server_broadcast        fid 392, arg_count 2  [array, string]       C2S  只登记，不实现
//	rpc_server_chat             fid 393, arg_count 3  [array, int, string]  C2S  本任务实现（入口）
//
// 为什么不实现 386-391 里的其余 4 条与 392：与 Task 14 `Pending` 无写入路径、
// Task 16 `RegisterFightHandlers` 空函数同一处理方式 —— 骨架登记 + 注释，不臆造协议语义。
// 这些 fid 需要 NPC 实例表 / 奖励上下文等本任务范围外的设施。
//
// 帧布局（实测，不是猜的）：proto.PackCall/UnpackCall 都从 ArgList 下标 2 起走，
// 因此 ArgList[1] 那个槽位被**结构性丢弃**、从不参与打包：
//
//	fid 393 rpc_server_chat  ArgList = [ctx, array, int, string]（len 4）
//	    → values 必须 2 个 = (int32 频道, string 正文)。array 槽位不上线。
//	    客户端调用点 `panel/main/chat_input_panel.lua.dec:312`
//	    `rpc_server_chat(ctx, final_channel, regx.filter(msg))` 的实参形状正好吻合。
//	fid 387 rpc_client_chat  ArgList = [ctx, int, chat_t]（len 3）
//	    → values 必须 1 个 = chat_t map（uid/name/channel/poptype/message 5 字段）。
//	    int 槽位不上线。这正是客户端 `net/chat.lua.dec:234`
//	    `rpc_client_chat(ctx, chat_info)` handler 读 chat_info.uid / .channel 的那张表。
//	fid 386 rpc_client_broadcast 同上，1 个 chat_t map；
//	    客户端 `net/chat.lua.dec:596` handler 会自己把 channel 覆盖成 CHANNEL_BROADCAST。
//
// 这条与 Task 8 记账的 "C2 wire 从 i:=2 起打会漏 1 参" 是同一处布局问题：
// 本文件不修 codec，只按 len(ArgList)-2 的既约约束喂对 values 个数。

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

// rpc 函数名，按名字注册，不硬编码编号。名字带 client/server 前缀，与方向一一对应：
// 带 server 的由客户端调用（C2S 入口），带 client 的由服务端推（S2C 出口）。
const (
	fnServerChat      = "rpc_server_chat"      // C2S 入口：玩家发言
	fnClientChat      = "rpc_client_chat"      // S2C 出口：普通聊天行
	fnClientBroadcast = "rpc_client_broadcast" // S2C 出口：禁词命中时改发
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

// HandleClientChat 处理 C2S 入口 rpc_server_chat(393)：把发言广播给同场景其他所有玩家。
//
// args 是 UnpackCall 对 393 的产出，恰为 (int32 频道, string 正文) 两个值；
// uid / name 取发言者 actor 的 State，客户端不传。
//
// 步骤：解析入参 → 取发言者所在场景 → 禁词判定 → 广播 rpc_client_chat(387)。
// 禁词命中时改为广播 rpc_client_broadcast(386) 且 chat_t.message 为空（原文不回显），并 log。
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
			// 禁词命中：改发 386，chat_t.message 留空（原文不回显）
			cs.scenePack(sc, a, fnClientBroadcast, []interface{}{broadcastTMap(m)})
			return
		}
	}
	cs.scenePack(sc, a, fnClientChat, []interface{}{chatTMap(m, m.Message)})
}

// SendSystemTip 给单个玩家发一条弹窗级系统提示（channel=CHANNEL_MSG、poptype=1）。
// 供根包通过 Server.SystemTip 钩子调用（玄关获得物品等），不影响聊天频道。
func SendSystemTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, msg string) {
	sendTeamTip(a, cfg, msg)
}

// HandleServerChat 把服务端主动发起的一条聊天行投递给单个 actor（系统提示、NPC 行等）。
//
// args 里取 int32 作频道、string 作正文；uid / name 取目标 actor 的 State。
// 出口是 S2C 的 rpc_client_chat(387)，payload 为一个 chat_t map。
// 与 HandleClientChat 的区别：这里不遍历场景成员，直投目标 actor 的 Out。
func (cs *ChatService) HandleServerChat(a *fs2server.PlayerActor, args []interface{}) {
	if cs == nil || cs.Cfg == nil || a == nil || a.State == nil || a.Out == nil {
		return
	}
	m, ok := parseChatMsg(args, a)
	if !ok {
		return
	}
	if cs.Forbids != nil {
		if hit, src := cs.Forbids.Hit(m.Message); hit {
			log.Printf("chat: 禁词拦截(单发) uid=%d 命中 %s", a.State.UID, src)
			return
		}
	}
	fi := cs.Cfg.ByName(fnClientChat)
	if fi == nil {
		log.Printf("chat: rpc.cfg 缺 %s", fnClientChat)
		return
	}
	// 走 handler 层通用出口：PackCall + Out 非阻塞投递
	if err := Send(a, cs.Cfg, fi.ID, []interface{}{chatTMap(m, m.Message)}); err != nil {
		log.Printf("chat: pack %s err=%v", fnClientChat, err)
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

// parseChatMsg 从 UnpackCall 的 args 里取出行内容。
//
// C2S 入口是 fid 393 rpc_server_chat，UnpackCall 产出恰为 (int32 频道, string 正文)。
// uid / name 不来自 args —— 393 的 ArgList[1] 那个 array 槽位被"从下标 2 起打"的
// 结构丢弃，C2S 方向根本没有 chat_t（chat_t 只出现在 S2C 出口的 387/386）。
func parseChatMsg(args []interface{}, a *fs2server.PlayerActor) (ChatMsg, bool) {
	m := ChatMsg{
		UID:     a.State.UID,
		Name:    a.State.Name,
		Channel: ChannelWorld,
	}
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

// chatTMap 把 ChatMsg 排成 rpc.cfg chat_t（class_index 62）的 5 字段 map，
// 供 proto.PackCall/packStruct 按字段名打包成 S2C 帧。
// msg 是要下发的正文；禁词命中时传 "" 实现"原文不回显"。
func chatTMap(m ChatMsg, msg string) map[string]interface{} {
	return map[string]interface{}{
		"uid":     int32(m.UID),
		"name":    m.Name,
		"channel": m.Channel,
		"poptype": m.PopType,
		"message": msg,
	}
}

// broadcastTMap 是 chatTMap 的禁词命中版本：正文留空，频道固定为广播频道。
// 客户端 `net/chat.lua.dec:596` 的 handler 会自己把 channel 覆盖成 CHANNEL_BROADCAST，
// 这里照样填对，避免依赖客户端的补丁行为。
func broadcastTMap(m ChatMsg) map[string]interface{} {
	ct := chatTMap(m, "")
	ct["channel"] = ChannelBroadcast
	return ct
}

// ServerChat 把 ChatService 适配成 Handler 接口，注册进 dispatch 表（C2S 入口）。
type ServerChat struct{ CS *ChatService }

func (h ServerChat) Handle(a *fs2server.PlayerActor, args []interface{}) {
	h.CS.HandleClientChat(a, args)
}

// RegisterChatHandlers 把聊天层的 C2S fid 注册进 dispatch 表。
//
// 只注册 rpc_server_chat(393)。392 rpc_server_broadcast 同为 C2S 但只登记不实现
// （见文件头）；386/387 是 S2C 出口，388-391 只登记不实现，均不进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），与组队层同策略。
func RegisterChatHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, cs *ChatService) {
	if dispatch == nil || cfg == nil || cs == nil {
		return
	}
	if fi := cfg.ByName(fnServerChat); fi != nil {
		dispatch[fi.ID] = ServerChat{CS: cs}
	}
}
