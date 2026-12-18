package handlers

import (
	proto "fs2server/internal/protocol"
	socialpkg "fs2server/internal/social"
	"fs2server/internal/validate"
	"log"
	"sort"
	"strconv"
	"time"

	"fs2server"
)

// handlers/friend.go 是 P4 好友层（申请 / 确认 / 删除）的 rpc fid → 业务处理分派。
//
// 命名方向的实测依据（不是猜的，取自客户端反编译产物）：
//
//	_offline/exported/game/net/friend.lua.dec 是**客户端**代码（引用
//	uiutil.show_confirm_dialog / context.get_panel / main_wnd:flash_window 等
//	客户端运行时 API）。在该文件里：
//	  - `function rpc_client_add_friend_confirm(context, from_id, from_name, msg)`
//	    （friend.lua.dec:171）是**客户端实现的 handler**，弹"请求加好友"确认框 → 服务端发、客户端收 = S2C
//	  - `rpc_server_add_friend_confirm(context, from_id, 1|2)`（friend.lua.dec:179/184）
//	    是**客户端主动调用**，接受传 1、拒绝传 2 → 客户端发、服务端收 = C2S
//	即 rpc_client_* = S2C（服务端发），rpc_server_* = C2S（客户端发）。
//	同项目 handlers/team.go 用的正是这一约定（rpc_server_create_team 等 5 条全是 C2S 入口）；
//	handlers/chat.go 把 rpc_client_chat 当 C2S 入口，方向是反的，属既有遗留，不在本任务范围。
//
// rpc.cfg `module:module/friend/friend` 的关键 fid（编号由 proto 载入时确定，这里只按名字引用）：
//
//	rpc_server_add_friend          fid 548, arg_count 2  [array, int32]            C2S **申请加好友**（本任务实现）
//	rpc_server_add_friend_confirm  fid 549, arg_count 3  [array, int32, int32]    C2S **接受(1)/拒绝(2)**（本任务实现）
//	rpc_server_del_friend          fid 551, arg_count 2  [array, int32]            C2S **删除好友**（本任务实现）
//	rpc_server_friend_query_info   fid 560, arg_count 2  [array, int32]            C2S **拉好友信息**（-1 全量 / uid 单个，本任务实现）
//	rpc_server_query_friend        fid 565, arg_count 2  [array, string]           C2S 查询玩家详情（已实现，回 535）
//	rpc_client_add_friend_confirm  fid 527, arg_count 4  [int32,int32,string,string] S2C **弹窗**（本任务发送）
//	rpc_client_del_friend          fid 529, arg_count 2  [int32, int32]            S2C **删除推送**（本任务发送）
//	rpc_client_all_friend_info     fid 528, arg_count 2  [int32, all_friend_info_t] S2C **全量好友列表**（本任务发送）
//	rpc_client_friend_info         fid 537, arg_count 2  [int32, friend_t]         S2C **单条好友数据**（本任务发送）
//
// C2S 入口的客户端调用点（arg 布局的直接证据）：
//	rpc_server_add_friend(context, id)        panel/friend/friend_window.lua.dec:81
//	                                         panel/friend/friend_info_panel.lua.dec:23
//	rpc_server_del_friend(context, id)        panel/friend/friend_info_panel.lua.dec:100
//	rpc_server_query_friend(context, tostring(id)) panel/friend/find_friend_panel.lua.dec:117
//	rpc_server_friend_query_info(ctx, -1 | id)     panel/friend/friend_data.lua.dec:353/375
//
// 565 的响应是把 PlayerState 拼成 friend_detail_info_t（rpc.cfg class 96，14 字段），
// 已实现（见下方 QueryHandler）。

// rpc 函数名，按名字注册，不硬编码编号。
const (
	fnServerAddFriend        = "rpc_server_add_friend"         // 548 C2S 申请
	fnServerAddFriendConfirm = "rpc_server_add_friend_confirm" // 549 C2S 接受/拒绝
	fnServerDelFriend        = "rpc_server_del_friend"         // 551 C2S 删除
	fnServerQueryFriend      = "rpc_server_query_friend"       // 565 C2S 查详情
	fnServerFriendQueryInfo  = "rpc_server_friend_query_info"  // 560 C2S 拉好友信息（-1 全量 / uid 单个）
	fnClientFriendDetail     = "rpc_client_friend_detail_info" // 535 S2C 玩家详情（弹面板）
	fnClientAddFriendConfirm = "rpc_client_add_friend_confirm" // 527 S2C 弹窗
	fnClientDelFriend        = "rpc_client_del_friend"         // 529 S2C 删除推送
	fnClientFriendInfo       = "rpc_client_friend_info"        // 537 S2C 单条好友数据
	fnClientAllFriendInfo    = "rpc_client_all_friend_info"    // 528 S2C 全量好友列表
)

// 549 的决定取值，原文取自 net/friend.lua.dec:179（接受传 1）/ :184（拒绝传 2）。
const (
	friendConfirmAccept int32 = 1
	friendConfirmReject int32 = 2
)

// FriendService 是好友层门面：World 提供在线表（跨 actor 投递），Cfg 提供帧封包，
// Chat 存私聊历史（558/539），Forbids 提供私聊禁词过滤。
type FriendService struct {
	World   *fs2server.World
	Cfg     *proto.RpcConfig
	Chat    *FriendChatStore
	Forbids *socialpkg.ForbidFilter
	// PlayersDir 是角色存档目录。好友关系必须**双向落盘**：对方离线时没有
	// actor 可投递，只能直接改写它的存档（见 friend_persist.go 的说明）。
	// 空串 = 不落盘，测试环境无需建目录。
	PlayersDir string
}

// FriendApplyOutMsg 投递给**申请者自己**：在自己 goroutine 里读自己的 Name（无跨
// goroutine 读别人 State），再把这个名字带给被申请者。这是取对方名字唯一无竞态的路径。
type FriendApplyOutMsg struct {
	TargetUID uint32
	// Message 是验证信息（553 传玩家输入；548 直发时为空串）。
	// 空串 + 对方设置"需要验证"时，会先给申请者推 531 弹输入框。
	Message string
	// Dir 是角色存档目录；空 = 跳过离线申请单（测试环境不落盘）。
	Dir   string
	World *fs2server.World
	Cfg   *proto.RpcConfig
}

func (m FriendApplyOutMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.World == nil || st.UID == 0 || st.UID == m.TargetUID {
		return
	}
	fromName := st.Name
	if fromName == "" {
		fromName = strconv.FormatUint(uint64(st.UID), 10)
	}
	ap := fs2server.FriendApply{
		FromUID:  st.UID,
		FromName: fromName,
		Message:  m.Message,
		Time:     int32(time.Now().Unix()),
	}

	target := m.World.ByUID(m.TargetUID)
	if target == nil || target.In == nil {
		// 对方离线：申请**不能丢**。写进它的存档，等它上线拉好友列表时补推 527。
		// 原实现这里只有一行日志就 return —— 真机表现就是"对方永远收不到申请"。
		m.persistApply(ap)
		return
	}
	msg := FriendApplyMsg{FromUID: st.UID, FromName: fromName, Message: m.Message, World: m.World, Cfg: m.Cfg}
	if !target.Send(msg) {
		// In 满或目标已下线（actor 关闭）：落到离线申请单，语义不变。
		log.Printf("friend: 目标 In 满或已下线，改写入离线申请单 uid=%d from=%d", m.TargetUID, st.UID)
		m.persistApply(ap)
	}
}

// persistApply 把申请写进对方存档（对方离线或收件箱满时调用）。
func (m FriendApplyOutMsg) persistApply(ap fs2server.FriendApply) {
	if m.Dir == "" {
		log.Printf("friend: 申请目标不在线且未注入存档目录，申请丢失 uid=%d from=%d",
			m.TargetUID, ap.FromUID)
		return
	}
	wrote, err := addApplyOnDisk(m.Dir, m.TargetUID, ap)
	if err != nil {
		log.Printf("friend: 离线申请落盘失败 uid=%d from=%d err=%v", m.TargetUID, ap.FromUID, err)
		return
	}
	log.Printf("friend: 目标不在线，申请已写入离线申请单 uid=%d from=%d 写入=%v",
		m.TargetUID, ap.FromUID, wrote)
}

// FriendApplyMsg 是"有人申请加我为好友"，投递给**被申请者**的 In。
type FriendApplyMsg struct {
	FromUID  uint32
	FromName string
	Message  string
	World    *fs2server.World
	Cfg      *proto.RpcConfig
}

func (m FriendApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 || st.UID == m.FromUID {
		return
	}
	if _, already := st.Friends[m.FromUID]; already {
		log.Printf("friend: 已是好友，忽略重复申请 uid=%d from=%d", st.UID, m.FromUID)
		return
	}

	// 按被申请者自己的"好友验证"设置分支（556 写入，默认 0 = 允许所有人）。
	switch st.FriendConfig.Authentication {
	case friendAuthReject:
		log.Printf("friend: 拒绝申请（目标设置为不允许加好友）uid=%d from=%d", st.UID, m.FromUID)
		return
	case friendAuthNeed:
		if m.Message == "" {
			// 对方要求验证：先让申请者自己弹"输入验证信息"框，
			// 填完后客户端会回 553，再走一次这条链路（这次带 Message）。
			log.Printf("friend: 目标需验证，向申请者要验证信息 uid=%d from=%d", st.UID, m.FromUID)
			if other := m.World.ByUID(m.FromUID); other != nil && other.In != nil {
				if !other.Send(FriendAuthAskMsg{TargetUID: st.UID, TargetName: st.Name, Cfg: m.Cfg}) {
					log.Printf("friend: 申请者 In 满或已下线，验证请求丢弃 uid=%d from=%d", st.UID, m.FromUID)
				}
			}
			return
		}
	}

	fs2server.EnsureFriendRequests(st)
	st.FriendRequests[m.FromUID] = m.FromName
	// 同步进 FriendInbox：在线收到的申请也要进同一份待答复清单，
	// 否则"接受/拒绝时清理"只清 map 而清单里残留，下次登录会再弹一次。
	ap := fs2server.FriendApply{
		FromUID:  m.FromUID,
		FromName: m.FromName,
		Message:  m.Message,
		Time:     int32(time.Now().Unix()),
	}
	upsertFriendApply(st, ap)
	// S2C 527：给被申请者客户端弹"请求加好友"确认框（friend.lua.dec:171-191）。
	// 走 pushApplyOnce 记录本次会话已弹过，首次 560(-1) 补推离线申请时不会重复。
	pushApplyOnce(m.Cfg, a, ap)
}

// upsertFriendApply 往待答复清单里写一条（同一申请者只保留最新一条）。
func upsertFriendApply(st *fs2server.PlayerState, ap fs2server.FriendApply) {
	if st == nil || ap.FromUID == 0 {
		return
	}
	for i := range st.FriendInbox {
		if st.FriendInbox[i].FromUID == ap.FromUID {
			st.FriendInbox[i] = ap
			return
		}
	}
	fs2server.AppendFriendInbox(st, ap)
}

// dropFriendApply 从待答复清单里移除某个申请者。
// 接受 / 拒绝 / 删好友 三条路径都要调用：清单与 FriendRequests 必须同步清空，
// 否则"已答复"的申请会在下次登录被当成未答复而重新弹 527。
func dropFriendApply(st *fs2server.PlayerState, uid uint32) {
	if st == nil || len(st.FriendInbox) == 0 {
		return
	}
	out := st.FriendInbox[:0]
	for _, ap := range st.FriendInbox {
		if ap.FromUID != uid {
			out = append(out, ap)
		}
	}
	fs2server.SetFriendInbox(st, out)
}

// FriendAcceptMsg 是"我接受了 FromUID 的申请"，投递给**确认方自己**的 In。
//
// 确认成功后必须**双向写入**：确认方写自己这一侧 Friends[FromUID]，再往申请者的
// In 投递 FriendAddedMsg，让申请者在**自己的 goroutine** 里写 Friends[本方 UID]。
// 申请者不在线时投递无处可去 —— 这时改为直接补写它的存档文件（见 friend_persist.go）。
// 只写确认方一侧会让关系不对称（真机故障：九黎有河洛、河洛没有九黎）。
type FriendAcceptMsg struct {
	FromUID uint32
	// Dir 是角色存档目录；空 = 跳过离线补写（测试环境不落盘）。
	Dir   string
	World *fs2server.World
	Cfg   *proto.RpcConfig
}

// ensureReverse 保证"对方那一侧"也有这条关系：
// 在线 → 投递 FriendAddedMsg（对方 goroutine 写内存态，下线时随存档保存）；
// 离线 → 直接补写对方存档（否则这条反向关系永久丢失）。
func (m FriendAcceptMsg) ensureReverse(st *fs2server.PlayerState, myName string) {
	if m.FromUID == 0 || st.UID == 0 || st.UID == m.FromUID {
		return
	}
	if m.World != nil {
		if other := m.World.ByUID(m.FromUID); other != nil && other.In != nil {
			if other.Send(FriendAddedMsg{ByUID: st.UID, ByName: myName, World: m.World, Cfg: m.Cfg}) {
				return
			}
			log.Printf("friend: 申请者 In 满或已下线，改走存档补写 uid=%d from=%d", st.UID, m.FromUID)
		}
	}
	if m.Dir == "" {
		log.Printf("friend: 申请者不在线且未注入存档目录，反向关系未写 uid=%d from=%d", st.UID, m.FromUID)
		return
	}
	wrote, err := addFriendOnDisk(m.Dir, m.FromUID, st.UID, myName)
	if err != nil {
		log.Printf("friend: 反向关系落盘失败 uid=%d from=%d err=%v", st.UID, m.FromUID, err)
		return
	}
	log.Printf("friend: 申请者离线，已补写存档 from=%d peer=%d 写入=%v", m.FromUID, st.UID, wrote)
}

func (m FriendAcceptMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 || st.UID == 0 || st.UID == m.FromUID {
		return
	}
	fs2server.EnsureFriends(st)
	if _, ok := st.Friends[m.FromUID]; ok {
		// 已是好友：本侧幂等，只清掉残留的待答复申请。
		// 但仍要 ensureReverse —— 上一轮可能正是"本侧写成功、反向丢失"造成的
		// 半残关系（真机 九黎/河洛 就是这种），重复确认是唯一的自愈时机。
		delete(st.FriendRequests, m.FromUID)
		dropFriendApply(st, m.FromUID)
		push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTFor(m.World, st, m.FromUID, st.Friends[m.FromUID])})
		m.ensureReverse(st, st.Name)
		return
	}
	// 名字来源三级兜底：待答复申请里记的名字 → 对方在线 actor 的 State.Name →
	// 对方存档里的 Name。第三级是必须的：申请者离线时前两级都取不到，
	// 会往好友表里写空名字（列表里就成了一条无名好友）。
	friendName := m.resolveFromName(st, a)
	if friendName == "" {
		friendName = loadPlayerName(m.Dir, m.FromUID)
	}
	if friendName == "" {
		friendName = strconv.FormatUint(uint64(m.FromUID), 10)
	}
	st.Friends[m.FromUID] = friendName
	delete(st.FriendRequests, m.FromUID)
	dropFriendApply(st, m.FromUID)
	push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTFor(m.World, st, m.FromUID, st.Friends[m.FromUID])})
	m.ensureReverse(st, st.Name)
}

// resolveFromName 取申请者的名字：优先用待答复申请里记的名字（申请时由申请者自己在
// 自己 goroutine 里填的，无竞态）；无申请记录时退回对方 actor 的 State.Name ——
// 该字段在会话内不可变（全库唯一的写点是 migrate.go 的角色加载，发生在注册之前；
// Task 12 Minor 记的 RenameMsg 尚未实现），因此不构成写竞态。
func (m FriendAcceptMsg) resolveFromName(st *fs2server.PlayerState, a *fs2server.PlayerActor) string {
	if n, ok := st.FriendRequests[m.FromUID]; ok && n != "" {
		return n
	}
	if m.World != nil {
		if other := m.World.ByUID(m.FromUID); other != nil && other.State != nil {
			return other.State.Name
		}
	}
	return ""
}

// FriendAddedMsg 由确认方投递给申请者，把确认方的 uid 写进申请者的 Friends。
type FriendAddedMsg struct {
	ByUID  uint32
	ByName string
	World  *fs2server.World
	Cfg    *proto.RpcConfig
}

func (m FriendAddedMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	fs2server.EnsureFriends(st)
	st.Friends[m.ByUID] = m.ByName
	push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTFor(m.World, st, m.ByUID, m.ByName)})
}

// FriendRejectMsg 是"我拒绝了 FromUID 的申请"，投递给确认方自己的 In。
// 没有已确证的"申请被拒"S2C fid，因此只清状态、记日志，不推送。
type FriendRejectMsg struct {
	FromUID uint32
	World   *fs2server.World
	Cfg     *proto.RpcConfig
}

func (m FriendRejectMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 {
		return
	}
	delete(st.FriendRequests, m.FromUID)
	// 拒绝同样要清待答复清单：FriendInbox 是持久化的离线申请单，
	// 只清 FriendRequests 会让已拒绝的申请在下次登录重新弹 527。
	dropFriendApply(st, m.FromUID)
	log.Printf("friend: 拒绝好友申请 uid=%d from=%d", st.UID, m.FromUID)
}

// FriendDelMsg 是"我删除 TargetUID 这个好友"，投递给**发起方自己**的 In。
// 删除同样双向：发起方删自己这一侧，再往对方 In 投递 FriendDeletedMsg 删对方那一侧；
// 对方不在线则直接改写它的存档（否则它下次上线还留着这段已删的关系）。
type FriendDelMsg struct {
	TargetUID uint32
	// Dir 是角色存档目录；空 = 跳过离线补写（测试环境不落盘）。
	Dir   string
	World *fs2server.World
	Cfg   *proto.RpcConfig
}

func (m FriendDelMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.TargetUID == 0 || st.UID == 0 || st.UID == m.TargetUID {
		return
	}
	// delete 对 nil map 是 no-op，不需要判空
	delete(st.Friends, m.TargetUID)
	delete(st.FriendRequests, m.TargetUID)
	delete(st.FriendComments, m.TargetUID)
	delete(st.FriendSectionOf, m.TargetUID)
	// 待答复清单里若还留着这个人的申请，一并清掉：关系已删，
	// 下次登录不应再为它弹 527。
	dropFriendApply(st, m.TargetUID)
	// S2C 529：让本客户端从好友列表移除该行（friend.lua.dec:1-8）
	push(m.Cfg, a, fnClientDelFriend, []interface{}{int32(m.TargetUID)})

	if m.World != nil {
		if other := m.World.ByUID(m.TargetUID); other != nil && other.In != nil {
			if other.Send(FriendDeletedMsg{ByUID: st.UID, Cfg: m.Cfg}) {
				return
			}
			log.Printf("friend: 目标 In 满或已下线，改走存档补删 uid=%d target=%d", st.UID, m.TargetUID)
		}
	}
	// 对方离线（或 In 满）：直接改它的存档，避免它下次上线好友表里还留着我。
	if m.Dir == "" {
		log.Printf("friend: 被删好友不在线且未注入存档目录，反向删除未写 uid=%d target=%d", st.UID, m.TargetUID)
		return
	}
	wrote, err := delFriendOnDisk(m.Dir, m.TargetUID, st.UID)
	if err != nil {
		log.Printf("friend: 反向删除落盘失败 uid=%d target=%d err=%v", st.UID, m.TargetUID, err)
		return
	}
	log.Printf("friend: 被删好友离线，已补删存档 target=%d peer=%d 写入=%v", m.TargetUID, st.UID, wrote)
}

// FriendDeletedMsg 由删除方投递给对方：把"被删者"这一侧的好友关系去掉。
type FriendDeletedMsg struct {
	ByUID uint32
	Cfg   *proto.RpcConfig
}

func (m FriendDeletedMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	delete(st.Friends, m.ByUID)
	delete(st.FriendRequests, m.ByUID)
	dropFriendApply(st, m.ByUID)
	push(m.Cfg, a, fnClientDelFriend, []interface{}{int32(m.ByUID)})
}

// post 非阻塞投递到 actor 自己的 In；In 满时丢弃并记日志（与 Scene.Broadcast 同策略）。
func post(a *fs2server.PlayerActor, m fs2server.Msg) {
	if a == nil {
		return
	}
	if !a.Send(m) {
		log.Printf("friend: actor uid=%d In 满或已下线，丢弃 %T", a.UID, m)
	}
}

// pushApplyOnce 发送一帧 527（"请求加好友"确认框），并记录本会话已弹过该申请者。
//
// 去重的必要性：同一条申请有两条触发路径 ——
//  1. 被申请者在线时由 FriendApplyMsg.Apply 立即弹；
//  2. 玩家首次打开好友面板拉 560(-1) 时从 FriendInbox 补推（离线申请单）。
//
// 若玩家登录后先收到在线申请、再打开面板，两条路径会把同一个框弹两次。
// FriendApplyPushed 随 PlayerActor 每次登录重建，只影响本次会话。
func pushApplyOnce(cfg *proto.RpcConfig, a *fs2server.PlayerActor, ap fs2server.FriendApply) {
	if a == nil || ap.FromUID == 0 {
		return
	}
	if a.FriendApplyPushed == nil {
		a.FriendApplyPushed = map[uint32]fs2server.FriendApply{}
	}
	if prev, ok := a.FriendApplyPushed[ap.FromUID]; ok && prev == ap {
		return
	}
	a.FriendApplyPushed[ap.FromUID] = ap
	name := ap.FromName
	if name == "" {
		name = strconv.FormatUint(uint64(ap.FromUID), 10)
	}
	push(cfg, a, fnClientAddFriendConfirm, []interface{}{int32(ap.FromUID), name, ap.Message})
}

// push 把一条 S2C 帧封包并经目标 actor 的 Out 非阻塞投递。
// cfg 为 nil 时静默跳过（单测直接调 Apply 时可不带网络）。
func push(cfg *proto.RpcConfig, a *fs2server.PlayerActor, fnName string, values []interface{}) {
	if cfg == nil || a == nil || a.Out == nil {
		return
	}
	fi := cfg.ByName(fnName)
	if fi == nil {
		log.Printf("friend: rpc.cfg 缺 %s", fnName)
		return
	}
	if err := Send(a, cfg, fi.ID, values); err != nil {
		log.Printf("friend: pack %s err=%v", fnName, err)
	}
}

// friendTArg 拼 friend_t 参数（rpc.cfg class 92）。537 单条推送与 528 全量列表共用。
// 字段布局：sectionid/uid/icon/name/comment/profile/relations/state/vip_level/bind_weibo。
// relations 是 array:-1（长度前缀），必须给切片 —— packBasetype 对非切片会报错。
//
// icon 必须是真的头像 id（photo1|photo_new/<size>/<icon>.fsi 的文件名）：
// 传 0 会让客户端找 photo1/64/0.fsi，结果是白块 —— 和"头像空白"完全一样的现象。
// comment 是备注（不填则客户端列表回落显示 name，见 net/friend.lua.dec:317）。
// sectionid 是好友归属分组（1 = "我的好友"，见 friend_section.go 的归一化）。
// state 缺省给**离线**（1）：0 在客户端表示在线，缺省给 0 会把离线好友点亮。
// 真正的在线判定在 friendTFor 里按 World.ByUID 覆盖。
func friendTArg(uid uint32, name, comment string, icon, sectionid int32) map[string]interface{} {
	return map[string]interface{}{
		"sectionid":  sectionid,
		"uid":        int32(uid),
		"icon":       icon,
		"name":       name,
		"comment":    comment,
		"profile":    "",
		"relations":  []int32{},
		"state":      friendStateOffline,
		"vip_level":  int32(0),
		"bind_weibo": int32(0),
	}
}

// friendTFor 按"本方好友表 + 对方在线状态"组一条 friend_t。
// st 是**调用方自己**的 PlayerState（在自己 goroutine 里读，无竞态）。
// fallbackName 用于好友表里没有该 uid 的场合（例如 537 推一个还没加好友的陌生人）。
//
// sectionid 走 friendSectionOf 归一化：缺省/0/负值一律给 1（我的好友）。
// 这里绝不能落 0 —— 客户端 0 是 SECTION_TEMP_FRIEND，面板按 sections 分组渲染，
// 0 组不存在，好友会整条不显示（"好友栏看不到好友"的真因）。
func friendTFor(w *fs2server.World, st *fs2server.PlayerState, uid uint32, fallbackName string) map[string]interface{} {
	name := fallbackName
	var comment string
	if st != nil {
		if n, ok := st.Friends[uid]; ok && n != "" {
			name = n
		}
		comment = st.FriendComments[uid]
	}
	if name == "" {
		name = peerName(w, uid)
	}
	arg := friendTArg(uid, name, comment, friendIcon(w, uid), friendSectionOf(st, uid))
	// profile 是**对方**的个性签名，只能从在线表读（自己这侧没有该字段）。
	// 离线好友取不到就留空 —— 客户端 friend_info_panel 对空签名只显示占位。
	arg["profile"] = peerProfile(w, uid)
	// state 必须反映真实在线状态：0 会被客户端画成灰名/离线（friend_window.lua.dec:359），
	// 全发 0 的话好友栏里所有人都显示离线。541 广播负责后续的上下线变化。
	if w != nil && w.ByUID(uid) != nil {
		arg["state"] = int32(friendStateOnline)
	}
	return arg
}

// peerProfile 取某个 uid 的个性签名：在线读 State.Profile，离线/取不到回空串。
// 与 friendIcon 同口径（跨 goroutine 读对方 State 的只读快照字段）。
func peerProfile(w *fs2server.World, uid uint32) string {
	if w != nil {
		if act := w.ByUID(uid); act != nil && act.State != nil {
			return act.State.Profile
		}
	}
	return ""
}

// friendIcon 取 uid 的头像 id：在线读 State.Icon，取不到或为 0 时回 10001
// （与 login.go defaultIcon / buildDetailProp 同口径）。
func friendIcon(w *fs2server.World, uid uint32) int32 {
	if w != nil {
		if act := w.ByUID(uid); act != nil && act.State != nil && act.State.Icon != 0 {
			return act.State.Icon
		}
	}
	return 10001
}

// ApplyHandler 处理 rpc_server_add_friend(548)：申请加好友。args[0] = 目标 uid。
type ApplyHandler struct{ FS *FriendService }

func (h ApplyHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerAddFriend, args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, fnServerAddFriend, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	post(a, FriendApplyOutMsg{
		TargetUID: uint32(target),
		World:     h.FS.World,
		Cfg:       h.FS.Cfg,
		// 目标离线时靠这个目录把申请写进对方存档（U01），漏传会让申请重新丢失。
		Dir: h.FS.PlayersDir,
	})
}

// QueryInfoHandler 处理 rpc_server_friend_query_info(560)：按 uid 拉好友数据，
// -1 表示拉全量列表。
//
// 为什么这条必须实现（真机取证）：
//  1. 好友面板/组队面板首次打开时客户端发 560(-1)。服务端不回 528，
//     客户端 `friend_data.friends` 永远是空表 —— 好友列表整页空白。
//  2. 点"发送信息"走 `query_chat_with_player`（friend_data.lua.dec:351）：
//     本地没有该 uid 的好友数据时，它只发 560(uid) 然后等，
//     服务端回 537 后 `add_friend` 命中 `query_chat_player_set[uid]` 才会真正
//     调 `send_message` 打开聊天窗。不回帧 = 按钮点了完全没反应。
//     实测客户端报错：send_message_panel.lua:385 attempt to index local 'friend'
//     (a nil value) ← friend_info_panel.lua:74（get_friend 返回 nil）。
//
// 入参：arg_count 2 = [array, int32]，dispatch 解出 1 个实参。
type QueryInfoHandler struct{ FS *FriendService }

func (h QueryInfoHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerFriendQueryInfo, args, 1, 1) {
		return
	}
	uid, ok := guardInt32(a, fnServerFriendQueryInfo, args, 0, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}
	if uid < 0 {
		h.sendAll(a)
		return
	}
	h.sendOne(a, uint32(uid))
}

// sendAll 回 528 all_friend_info_t（sections + friends 两个 array:-1）。
//
// **sections 至少要带一个 1（我的好友）**：客户端 `friend_panel.update`
// 是 `for id=-100,1000` 遍历 `data.sections` 生成分组行，再按
// `friend.section_id == id` 筛该组好友（main_panel.lua.dec:604-628）。
// 如果 sections 里没有 1，而好友的 sectionid 又都是 1，结果就是
// **分组行和好友行都不出现** —— 好友栏整页空白（真机现象）。
//
// 两个数组都用 []interface{}：proto.toSlice 只识别 []interface{}/[]int32/[]byte/map，
// 传 []map[string]interface{} 会被当成"单个元素"，packStruct 报
// `struct pack expects map, got []map[string]interface{}`（已实测）。
func (h QueryInfoHandler) sendAll(a *fs2server.PlayerActor) {
	fi := h.FS.Cfg.ByName(fnClientAllFriendInfo)
	if fi == nil {
		log.Printf("friend: rpc.cfg 缺 %s", fnClientAllFriendInfo)
		return
	}
	// 好友按 uid 升序，保证同一份存档每次登录的列表顺序稳定（客户端自己还会再排）。
	uids := make([]uint32, 0, len(a.State.Friends))
	for uid := range a.State.Friends {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })

	friends := make([]interface{}, 0, len(uids))
	for _, uid := range uids {
		friends = append(friends, friendTFor(h.FS.World, a.State, uid, a.State.Friends[uid]))
	}

	sections := []interface{}{sectionTMap(friendSectionMine, friendSectionMineName)}
	// 自定义分组按 id 升序，排除 0/1/2（1 已手工加、0 是临时好友、2 是黑名单位）。
	sids := make([]int32, 0, len(a.State.FriendSections))
	for sid := range a.State.FriendSections {
		if sid >= friendSectionMinNew {
			sids = append(sids, sid)
		}
	}
	sort.Slice(sids, func(i, j int) bool { return sids[i] < sids[j] })
	for _, sid := range sids {
		sections = append(sections, sectionTMap(sid, a.State.FriendSections[sid]))
	}
	// 黑名单分组只在确实有好友被拉黑时才下发：客户端 main_panel.update
	// 只有 data.sections[2] 存在时才渲染"黑名单"行（panel2/friend/main_panel.lua.dec:616）。
	// 无条件下发会让每个玩家都看到一个空的黑名单分组。
	for uid := range a.State.Friends {
		if friendSectionOf(a.State, uid) == friendSectionBlack {
			sections = append(sections, sectionTMap(friendSectionBlack, friendSectionBlackName))
			break
		}
	}

	info := map[string]interface{}{
		"sections": sections,
		"friends":  friends,
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{info}); err != nil {
		log.Printf("friend: 回 528 失败 uid=%d err=%v", a.UID, err)
		return
	}
	// 每次登录只在首次 560(-1) 时补推离线申请单：FriendInbox 是持久化的
	// 待答复申请（U01），玩家上线后必须收到 527 才会知道有人在等他确认。
	// 标记位避免每开一次好友面板就重弹一遍。
	if !a.State.FriendApplyDelivered {
		h.pushPendingApplies(a)
		fs2server.SetFriendApplyDelivered(a.State)
	}
	log.Printf("friend: 560(-1) 回 528 uid=%d friends=%d sections=%d", a.UID, len(friends), len(sections))
}

// pushPendingApplies 把 FriendInbox 里尚未答复的申请逐条补推 527（按时间升序）。
//
// 这是 U01 的验收落点：对方离线时申请写进了它的存档，它上线后必须能收到，
// 否则申请等同于丢失。已经是好友的脏条目跳过（历史数据可能出现"关系已建立
// 但清单未清"）。pushApplyOnce 负责与在线实时推送去重。
func (h QueryInfoHandler) pushPendingApplies(a *fs2server.PlayerActor) {
	if a == nil || a.State == nil || len(a.State.FriendInbox) == 0 {
		return
	}
	list := make([]fs2server.FriendApply, 0, len(a.State.FriendInbox))
	for _, ap := range a.State.FriendInbox {
		if ap.FromUID == 0 {
			continue
		}
		if _, isFriend := a.State.Friends[ap.FromUID]; isFriend {
			continue
		}
		list = append(list, ap)
	}
	// 按申请时间升序：先申请的先生效，弹窗顺序符合直觉。
	sort.SliceStable(list, func(i, j int) bool { return list[i].Time < list[j].Time })
	for _, ap := range list {
		pushApplyOnce(h.FS.Cfg, a, ap)
	}
	log.Printf("friend: 560(-1) 补推离线申请 uid=%d 条数=%d", a.UID, len(list))
}

// sendOne 回 537 单条 friend_t。
func (h QueryInfoHandler) sendOne(a *fs2server.PlayerActor, uid uint32) {
	fi := h.FS.Cfg.ByName(fnClientFriendInfo)
	if fi == nil {
		log.Printf("friend: rpc.cfg 缺 %s", fnClientFriendInfo)
		return
	}
	name := ""
	if a.State != nil {
		name = a.State.Friends[uid]
	}
	if name == "" {
		if act := h.FS.World.ByUID(uid); act != nil && act.State != nil {
			name = act.State.Name
		}
	}
	if name == "" {
		log.Printf("friend: 560(uid) 查不到名字 uid=%d target=%d（回空名）", a.UID, uid)
	}
	arg := friendTFor(h.FS.World, a.State, uid, name)
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{arg}); err != nil {
		log.Printf("friend: 回 537 失败 uid=%d target=%d err=%v", a.UID, uid, err)
		return
	}
	log.Printf("friend: 560(uid) 回 537 uid=%d target=%d icon=%v name=%q", a.UID, uid, arg["icon"], name)
}

// QueryHandler 处理 rpc_server_query_friend(565)：查某个玩家的公开详情，
// 回 535 rpc_client_friend_detail_info（friend_detail_info_t 14 字段），
// 客户端收到后弹 friend_info_panel（net/friend.lua.dec:193）。
//
// 为什么这条必须实现：队伍面板点成员昵称走的就是它 ——
// `btn_name` 的点击回调是 `logic.show_info(context, player_id)`，
// 而 show_info 的实现就是 `rpc_server_query_friend(context, tostring(id))`
// （game/character/character_operation.lua.dec:136）。只登记不实现 =
// 点昵称完全没反应（真机现象）。
//
// 入参：arg_list 长度为 3（ctx 占位 + array 占位 + string），有效实参只有 1 个
// **十进制 uid 字符串**（客户端 `tostring(id)`）。这里同时兼容 int32 / 数字串。
type QueryHandler struct{ FS *FriendService }

func (h QueryHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || h.FS.Cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerQueryFriend, args, 1, 1) {
		return
	}
	uid, ok := parseUIDArg(args, 0)
	if !ok || uid == 0 {
		reject(a, fnServerQueryFriend, "invalid target uid")
		return
	}
	fi := h.FS.Cfg.ByName(fnClientFriendDetail)
	if fi == nil {
		log.Printf("friend: rpc.cfg 缺 %s", fnClientFriendDetail)
		return
	}

	// 目标在线读实时 State；离线则从存档加载。
	// 只回 uid 骨架会让 friend_info_panel 的头像/名称/门派/等级全空（头像画成白块）。
	var st *fs2server.PlayerState
	if act := h.FS.World.ByUID(uid); act != nil {
		st = act.State
	}
	if st == nil && h.FS.PlayersDir != "" {
		if saved, exists, err := fs2server.LoadOfflinePlayer(h.FS.PlayersDir, uid); err == nil {
			if exists {
				st = saved
			}
		} else {
			log.Printf("friend: 565 读离线存档失败 uid=%d target=%d err=%v", a.UID, uid, err)
		}
	}

	// section：0 = 陌生人（面板显示"陌生人"+ 加好友按钮），非 0 = 已有分组。
	// 现在只区分"是自己的好友(1)"与"陌生人(0)"，分组 id 细粒度留到好友层完善。
	section := int32(0)
	if a.State != nil {
		if _, isFriend := a.State.Friends[uid]; isFriend {
			section = 1
		}
	}

	info := map[string]interface{}{
		"uid":          int32(uid),
		"icon":         int32(0),
		"name":         "",
		"grade":        int32(0),
		"jingjie":      int32(0),
		"title":        "",
		"mengpai":      int32(0),
		"bangpai":      "",
		"profile":      "",
		"section":      section,
		"vip_level":    int32(0),
		"iQinmi":       int32(0),
		"iRenqi":       int32(0),
		"arrRelations": []interface{}{},
	}
	if st != nil {
		info["icon"] = st.Icon
		info["name"] = st.Name
		info["grade"] = int32(st.Level)
		info["jingjie"] = int32(st.JIngjie)
		info["title"] = st.Title
		info["mengpai"] = st.School
		info["bangpai"] = st.Faction
		info["profile"] = st.Profile
		if st.Icon == 0 {
			info["icon"] = int32(10001) // 与 login.go defaultIcon 同口径
		}
	} else {
		log.Printf("friend: 565 目标无存档 uid=%d target=%d（回骨架）", a.UID, uid)
	}

	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{info}); err != nil {
		log.Printf("friend: 回 535 失败 uid=%d target=%d err=%v", a.UID, uid, err)
	}
}

// ConfirmHandler 处理 rpc_server_add_friend_confirm(549)：接受/拒绝好友申请。
// args = [int32 from_uid, int32 decision]，decision 1=接受 2=拒绝（friend.lua.dec:179/184）。
type ConfirmHandler struct{ FS *FriendService }

func (h ConfirmHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerAddFriendConfirm, args, 1, 2) {
		return
	}
	from, ok := guardInt32(a, fnServerAddFriendConfirm, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	decision := friendConfirmAccept
	if argLen(args) > 1 {
		d, ok := guardInt32(a, fnServerAddFriendConfirm, args, 1, friendConfirmAccept, friendConfirmReject)
		if !ok {
			return
		}
		decision = d
	}
	switch decision {
	case friendConfirmAccept:
		post(a, FriendAcceptMsg{FromUID: uint32(from), Dir: h.FS.PlayersDir, World: h.FS.World, Cfg: h.FS.Cfg})
	case friendConfirmReject:
		post(a, FriendRejectMsg{FromUID: uint32(from), World: h.FS.World, Cfg: h.FS.Cfg})
	}
}

// DelHandler 处理 rpc_server_del_friend(551)：删除好友。args[0] = 被删好友 uid。
type DelHandler struct{ FS *FriendService }

func (h DelHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	if !guardArgCount(a, fnServerDelFriend, args, 1, 1) {
		return
	}
	target, ok := guardInt32(a, fnServerDelFriend, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	post(a, FriendDelMsg{TargetUID: uint32(target), Dir: h.FS.PlayersDir, World: h.FS.World, Cfg: h.FS.Cfg})
}

// RegisterFriendHandlers 把好友相关的 C2S fid 注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），与组队/聊天层同策略。
// rpc_server_query_friend(565) 见文件头的"只登记不实现"。
func RegisterFriendHandlers(dispatch map[int]Handler, fs *FriendService) {
	if dispatch == nil || fs == nil || fs.World == nil || fs.Cfg == nil {
		return
	}
	register := map[string]Handler{
		fnServerAddFriend:        ApplyHandler{FS: fs},
		fnServerAddFriendConfirm: ConfirmHandler{FS: fs},
		fnServerDelFriend:        DelHandler{FS: fs},
		fnServerQueryFriend:      QueryHandler{FS: fs},
		fnServerFriendQueryInfo:  QueryInfoHandler{FS: fs},
		// 私聊（friend_chat.go）
		fnServerFriendMessage: FriendMessageHandler{FS: fs},
		fnServerMsgFetch:      MsgFetchHandler{FS: fs},
		fnServerFriendComment: CommentHandler{FS: fs},
		// 分组（friend_section.go）
		fnServerNewSection:    NewSectionHandler{FS: fs},
		fnServerChangeSection: ChangeSectionHandler{FS: fs},
		fnServerDelSection:    DelSectionHandler{FS: fs},
		fnServerMoveFriend:    MoveFriendHandler{FS: fs},
		// 签名 / 设置 / 验证 / 举报（friend_profile.go、friend_config.go）
		fnServerFriendProfile:   ProfileHandler{FS: fs},
		fnServerFriendConfigSet: FriendConfigHandler{FS: fs},
		fnServerFriendAuth:      AuthConfirmHandler{FS: fs},
		fnServerFriendForbidMsg: ForbidMsgHandler{FS: fs},
		// 在线状态（friend_state.go）
		fnServerFriendState: FriendStateHandler{FS: fs},
	}
	for name, h := range register {
		fi := fs.Cfg.ByName(name)
		if fi == nil {
			log.Printf("friend: rpc.cfg 缺 %s，跳过注册", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}
