package handlers

import (
	"log"
	"time"

	"fs2server"
	"fs2server/proto"
)

// handlers/shajie_stage.go —— 杀劫副本任务链阶段引擎（P1）。
//
// 职责：按 shajie_flow_data.json 的节点配置逐步推进任务链，并管理副本内动态实体
// （生成 / 撤回 / 交互 / 区域到达）。数据驱动：Go 侧只按 kind / action 分派，
// 不写死副本名与任务 id。
//
// 不卡链保障（设计方案 §5.1）：
//   - 每个节点要么有可交互实体（interact_all），要么有坐标判定（reach），
//     要么是主表 BOSS 锚点（boss），要么进入即完成（auto）；
//   - 追踪栏 targets 始终指向当前节点目标，玩家可自动寻路；
//   - 玩家直接点主表 BOSS NPC 时，advanceQuestTo 兜底补齐前置节点；
//   - 战斗失败不推进节点，实体保留（场景重进时重新推送），可无限重试。
//
// 队伍口径（§9 A16）：实体处理状态按「队伍局」共享——任一队员处理掉实体，
// 全队同步撤掉该实体；节点完成时全队一起推进，避免队友卡链。

// stageRunKey 是阶段状态的共享键：有队伍按队伍 id 共享，单人按 uid。
type stageRunKey struct {
	team uint32
	uid  uint32
}

// 阶段引擎登记的战斗类型。
const (
	stageFightEntity = "entity" // 节点交互实体的战斗（胜利才算处理掉该实体）
	stageFightPatrol = "patrol" // 撞见巡逻刍狗的明雷战斗（胜利才算把刍狗破坏）
	// stageFightGuard 守卫倒计时超时触发的守卫战（官方 2011-05 玩法口径）：
	// 胜利 = 剩余守卫全部视为被清除（驱赶完成）；失败 = 守卫重现，倒计时重启。
	stageFightGuard = "guard"
	// stageFightItemUse 是 item_use 节点的倒计时敌对实体战斗（M004 幻化侍卫）：
	// 胜利 = 该点重置、倒计时重开；失败 = 敌对实体保留，可重试。
	stageFightItemUse = "itemuse"
)

// stagePendingFight 记录一次进行中的实体战斗（战斗结束按触发者结算）。
type stagePendingFight struct {
	copyName  string
	quest     string
	kind      string
	entityKey string
	entityID  int32
	patrolKey string
}

// stageKeyOf 计算 uid 的队伍局键。**可在持有 f.mu 时调用**（内部不取 f.mu）。
func (f *ShajieFlow) stageKeyOf(uid uint32) stageRunKey {
	if f != nil && f.TM != nil {
		if team := f.TM.ByUID(uid); team != nil && team.ID != 0 {
			return stageRunKey{team: team.ID}
		}
	}
	return stageRunKey{uid: uid}
}

// stageMembers 返回与 uid 同属一个队伍局的全部在副本成员。
func (f *ShajieFlow) stageMembers(key stageRunKey) []uint32 {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	uids := make([]uint32, 0, len(f.active))
	for uid := range f.active {
		uids = append(uids, uid)
	}
	f.mu.Unlock()
	out := make([]uint32, 0, len(uids))
	for _, uid := range uids {
		if f.stageKeyOf(uid) == key {
			out = append(out, uid)
		}
	}
	return out
}

// stageSlotOf 分配并返回 uid 在其队伍局内的**按人槽位**（0..4）。
//
// 用途：item_use 节点的实体按人独立（A9），实体 id 必须按人派生（A17），
// 否则多人同场景会拿到同一个 id 的实体 —— 一人挖空后实体被撤，队友就点不到了。
//
// 槽位分配规则：同局内先到先得，取最小空闲槽位；槽位满（>5 人）时按最后一个槽位处理。
// 分配结果记在 flow 内存里（stageSlot），同一局内稳定 —— 重登恢复由 PlayerState
// 的计数兜底（实体会在进图时重新推送，id 重新分配即可）。
func (f *ShajieFlow) stageSlotOf(uid uint32) int {
	if f == nil {
		return 0
	}
	key := f.stageKeyOf(uid)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stageSlot == nil {
		f.stageSlot = map[stageRunKey]map[uint32]int{}
	}
	m := f.stageSlot[key]
	if m == nil {
		m = map[uint32]int{}
		f.stageSlot[key] = m
	}
	if s, ok := m[uid]; ok {
		return s
	}
	used := make([]bool, fs2server.ShajiePerPlayerSlotCount)
	for _, s := range m {
		if s >= 0 && s < len(used) {
			used[s] = true
		}
	}
	slot := 0
	for i, busy := range used {
		if !busy {
			slot = i
			break
		}
	}
	m[uid] = slot
	return slot
}

// releaseStageSlot 释放 uid 的按人槽位（退本时调用）。
func (f *ShajieFlow) releaseStageSlot(uid uint32) {
	if f == nil {
		return
	}
	key := f.stageKeyOf(uid)
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.stageSlot[key]; m != nil {
		delete(m, uid)
	}
}

// currentNode 取玩家当前任务链节点的阶段配置与所属副本名。
func (f *ShajieFlow) currentNode(uid uint32) (fs2server.ShajieFlowNode, string, bool) {
	if f == nil || f.Flow == nil {
		return fs2server.ShajieFlowNode{}, "", false
	}
	f.mu.Lock()
	name := f.questCopy[uid]
	f.mu.Unlock()
	q, ok := f.currentQuest(uid)
	if !ok || name == "" {
		return fs2server.ShajieFlowNode{}, "", false
	}
	node, _, ok := f.Flow.Node(name, q.ID)
	return node, name, ok
}

// stageSceneOf 取副本场景 id（主表 InitPos[0]）；无权威配置返回 0。
func (f *ShajieFlow) stageSceneOf(copyName string) int32 {
	if f == nil || f.Data == nil {
		return 0
	}
	cp := f.Data.CopyByName(copyName)
	if cp == nil || len(cp.InitPos) < 3 {
		return 0
	}
	return cp.InitPos[0]
}

// grantItemUseTools 在进入 item_use 节点时投放该节点需要的道具。
//
// 【时机】进入对应任务节点时投放（A10），不是进副本发全。
// 【顺序】必须 **先 365 进背包，再 292 挂快捷栏** —— 客户端快捷栏点击走
// find_least_item_id_by_type，物品不在背包会弹「物品数量不足!」且 383 不发。
// 只发 292 会让节点彻底卡死（这是最容易踩的坑）。
// 【不扣数量】四个一次性钥匙道具使用后**不能真扣数量**（A4）：RW 类道具数量归零时
// 客户端会把快捷栏图标移除，玩法就进行不下去了。次数由 PlayerState 的状态位限制。
func (f *ShajieFlow) grantItemUseTools(uid uint32, node fs2server.ShajieFlowNode) {
	if f == nil || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil {
		return
	}
	if f.GrantItem == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	// ① 先进背包（365 / 366）：已经持有的道具不重复发，避免同 cType 多实例。
	// 注意：GrantItem 写的是 BagStacks，不维护 st.Items，判断必须看背包堆。
	types := make([]string, 0, len(node.ItemUse.Tools))
	for _, t := range node.ItemUse.Tools {
		if t.Item == "" {
			continue
		}
		// 缺什么补什么：no_grant 只表示「首次进入节点时不主动发」（来自上一节点/BOSS
		// 掉落），但暂离退本会统一清任务道具，重进时必须能补回来，否则 M0021/M004 会卡。
		if !bagHasCType(a.State, t.Item) {
			f.GrantItem(a, t.Item, 1)
		}
		types = append(types, t.Item)
	}
	// ② 再整体替换快捷栏（先清空再填充）。
	// 必须包含 no_grant 的遁袭 —— 它是上一节点发放的，这里不重新发，但必须留在快捷栏，
	// 否则 M0021 一开始就被「只填小刃」的替换刷掉了。
	if f.ShortcutItem == nil || len(types) == 0 {
		return
	}
	f.ShortcutItem(uid, types)
}

// bagHasCType 判断背包里是否已有该类型道具（GrantItem 只写 BagStacks）。
func bagHasCType(st *fs2server.PlayerState, cType string) bool {
	if st == nil {
		return false
	}
	for _, s := range st.BagStacks {
		if s.CType == cType && s.Amount > 0 {
			return true
		}
	}
	return false
}

// trackTargets 计算某任务节点的追踪栏目标（482 targets）。
func (f *ShajieFlow) trackTargets(copyName, questID string) []fs2server.TrackTarget {
	if f == nil || f.Flow == nil {
		return nil
	}
	node, _, ok := f.Flow.Node(copyName, questID)
	if !ok {
		return nil
	}
	scene := f.stageSceneOf(copyName)
	out := []fs2server.TrackTarget{}
	switch node.Kind {
	case fs2server.ShajieNodeInteractAll:
		for _, e := range node.Entities {
			out = append(out, fs2server.TrackTarget{SceneID: scene, X: e.X, Y: e.Y, Name: e.Name})
		}
	case fs2server.ShajieNodeReach:
		if node.Area != nil {
			out = append(out, fs2server.TrackTarget{SceneID: scene, X: node.Area.X, Y: node.Area.Y, Name: node.Area.Name})
		}
		// reach 节点挂的传送阵实体也要进追踪栏：玩家得先知道去哪点传送阵，
		// 否则只知道「去城楼」却找不到通路（午门法场 M004）。
		for _, e := range node.Entities {
			out = append(out, fs2server.TrackTarget{SceneID: scene, X: e.X, Y: e.Y, Name: e.Name})
		}
	case fs2server.ShajieNodeItemUse:
		// item_use 节点必须有追踪目标，否则玩家在空场景里不知道去哪（A15）。
		if node.ItemUse != nil {
			// 坐标自动入口（沙土漩涡）也要进追踪栏：被掘土龟拉出后玩家要再走回去。
			if e := node.ItemUse.Entry; e != nil && e.Auto {
				out = append(out, fs2server.TrackTarget{SceneID: scene, X: e.X, Y: e.Y, Name: e.Name})
			}
			for _, t := range node.ItemUse.Tools {
				for _, tg := range t.Targets {
					out = append(out, fs2server.TrackTarget{SceneID: scene, X: tg.X, Y: tg.Y, Name: tg.Name})
				}
			}
		}
	case fs2server.ShajieNodeBoss:
		if cp := f.Data.CopyByName(copyName); cp != nil {
			for _, p := range cp.Process {
				if p.Quest != questID {
					continue
				}
				if t, ok := fs2server.ShajieBossTrackTarget(scene, p.Boss); ok {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// syncNode 让副本内实体与当前任务节点保持一致：先撤旧节点实体，再进新节点。
func (f *ShajieFlow) syncNode(uid uint32) {
	if f == nil {
		return
	}
	f.despawn(uid)
	f.enterNode(uid)
}

// enterNode 生成当前节点的实体；auto 节点立即完成并继续推进（不递归）。
func (f *ShajieFlow) enterNode(uid uint32) {
	if f == nil || f.Flow == nil {
		return
	}
	for guard := 0; guard < 32; guard++ {
		node, copyName, ok := f.currentNode(uid)
		if !ok {
			return
		}
		if node.Undisguise {
			f.clearDisguise(uid)
		}
		if node.Kind != fs2server.ShajieNodeAuto {
			if node.Disguise != nil {
				f.applyDisguise(uid, node.Disguise)
			}
			// item_use 进度按队伍局共享：进节点先对齐队友已完成的作用点，
			// 再投放道具/生成实体（已完成的目标不会再推给后进图的队员）。
			if node.Kind == fs2server.ShajieNodeItemUse {
				f.syncItemUseTeamState(uid, node)
			}
			f.grantItemUseTools(uid, node)
			f.initItemUseState(uid, node, copyName)
			f.spawnNode(uid, node, copyName)
			f.spawnPatrols(uid, node, copyName)
			f.armGuard(uid, node, copyName)
			f.nodeEnterSay(uid, node, copyName)
			// 重新进场景（登录/进本/战斗回场）客户端会重建角色模型，
			// 入土状态必须重新下发一次 alpha，否则模型又显示出来。
			f.reapplyUndergroundVisual(uid)
			return
		}
		// auto 节点也要应用状态切换/发放（如 M0023 出土要清 underground 并恢复形象）。
		f.applyNodeOutcome(uid, node)
		f.finishQuestOnly(uid)
	}
}

// stageGuardPending 是驱赶类节点的守卫倒计时状态（队伍局共享）。
type stageGuardPending struct {
	quest    string
	deadline int64 // 触发守卫战的 unix 秒
}

// armGuard 启动守卫倒计时（官方 2011-05 玩法口径 + 2026-12-05 用户补充）：
// 乔装后 GuardTimeoutSec 秒内赶不走守卫 → 触发守卫战斗（20 名敏捷超高的守卫）。
// 节点完成（全部驱赶）时撤销。非驱赶节点 / 未配倒计时不启用。
func (f *ShajieFlow) armGuard(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || node.GuardTimeoutSec <= 0 || node.GuardFight == "" {
		return
	}
	key := f.stageKeyOf(uid)
	f.mu.Lock()
	if f.stageGuard == nil {
		f.stageGuard = map[stageRunKey]*stageGuardPending{}
	}
	f.stageGuard[key] = &stageGuardPending{
		quest:    node.Quest,
		deadline: f.clock().Unix() + int64(node.GuardTimeoutSec),
	}
	f.mu.Unlock()
	log.Printf("shajie_stage: 守卫倒计时启动 uid=%d quest=%s %d 秒（超时触发守卫战 %s）",
		uid, node.Quest, node.GuardTimeoutSec, node.GuardFight)
}

// clearGuard 撤销守卫倒计时（节点完成 / 退本）。
func (f *ShajieFlow) clearGuard(key stageRunKey) {
	if f == nil {
		return
	}
	f.mu.Lock()
	delete(f.stageGuard, key)
	f.mu.Unlock()
}

// checkGuardTick 每秒检查守卫倒计时：到点 → 触发守卫战（收掉剩余守卫实体，
// 队伍局全队参战）。已在战斗中则顺延 1 秒（不叠加触发）。
// now 由 patrolTick 传入（与巡逻 tick 同一时钟源，测试可注入可控时钟）。
func (f *ShajieFlow) checkGuardTick(now int64) {
	if f == nil {
		return
	}
	f.mu.Lock()
	due := map[stageRunKey]*stageGuardPending{}
	for key, g := range f.stageGuard {
		if g != nil && now >= g.deadline {
			due[key] = g
		}
	}
	f.mu.Unlock()
	for key, g := range due {
		// 找一个仍在副本且停在该节点的成员作为触发者。
		leader := uint32(0)
		for _, m := range f.stageMembers(key) {
			if q, ok := f.currentQuest(m); ok && q.ID == g.quest {
				leader = m
				break
			}
		}
		if leader == 0 {
			f.clearGuard(key)
			continue
		}
		if f.IsInBattle != nil && f.IsInBattle(leader) {
			// 顺延：战斗结束后下一 tick 再触发。
			f.mu.Lock()
			if gg := f.stageGuard[key]; gg != nil {
				gg.deadline = now + 1
			}
			f.mu.Unlock()
			continue
		}
		f.startGuardFight(key, leader, g)
	}
}

// startGuardFight 触发守卫战：编成取 guard_fight 指向的 key（20 名敏捷超高的
// 守卫，Order 即速度排序键，拉满排最前）。胜利 = 全部守卫视为被清除（驱赶完成）；
// 失败 = 守卫重新出现，倒计时重启。
func (f *ShajieFlow) startGuardFight(key stageRunKey, uid uint32, g *stageGuardPending) {
	node, copyName, ok := f.currentNode(uid)
	if !ok || node.Quest != g.quest || node.GuardFight == "" {
		f.clearGuard(key)
		return
	}
	f.mu.Lock()
	diff := f.difficulty[uid]
	f.mu.Unlock()
	enemies, ok := fs2server.BuildShajieFightEnemies(f.Flow, copyName, node.GuardFight, diff)
	if !ok || len(enemies) == 0 {
		log.Printf("shajie_stage: 守卫战编成 %q/%s 不可用，撤销倒计时", copyName, node.GuardFight)
		f.clearGuard(key)
		return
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
	// pending 记全队：守卫战由服务端发起，没有「触发者」概念，任一成员的
	// 战斗结束都能结算（FinishStageFight 幂等：首个结算后其余成员 miss）。
	for _, u := range uids {
		f.stageFight[u] = stagePendingFight{
			copyName: copyName, quest: node.Quest, kind: stageFightGuard,
		}
	}
	f.mu.Unlock()
	f.clearGuard(key)
	f.StartFight(uid, parts, enemies, fs2server.FightOpts{})
	log.Printf("shajie_stage: 守卫倒计时到点，触发守卫战 uid=%d quest=%s enemies=%d",
		uid, node.Quest, len(enemies))
}

// spawnNode 推送当前节点尚未处理的实体，并记下已推给该玩家的实体 id。
func (f *ShajieFlow) spawnNode(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || f.PushEntities == nil {
		return
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return
	}
	// item_use 节点：实体按人独立（A9），id 按人派生（A17）。
	if node.Kind == fs2server.ShajieNodeItemUse {
		f.spawnItemUseEntities(uid, node, copyName, scene)
		return
	}
	// reach 节点可以挂传送阵实体（午门法场 M004「潜入城楼」）：传送阵是**通路**，
	// 不是到达条件 —— 到达条件仍由 OnStageMove 按 area 判定。
	// boss 节点也允许挂实体：真机 2026-12-05 客户端不渲染 npcs.json 里的副本
	// 静态 BOSS（白眼娘/监斩官），改为动态实体推送才可见可点。
	switch node.Kind {
	case fs2server.ShajieNodeInteractAll, fs2server.ShajieNodeReach, fs2server.ShajieNodeBoss:
	default:
		return
	}
	if len(node.Entities) == 0 {
		return
	}
	key := f.stageKeyOf(uid)
	ents := make([]fs2server.ShajieStageEntity, 0, len(node.Entities))
	ids := make([]int32, 0, len(node.Entities))
	for i, e := range node.Entities {
		if f.entityCleared(key, node.Quest, e.Key) {
			continue
		}
		id := fs2server.ShajieStageEntityID(scene, i)
		ents = append(ents, fs2server.ShajieStageEntity{
			ID: id, Name: e.Name, Title: e.Title, Icon: e.Icon,
			X: e.X, Y: e.Y, Action: e.Action, Say: e.Say, MenuLabel: e.Menu,
		})
		ids = append(ids, id)
	}
	if len(ents) == 0 {
		return
	}
	log.Printf("shajie_stage: 推送节点实体 uid=%d quest=%s 实体=%d（%s）",
		uid, node.Quest, len(ents), copyName)
	f.PushEntities(uid, scene, ents)
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[uid] = ids
	f.mu.Unlock()
}

// spawnItemUseEntities 推送 item_use 节点的实体（按人独立）。
// 具体布局与刷出规则见 shajie_itemuse_stage.go（入口/出口/作用点/领奖实体/敌对侍卫）。
func (f *ShajieFlow) spawnItemUseEntities(uid uint32, node fs2server.ShajieFlowNode, copyName string, scene int32) {
	f.pushItemUseEntities(uid, node, copyName, scene)
}

// despawn 撤掉已推给该玩家的全部动态实体。
func (f *ShajieFlow) despawn(uid uint32) {
	if f == nil {
		return
	}
	f.mu.Lock()
	ids := f.stageSpawned[uid]
	delete(f.stageSpawned, uid)
	f.mu.Unlock()
	if len(ids) > 0 && f.RemoveEntities != nil {
		f.RemoveEntities(uid, ids)
	}
}

// entityCleared 判断某实体在队伍局内是否已处理。
func (f *ShajieFlow) entityCleared(key stageRunKey, quest, entityKey string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stageCleared[key][quest+"/"+entityKey]
}

// entityByID 按实体 id 反查节点内实体与下标（id 由场景 + 节点内下标派生）。
func (f *ShajieFlow) entityByID(node fs2server.ShajieFlowNode, scene, entityID int32) (fs2server.ShajieFlowEntity, int, bool) {
	for i, e := range node.Entities {
		if fs2server.ShajieStageEntityID(scene, i) == entityID {
			return e, i, true
		}
	}
	return fs2server.ShajieFlowEntity{}, -1, false
}

// clearEntity 标记实体已处理：喊话 + 全队撤实体；节点内全部处理完则全队推进。
func (f *ShajieFlow) clearEntity(uid uint32, node fs2server.ShajieFlowNode, ent fs2server.ShajieFlowEntity, entityID int32) {
	if f == nil {
		return
	}
	key := f.stageKeyOf(uid)
	f.mu.Lock()
	if f.stageCleared == nil {
		f.stageCleared = map[stageRunKey]map[string]bool{}
	}
	if f.stageCleared[key] == nil {
		f.stageCleared[key] = map[string]bool{}
	}
	ck := node.Quest + "/" + ent.Key
	if f.stageCleared[key][ck] {
		f.mu.Unlock()
		return
	}
	f.stageCleared[key][ck] = true
	f.mu.Unlock()

	if ent.Say != "" && f.Say != nil {
		f.Say(uid, entityID, ent.Say, int32(5))
	}
	if ent.Action == fs2server.ShajieEntityDrive {
		f.recordDrive(key, node, ent, entityID)
	}
	for _, m := range f.stageMembers(key) {
		if f.RemoveEntities != nil {
			f.RemoveEntities(m, []int32{entityID})
		}
		f.mu.Lock()
		if ids := f.stageSpawned[m]; len(ids) > 0 {
			rest := make([]int32, 0, len(ids))
			for _, id := range ids {
				if id != entityID {
					rest = append(rest, id)
				}
			}
			f.stageSpawned[m] = rest
		}
		f.mu.Unlock()
	}
	for _, e := range node.Entities {
		// 点击乔装实体不消耗，也不计入完成条件。
		if e.ApplyDisguise {
			continue
		}
		if !f.entityCleared(key, node.Quest, e.Key) {
			return
		}
	}
	f.completeNode(uid, node)
}

// completeNode 节点完成：同队仍停在该节点的成员一起推进（避免队友卡链）。
func (f *ShajieFlow) completeNode(uid uint32, node fs2server.ShajieFlowNode) {
	if f == nil {
		return
	}
	// 节点完成即撤销守卫倒计时（全部守卫已被驱赶/清除）。
	f.clearGuard(f.stageKeyOf(uid))
	for _, m := range f.stageMembers(f.stageKeyOf(uid)) {
		f.completeNodeFor(m, node)
	}
}

// completeNodeSolo 只推进触发者本人（item_use 的作用点/计数按人独立，
// 不能因为一名队员完成就替队友完成任务）。
func (f *ShajieFlow) completeNodeSolo(uid uint32, node fs2server.ShajieFlowNode) {
	if f == nil {
		return
	}
	f.clearGuard(f.stageKeyOf(uid))
	f.completeNodeFor(uid, node)
}

func (f *ShajieFlow) completeNodeFor(m uint32, node fs2server.ShajieFlowNode) {
	q, ok := f.currentQuest(m)
	if !ok || q.ID != node.Quest {
		return
	}
	f.applyNodeOutcome(m, node)
	f.mu.Lock()
	cn, diff := f.questCopy[m], f.difficulty[m]
	f.mu.Unlock()
	f.judgeNodeAchievements(m, node, cn, diff)
	f.finishCurrentQuest(m)
}

// nodeEnterSay 进入节点时用该节点自己的实体发一句任务提醒（对话面板）。
// 东海这类连续玩法节点多，玩家进本后不知道下一步做什么，必须给明确提示。
func (f *ShajieFlow) nodeEnterSay(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || f.Say == nil || node.EnterSay == "" {
		return
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return
	}
	npcID := int32(0)
	if node.Kind == fs2server.ShajieNodeItemUse {
		entrySub, _, _, refSubs := itemUseSubs(node)
		if node.ItemUse != nil && node.ItemUse.Entry != nil {
			// 坐标自动入口没有实体，交给下面的「玩家自己」兜底。
			if !node.ItemUse.Entry.Auto && entrySub >= 0 {
				npcID = f.itemUseID(copyName, uid, entrySub)
			}
		} else if len(refSubs) > 0 {
			npcID = f.itemUseID(copyName, uid, refSubs[0])
		}
	} else if len(node.Entities) > 0 {
		npcID = fs2server.ShajieStageEntityID(scene, 0)
	}
	if npcID == 0 {
		// 没有实体可当说话人时用玩家自己：入土时正好显示在脚下阴影上方。
		npcID = int32(uid)
	}
	f.Say(uid, npcID, node.EnterSay, 3)
}

// applyNodeOutcome 应用节点完成时的状态切换与发放（数据驱动，不写死任务 id）。
//   - SetStates：置位 PlayerState 状态（如 M0022 完成 → 入土）；
//   - ClearStates：清除状态（如 M0023 完成 → 出土）；
//   - GrantOnComplete：一次性发道具（如 M0022 完成 → 遁袭）。
func (f *ShajieFlow) applyNodeOutcome(uid uint32, node fs2server.ShajieFlowNode) {
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	undergroundChanged := false
	for _, s := range node.SetStates {
		if s == "underground" {
			undergroundChanged = true
		}
		setShajieState(a.State, s, true)
	}
	for _, s := range node.ClearStates {
		if s == "underground" {
			undergroundChanged = true
		}
		setShajieState(a.State, s, false)
	}
	if undergroundChanged {
		// 入土隐藏角色模型（只留脚下阴影），出土恢复。
		f.setUndergroundVisual(uid, a.State.ShajieUnderground)
	}
	shortcut := make([]string, 0, len(node.GrantOnComplete))
	for _, g := range node.GrantOnComplete {
		if f.GrantItem != nil && g.Item != "" && g.Amount > 0 {
			f.GrantItem(a, g.Item, uint32(g.Amount))
		}
		if g.Item != "" {
			shortcut = append(shortcut, g.Item)
		}
	}
	// 节点完成发放的道具也必须进快捷栏（遁袭就是在这里发的），先清空再填充。
	if len(shortcut) > 0 && f.ShortcutItem != nil {
		f.ShortcutItem(uid, shortcut)
	}
	st := a.State
	if sc := node.SpeedCheck; sc != nil && sc.FromPearl && sc.WindowSec > 0 && st.ShajiePearlStartUnix > 0 {
		if f.clock().Unix()-st.ShajiePearlStartUnix <= int64(sc.WindowSec) {
			st.ShajiePearlFast = true
		}
	}
	if len(node.SetStates) > 0 || len(node.ClearStates) > 0 || len(node.GrantOnComplete) > 0 || node.SpeedCheck != nil {
		f.persistState(uid)
	}
}

// setShajieState 按数据里的状态名置位/清除 PlayerState 的东海玩法状态。
func setShajieState(st *fs2server.PlayerState, name string, on bool) {
	if st == nil {
		return
	}
	switch name {
	case "underground":
		st.ShajieUnderground = on
		if on {
			st.ShajieHazardHit = false
		}
	}
}

// setUndergroundVisual 同步入土/出土的角色模型显隐（队伍局内所有观察者）。
//
// 用 764 char_alpha_prop 把角色 alpha 设为 0/255：只隐藏模型，保留脚下的阴影，
// 玩家一眼能看出自己是否还躲在沙土里。用 char_show 会把阴影一起隐藏，不符合口径。
func (f *ShajieFlow) setUndergroundVisual(uid uint32, on bool) {
	if f == nil || f.CharAlpha == nil {
		return
	}
	alpha := int32(255)
	if on {
		alpha = 0
	}
	members := f.stageMembers(f.stageKeyOf(uid))
	if len(members) == 0 {
		members = []uint32{uid}
	}
	for _, m := range members {
		f.CharAlpha(m, uid, alpha)
	}
}

// reapplyUndergroundVisual 在场景重建后恢复入土状态的模型显隐。
func (f *ShajieFlow) reapplyUndergroundVisual(uid uint32) {
	a := f.actorOf(uid)
	if a == nil || a.State == nil || !a.State.ShajieUnderground {
		return
	}
	f.setUndergroundVisual(uid, true)
}

// OnStageSceneEntered 在本图 NPC 推完后调用：重新生成当前节点实体。
// 客户端进图会清空场景实体（登录 / 进本 / 战斗回场都走这条），所以每次都要重推。
func (f *ShajieFlow) OnStageSceneEntered(uid uint32, sceneID int32) {
	if f == nil || f.Flow == nil {
		return
	}
	f.mu.Lock()
	name := f.active[uid]
	f.mu.Unlock()
	if name == "" || f.stageSceneOf(name) != sceneID {
		log.Printf("shajie_stage: 场景进入跳过 uid=%d scene=%d active=%q wantScene=%d",
			uid, sceneID, name, f.stageSceneOf(name))
		return
	}
	log.Printf("shajie_stage: 场景进入重推实体 uid=%d scene=%d copy=%q", uid, sceneID, name)
	f.despawn(uid)
	f.enterNode(uid)
}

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
	enemies, ok := fs2server.BuildShajieFightEnemies(f.Flow, copyName, fightQuest, difficulty)
	if !ok {
		fightQuest = ent.Enemy
		enemies, ok = fs2server.BuildShajieFightEnemies(f.Flow, copyName, fightQuest, difficulty)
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
		PanelDesc: fightPanelDesc(f.Flow, copyName, fightQuest),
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
	if !ok || node.Kind != fs2server.ShajieNodeInteractAll {
		return false
	}
	scene := f.stageSceneOf(copyName)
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
	target := f.Quests.Index(copyName, questID)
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
	id, ok := argInt32(args, 0)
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
