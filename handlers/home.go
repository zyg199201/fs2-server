package handlers

// handlers/home.go —— 家园（洞府）协议。
//
// 覆盖范围（本轮）：
//   - 1206 visit_home / 1184 click_building / 1181 leave_home
//   - 1205 try_lay_building / 1203 move_building / 1187 home_dlg_delete_opt
//   - 1199 home_dlg_reseach_opt
//   - 1195 home_dlg_gain_opt / 1194 home_dlg_gain_and_plant_opt
//   - 1196/1197/1198 加速占位
//
// 所有 handler 由 server.DispatchMsg 投递到玩家 actor goroutine 执行，
// 因此可直接读写 a.State；业务校验在 fs2server 状态层完成，失败只提示不改数据。

import (
	"fmt"
	"log"
	"strings"
	"time"

	"fs2server"
	"fs2server/proto"
)

const (
	fnServerVisitHome      = "rpc_server_visit_home"
	fnServerClickBuilding  = "rpc_server_click_building"
	fnServerLeaveHome      = "rpc_server_leave_home"
	fnServerTryLayBuilding = "rpc_server_try_lay_building"
	fnServerMoveBuilding   = "rpc_server_move_building"
	fnServerHomeDeleteOpt  = "rpc_server_home_dlg_delete_opt"
	fnServerHomeReseachOpt = "rpc_server_home_dlg_reseach_opt"
	fnServerHomeGainOpt    = "rpc_server_home_dlg_gain_opt"
	fnServerHomeGainPlant  = "rpc_server_home_dlg_gain_and_plant_opt"
	fnServerHomeJiasuPrice = "rpc_server_home_dlg_get_jiasu_price"
	fnServerHomeJiasuOpt   = "rpc_server_home_dlg_jiasu_opt"
	fnServerHomeJitiJiasu  = "rpc_server_home_dlg_jitijiasu_opt"

	fnServerHomeFabaoExp         = "rpc_server_home_dlg_fabao_exp_opt"
	fnServerHomeFabaoXiulian     = "rpc_server_home_dlg_fabao_xiulian_opt"
	fnServerHomeStopFabaoXiulian = "rpc_server_home_dlg_stop_fabao_xiulian_opt"

	fnServerHomeSummonXiulian     = "rpc_server_home_dlg_summon_xiulian_opt"
	fnServerHomeStopSummonXiulian = "rpc_server_home_dlg_stop_summon_xiulian_opt"

	// 他人家园灵物点化（§12）。
	fnServerHomeDianhua = "rpc_server_home_dlg_dianhua_opt"
	fnClientPopDianhua  = "rpc_client_home_pop_dianhua_dlg"

	// 庭院留言评分（§14）。
	fnServerHomeComment        = "rpc_server_comment_courtyard"
	fnServerHomeCommentQuery   = "rpc_server_query_courtyard_comment"
	fnClientHomeCommentBtnOpen = "rpc_client_home_comment_btn_open"
	fnClientHomeCommentAdd     = "rpc_client_add_owner_home_comment"
	fnClientHomeCommentHist    = "rpc_client_home_comment_history"
)

const (
	fnClientEnterHome        = "rpc_client_enter_home"
	fnClientLeaveHome        = "rpc_client_leave_home"
	fnClientHomeInfo         = "rpc_client_home_info"
	fnClientHomeLingqiInfo   = "rpc_client_home_lingqi_info"
	fnClientHomeYaopuInfo    = "rpc_client_home_yaopu_info"
	fnClientHomeNameInfo     = "rpc_client_home_name_info"
	fnClientTodayCountInfo   = "rpc_client_today_count_info"
	fnClientHomeBuildings    = "rpc_client_home_buildings"
	fnClientHomeResearchs    = "rpc_client_home_researchs"
	fnClientHomeScienceInfo  = "rpc_client_home_science_info"
	fnClientLayBuilding      = "rpc_client_lay_building"
	fnClientDestroyBuilding  = "rpc_client_destroy_building"
	fnClientHomeDeleteBuild  = "rpc_client_home_delete_building"
	fnClientPopBuildingDlg   = "rpc_client_home_pop_building_dlg"
	fnClientPopResearchDlg   = "rpc_client_home_pop_research_dlg"
	fnClientPopYaopuDlg      = "rpc_client_home_pop_yaopu_dlg"
	fnClientPopLingwuDlg     = "rpc_client_home_pop_lingwu_dlg"
	fnClientHomeButtonTips   = "rpc_client_home_button_tips"
	fnClientGetJiasuPrice    = "rpc_client_home_dlg_get_jiasu_price"
	fnClientHomeDeleteResear = "rpc_client_home_delete_research"
	fnClientPopBuildSelect   = "rpc_client_pop_buildings_select_dlg"
	fnClientPopFabaoXiulian  = "rpc_client_home_pop_fabao_xiulian_dlg"
	fnClientPopSummonDlg     = "rpc_client_home_pop_summon_dlg"
)

// HomeHooks 家园场景切换钩子（由 main.go 注入 Server 能力）。
// handlers 包不能 import fs2server 的 Server，因此切场景能力用回调注入。
type HomeHooks struct {
	// EnterHomeScene 把玩家切到家园场景，场景重建完成后执行 after（推送家园数据）。
	EnterHomeScene func(a *fs2server.PlayerActor, sceneID, x, y int32, after func())

	// LoadHomeForVisit 读取目标玩家的家园快照（§12 他人访问）。
	// 在线走 World.ByUID，离线走 LoadPlayer；找不到返回 nil。
	LoadHomeForVisit func(targetUID uint32) *fs2server.PlayerState
	// SaveVisitedHome 点化后写回被访者家园（在线更新其 State，离线写存档）。
	SaveVisitedHome func(targetUID uint32, st *fs2server.PlayerState)

	// NotifyOwnerComment 留言写回后通知被评家园主（在线推 1150 + 存档，离线只存档）。
	// comment 是新留言条目，由 hook 实现写入其 Comments 并发 S2C。
	NotifyOwnerComment func(ownerUID uint32, comment fs2server.HomeComment)
}

type homeHandler struct {
	cfg *proto.RpcConfig
	fn  func(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig)
}

func (h homeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.cfg == nil || h.fn == nil || a == nil || a.State == nil {
		return
	}
	h.fn(a, args, h.cfg)
}

// RegisterHomeHandlers 注册家园 C2S 协议。
func RegisterHomeHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, hooks ...HomeHooks) {
	if dispatch == nil || cfg == nil {
		return
	}
	var hook HomeHooks
	if len(hooks) > 0 {
		hook = hooks[0]
	}
	items := []struct {
		fn string
		h  func(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig)
	}{
		{fnServerClickBuilding, homeClickBuilding},
		{fnServerTryLayBuilding, homeTryLayBuilding},
		{fnServerMoveBuilding, homeMoveBuilding},
		{fnServerHomeDeleteOpt, homeDeleteOpt},
		{fnServerHomeReseachOpt, homeResearchOpt},
		{fnServerHomeGainOpt, homeGainOne},
		{fnServerHomeGainPlant, homeGainAll},
		{fnServerHomeJiasuPrice, homeJiasuPrice},
		{fnServerHomeJiasuOpt, homeJiasuOpt},
		{fnServerHomeJitiJiasu, homeJiasuAll},
		{fnServerHomeFabaoExp, homeFabaoExpOpt},
		{fnServerHomeFabaoXiulian, homeFabaoXiulianOpt},
		{fnServerHomeStopFabaoXiulian, homeStopFabaoXiulianOpt},
		{fnServerHomeSummonXiulian, homeSummonXiulianOpt},
		{fnServerHomeStopSummonXiulian, homeStopSummonXiulianOpt},
	}
	for _, it := range items {
		fi := cfg.ByName(it.fn)
		if fi == nil {
			log.Printf("home: rpc.cfg 缺 %s", it.fn)
			continue
		}
		dispatch[fi.ID] = homeHandler{cfg: cfg, fn: it.h}
	}
	// 进入家园单独注册：先切到 5025 家园场景，重建完成后再推家园数据。
	if fi := cfg.ByName(fnServerVisitHome); fi != nil {
		dispatch[fi.ID] = homeHandler{cfg: cfg, fn: func(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
			homeVisit(a, args, cfg, hook)
		}}
	} else {
		log.Printf("home: rpc.cfg 缺 %s", fnServerVisitHome)
	}
	// 点化（1188）：需要 hook 读写被访者家园，单独注册。
	if fi := cfg.ByName(fnServerHomeDianhua); fi != nil {
		dispatch[fi.ID] = homeHandler{cfg: cfg, fn: func(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
			homeDianhuaOpt(a, args, cfg, hook)
		}}
	} else {
		log.Printf("home: rpc.cfg 缺 %s", fnServerHomeDianhua)
	}
	// 庭院留言（1185 写 / 1204 读）：需要 hook 读写被评家园，单独注册。
	for _, fn := range []string{fnServerHomeComment, fnServerHomeCommentQuery} {
		if fi := cfg.ByName(fn); fi != nil {
			name := fn
			dispatch[fi.ID] = homeHandler{cfg: cfg, fn: func(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
				homeCommentOpt(a, args, cfg, hook, name)
			}}
		} else {
			log.Printf("home: rpc.cfg 缺 %s", fn)
		}
	}
}

// ---- S2C 打包辅助 ----

func homeSend(a *fs2server.PlayerActor, cfg *proto.RpcConfig, fn string, values []interface{}) {
	fi := cfg.ByName(fn)
	if fi == nil {
		return
	}
	if err := Send(a, cfg, fi.ID, values); err != nil {
		log.Printf("home: %s 发送失败 uid=%d: %v", fn, a.UID, err)
	}
}

func homeBuildingRows(st *fs2server.PlayerState) []interface{} {
	return st.HomeBuildingRows()
}

// homeResearchRows 组装 1176：
//   - 进行中的任务按真实起止时间下发；
//   - 没有任务的建筑补一条 pass=finish=now 的占位行，客户端据此才能点开
//     建造/拆除面板（construct_create 要求 research 键存在）。
func homeResearchRows(st *fs2server.PlayerState, now int64) []interface{} {
	return st.HomeResearchRows(now)
}

func homeLearnedList(st *fs2server.PlayerState) []interface{} {
	return st.HomeScienceValues()
}

// homePushCore 推送等级/经验、家园名、灵气、妖仆、今日拜访。
func homePushCore(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState) {
	grade, cur, max := st.HomeGradeExp()
	homeSend(a, cfg, fnClientHomeInfo, []interface{}{grade, int32(cur), int32(max), int32(0)})
	homeSend(a, cfg, fnClientHomeNameInfo, []interface{}{st.Home.Name})
	rules := fs2server.HomeRule()
	if rules != nil {
		homeSend(a, cfg, fnClientHomeLingqiInfo, []interface{}{int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay())})
	}
	b, l, total, cap := st.HomeCounts()
	homeSend(a, cfg, fnClientHomeYaopuInfo, []interface{}{b, l, total, cap})
	homeSend(a, cfg, fnClientTodayCountInfo, []interface{}{int32(0)})
}

// homePushEnter 进入家园的完整下发序列。
//
// visitMode（§12 他人家园）：true 时只推目标家园的布局/建筑/研究/科技，
// 核心数据（等级/灵气/妖仆）仍推访问者自己，避免覆盖客户端本地存档。
func homePushEnter(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, visitMode bool) {
	rules := fs2server.HomeRule()
	if rules == nil {
		return
	}
	now := time.Now().Unix()
	homeSend(a, cfg, fnClientEnterHome, []interface{}{rules.ZoneConfigID, st.Home.Name})
	homeSend(a, cfg, fnClientHomeBuildings, []interface{}{homeBuildingRows(st)})
	// 1154 只填充 home_data 的我的建筑列表；场景里的建筑模型必须逐座用 1180
	// 重新创建。客户端 enter 时传了 none_building=true，不会读本地模板建筑，
	// 因此重进家园必须在这里补发 1180，否则看起来“建筑消失了”。
	for i := range st.Home.Buildings {
		b := &st.Home.Buildings[i]
		homeSend(a, cfg, fnClientLayBuilding, []interface{}{
			int32(b.ID), homeLayoutMap(b), b.State, fs2server.HomeConstructName(b.Type),
		})
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSend(a, cfg, fnClientHomeScienceInfo, []interface{}{homeLearnedList(st)})
	// 访问态不推目标的核心数据，只推访问者自己的（防覆盖本地存档）。
	if visitMode {
		// 1158：打开主界面留言按钮，home_key 用目标 uid 的十进制字符串。
		// 客户端点击后弹 courtyard_comment_panel，1185 写留言 / 1204 查历史。
		homeSend(a, cfg, fnClientHomeCommentBtnOpen, []interface{}{
			fs2server.HomeCommentKey(st.UID), st.Home.Name,
		})
		homePushCore(a, cfg, a.State)
		return
	}
	homePushCore(a, cfg, st)
	// 打开建造选择菜单（客户端 1182 → set_edit_mode + 建筑选择面板）。
	// 客户端没有任何按钮能主动打开该面板，只能由服务端在进入家园时下发。
	// 参数是 len-prefixed 的基础类型数组（客户端忽略内容），必须传 []interface{}。
	homeSend(a, cfg, fnClientPopBuildSelect, []interface{}{[]interface{}{}})
}

// homeLayoutMap 组装 building_lay_info_t。
// 注意：layout.type 必须是客户端造型 id（layicon），不是逻辑类型 B071。
func homeLayoutMap(b *fs2server.HomeBuilding) map[string]interface{} {
	return map[string]interface{}{
		"type": fs2server.HomeLayicon(b.Type), "zoneid": b.ZoneID, "pixel_x": b.X, "pixel_y": b.Y, "dir": b.Dir,
	}
}

// ---- C2S 处理 ----

func homeVisit(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, hooks HomeHooks) {
	st := a.State
	target, _ := argInt32(args, 0)
	st.SettleHome(time.Now().Unix())

	// §12：访问他人家园。目标状态由 hook 提供（在线 World / 离线存档）。
	visitState := st
	visitMode := false
	if target != 0 && uint32(target) != st.UID {
		if hooks.LoadHomeForVisit == nil {
			SendSystemTip(a, cfg, "对方家园暂未开放")
			return
		}
		host := hooks.LoadHomeForVisit(uint32(target))
		if host == nil {
			SendSystemTip(a, cfg, "对方家园暂未开放")
			return
		}
		host.SettleHome(time.Now().Unix())
		a.VisitingUID = uint32(target)
		visitState = host
		visitMode = true
	} else {
		a.VisitingUID = 0
	}

	// 家园是独立场景 5025：必须先切换场景并重建，再下发 1153 家园布局，
	// 否则客户端只会在当前地图上叠加家园地块（表现为“点回家没反应”）。
	if hooks.EnterHomeScene != nil {
		rules := fs2server.HomeRule()
		if rules == nil {
			return
		}
		hooks.EnterHomeScene(a, rules.ZoneConfigID, rules.HomeSpawnX, rules.HomeSpawnY, func() {
			homePushEnter(a, cfg, visitState, visitMode)
		})
		return
	}
	homePushEnter(a, cfg, visitState, visitMode)
}

func homeLeave(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	log.Printf("home: uid=%d 离开家园", a.UID)
	a.VisitingUID = 0
}

// homeCommentOpt 处理庭院留言（§14）：1185 写留言 / 1204 查留言历史。
// home_key 是 uid 的十进制字符串，由 S2C 1158 下发、客户端原样回传。
func homeCommentOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig, hooks HomeHooks, fn string) {
	st := a.State
	key, _ := argString(args, 0)
	ownerUID, ok := fs2server.ParseHomeCommentKey(key)
	if !ok {
		SendSystemTip(a, cfg, "家园不存在")
		return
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
	comment, _ := argString(args, 1)
	count, _ := argInt32(args, 2)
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
	if a.VisitingUID == 0 || a.VisitingUID == st.UID {
		SendSystemTip(a, cfg, "请在好友家园中点化灵物")
		return
	}
	if hooks.LoadHomeForVisit == nil || hooks.SaveVisitedHome == nil {
		SendSystemTip(a, cfg, "对方家园暂未开放")
		return
	}
	buildingID, _ := argInt32(args, 0)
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

func homeClickBuilding(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	now := time.Now().Unix()
	st.SettleHome(now)
	b := st.HomeBuildingByID(uint32(id))
	if b == nil {
		return
	}
	// 建造中的建筑优先展示“建造进度”面板；否则研究载体/妖仆之屋会在未完工时
	// 直接跳到研究/繁衍界面，点操作再报“尚未建造完成”。
	if b.State != 0 {
		research := b.Type
		if t := st.HomeTaskOf(b.ID, fs2server.HomeTaskBuild); t != nil {
			research = t.Research
		}
		// 先补一条最新的 1176 进度行，再打开建造面板：客户端靠它区分
		// “正在建造”和“已建造完成”，缺失时会误显示已完成。
		homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
		homeSend(a, cfg, fnClientPopBuildingDlg, []interface{}{int32(b.ID), research})
		return
	}
	// 法宝温养炉：B051-B054 打开温养面板（1171）。
	if _, ok := fs2server.HomeFabaoWarmBuildingOf(b.Type); ok {
		homeSendFabaoXiulianDlg(a, cfg, st, b.ID)
		return
	}
	// 灵兽训练室：B071-B074 打开训练面板（1174）。
	if _, ok := fs2server.HomeSummonTrainCfgOf(b.Type); ok {
		homeSendSummonDlg(a, cfg, st, b.ID)
		return
	}
	if strings.HasPrefix(b.Type, "L") {
		research := b.Type
		if t := st.HomeTaskOf(b.ID, fs2server.HomeTaskPlant); t != nil {
			research = t.Research
		}
		homeSend(a, cfg, fnClientPopLingwuDlg, []interface{}{int32(b.ID), int32(0), research})
		return
	}
	if y := fs2server.HomeServantYForHouse(b.Type); y != "" {
		homeSend(a, cfg, fnClientPopYaopuDlg, []interface{}{int32(b.ID), y})
		return
	}
	if fs2server.HomeIsResearchHost(b.Type) {
		opts := st.HomeResearchOptions(b.Type)
		list := make([]interface{}, 0, len(opts))
		for _, s := range opts {
			list = append(list, s)
		}
		homeSend(a, cfg, fnClientPopResearchDlg, []interface{}{int32(b.ID), list})
		return
	}
	research := b.Type
	if t := st.HomeTaskOf(b.ID, fs2server.HomeTaskBuild); t != nil {
		research = t.Research
	}
	homeSend(a, cfg, fnClientPopBuildingDlg, []interface{}{int32(b.ID), research})
}

func homeTryLayBuilding(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	if len(args) < 1 {
		return
	}
	layout, ok := args[0].(map[string]interface{})
	if !ok {
		return
	}
	typeID, _ := layout["type"].(string)
	zone := homeMapInt(layout, "zoneid")
	x := homeMapInt(layout, "pixel_x")
	y := homeMapInt(layout, "pixel_y")
	dir := homeMapInt(layout, "dir")
	now := time.Now().Unix()
	st.SettleHome(now)
	id, state, errMsg := st.HomePlace(typeID, zone, x, y, dir, now)
	if errMsg != "" {
		log.Printf("home: uid=%d 放置失败 type=%s zone=%d pos=(%d,%d): %s", a.UID, typeID, zone, x, y, errMsg)
		SendSystemTip(a, cfg, errMsg)
		return
	}
	b := st.HomeBuildingByID(id)
	if b == nil {
		return
	}
	homeSend(a, cfg, fnClientLayBuilding, []interface{}{
		int32(id), homeLayoutMap(b), state, fs2server.HomeConstructName(typeID),
	})
	// 建造中的建筑立刻补发 1176：客户端点击建筑展示建造进度/剩余时间依赖这条
	// research 行；只发 1180 时模型会出现，但点击看不到进度。
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	// 同时整表刷新建筑列表：客户端 home_data 只有在 1151 里有该建筑时，
	// 退出建造模式后才能点击模型查看状态。
	homeSend(a, cfg, fnClientHomeBuildings, []interface{}{homeBuildingRows(st)})
	homePushCore(a, cfg, st)
	SaveAfter(a)
}

func homeMoveBuilding(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	zone, _ := argInt32(args, 1)
	x, _ := argInt32(args, 2)
	y, _ := argInt32(args, 3)
	dir, _ := argInt32(args, 4)
	st.SettleHome(time.Now().Unix())
	if errMsg := st.HomeMove(uint32(id), zone, x, y, dir); errMsg != "" {
		SendSystemTip(a, cfg, errMsg)
		return
	}
	b := st.HomeBuildingByID(uint32(id))
	if b == nil {
		return
	}
	homeSend(a, cfg, fnClientLayBuilding, []interface{}{
		int32(b.ID), homeLayoutMap(b), b.State, fs2server.HomeConstructName(b.Type),
	})
	SaveAfter(a)
}

func homeDeleteOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	st.SettleHome(time.Now().Unix())
	if errMsg := st.HomeDelete(uint32(id)); errMsg != "" {
		SendSystemTip(a, cfg, errMsg)
		return
	}
	homeSend(a, cfg, fnClientDestroyBuilding, []interface{}{id})
	homeSend(a, cfg, fnClientHomeDeleteBuild, []interface{}{id})
	homePushCore(a, cfg, st)
	SaveAfter(a)
}

func homeResearchOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	sid, _ := argString(args, 1)
	now := time.Now().Unix()
	st.SettleHome(now)
	if errMsg := st.HomeStartResearch(uint32(id), sid, now); errMsg != "" {
		SendSystemTip(a, cfg, errMsg)
		return
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSend(a, cfg, fnClientHomeLingqiInfo, []interface{}{int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(fs2server.HomeRule().LingqiRecoverDay + st.HomeLingqiPerDay())})
	SaveAfter(a)
}

func homeGainOne(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	now := time.Now().Unix()
	st.SettleHome(now)
	item, count, errMsg := st.HomeGatherPreview(uint32(id), now)
	if errMsg != "" {
		SendSystemTip(a, cfg, errMsg)
		return
	}
	if err := GrantItem(a, cfg, item, uint32(count)); err != nil {
		// 背包满：不改动地块状态，保持成熟可再次采集。
		log.Printf("home: uid=%d 采集发放失败 item=%s: %v", a.UID, item, err)
		SendSystemTip(a, cfg, "背包已满，无法采集")
		return
	}
	st.HomeGatherCommit(uint32(id), now)
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homePushCore(a, cfg, st)
	SaveAfter(a)
}

func homeGainAll(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	now := time.Now().Unix()
	st.SettleHome(now)
	rules := fs2server.HomeRule()
	if rules == nil {
		return
	}
	ripe := st.HomeRipeBuildings(now)
	if len(ripe) == 0 {
		SendSystemTip(a, cfg, "当前没有可采集的灵物。")
		return
	}
	// 先全部预检，只有可收获并补种的地块才计入杨枝玉露消耗。
	type ripeItem struct {
		id    uint32
		item  string
		count int32
	}
	prepared := make([]ripeItem, 0, len(ripe))
	for _, id := range ripe {
		item, count, errMsg := st.HomeGatherPreview(id, now)
		if errMsg != "" {
			continue
		}
		prepared = append(prepared, ripeItem{id: id, item: item, count: count})
	}
	if len(prepared) == 0 {
		SendSystemTip(a, cfg, "当前没有可采集的灵物。")
		return
	}
	jade := rules.GatherJadeItem
	per := uint32(rules.GatherJadePerPlot)
	need := per * uint32(len(prepared))
	if need > 0 && jade != "" {
		if st.Items[jade] < need {
			SendSystemTip(a, cfg, "杨枝玉露不足")
			return
		}
		if err := ConsumeItem(a, cfg, jade, need); err != nil {
			SendSystemTip(a, cfg, "杨枝玉露不足")
			return
		}
	}
	gained := 0
	for _, it := range prepared {
		if err := GrantItem(a, cfg, it.item, uint32(it.count)); err != nil {
			log.Printf("home: uid=%d 一键采集发放失败 item=%s count=%d: %v", a.UID, it.item, it.count, err)
			continue
		}
		st.HomeGatherCommit(it.id, now)
		gained++
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homePushCore(a, cfg, st)
	SaveAfter(a)
	if gained == 0 {
		SendSystemTip(a, cfg, "背包已满，未能采集")
	}
}

func homeJiasuPrice(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	research, _ := argString(args, 1)
	now := time.Now().Unix()
	st.SettleHome(now)
	desc := int64(0)
	if t := st.HomeTaskByResearch(uint32(id), research); t != nil {
		if st.HomeTaskAccelRemaining(t) > 0 {
			desc = st.HomeAccelPrice(t, now)
		}
	}
	homeSend(a, cfg, fnClientGetJiasuPrice, []interface{}{id, research, int32(desc)})
}

// homeAccelerate 执行一次元宝加速；silent 为 true 时失败不弹提示（一键加速用）。
func homeAccelerate(a *fs2server.PlayerActor, cfg *proto.RpcConfig, id uint32, research string, now int64, silent bool) bool {
	st := a.State
	t := st.HomeTaskByResearch(id, research)
	if t == nil {
		if !silent {
			SendSystemTip(a, cfg, "没有可加速的任务")
		}
		return false
	}
	if st.HomeTaskAccelRemaining(t) <= 0 {
		if !silent {
			SendSystemTip(a, cfg, "今日该项目加速已达上限")
		}
		return false
	}
	price := st.HomeAccelPrice(t, now)
	if price <= 0 {
		if !silent {
			SendSystemTip(a, cfg, "该任务无法加速")
		}
		return false
	}
	if st.Yuanbao < uint64(price) {
		if !silent {
			SendSystemTip(a, cfg, fmt.Sprintf("元宝不足，还差 %d 元宝", price-int64(st.Yuanbao)))
		}
		return false
	}
	st.Yuanbao -= uint64(price)
	st.HomeAddAccelUse(t)
	t.FinishAt = now - 1
	changes := st.SettleHome(now)
	homePushSettleChanges(a, cfg, st, changes, now)
	// 元宝余额必须单独用 495 的 iYuanBao 下发：CharAttributes 不含货币字段。
	// 属性 id 按 prop_rule 解析，不能写死 49（49/50 是 nil 占位，iYuanBao 实为 51）。
	if id, ok := fs2server.PropNameToID("iYuanBao"); ok {
		if pkt := fs2server.BuildIAttribute([][2]int32{{id, int32(st.Yuanbao)}}); len(pkt) > 0 {
			a.SendOut(pkt)
		}
	}
	if !silent {
		SendSystemTip(a, cfg, fmt.Sprintf("加速成功，消耗 %d 元宝，当前余额 %d 元宝", price, st.Yuanbao))
	}
	SaveAfter(a)
	return true
}

func homeJiasuOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	id, _ := argInt32(args, 0)
	research, _ := argString(args, 1)
	now := time.Now().Unix()
	a.State.SettleHome(now)
	homeAccelerate(a, cfg, uint32(id), research, now, false)
}

// homeJiasuAll 一键加速（1198）：对全部灵材/建筑任务按各自剩余次数逐个加速。
func homeJiasuAll(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	now := time.Now().Unix()
	st.SettleHome(now)
	tasks := append([]fs2server.HomeTask(nil), st.Home.Tasks...)
	count := 0
	for _, t := range tasks {
		if homeAccelerate(a, cfg, t.BuildingID, t.Research, now, true) {
			count++
		}
	}
	if count > 0 {
		SendSystemTip(a, cfg, fmt.Sprintf("一键加速完成 %d 次，当前余额 %d 元宝", count, st.Yuanbao))
	}
}

// homeSendFabaoXiulianDlg 发送 1171 温养面板数据。
// research 用于客户端匹配 1176 的进度行与加速按钮；未温养时传建筑默认研究项。
func homeSendFabaoXiulianDlg(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, buildingID uint32) {
	research, fabaoID, hourExp, hourLingqi, ok := st.HomeFabaoWarmInfo(buildingID)
	if !ok {
		return
	}
	if fabaoID == 0 {
		fabaoID = st.FightFabaoID
		if fabaoID == 0 && len(st.FabaoList) > 0 {
			fabaoID = st.FabaoList[0].FabaoID
		}
	}
	homeSend(a, cfg, fnClientPopFabaoXiulian, []interface{}{
		int32(buildingID), research, int32(fabaoID), int32(hourExp), int32(hourLingqi),
	})
}

// homeSendFabaoIProp 下发 1099 法宝属性（等级/经验变化后刷新面板）。
func homeSendFabaoIProp(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, fabaoID uint32) {
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == fabaoID {
			homeSend(a, cfg, fnClientFabaoIProp, fs2server.BuildFabaoIPropValues(&st.FabaoList[i]))
			return
		}
	}
}

// homeFabaoExpOpt 处理 1189：法宝灌注——一次性扣 1 小时灵气、加 1 小时经验。
// 面板（house_fabao_exp_panel）只有经验条，不显示消耗/进度；灌注是即时操作，
// 与 1192 温养（持续 1 小时挂机）是两套。成功回法宝属性 + 灵气刷新。
func homeFabaoExpOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	fabaoID, _ := argInt32(args, 1)
	now := time.Now().Unix()
	st.SettleHome(now)
	if msg := st.HomeFabaoInfuse(uint32(id), uint32(fabaoID)); msg != "" {
		log.Printf("home: uid=%d 灌注失败 building=%d fabao=%d: %s", a.UID, id, fabaoID, msg)
		SendSystemTip(a, cfg, msg)
		return
	}
	log.Printf("home: uid=%d 灌注 building=%d fabao=%d", a.UID, id, fabaoID)
	homeSendFabaoIProp(a, cfg, st, uint32(fabaoID))
	if rules := fs2server.HomeRule(); rules != nil {
		homeSend(a, cfg, fnClientHomeLingqiInfo, []interface{}{
			int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay()),
		})
	}
	SaveAfter(a)
}

// homeFabaoXiulianOpt 处理 1192：开始/切换温养。
func homeFabaoXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	fabaoID, _ := argInt32(args, 1)
	now := time.Now().Unix()
	st.SettleHome(now)
	if msg := st.HomeStartFabaoWarm(uint32(id), uint32(fabaoID), now); msg != "" {
		log.Printf("home: uid=%d 开始温养失败 building=%d fabao=%d: %s", a.UID, id, fabaoID, msg)
		SendSystemTip(a, cfg, msg)
		return
	}
	log.Printf("home: uid=%d 开始温养 building=%d fabao=%d", a.UID, id, fabaoID)
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendFabaoIProp(a, cfg, st, uint32(fabaoID))
	homeSendFabaoXiulianDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homeStopFabaoXiulianOpt 处理 1200：停止温养。
func homeStopFabaoXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	now := time.Now().Unix()
	st.SettleHome(now)
	st.HomeStopFabaoWarm(uint32(id))
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendFabaoXiulianDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homeSendSummonDlg 发送 1174 灵兽训练面板数据（7 值）。
func homeSendSummonDlg(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, buildingID uint32) {
	research, summonID, hourExp, hourLingqi, awardType, growthRate, ok := st.HomeSummonTrainInfo(buildingID)
	if !ok {
		return
	}
	if summonID == 0 && len(st.Summons) > 0 {
		summonID = st.Summons[0].SummonID
	}
	homeSend(a, cfg, fnClientPopSummonDlg, []interface{}{
		int32(buildingID), research, int32(summonID), int32(hourExp),
		int32(hourLingqi), awardType, growthRate,
	})
}

// homeSendSummonProgress 训练结算后刷新灵兽经验：升级走 406 全量，否则 403。
func homeSendSummonProgress(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, summonID uint32, levelUp bool) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID != summonID {
			continue
		}
		if levelUp {
			homeSend(a, cfg, "rpc_client_summon_info", fs2server.BuildSummonInfoValuesWith(st, s))
		} else {
			homeSend(a, cfg, "rpc_client_summon_exp", []interface{}{int32(s.SummonID), int32(s.Exp)})
		}
		return
	}
}

// homeSendSummonQinmi 训练结算后刷新亲密度（418 = id + int32 数组）。
func homeSendSummonQinmi(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, summonID uint32) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID == summonID {
			homeSend(a, cfg, "rpc_client_summon_qinmi_info", []interface{}{
				int32(s.SummonID), []interface{}{int32(s.Qinmi)},
			})
			return
		}
	}
}

// homeSummonXiulianOpt 处理 1202：开始/切换灵兽训练。
func homeSummonXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	summonID, _ := argInt32(args, 1)
	awardType, _ := argInt32(args, 2)
	now := time.Now().Unix()
	st.SettleHome(now)
	if msg := st.HomeStartSummonTrain(uint32(id), uint32(summonID), awardType, now); msg != "" {
		SendSystemTip(a, cfg, msg)
		return
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendSummonProgress(a, cfg, st, uint32(summonID), false)
	homeSendSummonDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homeStopSummonXiulianOpt 处理 1201：停止灵兽训练。
func homeStopSummonXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, _ := argInt32(args, 0)
	now := time.Now().Unix()
	st.SettleHome(now)
	st.HomeStopSummonTrain(uint32(id))
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendSummonDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homePushSettleChanges 把一次结算的变化转成客户端刷新包。
func homePushSettleChanges(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, changes []fs2server.HomeChange, now int64) {
	refreshedYaoPu := false
	for _, ch := range changes {
		switch ch.Kind {
		case fs2server.HomeTaskBuild:
			if b := st.HomeBuildingByID(ch.BuildingID); b != nil {
				homeSend(a, cfg, fnClientDestroyBuilding, []interface{}{int32(b.ID)})
				homeSend(a, cfg, fnClientLayBuilding, []interface{}{
					int32(b.ID), homeLayoutMap(b), b.State, fs2server.HomeConstructName(b.Type),
				})
			}
			// 建筑状态从建造中变为已建成，必须整表刷新 home_data：
			// 只在场景里重建 1180 模型时，已打开的建造进度面板不会关闭，
			// 表现为“加速成功但一直显示正在建造”。
			homeSend(a, cfg, fnClientHomeBuildings, []interface{}{homeBuildingRows(st)})
		case fs2server.HomeTaskResearch:
			homeSend(a, cfg, fnClientHomeDeleteResear, []interface{}{int32(ch.BuildingID), ch.Research})
			homeSend(a, cfg, fnClientHomeScienceInfo, []interface{}{homeLearnedList(st)})
			homeSend(a, cfg, fnClientHomeYaopuInfo, []interface{}{homeCountsValues(st)})
			refreshedYaoPu = true
		case fs2server.HomeTaskBreed:
			if !refreshedYaoPu {
				homeSend(a, cfg, fnClientHomeYaopuInfo, []interface{}{homeCountsValues(st)})
				refreshedYaoPu = true
			}
		case "plant_ripe":
			homeSend(a, cfg, fnClientHomeButtonTips, []interface{}{"灵物成熟"})
		case "fabao_exp", "fabao_stop":
			homeSendFabaoIProp(a, cfg, st, ch.TargetID)
		case "summon_exp":
			homeSendSummonProgress(a, cfg, st, ch.TargetID, ch.LevelUp)
		case "summon_qinmi":
			homeSendSummonQinmi(a, cfg, st, ch.TargetID)
		case "summon_stop":
			homeSendSummonProgress(a, cfg, st, ch.TargetID, false)
		}
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homePushCore(a, cfg, st)
}

func homeCountsValues(st *fs2server.PlayerState) []interface{} {
	b, l, total, cap := st.HomeCounts()
	return []interface{}{b, l, total, cap}
}

// ---- 小工具 ----

func homeMapInt(m map[string]interface{}, key string) int32 {
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case int32:
		return n
	case int64:
		return int32(n)
	case uint32:
		return int32(n)
	case float64:
		return int32(n)
	}
	return 0
}
