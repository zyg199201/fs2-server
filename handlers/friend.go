package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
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
//	rpc_server_query_friend        fid 565, arg_count 2  [array, string]           C2S 查询好友信息 —— **只登记，不实现**
//	rpc_client_add_friend_confirm  fid 527, arg_count 4  [int32,int32,string,string] S2C **弹窗**（本任务发送）
//	rpc_client_del_friend          fid 529, arg_count 2  [int32, int32]            S2C **删除推送**（本任务发送）
//	rpc_client_friend_info         fid 537, arg_count 2  [int32, friend_t]         S2C **好友列表新增一行**（本任务发送）
//
// C2S 入口的客户端调用点（arg 布局的直接证据）：
//	rpc_server_add_friend(context, id)        panel/friend/friend_window.lua.dec:81
//	                                         panel/friend/friend_info_panel.lua.dec:23
//	rpc_server_del_friend(context, id)        panel/friend/friend_info_panel.lua.dec:100
//	rpc_server_query_friend(context, tostring(id)) panel/friend/find_friend_panel.lua.dec:117
//
// 为什么不实现 565 查询：它的响应要把 PlayerState 逐字段拼成 friend_detail_info_t
// （rpc.cfg class 96，14 字段），字段语义未逐一定案。按 Task 14 `Pending` 无写入路径、
// Task 16 `RegisterFightHandlers` 空函数的先例 —— 只登记 + 注释，不臆造协议语义。

// rpc 函数名，按名字注册，不硬编码编号。
const (
	fnServerAddFriend        = "rpc_server_add_friend"         // 548 C2S 申请
	fnServerAddFriendConfirm = "rpc_server_add_friend_confirm" // 549 C2S 接受/拒绝
	fnServerDelFriend        = "rpc_server_del_friend"         // 551 C2S 删除
	fnServerQueryFriend      = "rpc_server_query_friend"       // 565 C2S 查询（只登记）
	fnClientAddFriendConfirm = "rpc_client_add_friend_confirm" // 527 S2C 弹窗
	fnClientDelFriend        = "rpc_client_del_friend"         // 529 S2C 删除推送
	fnClientFriendInfo       = "rpc_client_friend_info"        // 537 S2C 好友列表新增行
)

// 549 的决定取值，原文取自 net/friend.lua.dec:179（接受传 1）/ :184（拒绝传 2）。
const (
	friendConfirmAccept int32 = 1
	friendConfirmReject int32 = 2
)

// FriendService 是好友层门面：World 提供在线表（跨 actor 投递），Cfg 提供帧封包。
type FriendService struct {
	World *fs2server.World
	Cfg   *proto.RpcConfig
}

// FriendApplyOutMsg 投递给**申请者自己**：在自己 goroutine 里读自己的 Name（无跨
// goroutine 读别人 State），再把这个名字带给被申请者。这是取对方名字唯一无竞态的路径。
type FriendApplyOutMsg struct {
	TargetUID uint32
	World     *fs2server.World
	Cfg       *proto.RpcConfig
}

func (m FriendApplyOutMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.World == nil || st.UID == 0 || st.UID == m.TargetUID {
		return
	}
	target := m.World.ByUID(m.TargetUID)
	if target == nil || target.In == nil {
		log.Printf("friend: 申请目标不在线 uid=%d from=%d", m.TargetUID, st.UID)
		return
	}
	msg := FriendApplyMsg{FromUID: st.UID, FromName: st.Name, Message: st.Name, World: m.World, Cfg: m.Cfg}
	select {
	case target.In <- msg:
	default:
		log.Printf("friend: 目标 In 满，丢弃申请 uid=%d from=%d", m.TargetUID, st.UID)
	}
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
	if st.FriendRequests == nil {
		st.FriendRequests = map[uint32]string{}
	}
	st.FriendRequests[m.FromUID] = m.FromName
	// S2C 527：给被申请者客户端弹"请求加好友"确认框（friend.lua.dec:171-191）
	push(m.Cfg, a, fnClientAddFriendConfirm, []interface{}{int32(m.FromUID), m.FromName, m.Message})
}

// FriendAcceptMsg 是"我接受了 FromUID 的申请"，投递给**确认方自己**的 In。
//
// 确认成功后必须**双向写入**：确认方写自己这一侧 Friends[FromUID]，再往申请者的
// In 投递 FriendAddedMsg，让申请者在**自己的 goroutine** 里写 Friends[本方 UID]。
// 只写确认方一侧会让关系不对称 —— A 下次登录读档后好友表缺 B，持久化即坏。
type FriendAcceptMsg struct {
	FromUID uint32
	World   *fs2server.World
	Cfg     *proto.RpcConfig
}

func (m FriendAcceptMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.FromUID == 0 || st.UID == 0 || st.UID == m.FromUID {
		return
	}
	if st.Friends == nil {
		st.Friends = map[uint32]string{}
	}
	if _, ok := st.Friends[m.FromUID]; ok {
		// 已是好友：幂等，只清掉残留的待答复申请
		delete(st.FriendRequests, m.FromUID)
		push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTArg(m.FromUID, st.Friends[m.FromUID], "")})
		return
	}
	st.Friends[m.FromUID] = m.resolveFromName(st, a)
	delete(st.FriendRequests, m.FromUID)
	push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTArg(m.FromUID, st.Friends[m.FromUID], "")})

	if m.World == nil {
		return
	}
	other := m.World.ByUID(m.FromUID)
	if other == nil || other.In == nil {
		log.Printf("friend: 申请者不在线，仅本侧建立好友 uid=%d from=%d", st.UID, m.FromUID)
		return
	}
	select {
	case other.In <- FriendAddedMsg{ByUID: st.UID, ByName: st.Name, Cfg: m.Cfg}:
	default:
		log.Printf("friend: 申请者 In 满，双向写入缺失 uid=%d from=%d", st.UID, m.FromUID)
	}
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
	Cfg    *proto.RpcConfig
}

func (m FriendAddedMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st.Friends == nil {
		st.Friends = map[uint32]string{}
	}
	st.Friends[m.ByUID] = m.ByName
	push(m.Cfg, a, fnClientFriendInfo, []interface{}{friendTArg(m.ByUID, m.ByName, "")})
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
	log.Printf("friend: 拒绝好友申请 uid=%d from=%d", st.UID, m.FromUID)
}

// FriendDelMsg 是"我删除 TargetUID 这个好友"，投递给**发起方自己**的 In。
// 删除同样双向：发起方删自己这一侧，再往对方 In 投递 FriendDeletedMsg 删对方那一侧。
type FriendDelMsg struct {
	TargetUID uint32
	World     *fs2server.World
	Cfg       *proto.RpcConfig
}

func (m FriendDelMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if m.TargetUID == 0 || st.UID == 0 || st.UID == m.TargetUID {
		return
	}
	// delete 对 nil map 是 no-op，不需要判空
	delete(st.Friends, m.TargetUID)
	delete(st.FriendRequests, m.TargetUID)
	// S2C 529：让本客户端从好友列表移除该行（friend.lua.dec:1-8）
	push(m.Cfg, a, fnClientDelFriend, []interface{}{int32(m.TargetUID)})

	if m.World == nil {
		return
	}
	other := m.World.ByUID(m.TargetUID)
	if other == nil || other.In == nil {
		log.Printf("friend: 被删好友不在线，仅本侧删除 uid=%d target=%d", st.UID, m.TargetUID)
		return
	}
	select {
	case other.In <- FriendDeletedMsg{ByUID: st.UID, Cfg: m.Cfg}:
	default:
		log.Printf("friend: 目标 In 满，双向删除缺失 uid=%d target=%d", st.UID, m.TargetUID)
	}
}

// FriendDeletedMsg 由删除方投递给对方：把"被删者"这一侧的好友关系去掉。
type FriendDeletedMsg struct {
	ByUID uint32
	Cfg   *proto.RpcConfig
}

func (m FriendDeletedMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	delete(st.Friends, m.ByUID)
	delete(st.FriendRequests, m.ByUID)
	push(m.Cfg, a, fnClientDelFriend, []interface{}{int32(m.ByUID)})
}

// post 非阻塞投递到 actor 自己的 In；In 满时丢弃并记日志（与 Scene.Broadcast 同策略）。
func post(a *fs2server.PlayerActor, m fs2server.Msg) {
	if a == nil || a.In == nil {
		return
	}
	select {
	case a.In <- m:
	default:
		log.Printf("friend: actor uid=%d In 满，丢弃 %T", a.UID, m)
	}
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

// friendTArg 拼 rpc_client_friend_info(537) 的 friend_t 参数（rpc.cfg class 92）。
// 字段布局：sectionid/uid/icon/name/comment/profile/relations/state/vip_level/bind_weibo。
// 只填能确证的 uid/name/comment，其余给 0/"" 缺省（packStruct 对 nil 也会填缺省，
// 但显式写出来避免依赖隐式行为）。relations 是 array:-1（长度前缀），
// 必须给切片 —— packBasetype 对非切片会报错。
func friendTArg(uid uint32, name, comment string) map[string]interface{} {
	return map[string]interface{}{
		"sectionid":  int32(0),
		"uid":        int32(uid),
		"icon":       int32(0),
		"name":       name,
		"comment":    comment,
		"profile":    "",
		"relations":  []int32{},
		"state":      int32(0),
		"vip_level":  int32(0),
		"bind_weibo": int32(0),
	}
}

// ApplyHandler 处理 rpc_server_add_friend(548)：申请加好友。args[0] = 目标 uid。
type ApplyHandler struct{ FS *FriendService }

func (h ApplyHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	target, ok := argInt32(args, 0)
	if !ok || target <= 0 {
		return
	}
	post(a, FriendApplyOutMsg{TargetUID: uint32(target), World: h.FS.World, Cfg: h.FS.Cfg})
}

// ConfirmHandler 处理 rpc_server_add_friend_confirm(549)：接受/拒绝好友申请。
// args = [int32 from_uid, int32 decision]，decision 1=接受 2=拒绝（friend.lua.dec:179/184）。
type ConfirmHandler struct{ FS *FriendService }

func (h ConfirmHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	from, ok := argInt32(args, 0)
	if !ok || from <= 0 {
		return
	}
	decision := friendConfirmAccept
	if d, ok := argInt32(args, 1); ok {
		decision = d
	}
	switch decision {
	case friendConfirmAccept:
		post(a, FriendAcceptMsg{FromUID: uint32(from), World: h.FS.World, Cfg: h.FS.Cfg})
	case friendConfirmReject:
		post(a, FriendRejectMsg{FromUID: uint32(from), World: h.FS.World, Cfg: h.FS.Cfg})
	default:
		log.Printf("friend: 未知确认决定 uid=%d from=%d decision=%d", a.UID, from, decision)
	}
}

// DelHandler 处理 rpc_server_del_friend(551)：删除好友。args[0] = 被删好友 uid。
type DelHandler struct{ FS *FriendService }

func (h DelHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.World == nil || a == nil {
		return
	}
	target, ok := argInt32(args, 0)
	if !ok || target <= 0 {
		return
	}
	post(a, FriendDelMsg{TargetUID: uint32(target), World: h.FS.World, Cfg: h.FS.Cfg})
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
