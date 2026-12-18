package handlers

// lineup.go —— 组队阵法（module/fight/lineup）的 RPC 入口。
//
//	rpc_server_lineup_info(1071)         → rpc_client_lineup_info(1070)
//	rpc_server_lineup_set_default(1072)  → rpc_client_lineup_default(1069)
//
// 1070 下发每阵一行 lineup_t{lineup, jingjie, exp, maxExp}，阵法面板按
// info_zhenfa 的 id 匹配名字/图标；1072 同时写玩家默认阵（新建队伍继承）
// 与队伍当前阵（队长改，339 广播给全队）。

import (
	"log"
	"strconv"
	"strings"

	"fs2server"
	"fs2server/internal/protocol"
)

// LineupInfo 处理 1071：请求阵法面板数据。
type LineupInfo struct {
	Cfg *proto.RpcConfig
}

func (h LineupInfo) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_lineup_info", args, 0, 0) {
		return
	}
	sendLineupInfo(a, h.Cfg)
}

func sendLineupInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	// 1070 线上只有 lineup_t 数组一个参数（rpc.cfg ArgList[1] 为占位，不下发）。
	fi := cfg.ByName("rpc_client_lineup_info")
	if fi == nil {
		log.Printf("lineup: rpc.cfg 缺 rpc_client_lineup_info")
		return
	}
	rows := fs2server.LineupInfoRows(a.State)
	if err := Send(a, cfg, fi.ID, []interface{}{rows}); err != nil {
		log.Printf("lineup: 下发 1070 失败 uid=%d err=%v", a.UID, err)
	}
}

// LineupSetDefault 处理 1072：设置默认阵法。
// 客户端参数形态为 (string, int32)：第一参可能是字段名/空串，阵法号在任一位置；
// 解析时取第一个能解析成 0..6 / 1001..1006 的值，避免版本差异直接失效。
type LineupSetDefault struct {
	TM  *fs2server.TeamManager
	Cfg *proto.RpcConfig
}

func (h LineupSetDefault) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || a == nil || a.State == nil {
		return
	}
	const op = "rpc_server_lineup_set_default"
	if !guardArgCount(a, op, args, 1, 2) {
		return
	}
	for _, v := range args {
		switch t := v.(type) {
		case int32:
		case string:
			if len(t) > 64 {
				reject(a, op, "string argument too long")
				return
			}
		default:
			reject(a, op, "invalid argument type")
			return
		}
	}
	id, ok := lineupArgID(args)
	if !ok {
		reject(a, op, "invalid lineup id")
		log.Printf("lineup: 1072 参数无法解析 uid=%d args=%v", a.UID, args)
		return
	}
	norm := fs2server.NormalizeLineupID(id)
	if norm < 0 {
		reject(a, op, "lineup id out of range")
		return
	}
	if !a.State.SetLineupDefault(norm) {
		sendTeamTip(a, h.Cfg, "阵法不存在或未解锁。")
		return
	}
	SaveAfter(a)
	sendLineupInfo(a, h.Cfg)

	// 队伍阵法：队长改才生效并广播 339（队员只改自己的默认阵，供以后建队继承）。
	if h.TM != nil {
		if team, ok := h.TM.SetLineup(a.UID, norm); ok && team != nil {
			broadcastTeamInfo(h.Cfg, h.TM, team.ID, h.TM.MemberUIDs(a.UID))
		} else if h.TM.ByUID(a.UID) != nil {
			sendTeamTip(a, h.Cfg, "只有队长可以更换队伍阵法。")
		}
	}
	// 1069：单参 lineup 回执（rpc.cfg ArgList[1] 为占位，线上只发这个 int）。
	if fi := h.Cfg.ByName("rpc_client_lineup_default"); fi != nil {
		if err := Send(a, h.Cfg, fi.ID, []interface{}{norm}); err != nil {
			log.Printf("lineup: 下发 1069 失败 uid=%d err=%v", a.UID, err)
		}
	}
	log.Printf("lineup: 1072 uid=%d 默认阵=%d", a.UID, norm)
}

// lineupArgID 从参数表里提取阵法号：字符串先按纯数字解析，整数直接取；
// 优先前面的参数（0 视为「无阵法」也算有效值）。
func lineupArgID(args []interface{}) (int32, bool) {
	for i, v := range args {
		switch t := v.(type) {
		case int32:
			if i == 0 || t != 0 {
				return t, true
			}
		case int64:
			if i == 0 || t != 0 {
				return int32(t), true
			}
		case float64:
			if i == 0 || t != 0 {
				return int32(t), true
			}
		case string:
			s := strings.TrimSpace(t)
			if s == "" {
				continue
			}
			if n, err := strconv.ParseInt(s, 10, 32); err == nil {
				return int32(n), true
			}
		}
	}
	return 0, false
}
