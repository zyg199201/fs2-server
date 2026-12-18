package handlers

// shajie_stage_handlers.go —— 舞台实体动作与处理器注册（由 shajie_stage.go 拆分，仅文件组织调整，语义不变）。

import (
	proto "fs2server/internal/protocol"
	"log"
	"time"

	"fs2server"
)

// OnStageEntityAction 是副本内动态实体的菜单动作入口（talk/fight/kill/drive/teleport）。
// 返回 false 时 NPC 菜单给拒绝话术。
func (f *ShajieFlow) OnStageEntityAction(uid uint32, entityID int32, action string) bool {
	if f == nil || f.Flow == nil || entityID == 0 {
		return false
	}
	node, copyName, ok := f.currentNode(uid)
	if !ok {
		return false
	}
	// reach 节点只为传送阵开放菜单（通路实体）；boss 节点挂的是动态 BOSS 实体
	// （真机 2026-12-05：客户端不渲染副本静态 NPC，改为动态实体后必须可点开战）。
	switch node.Kind {
	case fs2server.ShajieNodeInteractAll, fs2server.ShajieNodeReach, fs2server.ShajieNodeBoss:
	case fs2server.ShajieNodeItemUse:
		// item_use 节点的实体按人派生，不能用节点内下标反查。
		return f.OnItemUseEntityAction(uid, entityID)
	default:
		return false
	}
	ent, _, ok := f.entityByID(node, f.stageSceneOf(copyName), entityID)
	if !ok {
		return false
	}
	if action != "" && action != ent.Action {
		return false
	}
	if f.entityCleared(f.stageKeyOf(uid), node.Quest, ent.Key) {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	// 实体要求的道具（冰冻岐山：火符救百姓 / 水符冻商兵）。持有即放行，
	// 不扣数量——任务道具 iMaxAmount=1，扣了就做不完 8+4。
	if ent.Tool != "" && !f.hasItem(uid, ent.Tool) {
		return false
	}
	// BOSS 节点的动态实体必须走 StartBossFight（FinishRun 逐关结算 + 掉落 +
	// step 推进），不能走普通实体战（startEntityFight 只清实体、不结算）。
	if node.Kind == fs2server.ShajieNodeBoss && ent.Action == fs2server.ShajieEntityFight {
		boss := ent.Enemy
		if boss == "" {
			boss = ent.Name
		}
		return f.StartBossFight(uid, boss)
	}
	// 驱赶官兵必须先乔装（§5.5）；未乔装一律拒绝，让玩家先完成乔装步骤。
	if ent.Action == fs2server.ShajieEntityDrive && !f.isDisguised(uid) {
		return false
	}
	// 点击「乔装」实体：套用节点变身，不消耗实体（白眼娘留在原地可反复点）。
	if ent.ApplyDisguise {
		f.applyDisguise(uid, node.Disguise)
		return true
	}
	switch ent.Action {
	case fs2server.ShajieEntityTalk, fs2server.ShajieEntityKill, fs2server.ShajieEntityDrive:
		f.clearEntity(uid, node, ent, entityID)
		return true
	case fs2server.ShajieEntityFight:
		return f.startEntityFight(uid, copyName, node, ent, entityID)
	case fs2server.ShajieEntityTeleport:
		return f.teleportEntity(uid, copyName, ent)
	}
	return false
}

// hasItem 判断玩家背包里是否持有指定道具（只看数量，不扣）。
func (f *ShajieFlow) hasItem(uid uint32, item string) bool {
	if f == nil || item == "" {
		return true
	}
	a := f.actorOf(uid)
	return a != nil && a.State != nil && a.State.Items[item] > 0
}

// teleportEntity 把玩家送到副本内传送阵的落点（午门法场 M003 放行后「登上城楼」）。
//
// 【为什么不走 clearEntity】传送阵是**通路**而非完成条件：实体处理掉就等于
// 节点完成，会把 M004「潜入城楼」的 reach 判定直接跳过。传送后玩家落在
// 城楼上，OnStageMove 的 37/498 落点判定会自动捕获并完成 M004。
//
// 【为什么用 EnterScene 而不是 30 move】同场景换位必须让客户端重建场景实体
// 缓存（scene:clear），否则玩家模型会留在原地；npcs.go 的 teleport 分支
// （BuildEnterScene + saveCoord）已是验证过的同场景传送路径。
//
// 落点坐标由数据 teleport_to 给出，启动期已校验存在且不越界。
func (f *ShajieFlow) teleportEntity(uid uint32, copyName string, ent fs2server.ShajieFlowEntity) bool {
	if f == nil || f.EnterScene == nil || ent.TeleportTo == nil {
		return false
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return false
	}
	log.Printf("shajie_stage: 传送阵 uid=%d copy=%q entity=%s 落点=(%d,%d)",
		uid, copyName, ent.Key, ent.TeleportTo.X, ent.TeleportTo.Y)
	if !f.EnterScene(uid, scene, ent.TeleportTo.X, ent.TeleportTo.Y) {
		return false
	}
	// 传送阵可反复使用（玩家可能在城楼上折返），因此不标记 cleared。
	return true
}

// fightPanelDesc 取某场编成的战斗内任务面板模板（649，支持 {p}/{k}）。
// 取不到（无该场编成 / 未配 panel_desc）返回空串，战斗引擎据此不刷面板。
//
// 抽出来是为了三个开战入口共用：boss 节点（StartBossFight）、实体节点
// （startEntityFight）、幻化超时侍卫（startItemUseHostileFight）。漏传的
// 后果是数据里写了 panel_desc 却只在某一场生效。
func fightPanelDesc(flow *fs2server.ShajieFlowDataFile, copyName, quest string) string {
	if flow == nil || quest == "" {
		return ""
	}
	if fx, ok := flow.Fight(copyName, quest); ok {
		return fx.PanelDesc
	}
	return ""
}

// startEntityFight 开一场实体战斗（胜利才算处理掉该实体）。
// 队伍局互斥（真机 2026-12-05 教训）：任一成员在战斗中/有未结算阶段战斗时拒绝，
// 防止「战斗还没结束又触发战斗」。
func (f *ShajieFlow) startEntityFight(uid uint32, copyName string, node fs2server.ShajieFlowNode, ent fs2server.ShajieFlowEntity, entityID int32) bool {
	if f.StartFight == nil {
		return false
	}
	key := f.stageKeyOf(uid)
	if f.stageFightBusy(key) {
		return false
	}
	uids := f.partyParticipants(uid)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	f.mu.Lock()
	if f.stageFight == nil {
		f.stageFight = map[uint32]stagePendingFight{}
	}
	f.stageFight[uid] = stagePendingFight{
		copyName: copyName, quest: node.Quest, kind: stageFightEntity,
		entityKey: ent.Key, entityID: entityID,
	}
	f.mu.Unlock()
	// 编成优先级（数据驱动，Go 侧不写死怪物）：
	//   1. 节点级编成（fights[].quest = 当前任务 id，如 M003 的两名守城官兵）；
	//   2. 实体级编成（fights[].quest = 实体的 enemy 显示名）；
	//   3. 通用模板兜底（老行为，仅替换首只敌人的显示名）。
	difficulty := f.currentDifficulty(uid)
	fightQuest := node.Quest
	enemies, ok := fs2server.BuildShajieFightEnemiesForParty(f.Flow, copyName, fightQuest, difficulty, len(parts))
	if !ok {
		fightQuest = ent.Enemy
		enemies, ok = fs2server.BuildShajieFightEnemiesForParty(f.Flow, copyName, fightQuest, difficulty, len(parts))
	}
	if !ok {
		enemies = fs2server.BuildShajieEnemies(copyName, ent.Enemy)
	}
	// 智取守卫（官方 2011-05 玩法口径）：节点配了 defend_win_turns 时传给战斗
	// 引擎——全队主动防御连续该回合数守卫放行。
	//
	// 阶段/面板必须与**实际用的那份编成**同 key：节点级编成缺失时会退到实体名
	// 编成，若这里仍按 node.Quest 取，阶段与 panel_desc 会对上一份不存在的编成。
	winMode, phases := fs2server.BuildShajieFightOptions(f.Flow, copyName, fightQuest, difficulty)
	f.StartFight(uid, parts, enemies, fs2server.FightOpts{
		AllDefendWin: node.DefendWinTurns, WinMode: winMode, Phases: phases,
		PanelDesc:   fightPanelDesc(f.Flow, copyName, fightQuest),
		ArrowDamage: fs2server.BuildShajieArrowDamage(f.Flow, copyName, fightQuest),
	})
	// 站位号（order）必须与客户端战斗格一致，否则玩家技能会「目标寻址失败」打空
	// （真机 2026-12-05：M003 写成 8/12 → 客户端点第一个目标发 order=13 → 打空判负）。
	orders := make([]int32, 0, len(enemies))
	for _, e := range enemies {
		orders = append(orders, e.Order)
	}
	log.Printf("shajie_stage: 实体开战 uid=%d copy=%q quest=%s entity=%s defendWin=%d 敌方order=%v",
		uid, copyName, node.Quest, ent.Key, node.DefendWinTurns, orders)
	return true
}

// FinishStageFight 结算一场实体战斗：返回 true 表示这次战斗归阶段引擎管
// （调用方不要再走副本 BOSS 结算）。失败不推进节点，实体保留可重试。
func (f *ShajieFlow) FinishStageFight(uid uint32, win bool) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	p, ok := f.stageFight[uid]
	delete(f.stageFight, uid)
	f.mu.Unlock()
	if !ok {
		return false
	}
	if p.kind == stageFightPatrol {
		f.finishPatrolFight(uid, p, win)
		return true
	}
	if p.kind == stageFightGuard {
		f.finishGuardFight(uid, p, win)
		return true
	}
	if p.kind == stageFightItemUse {
		f.finishItemUseHostileFight(uid, p, win)
		return true
	}
	if !win {
		return true
	}
	node, _, ok := f.currentNode(uid)
	if !ok || node.Quest != p.quest {
		return true
	}
	ent, _, ok := node.EntityByKey(p.entityKey)
	if !ok {
		return true
	}
	f.clearEntity(uid, node, ent, p.entityID)
	return true
}

// finishGuardFight 结算守卫战（守卫倒计时超时触发）：
//   - 胜利：剩余守卫全部视为被清除（逐个 clearEntity → 全清自动 completeNode
//     推进节点，倒计时已在触发时撤销）；
//   - 失败：守卫不消失（玩家重新乔装驱赶或再战），倒计时按节点配置重启。
func (f *ShajieFlow) finishGuardFight(uid uint32, p stagePendingFight, win bool) {
	node, copyName, ok := f.currentNode(uid)
	if !ok || node.Quest != p.quest {
		return
	}
	if !win {
		f.armGuard(uid, node, copyName)
		log.Printf("shajie_stage: 守卫战失败 uid=%d quest=%s，倒计时重启", uid, node.Quest)
		return
	}
	scene := f.stageSceneOf(copyName)
	for _, ent := range node.Entities {
		if ent.Action != fs2server.ShajieEntityDrive {
			continue
		}
		if f.entityCleared(f.stageKeyOf(uid), node.Quest, ent.Key) {
			continue
		}
		_, idx, ok := node.EntityByKey(ent.Key)
		if !ok {
			continue
		}
		f.clearEntity(uid, node, ent, fs2server.ShajieStageEntityID(scene, idx))
	}
	log.Printf("shajie_stage: 守卫战胜利 uid=%d quest=%s，剩余守卫全部清除", uid, node.Quest)
}

// OnStageKillNPC 处理 307 rpc_server_do_kill_npc（ALT+A 攻击指令）：
// 对当前节点的 kill / drive 实体与修狗工匠生效，其它实体一律忽略。
func (f *ShajieFlow) OnStageKillNPC(uid uint32, npcID int32) bool {
	if f == nil || f.Flow == nil || npcID == 0 {
		return false
	}
	node, copyName, ok := f.currentNode(uid)
	if !ok {
		return false
	}
	scene := f.stageSceneOf(copyName)
	// item_use 节点：有形修复者（玲珑塔裂隙萤火）可 ALT+A 一击秒杀。
	if node.Kind == fs2server.ShajieNodeItemUse {
		return f.killItemUseRepairer(uid, node, copyName, npcID)
	}
	if node.Kind != fs2server.ShajieNodeInteractAll {
		return false
	}
	// 工匠：即死判定并计数（§5.4）。
	if f.killRepairer(uid, node, copyName, npcID) {
		return true
	}
	ent, _, ok := f.entityByID(node, scene, npcID)
	if !ok {
		return false
	}
	if f.entityCleared(f.stageKeyOf(uid), node.Quest, ent.Key) {
		return false
	}
	// ALT+A 攻击指令打 fight 实体（线人/守城官兵）：与点击菜单「挑战」等效
	// （设计方案 §5.1 明确两种交互都可用）。战斗中拒绝，防重复开战。
	if ent.Action == fs2server.ShajieEntityFight {
		if f.IsInBattle != nil && f.IsInBattle(uid) {
			return false
		}
		return f.startEntityFight(uid, copyName, node, ent, npcID)
	}
	if ent.Action != fs2server.ShajieEntityKill && ent.Action != fs2server.ShajieEntityDrive {
		return false
	}
	if ent.Action == fs2server.ShajieEntityDrive && !f.isDisguised(uid) {
		return false
	}
	f.clearEntity(uid, node, ent, npcID)
	return true
}

// OnStageMove 在移动落点后判定，顺序：
//  1. 坐标传送点（城门上下双向传送，全队一起走）；
//  2. 撞见巡逻刍狗（明雷怪）；
//  3. 靠近即开战的实体（auto_fight_radius，客户端渲染不到的线人兜底）；
//  4. reach 区域到达（切比雪夫距离）。
func (f *ShajieFlow) OnStageMove(uid uint32, sceneID, x, y int32) {
	if f == nil || f.Flow == nil {
		return
	}
	node, copyName, ok := f.currentNode(uid)
	if !ok || f.stageSceneOf(copyName) != sceneID {
		return
	}
	if f.checkPortals(uid, node, copyName, sceneID, x, y) {
		return
	}
	f.logPortalApproach(uid, copyName, x, y)
	if f.checkPatrolVision(uid, node, copyName, x, y) {
		return
	}
	if f.checkAutoFight(uid, node, copyName, x, y) {
		return
	}
	f.checkReach(uid, node, x, y)
}

// logPortalApproach 在玩家靠近传送点（触发半径 +8 格内）时打印落点诊断，
// 每 uid 最多 2 秒一条，用于真机排查「站到了却没触发」（服务端收到的坐标
// 与触发区是否相符、是否被 latch 挡住）。
func (f *ShajieFlow) logPortalApproach(uid uint32, copyName string, x, y int32) {
	for _, p := range f.Flow.Portals(copyName) {
		if p.From == nil || chebyshev(x, y, p.From.X, p.From.Y) > p.From.Radius+8 {
			continue
		}
		now := f.clock().Unix()
		f.mu.Lock()
		if f.stageMoveLogAt == nil {
			f.stageMoveLogAt = map[uint32]int64{}
		}
		if now-f.stageMoveLogAt[uid] < 2 {
			f.mu.Unlock()
			return
		}
		f.stageMoveLogAt[uid] = now
		latched := f.stagePortalLatch[uid][p.Name]
		f.mu.Unlock()
		unlocked := p.UnlockAfter == "" || f.questCleared(uid, copyName, p.UnlockAfter)
		log.Printf("shajie_stage: 传送点接近 uid=%d pos=(%d,%d) portal=%q 中心=(%d,%d) 半径=%d in=%v 已解锁=%v latch=%v",
			uid, x, y, p.Name, p.From.X, p.From.Y, p.From.Radius,
			p.From.Contains(x, y), unlocked, latched)
		return
	}
}

// checkReach 判定是否进入 reach 节点的到达区域；命中即完成节点并返回 true。
func (f *ShajieFlow) checkReach(uid uint32, node fs2server.ShajieFlowNode, x, y int32) bool {
	if node.Kind != fs2server.ShajieNodeReach || node.Area == nil {
		return false
	}
	if !node.Area.Contains(x, y) {
		return false
	}
	f.completeNode(uid, node)
	return true
}

// checkPortals 判定玩家落点是否进入某个坐标传送点的触发区，命中则全队传送。
//
// 【为什么要 latch】城门上下的两个传送点互为落点（200,70 ↔ 190,150），传送后
// 玩家恰好站在对向传送点的触发区里；不记「已触发、等待离开」就会被立刻传回，
// 来回弹。latch 在玩家离开触发区后自动清除，之后再次进入才生效。
func (f *ShajieFlow) checkPortals(uid uint32, node fs2server.ShajieFlowNode, copyName string, sceneID, x, y int32) bool {
	portals := f.Flow.Portals(copyName)
	if len(portals) == 0 {
		return false
	}
	for _, p := range portals {
		if p.From == nil || p.To == nil {
			continue
		}
		if !p.From.Contains(x, y) {
			// 离开触发区：清 latch 与站定计时，下次进入重新武装。
			f.clearPortalLatch(uid, p.Name)
			f.clearPortalStay(uid, p.Name)
			continue
		}
		// latch：刚被这个传送点传走（落点又落在它的触发区内），要等玩家离开再回来。
		if f.portalLatched(uid, p.Name) {
			continue
		}
		// 解锁前置未完成（如 M003 尚未战胜守城官兵）：传送阵不生效。
		if p.UnlockAfter != "" && !f.questCleared(uid, copyName, p.UnlockAfter) {
			continue
		}
		// stay_sec：必须站定足够秒数才触发（防止在城楼走动路过被传下去）。
		if p.StaySec > 0 {
			now := f.clock().Unix()
			if since, ok := f.portalStaySince(uid, p.Name); !ok {
				f.setPortalStay(uid, p.Name, now)
				// 站定后不再有 37 包，checkPortals 不会被再调用；起一个延时
				// 复检，用最新服务端坐标补跑一次判定（真机 2026-12-05：
				// 站在下城门传送阵上 2 秒以上也永远不触发）。
				f.armPortalStay(uid, node, copyName, sceneID, p)
				continue
			} else if now-since < int64(p.StaySec) {
				continue
			}
		}
		f.clearPortalStay(uid, p.Name)
		f.teleportParty(uid, node, copyName, sceneID, p)
		return true
	}
	return false
}

// armPortalStay 在玩家进入 stay_sec 型传送点后延时复检一次。
// 37 移动包只在移动过程中发送：玩家走到传送阵上停住，服务端不会再有坐标更新，
// checkPortals 也就不会被再次调用，stay_sec 永远等不到。延时后用 PlayerPos
// 读最新坐标重跑 OnStageMove；玩家已离开则 in=false 自然清掉站定计时。
func (f *ShajieFlow) armPortalStay(uid uint32, node fs2server.ShajieFlowNode, copyName string, sceneID int32, p fs2server.ShajieFlowPortal) {
	if f.PlayerPos == nil || p.StaySec <= 0 {
		return
	}
	delay := time.Duration(p.StaySec)*time.Second + 300*time.Millisecond
	go func() {
		time.Sleep(delay)
		sc, x, y, ok := f.PlayerPos(uid)
		if !ok || sc != sceneID {
			return
		}
		f.OnStageMove(uid, sceneID, x, y)
	}()
}

// teleportParty 把一个队伍局的全部在副本成员传到传送点落点（一致体验，不丢队友）。
func (f *ShajieFlow) teleportParty(uid uint32, node fs2server.ShajieFlowNode, copyName string, sceneID int32, p fs2server.ShajieFlowPortal) {
	if f == nil || f.EnterScene == nil || p.To == nil {
		return
	}
	key := f.stageKeyOf(uid)
	members := f.stageMembers(key)
	// 只给「落点正好落在其触发区内」的传送点置 latch（通常是对向传送点）：
	// 传送后的第一帧不让它对全队再生效，等玩家走出该区域后才重新武装。
	// 【踩坑】若给**所有**传送点置 latch，下城回城下后起点传送点的 latch 一直
	// 命中（玩家就站在它的触发区里），原地怎么走都不会再上城 —— 真机 2026-12-05。
	portals := f.Flow.Portals(copyName)
	f.mu.Lock()
	if f.stagePortalLatch == nil {
		f.stagePortalLatch = map[uint32]map[string]bool{}
	}
	for _, m := range members {
		latch := f.stagePortalLatch[m]
		if latch == nil {
			latch = map[string]bool{}
			f.stagePortalLatch[m] = latch
		}
		for _, pp := range portals {
			if pp.From != nil && pp.From.Contains(p.To.X, p.To.Y) {
				latch[pp.Name] = true
			}
		}
	}
	f.mu.Unlock()
	log.Printf("shajie_stage: 传送点 %q 触发 uid=%d copy=%q 落点=(%d,%d) 队员=%d",
		p.Name, uid, copyName, p.To.X, p.To.Y, len(members))
	for _, m := range members {
		f.EnterScene(m, sceneID, p.To.X, p.To.Y)
	}
	// 落点就是当前节点目标（M004 城楼）时不依赖客户端重发落点包，直接判到达。
	f.checkReach(uid, node, p.To.X, p.To.Y)
}

// portalLatched 判断该玩家是否处于「已触发某传送点、等待离开触发区」状态。
func (f *ShajieFlow) portalLatched(uid uint32, name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stagePortalLatch[uid][name]
}

// clearPortalLatch 清除某传送点的 latch（玩家已离开触发区，下次进入可再触发）。
func (f *ShajieFlow) clearPortalLatch(uid uint32, name string) {
	f.mu.Lock()
	if latch := f.stagePortalLatch[uid]; latch != nil {
		delete(latch, name)
	}
	f.mu.Unlock()
}

// portalStaySince 取玩家首次进入某传送点触发区的 unix 秒。
func (f *ShajieFlow) portalStaySince(uid uint32, name string) (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.stagePortalStay[uid]
	if m == nil {
		return 0, false
	}
	v, ok := m[name]
	return v, ok
}

// setPortalStay 记录玩家首次进入某传送点触发区的时间。
func (f *ShajieFlow) setPortalStay(uid uint32, name string, at int64) {
	f.mu.Lock()
	if f.stagePortalStay == nil {
		f.stagePortalStay = map[uint32]map[string]int64{}
	}
	m := f.stagePortalStay[uid]
	if m == nil {
		m = map[string]int64{}
		f.stagePortalStay[uid] = m
	}
	m[name] = at
	f.mu.Unlock()
}

// clearPortalStay 清除站定计时（玩家离开触发区或已触发传送）。
func (f *ShajieFlow) clearPortalStay(uid uint32, name string) {
	f.mu.Lock()
	if m := f.stagePortalStay[uid]; m != nil {
		delete(m, name)
	}
	f.mu.Unlock()
}

// questCleared 判断某任务在本局是否已完成（任务链是线性推进，下标大于它即完成）。
func (f *ShajieFlow) questCleared(uid uint32, copyName, questID string) bool {
	if f == nil || f.Quests == nil {
		return false
	}
	f.mu.Lock()
	name, idx := f.questCopy[uid], f.questIndex[uid]
	f.mu.Unlock()
	if name != copyName {
		return false
	}
	// 【下标口径】idx 是**流程链**下标（chainNodes 顺序），目标节点也必须用同一个
	// 链求下标。早前这里取 Quests.Index（任务表顺序）会错判：冰冻岐山的任务表是
	// 客户端导出顺序（M0000/M001/M0002/M002/M003/M0011/M0012/M0013/M0021），
	// 与玩法链顺序不同，"撞开营门"在任务表排最后 → 判定永远不成立，营门锁死。
	// 无流程配置的副本 chainNodes 回退任务表，行为与旧口径一致。
	target := f.chainIndex(copyName, questID)
	return target >= 0 && idx > target
}

// autoFightCooldownSec 是「靠近自动开战」的冷却：战斗失败后玩家往往还站在
// 触发半径内，客户端重发落点会立刻再开战（真机 2026-12-05 的循环开战教训）。
const autoFightCooldownSec = 3

// checkAutoFight 判定是否走进某个 fight 实体的自动触发半径（数据字段
// auto_fight_radius）：命中即等同点击该实体开战。用于客户端渲染不到的
// 实体（被俘线人）兜底，不依赖实体可见性与 ALT+A 选中。
func (f *ShajieFlow) checkAutoFight(uid uint32, node fs2server.ShajieFlowNode, copyName string, x, y int32) bool {
	if node.Kind != fs2server.ShajieNodeInteractAll || f.StartFight == nil {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	key := f.stageKeyOf(uid)
	if f.stageFightBusy(key) {
		return false
	}
	now := f.clock().Unix()
	f.mu.Lock()
	at, has := f.stageAutoFightAt[key]
	f.mu.Unlock()
	if has && now-at < autoFightCooldownSec {
		return false
	}
	scene := f.stageSceneOf(copyName)
	for i, ent := range node.Entities {
		if ent.Action != fs2server.ShajieEntityFight || ent.AutoFightRadius <= 0 {
			continue
		}
		if chebyshev(x, y, ent.X, ent.Y) > ent.AutoFightRadius {
			continue
		}
		if f.entityCleared(key, node.Quest, ent.Key) {
			continue
		}
		id := fs2server.ShajieStageEntityID(scene, i)
		if !f.startEntityFight(uid, copyName, node, ent, id) {
			continue
		}
		f.mu.Lock()
		if f.stageAutoFightAt == nil {
			f.stageAutoFightAt = map[stageRunKey]int64{}
		}
		f.stageAutoFightAt[key] = now
		f.mu.Unlock()
		log.Printf("shajie_stage: 靠近实体自动开战 uid=%d quest=%s entity=%s radius=%d",
			uid, node.Quest, ent.Key, ent.AutoFightRadius)
		return true
	}
	return false
}

// fnServerDoKillNPC 是 ALT+A 攻击指令的 C2S 函数名（rpc.cfg 307）。
const fnServerDoKillNPC = "rpc_server_do_kill_npc"

// ShajieKillNPC 处理 307：wire 1 值 args[0]=被攻击的实体 id。
type ShajieKillNPC struct {
	Flow *ShajieFlow
}

func (h ShajieKillNPC) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Flow == nil || a == nil {
		return
	}
	const op = "rpc_server_do_kill_npc"
	if !guardArgCount(a, op, args, 1, 1) {
		return
	}
	id, ok := guardInt32(a, op, args, 0, 0, 2147483647)
	if !ok {
		return
	}
	h.Flow.OnStageKillNPC(a.UID, id)
}

// RegisterShajieStageHandlers 注册阶段引擎的 C2S（307 攻击指令）。
func RegisterShajieStageHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, flow *ShajieFlow) {
	if dispatch == nil || cfg == nil || flow == nil {
		return
	}
	fi := cfg.ByName(fnServerDoKillNPC)
	if fi == nil {
		log.Printf("shajie_stage: rpc.cfg 缺 %s", fnServerDoKillNPC)
		return
	}
	dispatch[fi.ID] = ShajieKillNPC{Flow: flow}
}
