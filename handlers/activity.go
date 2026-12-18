package handlers

// handlers/activity.go —— 活动面板协议组：
//   - 897 rpc_server_task_finish_times → 882：当日活动次数
//   - 887 rpc_client_task_panel_liliang_info：今日赏金 + 已领档位 + 服务器时间
//   - 901 rpc_server_task_panel_open_shop → 888：打开宝物店时下发赏金余额
//   - 898 rpc_server_task_panel_buy_item：赏金兑换
//   - 899 rpc_server_task_panel_get_liliang_reward：赏金足迹档位领奖
//
// 客户端签名（game/net/awards.lua.dec）：
//   rpc_client_task_panel_liliang_info(ctx, day_point, step, itime)
//     day_point = 今日赏金；step = 已领档位序号（1..4）；itime = 服务器 unix 秒。
//     注意 itime 是时间，不是上限——传 160 会让面板时钟停在 1970 年。
//   rpc_client_task_panel_open_shop(ctx, lilian_value) = 赏金余额（累计）。
//
// 882 的字段语义见 fs2server/activity_config.go 文件头：普通活动 cnt 是
// 当日已完成次数，递减类（act_down_count=1）cnt 是当日剩余次数。

import (
	actcfg "fs2server/internal/activity"
	proto "fs2server/internal/protocol"
	"log"
	"time"

	"fs2server"
	"fs2server/internal/validate"
)

const (
	fnServerTaskFinishTimes   = "rpc_server_task_finish_times"
	fnClientTaskFinishTimes   = "rpc_client_task_finish_times"
	fnClientLiliangInfo       = "rpc_client_task_panel_liliang_info"
	fnClientOpenShop          = "rpc_client_task_panel_open_shop"
	fnServerOpenShop          = "rpc_server_task_panel_open_shop"
	fnServerBuyItem           = "rpc_server_task_panel_buy_item"
	fnServerGetLiliangReward  = "rpc_server_task_panel_get_liliang_reward"
	activityShopBuyMaxPerTime = 100 // 单次兑换数量上限，防止输入框刷出天量请求
)

// RegisterActivityHandlers 注册活动面板相关的 897/899/901/898。
func RegisterActivityHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, fn func(*fs2server.PlayerState, *fs2server.PlayerActor, []interface{}, *proto.RpcConfig) bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("activity: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: fn}
	}
	reg(fnServerTaskFinishTimes, handleTaskFinishTimes)
	reg(fnServerGetLiliangReward, handleGetLiliangReward)
	reg(fnServerOpenShop, handleOpenLiliangShop)
	reg(fnServerBuyItem, handleBuyLiliangItem)
}

// sendLiliangInfo 下发 887：今日赏金 + 已领档位 + 服务器时间。
func sendLiliangInfo(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	lfi := cfg.ByName(fnClientLiliangInfo)
	if lfi == nil {
		log.Printf("activity: rpc.cfg 缺 %s", fnClientLiliangInfo)
		return
	}
	fs2server.NormalizeLiliang(st)
	claimed := st.LiliangClaimed
	if claimed == nil {
		claimed = []int32{}
	}
	if err := Send(a, cfg, lfi.ID, []interface{}{int32(st.LiliangToday), claimed, int32(time.Now().Unix())}); err != nil {
		log.Printf("activity: 887 发送失败 uid=%d: %v", a.UID, err)
	}
}

// sendLiliangBalance 下发 888：赏金余额（累计，商店扣的是这个）。
func sendLiliangBalance(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	ofi := cfg.ByName(fnClientOpenShop)
	if ofi == nil {
		log.Printf("activity: rpc.cfg 缺 %s", fnClientOpenShop)
		return
	}
	if err := Send(a, cfg, ofi.ID, []interface{}{int32(st.LiliangTotal)}); err != nil {
		log.Printf("activity: 888 发送失败 uid=%d: %v", a.UID, err)
	}
}

// handleTaskFinishTimes 把客户端请求的活动下标逐个转成 finish_task_t。
// 只返回配置存在、次数上限 > 0 且非限时活动（act_type=3）的条目；
// 客户端对缺失条目按「未参与」处理，不会影响其它活动。
func handleTaskFinishTimes(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if st == nil || a == nil || cfg == nil {
		return false
	}
	if !guardArgCount(a, fnServerTaskFinishTimes, args, 1, 1) {
		return false
	}
	ids, ok := guardInt32List(a, fnServerTaskFinishTimes, args, 0, 256)
	if !ok {
		return false
	}
	rows := make([]interface{}, 0, len(ids))
	seen := make(map[int32]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ac, ok := actcfg.ActivityByID(id)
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

	// 887 今日赏金：客户端「整合赏金和签到界面」按这个包显示「今日赏金：X」，
	// 并用第二参标记哪几档已领。
	sendLiliangInfo(a, cfg, st)
	return false
}

// liliangClaimed 判断档位 j 是否已领。
func liliangClaimed(st *fs2server.PlayerState, j int32) bool {
	for _, v := range st.LiliangClaimed {
		if v == j {
			return true
		}
	}
	return false
}

// handleGetLiliangReward 899：领取赏金足迹档位奖励。
// 入参 j = 1..4，对应足迹第 2/4/6/8 档（40/80/120/160 点），与客户端
// btn_get_1..4 的 index/2 映射一致。
func handleGetLiliangReward(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if st == nil || a == nil || cfg == nil {
		return false
	}
	if !guardArgCount(a, fnServerGetLiliangReward, args, 1, 1) {
		return false
	}
	j, ok := guardInt32(a, fnServerGetLiliangReward, args, 0, 1, validate.MaxInt32)
	if !ok {
		return false
	}
	limit, ok := actcfg.ActivityFootValueLimit(j)
	if !ok {
		SendSystemTip(a, cfg, "该赏金档位不存在")
		return false
	}
	fs2server.NormalizeLiliang(st)
	if st.LiliangToday < limit {
		SendSystemTip(a, cfg, "今日赏金不足，无法领取")
		sendLiliangInfo(a, cfg, st)
		return false
	}
	if liliangClaimed(st, j) {
		SendSystemTip(a, cfg, "该档位赏金已领取")
		sendLiliangInfo(a, cfg, st)
		return false
	}
	for _, it := range actcfg.ActivityFootRewards(j) {
		if it.Count <= 0 || it.Type == "" {
			continue
		}
		if err := GrantItem(a, cfg, it.Type, uint32(it.Count)); err != nil {
			log.Printf("activity: 899 发奖失败 uid=%d j=%d item=%s: %v", a.UID, j, it.Type, err)
		}
	}
	fs2server.AppendLiliangClaimed(st, j)
	log.Printf("activity: uid=%d 领取赏金档位 j=%d limit=%d today=%d", a.UID, j, limit, st.LiliangToday)
	sendLiliangInfo(a, cfg, st)
	SendSystemTip(a, cfg, "赏金档位奖励已领取")
	return true
}

// handleOpenLiliangShop 901：打开宝物店，回 888 赏金余额。
func handleOpenLiliangShop(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if st == nil || a == nil || cfg == nil {
		return false
	}
	if !guardArgCount(a, fnServerOpenShop, args, 0, 0) {
		return false
	}
	fs2server.NormalizeLiliang(st)
	sendLiliangBalance(a, cfg, st)
	return false
}

// handleBuyLiliangItem 898：赏金兑换。入参 (cType, count)。
// 扣的是累计赏金（LiliangTotal）：商品单价 10–200，而每日赏金有上限，
// 只扣「今日」会让商店过夜即废。887 显示的仍是今日赏金，两者口径分开。
func handleBuyLiliangItem(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
	if st == nil || a == nil || cfg == nil {
		return false
	}
	if !guardArgCount(a, fnServerBuyItem, args, 2, 2) {
		return false
	}
	cType, ok := guardString(a, fnServerBuyItem, args, 0, 64, false)
	if !ok {
		return false
	}
	count, ok := guardInt32(a, fnServerBuyItem, args, 1, 1, activityShopBuyMaxPerTime)
	if !ok {
		return false
	}
	goods, ok := actcfg.ActivityGoodsByCType(cType)
	if !ok || goods.Price == 0 {
		SendSystemTip(a, cfg, "该商品不存在")
		return false
	}
	// 高频重放保护：同一玩家短时间内重复提交赏金兑换只处理第一次，
	// 避免客户端连点/重放脚本绕过背包与货币守恒。参数校验之后再扣窗口，
	// 非法请求不会影响随后合法请求。
	if guard := a.RequestGuard(); guard == nil || !guard.AllowDebounce(a.UID, fnServerBuyItem) {
		reject(a, fnServerBuyItem, "duplicate request")
		return false
	}
	cost := goods.Price * uint64(count)
	fs2server.NormalizeLiliang(st)
	if st.LiliangTotal < cost {
		SendSystemTip(a, cfg, "赏金不足")
		sendLiliangBalance(a, cfg, st)
		return false
	}
	amount := uint32(goods.Count) * uint32(count)
	if err := GrantItem(a, cfg, cType, amount); err != nil {
		// 背包放不下：赏金一分不扣，回余额让面板恢复。
		log.Printf("activity: 898 发物品失败 uid=%d %s x%d: %v", a.UID, cType, amount, err)
		SendSystemTip(a, cfg, "背包空间不足，兑换失败")
		sendLiliangBalance(a, cfg, st)
		return false
	}
	fs2server.DeductLiliangTotal(st, cost)
	log.Printf("activity: uid=%d 赏金兑换 %s x%d 花 %d 余额 %d", a.UID, cType, amount, cost, st.LiliangTotal)
	sendLiliangBalance(a, cfg, st)
	SendSystemTip(a, cfg, "兑换成功：获得"+goods.Name+" "+itoa32(int32(amount)))
	return true
}
