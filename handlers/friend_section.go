package handlers

import (
	"fs2server/internal/validate"
	"log"

	"fs2server"
)

// handlers/friend_section.go 是好友分组管理。
//
// 分组语义（客户端常量，见 game/panel/friend/friend_data.lua.dec:20-25）：
//
//	0 = 临时好友（会话态，不落 FriendSections）
//	1 = 我的好友（好友默认分组，不入 FriendSections）
//	2 = 黑名单 SECTION_BLACK_FRIEND（由 562 移入/移出）
//	>=100 = 玩家自建分组（客户端只对这些组启用改名/删除）
//
// rpc.cfg 的四条 C2S 与对应 S2C（values 个数 = len(ArgList)-2）：
//
//	rpc_server_new_section          fid 564 [ctx,array]             args=()          → 544 [section_t]
//	rpc_server_change_section_name  fid 550 [ctx,array,int32,string] args=(sid,name) → 545 [section_t]
//	rpc_server_del_section          fid 552 [ctx,array,int32]       args=(sid)       → 530 [sid]
//	rpc_server_move_friend          fid 562 [ctx,array,int32,int32]  args=(uid,sid)  → 537 [friend_t]
//
// 移动好友为什么回 537 而不是专用帧：客户端 `friend_data.add_friend`
// 开头就 `friend.section_id = friend.sectionid` 然后 fire_event("friends")，
// 整行会用新分组重绘 —— 一条 friend_t 就够，不需要额外帧。

const (
	fnServerNewSection    = "rpc_server_new_section"         // 564
	fnServerChangeSection = "rpc_server_change_section_name" // 550
	fnServerDelSection    = "rpc_server_del_section"         // 552
	fnServerMoveFriend    = "rpc_server_move_friend"         // 562
	fnClientNewSection    = "rpc_client_new_section"         // 544
	fnClientSectionInfo   = "rpc_client_section_info"        // 545
	fnClientDelSection    = "rpc_client_del_section"         // 530
)

// 分组 id 语义**必须**与客户端常量逐值对齐（game/panel/friend/friend_data.lua.dec:20-25）：
//
//	SECTION_TEMP_FRIEND  =  0   临时好友（聊天窗里的陌生人），**不是**好友默认分组
//	SECTION_SYSTEM       = -1   系统（封神百事通），由 friend_data.clear 内置
//	SECTION_MY_FRIEND    =  1   "我的好友"，好友的默认落点
//	SECTION_BLACK_FRIEND =  2   黑名单
//	SECTION_SYSTEM_MAX   = 100  小于它的分组在客户端菜单里**禁删、禁改名**
//
// 两个历史坑（都已在真机暴露过）：
//  1. 默认分组曾错发 0。客户端 `friend_panel.update` 是 `for id=-100,1000` 遍历
//     `data.sections` 生成分组行，再按 `friend.section_id == id` 筛好友。0 组不在
//     sections 里（也不能在，会被渲染成一行空名分组）→ 好友**一条都不显示**。
//  2. 新建分组曾从 3 起。客户端 `section_menu.set_section_id` 判 `id >= 100` 才
//     启用"删除分组/修改分组名称"→ 3 号组既改不了名也删不掉。新建必须 >= 100。
const (
	friendSectionTemp    int32 = 0   // SECTION_TEMP_FRIEND：临时好友
	friendSectionMine    int32 = 1   // SECTION_MY_FRIEND：好友默认分组
	friendSectionBlack   int32 = 2   // SECTION_BLACK_FRIEND
	friendSectionMinNew  int32 = 100 // 新建分组最小 id（= SECTION_SYSTEM_MAX）
	friendSectionNameMax       = 12
	friendSectionNewName       = "新分组"
	// friendSectionMineName 是 1 号分组（SECTION_MY_FRIEND）的显示名。
	// 528 必须带上它，否则客户端没有可挂好友的分组行。
	friendSectionMineName = "我的好友"
	// friendSectionBlackName 是 2 号分组（SECTION_BLACK_FRIEND）的显示名。
	// 只有存在被拉黑的好友时才在 528 的 sections 里下发（见 friend.go sendAll）。
	friendSectionBlackName = "黑名单"
)

// friendSectionOf 归一化好友归属：0（临时/老档缺省）与非法负值一律归到"我的好友"。
// 客户端的"临时好友"是**会话态**概念（点陌生人发消息临时建的行），
// 真正的好友关系不该落在 0 组，否则好友栏里看不见。
func friendSectionOf(st *fs2server.PlayerState, uid uint32) int32 {
	if st != nil {
		if sid, ok := st.FriendSectionOf[uid]; ok && sid >= friendSectionMine {
			return sid
		}
	}
	return friendSectionMine
}

// sectionTMap 拼 rpc.cfg class 93 section_t（sid / sname）。
func sectionTMap(sid int32, name string) map[string]interface{} {
	return map[string]interface{}{
		"sid":   sid,
		"sname": name,
	}
}

// ensureSections 惰性初始化分组相关 map（老档 msgpack 读出来是 nil）。
func ensureSections(st *fs2server.PlayerState) {
	fs2server.EnsureFriendSections(st)
}

// NewSectionHandler 处理 564：新建一个空分组并回 544。
// 客户端 `friend_panel.add_section()` 无参调用，分组名由服务端先给默认值，
// 之后玩家通过右键菜单改名（rpc_server_change_section_name 550）。
type NewSectionHandler struct{ FS *FriendService }

func (h NewSectionHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerNewSection, args, 0, 0) {
		return
	}
	st := a.State
	ensureSections(st)

	sid := st.FriendNextSection
	if sid < friendSectionMinNew {
		sid = friendSectionMinNew
	}
	// 已经被占用（旧档手工构造的 id）就往后顺延，保证不覆盖已有分组。
	for {
		if _, used := st.FriendSections[sid]; !used {
			break
		}
		sid++
	}
	fs2server.SetFriendNextSection(st, sid+1)
	st.FriendSections[sid] = friendSectionNewName

	fi := h.FS.Cfg.ByName(fnClientNewSection)
	if fi == nil {
		log.Printf("friend_section: rpc.cfg 缺 %s", fnClientNewSection)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{sectionTMap(sid, friendSectionNewName)}); err != nil {
		log.Printf("friend_section: 回 544 失败 uid=%d sid=%d err=%v", a.UID, sid, err)
		return
	}
	log.Printf("friend_section: 564 新建分组 uid=%d sid=%d", a.UID, sid)
}

// ChangeSectionHandler 处理 550：分组改名，回 545。
type ChangeSectionHandler struct{ FS *FriendService }

func (h ChangeSectionHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerChangeSection, args, 2, 2) {
		return
	}
	sid, ok := guardInt32(a, fnServerChangeSection, args, 0, friendSectionMinNew, validate.MaxInt32)
	if !ok {
		return
	}
	name, ok := guardString(a, fnServerChangeSection, args, 1, 64, false)
	if !ok {
		return
	}
	name = trimRunes(name, friendSectionNameMax)
	if name == "" {
		reject(a, fnServerChangeSection, "empty section name")
		return
	}
	st := a.State
	ensureSections(st)
	if _, ok := st.FriendSections[sid]; !ok {
		log.Printf("friend_section: 550 分组不存在 uid=%d sid=%d", a.UID, sid)
		return
	}
	st.FriendSections[sid] = name

	fi := h.FS.Cfg.ByName(fnClientSectionInfo)
	if fi == nil {
		log.Printf("friend_section: rpc.cfg 缺 %s", fnClientSectionInfo)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{sectionTMap(sid, name)}); err != nil {
		log.Printf("friend_section: 回 545 失败 uid=%d sid=%d err=%v", a.UID, sid, err)
		return
	}
	log.Printf("friend_section: 550 分组改名 uid=%d sid=%d name=%q", a.UID, sid, name)
}

// DelSectionHandler 处理 552：删分组，回 530。
// 组内好友一律移回默认分组（1 = 我的好友），否则客户端拿着已删除的 section_id
// 会渲染成空分组。注意清的是 FriendSectionOf 的条目，friendSectionOf 缺省即回落 1。
type DelSectionHandler struct{ FS *FriendService }

func (h DelSectionHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerDelSection, args, 1, 1) {
		return
	}
	sid, ok := guardInt32(a, fnServerDelSection, args, 0, friendSectionMinNew, validate.MaxInt32)
	if !ok {
		return
	}
	if sid == friendSectionBlack {
		// 黑名单是客户端固定语义位，不允许删（删了 move_to_section_menu 的分支就乱了）。
		log.Printf("friend_section: 552 拒绝删除黑名单分组 uid=%d", a.UID)
		return
	}
	st := a.State
	ensureSections(st)
	delete(st.FriendSections, sid)
	// 清空该组好友的归属，让它们回落到 "我的好友"。
	moved := 0
	for uid, belong := range st.FriendSectionOf {
		if belong == sid {
			delete(st.FriendSectionOf, uid)
			moved++
		}
	}

	fi := h.FS.Cfg.ByName(fnClientDelSection)
	if fi == nil {
		log.Printf("friend_section: rpc.cfg 缺 %s", fnClientDelSection)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{sid}); err != nil {
		log.Printf("friend_section: 回 530 失败 uid=%d sid=%d err=%v", a.UID, sid, err)
		return
	}
	log.Printf("friend_section: 552 删分组 uid=%d sid=%d 回落好友=%d", a.UID, sid, moved)
}

// MoveFriendHandler 处理 562：把好友移到另一个分组，回 537 让整行重绘。
type MoveFriendHandler struct{ FS *FriendService }

func (h MoveFriendHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.FS == nil || h.FS.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, fnServerMoveFriend, args, 2, 2) {
		return
	}
	uid, ok := guardInt32(a, fnServerMoveFriend, args, 0, 1, validate.MaxInt32)
	if !ok {
		return
	}
	sid, ok := guardInt32(a, fnServerMoveFriend, args, 1, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}

	st := a.State
	ensureSections(st)
	name, isFriend := st.Friends[uint32(uid)]
	if !isFriend {
		log.Printf("friend_section: 562 目标不是好友 uid=%d target=%d", a.UID, uid)
		return
	}
	// 归一化：客户端送 0（临时好友）或负值一律视为"我的好友"。
	if sid < friendSectionMine {
		sid = friendSectionMine
	}
	// 2 = 黑名单：客户端"移至黑名单"菜单走的就是本条 562（sid=SECTION_BLACK_FRIEND，
	// panel2/friend/friend_window.lua.dec:95）。黑名单仍是好友关系，只是换分组，
	// 所以照常写 FriendSectionOf 并回 537；拒收消息在私聊链路里按分组判断。
	if sid > friendSectionMine && sid != friendSectionBlack {
		if _, ok := st.FriendSections[sid]; !ok {
			log.Printf("friend_section: 562 分组不存在 uid=%d target=%d sid=%d", a.UID, uid, sid)
			return
		}
	}
	if sid == friendSectionMine {
		delete(st.FriendSectionOf, uint32(uid))
	} else {
		st.FriendSectionOf[uint32(uid)] = sid
	}

	fi := h.FS.Cfg.ByName(fnClientFriendInfo)
	if fi == nil {
		log.Printf("friend_section: rpc.cfg 缺 %s", fnClientFriendInfo)
		return
	}
	if err := Send(a, h.FS.Cfg, fi.ID, []interface{}{friendTFor(h.FS.World, st, uint32(uid), name)}); err != nil {
		log.Printf("friend_section: 回 537 失败 uid=%d target=%d err=%v", a.UID, uid, err)
		return
	}
	log.Printf("friend_section: 562 移动好友 uid=%d target=%d sid=%d", a.UID, uid, sid)
}
