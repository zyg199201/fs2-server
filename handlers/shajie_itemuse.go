package handlers

import (
	itembag "fs2server/internal/bag"
	summonpkg "fs2server/internal/summon"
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
		// 反查失败不再完全静默：这是「右键没反应」类报告的唯一服务端可见信号，
		// 留一行日志（低频事件），便于下次直接定位是哪只实例 id 对不上。
		log.Printf("item_use: uid=%d 383 反查失败 inst=%d（背包/宝石/装备实例均无）", st.UID, itemID)
		return
	}
	// 右键规则（兽笼 / 装备宝盒等）：确认型先弹 428，非确认型直接执行。
	// 规则表见 fs2server/item_use_rule.go；命中后不再走副本节点判定。
	if rule, ok := fs2server.RuleForItem(cType); ok {
		if rule.Confirm {
			if f.Cfg != nil {
				msg := rule.DisplayName
				if sc, isShoulong := summonpkg.ShoulongItem(cType); isShoulong {
					msg = sc.Name + "：内含" + sc.ContentsLabel() + "，确定打开吗？"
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
		runItemUseEffect(a, f.Cfg, rule, cType, int32(itemID))
		return
	}
	// 灵兽蛋：下发 412 打开单蛋面板，玩家确认后走 438 创建灵兽。
	if grow, ok := fs2server.EggItem(cType); ok {
		eggItemOpenEffect(a, f.Cfg, itemID, cType, grow)
		return
	}
	// 礼包：服务端按 gift_rewards.json 发放内容并扣礼包。
	if len(itembag.GiftRewardsFor(cType)) > 0 {
		giftEffect(a, f.Cfg, cType, int32(itemID))
		return
	}
	// 未配置内容的礼包不再静默：明确告诉玩家，GM 物品表也会标“不可用”。
	if meta, ok := itembag.ItemMetaOf(cType); ok && meta.Cat == itembag.CatGift {
		itemUseTip(a, f.Cfg, meta.Name+"暂未配置内容，服务端不会打开。")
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

	// 队伍局共享：对齐节点切换、并入队友进度。
	f.syncItemUseTeamState(a.UID, node)

	// 使用前置状态（小刃/遁袭必须在土里）。入土状态仍按人。
	if tool.Requires != "" && !shajieStateOn(st, tool.Requires) {
		f.sayItemUse(a, copyName, node, "先从海螺潜入沙土里再使用"+tool.Name+"。")
		return
	}

	// 就近匹配：在**全队未完成**的作用点里找离自己最近的那个。
	target, dist, found := f.nearestPendingTarget(st, node, tool)
	if !found {
		f.sayItemUse(a, copyName, node, "这里的"+tool.Name+"已经没有可作用的目标了。")
		return
	}
	if dist > int32(tool.Tolerance) {
		f.sayItemUse(a, copyName, node, "附近没有可作用的目标，请再靠近些。")
		return
	}

	// 命中：作用点同步给全队（状态 + 实体隐藏）。
	// 按工具组语义记账（数据驱动：pearl / bud / drive）。未显式配置 on_use 但
	// 作用点带 grade 时按珍珠处理（兼容旧数据）。
	onUse := tool.OnUse
	if onUse == "" && target.Grade != "" {
		onUse = "pearl"
	}
	f.applyItemUseDoneTeam(a.UID, node, copyName, target, onUse)
	// 真眼识破（玲珑塔）：达成一次就戳瞎本节点巡逻 N 秒。
	if tool.BlindPatrols > 0 {
		f.blindPatrolsFor(a.UID, node.Quest, tool.BlindPatrols)
	}

	// 达成全部必需作用点 → 全队完成或自动领奖（M004 龙女侍卫）。
	if f.itemUseTeamToolsComplete(a.UID, node) {
		if node.ItemUse.RewardEntity != nil {
			// 原版口径（info_task_item RW01044）：避水珠用完就获得冰晶，
			// 不再要求额外点一次龙女侍卫。集满即自动发奖并完成节点。
			f.claimItemUseReward(a, node, copyName)
			return
		}
		f.completeItemUseNode(a, node, copyName)
		return
	}
	f.itemUseSayTeam(a.UID, node, copyName, tool.Name+"生效了。")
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
	fs2server.AppendShajieItemDone(st, key)
}

// completeItemUseNode 完成 item_use 节点：发完成奖励 + 刷完成实体 + 全队推进任务链。
func (f *ShajieFlow) completeItemUseNode(a *fs2server.PlayerActor, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || a == nil || node.ItemUse == nil {
		return
	}
	iu := node.ItemUse
	members := f.itemUseTeamMembersOn(a.UID, node.Quest)
	scene := f.stageSceneOf(copyName)

	for _, m := range members {
		ma := f.actorOf(m)
		if ma == nil || ma.State == nil {
			continue
		}
		// 完成发放（**只在完成时发一次**，全队每人各一份）。
		for _, g := range iu.CompleteGrants {
			if f.GrantItem != nil && g.Item != "" && g.Amount > 0 {
				f.GrantItem(ma, g.Item, uint32(g.Amount))
			}
		}
		// 完成刷实体（如 M004 的龙女侍卫）：按人派生 id。
		if len(iu.CompleteSpawn) > 0 && f.PushEntities != nil && scene != 0 {
			ents := make([]fs2server.ShajieStageEntity, 0, len(iu.CompleteSpawn))
			for i, e := range iu.CompleteSpawn {
				ents = append(ents, fs2server.ShajieStageEntity{
					ID:     fs2server.ShajiePerPlayerEntityID(scene, f.stageSlotOf(m), 100+i),
					Name:   e.Name,
					Title:  e.Title,
					Icon:   e.Icon,
					X:      e.X,
					Y:      e.Y,
					Action: fs2server.ShajieEntityTalk,
					Say:    e.Say,
				})
			}
			f.PushEntities(m, scene, ents)
		}
	}

	// item_use 也走全队推进：任一队员完成，所有队员任务栏同步完成。
	f.completeNode(a.UID, node)
	for _, m := range members {
		f.SaveState(m)
	}
}

// claimItemUseReward 发放 item_use 节点的领奖实体奖励并完成节点（全队共享）。
//
// 两条入口共用：
//   - 集满最后一个作用点时自动调用（原版避水珠口径，用户预期）；
//   - 重登/重进场景后工具已全部达成时，点龙女侍卫领取（兜底）。
//
// 同一节点只发一次（ShajieRewardQuest 记账）；奖励发给仍在节点的每个队员。
func (f *ShajieFlow) claimItemUseReward(a *fs2server.PlayerActor, node fs2server.ShajieFlowNode, copyName string) bool {
	if f == nil || a == nil || a.State == nil || node.ItemUse == nil {
		return false
	}
	e := node.ItemUse.RewardEntity
	if e == nil {
		return false
	}
	members := f.itemUseTeamMembersOn(a.UID, node.Quest)
	claimed := false
	for _, m := range members {
		ma := f.actorOf(m)
		if ma == nil || ma.State == nil {
			continue
		}
		st := ma.State
		if st.ShajieRewardQuest != node.Quest {
			for _, g := range e.Grants {
				if f.GrantItem != nil && g.Item != "" && g.Amount > 0 {
					f.GrantItem(ma, g.Item, uint32(g.Amount))
				}
			}
			fs2server.SetShajieRewardQuest(st, node.Quest)
			claimed = true
		}
		if e.Say != "" && f.Say != nil {
			// 用玩家自己当说话人：领奖实体随后会被节点推进撤掉，避免话术跟着消失。
			f.Say(m, int32(m), e.Say, 3)
		}
	}
	if !claimed {
		return false
	}
	f.completeItemUseNode(a, node, copyName)
	return true
}

// sayItemUse 在副本内给一句权威话术。
func (f *ShajieFlow) sayItemUse(a *fs2server.PlayerActor, copyName string, node fs2server.ShajieFlowNode, msg string) {
	if f.Say == nil || a == nil || a.State == nil {
		return
	}
	// 用入口实体（若已生成）的 id 当说话人；坐标自动入口没有实体，退回玩家自己。
	npcID := f.itemUseEntryEntityID(a.UID, node)
	if npcID == 0 {
		npcID = int32(a.UID)
	}
	f.Say(a.UID, npcID, msg, 3)
}

// itemUseEntryEntityID 取该玩家当前 item_use 节点的入口实体 id（0 = 无入口实体）。
//
// 实体 id 是**按人派生**的（ShajiePerPlayerEntityID(scene, slot, subIndex)），
// 所以必须用与生成时相同的口径重算，不能用固定值。
func (f *ShajieFlow) itemUseEntryEntityID(uid uint32, node fs2server.ShajieFlowNode) int32 {
	if node.ItemUse == nil || node.ItemUse.Entry == nil || node.ItemUse.Entry.Auto {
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
//
// **必须走 bagCurrentRef 全量反查**（普通堆/宝石/新装备实例三层），不能用
// st.ItemInst —— 它是 cType→单个 InstID 的兼容映射（recomputeItemTotals 只记
// slot 最小的堆），同 cType 占多格时（iMaxAmount=1 每盒一堆）其余格的实例 id
// 反查必然失败。383 主链路对反查失败是静默 return，玩家感知就是「右键没反应，
// 开了别的格子之后这个才开得动」（2026-12-08 用户实测：两个装备宝盒只有一格
// 能右键，ID 100008）。旧宝盒 608、兽笼 466 确认链路同病。
func lookupItemType(st *fs2server.PlayerState, instID int32) string {
	if st == nil || instID <= 0 {
		return ""
	}
	if _, ref, found := bagCurrentRef(st, uint32(instID)); found {
		return ref.CType
	}
	// 兜底：ItemInst 兼容映射（覆盖未入背包栏位索引的边缘情况，如老档直写）。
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
