package handlers

import (
	socialpkg "fs2server/internal/social"
	"log"

	"fs2server"
	proto "fs2server/internal/protocol"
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
//	rpc_client_broadcast        fid 386, arg_count 2  [int, chat_t]         S2C  禁词命中时改发
//	rpc_client_chat             fid 387, arg_count 2  [int, chat_t]         S2C  普通聊天出口
//	rpc_client_hide_npc_say     fid 388, arg_count 2  [int, int]            S2C  只登记，不实现
//	rpc_client_npc_say          fid 389, arg_count 4  [int, int, string, int] S2C 只登记，不实现
//	rpc_client_reward_broadcast fid 390, arg_count 3  [int, string, int]    S2C  只登记，不实现
//	rpc_client_vip_npc_say      fid 391, arg_count 4  [int, int, string, int] S2C  只登记，不实现
//	rpc_server_broadcast        fid 392, arg_count 2  [array, string]       C2S  已实现（传音入口）
//	rpc_server_chat             fid 393, arg_count 3  [array, int, string]  C2S  已实现（普通发言入口）
//
// 帧布局（实测，不是猜的）：proto.PackCall/UnpackCall 都从 ArgList 下标 2 起走，
// 因此 ArgList[1] 那个槽位被**结构性丢弃**、从不参与打包：
//
//	fid 393 rpc_server_chat  ArgList = [ctx, array, int, string]（len 4）
//	    → values 必须 2 个 = (int32 频道, string 正文)。array 槽位不上线。
//	    客户端调用点 `panel/main/chat_input_panel.lua.dec:312`
//	    `rpc_server_chat(ctx, final_channel, regx.filter(msg))` 的实参形状正好吻合。
//	fid 392 rpc_server_broadcast ArgList = [ctx, array, string]（len 3）
//	    → values 必须 1 个 = (string 正文)。array 槽位不上线；频道由入口固定为传音。
//	    客户端调用点 `panel/main/chat_input_panel.lua.dec:287`
//	    `rpc_server_broadcast(ctx, regx.filter(msg))`，用于"传音"频道发言。
//	fid 387 rpc_client_chat  ArgList = [ctx, int, chat_t]（len 3）
//	    → values 必须 1 个 = chat_t map（uid/name/channel/poptype/message 5 字段）。
//	    客户端 `net/chat.lua.dec:234` `rpc_client_chat(ctx, chat_info)` 读这张表。
//	fid 386 rpc_client_broadcast 同上，1 个 chat_t map；
//	    客户端 `net/chat.lua.dec:596` handler 会自己把 channel 覆盖成 CHANNEL_BROADCAST。
//
// 频道语义（2026-12-10 修复）。客户端 `panel/main/chat_input_panel.lua.dec` 的输入
// 面板给玩家提供 6 个可发送频道：当前/队伍/团队/家族/世界/传音。原实现把所有频道
// 一律按"同场景广播"发出，队伍/团队/世界/传音全部串台；本实现按频道分流：
//
//	当前 CURRENT=3            → 同场景所有成员（含发言者本人）
//	队伍 TEAM=0 / 团队 GROUP=6 → 队伍成员（两者同源 TeamManager，仅客户端显示不同；
//	                            不在队伍时降级为仅回显发言者）
//	世界 WORLD=2              → 全服在线
//	传音 BROADCAST=9          → 全服在线（客户端走独立入口 392，393 带 9 同样兼容）
//	家族 FACTION=7            → 家族系统尚未实现（玩家自建家族的成员表缺失），
//	                            先按同场景兜底；家族系统落地后改为按家族成员投递
//	系统 SYSTEM=4             → 仅服务端可发（成汤之乱公告等走 HandleServerChat）；
//	                            玩家发言直接忽略，防止伪造系统消息
//
// 所有频道都会把消息回投给发言者本人：客户端没有本地回显，服务端不包含发言者时，
// 玩家只能看到别人的消息、看不到自己刚发的话。
//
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
	fnServerChat      = "rpc_server_chat"      // C2S 入口：玩家在普通频道发言
	fnServerBroadcast = "rpc_server_broadcast" // C2S 入口：传音频道发言（独立 fid 392）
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

// ChatService 是聊天层的门面。World 提供在线表与场景索引，Cfg 提供帧封包，
// Forbids 提供禁词过滤，Teams 提供队伍/团队频道的成员来源（nil 时该两频道
// 降级为仅回显发言者）。
type ChatService struct {
	World   *fs2server.World
	Cfg     *proto.RpcConfig
	Forbids *socialpkg.ForbidFilter
	Teams   *fs2server.TeamManager
}

// HandleClientChat 处理 C2S 入口 rpc_server_chat(393)：按频道分流投递。
//
// args 是 UnpackCall 对 393 的产出，恰为 (int32 频道, string 正文) 两个值；
// uid / name 取发言者 actor 的 State，客户端不传。
func chatPlayerChannelAllowed(ch int32) bool {
	switch ch {
	case ChannelTeam, ChannelWorld, ChannelCurrent, ChannelGroup, ChannelFaction, ChannelBroadcast:
		return true
	}
	return false
}

func (cs *ChatService) HandleClientChat(a *fs2server.PlayerActor, args []interface{}) {
	if cs == nil || cs.World == nil || cs.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerChat, args, 2, 2) {
		return
	}
	ch, ok := guardInt32(a, fnServerChat, args, 0, 0, 12)
	if !ok {
		return
	}
	if !chatPlayerChannelAllowed(ch) {
		reject(a, fnServerChat, "channel not allowed")
		return
	}
	if _, ok := guardString(a, fnServerChat, args, 1, 1024, false); !ok {
		return
	}
	m, ok := parseChatMsg(args, a)
	if !ok {
		return
	}
	cs.routeChat(m)
}

// HandleClientBroadcast 处理 C2S 入口 rpc_server_broadcast(392)：传音频道发言。
//
// 客户端输入面板选中"传音"时走这条（`chat_input_panel.lua.dec:284-287`，发前会
// 弹"消耗一个千里传音符"确认），args 只有正文（ArgList 的 array 槽位被结构性
// 丢弃），频道固定 CHANNEL_BROADCAST，不需要客户端传。
func (cs *ChatService) HandleClientBroadcast(a *fs2server.PlayerActor, args []interface{}) {
	if cs == nil || cs.World == nil || cs.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerBroadcast, args, 1, 1) {
		return
	}
	if _, ok := guardString(a, fnServerBroadcast, args, 0, 1024, false); !ok {
		return
	}
	msg := ""
	for _, v := range args {
		if s, ok := v.(string); ok && s != "" {
			msg = s
		}
	}
	if msg == "" {
		return
	}
	cs.routeChat(ChatMsg{
		UID:     a.State.UID,
		Name:    a.State.Name,
		Channel: ChannelBroadcast,
		Message: msg,
	})
}

// routeChat 是聊天分流的唯一入口：先做禁词判定，再按频道选受众投递。
//
// 两个硬约束：
//   - 正常消息的受众必须包含发言者本人 —— 客户端不做本地回显，不回投就是
//     "自己说的话只有别人能看到"；
//   - 禁词命中时受众收到 386 空正文（原文不回显、不含发言者），发言者本人
//     改收一条弹窗提示，避免自己的聊天框里出现一条空白行。
func (cs *ChatService) routeChat(m ChatMsg) {
	if m.Message == "" {
		return
	}
	if cs.Forbids != nil {
		if hit, src := cs.Forbids.Hit(m.Message); hit {
			log.Printf("chat: 禁词拦截 uid=%d name=%q 频道=%d 命中 %s", m.UID, m.Name, m.Channel, src)
			cs.dispatch(m, fnClientBroadcast, true)
			if target := cs.World.ByUID(m.UID); target != nil {
				sendTeamTip(target, cs.Cfg, "发言包含违禁词，已被屏蔽")
			}
			return
		}
	}
	cs.dispatch(m, fnClientChat, false)
}

// dispatch 按频道选择受众并投递一帧。
//
// fnName 决定出口帧型：正常走 387 rpc_client_chat，禁词走 386 rpc_client_broadcast；
// forbidden=true 时正文置空且不投给发言者（发言者由 routeChat 单独发弹窗提示）。
func (cs *ChatService) dispatch(m ChatMsg, fnName string, forbidden bool) {
	// 非玩家频道：系统/私聊/提示/弹窗只能由服务端下发。
	// 玩家从 393 伪造这些频道会直接污染客户端 UI（例如伪造系统公告），一律忽略。
	switch m.Channel {
	case ChannelSystem, ChannelPrivate, ChannelTips, ChannelMsg:
		log.Printf("chat: 忽略非玩家频道发言 uid=%d 频道=%d", m.UID, m.Channel)
		return
	}

	pak, ok := cs.packChat(m, fnName, forbidden)
	if !ok {
		return
	}

	includeSelf := !forbidden
	switch m.Channel {
	case ChannelTeam, ChannelGroup:
		cs.sendTeam(m, pak, includeSelf)
	case ChannelWorld, ChannelBroadcast:
		cs.sendWorld(m, pak, includeSelf)
	default:
		// 当前频道、家族频道（本次按场景兜底，见文件头）、未知频道
		cs.sendScene(m, pak, includeSelf)
	}
}

// packChat 按出口帧型打包 chat_t。
// 387 用 chatTMap（正文=玩家原文），386 用 broadcastTMap（正文留空、频道固定广播）。
func (cs *ChatService) packChat(m ChatMsg, fnName string, forbidden bool) ([]byte, bool) {
	fi := cs.Cfg.ByName(fnName)
	if fi == nil {
		log.Printf("chat: rpc.cfg 缺 %s", fnName)
		return nil, false
	}
	var values []interface{}
	if forbidden || fnName == fnClientBroadcast {
		values = []interface{}{broadcastTMap(m)}
	} else {
		values = []interface{}{chatTMap(m, m.Message)}
	}
	pak, err := proto.PackCall(cs.Cfg, fi.ID, values)
	if err != nil {
		log.Printf("chat: pack %s err=%v", fnName, err)
		return nil, false
	}
	return pak.Bytes(), true
}

// sendScene 投递给发言者所在场景的所有成员。
// excludeUID=0 表示不排除任何人（玩家 uid 从 100001 起，0 不是合法 uid），
// 发言者本人也会收到自己的消息。
func (cs *ChatService) sendScene(m ChatMsg, pak []byte, includeSelf bool) {
	sc := cs.World.SceneOf(m.UID)
	if sc == nil {
		// 不在场景（异常路径）：至少回显给发言者本人，避免消息凭空消失。
		if includeSelf {
			cs.sendUIDs([]uint32{m.UID}, m.UID, true, pak)
		}
		return
	}
	exclude := uint32(0)
	if !includeSelf {
		exclude = m.UID
	}
	sc.Broadcast(nil, exclude, pak)
}

// sendTeam 投递给发言者所在队伍的成员（队伍/团队频道共用）。
// 不在队伍或 TeamManager 未注入时降级为仅投递发言者本人 —— 至少让玩家看到
// 自己的发言，而不是点了发送毫无反应。
func (cs *ChatService) sendTeam(m ChatMsg, pak []byte, includeSelf bool) {
	var uids []uint32
	if cs.Teams != nil {
		uids = cs.Teams.MemberUIDs(m.UID)
	}
	if len(uids) == 0 {
		uids = []uint32{m.UID}
	}
	cs.sendUIDs(uids, m.UID, includeSelf, pak)
}

// sendWorld 投递给全服在线玩家（世界/传音频道共用）。
func (cs *ChatService) sendWorld(m ChatMsg, pak []byte, includeSelf bool) {
	for _, target := range cs.World.AllOnline() {
		if !includeSelf && target != nil && target.State != nil && target.State.UID == m.UID {
			continue
		}
		cs.sendActor(target, pak)
	}
}

// sendUIDs 按 uid 列表投递同一帧；不在线的 uid 静默跳过。
// includeSelf=false 时跳过发言者本人（禁词空帧用）。
func (cs *ChatService) sendUIDs(uids []uint32, selfUID uint32, includeSelf bool, pak []byte) {
	for _, uid := range uids {
		if !includeSelf && uid == selfUID {
			continue
		}
		cs.sendActor(cs.World.ByUID(uid), pak)
	}
}

// sendActor 把已打包的一帧非阻塞投递到目标 actor 的 Out。
// Out 满或 actor 已关闭时丢弃并打日志（与 Scene.sendToActor 同口径）。
func (cs *ChatService) sendActor(target *fs2server.PlayerActor, pak []byte) {
	if target == nil || target.Out == nil || len(pak) == 0 {
		return
	}
	if !target.SendOut(pak) {
		uid := uint32(0)
		if target.State != nil {
			uid = target.State.UID
		}
		log.Printf("chat: 投递丢弃 uid=%d（Out 已满或 actor 已关闭）", uid)
	}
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
// 与 HandleClientChat 的区别：这里不遍历受众，直投目标 actor 的 Out。
// 成汤之乱的系统频道公告（channel=4）由 main.go 的 ChengtangChatTo 闭包走这条。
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

// ServerBroadcast 把 ChatService 的传音入口适配成 Handler 接口（C2S fid 392）。
type ServerBroadcast struct{ CS *ChatService }

func (h ServerBroadcast) Handle(a *fs2server.PlayerActor, args []interface{}) {
	h.CS.HandleClientBroadcast(a, args)
}

// RegisterChatHandlers 把聊天层的 C2S fid 注册进 dispatch 表。
//
// 注册 rpc_server_chat(393) 与 rpc_server_broadcast(392)：前者是普通频道发言，
// 后者是传音频道发言。386/387 是 S2C 出口，388-391 只登记不实现，均不进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），与组队层同策略。
func RegisterChatHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, cs *ChatService) {
	if dispatch == nil || cfg == nil || cs == nil {
		return
	}
	if fi := cfg.ByName(fnServerChat); fi != nil {
		dispatch[fi.ID] = ServerChat{CS: cs}
	}
	if fi := cfg.ByName(fnServerBroadcast); fi != nil {
		dispatch[fi.ID] = ServerBroadcast{CS: cs}
	}
}
