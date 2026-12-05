package handlers

import (
	"log"

	"fs2server"
)

// shajie_itemuse.go —— item_use 节点的运行时逻辑（383 道具使用 → 就近匹配 → 计数推进）。
//
// 【判定口径：就近匹配 + 单一容差（A12）】
// 服务端坐标 st.PosX/st.PosY 的唯一来源是 37 包按 FS2_MOVE_STEP 推算的**近似值**
// （见 quest.go applyMovePath 的注释：「不追逐格精确」），寻路途中可能偏移十几格。
// 若按「半径内唯一命中」判定，玩家明明站在沙堆旁却会反复挖不出来。
// 因此改为：取**最近的未完成作用点**，只要距离 ≤ 该工具的 tolerance 就算命中。
//
// 【为什么只能就近匹配】
// 383 的第二值不是作用目标（背包右键恒为 0、快捷栏点击传自己 uid），
// 且任务物品表没有 use_type 字段 → 客户端走不到「选目标」分支。
// 服务端拿不到「玩家想对哪个点用」，只能按坐标推断。
//
// 【作用点间隔硬约束】
// 同一节点内任意两个作用点的间隔必须 ≥ 2×tolerance（启动期校验已拦下），
// 否则玩家走向 A 点时可能被判成 B 点。

// OnItemUse 处理 383：玩家使用了一个道具。
func (f *ShajieFlow) OnItemUse(a *fs2server.PlayerActor, itemID int32) {
	if f == nil || a == nil || a.State == nil {
		return
	}
	st := a.State
	cType := lookupItemType(st, itemID)
	if cType == "" {
		return
	}
	// 右键规则（兽笼 / 装备宝盒等）：确认型先弹 428，非确认型直接执行。
	// 规则表见 fs2server/item_use_rule.go；命中后不再走副本节点判定。
	if rule, ok := fs2server.RuleForItem(cType); ok {
		if rule.Confirm {
			if f.Cfg != nil {
				msg := rule.DisplayName
				if sc, isShoulong := fs2server.ShoulongItem(cType); isShoulong {
					msg = sc.Name + "：内含" + sc.Race + "灵兽宝宝，确定打开吗？"
				}
				if msg == "" {
					msg = "确定打开吗？"
				}
				if fi := f.Cfg.ByName("rpc_client_use_shoulong"); fi != nil {
					if err := Send(a, f.Cfg, fi.ID, []interface{}{itemID, msg}); err != nil {
						log.Printf("shajie_itemuse: 428 确认框失败 uid=%d: %v", st.UID, err)
					}
				}
			}
			return
		}
		runItemUseEffect(a, f.Cfg, rule, cType)
		return
	}
	node, copyName, ok := f.currentNode(a.UID)
	if !ok || node.Kind != fs2server.ShajieNodeItemUse || node.ItemUse == nil {
		return
	}

	// 找到该道具对应的工具组。
	var tool *fs2server.ShajieFlowTool
	for i := range node.ItemUse.Tools {
		if node.ItemUse.Tools[i].Item == cType {
			tool = &node.ItemUse.Tools[i]
			break
		}
	}
	if tool == nil {
		// 此节点不需要这个道具：静默忽略（不回话术，避免刷屏）。
		return
	}

	// 换节点时清零按人计数。
	if st.ShajieItemQuest != node.Quest {
		st.ShajieItemQuest = node.Quest
		st.ShajieItemDone = nil
		st.ShajieItemCount = 0
	}

	// 就近匹配：在**未完成**的作用点里找最近的那个。
	target, dist, found := f.nearestPendingTarget(st, node, tool)
	if !found {
		f.sayItemUse(a, copyName, node, "这里的"+tool.Name+"已经没有可作用的目标了。")
		return
	}
	if dist > int32(tool.Tolerance) {
		f.sayItemUse(a, copyName, node, "附近没有可作用的目标，请再靠近些。")
		return
	}

	// 命中：置位该作用点（按人）。
	f.markTargetDone(st, target.Key)
	st.ShajieItemCount++
	if target.Grade == fs2server.ShajieTargetBig {
		st.ShajieItemBig = true
	}

	// 达成次数达标 → 节点完成。
	need := node.ItemUse.Count
	if need <= 0 {
		need = int32(len(tool.Targets))
	}
	if st.ShajieItemCount >= need {
		f.completeItemUseNode(a, node, copyName)
		return
	}
	f.sayItemUse(a, copyName, node, tool.Name+"生效了（"+itoa(st.ShajieItemCount)+"/"+itoa(need)+"）。")
	f.SaveState(a.UID)
}

// nearestPendingTarget 找最近的未完成作用点，返回它与切比雪夫距离。
func (f *ShajieFlow) nearestPendingTarget(st *fs2server.PlayerState, node fs2server.ShajieFlowNode, tool *fs2server.ShajieFlowTool) (*fs2server.ShajieFlowTarget, int32, bool) {
	done := make(map[string]bool, len(st.ShajieItemDone))
	for _, k := range st.ShajieItemDone {
		done[k] = true
	}
	var best *fs2server.ShajieFlowTarget
	bestDist := int32(-1)
	for i := range tool.Targets {
		tg := &tool.Targets[i]
		if done[tg.Key] {
			continue
		}
		d := chebyshev(st.PosX, st.PosY, tg.X, tg.Y)
		if bestDist < 0 || d < bestDist {
			best = tg
			bestDist = d
		}
	}
	if best == nil {
		return nil, 0, false
	}
	return best, bestDist, true
}

// markTargetDone 置位一个作用点（按人，追加到已完成列表）。
func (f *ShajieFlow) markTargetDone(st *fs2server.PlayerState, key string) {
	for _, k := range st.ShajieItemDone {
		if k == key {
			return
		}
	}
	st.ShajieItemDone = append(st.ShajieItemDone, key)
}

// completeItemUseNode 完成 item_use 节点：发完成奖励 + 刷完成实体 + 推进任务链。
func (f *ShajieFlow) completeItemUseNode(a *fs2server.PlayerActor, node fs2server.ShajieFlowNode, copyName string) {
	iu := node.ItemUse

	// 完成发放（**只在完成时发一次**，不是每次达成都发 —— 否则 M004 会发 3 颗冰晶）。
	for _, g := range iu.CompleteGrants {
		if f.GrantItem != nil {
			f.GrantItem(a, g.Item, uint32(g.Amount))
		}
	}
	// 完成刷实体（如 M004 的龙女侍卫）：按人派生 id。
	if len(iu.CompleteSpawn) > 0 && f.PushEntities != nil {
		ents := make([]fs2server.ShajieStageEntity, 0, len(iu.CompleteSpawn))
		for i, e := range iu.CompleteSpawn {
			ents = append(ents, fs2server.ShajieStageEntity{
				ID:     fs2server.ShajiePerPlayerEntityID(f.stageSceneOf(copyName), f.stageSlotOf(a.UID), 100+i),
				Name:   e.Name,
				Title:  e.Title,
				Icon:   e.Icon,
				X:      e.X,
				Y:      e.Y,
				Action: fs2server.ShajieEntityTalk,
				Say:    e.Say,
			})
		}
		f.PushEntities(a.UID, f.stageSceneOf(copyName), ents)
	}

	f.completeNode(a.UID, node)
	f.SaveState(a.UID)
}

// sayItemUse 在副本内给一句权威话术。
func (f *ShajieFlow) sayItemUse(a *fs2server.PlayerActor, copyName string, node fs2server.ShajieFlowNode, msg string) {
	if f.Say == nil || a == nil || a.State == nil {
		return
	}
	// 用入口实体（若已生成）的 id 当说话人；没有入口实体就不说（避免报错）。
	npcID := f.itemUseEntryEntityID(a.UID, node)
	if npcID == 0 {
		return
	}
	f.Say(a.UID, npcID, msg, 3)
}

// itemUseEntryEntityID 取该玩家当前 item_use 节点的入口实体 id（0 = 无入口实体）。
//
// 实体 id 是**按人派生**的（ShajiePerPlayerEntityID(scene, slot, subIndex)），
// 所以必须用与生成时相同的口径重算，不能用固定值。
func (f *ShajieFlow) itemUseEntryEntityID(uid uint32, node fs2server.ShajieFlowNode) int32 {
	if node.ItemUse == nil || node.ItemUse.Entry == nil {
		return 0
	}
	scene := f.stageSceneOf(f.questCopyName(uid))
	if scene == 0 {
		return 0
	}
	slot := f.stageSlotOf(uid)
	return fs2server.ShajiePerPlayerEntityID(scene, slot, 0)
}

// questCopyName 取 uid 当前任务链所属副本名（空串 = 不在副本）。
func (f *ShajieFlow) questCopyName(uid uint32) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.questCopy[uid]
}

// lookupItemType 反查道具实例 id → 道具类型串。
func lookupItemType(st *fs2server.PlayerState, instID int32) string {
	if st == nil || instID <= 0 {
		return ""
	}
	for cType, id := range st.ItemInst {
		if int32(id) == instID {
			return cType
		}
	}
	return ""
}

// chebyshev 见 shajie_ai.go（格坐标切比雪夫距离，与 reach 区域、监斩区同口径）。

// itoa 小工具（避免为一句话引入 strconv 依赖）。
func itoa(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// logItemUse 记一条 383 处理日志（调试用）。
func logItemUse(uid uint32, itemID int32, cType string, msg string) {
	log.Printf("shajie: uid=%d 383 item=%d type=%s %s", uid, itemID, cType, msg)
}
