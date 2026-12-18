package handlers

import (
	"fmt"
	"time"

	"fs2server"
	proto "fs2server/internal/protocol"
)

// homeCommentOpt 处理庭院留言（§14）：1185 写留言 / 1204 查留言历史。
// home_key 是 uid 的十进制字符串，由 S2C 1158 下发、客户端原样回传。
func homeCommentOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, hooks HomeHooks, fn string) {
	st := a.State
	key, ok := guardString(a, fn, args, 0, 64, false)
	if !ok {
		return
	}
	ownerUID, ok := fs2server.ParseHomeCommentKey(key)
	if !ok {
		reject(a, fn, "invalid home key")
		return
	}
	comment := ""
	count := int32(0)
	if fn == fnServerHomeComment {
		comment, ok = guardString(a, fn, args, 1, 512, false)
		if !ok {
			return
		}
		count, ok = guardInt32(a, fn, args, 2, 1, 7)
		if !ok {
			return
		}
	}
	if hooks.LoadHomeForVisit == nil {
		SendSystemTip(a, cfg, "对方家园暂未开放")
		return
	}
	host := hooks.LoadHomeForVisit(ownerUID)
	if host == nil {
		SendSystemTip(a, cfg, "对方家园暂未开放")
		return
	}

	if fn == fnServerHomeCommentQuery {
		// 1204：回 1159 历史（家园名 + home_comment_t[]）。
		homeSend(a, cfg, fnClientHomeCommentHist, []interface{}{
			host.Home.Name, fs2server.HomeCommentRows(host.Home.Comments),
		})
		return
	}

	// 1185：写留言。args = (home_key, comment_str, count)。
	// 必须正在访问该家园（正常链路由 1158 弹按钮），防知道 uid 就刷留言。
	if a.VisitingUID != ownerUID {
		SendSystemTip(a, cfg, "请先访问该家园")
		return
	}
	if msg := fs2server.HomeAddComment(host, st.UID, st.Name, count, comment, time.Now().Unix()); msg != "" {
		SendSystemTip(a, cfg, msg)
		return
	}
	// 推送新留言给家园主（在线发 1150 + 写入其 Comments + 存档，离线只写存档）。
	// 注意：留言只走 NotifyOwnerComment 写回，不复用 SaveVisitedHome（那是点化计数专用，
	// 两者的写回语义不同，混用会导致在线玩家的留言丢失）。
	if hooks.NotifyOwnerComment != nil {
		hooks.NotifyOwnerComment(ownerUID, fs2server.HomeComment{
			Name: st.Name, UID: st.UID, Count: count, Comment: comment,
			Time: int32(time.Now().Unix()),
		})
	}
	SendSystemTip(a, cfg, "留言成功")
}

// homeDianhuaOpt 处理 1188：点化他人家园的灵物地块（§12）。
// 奖励归访问者，点化次数记在被访者；被访者灵气不变。
func homeDianhuaOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, hooks HomeHooks) {
	st := a.State
	buildingID, ok := guardInt32(a, fnServerHomeDianhua, args, 0, 1, 2147483647)
	if !ok {
		return
	}
	if a.VisitingUID == 0 || a.VisitingUID == st.UID {
		SendSystemTip(a, cfg, "请在好友家园中点化灵物")
		return
	}
	if hooks.LoadHomeForVisit == nil || hooks.SaveVisitedHome == nil {
		SendSystemTip(a, cfg, "对方家园暂未开放")
		return
	}
	host := hooks.LoadHomeForVisit(a.VisitingUID)
	if host == nil {
		SendSystemTip(a, cfg, "对方家园暂未开放")
		return
	}
	granted, errMsg := fs2server.Dianhua(st, host, uint32(buildingID))
	if errMsg != "" {
		SendSystemTip(a, cfg, errMsg)
		return
	}
	// 被访者家园写回（在线更新其 State / 离线写存档），由 main.go 注入的 hook 决定。
	hooks.SaveVisitedHome(a.VisitingUID, host)
	// 访问者灵气刷新（1166）。
	rules := fs2server.HomeRule()
	if rules != nil {
		homeSend(a, cfg, fnClientHomeLingqiInfo, []interface{}{
			int32(st.Home.Lingqi), int32(st.Home.LingqiMax),
			int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay()),
		})
	}
	// 刷新点化次数面板（1169）：第 4 参是建筑逻辑类型（客户端据此取图标）。
	buildingType := ""
	if b := host.HomeBuildingByID(uint32(buildingID)); b != nil {
		buildingType = b.Type
	}
	homeSend(a, cfg, fnClientPopDianhua, []interface{}{
		int32(buildingID), int32(host.Home.DianhuaCount[uint32(buildingID)]), buildingType,
	})
	SendSystemTip(a, cfg, fmt.Sprintf("点化成功，获得 %d 点灵气", granted))
}
