package handlers

import (
	"fs2server"
)

// shajie_itemuse_team.go —— item_use 节点的队伍局共享进度。
//
// 原实现（A9）把作用点、计数、倒计时都放在 PlayerState 上按人独立。
// 2026-12-09 用户要求改为全队共享：任一队员割断嫩芽/驱赶蚌精/罩住幻化点，
// 其余队员界面立即同步（实体消失、任务推进）。
//
// 做法：以「当前停在同一个 item_use 节点的队员」为集合，作用点取并集，
// 计数取全队一致值，回写到每个人的 PlayerState；物理实体仍按人 id 派生，
// 消失/重新显示时对每个队员各发一次。

// itemUseTeamMembersOn 返回当前停在 node.Quest 这个 item_use 节点的队伍成员。
func (f *ShajieFlow) itemUseTeamMembersOn(uid uint32, quest string) []uint32 {
	if f == nil {
		return []uint32{uid}
	}
	out := make([]uint32, 0, fs2server.ShajiePerPlayerSlotCount)
	for _, m := range f.stageMembers(f.stageKeyOf(uid)) {
		if q, ok := f.currentQuest(m); ok && q.ID == quest {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		out = append(out, uid)
	}
	return out
}

// itemUseTeamStatesOn 取上述成员的 PlayerState。
func (f *ShajieFlow) itemUseTeamStatesOn(uid uint32, quest string) []*fs2server.PlayerState {
	members := f.itemUseTeamMembersOn(uid, quest)
	out := make([]*fs2server.PlayerState, 0, len(members))
	for _, m := range members {
		if a := f.actorOf(m); a != nil && a.State != nil {
			out = append(out, a.State)
		}
	}
	return out
}

// itemUseTeamDone 判断作用点是否已被队伍中任一成员完成。
func (f *ShajieFlow) itemUseTeamDone(uid uint32, quest, key string) bool {
	for _, st := range f.itemUseTeamStatesOn(uid, quest) {
		if itemUseDone(st, key) {
			return true
		}
	}
	return false
}

// itemUseTeamToolsComplete 按队伍并集判断工具组是否全部达成。
func (f *ShajieFlow) itemUseTeamToolsComplete(uid uint32, node fs2server.ShajieFlowNode) bool {
	if node.ItemUse == nil {
		return false
	}
	done := map[string]bool{}
	for _, st := range f.itemUseTeamStatesOn(uid, node.Quest) {
		for _, k := range st.ShajieItemDone {
			done[k] = true
		}
	}
	n, required := 0, 0
	for _, ref := range itemUseRefs(node) {
		if ref.tool.Optional {
			continue
		}
		required++
		if done[ref.tg.Key] {
			n++
		}
	}
	if required == 0 {
		return false
	}
	if node.ItemUse.Count > 0 {
		return int32(n) >= node.ItemUse.Count
	}
	return n == required
}

// syncItemUseTeamState 对齐队伍局进度：节点切换清空、并集回写、计数一致。
// 进入 item_use 节点时调用（每个队员进图都会走一次，天然完成重登恢复）。
func (f *ShajieFlow) syncItemUseTeamState(uid uint32, node fs2server.ShajieFlowNode) {
	if f == nil || node.ItemUse == nil {
		return
	}
	states := f.itemUseTeamStatesOn(uid, node.Quest)
	if len(states) == 0 {
		return
	}
	for _, st := range states {
		if st.ShajieItemQuest == node.Quest {
			continue
		}
		// 节点切换：清掉上一节点的作用点进度；珍珠累计与 ItemBig 跨节点保留。
		fs2server.SetShajieItemQuest(st, node.Quest)
		fs2server.ResetShajieItemNode(st)
	}
	f.normalizeItemUseTeam(uid, node, false, false, f.clock().Unix())
}

// normalizeItemUseTeam 把并集进度与计数写回全队。
// newPearl/newBig 表示本次新增了一个珍珠完成点（用于累计计数）。
func (f *ShajieFlow) normalizeItemUseTeam(uid uint32, node fs2server.ShajieFlowNode, newPearl, newBig bool, now int64) {
	states := f.itemUseTeamStatesOn(uid, node.Quest)
	if len(states) == 0 {
		return
	}
	done := map[string]bool{}
	for _, st := range states {
		for _, k := range st.ShajieItemDone {
			done[k] = true
		}
	}
	ordered := make([]string, 0, len(done))
	for _, ref := range itemUseRefs(node) {
		if done[ref.tg.Key] {
			ordered = append(ordered, ref.tg.Key)
		}
	}
	pearl, start := int32(0), int64(0)
	cdStart, repair := int64(0), int64(0)
	big, fired, budRep, reward := false, false, false, false
	for _, st := range states {
		if st.ShajiePearlCount > pearl {
			pearl = st.ShajiePearlCount
		}
		if st.ShajiePearlStartUnix > 0 && (start == 0 || st.ShajiePearlStartUnix < start) {
			start = st.ShajiePearlStartUnix
		}
		if st.ShajieItemBig {
			big = true
		}
		if st.ShajieCountdownStart > 0 && (cdStart == 0 || st.ShajieCountdownStart < cdStart) {
			cdStart = st.ShajieCountdownStart
		}
		if st.ShajieCountdownFired {
			fired = true
		}
		if st.ShajieRepairUnix > 0 && (repair == 0 || st.ShajieRepairUnix < repair) {
			repair = st.ShajieRepairUnix
		}
		if st.ShajieBudRepaired {
			budRep = true
		}
		if st.ShajieRewardQuest == node.Quest {
			reward = true
		}
	}
	if newPearl {
		pearl++
		if start == 0 {
			start = now
		}
	}
	if newBig {
		big = true
	}
	for _, st := range states {
		fs2server.SetShajieItemQuest(st, node.Quest)
		fs2server.SetShajieItemDone(st, append([]string(nil), ordered...))
		fs2server.SetShajieItemCount(st, int32(len(ordered)))
		fs2server.SetShajiePearlCount(st, pearl)
		fs2server.SetShajiePearlStartUnix(st, start)
		fs2server.SetShajieItemBig(st, big)
		fs2server.SetShajieCountdownStart(st, cdStart)
		fs2server.SetShajieCountdownFired(st, fired)
		fs2server.SetShajieRepairUnix(st, repair)
		fs2server.SetShajieBudRepaired(st, budRep)
		if reward {
			fs2server.SetShajieRewardQuest(st, node.Quest)
		}
		recountItemUseBudCut(st, node)
	}
}

// applyItemUseDoneTeam 一个作用点完成 → 同步全队状态并撤掉所有人的该实体。
func (f *ShajieFlow) applyItemUseDoneTeam(uid uint32, node fs2server.ShajieFlowNode, copyName string, target *fs2server.ShajieFlowTarget, onUse string) {
	if f == nil || target == nil || node.ItemUse == nil {
		return
	}
	members := f.itemUseTeamMembersOn(uid, node.Quest)
	wasDone := false
	for _, m := range members {
		if a := f.actorOf(m); a != nil && a.State != nil && itemUseDone(a.State, target.Key) {
			wasDone = true
			break
		}
	}
	for _, m := range members {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		st := a.State
		if st.ShajieItemQuest != node.Quest {
			fs2server.SetShajieItemQuest(st, node.Quest)
			fs2server.SetShajieItemDone(st, nil)
			fs2server.SetShajieItemCount(st, 0)
		}
		f.markTargetDone(st, target.Key)
	}
	for _, m := range members {
		f.hideItemUseTarget(m, node, copyName, target.Key)
	}
	newPearl := !wasDone && onUse == "pearl"
	newBig := !wasDone && target.Grade == fs2server.ShajieTargetBig
	f.normalizeItemUseTeam(uid, node, newPearl, newBig, f.clock().Unix())
	for _, m := range members {
		f.persistState(m)
	}
}

// removeOneItemUseDoneTeam 从全队已完成列表里移除指定工具组的一个作用点。
func (f *ShajieFlow) removeOneItemUseDoneTeam(uid uint32, node fs2server.ShajieFlowNode, toolItem string) string {
	members := f.itemUseTeamMembersOn(uid, node.Quest)
	key := ""
	for _, m := range members {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		st := a.State
		for i := len(st.ShajieItemDone) - 1; i >= 0 && key == ""; i-- {
			k := st.ShajieItemDone[i]
			for _, ref := range itemUseRefs(node) {
				if ref.tg.Key == k && ref.tool.Item == toolItem {
					key = k
					break
				}
			}
		}
		if key != "" {
			break
		}
	}
	if key == "" {
		return ""
	}
	for _, m := range members {
		a := f.actorOf(m)
		if a == nil || a.State == nil {
			continue
		}
		st := a.State
		rest := st.ShajieItemDone[:0]
		for _, k := range st.ShajieItemDone {
			if k != key {
				rest = append(rest, k)
			}
		}
		fs2server.SetShajieItemDone(st, rest)
		if st.ShajieItemCount > 0 {
			fs2server.DecShajieItemCount(st)
		}
		recountItemUseBudCut(st, node)
	}
	return key
}

// itemUseSayTeam 给全队发一句同样的喊话。
func (f *ShajieFlow) itemUseSayTeam(uid uint32, node fs2server.ShajieFlowNode, copyName, msg string) {
	for _, m := range f.itemUseTeamMembersOn(uid, node.Quest) {
		f.itemUseSay(m, node, copyName, msg)
	}
}
