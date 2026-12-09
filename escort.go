package fs2server

// escort.go —— 灵隐护送玩法的服务端实现（2026-12-09）。
//
// 设计文档：docs/superpowers/specs/2026-12-09-护送玩法-design.md
//
// 分层：
//   - 状态归一/快照：NormalizeEscort、escortSnapshot；
//   - 下行帧：BuildEscortDlgOpen/Close/FlushInfo（手拼，沿用 entergame.go 风格）；
//   - 入口与面板：pushEscortPanel；
//   - C2S：HandleEscortAccept/Refresh/CallOrange/AddRefresh（1483–1486）；
//   - 完成：EscortOnSceneEntered（挂 reenterSceneMsg.Apply）；
//   - 登录恢复：restoreEscortMission（sendEnterGame 第 8 步）。
//
// 注意：完整的 1481/1482/1483–1486 实参语义以真机抓包为准（见设计 §6.2）；
// 本文件先按「6 个标量 + 4 档经验数组」实现，抓包后用最小改动校准。

import (
	"fmt"
	"log"
	"math/rand"
	"strings"
	"time"
)

// escortToday 返回北京时间当天日期（与 activityToday 同口径）。
func escortToday() string {
	return time.Now().In(activityCST).Format("2006-01-02")
}

// NormalizeEscort 归一护送状态：
//   - 跨天清每日次数/免费刷新/未完成任务；今日赏金清零（累计保留）；
//   - 夹紧脏值（索引、次数、免费刷新）。
//
// 跨天清掉未完成任务后不在这里发包：登录 Post 的 restoreEscortMission 只在
// EscortTaskID 非空时重发 467，清空后客户端任务栏自然为空，不需要补 469。
func NormalizeEscort(st *PlayerState) {
	if st == nil {
		return
	}
	today := escortToday()
	if st.EscortDate != today {
		st.EscortDate = today
		st.EscortDone = 0
		st.EscortFreeRefresh = EscortFreeRefreshDefault
		if st.EscortTaskID != "" {
			st.EscortTaskID = ""
			st.EscortKind = 0
			st.EscortEndScene = 0
			st.EscortArrived = false
		}
	}
	if st.EscortIndex < 0 || int(st.EscortIndex) >= len(EscortTargets) {
		st.EscortIndex = 0
	}
	maxDone := EscortDailyMax + st.EscortExtra
	if st.EscortDone < 0 {
		st.EscortDone = 0
	}
	if st.EscortDone > maxDone {
		st.EscortDone = maxDone
	}
	if st.EscortFreeRefresh < 0 {
		st.EscortFreeRefresh = 0
	}
	if st.EscortFreeRefresh > EscortFreeRefreshDefault {
		st.EscortFreeRefresh = EscortFreeRefreshDefault
	}
	if st.EscortTaskID == "" {
		st.EscortKind = 0
		st.EscortEndScene = 0
		st.EscortArrived = false
	}
	if st.LiliangDate != today {
		st.LiliangDate = today
		st.LiliangToday = 0
	}
}

// escortDailyLeft 返回今日剩余可完成的护送次数。
func escortDailyLeft(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	left := EscortDailyMax + st.EscortExtra - st.EscortDone
	if left < 0 {
		return 0
	}
	return left
}

// escortSnapshot 生成 1482 的六个标量 + 四档经验数组。
func escortSnapshot(st *PlayerState) (curExps, selIdx, restAdd, freeRefresh, escortCnt, totalCnt int32, exps []int32) {
	if st == nil {
		return 0, 0, 0, 0, 0, EscortDailyMax, []int32{0, 0, 0, 0}
	}
	exps = make([]int32, len(EscortTargets))
	for i := range EscortTargets {
		exps[i] = int32(EscortExp(st, int32(i)))
	}
	selIdx = st.EscortIndex
	if selIdx < 0 || int(selIdx) >= len(exps) {
		selIdx = 0
	}
	curExps = exps[selIdx]
	restAdd = st.EscortExtra
	freeRefresh = st.EscortFreeRefresh
	escortCnt = escortDailyLeft(st)
	totalCnt = EscortDailyMax + st.EscortExtra
	return
}

// ---- 下行帧（手拼，字段按 rpc.cfg 1480–1482） ----
//
// rpc.cfg 的 arg_count 含一个隐式调用者参数（ArgList[1]，不参与网络字节），
// 线上实际值数 = arg_count-1。1480/1481 的 arg_count 都是 1，因此线上只有 pid，
// 不能再附带 int；1482 的 arg_count=7，线上为 5×int + int[]。

// BuildEscortDlgOpen 构造 pid=1481：打开护送面板（无业务参数）。
func BuildEscortDlgOpen() []byte {
	return u32LE(1481)
}

// BuildEscortDlgClose 构造 pid=1480：关闭护送面板（无业务参数）。
func BuildEscortDlgClose() []byte {
	return u32LE(1480)
}

// BuildEscortFlushInfo 构造 pid=1482：
// [5×i32][u32 经验数组长度][每档 i32]。
//
// 客户端 escort_task_panel.set_panel_info 的实参是：
//
//	total_escort_cnt、escort_cnt、free_refresh_cnt、rest_add_cnt、cur_target_index、cur_exps(数组)
//
// 数组中每一项是四档经验，cur_target_index 是 1-based（1..4，与客户端 task_cfg 顺序一致）。
func BuildEscortFlushInfo(totalCnt, escortCnt, freeRefresh, restAdd, selIdx int32, exps []int32) []byte {
	p := u32LE(1482)
	for _, v := range []int32{totalCnt, escortCnt, freeRefresh, restAdd, selIdx} {
		p = append(p, i32LE(v)...)
	}
	p = append(p, u32LE(uint32(len(exps)))...)
	for _, v := range exps {
		p = append(p, i32LE(v)...)
	}
	return p
}

// escortTip 用灵隐的对话框提示（327），不占用系统提示通道。
func (s *Server) escortTip(sess *session, msg string) {
	if s == nil || sess == nil || msg == "" {
		return
	}
	s.sendPacket(sess, BuildNPCTalk(32028, "灵隐", "霍心将军", msg))
}

// escortSave 落盘（Cfg 缺失的测试环境跳过）。
func escortSave(s *Server, st *PlayerState) {
	if s == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" || st == nil {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("escort: uid=%d 落盘失败: %v", st.UID, err)
	}
}

// pushEscortPanel 打开护送面板：等级校验 + 1481 + 1482。
func (s *Server) pushEscortPanel(sess *session) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.Level < EscortMinLevel {
		s.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	s.sendPacket(sess, BuildEscortDlgOpen())
	s.escortFlush(sess, st)
}

// escortFlush 发 1482 面板数据。
func (s *Server) escortFlush(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
		return
	}
	cur, sel, restAdd, free, cnt, total, exps := escortSnapshot(st)
	_ = cur // 经验数组里已含当前档，线上不再单独下发 cur_exp。
	// selIdx 必须是客户端面板索引 1..4：服务端 0..3 与客户端顺序相反。
	s.sendPacket(sess, BuildEscortFlushInfo(total, cnt, free, restAdd, serverToClientEscortIndex(sel), exps))
}

// restoreEscortMission 登录后恢复未完成的护送任务（467 + 482）。
// 只发任务包，不发 1480/1482（面板是点击灵隐时才打开）。
func (s *Server) restoreEscortMission(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || st.EscortTaskID == "" {
		return
	}
	desc, lines, target, place := escortTrackInfo(st)
	if place == "" {
		// 存档里的任务 ID 不在四档表里（旧档/脏值）：清掉，避免客户端
		// 收到一个本地任务表里不存在的 ID。
		st.EscortTaskID = ""
		st.EscortKind = 0
		st.EscortEndScene = 0
		st.EscortArrived = false
		return
	}
	s.sendPacket(sess, BuildAddMission(st.EscortTaskID, 0))
	s.sendPacket(sess, BuildTrackDesc(st.EscortTaskID, 0, desc, lines, []TrackTarget{target}))
	// 上线时已经站在目的地：直接弹 474 交任务面板，玩家点「完成」才结算。
	if st.EscortArrived {
		s.sendEscortSubmitPanel(sess, st, desc, place)
	} else if st.SceneID == st.EscortEndScene {
		s.spawnEscortFollower(sess, st)
	}
}

// escortDestLink 生成任务追踪里的可点击坐标：
// 客户端任务追踪用 to_rich_list 渲染，`#c(LookNpc,npc_id,scene,x,y,task_id)`
// 是标准富文本对象，点击时 task_on_click_event 取 scene/x/y 做跨场景寻路。
// 格式照抄官方任务表 data/info/mission/cg_chiyou.lua 的写法：
//
//	前往#cffdc6400#c(LookNpc,0,1009,191,121,cg_chiyouM001)黄花山(191,121)#c()#n
//
// 结尾必须是 `#c()#n`：`#c()` 闭合链接对象，`#n` 复位 `#cffdc6400` 的颜色。
// 少写 `#n` 会让追踪栏该行后面的文字继承高亮色。
func escortDestLink(taskID string, scene, x, y int32, place string) string {
	return fmt.Sprintf("#cffdc6400#c(LookNpc,0,%d,%d,%d,%s)%s（%d,%d）#c()#n",
		scene, x, y, taskID, place, x, y)
}

// escortTrackInfo 生成 482 的追踪文案与可点击目标：
// 文案写清目的地场景名与坐标，target 带 scene/x/y，客户端任务追踪可点击寻路。
func escortTrackInfo(st *PlayerState) (desc string, lines []string, target TrackTarget, place string) {
	if st == nil {
		return "", nil, TrackTarget{}, ""
	}
	if st.EscortKind == 2 {
		if st.SceneID != EscortXgshScene {
			// 阶段 1：还没到黄花山，先指向当前场景的入口传送点（同场景走路，不瞬移）。
			sx, sy, sname := escortTravelPoint(st, EscortXgshScene)
			place = sname
			desc = fmt.Sprintf("先走到%s，过图到%s", sname, EscortXgshName)
			lines = []string{
				"先走到" + escortDestLink(EscortXgshTask, st.SceneID, sx, sy, sname) + "，过图到" + EscortXgshName,
				"过图后任务追踪会自动更新",
			}
			target = TrackTarget{st.SceneID, sx, sy, sname}
			return
		}
		// 阶段 2：已在黄花山，指向传送门坐标，走到附近才弹交任务面板。
		place = EscortXgshName
		desc = fmt.Sprintf("将星灵护送至%s（%d,%d）", place, EscortXgshX, EscortXgshY)
		lines = []string{
			"走到" + escortDestLink(EscortXgshTask, EscortXgshScene, EscortXgshX, EscortXgshY, place) + "附近，弹出交任务面板",
			"点击目的地坐标可自动寻路",
		}
		target = TrackTarget{EscortXgshScene, EscortXgshX, EscortXgshY,
			fmt.Sprintf("%s（%d,%d）", place, EscortXgshX, EscortXgshY)}
		return
	}
	t, ok := EscortTargetByTask(st.EscortTaskID)
	if !ok {
		return "", nil, TrackTarget{}, ""
	}
	if st.SceneID != t.Scene {
		// 阶段 1：先走到当前场景里通往目的地的传送入口，走过去自动过图。
		sx, sy, sname := escortTravelPoint(st, t.Scene)
		place = sname
		desc = fmt.Sprintf("先走到%s，过图到%s", sname, t.SceneName)
		lines = []string{
			"先走到" + escortDestLink(st.EscortTaskID, st.SceneID, sx, sy, sname) + "，过图到" + t.SceneName,
			"过图后任务追踪会自动更新",
		}
		target = TrackTarget{st.SceneID, sx, sy, sname}
		return
	}
	// 阶段 2：已在目的地场景，指向目的地坐标；走到附近才弹交任务面板。
	place = t.SceneName
	desc = fmt.Sprintf("将「%s」护送至%s（%d,%d）", t.Name, place, t.X, t.Y)
	lines = []string{
		"走到" + escortDestLink(st.EscortTaskID, t.Scene, t.X, t.Y, place) + "附近，弹出交任务面板",
		"点击目的地坐标可自动寻路",
	}
	target = TrackTarget{t.Scene, t.X, t.Y, fmt.Sprintf("%s（%d,%d）", place, t.X, t.Y)}
	return
}

// escortTravelPoint 返回当前阶段应指向的「同场景入口」：
// 玩家不在目的地时，先走到本地图通往目的地的传送点（客户端自己过图），
// 避免点一下任务追踪就被跨场景瞬移。
func escortTravelPoint(st *PlayerState, destScene int32) (int32, int32, string) {
	if st == nil {
		return 0, 0, ""
	}
	if st.SceneID == 1002 {
		switch destScene {
		case 1007:
			return 682, 16, "首阳山入口"
		case 1009:
			return 8, 31, "黄花山入口"
		case 1011:
			return 320, 397, "崇城入口"
		case 1001:
			return 142, 21, "安阳车夫"
		}
	}
	// 其它场景：找本图车夫/传送 NPC，让玩家走到入口再过图。
	for _, n := range NPCsInScene(st.SceneID) {
		if strings.Contains(n.Name, "车夫") || strings.Contains(n.Title, "传送") {
			return n.X, n.Y, n.Name
		}
	}
	return st.PosX, st.PosY, "当前位置"
}

// sendEscortSubmitPanel 发 474 交任务面板：玩家在面板点「完成」后客户端发 489，
// 由 HandleFinishMission 走 completeEscort 结算。
func (s *Server) sendEscortSubmitPanel(sess *session, st *PlayerState, desc, place string) {
	if s == nil || sess == nil || st == nil || st.EscortTaskID == "" {
		return
	}
	s.sendPacket(sess, BuildShowQuestPanelContent(474, st.EscortTaskID,
		desc+"，点击完成提交任务。", place, 10001, 0))
}

// ---- C2S：1483–1486 ----

// HandleEscortAccept 处理 1483：接受护送任务（payload 第一个 int32 是档位索引）。
func (s *Server) HandleEscortAccept(sess *session, payload []byte) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	clientIdx := readI32(payload, 4)
	index, ok := clientToServerEscortIndex(clientIdx)
	if !ok {
		s.escortTip(sess, "护送对象不存在。")
		return
	}
	if st.EscortTaskID != "" {
		s.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Level < EscortMinLevel {
		s.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	if escortDailyLeft(st) <= 0 {
		s.escortTip(sess, "今日护送次数已用完，明天再来。")
		return
	}
	t := EscortTargetByIndex(index)
	st.EscortIndex = t.Index
	st.EscortTaskID = t.TaskID
	st.EscortKind = 1
	st.EscortEndScene = t.Scene
	st.EscortArrived = false

	desc, lines, target, _ := escortTrackInfo(st)
	s.sendPacket(sess, BuildAddMission(t.TaskID, 0))
	s.sendPacket(sess, BuildTrackDesc(t.TaskID, 0, desc, lines, []TrackTarget{target}))
	s.sendPacket(sess, BuildEscortDlgClose())
	s.spawnEscortFollower(sess, st)
	escortSave(s, st)
	log.Printf("escort: uid=%d 接受护送 task=%s index=%d scene=%d", st.UID, t.TaskID, t.Index, t.Scene)
}

// HandleEscortRefresh 处理 1486：刷新护送对象。
// 客户端 free_refresh_cnt>0 时传 1（走免费），否则传 0（扣相生石）。
func (s *Server) HandleEscortRefresh(sess *session, payload []byte) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	mode := readI32(payload, 4)
	if st.EscortTaskID != "" {
		s.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if mode == 1 {
		if st.EscortFreeRefresh <= 0 {
			s.escortTip(sess, "今日免费刷新已用完，可使用相生石刷新。")
			return
		}
		st.EscortFreeRefresh--
	} else {
		if !s.escortConsumeItem(sess, EscortStoneType, 1) {
			s.escortTip(sess, "相生石不足。")
			return
		}
	}
	st.EscortIndex = escortRandIndex(st.EscortIndex)
	s.escortFlush(sess, st)
	escortSave(s, st)
}

// escortRandIndex 随机一个与旧值不同的档位（0..3）。
func escortRandIndex(old int32) int32 {
	n := int32(len(EscortTargets))
	if n <= 1 {
		return 0
	}
	v := int32(rand.Intn(int(n)))
	if v == old {
		v = (v + 1) % n
	}
	return v
}

// escortConsumeItem 扣 1 个物品：优先走注入的 handlers.ConsumeItem（同步背包包），
// 测试环境未注入时直接在 BagStacks/Items 上扣，保证单测可构造。
func (s *Server) escortConsumeItem(sess *session, cType string, amount uint32) bool {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return false
	}
	st := sess.actor.State
	if s.ItemConsume != nil {
		if err := s.ItemConsume(sess.actor, cType, amount); err != nil {
			log.Printf("escort: uid=%d 扣 %s 失败: %v", st.UID, cType, err)
			return false
		}
		return true
	}
	return escortConsumeItemDirect(st, cType, amount)
}

// escortConsumeItemDirect 是测试/无注入时的最小扣物实现：先扣 BagStacks，
// 不够再看兼容字段 Items。生产环境不会走这里（ItemConsume 已在 main 注入）。
func escortConsumeItemDirect(st *PlayerState, cType string, amount uint32) bool {
	if st == nil || amount == 0 {
		return false
	}
	var have uint32
	for _, stack := range st.BagStacks {
		if stack.CType == cType {
			have += stack.Amount
		}
	}
	if have == 0 && st.Items != nil {
		have = st.Items[cType]
	}
	if have < amount {
		return false
	}
	remaining := amount
	for i := range st.BagStacks {
		if remaining == 0 {
			break
		}
		if st.BagStacks[i].CType != cType || st.BagStacks[i].Amount == 0 {
			continue
		}
		take := st.BagStacks[i].Amount
		if take > remaining {
			take = remaining
		}
		st.BagStacks[i].Amount -= take
		remaining -= take
	}
	if remaining > 0 && st.Items != nil {
		st.Items[cType] -= remaining
		if st.Items[cType] == 0 {
			delete(st.Items, cType)
		}
	}
	st.SyncItemTotals()
	return true
}

// HandleEscortCallOrange 处理 1485：扣 2 元宝，把当前对象设为橙色档（index 0）。
func (s *Server) HandleEscortCallOrange(sess *session, payload []byte) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.EscortTaskID != "" {
		s.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Yuanbao < EscortOrangeCost {
		s.escortTip(sess, "元宝不足 "+itoaI32(int32(EscortOrangeCost))+"。")
		return
	}
	st.Yuanbao -= EscortOrangeCost
	st.EscortIndex = 0
	s.sendPacket(sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
	s.escortFlush(sess, st)
	escortSave(s, st)
	log.Printf("escort: uid=%d 召唤橙色 -%d 元宝，剩余 %d", st.UID, EscortOrangeCost, st.Yuanbao)
}

// HandleEscortAddRefresh 处理 1484：付费加开次数（本批未开放）。
func (s *Server) HandleEscortAddRefresh(sess *session, payload []byte) {
	if s == nil || sess == nil {
		return
	}
	s.escortTip(sess, "增加护送次数暂未开放。")
}

// HandleEscortXgshAccept 处理灵隐菜单「星灵护送」：接 xgshM001，不占每日 2 次额度。
func (s *Server) HandleEscortXgshAccept(sess *session) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.EscortTaskID != "" {
		s.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Level < EscortMinLevel {
		s.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	st.EscortTaskID = EscortXgshTask
	st.EscortKind = 2
	st.EscortEndScene = EscortXgshScene
	st.EscortArrived = false
	desc, lines, target, _ := escortTrackInfo(st)
	s.sendPacket(sess, BuildAddMission(EscortXgshTask, 0))
	s.sendPacket(sess, BuildTrackDesc(EscortXgshTask, 0, desc, lines, []TrackTarget{target}))
	s.spawnEscortFollower(sess, st)
	escortSave(s, st)
	log.Printf("escort: uid=%d 接受星灵护送", st.UID)
}

// ---- 完成判定 ----

// EscortOnSceneEntered 由 reenterSceneMsg.Apply 在场景重建完成后调用：
// 只做场景 ID 判定（目的地坐标仅用于客户端追踪/寻路）。
// 到点不直接结算：标记 EscortArrived 并弹 474 交任务面板，玩家点「完成」
// 后客户端发 489，HandleFinishMission 才走 completeEscort 发奖励。
func (s *Server) EscortOnSceneEntered(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil {
		return
	}
	NormalizeEscort(st)
	if st.EscortTaskID == "" {
		return
	}
	if st.SceneID != st.EscortEndScene {
		// 离开目的地场景：回到阶段 1（先走入口），下次进来重新切追踪。
		st.EscortInDest = false
		return
	}
	if !st.EscortInDest {
		// 刚进入目的地场景：把追踪从「走到入口」切成「目的地的坐标」，
		// 玩家继续在本图走路过去；并生成护送对象实体跟在身后。
		st.EscortInDest = true
		desc, lines, target, _ := escortTrackInfo(st)
		s.sendPacket(sess, BuildTrackDesc(st.EscortTaskID, 0, desc, lines, []TrackTarget{target}))
		s.spawnEscortFollower(sess, st)
		escortSave(s, st)
		log.Printf("escort: uid=%d 进入目的地 scene=%d，追踪切到目的地坐标 task=%s",
			st.UID, st.SceneID, st.EscortTaskID)
	}
	s.EscortCheckArrive(st, sess)
}

// escortArriveRadius 走到目的地坐标的这个半径内就算到达（格）。
// 客户端传送/寻路落点通常有 1-2 格误差，给 5 格容差。
const escortArriveRadius int32 = 5

// escortDestinationPoint 返回当前护送任务的最终坐标。
func escortDestinationPoint(st *PlayerState) (int32, int32) {
	if st == nil {
		return 0, 0
	}
	if st.EscortKind == 2 {
		return EscortXgshX, EscortXgshY
	}
	if t, ok := EscortTargetByTask(st.EscortTaskID); ok {
		return t.X, t.Y
	}
	return st.PosX, st.PosY
}

// EscortCheckArrive 在移动落点后判定是否走到目的地坐标附近；
// 到达后弹 474 交任务面板（不直接发奖励）。
func (s *Server) EscortCheckArrive(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil || st.EscortTaskID == "" {
		return
	}
	if st.EscortArrived || st.SceneID != st.EscortEndScene {
		return
	}
	tx, ty := escortDestinationPoint(st)
	if absI32(st.PosX-tx) > escortArriveRadius || absI32(st.PosY-ty) > escortArriveRadius {
		return
	}
	st.EscortArrived = true
	desc, _, _, place := escortTrackInfo(st)
	s.sendEscortSubmitPanel(sess, st, desc, place)
	escortSave(s, st)
	log.Printf("escort: uid=%d 走到目的地 (%d,%d)，弹交任务面板 task=%s", st.UID, st.PosX, st.PosY, st.EscortTaskID)
}

// ---- 护送对象实体（跟在玩家身后） ----

// escortFollowerBaseID 避开普通 NPC 与斩妖怪 299999；按 uid 偏移保证多人不串。
const escortFollowerBaseID int32 = 300000

func escortFollowerID(uid uint32) int32 { return escortFollowerBaseID + int32(uid) }

func escortFollowerIcon(st *PlayerState) int32 {
	if st == nil {
		return 10001
	}
	if st.EscortKind == 2 {
		// 星灵没有独立 char_id，用青鸟族外观做占位。
		return 21009
	}
	if t, ok := EscortTargetByTask(st.EscortTaskID); ok && t.CharID != 0 {
		return t.CharID
	}
	return 10001
}

func escortObjectName(st *PlayerState) string {
	if st == nil {
		return ""
	}
	if st.EscortKind == 2 {
		return "星灵"
	}
	if t, ok := EscortTargetByTask(st.EscortTaskID); ok {
		return t.Name
	}
	return ""
}

// spawnEscortFollower 在当前场景生成护送对象实体（玩家形象 + 任务对象名字）。
// 用 pushSceneNPCs 同一套 290/16/82/21 帧，客户端按 NPC 实体渲染。
func (s *Server) spawnEscortFollower(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || st.EscortTaskID == "" {
		return
	}
	name := escortObjectName(st)
	if name == "" {
		return
	}
	icon := escortFollowerIcon(st)
	id := escortFollowerID(st.UID)
	x, y := st.PosX, st.PosY
	if x > 0 {
		x-- // 站在玩家身后一格（不知道朝向，用 -1 足够看出跟随）
	}
	s.sendPacket(sess, BuildPlayerDetail(id, icon, PlayerDetailVersion, int32(st.Level), name, "", "", 1, 1))
	s.sendPacket(sess, BuildAddNPC(id, icon, name, x, y, ""))
	s.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
	s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
}

// removeEscortFollower 删除护送对象实体（完成任务/放弃时）。
func (s *Server) removeEscortFollower(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
		return
	}
	s.sendPacket(sess, buildSceneDelCharPacket(uint32(escortFollowerID(st.UID))))
}

// EscortAfterMove 在移动落点后更新护送对象位置并判定到达：
// 只在目的地场景做（阶段 1 过图后实体随旧场景清掉，进入目的地会重新生成）。
func (s *Server) EscortAfterMove(st *PlayerState, sess *session, oldX, oldY int32) {
	if s == nil || st == nil || sess == nil || st.EscortTaskID == "" {
		return
	}
	if st.SceneID != st.EscortEndScene {
		return
	}
	id := escortFollowerID(st.UID)
	s.sendPacket(sess, buildSceneMovePacket(uint32(id), packPos(oldX, oldY), packPos(st.PosX, st.PosY)))
	s.EscortCheckArrive(st, sess)
}

// completeEscort 发完成包、发奖励、清任务、落盘。幂等：
// 任务字段已清（例如 489 与到点自动完成同时触发）时直接返回。
func (s *Server) completeEscort(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil || st.EscortTaskID == "" {
		return
	}
	taskID := st.EscortTaskID
	kind := st.EscortKind
	s.sendPacket(sess, BuildFinishMission(taskID))
	s.sendPacket(sess, BuildDelMission(taskID, 1))

	if kind == 2 {
		exp := EscortXgshExp(st)
		if exp > 0 {
			GrantExp(sess, exp)
		}
		gain := uint32(rand.Intn(EscortXgshGainMax-EscortXgshGainMin+1) + EscortXgshGainMin)
		st.Yuanbao += uint64(gain)
		s.sendPacket(sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
		if s.SystemTip != nil {
			s.SystemTip(sess.actor, "护送星灵完成：经验 +"+itoaI32(int32(exp))+"，元宝 +"+itoaI32(int32(gain)))
		}
	} else {
		exp := uint32(0)
		if t, ok := EscortTargetByTask(taskID); ok {
			exp = EscortExp(st, t.Index)
		}
		if exp > 0 {
			GrantExp(sess, exp)
		}
		// 活动面板 897/882 的计数（与玩家侧 EscortDone 同一口径，镜像写入）。
		AddActivityDaily(st, ActivityEscort, 1)
		st.EscortDone++
		if st.EscortDone == EscortDailyMax && st.EscortExtra == 0 {
			st.LiliangToday += EscortLiliangPerDay
			st.LiliangTotal += EscortLiliangPerDay
			if s.SystemTip != nil {
				s.SystemTip(sess.actor, "今日完成 2 次护送，获得 15 赏金！")
			}
		}
		if s.SystemTip != nil {
			s.SystemTip(sess.actor, "护送完成：经验 +"+itoaI32(int32(exp)))
		}
	}

	s.removeEscortFollower(sess, st)
	st.EscortTaskID = ""
	st.EscortKind = 0
	st.EscortEndScene = 0
	st.EscortInDest = false
	st.EscortArrived = false
	escortSave(s, st)
	log.Printf("escort: uid=%d 完成护送 task=%s kind=%d done=%d liliang_today=%d",
		st.UID, taskID, kind, st.EscortDone, st.LiliangToday)
}
