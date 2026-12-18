package handlers

import (
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

// 玩家详细属性查询（315 → 290）。
//
// 为什么需要它：客户端队伍面板的成员格（头像/名字/门派/等级/境界）**不从 339 取**。
// 339 的 member_t 只有 uid/state/pos/online/detail_version 等槽位信息，面板
// `team_member_window.set_player` 会调 `context.get_player_prop(uid, version, cb)`；
// 该函数（game/character/player_prop_cache.lua.dec:51）在本地 prop 缓存没有该 uid 时，
// 发 `rpc_server_player_detail_info_req(uid)`（315）等服务端回 `rpc_client_player_detail_info`
// （290）才触发回调填 `char:set_resid(prop.icon)` / 名字 / 门派 / 等级。
//
// 不实现 315 的后果：队伍成员格永远空白（截图现象），申请列表里的申请人头像
// 也空白 —— 因为同一条 prop 缓存同时服务这两处。
const (
	playerDetailReqName    = "rpc_server_player_detail_info_req" // C2S 315：1 个实参 uid
	playerDetailNotifyName = "rpc_client_player_detail_info"     // S2C 290：msg_player_detail_prop_s
)

// PlayerDetailReq 处理 315：按 uid 回一帧 290。
//
// 取数口径与 TeamManager.FetchTeamPage 取 leaderName 一致：直接从在线 actor 的
// State 读（队伍成员必然在线；离线/不存在时仍回一帧"只有 id"的骨架，
// 让客户端回调照常触发并把格子画成空头像，而不是永久悬挂等待）。
type PlayerDetailReq struct {
	World *fs2server.World
	Cfg   *proto.RpcConfig
}

func (h PlayerDetailReq) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.World == nil || h.Cfg == nil || a == nil {
		return
	}
	const op = "rpc_server_player_detail_info_req"
	if !guardArgCount(a, op, args, 1, 1) {
		return
	}
	uid, ok := guardInt32(a, op, args, 0, 1, 2147483647)
	if !ok {
		return
	}
	fi := h.Cfg.ByName(playerDetailNotifyName)
	if fi == nil {
		log.Printf("player_detail: rpc.cfg 缺 %s", playerDetailNotifyName)
		return
	}

	prop := buildDetailProp(uid, nil)
	act := h.World.ByUID(uint32(uid))
	if act != nil && act.State != nil {
		prop = buildDetailProp(uid, act.State)
	}

	// 诊断行保留：真机上"头像空白"时，用它区分"客户端没发 315"与
	// "服务端查不到该 uid（离线/uid 不匹配）"。
	log.Printf("player_detail: 315 uid=%d target=%d icon=%v 命中在线=%v",
		a.UID, uid, prop["icon"], act != nil)

	if err := Send(a, h.Cfg, fi.ID, []interface{}{prop}); err != nil {
		log.Printf("player_detail: 回 290 失败 uid=%d target=%d err=%v", a.UID, uid, err)
	}
}

// buildDetailProp 把 PlayerState 排成 msg_player_detail_prop_s 的 12 字段 map。
// st 传 nil 时返回"只有 id"的骨架（离线/未知 uid 用，保证客户端回调不悬挂）。
//
// 12 个字段一个不能少：packStruct 按字段名逐项取值，缺项会被填 0/""。
func buildDetailProp(uid int32, st *fs2server.PlayerState) map[string]interface{} {
	prop := map[string]interface{}{
		"id":             uid,
		"icon":           int32(0),
		"detail_version": fs2server.PlayerDetailVersion,
		"title":          "",
		"name":           "",
		"grade":          int32(0),
		"school":         int32(0),
		"jingjie":        int32(0),
		"org_name":       "",
		"skill_class":    "",
		"parts_weapon":   fs2server.PlayerPartsWeapon,
		"iVipLv":         int32(0),
	}
	if st == nil {
		return prop
	}
	prop["icon"] = st.Icon
	prop["title"] = st.Title
	prop["name"] = st.Name
	prop["grade"] = int32(st.Level)
	prop["school"] = st.School
	prop["jingjie"] = int32(st.JIngjie)
	prop["org_name"] = st.Faction
	if st.Icon == 0 {
		// 与 login.go sendPlayerDetail 的 defaultIcon 同口径（10001）：
		// icon=0 会让客户端 fchar:set_resid(0) 画出空白格。
		prop["icon"] = int32(10001)
	}
	return prop
}

// sendMemberDetails 在 339 之前把队伍每个成员的 290 先推给 a。
//
// 为什么必须由服务端主动推：客户端 set_player 走
// `context.get_player_prop(uid, detail_version, cb)`，只有本地 prop 缓存**没有**
// 该 uid 时才发 315 拉取；而缓存条目也会被"他人进场景"时的占位 290
// （scene.go buildSceneAddPackets，grade/school 为占位值）写入。一旦占位条目
// 存在，客户端就不再发 315，面板只能拿到占位数据（头像/名字/等级全不对）。
//
// 顺序要求：**必须在 339 之前发**。290 只写客户端 prop 缓存、不刷新已打开的面板；
// 339 触发的 set_player 才会去读缓存并回调填格子。顺序反了就永远慢一拍。
func sendMemberDetails(a *fs2server.PlayerActor, cfg *proto.RpcConfig, tm *fs2server.TeamManager, team *fs2server.Team) {
	if a == nil || cfg == nil || tm == nil || team == nil || tm.World == nil {
		return
	}
	fi := cfg.ByName(playerDetailNotifyName)
	if fi == nil {
		return
	}
	for _, uid := range tm.MemberUIDs(team.LeaderUID) {
		var st *fs2server.PlayerState
		if act := tm.World.ByUID(uid); act != nil {
			st = act.State
		}
		prop := buildDetailProp(int32(uid), st)
		// 诊断行保留：真机"头像空白"时用它确认推送是否真的发出、icon 是否有效。
		log.Printf("team: 推成员290 to=%d target=%d icon=%v name=%q 命中在线=%v",
			a.UID, uid, prop["icon"], prop["name"], st != nil)
		if err := Send(a, cfg, fi.ID, []interface{}{prop}); err != nil {
			log.Printf("team: 推成员 290 失败 to=%d target=%d err=%v", a.UID, uid, err)
		}
	}
}

// RegisterPlayerDetailHandlers 把 315 挂进 dispatch（按函数名注册，不硬编码 fid）。
func RegisterPlayerDetailHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, w *fs2server.World) {
	if dispatch == nil || cfg == nil || w == nil {
		return
	}
	fi := cfg.ByName(playerDetailReqName)
	if fi == nil {
		return
	}
	dispatch[fi.ID] = PlayerDetailReq{World: w, Cfg: cfg}
}
