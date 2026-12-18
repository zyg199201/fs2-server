package fs2server

// escort_service.go —— 护送任务服务方法。
// 这些方法原先挂在 Server 上；按业务域拆入 EscortService，通过嵌入 *Server 访问运行时。

import (
	"log"
	"math/rand"
)

type EscortService struct {
	*Server
}

// escort 返回护送服务视图（无自有状态，零值 Server 也可安全使用）。
func (s *Server) escort() *EscortService {
	return &EscortService{Server: s}
}

// escortTip 用灵隐的对话框提示（327），不占用系统提示通道。
func (m *EscortService) escortTip(sess *session, msg string) {
	if m.Server == nil || sess == nil || msg == "" {
		return
	}
	m.sendPacket(sess, BuildNPCTalk(32028, "灵隐", "霍心将军", msg))
}

// pushEscortPanel 打开护送面板：等级校验 + 1481 + 1482。
func (m *EscortService) pushEscortPanel(sess *session) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.Level < EscortMinLevel {
		m.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	m.sendPacket(sess, BuildEscortDlgOpen())
	m.escortFlush(sess, st)
}

// escortFlush 发 1482 面板数据。
func (m *EscortService) escortFlush(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	cur, sel, restAdd, free, cnt, total, exps := escortSnapshot(st)
	_ = cur // 经验数组里已含当前档，线上不再单独下发 cur_exp。
	// selIdx 必须是客户端面板索引 1..4：服务端 0..3 与客户端顺序相反。
	m.sendPacket(sess, BuildEscortFlushInfo(total, cnt, free, restAdd, serverToClientEscortIndex(sel), exps))
}

// restoreEscortMission 登录后恢复未完成的护送任务（467 + 482）。
// 只发任务包，不发 1480/1482（面板是点击灵隐时才打开）。
func (m *EscortService) restoreEscortMission(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil || st.EscortTaskID == "" {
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
	m.sendPacket(sess, BuildAddMission(st.EscortTaskID, 0))
	m.sendPacket(sess, BuildTrackDesc(st.EscortTaskID, 0, desc, lines, []TrackTarget{target}))
	// 上线时已经站在目的地：直接弹 474 交任务面板，玩家点「完成」才结算。
	if st.EscortArrived {
		m.sendEscortSubmitPanel(sess, st, desc, place)
	} else if st.SceneID == st.EscortEndScene {
		m.spawnEscortFollower(sess, st)
	}
}

// sendEscortSubmitPanel 发 474 交任务面板：玩家在面板点「完成」后客户端发 489，
// 由 HandleFinishMission 走 completeEscort 结算。
func (m *EscortService) sendEscortSubmitPanel(sess *session, st *PlayerState, desc, place string) {
	if m.Server == nil || sess == nil || st == nil || st.EscortTaskID == "" {
		return
	}
	m.sendPacket(sess, BuildShowQuestPanelContent(474, st.EscortTaskID,
		desc+"，点击完成提交任务。", place, 10001, 0))
}

// HandleEscortAccept 处理 1483：接受护送任务（payload 第一个 int32 是档位索引）。
func (m *EscortService) HandleEscortAccept(sess *session, payload []byte) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	clientIdx := readI32(payload, 4)
	index, ok := clientToServerEscortIndex(clientIdx)
	if !ok {
		m.escortTip(sess, "护送对象不存在。")
		return
	}
	if st.EscortTaskID != "" {
		m.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Level < EscortMinLevel {
		m.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	if escortDailyLeft(st) <= 0 {
		m.escortTip(sess, "今日护送次数已用完，明天再来。")
		return
	}
	t := EscortTargetByIndex(index)
	st.EscortIndex = t.Index
	st.EscortTaskID = t.TaskID
	st.EscortKind = 1
	st.EscortEndScene = t.Scene
	st.EscortArrived = false

	desc, lines, target, _ := escortTrackInfo(st)
	m.sendPacket(sess, BuildAddMission(t.TaskID, 0))
	m.sendPacket(sess, BuildTrackDesc(t.TaskID, 0, desc, lines, []TrackTarget{target}))
	m.sendPacket(sess, BuildEscortDlgClose())
	m.spawnEscortFollower(sess, st)
	escortSave(m.Server, st)
	log.Printf("escort: uid=%d 接受护送 task=%s index=%d scene=%d", st.UID, t.TaskID, t.Index, t.Scene)
}

// HandleEscortRefresh 处理 1486：刷新护送对象。
// 客户端 free_refresh_cnt>0 时传 1（走免费），否则传 0（扣相生石）。
func (m *EscortService) HandleEscortRefresh(sess *session, payload []byte) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	mode := readI32(payload, 4)
	if st.EscortTaskID != "" {
		m.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if mode == 1 {
		if st.EscortFreeRefresh <= 0 {
			m.escortTip(sess, "今日免费刷新已用完，可使用相生石刷新。")
			return
		}
		st.EscortFreeRefresh--
	} else {
		if !m.escortConsumeItem(sess, EscortStoneType, 1) {
			m.escortTip(sess, "相生石不足。")
			return
		}
	}
	st.EscortIndex = escortRandIndex(st.EscortIndex)
	m.escortFlush(sess, st)
	escortSave(m.Server, st)
}

// escortConsumeItem 扣 1 个物品：优先走注入的 handlers.ConsumeItem（同步背包包），
// 测试环境未注入时直接在 BagStacks/Items 上扣，保证单测可构造。
func (m *EscortService) escortConsumeItem(sess *session, cType string, amount uint32) bool {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return false
	}
	st := sess.actor.State
	if m.ItemConsume != nil {
		if err := m.ItemConsume(sess.actor, cType, amount); err != nil {
			log.Printf("escort: uid=%d 扣 %s 失败: %v", st.UID, cType, err)
			return false
		}
		return true
	}
	return escortConsumeItemDirect(st, cType, amount)
}

// HandleEscortCallOrange 处理 1485：扣 2 元宝，把当前对象设为橙色档（index 0）。
func (m *EscortService) HandleEscortCallOrange(sess *session, payload []byte) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.EscortTaskID != "" {
		m.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Yuanbao < EscortOrangeCost {
		m.escortTip(sess, "元宝不足 "+itoaI32(int32(EscortOrangeCost))+"。")
		return
	}
	st.Yuanbao -= EscortOrangeCost
	st.EscortIndex = 0
	m.sendPacket(sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
	m.escortFlush(sess, st)
	escortSave(m.Server, st)
	log.Printf("escort: uid=%d 召唤橙色 -%d 元宝，剩余 %d", st.UID, EscortOrangeCost, st.Yuanbao)
}

// HandleEscortAddRefresh 处理 1484：付费加开次数（本批未开放）。
func (m *EscortService) HandleEscortAddRefresh(sess *session, payload []byte) {
	if m.Server == nil || sess == nil {
		return
	}
	m.escortTip(sess, "增加护送次数暂未开放。")
}

// HandleEscortXgshAccept 处理灵隐菜单「星灵护送」：接 xgshM001，不占每日 2 次额度。
func (m *EscortService) HandleEscortXgshAccept(sess *session) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	NormalizeEscort(st)
	if st.EscortTaskID != "" {
		m.escortTip(sess, "请先完成当前护送任务。")
		return
	}
	if st.Level < EscortMinLevel {
		m.escortTip(sess, "达到 "+itoaI32(int32(EscortMinLevel))+" 级再来找我吧。")
		return
	}
	st.EscortTaskID = EscortXgshTask
	st.EscortKind = 2
	st.EscortEndScene = EscortXgshScene
	st.EscortArrived = false
	desc, lines, target, _ := escortTrackInfo(st)
	m.sendPacket(sess, BuildAddMission(EscortXgshTask, 0))
	m.sendPacket(sess, BuildTrackDesc(EscortXgshTask, 0, desc, lines, []TrackTarget{target}))
	m.spawnEscortFollower(sess, st)
	escortSave(m.Server, st)
	log.Printf("escort: uid=%d 接受星灵护送", st.UID)
}

// EscortOnSceneEntered 由 reenterSceneMsg.Apply 在场景重建完成后调用：
// 只做场景 ID 判定（目的地坐标仅用于客户端追踪/寻路）。
// 到点不直接结算：标记 EscortArrived 并弹 474 交任务面板，玩家点「完成」
// 后客户端发 489，HandleFinishMission 才走 completeEscort 发奖励。
func (m *EscortService) EscortOnSceneEntered(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil {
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
		m.sendPacket(sess, BuildTrackDesc(st.EscortTaskID, 0, desc, lines, []TrackTarget{target}))
		m.spawnEscortFollower(sess, st)
		escortSave(m.Server, st)
		log.Printf("escort: uid=%d 进入目的地 scene=%d，追踪切到目的地坐标 task=%s",
			st.UID, st.SceneID, st.EscortTaskID)
	}
	m.EscortCheckArrive(st, sess)
}

// EscortCheckArrive 在移动落点后判定是否走到目的地坐标附近；
// 到达后弹 474 交任务面板（不直接发奖励）。
func (m *EscortService) EscortCheckArrive(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil || st.EscortTaskID == "" {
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
	m.sendEscortSubmitPanel(sess, st, desc, place)
	escortSave(m.Server, st)
	log.Printf("escort: uid=%d 走到目的地 (%d,%d)，弹交任务面板 task=%s", st.UID, st.PosX, st.PosY, st.EscortTaskID)
}

// spawnEscortFollower 在当前场景生成护送对象实体（玩家形象 + 任务对象名字）。
// 用 pushSceneNPCs 同一套 290/16/82/21 帧，客户端按 NPC 实体渲染。
func (m *EscortService) spawnEscortFollower(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil || st.EscortTaskID == "" {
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
	m.sendPacket(sess, BuildPlayerDetail(id, icon, PlayerDetailVersion, int32(st.Level), name, "", "", 1, 1))
	m.sendPacket(sess, BuildAddNPC(id, icon, name, x, y, "", NpcDirFor(sess, x, y)))
	m.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
	m.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
}

// removeEscortFollower 删除护送对象实体（完成任务/放弃时）。
func (m *EscortService) removeEscortFollower(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	m.sendPacket(sess, buildSceneDelCharPacket(uint32(escortFollowerID(st.UID))))
}

// EscortAfterMove 在移动落点后更新护送对象位置并判定到达：
// 只在目的地场景做（阶段 1 过图后实体随旧场景清掉，进入目的地会重新生成）。
func (m *EscortService) EscortAfterMove(st *PlayerState, sess *session, oldX, oldY int32) {
	if m.Server == nil || st == nil || sess == nil || st.EscortTaskID == "" {
		return
	}
	if st.SceneID != st.EscortEndScene {
		return
	}
	id := escortFollowerID(st.UID)
	m.sendPacket(sess, buildSceneMovePacket(uint32(id), packPos(oldX, oldY), packPos(st.PosX, st.PosY)))
	m.EscortCheckArrive(st, sess)
}

// completeEscort 发完成包、发奖励、清任务、落盘。幂等：
// 任务字段已清（例如 489 与到点自动完成同时触发）时直接返回。
func (m *EscortService) completeEscort(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil || st.EscortTaskID == "" {
		return
	}
	taskID := st.EscortTaskID
	kind := st.EscortKind
	m.sendPacket(sess, BuildFinishMission(taskID))
	m.sendPacket(sess, BuildDelMission(taskID, 1))

	if kind == 2 {
		exp := EscortXgshExp(st)
		if exp > 0 {
			GrantExp(sess, exp)
		}
		gain := uint32(rand.Intn(EscortXgshGainMax-EscortXgshGainMin+1) + EscortXgshGainMin)
		st.Yuanbao += uint64(gain)
		m.sendPacket(sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
		if m.SystemTip != nil {
			m.SystemTip(sess.actor, "护送星灵完成：经验 +"+itoaI32(int32(exp))+"，元宝 +"+itoaI32(int32(gain)))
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
		// 赏金由账本在「做满 act_acount」时统一结算，这里不再手工加，
		// 否则会与 ActivitySettle 重复发两次。
		_, settled := ActivityProgress(st, ActivityEscort, 1)
		st.EscortDone++
		if settled && m.SystemTip != nil {
			m.SystemTip(sess.actor, "今日完成 2 次护送，获得 15 赏金！")
		}
		if m.SystemTip != nil {
			m.SystemTip(sess.actor, "护送完成：经验 +"+itoaI32(int32(exp)))
		}
	}

	m.removeEscortFollower(sess, st)
	st.EscortTaskID = ""
	st.EscortKind = 0
	st.EscortEndScene = 0
	st.EscortInDest = false
	st.EscortArrived = false
	escortSave(m.Server, st)
	log.Printf("escort: uid=%d 完成护送 task=%s kind=%d done=%d liliang_today=%d",
		st.UID, taskID, kind, st.EscortDone, st.LiliangToday)
}
