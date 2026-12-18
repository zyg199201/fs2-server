package fs2server

// team_exit.go —— 队长转移/离队/飞行清理（由 team.go 拆分，仅文件组织调整，语义不变）。

import (
	"sort"
	"time"
)

// TransferLeaderOnTempLeave 副本内暂离时的队长移交（SHJ-EXIT-002，用户拍板口径）。
//
// 规则：队长暂离 → 队长权限交给「2P」，即**成员格顺序（pos 0..4）里第一个
// 在线且未暂离的成员**；一个都没有时退回第一个其他成员（按 pos 序，不看状态）；
// 队伍只剩自己时不做改动。
//
// 与 TransferLeaderOnExit 的区别：那个是战斗逃跑/掉线，成员等价、走 map 迭代序；
// 这里必须**按 pos 定序**且优先"在线 + 未暂离"，否则会把队长位交给一个也在
// 暂离或已掉线的人 —— 客户端对队长禁用暂离按钮，队长位空了整队就没人能起票。
//
// 三段式（两把锁绝不嵌套）：tm.mu 下取队伍指针即释放 → team.mu 下取候选快照
// 即释放 → 锁外查 World 在线 → team.mu 下复核并写入。
// 返回 (新队长 uid, 是否发生了转让)。
func (tm *TeamManager) TransferLeaderOnTempLeave(uid uint32) (uint32, bool) {
	team := tm.teamOf(uid)
	if team == nil {
		return 0, false
	}
	type candidate struct {
		uid   uint32
		state int32
	}
	team.mu.Lock()
	if team.LeaderUID != uid {
		team.mu.Unlock()
		return 0, false
	}
	ids := team.memberUIDsLocked() // pos 序，与 339/341/648 的成员格同源
	cands := make([]candidate, 0, len(ids))
	for _, id := range ids {
		if id == uid {
			continue
		}
		state := int32(TeamMemberNormal)
		if m := team.Members[id]; m != nil {
			state = m.State
		}
		cands = append(cands, candidate{uid: id, state: state})
	}
	team.mu.Unlock()
	if len(cands) == 0 {
		return 0, false
	}
	// 兜底：第一个其他成员（pos 序）。有"在线且未暂离"的成员时优先给它。
	pick := cands[0].uid
	for _, c := range cands {
		if c.state != TeamMemberNormal {
			continue
		}
		if tm.World != nil && tm.World.ByUID(c.uid) == nil {
			continue // 掉线/未注册：没有下行出口，交给他等于队长位空转
		}
		pick = c.uid
		break
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	// 复核：取快照到写回之间可能并发退队/转让，条件不成立就放弃，不写脏数据。
	if team.LeaderUID != uid || team.Members[pick] == nil {
		return 0, false
	}
	team.LeaderUID = pick
	return pick, true
}

// TransferLeader 把队长位指定转给 targetUID（659 rpc_server_group_set_leader）。
// 与 TransferLeaderOnExit 的区别：那个是战斗逃跑/掉线时转给任意成员，不接受目标；
// 杀劫团面板的"设为团长"必须转到玩家点选的具体 uid，故单列一个带目标的方法。
//
// 校验：leaderUID 必须是当前队长、targetUID 必须在本队且不是本人。三段式与
// HandleKick 同款——tm.mu 下取指针即释放，team.mu 下读写，不嵌套、不外调。
// 返回是否发生了转让。
func (tm *TeamManager) TransferLeader(leaderUID, targetUID uint32) bool {
	team := tm.teamOf(leaderUID)
	if team == nil {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if team.LeaderUID != leaderUID || targetUID == leaderUID {
		return false
	}
	if team.Members[targetUID] == nil {
		return false // 目标不在本队
	}
	team.LeaderUID = targetUID
	return true
}

// MemberAtPos 返回 uid 所在队伍里 Pos==pos 的成员 uid（0..4 槽位）。
// 供 358 换位与 361 增益查询做槽位校验；不在队伍/槽位空返回 false。
func (tm *TeamManager) MemberAtPos(uid uint32, pos int32) (uint32, bool) {
	team := tm.teamOf(uid)
	if team == nil {
		return 0, false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	for id, m := range team.Members {
		if m != nil && m.Pos == pos {
			return id, true
		}
	}
	return 0, false
}

// SwapMemberPos 交换队长队伍里两个成员槽位（358 team_change_pos）。
// 客户端只允许队长操作；from/to 是已减 1 的 0..4 槽位。校验：调用者是队长、
// teamid 匹配、两槽位不同且都有成员。三段式：tm.mu 取指针即释放，team.mu 下改。
func (tm *TeamManager) SwapMemberPos(leaderUID, teamID uint32, from, to int32) bool {
	team := tm.teamOf(leaderUID)
	if team == nil || team.ID != teamID {
		return false
	}
	if from < 0 || from >= TeamMaxSize || to < 0 || to >= TeamMaxSize || from == to {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if team.LeaderUID != leaderUID {
		return false
	}
	var src, dst *TeamMember
	for _, m := range team.Members {
		if m == nil {
			continue
		}
		switch m.Pos {
		case from:
			src = m
		case to:
			dst = m
		}
	}
	if src == nil || dst == nil {
		return false
	}
	src.Pos, dst.Pos = to, from
	return true
}

// UpdateTeamInfo 队长修改队伍名称与任务类型（359 team_change_team_task_info）。
// 名称去空格与非空/长度校验在 handler 层完成，这里只做队长校验与落库。
func (tm *TeamManager) UpdateTeamInfo(leaderUID uint32, name string, mainType, subType int32) bool {
	team := tm.teamOf(leaderUID)
	if team == nil {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if team.LeaderUID != leaderUID {
		return false
	}
	team.Name = name
	team.MainType = mainType
	team.SubType = subType
	return true
}

// HandleKick 队长踢人（352 rpc_server_kick_member）。
// 只有队长能踢、不能踢自己（自己退出走 353 HandleLeave，语义不同）；
// 被踢者必非队长，因此不存在 HandleLeave 的队长转让分支，队伍也不会因
// 踢人变空（队长始终在队内）。三段式与 HandleLeave 同款：team.mu 下改
// 成员表，tm.mu 下清注册表，两把锁不嵌套。
func (tm *TeamManager) HandleKick(leaderUID, targetUID uint32) bool {
	team := tm.teamOf(leaderUID)
	if team == nil || team.LeaderUID != leaderUID || targetUID == leaderUID {
		return false
	}
	team.mu.Lock()
	if team.Members[targetUID] == nil {
		team.mu.Unlock()
		return false // 不是本队成员（含重复踢、已退队）
	}
	delete(team.Members, targetUID)
	team.mu.Unlock()
	tm.removeFromRegistry(team, targetUID, false)
	return true
}

// HandleTempLeave 成员暂离（364 rpc_server_temp_leave，S1-15）。
// State 置 TeamMemberTempLeave；成员仍在 Members 里、位置照常由 UpdateMemberPos
// 跟踪（暂离者保持在线、坐标不动）。幂等：已是暂离状态同样返回 true——
// 重复点击无害，刷新广播照发。
func (tm *TeamManager) HandleTempLeave(uid uint32) bool {
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	m := team.Members[uid]
	if m == nil {
		team.mu.Unlock()
		return false
	}
	m.State = TeamMemberTempLeave
	team.mu.Unlock()
	return true
}

// SetTempLeave 直接把 uid 的队伍成员状态拨到正常/暂离（S4-6/7 战斗退出）。
// 战斗逃跑/掉线要保留队伍关系但显示暂离，复用 HandleTempLeave 的状态语义，
// 但**不经 364 handler**（那条链路带 342/339/291 广播与"战斗中拒绝"校验）。
// 三段式：tm.mu 下只取队伍指针即释放，team.mu 下改成员，不嵌套、不外调。
// true=暂离（-1），false=正常（0）。不在队伍返回 false。
func (tm *TeamManager) SetTempLeave(uid uint32, leave bool) bool {
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	m := team.Members[uid]
	if m == nil {
		return false
	}
	if leave {
		m.State = TeamMemberTempLeave
	} else {
		m.State = TeamMemberNormal
	}
	return true
}

// HandleCallBackMember 队长召回暂离成员（344 rpc_server_call_back_member，S1-16）。
// 仅队长可发、目标须是本队成员且处于暂离状态，成功即把目标 State 拨回正常。
// 战斗校验在 handler 层经注入的 IsInBattle 回调完成（TeamManager 不持 Server）。
func (tm *TeamManager) HandleCallBackMember(leaderUID, targetUID uint32) bool {
	team := tm.teamOf(leaderUID)
	if team == nil || team.LeaderUID != leaderUID {
		return false
	}
	team.mu.Lock()
	m := team.Members[targetUID]
	if m == nil || m.State != TeamMemberTempLeave {
		team.mu.Unlock()
		return false
	}
	m.State = TeamMemberNormal
	team.mu.Unlock()
	return true
}

// HandleReturnTeam 暂离成员自行归队（356 rpc_server_return_team，S1-17）。
// 须处于暂离状态；不做距离校验（客户端 return_team_panel 自己跟随到队长身边才发），
// 也不切场景——成员位置就是他当前所在位置。
func (tm *TeamManager) HandleReturnTeam(uid uint32) bool {
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	m := team.Members[uid]
	if m == nil || m.State != TeamMemberTempLeave {
		team.mu.Unlock()
		return false
	}
	m.State = TeamMemberNormal
	team.mu.Unlock()
	return true
}

// HandleAccept 队伍成员 fromUID 批准 targetUID 的加入请求。
// targetUID 必须有**未过期的待审批申请**（363 写入、349 惰性清过期）——
// 351 免审批直入的成员不在 Pending 里，343 不能把他们二次"接"进来。
//
// 死锁修复：先 team.mu 下只删 Pending 并释放，再**单独**调 HandleJoin。
// brief 的原始写法是在持有 team.mu 时调 HandleJoin，而 HandleJoin 第 2 步
// 又要 team.mu（同一个 team 对象）→ sync.Mutex 不可重入 → 死锁。
// 现在两条路径都是"team.mu 内不外调任何其他 handler"。
func (tm *TeamManager) HandleAccept(fromUID, targetUID uint32) bool {
	team := tm.teamOf(fromUID)
	if team == nil {
		return false
	}
	team.mu.Lock()
	if _, ok := team.Pending[targetUID]; !ok {
		team.mu.Unlock()
		return false // 无有效申请（没申请过 / 已过期被惰性清理）
	}
	delete(team.Pending, targetUID)
	team.mu.Unlock()
	// 实际入队走 HandleJoin 的完整校验（上限、是否已在队、是否在线）
	return tm.HandleJoin(targetUID, fromUID)
}

// HandleRefuse 队伍成员 fromUID 拒绝 targetUID 的加入请求。
// 与 HandleAccept 同样不嵌套：删完 Pending 即返回，不外调任何 handler。
func (tm *TeamManager) HandleRefuse(fromUID, targetUID uint32) {
	team := tm.teamOf(fromUID)
	if team == nil {
		return
	}
	team.mu.Lock()
	delete(team.Pending, targetUID)
	team.mu.Unlock()
}

// AddPending 申请入队（363 team_try_join_team）：把 uid 记入队伍待审批表，
// 等队长 343 accept / 355 refuse。校验：队伍存在、未满、uid 不在任何队伍、
// 不在本队、未重复申请。uid 在别的队伍也直接拒（与 HandleJoin 段 1 同口径）。
// 写入只动 Pending，不与 Members/registry 交互，无跨表竞态面；
// 就算与并发入队交错，后续 HandleJoin 自身的校验会兜底拒绝。
func (tm *TeamManager) AddPending(teamID, uid uint32) bool {
	tm.mu.Lock()
	_, inTeam := tm.byUID[uid]
	team := tm.teams[teamID]
	tm.mu.Unlock()
	if inTeam || team == nil {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if len(team.Members) >= TeamMaxSize {
		return false
	}
	if _, ok := team.Members[uid]; ok {
		return false
	}
	if _, ok := team.Pending[uid]; ok {
		return false // 重复申请：保留首次时间戳，不刷新时效
	}
	team.Pending[uid] = time.Now()
	return true
}

// PendingList 队长的待审批申请（349 get_req_list）：惰性清理过期项
// （TeamInviteTimeout），剩余申请按 uid 升序稳定输出（列表不闪序）。
func (tm *TeamManager) PendingList(leaderUID uint32) []uint32 {
	team := tm.teamOf(leaderUID)
	if team == nil {
		return nil
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	cut := time.Now().Add(-TeamInviteTimeout)
	ids := make([]uint32, 0, len(team.Pending))
	for uid, ts := range team.Pending {
		if ts.Before(cut) {
			delete(team.Pending, uid) // 过期申请顺带清掉，accept/refuse 不会误接
			continue
		}
		ids = append(ids, uid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ClearPending 清空队长的待审批表（346 clear_req_list）。
func (tm *TeamManager) ClearPending(leaderUID uint32) {
	team := tm.teamOf(leaderUID)
	if team == nil {
		return
	}
	team.mu.Lock()
	team.Pending = map[uint32]time.Time{}
	team.mu.Unlock()
}

// TeamCount 当前存在的队伍数。诊断用：360 列表为空时，用它与
// FetchTeamPage 的应答条目数区分"根本没有队伍"与"被 main/sub 过滤掉了"。
func (tm *TeamManager) TeamCount() int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return len(tm.teams)
}

// FetchTeamPage 组队列表（360 team_fetch_page）：按 main/sub 类型过滤的
// 可申请队伍条目（338 下行的 team_task_info_t[]）。返回 []interface{}（元素为
// map）以直配 proto 的 packStruct/toSlice（[]map 不在 toSlice 的转换表里）。
// 口径：mainType/subType 传 0 = 不过滤；**满员队伍也上架**（客户端有
// teamUserCnt 可渲染 x/5，申请被 AddPending 的满员校验拒掉），是否灰按钮归客户端；
// 队伍按 teamid 升序稳定输出；leaderName 从 World 取（队长离线显示空串）。
func (tm *TeamManager) FetchTeamPage(mainType, subType int32) []interface{} {
	tm.mu.Lock()
	ids := make([]uint32, 0, len(tm.teams))
	for id := range tm.teams {
		ids = append(ids, id)
	}
	teams := make([]*Team, 0, len(ids))
	for _, id := range ids {
		teams = append(teams, tm.teams[id])
	}
	tm.mu.Unlock()
	sort.Slice(teams, func(i, j int) bool { return teams[i].ID < teams[j].ID })

	out := make([]interface{}, 0, len(teams))
	for _, t := range teams {
		t.mu.Lock()
		if mainType > 0 && t.MainType != mainType {
			t.mu.Unlock()
			continue
		}
		if subType > 0 && t.SubType != subType {
			t.mu.Unlock()
			continue
		}
		entry := map[string]interface{}{
			"teamid":      int32(t.ID),
			"teamName":    t.Name,
			"leaderId":    int32(t.LeaderUID),
			"teamUserCnt": int32(len(t.Members)),
			"mainType":    t.MainType,
			"subType":     t.SubType,
		}
		leader := t.LeaderUID
		t.mu.Unlock()
		leaderName := ""
		if a := tm.World.ByUID(leader); a != nil && a.State != nil {
			leaderName = a.State.Name
		}
		entry["leaderName"] = leaderName
		out = append(out, entry)
	}
	return out
}

// —— 飞行状态（跟随逻辑的互斥条件）——

// SetFlying 记录/清除某玩家是否正在飞行。
//
// **与是否在队伍无关**：飞行状态有两个完全独立的用途——
//  1. 组队跟随跳过（只在队伍内有意义）；
//  2. 794 的幂等保护（飞行器重复下发 786 会让客户端反复执行 do_flight，
//     这是"起飞后卡死"的直接诱因，与有没有队伍无关）。
//
// 早先版本对"不在队伍的 uid"直接返回 false 且不登记，导致第二类保护失效——
// 真机 2026-12-07 11:15:37 那次卡死时该玩家正是单人（队伍总数=0）。
func (tm *TeamManager) SetFlying(uid uint32, flying bool) bool {
	if tm == nil || uid == 0 {
		return false
	}
	tm.flyMu.Lock()
	if tm.flying == nil {
		tm.flying = map[uint32]bool{}
	}
	if flying {
		tm.flying[uid] = true
	} else {
		delete(tm.flying, uid)
	}
	tm.flyMu.Unlock()
	return true
}

// IsFlying 判断 uid 是否正在飞行中。未登记/不在队伍一律 false。
func (tm *TeamManager) IsFlying(uid uint32) bool {
	if tm == nil || uid == 0 {
		return false
	}
	tm.flyMu.RLock()
	defer tm.flyMu.RUnlock()
	return tm.flying[uid]
}

// ClearFlying 清除飞行标记（下线/退队时调用，防止脏状态遗留）。
func (tm *TeamManager) ClearFlying(uid uint32) {
	if tm == nil || uid == 0 {
		return
	}
	tm.flyMu.Lock()
	delete(tm.flying, uid)
	tm.flyMu.Unlock()
}
