package handlers

import (
	"log"

	"fs2server"
)

// shajie_itemuse_stage.go —— item_use 节点的实体交互与每秒玩法推进。
//
// 与 shajie_itemuse.go 的分工：
//   - shajie_itemuse.go：383 道具使用（右键）→ 就近匹配 → 打点/计数/推进；
//   - 本文件：点实体（入口/出口/领奖实体/敌对侍卫）、危险区拉出、蚌精修复、
//     幻化倒计时。全部按人独立，实体 id 按人派生（A9 / A17）。

// killItemUseRepairer 处理 307 打在 item_use 节点的有形修复者（玲珑塔裂隙萤火）：
// 一击即死、本局不再恢复符能槽，实体对全队移除。计时器型修复者（icon=0，东海蚌精）
// 不在此路径，仍靠「把作用点做完」停手。
func (f *ShajieFlow) killItemUseRepairer(uid uint32, node fs2server.ShajieFlowNode, copyName string, npcID int32) bool {
	if node.ItemUse == nil || len(node.ItemUse.Repairers) == 0 || npcID == 0 {
		return false
	}
	scene := f.stageSceneOf(copyName)
	idx := -1
	var r fs2server.ShajieFlowItemRepairer
	for i, cand := range node.ItemUse.Repairers {
		if cand.Icon == 0 {
			continue
		}
		if fs2server.ShajieStageItemRepairerEntityID(scene, i) == npcID {
			idx, r = i, cand
			break
		}
	}
	if idx < 0 {
		return false
	}
	key := f.stageKeyOf(uid)
	tag := node.Quest + "|" + r.Key
	// 已经杀过：幂等忽略（客户端连点 307 不能刷两次提示/两次撤实体）。
	if a := f.actorOf(uid); a != nil && repairerKilled(a.State, node.Quest, r.Key) {
		return false
	}
	for _, m := range f.stageMembers(key) {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		if !repairerKilled(a.State, node.Quest, r.Key) {
			fs2server.AppendShajieRepairKilled(a.State, tag)
		}
		f.persistState(m)
	}
	f.removeStageEntityForAll(key, npcID)
	if r.KillSay != "" {
		f.itemUseSay(uid, node, copyName, r.KillSay)
	}
	log.Printf("shajie_itemuse: 萤火被秒杀 uid=%d quest=%s repairer=%s", uid, node.Quest, r.Key)
	return true
}

// itemUseTargetRef 是一个作用点及其所属工具组。
type itemUseTargetRef struct {
	tool *fs2server.ShajieFlowTool
	tg   *fs2server.ShajieFlowTarget
}

// itemUseRefs 把节点内所有工具的作用点按配置顺序摊平。
func itemUseRefs(node fs2server.ShajieFlowNode) []itemUseTargetRef {
	if node.ItemUse == nil {
		return nil
	}
	out := make([]itemUseTargetRef, 0, 8)
	for i := range node.ItemUse.Tools {
		t := &node.ItemUse.Tools[i]
		for j := range t.Targets {
			out = append(out, itemUseTargetRef{tool: t, tg: &t.Targets[j]})
		}
	}
	return out
}

// itemUseSubs 返回按人实体的子序号布局：
// 入口 → 出口 → 各作用点（按配置顺序）→ 领奖实体。
func itemUseSubs(node fs2server.ShajieFlowNode) (entrySub, exitSub, rewardSub int, refSubs []int) {
	entrySub, exitSub, rewardSub = -1, -1, -1
	sub := 0
	if node.ItemUse.Entry != nil {
		entrySub = sub
		sub++
	}
	if node.ItemUse.Exit != nil {
		exitSub = sub
		sub++
	}
	refs := itemUseRefs(node)
	refSubs = make([]int, len(refs))
	for i := range refs {
		refSubs[i] = sub
		sub++
	}
	if node.ItemUse.RewardEntity != nil {
		rewardSub = sub
	}
	return
}

// itemUseHostileSubBase 是倒计时敌对侍卫的子序号起点（与常规实体段分开）。
const itemUseHostileSubBase = 60

// itemUseID 计算某玩家在 item_use 节点内第 sub 个子实体的 id。
func (f *ShajieFlow) itemUseID(copyName string, uid uint32, sub int) int32 {
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return 0
	}
	return fs2server.ShajiePerPlayerEntityID(scene, f.stageSlotOf(uid), sub)
}

// itemUseDone 判断作用点是否已完成。
func itemUseDone(st *fs2server.PlayerState, key string) bool {
	for _, k := range st.ShajieItemDone {
		if k == key {
			return true
		}
	}
	return false
}

// itemUseToolsComplete 判定工具组是否全部达成。
// Count>0 时按「必需作用点完成数 ≥ Count」；否则要求所有非 optional 工具的作用点全部完成。
func itemUseToolsComplete(st *fs2server.PlayerState, node fs2server.ShajieFlowNode) bool {
	if node.ItemUse == nil {
		return false
	}
	done, required := 0, 0
	for _, ref := range itemUseRefs(node) {
		if ref.tool.Optional {
			continue
		}
		required++
		if itemUseDone(st, ref.tg.Key) {
			done++
		}
	}
	if required == 0 {
		return false
	}
	if node.ItemUse.Count > 0 {
		return int32(done) >= node.ItemUse.Count
	}
	return done == required
}

// itemUsePrereqOK 检查节点必需但「不投放」的道具是否已在背包里（如 M004 避水珠）。
func itemUsePrereqOK(st *fs2server.PlayerState, node fs2server.ShajieFlowNode) bool {
	if node.ItemUse == nil || st == nil {
		return true
	}
	for _, t := range node.ItemUse.Tools {
		if !t.NoGrant {
			continue
		}
		if st.Items == nil || st.Items[t.Item] == 0 {
			return false
		}
	}
	return true
}

// pushItemUseEntities 推送 item_use 节点的按人实体。
func (f *ShajieFlow) pushItemUseEntities(uid uint32, node fs2server.ShajieFlowNode, copyName string, scene int32) {
	if f == nil || f.PushEntities == nil || node.ItemUse == nil || scene == 0 {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	st := a.State
	entrySub, exitSub, rewardSub, refSubs := itemUseSubs(node)
	slot := f.stageSlotOf(uid)
	ents := make([]fs2server.ShajieStageEntity, 0, 10)
	ids := make([]int32, 0, 10)
	add := func(sub int, name, title string, icon, x, y int32, action, say string) {
		id := fs2server.ShajiePerPlayerEntityID(scene, slot, sub)
		ents = append(ents, fs2server.ShajieStageEntity{
			ID: id, Name: name, Title: title, Icon: icon,
			X: x, Y: y, Action: action, Say: say,
		})
		ids = append(ids, id)
	}
	if e := node.ItemUse.Entry; e != nil && entrySub >= 0 && !e.Auto {
		add(entrySub, e.Name, e.Title, e.Icon, e.X, e.Y, fs2server.ShajieEntityTalk, e.Say)
	}
	if e := node.ItemUse.Exit; e != nil && exitSub >= 0 {
		add(exitSub, e.Name, e.Title, e.Icon, e.X, e.Y, fs2server.ShajieEntityTalk, e.Say)
	}
	for i, ref := range itemUseRefs(node) {
		// 已完成的作用点不再推送：割断的嫩芽隐藏、被驱赶的蚌精消失。
		if itemUseDone(st, ref.tg.Key) {
			continue
		}
		icon := ref.tg.Icon
		if icon == 0 {
			icon = 32009 // 战斗士卒：唯一通用可渲染人形
		}
		add(refSubs[i], ref.tg.Name, ref.tool.Name, icon, ref.tg.X, ref.tg.Y, fs2server.ShajieEntityTalk, "")
	}
	// 领奖实体：工具全部达成且未领取才刷。
	if e := node.ItemUse.RewardEntity; e != nil && rewardSub >= 0 &&
		itemUseToolsComplete(st, node) && st.ShajieRewardQuest != node.Quest {
		x, y := e.X, e.Y
		if px, py, ok := itemUseLastDonePos(st, node); ok {
			x, y = px, py
		}
		add(rewardSub, e.Name, e.Title, e.Icon, x, y, fs2server.ShajieEntityTalk, e.Say)
	}
	// 倒计时已触发的敌对侍卫：每个未完成作用点一个。
	if st.ShajieCountdownFired && node.ItemUse.Countdown != nil {
		h := node.ItemUse.Countdown.Hostile
		for i, ref := range itemUseRefs(node) {
			if itemUseDone(st, ref.tg.Key) {
				continue
			}
			add(itemUseHostileSubBase+i, h.Name, h.Title, h.Icon, ref.tg.X, ref.tg.Y, fs2server.ShajieEntityFight, h.Say)
		}
	}
	// 有形修复者（玲珑塔裂隙萤火）：场景级实体（非按人），ALT+A 一击即死。
	for i, r := range node.ItemUse.Repairers {
		if r.Icon == 0 || repairerKilled(st, node.Quest, r.Key) {
			continue
		}
		id := fs2server.ShajieStageItemRepairerEntityID(scene, i)
		ents = append(ents, fs2server.ShajieStageEntity{
			ID: id, Name: r.Name, Title: r.Title, Icon: r.Icon,
			X: r.X, Y: r.Y, Action: fs2server.ShajieEntityKill, Say: r.Say,
		})
		ids = append(ids, id)
	}
	if len(ents) == 0 {
		return
	}
	f.PushEntities(uid, scene, ents)
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[uid] = append(f.stageSpawned[uid], ids...)
	f.mu.Unlock()
}

// shajieStateOn 判断数据驱动的前置状态是否成立（当前只有 underground）。
func shajieStateOn(st *fs2server.PlayerState, name string) bool {
	if st == nil {
		return false
	}
	switch name {
	case "underground":
		return st.ShajieUnderground
	case "disguise":
		// 玲珑塔：真眼必须先把傀儡壳穿上才用得上（原版「化妆成娃娃再摘真眼」）。
		return st.ShajieDisguise != 0
	}
	return false
}

// repairerKilled 判断某个有形修复者本局是否已被 ALT+A 秒杀（玲珑塔萤火）。
func repairerKilled(st *fs2server.PlayerState, quest, key string) bool {
	if st == nil || len(st.ShajieRepairKilled) == 0 {
		return false
	}
	tag := quest + "|" + key
	for _, k := range st.ShajieRepairKilled {
		if k == tag {
			return true
		}
	}
	return false
}

// itemUseTargetSub 反查某个作用点的按人子序号。
func itemUseTargetSub(node fs2server.ShajieFlowNode, key string) (int, bool) {
	_, _, _, refSubs := itemUseSubs(node)
	refs := itemUseRefs(node)
	for i := range refs {
		if refs[i].tg.Key == key {
			return refSubs[i], true
		}
	}
	return 0, false
}

// hideItemUseTarget 作用点完成后立即撤掉该玩家的实体（嫩芽被割断 / 蚌精被驱赶）。
func (f *ShajieFlow) hideItemUseTarget(uid uint32, node fs2server.ShajieFlowNode, copyName, key string) {
	if f == nil || f.RemoveEntities == nil {
		return
	}
	sub, ok := itemUseTargetSub(node, key)
	if !ok {
		return
	}
	id := f.itemUseID(copyName, uid, sub)
	if id == 0 {
		return
	}
	f.RemoveEntities(uid, []int32{id})
}

// showItemUseTarget 作用点被蚌精修复后重新推送实体（嫩芽重新长出来）。
func (f *ShajieFlow) showItemUseTarget(uid uint32, node fs2server.ShajieFlowNode, copyName, key string) {
	if f == nil || f.PushEntities == nil {
		return
	}
	scene := f.stageSceneOf(copyName)
	sub, ok := itemUseTargetSub(node, key)
	if !ok || scene == 0 {
		return
	}
	var target *fs2server.ShajieFlowTarget
	var toolName string
	for i := range node.ItemUse.Tools {
		t := &node.ItemUse.Tools[i]
		for j := range t.Targets {
			if t.Targets[j].Key == key {
				target = &t.Targets[j]
				toolName = t.Name
				break
			}
		}
	}
	if target == nil {
		return
	}
	icon := target.Icon
	if icon == 0 {
		icon = 32009
	}
	id := fs2server.ShajiePerPlayerEntityID(scene, f.stageSlotOf(uid), sub)
	// 先撤再推：同一 id 重复 add 在客户端可能叠加出多个模型（用户反馈嫩芽变多）。
	if f.RemoveEntities != nil {
		f.RemoveEntities(uid, []int32{id})
	}
	f.PushEntities(uid, scene, []fs2server.ShajieStageEntity{{
		ID: id, Name: target.Name, Title: toolName, Icon: icon,
		X: target.X, Y: target.Y, Action: fs2server.ShajieEntityTalk,
	}})
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[uid] = append(f.stageSpawned[uid], id)
	f.mu.Unlock()
}

// itemUseLastDonePos 取「最后完成的作用点」坐标（ShajieItemDone 按完成顺序追加）。
// M004 的龙女侍卫必须刷在最后罩护的那个点上，而不是配置里的固定坐标。
func itemUseLastDonePos(st *fs2server.PlayerState, node fs2server.ShajieFlowNode) (int32, int32, bool) {
	if st == nil {
		return 0, 0, false
	}
	refs := itemUseRefs(node)
	for i := len(st.ShajieItemDone) - 1; i >= 0; i-- {
		key := st.ShajieItemDone[i]
		for _, ref := range refs {
			if ref.tg.Key == key {
				return ref.tg.X, ref.tg.Y, true
			}
		}
	}
	return 0, 0, false
}

// pushItemUseRewardEntity 单独推送领奖实体（M004 龙女侍卫），不重复推其它实体。
func (f *ShajieFlow) pushItemUseRewardEntity(a *fs2server.PlayerActor, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || f.PushEntities == nil || a == nil || a.State == nil || node.ItemUse == nil {
		return
	}
	e := node.ItemUse.RewardEntity
	if e == nil {
		return
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return
	}
	_, _, rewardSub, _ := itemUseSubs(node)
	if rewardSub < 0 {
		return
	}
	x, y := e.X, e.Y
	if px, py, ok := itemUseLastDonePos(a.State, node); ok {
		x, y = px, py
	}
	id := fs2server.ShajiePerPlayerEntityID(scene, f.stageSlotOf(a.UID), rewardSub)
	f.PushEntities(a.UID, scene, []fs2server.ShajieStageEntity{{
		ID: id, Name: e.Name, Title: e.Title, Icon: e.Icon,
		X: x, Y: y, Action: fs2server.ShajieEntityTalk, Say: e.Say,
	}})
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[a.UID] = append(f.stageSpawned[a.UID], id)
	f.mu.Unlock()
}

// pushItemUseHostiles 只推送倒计时触发的敌对侍卫（不重复推常规实体）。
func (f *ShajieFlow) pushItemUseHostiles(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || f.PushEntities == nil || node.ItemUse == nil || node.ItemUse.Countdown == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return
	}
	slot := f.stageSlotOf(uid)
	h := node.ItemUse.Countdown.Hostile
	ents := make([]fs2server.ShajieStageEntity, 0, 4)
	ids := make([]int32, 0, 4)
	for i, ref := range itemUseRefs(node) {
		if itemUseDone(a.State, ref.tg.Key) {
			continue
		}
		id := fs2server.ShajiePerPlayerEntityID(scene, slot, itemUseHostileSubBase+i)
		ents = append(ents, fs2server.ShajieStageEntity{
			ID: id, Name: h.Name, Title: h.Title, Icon: h.Icon,
			X: ref.tg.X, Y: ref.tg.Y, Action: fs2server.ShajieEntityFight, Say: h.Say,
		})
		ids = append(ids, id)
	}
	if len(ents) == 0 {
		return
	}
	f.PushEntities(uid, scene, ents)
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[uid] = append(f.stageSpawned[uid], ids...)
	f.mu.Unlock()
}

// initItemUseState 进入 item_use 节点时初始化倒计时；缺少必需道具则不启动。
func (f *ShajieFlow) initItemUseState(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil || node.ItemUse.Countdown == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	st := a.State
	if !itemUsePrereqOK(st, node) {
		f.itemUseSay(uid, node, copyName, "先用章鱼头领掉落的避水珠，再来阻止幻化。")
		return
	}
	// 倒计时按队伍局共享：先进入的队员启动，其他人沿用同一截止时间。
	start := st.ShajieCountdownStart
	if start == 0 {
		start = f.clock().Unix()
	}
	for _, m := range f.itemUseTeamMembersOn(uid, node.Quest) {
		ma := f.actorOf(m)
		if ma == nil || ma.State == nil {
			continue
		}
		if ma.State.ShajieCountdownStart == 0 {
			fs2server.SetShajieCountdownStart(ma.State, start)
		}
		f.persistState(m)
	}
}

// OnItemUseEntityAction 处理 item_use 节点内的实体点击（入口/出口/领奖/敌对侍卫）。
func (f *ShajieFlow) OnItemUseEntityAction(uid uint32, entityID int32) bool {
	node, copyName, ok := f.currentNode(uid)
	if !ok || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil {
		return false
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return false
	}
	st := a.State
	entrySub, exitSub, rewardSub, refSubs := itemUseSubs(node)
	if e := node.ItemUse.Entry; e != nil && entrySub >= 0 && entityID == f.itemUseID(copyName, uid, entrySub) {
		if e.State != "" {
			setShajieState(st, e.State, true)
		}
		for _, g := range e.Grants {
			if f.GrantItem != nil && g.Item != "" && g.Amount > 0 {
				f.GrantItem(a, g.Item, uint32(g.Amount))
			}
		}
		f.itemUseSay(uid, node, copyName, e.Say)
		f.persistState(uid)
		return true
	}
	if e := node.ItemUse.Exit; e != nil && exitSub >= 0 && entityID == f.itemUseID(copyName, uid, exitSub) {
		// 出口状态与节点完成都按队伍局同步。
		for _, m := range f.itemUseTeamMembersOn(uid, node.Quest) {
			if ma := f.actorOf(m); ma != nil && ma.State != nil && e.State != "" {
				setShajieState(ma.State, e.State, false)
			}
		}
		f.itemUseSayTeam(uid, node, copyName, e.Say)
		f.completeNode(uid, node)
		return true
	}
	if e := node.ItemUse.RewardEntity; e != nil && rewardSub >= 0 && entityID == f.itemUseID(copyName, uid, rewardSub) {
		if !f.itemUseTeamToolsComplete(uid, node) || st.ShajieRewardQuest == node.Quest {
			return false
		}
		// 重登/重进场景后工具已全部达成：点领奖实体补发并完成节点。
		return f.claimItemUseReward(a, node, copyName)
	}
	// 敌对侍卫：子序号从 itemUseHostileSubBase 起，对应摊平后的作用点下标。
	for i := range refSubs {
		if entityID == f.itemUseID(copyName, uid, itemUseHostileSubBase+i) {
			return f.startItemUseHostileFight(uid, copyName, node, i)
		}
	}
	return false
}

// startItemUseHostileFight 开一场倒计时敌对侍卫战斗（队伍局互斥）。
func (f *ShajieFlow) startItemUseHostileFight(uid uint32, copyName string, node fs2server.ShajieFlowNode, refIdx int) bool {
	if f.StartFight == nil || node.ItemUse.Countdown == nil {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	key := f.stageKeyOf(uid)
	if f.stageFightBusy(key) {
		return false
	}
	diff := f.currentDifficulty(uid)
	enemies, ok := fs2server.BuildShajieFightEnemies(f.Flow, copyName, node.ItemUse.Countdown.Fight, diff)
	if !ok || len(enemies) == 0 {
		all := fs2server.BuildShajieEnemies(copyName, node.ItemUse.Countdown.Hostile.Name)
		if len(all) > 0 {
			enemies = all[:1]
		}
	}
	if len(enemies) == 0 {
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
		copyName: copyName, quest: node.Quest, kind: stageFightItemUse, entityID: -int32(refIdx + 1),
	}
	f.mu.Unlock()
	f.StartFight(uid, parts, enemies, fs2server.FightOpts{
		PanelDesc: fightPanelDesc(f.Flow, copyName, node.ItemUse.Countdown.Fight),
	})
	log.Printf("shajie_itemuse: 幻化敌对侍卫开战 uid=%d quest=%s 点=%d", uid, node.Quest, refIdx)
	return true
}

// finishItemUseHostileFight 结算倒计时敌对侍卫战斗：胜利 → 移除敌对实体、倒计时重开。
func (f *ShajieFlow) finishItemUseHostileFight(uid uint32, p stagePendingFight, win bool) {
	if !win {
		return
	}
	node, copyName, ok := f.currentNode(uid)
	if !ok || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil {
		return
	}
	key := f.stageKeyOf(uid)
	refs := itemUseRefs(node)
	for _, m := range f.stageMembers(key) {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		st := a.State
		// 清掉未完成作用点上的敌对实体。
		if f.RemoveEntities != nil {
			ids := make([]int32, 0, len(refs))
			for i, ref := range refs {
				if !itemUseDone(st, ref.tg.Key) {
					ids = append(ids, f.itemUseID(copyName, m, itemUseHostileSubBase+i))
				}
			}
			if len(ids) > 0 {
				f.RemoveEntities(m, ids)
			}
		}
		fs2server.SetShajieCountdownFired(st, false)
		fs2server.SetShajieCountdownStart(st, f.clock().Unix())
		f.itemUseSay(m, node, copyName, "龙女侍卫被击退，幻化重新开始……")
		f.persistState(m)
	}
	log.Printf("shajie_itemuse: 敌对侍卫被击败 uid=%d quest=%s，倒计时重开", uid, node.Quest)
}

// itemUseSay 在 item_use 节点内给一句话术；优先用入口实体，其次领奖实体/第一个作用点。
func (f *ShajieFlow) itemUseSay(uid uint32, node fs2server.ShajieFlowNode, copyName, msg string) {
	if f == nil || f.Say == nil || msg == "" {
		return
	}
	entrySub, _, rewardSub, refSubs := itemUseSubs(node)
	npcID := int32(0)
	switch {
	case node.ItemUse != nil && node.ItemUse.Entry != nil && node.ItemUse.Entry.Auto:
		// 坐标自动入口没有实体，用玩家自己当说话人。
		npcID = int32(uid)
	case node.ItemUse != nil && node.ItemUse.Entry != nil && entrySub >= 0:
		npcID = f.itemUseID(copyName, uid, entrySub)
	case rewardSub >= 0:
		npcID = f.itemUseID(copyName, uid, rewardSub)
	case len(refSubs) > 0:
		npcID = f.itemUseID(copyName, uid, refSubs[0])
	}
	if npcID == 0 {
		npcID = int32(uid)
	}
	f.Say(uid, npcID, msg, 3)
}

// tickItemUse 每秒推进 item_use 玩法：幻化倒计时、掘土龟危险区、蚌精修复。
func (f *ShajieFlow) tickItemUse(now int64) {
	if f == nil {
		return
	}
	f.mu.Lock()
	uids := make([]uint32, 0, len(f.active))
	for uid := range f.active {
		uids = append(uids, uid)
	}
	f.mu.Unlock()
	for _, uid := range uids {
		f.tickItemUseOne(uid, now)
	}
}

func (f *ShajieFlow) tickItemUseOne(uid uint32, now int64) {
	node, copyName, ok := f.currentNode(uid)
	if !ok || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	st := a.State
	iu := node.ItemUse
	members := f.itemUseTeamMembersOn(uid, node.Quest)

	// 1) 幻化倒计时（队伍局共享）：到期且全队仍有未罩护点 → 全队刷敌对侍卫。
	if iu.Countdown != nil && st.ShajieCountdownStart > 0 && !st.ShajieCountdownFired {
		if now-st.ShajieCountdownStart >= int64(iu.Countdown.Sec) && !f.itemUseTeamToolsComplete(uid, node) {
			for _, m := range members {
				ma := f.actorOf(m)
				if ma == nil || ma.State == nil {
					continue
				}
				fs2server.SetShajieCountdownFired(ma.State, true)
				f.pushItemUseHostiles(m, node, copyName)
				f.itemUseSay(m, node, copyName, iu.Countdown.Say)
				f.persistState(m)
			}
		}
	}

	// 玩家当前位置（坐标自动入口与危险区共用）。
	x, y := st.PosX, st.PosY
	if f.PlayerPos != nil {
		if _, px, py, ok := f.PlayerPos(uid); ok {
			x, y = px, py
		}
	}

	// 2) 坐标自动入口：站在沙土漩涡内自动入土（被掘土龟拉出后可再次触发）。
	if e := iu.Entry; e != nil && e.Auto && e.State != "" && !shajieStateOn(st, e.State) {
		if chebyshev(x, y, e.X, e.Y) <= e.Radius {
			setShajieState(st, e.State, true)
			f.setUndergroundVisual(uid, true)
			for _, g := range e.Grants {
				if f.GrantItem != nil && g.Item != "" && g.Amount > 0 {
					f.GrantItem(a, g.Item, uint32(g.Amount))
				}
			}
			f.itemUseSay(uid, node, copyName, e.Say)
			f.persistState(uid)
		}
	}

	// 3) 危险区：入土状态进入掘土龟视野 → 被拉出地面（已掐计数保留）。
	if st.ShajieUnderground && !st.ShajieHazardHit {
		for _, h := range iu.Hazards {
			if chebyshev(x, y, h.X, h.Y) > h.Radius {
				continue
			}
			fs2server.SetShajieUnderground(st, false)
			fs2server.SetShajieHazardHit(st, true)
			// 被拉出沙土 → 恢复角色模型，玩家一眼看出已经露头。
			f.setUndergroundVisual(uid, false)
			f.itemUseSay(uid, node, copyName, h.Say)
			f.persistState(uid)
			break
		}
	}

	// 4) 蚌精修复（队伍局共享）：未驱赶时每 interval 秒恢复全队一个已完成的嫩芽。
	for _, r := range iu.Repairers {
		if repairerKilled(st, node.Quest, r.Key) {
			continue
		}
		if r.DisabledBy != "" && f.itemUseTeamDone(uid, node.Quest, r.DisabledBy) {
			continue
		}
		if st.ShajieRepairUnix == 0 {
			for _, m := range members {
				if ma := f.actorOf(m); ma != nil && ma.State != nil {
					fs2server.SetShajieRepairUnix(ma.State, now)
					f.persistState(m)
				}
			}
			continue
		}
		if now-st.ShajieRepairUnix < int64(r.IntervalSec) {
			continue
		}
		removed := f.removeOneItemUseDoneTeam(uid, node, r.TargetTool)
		if removed == "" {
			continue
		}
		for _, m := range members {
			ma := f.actorOf(m)
			if ma == nil || ma.State == nil {
				continue
			}
			fs2server.SetShajieBudRepaired(ma.State, true)
			fs2server.SetShajieRepairUnix(ma.State, now)
			recountItemUseBudCut(ma.State, node)
			f.showItemUseTarget(m, node, copyName, removed)
			f.persistState(m)
		}
		f.itemUseSayTeam(uid, node, copyName, r.Say)
		break
	}
}

// recountItemUseBudCut 按已完成列表重算嫩芽计数（供反馈与成就口径）。
func recountItemUseBudCut(st *fs2server.PlayerState, node fs2server.ShajieFlowNode) {
	n := int32(0)
	for _, ref := range itemUseRefs(node) {
		if ref.tool.OnUse == "bud" && itemUseDone(st, ref.tg.Key) {
			n++
		}
	}
	fs2server.SetShajieBudCut(st, n)
}
