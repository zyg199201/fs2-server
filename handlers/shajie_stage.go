package handlers

import (
	"log"

	"fs2server"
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

	// 可选实体（冰冻岐山冰原的商兵/百姓）：只按人记计数，不参与节点完成判定。
	if ent.Optional && ent.CountKey != "" {
		f.bumpCounter(key, ent.CountKey, 1)
	}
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
	// 只有 interact_all 节点的完成条件是「实体全部处理完」。reach/auto 节点
	// 靠到达区域推进，实体（含可选实体）在这里绝不能把节点提前推走。
	if node.Kind != fs2server.ShajieNodeInteractAll {
		return
	}
	for _, e := range node.Entities {
		// 点击乔装实体不消耗，也不计入完成条件；可选实体同理。
		if e.ApplyDisguise || e.Optional {
			continue
		}
		if !f.entityCleared(key, node.Quest, e.Key) {
			return
		}
	}
	f.completeNode(uid, node)
}

// bumpCounter 给同一队伍局的每个在副本成员累加一个玩法计数（按人存）。
//
// 冰冻岐山的「冻住 8 个商兵 / 救出 4 个百姓」是每人一份的成就口径，所以
// 走队伍局成员逐个累加，而不是写进队伍共享区。**可在持有 f.mu 时调用**
// （内部只锁 f.mu 读成员，不重入持有者之外的锁）。
func (f *ShajieFlow) bumpCounter(key stageRunKey, countKey string, delta int32) {
	if f == nil || countKey == "" || delta == 0 {
		return
	}
	if f.SaveState == nil {
		return
	}
	for _, m := range f.stageMembers(key) {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		fs2server.AddShajieCounter(a.State, countKey, delta)
		f.SaveState(m)
	}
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
			fs2server.SetShajiePearlFast(st, true)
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
		fs2server.SetShajieUnderground(st, on)
		if on {
			fs2server.SetShajieHazardHit(st, false)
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
