package handlers

// handlers/activity.go —— 活动面板任务次数：897 rpc_server_task_finish_times → 882。
//
// 客户端 activity_view_panel.query_task_state 收集当日可做的活动下标
// （query_state_lst），897 携带 int32 数组发上来；服务端回 882：
//   - server_time：服务器 unix 秒；
//   - finish_task_t[]：{taskid, cnt, max, min}。
//
// 882 的字段语义见 fs2server/activity_config.go 文件头：普通活动 cnt 是
// 当日已完成次数，递减类（act_down_count=1）cnt 是当日剩余次数。计数来自
// PlayerState.ActivityDaily，由各玩法完成路径写入，本 handler 只读不推算。

import (
	"log"
	"time"

	"fs2server"
	"fs2server/proto"
)

const (
	fnServerTaskFinishTimes = "rpc_server_task_finish_times"
	fnClientTaskFinishTimes = "rpc_client_task_finish_times"
)

// RegisterActivityHandlers 注册 897 活动任务次数查询。
func RegisterActivityHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	fi := cfg.ByName(fnServerTaskFinishTimes)
	if fi == nil {
		log.Printf("activity: rpc.cfg 缺 %s", fnServerTaskFinishTimes)
		return
	}
	dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: handleTaskFinishTimes}
}

// handleTaskFinishTimes 把客户端请求的活动下标逐个转成 finish_task_t。
// 只返回配置存在、次数上限 > 0 且非限时活动（act_type=3）的条目；
// 客户端对缺失条目按「未参与」处理，不会影响其它活动。
func handleTaskFinishTimes(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if st == nil || a == nil || cfg == nil {
		return false
	}
	ids := equip2ArgIDs(args, 0)
	rows := make([]interface{}, 0, len(ids))
	seen := make(map[int32]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ac, ok := fs2server.ActivityByID(id)
		if !ok || ac.ACount <= 0 || ac.Type == 3 {
			continue
		}
		used := fs2server.ActivityDailyUsed(st, id)
		cnt := used
		if ac.DownCount == 1 {
			// 递减类：cnt 表示当日剩余次数。
			cnt = ac.ACount - used
			if cnt < 0 {
				cnt = 0
			}
		}
		if cnt > ac.ACount {
			cnt = ac.ACount
		}
		rows = append(rows, map[string]interface{}{
			"taskid": id,
			"cnt":    cnt,
			"max":    ac.ACount,
			"min":    ac.MinCount,
		})
	}

	fi := cfg.ByName(fnClientTaskFinishTimes)
	if fi == nil {
		log.Printf("activity: rpc.cfg 缺 %s", fnClientTaskFinishTimes)
		return false
	}
	if err := Send(a, cfg, fi.ID, []interface{}{int32(time.Now().Unix()), rows}); err != nil {
		log.Printf("activity: 882 发送失败 uid=%d: %v", a.UID, err)
	}

	// 887 今日赏金：客户端「整合赏金和签到界面」按这个包显示「今日赏金：X」。
	// 数组先发空（活动明细语义未验证，只保证 day_point 正确）；max=160 是
	// 赏金档位的上限（info_view_activity_footprint 的 20/40/60/80/160）。
	if lfi := cfg.ByName("rpc_client_task_panel_liliang_info"); lfi != nil {
		if err := Send(a, cfg, lfi.ID, []interface{}{int32(st.LiliangToday), []int32{}, int32(160)}); err != nil {
			log.Printf("activity: 887 发送失败 uid=%d: %v", a.UID, err)
		}
	} else {
		log.Printf("activity: rpc.cfg 缺 rpc_client_task_panel_liliang_info")
	}
	return false
}
