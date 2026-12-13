package handlers

import (
	"log"
	"sync"
	"time"

	"fs2server"
	"fs2server/proto"
)

// handlers/shajie_flow.go —— 乙阶段 E4 进本编排 + E5 副本结算。
//
// 接线边界：本文件只操作 handlers 能拿到的 TeamManager / VoteManager /
// RpcConfig / ShajieRunManager 与导出 Send；切场景、开战、加经验这三类
// Server 域能力由 main.go 注入闭包（见 ShajieFlow 字段），保持根包不反向
// import handlers 的分层纪律。
//
// 协议与字段（全部按 rpc.cfg 实测，不猜）：
//   998 C2S 收票 → 本文件 EnterCopy
//   992 rpc_client_shajie_close_vote_dialog   arg_count=1 → wire 0 值
//   991 rpc_client_enter_copy                 arg_count=2 → wire 1 值：string 副本中文名
//   648 rpc_client_group_update_info          wire 1 值：msg_group_info_t（copy_name 填权威名）
//   647/649/650 有权威数据时显式推一次，不搭 648 高频广播的车
//   652 rpc_client_shajie_result              arg_count=5 → wire 4 值：exp, summon_exp, time, item_list
//   654 rpc_client_show_shajie_result         arg_count=3 → wire 2 值：msg_shajie_result_t 八字段 + pop
//
// 无权威源的字段（排名 / 召唤兽经验 / 掉落概率）一律回 0 / 空数组并记录原因，
// 不用臆造值冒充原服数据。

const (
	fnClientEnterCopy    = "rpc_client_enter_copy"
	fnClientShajieResult = "rpc_client_shajie_result"
	fnClientShowResult   = "rpc_client_show_shajie_result"
)

// ShajieFlow 是 998 进本与 E5 结算的编排容器。零值不可直接用；生产由
// main.go 填齐依赖。函数字段为 nil 时对应步骤安全跳过（测试环境）。
type ShajieFlow struct {
	Cfg     *proto.RpcConfig
	TM      *fs2server.TeamManager
	VM      *fs2server.VoteManager
	Data    *fs2server.ShajieDataFile
	CopyIDs *fs2server.ShajieCopyIDDataFile
	Rewards *fs2server.ShajieRewardDataFile
	Runs    *fs2server.ShajieRunManager
	Quests  *fs2server.ShajieQuestDataFile

	// QuestAdd / QuestFinish 把服务端任务链同步到客户端任务栏（467/482/470/469）。
	// handlers 包不能碰 session，闭包由 main.go 用 Server 能力注入。
	// QuestAdd 带 targets：追踪栏要靠它驱动司南寻路到当前节点目标。
	QuestAdd    func(uid uint32, q fs2server.ShajieQuest, targets []fs2server.TrackTarget)
	QuestFinish func(uid uint32, q fs2server.ShajieQuest)

	// Flow 是任务链阶段流程配置（shajie_flow_data.json）。nil = 不跑阶段引擎，
	// 退回「点 BOSS 批量补齐前置节点」的旧行为。
	Flow *fs2server.ShajieFlowDataFile
	// Achievements 是杀劫成就配置（shajie_achievement_data.json）。nil = 不判定成就。
	Achievements *fs2server.ShajieAchievementDataFile
	// PushEntities / RemoveEntities / Say 是副本内动态实体的生成 / 删除 / 喊话能力，
	// 由 main.go 注入 Server 侧实现（handlers 拿不到 session）。
	PushEntities   func(uid uint32, scene int32, ents []fs2server.ShajieStageEntity)
	RemoveEntities func(uid uint32, ids []int32)
	Say            func(uid uint32, npcID int32, msg string, sec int32)
	// MoveEntity 让副本内动态实体移动一帧（30 move）：巡逻刍狗、被赶跑的官兵。
	MoveEntity func(uid uint32, id, fromX, fromY, toX, toY int32)
	// RebuildPlayer 换 icon 重建玩家实体（乔装变身的外形表现，§5.3）。
	// 是否调用由数据字段 disguise.rebuild 决定；nil 时只走逻辑层乔装。
	RebuildPlayer func(uid uint32, icon int32)
	// CharAlpha 把 charUID 的角色模型透明度下发给 viewerUID（764 rpc_client_char_alpha_prop）。
	// 东海入土时 alpha=0 隐藏模型、只留脚下阴影；出土时恢复 255。
	// nil = 不改透明度（测试安全）。
	CharAlpha func(viewerUID, charUID uint32, alpha int32)

	// GrantItem 给玩家发道具（365 新实例 / 366 改数量）。
	// 由 main 注入；nil = 不发（测试安全）。
	GrantItem func(a *fs2server.PlayerActor, cType string, amount uint32)
	// ShortcutItem 把道具挂到快捷栏（292 rpc_client_shortcut_add_item）。
	//
	// 【重要】客户端快捷栏点击走 find_least_item_id_by_type，**物品必须已在背包**，
	// 否则弹「物品数量不足!」且 383 根本不发 —— 所以投放顺序必须是
	// **先 GrantItem（365）再 ShortcutItem（292）**，不能只发 292。
	// 由 main 注入；nil = 不挂（测试安全）。
	ShortcutItem func(uid uint32, types []string)
	// RemoveShortcutItems 清快捷栏里的指定道具（退本时用，367 删实例后客户端
	// 的 item_change 监听会自动移除图标）。nil = 不清（测试安全）。
	RemoveShortcutItems func(uid uint32, types []string)

	// EnterScene 切到副本 InitPos（Server.ReenterSceneFor 的闭包）。
	EnterScene func(uid uint32, scene, x, y int32) bool
	// PlayerPos 读取玩家当前场景坐标（传送点站定复检用；nil = 不做延时复检）。
	PlayerPos func(uid uint32) (scene, x, y int32, ok bool)
	// StartFight 启动副本战斗（Server.StartPartyFightByUIDs 的闭包）。
	StartFight func(leaderUID uint32, participants []int32, enemies []*fs2server.FightEnemy, opts fs2server.FightOpts)
	// GrantExp 发经验（Server.GrantExpByUID 的闭包）。
	GrantExp func(uid uint32, exp uint32)
	// GrantSummonExp 给玩家出战灵兽发历练经验（副本逐关经验同步给宠物）。
	GrantSummonExp func(uid uint32, exp uint32)
	// IsInBattle 防止重复开战（Server.IsInBattle 的闭包）。
	IsInBattle func(uid uint32) bool
	// SaveItems 奖励入包后落盘（main 注入 SavePlayer 闭包）。
	SaveItems func(uid uint32)
	// SaveState 把 ShajieFlow 的内存副本状态同步到 PlayerState 后落盘。
	// main 注入与 SaveItems 相同的 SavePlayer 闭包；nil = 不落盘（测试安全）。
	SaveState func(uid uint32)

	mu         sync.Mutex
	active     map[uint32]string         // uid → 当前所在副本名，658 退本回 ExitPos 用
	steps      map[uint32]int32          // uid → 当前待挑战关卡（点 BOSS NPC 才开战）
	difficulty map[uint32]string         // uid → 当前难度（重登恢复用，不依赖队伍仍在内存）
	cleared    map[uint32]map[int32]bool // uid → 已通关关卡
	questCopy  map[uint32]string         // uid → 当前任务链所属副本
	questIndex map[uint32]int            // uid → 当前任务链下标
	loginCtx   map[uint32]shajieLoginCtx // uid → 登录 Pre 阶段快照，Post 阶段消费

	// 阶段引擎状态（见 shajie_stage.go）。
	stageSpawned map[uint32][]int32              // uid → 当前已推给该玩家的动态实体 id
	stageCleared map[stageRunKey]map[string]bool // 队伍局 → 已处理的实体（quest/key）
	stageFight   map[uint32]stagePendingFight    // uid → 进行中的实体战斗
	// stageSlot：队伍局 → (uid → 按人槽位 0..4)。item_use 节点的实体按人独立（A9），
	// 实体 id 按人派生（A17），槽位决定 id 段。退本时释放。
	stageSlot map[stageRunKey]map[uint32]int
	// 潜行状态（见 shajie_ai.go）：队伍局 → 巡逻实体 key → 运行状态。
	stagePatrol map[stageRunKey]map[string]*stagePatrolState
	// stageDisguiseRebuilt uid → 乔装时是否真的重建过外形（解除时要还原）。
	stageDisguiseRebuilt map[uint32]bool
	// stageGuard 队伍局 → 驱赶类节点的守卫倒计时（官方 2011-05 玩法口径 +
	// 2026-12-05 用户补充：乔装后 GuardTimeoutSec 秒赶不走守卫 → 触发守卫战斗）。
	stageGuard map[stageRunKey]*stageGuardPending
	// stagePortalLatch：uid → 传送点 name → 已触发、正在等待玩家离开触发区。
	// 传送后给全队置位，避免落点正好落在对向传送点的触发区里被立刻传回去
	// （城门上下两个传送点互为落点）；玩家离开触发区后清除，下次进入才生效。
	stagePortalLatch map[uint32]map[string]bool
	// stageAutoFightAt：队伍局 → 上次「靠近实体自动开战」的 unix 秒（冷却用）。
	// 战斗失败后玩家往往还在触发半径内，客户端重发落点会立刻再开战。
	stageAutoFightAt map[stageRunKey]int64
	// stageMoveLogAt 传送点落点诊断日志的限频（uid → 上次打印的 unix 秒）。
	stageMoveLogAt map[uint32]int64
	// stagePortalStay：uid → 传送点 name → 首次进入触发区的 unix 秒。
	// 配了 stay_sec 的传送点（城楼下城门）要站定足够秒数才生效，避免走动误触。
	stagePortalStay map[uint32]map[string]int64
	// now 可注入时钟（测试用）；nil = time.Now。
	now func() time.Time
	// bossStep uid → 进行中的 BOSS 战关卡（1-based）。只有登记过的战斗结束才走
	// 副本结算，普通遇敌 / 斩妖 / 阶段实体战斗都不参与（设计方案 §5.7）。
	bossStep map[uint32]int32
}

// shajieLoginCtx 是登录 Pre 阶段留下的上下文，Post 阶段据此决定补发 648
// 还是补临时离开 NPC。sceneMatched=false 时即使队伍还在也要给出口。
type shajieLoginCtx struct {
	restored     bool
	hasTeam      bool
	sceneMatched bool
	copyName     string
	step         int32
}

// persistState 把本 flow 的内存副本上下文同步进 PlayerState 并落盘。
// 这是"重登能恢复"的唯一写盘口：进本、任务链推进、退本/清状态都必须经过它。
// 注意先在锁内取快照再解锁，避免 SaveState 回调里重入 flow.mu 死锁。
func (f *ShajieFlow) persistState(uid uint32) {
	if f == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return
	}
	f.mu.Lock()
	name, step, diff := f.active[uid], f.steps[uid], f.difficulty[uid]
	f.mu.Unlock()

	st := a.State
	if name == "" {
		// 零值语义：不在副本中。旧档缺字段读出来也是零值，天然兼容。
		st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty = "", 0, ""
	} else {
		st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty = name, step, diff
	}
	if f.SaveState != nil {
		f.SaveState(uid)
	}
}

// chainNodes 返回副本的任务链节点序列。
//
// 【为什么以 nodes[] 为准】任务表只有「定义顺序」，没有前置/下一节点字段；
// 阶段流程的 nodes[] 才是运行时执行顺序（东海 M0022 入土必须排在 M0021 之前，
// 按任务表下标会死锁）。有阶段配置时一律用 nodes[]；没有阶段配置的副本
// （如只做任务栏展示的冰冻岐山）回退到任务数据顺序，保持旧行为。
func (f *ShajieFlow) chainNodes(copyName string) []fs2server.ShajieFlowNode {
	if f == nil {
		return nil
	}
	if f.Flow != nil {
		if cp := f.Flow.Copy(copyName); cp != nil && len(cp.Nodes) > 0 {
			return cp.Nodes
		}
	}
	if f.Quests == nil {
		return nil
	}
	qs := f.Quests.Quests(copyName)
	out := make([]fs2server.ShajieFlowNode, 0, len(qs))
	for _, q := range qs {
		out = append(out, fs2server.ShajieFlowNode{Quest: q.ID})
	}
	return out
}

// chainIndex 返回任务 id 在 nodes[] 链中的下标；找不到返回 -1。
func (f *ShajieFlow) chainIndex(copyName, questID string) int {
	for i, n := range f.chainNodes(copyName) {
		if n.Quest == questID {
			return i
		}
	}
	return -1
}

// currentQuest 读玩家当前任务链节点（快照，避免活引用跨锁）。
func (f *ShajieFlow) currentQuest(uid uint32) (fs2server.ShajieQuest, bool) {
	if f == nil || f.Quests == nil {
		return fs2server.ShajieQuest{}, false
	}
	f.mu.Lock()
	name, idx := f.questCopy[uid], f.questIndex[uid]
	f.mu.Unlock()
	nodes := f.chainNodes(name)
	if idx < 0 || idx >= len(nodes) {
		return fs2server.ShajieQuest{}, false
	}
	if q, ok := f.Quests.Quest(name, nodes[idx].Quest); ok {
		return q, true
	}
	// 阶段节点引用的任务键在任务表缺失时，仍按 quest id 入栏（文案为空），
	// 启动期数据守卫会拦下这种脏配置；这里只做兜底，不臆造任务名。
	return fs2server.ShajieQuest{ID: nodes[idx].Quest}, true
}

// startQuest 把任务链第 idx 个节点（nodes[] 下标）下发到客户端任务栏并记住进度。
func (f *ShajieFlow) startQuest(uid uint32, copyName string, idx int) {
	if f == nil {
		return
	}
	nodes := f.chainNodes(copyName)
	if idx < 0 || idx >= len(nodes) {
		f.mu.Lock()
		delete(f.questCopy, uid)
		delete(f.questIndex, uid)
		f.mu.Unlock()
		return
	}
	q := fs2server.ShajieQuest{ID: nodes[idx].Quest}
	if f.Quests != nil {
		if got, ok := f.Quests.Quest(copyName, q.ID); ok {
			q = got
		}
	}
	f.mu.Lock()
	if f.questCopy == nil {
		f.questCopy = map[uint32]string{}
	}
	if f.questIndex == nil {
		f.questIndex = map[uint32]int{}
	}
	f.questCopy[uid] = copyName
	f.questIndex[uid] = idx
	f.mu.Unlock()
	if f.QuestAdd != nil {
		f.QuestAdd(uid, q, f.trackTargets(copyName, q.ID))
	}
	// QuestAdd（main 注入 SendShajieQuestAdd）会把 q.ID 写进 PlayerState.QuestID；
	// 这里紧跟着落盘，重登时才能按 QuestID 还原链下标。
	f.persistState(uid)
}

// advanceQuestTo 把任务链推进到 questID（nodes[] 下标）。
// 中间节点自动补发完成/入栏；正常流程由阶段引擎按节点完成条件逐步推进。
func (f *ShajieFlow) advanceQuestTo(uid uint32, copyName, questID string) {
	if f == nil || f.Quests == nil {
		return
	}
	target := f.chainIndex(copyName, questID)
	if target < 0 {
		return
	}
	nodes := f.chainNodes(copyName)
	f.mu.Lock()
	cur := -1
	if f.questCopy[uid] == copyName {
		cur = f.questIndex[uid]
	}
	f.mu.Unlock()
	if cur < 0 {
		f.startQuest(uid, copyName, target)
		f.syncNode(uid)
		return
	}
	for cur < target {
		if cur >= 0 && cur < len(nodes) && f.QuestFinish != nil {
			q, ok := f.Quests.Quest(copyName, nodes[cur].Quest)
			if !ok {
				q = fs2server.ShajieQuest{ID: nodes[cur].Quest}
			}
			f.QuestFinish(uid, q)
		}
		cur++
		f.startQuest(uid, copyName, cur)
	}
	f.syncNode(uid)
}

// finishQuestOnly 完成当前节点并自动入栏下一节点（不碰副本内实体）。
func (f *ShajieFlow) finishQuestOnly(uid uint32) {
	q, ok := f.currentQuest(uid)
	if !ok {
		return
	}
	if f.QuestFinish != nil {
		f.QuestFinish(uid, q)
	}
	f.mu.Lock()
	name := f.questCopy[uid]
	idx := f.questIndex[uid] + 1
	nodes := f.chainNodes(name)
	if idx >= len(nodes) {
		delete(f.questCopy, uid)
		delete(f.questIndex, uid)
	}
	f.mu.Unlock()
	if idx < len(nodes) {
		f.startQuest(uid, name, idx)
		return
	}
	// 链末节点：任务栏已清空，仍要落盘（QuestID 已被 QuestFinish 清掉）。
	f.persistState(uid)
}

// finishCurrentQuest 完成当前节点并同步副本内实体（撤旧节点、生成新节点）。
func (f *ShajieFlow) finishCurrentQuest(uid uint32) {
	if f == nil {
		return
	}
	f.finishQuestOnly(uid)
	f.syncNode(uid)
}

// BossHint 给副本内 BOSS NPC 菜单的拒绝提示：直接告诉玩家当前任务与应挑战的 BOSS，
// 不再用笼统的“先完成前面的关卡”。返回空串表示可以挑战。
func (f *ShajieFlow) BossHint(uid uint32, bossName string) string {
	if f == nil || f.Data == nil || f.Quests == nil {
		return "当前无需挑战它，先完成前面的关卡。"
	}
	f.mu.Lock()
	name, step := f.active[uid], f.steps[uid]
	f.mu.Unlock()
	cp := f.Data.CopyByName(name)
	if cp == nil || !cp.HasStep(step) {
		return "当前无需挑战它，先完成前面的关卡。"
	}
	if cp.Process[step-1].Boss == bossName {
		// 冰晶等开战前置道具不足时给明确提示。
		if node, _, ok := f.currentNode(uid); ok && len(node.RequireItems) > 0 {
			if a := f.actorOf(uid); a != nil && a.State != nil {
				for _, r := range node.RequireItems {
					if a.State.Items[r.Item] < uint32(r.Amount) {
						if r.Name != "" {
							return "先用避水珠罩护幻化中的龙女侍卫，取得「" + r.Name + "」再来挑战。"
						}
						return "缺少挑战所需的道具「" + r.Item + "」。"
					}
				}
			}
		}
		return ""
	}
	q, ok := f.currentQuest(uid)
	prefix := ""
	if ok && q.Name != "" {
		prefix = "当前任务：" + q.Name + "。"
	}
	return prefix + "请先挑战「" + cp.Process[step-1].Boss + "」。"
}

// shajieReentry 是副本内 658 暂离者重进时的按人进度快照。
// 取 PlayerState 的持久化字段（服务端权威），而不是投票选中的队伍关卡——
// 暂离者必须“接着进行副本”，其他新队员仍按投票结果从第一关开始。
type shajieReentry struct {
	uid        uint32
	copyName   string
	step       int32
	difficulty string
	questID    string
}

// EnterCopy 998 收票成功后的进本编排。返回 false 表示配置/准入不成立，
// 不发任何进本包；返回 true 表示已发 992/991/648 并安排切场景与开战。
func (f *ShajieFlow) EnterCopy(teamID, leaderUID uint32) bool {
	if f == nil || f.Data == nil || f.VM == nil || f.TM == nil || f.Cfg == nil {
		return false
	}
	name, step, diff := f.VM.Selection(teamID)
	cp := f.Data.CopyByName(name)
	if cp == nil {
		log.Printf("shajie_flow: 998 进本失败，副本名无权威配置 name=%q team=%d", name, teamID)
		return false
	}
	// 661 之前没选过关卡/难度时按权威表取第一关、第一个难度；不写死数字或难度名。
	if !cp.HasStep(step) {
		step = 1
	}
	if !cp.HasDifficulty(step, diff) {
		ds := cp.Difficulties()
		if len(ds) == 0 {
			log.Printf("shajie_flow: 副本 %q 第 %d 关无难度配置，拒绝进本", name, step)
			return false
		}
		diff = ds[0]
	}
	f.VM.SetSelection(teamID, step, diff)
	copyID := f.VM.CopyID(teamID)
	// 真实 copy_id 来自客户端 info_shajiecopy 关卡表；未覆盖的副本（前世之劫）
	// 回退到权威主表序号，不臆造原服 id。
	if realID, ok := f.CopyIDs.CopyID(name); ok && realID > 0 {
		copyID = realID
	} else if copyID <= 0 {
		copyID = f.Data.CopyIDByName(name)
	}
	if copyID > 0 {
		f.VM.SetCopyID(teamID, copyID)
	}
	uids := f.TM.MemberUIDs(leaderUID)
	if len(uids) == 0 {
		return false
	}
	// 准入校验：等级 / 境界（权威主表 Condition.Level / Jingjie）。
	// 精力本期只做 647 展示与逐关扣减，不做余额拦截。
	for _, uid := range uids {
		a := f.TM.World.ByUID(uid)
		if a == nil || a.State == nil {
			continue
		}
		if cp.Condition.Level > 0 && a.State.Level < uint32(cp.Condition.Level) {
			log.Printf("shajie_flow: 998 进本拒绝 uid=%d 等级 %d < %d（%s）",
				uid, a.State.Level, cp.Condition.Level, name)
			return false
		}
		if cp.Jingjie > 0 && a.State.JIngjie < uint32(cp.Jingjie) {
			log.Printf("shajie_flow: 998 进本拒绝 uid=%d 境界 %d < %d（%s）",
				uid, a.State.JIngjie, cp.Jingjie, name)
			return false
		}
	}
	// 副本内 658 暂离会保留队伍关系但把成员状态置 -1。重进时：
	//   - 所有进本成员拨回正常（否则 partyParticipants 会把归队者排除在战斗外）；
	//   - 仅对“原本处于暂离、且存档进度仍指向同一副本”的玩家按人恢复进度。
	// 普通重投同一副本（成员状态正常）不会被误判为续本，仍走新局清零。
	wasTempLeave := map[uint32]bool{}
	returning := map[uint32]shajieReentry{}
	for _, uid := range uids {
		if state, ok := f.TM.MemberStateOf(uid); ok && state == fs2server.TeamMemberTempLeave {
			wasTempLeave[uid] = true
		}
	}
	for uid := range wasTempLeave {
		a := f.TM.World.ByUID(uid)
		if a == nil || a.State == nil {
			continue
		}
		st := a.State
		if st.ShajieCopyName != name || st.ShajieStep <= 0 || st.ShajieDifficulty == "" {
			continue // 无有效存档锚点：不猜进度，按新局走
		}
		returning[uid] = shajieReentry{
			uid: uid, copyName: st.ShajieCopyName, step: st.ShajieStep,
			difficulty: st.ShajieDifficulty, questID: st.QuestID,
		}
	}
	for _, uid := range uids {
		f.TM.SetTempLeave(uid, false)
	}
	// 992 先关投票窗，再 991 预贴 loading 图（客户端 net/group.lua.dec:58-61）。
	broadcastCloseVoteDialog(f.Cfg, f.TM, leaderUID)
	f.broadcastEnterCopy(uids, name)
	// 648 带副本名刷新杀劫团面板；iInShajie 由客户端按 members 非空置位。
	BroadcastGroupInfoWithCopy(f.Cfg, f.TM, teamID, uids, name)
	// 647/649/650 有权威数据，显式推一次（不搭高频广播车，避免 650 倒计时重置）。
	for _, uid := range uids {
		a := f.TM.World.ByUID(uid)
		if a == nil {
			continue
		}
		if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, name); err != nil {
			log.Printf("shajie_flow: 647 uid=%d: %v", uid, err)
		}
		// 649 的任务描述按人取进度：暂离归队者显示自己接着打的关卡，
		// 其余队员显示投票选中的关卡。
		descStep := step
		if r, ok := returning[uid]; ok {
			descStep = r.step
		}
		if err := SendGroupUpdateTaskDescWithData(a, f.Cfg, f.Data, name, descStep); err != nil {
			log.Printf("shajie_flow: 649 uid=%d: %v", uid, err)
		}
		if err := SendGroupUpdateTimeWithData(a, f.Cfg, f.Data, name); err != nil {
			log.Printf("shajie_flow: 650 uid=%d: %v", uid, err)
		}
	}
	f.mu.Lock()
	if f.active == nil {
		f.active = map[uint32]string{}
	}
	if f.steps == nil {
		f.steps = map[uint32]int32{}
	}
	if f.cleared == nil {
		f.cleared = map[uint32]map[int32]bool{}
	}
	if f.difficulty == nil {
		f.difficulty = map[uint32]string{}
	}
	if f.questCopy == nil {
		f.questCopy = map[uint32]string{}
	}
	if f.questIndex == nil {
		f.questIndex = map[uint32]int{}
	}
	if f.bossStep == nil {
		f.bossStep = map[uint32]int32{}
	}
	for _, uid := range uids {
		f.active[uid] = name
		f.steps[uid] = step
		f.difficulty[uid] = diff
		f.cleared[uid] = map[int32]bool{}
		f.questCopy[uid] = name
		f.questIndex[uid] = 0
	}
	// 新一局：清掉上一局遗留的「已处理实体」记录（按队伍局键）与 BOSS 战登记。
	for _, uid := range uids {
		delete(f.stageCleared, f.stageKeyOf(uid))
		delete(f.stagePatrol, f.stageKeyOf(uid))
		delete(f.stageFight, uid)
		delete(f.stageSpawned, uid)
		delete(f.bossStep, uid)
		delete(f.stageDisguiseRebuilt, uid)
		delete(f.stageGuard, f.stageKeyOf(uid))
	}
	f.mu.Unlock()

	// 新一局：清局内累计（已扣精力 / 已发经验 / 计时起点）并起一局统计——
	// 652 的「用时」从进本算起，不是从某一场 BOSS 战算起。
	startUnix := time.Now().Unix()
	for _, uid := range uids {
		if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
			a.State.ShajieEnergyUsed = 0
			a.State.ShajieExpGranted = 0
			a.State.ShajieStartUnix = startUnix
			// P3 局内状态与统计同样按新一局清零。
			a.State.ShajieDisguise = 0
			a.State.ShajieDogSpotted = false
			a.State.ShajieCraftKills = 0
			a.State.ShajieDriveTimes = nil
			// 东海按人玩法状态按新一局清零。
			a.State.ShajieItemDone = nil
			a.State.ShajieItemCount = 0
			a.State.ShajieItemBig = false
			a.State.ShajieItemQuest = ""
			a.State.ShajieUnderground = false
			a.State.ShajieBudCut = 0
			a.State.ShajieBudRepaired = false
			a.State.ShajieHiddenCount = 0
			a.State.ShajiePearlCount = 0
			a.State.ShajiePearlStartUnix = 0
			a.State.ShajiePearlFast = false
			a.State.ShajieIceCrystal = 0
			a.State.ShajieCountdownStart = 0
			a.State.ShajieCountdownFired = false
			a.State.ShajieRepairUnix = 0
			a.State.ShajieHazardHit = false
			a.State.ShajieRewardQuest = ""
		}
		if f.Runs == nil {
			continue
		}
		// 暂离归队者的计时/统计从他自己的进度接着算，不倒回投票关卡。
		runStep, runDiff := step, diff
		if r, ok := returning[uid]; ok {
			runStep, runDiff = r.step, r.difficulty
		}
		if r := f.Runs.Begin(uid, name, runStep, runDiff); r != nil && copyID > 0 {
			f.Runs.SetCopyID(uid, copyID)
		}
	}

	// 进本即入栏第一条任务并开追踪：客户端任务栏从“寻找线索”开始，
	// 而不是一直空着只看到 649 的 BOSS 名。暂离归队者跳过，下面用
	// RestoreActive + ResendCurrentQuest 接回自己原来的任务节点。
	if f.Quests != nil {
		for _, uid := range uids {
			if _, ok := returning[uid]; ok {
				continue
			}
			f.startQuest(uid, name, 0)
		}
	}
	// 复用重登现成机制按人恢复：step / questIndex / cleared / 难度 / 存档。
	// 服务端重启后 flow 内存丢失也不怕——快照取自 PlayerState 的持久化字段。
	for _, r := range returning {
		if f.RestoreActive(r.uid, r.copyName, r.step, r.difficulty, r.questID) {
			f.ResendCurrentQuest(r.uid)
		}
	}
	// 任务链可能没有配置（Quests=nil），此时 startQuest 不会落盘；
	// 仍要把 copyName/step/difficulty 同步进存档，否则重登恢复无从谈起。
	for _, uid := range uids {
		f.persistState(uid)
	}

	// 切场景走 actor In 通道（异步），pushSceneNPCs 会在每个成员自己的
	// goroutine 里把副本内 BOSS NPC 推出来。**不自动开战**：玩家走到对应
	// BOSS NPC 点「挑战」才进入本关战斗（原服副本流程）。
	if len(cp.InitPos) >= 3 && f.EnterScene != nil {
		for _, uid := range uids {
			f.EnterScene(uid, cp.InitPos[0], cp.InitPos[1], cp.InitPos[2])
		}
	}
	log.Printf("shajie_flow: 998 进本 team=%d leader=%d name=%q step=%d diff=%q copyID=%d members=%d（等待点击 BOSS NPC）",
		teamID, leaderUID, name, step, diff, copyID, len(uids))
	return true
}

// ReenterCopy 是**暂离者点杨戬「进入副本」时直接重进**的入口（SHJ-EXIT-002，
// 用户拍板：不投票，直接接着自己的进度打）。
//
// 适用条件（缺一即"不适用"，调用方继续走正常起票）：
//   - 人在队伍里且成员状态是暂离（-1）；
//   - 存档锚点完整：ShajieCopyName 非空 + ShajieStep > 0 + ShajieDifficulty 非空；
//   - 副本在权威主表里有 InitPos。
//
// 返回 (handled, msg)：handled=false 表示不适用（msg 空）；handled=true 时 msg 是
// 给玩家的一句 NPC 反馈（成功/失败都要有话，不能静默）。
//
// 只动**本人**进度：其他队员仍在副本里按自己的进度打，不受任何影响。
func (f *ShajieFlow) ReenterCopy(uid uint32) (bool, string) {
	if f == nil || f.TM == nil || f.Data == nil || f.Cfg == nil || f.TM.World == nil {
		return false, ""
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return false, ""
	}
	state, ok := f.TM.MemberStateOf(uid)
	if !ok || state != fs2server.TeamMemberTempLeave {
		return false, "" // 不是暂离者：正常起票
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return false, ""
	}
	st := a.State
	name, step, diff, questID := st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty, st.QuestID
	if name == "" || step <= 0 || diff == "" {
		return false, "" // 无有效存档锚点：不猜进度，按新局走起票
	}
	cp := f.Data.CopyByName(name)
	if cp == nil || len(cp.InitPos) < 3 {
		return false, ""
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return true, "你正在战斗中，无法重新进入副本。"
	}
	if f.Quests == nil || !f.RestoreActive(uid, name, step, diff, questID) {
		log.Printf("shajie_flow: 暂离重进失败 uid=%d copy=%q step=%d diff=%q（进度锚点不可恢复）",
			uid, name, step, diff)
		return true, "副本进度已失效，请重新组队进入。"
	}
	// 归队：成员状态拨回正常，否则 partyParticipants 会把他排除在战斗外。
	f.TM.SetTempLeave(uid, false)
	// 任务栏接回自己原来的节点（467/482），不是从头开始。
	f.ResendCurrentQuest(uid)
	// 全队刷新：648 带副本名（客户端 iInShajie 靠 members 非空置位，
	// 离开副本按钮与杀劫团面板都要回来）+ 339 普通队伍面板状态恢复。
	uids := f.TM.MemberUIDs(uid)
	BroadcastGroupInfoWithCopy(f.Cfg, f.TM, team.ID, uids, name)
	broadcastTeamInfo(f.Cfg, f.TM, team.ID, uids)
	// 647/649/650 按**本人**进度补发（不是投票选中的关卡）。
	if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, name); err != nil {
		log.Printf("shajie_flow: 重进 647 uid=%d: %v", uid, err)
	}
	if err := SendGroupUpdateTaskDescWithData(a, f.Cfg, f.Data, name, step); err != nil {
		log.Printf("shajie_flow: 重进 649 uid=%d: %v", uid, err)
	}
	if err := SendGroupUpdateTimeWithData(a, f.Cfg, f.Data, name); err != nil {
		log.Printf("shajie_flow: 重进 650 uid=%d: %v", uid, err)
	}
	if f.EnterScene != nil {
		f.EnterScene(uid, cp.InitPos[0], cp.InitPos[1], cp.InitPos[2])
	}
	f.persistState(uid)
	log.Printf("shajie_flow: 暂离重进 uid=%d copy=%q step=%d diff=%q（不投票，直接续本）",
		uid, name, step, diff)
	return true, "已回到「" + name + "」副本，接着进行第 " +
		itoa32(step) + " 关。"
}

// itoa32 把 int32 关卡号转成十进制串（避免为一个日志/提示引入额外 import）。
func itoa32(v int32) string {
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

// StartBossFight 副本内点击 BOSS NPC 的开战入口（Server.ShajieBossFight hook）。
// 只有 NPC 名与当前关卡 Process[step-1].Boss 完全一致才开打，避免乱点小怪
// 进入错误战斗；已在战斗/未进本/非队员都拒绝。
func (f *ShajieFlow) StartBossFight(uid uint32, bossName string) bool {
	if f == nil || f.Data == nil || f.TM == nil || bossName == "" {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return false
	}
	f.mu.Lock()
	name, step := f.active[uid], f.steps[uid]
	f.mu.Unlock()
	cp := f.Data.CopyByName(name)
	if cp == nil {
		return false
	}
	if !cp.HasStep(step) || cp.Process[step-1].Boss != bossName {
		// 兜底：当前任务链已推进到该 BOSS 的 quest、但 steps 还滞后（重登恢复 /
		// 守卫战补齐路径不会累加 steps）。按当前 quest 反推关卡步并回写。
		matched := int32(0)
		if q, ok := f.currentQuest(uid); ok {
			for i := range cp.Process {
				if cp.Process[i].Quest == q.ID && cp.Process[i].Boss == bossName {
					matched = int32(i + 1)
					break
				}
			}
		}
		if matched == 0 {
			return false
		}
		step = matched
		f.mu.Lock()
		if f.steps == nil {
			f.steps = map[uint32]int32{}
		}
		f.steps[uid] = step
		f.mu.Unlock()
	}
	// 【顺序门禁】strict_order 副本（东海）要求当前任务节点就是这个 BOSS 节点。
	// 不能只按 step 判断：东海在章鱼头领（step 2）打完后即可点敖丙（step 3），
	// 若允许会跳过礁石/避水珠/口水怪四个节点。
	if f.Flow != nil {
		if flowCp := f.Flow.Copy(name); flowCp != nil && flowCp.StrictOrder {
			if curNode, _, ok := f.currentNode(uid); !ok ||
				curNode.Kind != fs2server.ShajieNodeBoss || curNode.Quest != cp.Process[step-1].Quest {
				return false
			}
		}
	}
	// 开战前置道具（如 M007 每人至少 1 颗冰晶）：不足拒绝，提示由 BossHint 给。
	if curNode, _, ok := f.currentNode(uid); ok && len(curNode.RequireItems) > 0 {
		if a := f.actorOf(uid); a != nil && a.State != nil {
			for _, r := range curNode.RequireItems {
				if a.State.Items[r.Item] < uint32(r.Amount) {
					return false
				}
			}
		}
	}
	// 当前关卡的 boss quest 是任务链锚点：玩家直接点 BOSS 时把前置节点按权威链
	// 补齐并切到 boss quest（不卡链兜底）；正常流程由阶段引擎逐步推进。
	if f.Quests != nil {
		f.advanceQuestTo(uid, name, cp.Process[step-1].Quest)
	}
	// 触发者排第一，其余按队伍顺序取在场、正常、未战斗的成员。
	uids := f.partyParticipants(uid)
	_, _, diff := f.VM.Selection(team.ID)
	if d := f.currentDifficulty(uid); d != "" {
		diff = d
	}
	copyID := f.VM.CopyID(team.ID)
	participants := make([]int32, 0, len(uids))
	for _, u := range uids {
		participants = append(participants, int32(u))
	}
	if f.StartFight == nil {
		return false
	}
	// 编成优先取阶段流程数据（shajie_flow_data.json 的 fights，按任务 id 索引）；
	// 无配置时回退通用模板（不臆造编成与数值）。
	enemies, ok := fs2server.BuildShajieFightEnemies(f.Flow, name, cp.Process[step-1].Quest, diff)
	if !ok {
		enemies = fs2server.BuildShajieEnemies(name, bossName)
	}
	winMode, phases := fs2server.BuildShajieFightOptions(f.Flow, name, cp.Process[step-1].Quest, diff)
	// 战斗内任务追踪面板模板（649）：与编成同一份 fights 数据，{p}/{k} 由战斗
	// 引擎按实时血量与器魂数替换。无配置 = 不刷面板。
	panelDesc := ""
	if f.Flow != nil {
		if fx, ok := f.Flow.Fight(name, cp.Process[step-1].Quest); ok {
			panelDesc = fx.PanelDesc
		}
	}
	// 逐人解析本次要结算的关卡：优先按各自的当前任务链 quest 反推，
	// 避免队友 steps 滞后（重登/守卫战补齐路径）导致结算成上一关、永远清不完。
	usteps := make(map[uint32]int32, len(uids))
	for _, u := range uids {
		s := step
		if q, ok := f.currentQuest(u); ok {
			for i := range cp.Process {
				if cp.Process[i].Quest == q.ID && cp.Process[i].Boss == bossName {
					s = int32(i + 1)
					break
				}
			}
		}
		usteps[u] = s
		if s > 0 && cp.HasStep(s) && f.Quests != nil {
			f.advanceQuestTo(u, name, cp.Process[s-1].Quest)
		}
	}
	f.mu.Lock()
	if f.bossStep == nil {
		f.bossStep = map[uint32]int32{}
	}
	// 按参战者逐人登记：onFightEnd 是按人调用的，队友也要各自结算经验/精力/任务链
	// （设计方案 §9 A16）。步数以本次解析结果为准，并回写 steps 修正滞后。
	for _, u := range uids {
		s := usteps[u]
		if s <= 0 {
			s = step
		}
		f.bossStep[u] = s
		if f.steps == nil {
			f.steps = map[uint32]int32{}
		}
		f.steps[u] = s
	}
	f.mu.Unlock()
	f.StartFight(uid, participants, enemies, fs2server.FightOpts{CopyID: copyID, Step: step, WinMode: winMode, Phases: phases, PanelDesc: panelDesc})
	log.Printf("shajie_flow: 副本开战 uid=%d boss=%q name=%q step=%d diff=%q members=%d enemies=%d",
		uid, bossName, name, step, diff, len(uids), len(enemies))
	return true
}

// currentDifficulty 读玩家本局难度（进本时记下的；重登恢复后仍在）。
func (f *ShajieFlow) currentDifficulty(uid uint32) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.difficulty[uid]
}

// partyParticipants 取一次副本战斗的参战者：触发者排第一，其余按队伍顺序取
// 在场、正常状态（非暂离）、未在战斗中的成员。BOSS 战与阶段实体战斗共用。
func (f *ShajieFlow) partyParticipants(uid uint32) []uint32 {
	uids := []uint32{uid}
	if f == nil || f.TM == nil {
		return uids
	}
	for _, other := range f.TM.MemberUIDs(uid) {
		if other == uid {
			continue
		}
		ms, ok := f.TM.MemberStateOf(other)
		if !ok || ms != fs2server.TeamMemberNormal {
			continue
		}
		if f.IsInBattle != nil && f.IsInBattle(other) {
			continue
		}
		uids = append(uids, other)
	}
	return uids
}

// broadcastEnterCopy 给全队发 991（wire 1 值：副本中文名）。
func (f *ShajieFlow) broadcastEnterCopy(uids []uint32, name string) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientEnterCopy)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientEnterCopy)
		return
	}
	for _, uid := range uids {
		a := f.TM.World.ByUID(uid)
		if a == nil {
			continue
		}
		if err := Send(a, f.Cfg, fi.ID, []interface{}{name}); err != nil {
			log.Printf("shajie_flow: 991 发送失败 uid=%d: %v", uid, err)
		}
	}
}

// FinishRun 由 Server.onFightEnd 钩子按人调用。结算时机（设计方案 §5.7）：
//   - 只有登记过的 BOSS 战才结算；阶段实体战斗走 FinishStageFight，普通遇敌/斩妖不参与；
//   - 失败（含保护单位死亡）：不结算、不推进、不发 652/654，节点实体保留可无限重试；
//   - 胜利：按 Process[step-1] 发本关经验、累计扣精力并刷新 647、推进任务链与关卡，
//     **不发** 652/654、不发奖励；
//   - 整链完成（主表全部关卡已清）：才发 652（经验合计）/654（pop=1）并把奖励真实
//     入包落盘，同时判定整链类成就（完成次数 / 避开刍狗 / 工匠秒杀 / 赶官兵）。
func (f *ShajieFlow) FinishRun(uid uint32, r fs2server.FightResult) {
	if f == nil || f.Runs == nil || f.Data == nil {
		return
	}
	win, protectedDied := r.Win, r.ProtectedDied
	f.mu.Lock()
	step, isBoss := f.bossStep[uid]
	delete(f.bossStep, uid)
	name, diff := f.active[uid], f.difficulty[uid]
	f.mu.Unlock()
	if !isBoss || name == "" {
		return
	}
	cp := f.Data.CopyByName(name)
	if cp == nil || !cp.HasStep(step) {
		return
	}
	// 战斗内成就（31030 同回合死亡 / 31031 未变身死亡 / 31032 敌方全灭后误杀殿下）
	// 胜负都判：31032 出现在判负局。
	f.judgeFightAchievements(uid, name, diff, r)
	if !win {
		f.Runs.AddDie(uid)
		log.Printf("shajie_flow: BOSS 战失败 uid=%d name=%q step=%d 保护单位死亡=%v（不结算、不推进，可重试）",
			uid, name, step, protectedDied)
		return
	}
	// 开战消耗（如 M007 每人扣 1 颗冰晶）：胜利才扣，失败可保留重试。
	if node, _, ok := f.currentNode(uid); ok {
		if a := f.actorOf(uid); a != nil {
			for _, c := range node.ConsumeItems {
				if c.Item != "" && c.Amount > 0 {
					if err := ConsumeItem(a, f.Cfg, c.Item, uint32(c.Amount)); err != nil {
						log.Printf("shajie_flow: 开战消耗失败 uid=%d item=%s×%d: %v", uid, c.Item, c.Amount, err)
					}
				}
			}
		}
	}
	// 战斗掉落（如章鱼头领掉避水珠）：按人各发一份，失败不发。
	if f.Flow != nil {
		if fight, ok := f.Flow.Fight(name, cp.Process[step-1].Quest); ok {
			if a := f.actorOf(uid); a != nil {
				for _, g := range fight.Drops {
					if g.Item != "" && g.Amount > 0 {
						if err := GrantItem(a, f.Cfg, g.Item, uint32(g.Amount)); err != nil {
							log.Printf("shajie_flow: 战斗掉落失败 uid=%d item=%s×%d: %v", uid, g.Item, g.Amount, err)
						}
					}
				}
			}
		}
	}
	// 逐关经验：Process[step-1].ExpByDifficulty[难度]，无权威配置不发。
	exp := int32(0)
	if cp.HasDifficulty(step, diff) {
		exp = cp.Process[step-1].ExpByDifficulty[diff]
	}
	if exp > 0 && f.GrantExp != nil {
		f.GrantExp(uid, uint32(exp))
	}
	// 宠物同步获得历练经验（出战灵兽；没有出战宠时给第一只）。
	if exp > 0 && f.GrantSummonExp != nil {
		f.GrantSummonExp(uid, uint32(exp))
	}
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		a.State.ShajieExpGranted += exp
		// 心法声望产出：杀劫副本（蚩尤重生 / 地宫挑战等）每通关 1 关 30 点。
		// 与 ShajieExpGranted 同一处写，随后的 advanceStep → persistState 落盘。
		if gained := fs2server.AddXinfaShengWang(a.State, fs2server.XinfaShengWangPerCopyStep); gained > 0 {
			log.Printf("shajie_flow: 心法声望 +%d uid=%d copy=%q step=%d", gained, uid, name, step)
		}
	}
	// 逐关精力：Process[step-1].Energy 累计扣减并刷新 647。
	f.consumeEnergy(uid, name, cp, step)
	// 推进任务链与关卡（649 刷新在 advanceStep 里）。
	f.finishCurrentQuest(uid)
	f.advanceStep(uid, name, step)
	f.mu.Lock()
	next := f.steps[uid]
	f.mu.Unlock()
	log.Printf("shajie_flow: 关卡结算 uid=%d name=%q step=%d diff=%q exp=%d 剩余关卡=%d",
		uid, name, step, diff, exp, next)
	if next > 0 {
		return
	}
	f.settleCopy(uid, name)
}

// consumeEnergy 累计扣本关精力并刷新 647（remain = total - 已扣）。
func (f *ShajieFlow) consumeEnergy(uid uint32, copyName string, cp *fs2server.ShajieCopy, step int32) {
	if f == nil || cp == nil || !cp.HasStep(step) {
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return
	}
	a.State.ShajieEnergyUsed += cp.Process[step-1].Energy
	f.persistState(uid)
	if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 647 刷新失败 uid=%d: %v", uid, err)
	}
}

// settleCopy 整链完成后的总结算：652（经验合计 / 用时 / item_list）+ 654（结算面板），
// 奖励真实入包并落盘。
func (f *ShajieFlow) settleCopy(uid uint32, copyName string) {
	run, ok := f.Runs.Finish(uid)
	if !ok {
		log.Printf("shajie_flow: 整链完成但无进行中的统计 uid=%d name=%q（跳过 652/654）", uid, copyName)
		return
	}
	total := int32(0)
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		total = a.State.ShajieExpGranted
		a.State.ShajieExpGranted = 0
	}
	// item_list 来自 info_sj_reward.lua.dec 的奖励预览表（按副本名+难度选列）：
	// 取**新版装备列**（item_ids）而不是 alpha 测试列，避免发 70 级以下旧装备盒。
	// 物品 ID 权威，数量无权威源 → 固定 1，dyn_tips 空串；summon_exp/rank → 0。
	// 奖励真实写入 PlayerState.Items 并落盘（每个 ID 各 1 个），与面板预览同口径。
	items := []interface{}{}
	if f.Rewards != nil {
		for _, id := range f.Rewards.ItemIDs(run.CopyName, run.Difficulty, true) {
			items = append(items, map[string]interface{}{
				"type": id, "amount": int32(1), "dyn_tips": "",
			})
			if a := f.TM.World.ByUID(uid); a != nil {
				if err := GrantShajieItem(a, f.Cfg, id, 1); err != nil {
					log.Printf("shajie_flow: 365 发奖失败 uid=%d item=%s: %v", uid, id, err)
				}
			}
		}
		if f.SaveItems != nil {
			f.SaveItems(uid)
		}
	}
	// 杀妖活动额外掉落祭炼材料（按玩家当前境界），并展示在结算面板。
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		for _, it := range fs2server.FazhenActivityLoot(int32(a.State.JIngjie)) {
			items = append(items, map[string]interface{}{
				"type": it.Item, "amount": int32(it.Count), "dyn_tips": "",
			})
			if err := GrantShajieItem(a, f.Cfg, it.Item, it.Count); err != nil {
				log.Printf("shajie_flow: 祭炼材料发奖失败 uid=%d item=%s: %v", uid, it.Item, err)
			}
		}
		if f.SaveItems != nil {
			f.SaveItems(uid)
		}
	}
	f.sendResult(uid, total, run.TimeMinutes, items)
	f.showResult(uid, run, true)
	// 整链类成就（完成次数 / 避开刍狗 / 工匠秒杀 / 赶官兵）：整链走完才判。
	f.judgeCopyAchievements(uid, copyName, run.Difficulty)
	f.persistState(uid)
	log.Printf("shajie_flow: 整链结算 uid=%d name=%q diff=%q exp=%d time=%d items=%d",
		uid, run.CopyName, run.Difficulty, total, run.TimeMinutes, len(items))
}

// advanceStep 标记已通关并推进到下一关，刷新 649 任务描述。
func (f *ShajieFlow) advanceStep(uid uint32, copyName string, doneStep int32) {
	if f == nil || f.Data == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	cp := f.Data.CopyByName(copyName)
	if cp == nil {
		return
	}
	f.mu.Lock()
	if f.cleared == nil {
		f.cleared = map[uint32]map[int32]bool{}
	}
	if f.cleared[uid] == nil {
		f.cleared[uid] = map[int32]bool{}
	}
	f.cleared[uid][doneStep] = true
	next := int32(0)
	for i := int32(1); i <= int32(len(cp.Process)); i++ {
		if !f.cleared[uid][i] {
			next = i
			break
		}
	}
	if f.steps == nil {
		f.steps = map[uint32]int32{}
	}
	f.steps[uid] = next
	f.mu.Unlock()
	// step 推进（含全通置 0）必须落盘；全通时 QuestID 已由 finishCurrentQuest 清空，
	// 仍保留 copyName/difficulty，让重登后能看到“可点击离开”。
	f.persistState(uid)

	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	desc, state := "", int32(0)
	if next > 0 && cp.HasStep(next) {
		desc = cp.Process[next-1].Boss
	} else {
		desc = "副本已完成，可点击离开"
		state = 1
	}
	if err := SendGroupUpdateTaskDescWithValues(a, f.Cfg, desc, state); err != nil {
		log.Printf("shajie_flow: 649 推进失败 uid=%d: %v", uid, err)
	}
}

// sendResult 发 652：exp, summon_exp, time, item_list（wire 4 值）。
func (f *ShajieFlow) sendResult(uid uint32, exp, minutes int32, items []interface{}) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientShajieResult)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientShajieResult)
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	if err := Send(a, f.Cfg, fi.ID, []interface{}{exp, int32(0), minutes, items}); err != nil {
		log.Printf("shajie_flow: 652 发送失败 uid=%d: %v", uid, err)
	}
}

// showResult 发 654：msg_shajie_result_t 八字段 + pop（wire 2 值）。
// 排名类字段无权威源恒 0；客户端 set_result 只展示，不参与准入。
func (f *ShajieFlow) showResult(uid uint32, run *fs2server.ShajieRun, win bool) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil || run == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientShowResult)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientShowResult)
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	result := map[string]interface{}{
		"name":             run.CopyName,
		"time":             run.TimeMinutes,
		"time_rank":        int32(0),
		"die_times":        run.DieTimes,
		"die_times_rank":   int32(0),
		"kill_amount":      run.KillAmount,
		"kill_amount_rank": int32(0),
		"total_rank":       int32(0),
	}
	pop := int32(0)
	if win {
		pop = 1 // 胜利才弹结算面板；失败不弹，避免误报通关
	}
	if err := Send(a, f.Cfg, fi.ID, []interface{}{result, pop}); err != nil {
		log.Printf("shajie_flow: 654 发送失败 uid=%d: %v", uid, err)
	}
}

// CopyNameOf 查玩家当前所在副本（658 退本 hook 用）；未进本返回空串。
func (f *ShajieFlow) CopyNameOf(uid uint32) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[uid]
}

// ClearActive 清除玩家副本状态（658 退本回城后调用），重复调用幂等。
func (f *ShajieFlow) ClearActive(uid uint32) {
	if f == nil {
		return
	}
	// 中途退本要清掉任务栏，不能复用 finishCurrentQuest——那个函数会入栏下一节点，
	// 退本时反而留下 M006 这种任务残留。这里只结束当前节点，不再推进。
	f.mu.Lock()
	leaveCopy, leaveDiff := f.active[uid], f.difficulty[uid]
	f.mu.Unlock()
	if leaveCopy != "" {
		f.judgeLeaveAchievements(uid, leaveCopy, leaveDiff)
	}
	if q, ok := f.currentQuest(uid); ok && f.QuestFinish != nil {
		f.QuestFinish(uid, q)
	}
	// 退本必须撤掉副本内动态实体并清掉阶段引擎状态，否则重进会残留旧实体。
	f.despawn(uid)
	f.clearDisguise(uid)
	f.mu.Lock()
	delete(f.active, uid)
	delete(f.steps, uid)
	delete(f.difficulty, uid)
	delete(f.cleared, uid)
	delete(f.questCopy, uid)
	delete(f.questIndex, uid)
	delete(f.stageFight, uid)
	delete(f.bossStep, uid)
	delete(f.stageDisguiseRebuilt, uid)
	f.mu.Unlock()
	if f.Runs != nil {
		f.Runs.Finish(uid) // 未结算就退本：清掉统计，不发奖励
	}
	// 局内累计（已扣精力 / 已发经验 / 计时起点）随退本清零。
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		a.State.ShajieEnergyUsed = 0
		a.State.ShajieExpGranted = 0
		a.State.ShajieStartUnix = 0
		a.State.ShajieDogSpotted = false
		a.State.ShajieCraftKills = 0
		a.State.ShajieDriveTimes = nil
		// item_use 节点的按人进度随退本清零（下次进本重新开始）。
		a.State.ShajieItemDone = nil
		a.State.ShajieItemCount = 0
		a.State.ShajieItemBig = false
		a.State.ShajieItemQuest = ""
		a.State.ShajieUnderground = false
		// 退本恢复角色模型（可能死在沙土里/中途退本）。
		f.setUndergroundVisual(uid, false)
		a.State.ShajieBudCut = 0
		a.State.ShajieBudRepaired = false
		a.State.ShajieHiddenCount = 0
		a.State.ShajiePearlCount = 0
		a.State.ShajiePearlStartUnix = 0
		a.State.ShajiePearlFast = false
		a.State.ShajieIceCrystal = 0
		a.State.ShajieCountdownStart = 0
		a.State.ShajieCountdownFired = false
		a.State.ShajieRepairUnix = 0
		a.State.ShajieHazardHit = false
		a.State.ShajieRewardQuest = ""
		// 退本必须把本次投放的道具**用 367 删实例**（A3 / A18）。
		// 不能用 366 置 0：客户端 find_least_item_id_by_type 取 count 最小的实例，
		// 置 0 会留下 count=0 的僵尸实例 —— 快捷栏点击永远选中它，383 反查失败，
		// 道具永久失效。
		f.clearItemUseTools(uid, a)
	}
	// 释放按人槽位（实体 id 段随之归还）。
	f.releaseStageSlot(uid)
	// 清内存 + 清磁盘：重复调用只会把零值再写一次，幂等。
	f.persistState(uid)
}

// clearItemUseTools 退本时删掉本次副本投放的道具。
//
// 删的是**实例**（367），不是把数量置 0 —— 理由见 ClearActive 里的注释（A18）。
// 必须同步清 st.Items 与 st.ItemInst，否则存档里道具还在，重登又出现；
// 且下次进副本发 365 时会复用已失效的实例 id，客户端 add_item 拒绝重复 id → 道具回不来。
func (f *ShajieFlow) clearItemUseTools(uid uint32, a *fs2server.PlayerActor) {
	f.clearItemUseToolsExcept(uid, a, nil)
}

// ClearQuestItems 清理副本任务道具。
// keepCurrentReq=true（暂离回城）时保留当前节点的 RequireItems/ConsumeItems，
// 保证重新进入 M007 时冰晶仍在；真退本传 false，全部清掉。
func (f *ShajieFlow) ClearQuestItems(uid uint32, keepCurrentReq bool) {
	if f == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	keep := map[string]bool{}
	if keepCurrentReq {
		// 暂离/回城后重进仍可能需要的前置道具（如 M007 冰晶）：全副本范围保留，
		// 不依赖当前节点是否还能取到（重登时内存任务链可能尚未恢复）。
		if f.Flow != nil {
			for _, c := range f.Flow.Copies {
				for _, n := range c.Nodes {
					for _, g := range n.RequireItems {
						if g.Item != "" {
							keep[g.Item] = true
						}
					}
					for _, g := range n.ConsumeItems {
						if g.Item != "" {
							keep[g.Item] = true
						}
					}
				}
			}
		}
		if node, _, ok := f.currentNode(uid); ok {
			for _, g := range node.RequireItems {
				if g.Item != "" {
					keep[g.Item] = true
				}
			}
			for _, g := range node.ConsumeItems {
				if g.Item != "" {
					keep[g.Item] = true
				}
			}
		}
	}
	f.clearItemUseToolsExcept(uid, a, keep)
}

// clearItemUseToolsExcept 是 clearItemUseTools 的可保留版本（keep 中的类型不删）。
func (f *ShajieFlow) clearItemUseToolsExcept(uid uint32, a *fs2server.PlayerActor, keep map[string]bool) {
	if f == nil || a == nil || a.State == nil || f.RemoveShortcutItems == nil {
		return
	}
	// 收集本局可能投放/发放过的任务道具类型：
	//   - item_use 的工具、入口发放、领奖实体、完成发放；
	//   - 节点完成发放、BOSS 前置/消耗（如 M007 冰晶）。
	// 退本时任务链可能已推进到别的节点，所以**遍历所有节点**收集，
	// 避免漏清已经完成、但道具还留在背包/快捷栏里的那些。
	types := map[string]bool{}
	if f.Flow != nil {
		for _, c := range f.Flow.Copies {
			for _, n := range c.Nodes {
				if iu := n.ItemUse; iu != nil {
					for _, t := range iu.Tools {
						if t.Item != "" {
							types[t.Item] = true
						}
					}
					if iu.Entry != nil {
						for _, g := range iu.Entry.Grants {
							if g.Item != "" {
								types[g.Item] = true
							}
						}
					}
					if iu.RewardEntity != nil {
						for _, g := range iu.RewardEntity.Grants {
							if g.Item != "" {
								types[g.Item] = true
							}
						}
					}
					for _, g := range iu.CompleteGrants {
						if g.Item != "" {
							types[g.Item] = true
						}
					}
				}
				for _, g := range n.GrantOnComplete {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
				for _, g := range n.RequireItems {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
				for _, g := range n.ConsumeItems {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
			}
		}
	}
	if len(types) == 0 {
		return
	}
	list := make([]string, 0, len(types))
	for cType := range types {
		if keep[cType] {
			continue
		}
		// 只清「确实还在身上」的道具：GrantItem 只写 BagStacks，不能只看 ItemInst。
		if bagHasCType(a.State, cType) || a.State.ItemInst[cType] != 0 {
			list = append(list, cType)
		}
	}
	if len(list) == 0 {
		return
	}
	f.RemoveShortcutItems(uid, list)
}

// RestoreActive 依据 PlayerState 的持久化字段重建本进程内的副本上下文。
// 只恢复权威副本名/关卡/难度/任务链下标，不切场景、不重开战、不重新投票。
func (f *ShajieFlow) RestoreActive(uid uint32, copyName string, step int32, difficulty, questID string) bool {
	return f.restoreActive(uid, copyName, step, difficulty, questID, true)
}

// restoreActive 是 RestoreActive 的可控落盘版本。登录 Pre 阶段传 persist=false，
// 等 ResendCurrentQuest 改写 PlayerState.QuestID 之后再由调用方统一 persistState，
// 避免磁盘上短暂保留旧 QuestID（质量门 CONCERNS #4）。
func (f *ShajieFlow) restoreActive(uid uint32, copyName string, step int32, difficulty, questID string, persist bool) bool {
	if f == nil || f.Data == nil || f.Quests == nil || copyName == "" || difficulty == "" {
		return false
	}
	cp := f.Data.CopyByName(copyName)
	if cp == nil || step < 0 || (step > 0 && !cp.HasStep(step)) {
		return false
	}
	// 任务链锚点三级回退：存档 QuestID → 当前 step 的主表 Process[].Quest →
	// 权威链首节点。绝不猜一个不在权威链里的任务 id。
	// 下标一律取 nodes[] 链（与推进逻辑同源），避免任务表额外变体导致错位。
	idx := f.chainIndex(copyName, questID)
	if idx < 0 && step > 0 && cp.HasStep(step) {
		idx = f.chainIndex(copyName, cp.Process[step-1].Quest)
	}
	if idx < 0 {
		idx = 0
	}
	cleared := map[int32]bool{}
	for i := int32(1); i <= int32(len(cp.Process)); i++ {
		if i <= step {
			cleared[i] = true
		}
	}
	// step=0 表示主表全通：不重发任何任务节点，只清掉可能残留的旧任务，
	// 让 649 显示“副本已完成，可点击离开”。
	if step == 0 && questID != "" {
		if q, ok := f.Quests.Quest(copyName, questID); ok && f.QuestFinish != nil {
			f.QuestFinish(uid, q)
		}
	}
	f.mu.Lock()
	if f.active == nil {
		f.active = map[uint32]string{}
	}
	if f.steps == nil {
		f.steps = map[uint32]int32{}
	}
	if f.difficulty == nil {
		f.difficulty = map[uint32]string{}
	}
	if f.cleared == nil {
		f.cleared = map[uint32]map[int32]bool{}
	}
	if f.questCopy == nil {
		f.questCopy = map[uint32]string{}
	}
	if f.questIndex == nil {
		f.questIndex = map[uint32]int{}
	}
	f.active[uid] = copyName
	f.steps[uid] = step
	f.difficulty[uid] = difficulty
	f.cleared[uid] = cleared
	if step == 0 {
		delete(f.questCopy, uid)
		delete(f.questIndex, uid)
	} else {
		f.questCopy[uid] = copyName
		f.questIndex[uid] = idx
	}
	f.mu.Unlock()
	// 重登恢复：把存档里的计时起点接回统计，已扣精力 / 已发经验直接在 PlayerState
	// 上读（647 与 652 合计都取那里），不重置为当前时刻。
	if f.Runs != nil && f.TM != nil && f.TM.World != nil {
		if _, ok := f.Runs.Get(uid); !ok {
			var start time.Time
			if a := f.TM.World.ByUID(uid); a != nil && a.State != nil && a.State.ShajieStartUnix > 0 {
				start = time.Unix(a.State.ShajieStartUnix, 0)
			}
			f.Runs.Restore(uid, copyName, step, difficulty, start)
		}
	}
	if persist {
		f.persistState(uid)
	}
	return true
}

// SeedActiveForExit 只为“离开副本”hook 种下副本名，不恢复任务、不写盘。
// 用于 Pre 阶段失败（如 difficulty 为空）但存档仍有 copyName 的场景：
// 临时 NPC 点击后仍能找到主表权威 ExitPos，而不是静默清不掉状态。
func (f *ShajieFlow) SeedActiveForExit(uid uint32, copyName string) {
	if f == nil || copyName == "" {
		return
	}
	f.mu.Lock()
	if f.active == nil {
		f.active = map[uint32]string{}
	}
	if _, ok := f.active[uid]; !ok {
		f.active[uid] = copyName
	}
	f.mu.Unlock()
}

// ResendCurrentQuest 重登后把当前任务链节点重新入栏并追踪（467/482）。
func (f *ShajieFlow) ResendCurrentQuest(uid uint32) {
	q, ok := f.currentQuest(uid)
	if !ok || f.QuestAdd == nil {
		return
	}
	f.mu.Lock()
	name := f.questCopy[uid]
	f.mu.Unlock()
	f.QuestAdd(uid, q, f.trackTargets(name, q.ID))
}

// setLoginContext / takeLoginContext 只在 flow.mu 下交换登录两阶段快照。
func (f *ShajieFlow) setLoginContext(uid uint32, ctx shajieLoginCtx) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.loginCtx == nil {
		f.loginCtx = map[uint32]shajieLoginCtx{}
	}
	f.loginCtx[uid] = ctx
	f.mu.Unlock()
}

func (f *ShajieFlow) takeLoginContext(uid uint32) (shajieLoginCtx, bool) {
	if f == nil {
		return shajieLoginCtx{}, false
	}
	f.mu.Lock()
	ctx, ok := f.loginCtx[uid]
	delete(f.loginCtx, uid)
	f.mu.Unlock()
	return ctx, ok
}

// RestoreFromLogin 是登录 **Pre** 阶段：恢复内存/任务状态并决定 stub 抑制。
// 648/647/649/650 不在这里发（客户端 300/472 之前会丢），留给 CompleteLoginRestore。
// 不再因为 InitPos 与存档 SceneID 不一致就放弃恢复：进本落盘早于异步 EnterScene
// 的几十毫秒窗口内断线也要能恢复；sceneMatched 只交给 Post 决定是否补临时出口。
func (f *ShajieFlow) RestoreFromLogin(st *fs2server.PlayerState) (bool, bool) {
	if f == nil || st == nil || st.ShajieCopyName == "" {
		return false, false
	}
	cp := f.Data.CopyByName(st.ShajieCopyName)
	if cp == nil {
		log.Printf("shajie_flow: 重登跳过 uid=%d，存档副本名 %q 无权威主表", st.UID, st.ShajieCopyName)
		return false, false
	}
	if st.ShajieDifficulty == "" {
		log.Printf("shajie_flow: 重登跳过 uid=%d，存档 %q 缺 difficulty（旧档/脏档）", st.UID, st.ShajieCopyName)
		return false, false
	}
	if !f.restoreActive(st.UID, st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty, st.QuestID, false) {
		return false, false
	}
	// QuestAdd 会把 q.ID 写回 PlayerState.QuestID；之后再落盘，避免磁盘短暂旧值。
	f.ResendCurrentQuest(st.UID)
	f.persistState(st.UID)
	hasTeam := f.TM != nil && f.TM.ByUID(st.UID) != nil
	sceneMatched := len(cp.InitPos) >= 3 && cp.InitPos[0] == st.SceneID
	f.setLoginContext(st.UID, shajieLoginCtx{
		restored: true, hasTeam: hasTeam, sceneMatched: sceneMatched,
		copyName: st.ShajieCopyName, step: st.ShajieStep,
	})
	return true, hasTeam
}

// CompleteLoginRestore 是登录 **Post** 阶段：capsule 300/472 之后补发队伍副本
// 上下文；队伍已散、场景不匹配或 Pre 失败时返回 false，调用方补临时离开 NPC。
func (f *ShajieFlow) CompleteLoginRestore(st *fs2server.PlayerState) bool {
	if f == nil || st == nil || st.ShajieCopyName == "" {
		return false
	}
	ctx, ok := f.takeLoginContext(st.UID)
	if ok && ctx.restored && ctx.hasTeam && ctx.sceneMatched {
		return f.resendGroupContext(st.UID, ctx.copyName, ctx.step)
	}
	// Pre 没成功也要让 658/临时入口找得到主表 ExitPos。
	f.SeedActiveForExit(st.UID, st.ShajieCopyName)
	return false
}

// resendGroupContext 给重登者本人补发 648（带 copy_name）与 647/649/650。
// 服务端 TeamManager 内存里队伍仍在时，客户端才能重新显示杀劫团面板的“离开副本”按钮。
func (f *ShajieFlow) resendGroupContext(uid uint32, copyName string, step int32) bool {
	if f == nil || f.Cfg == nil || f.TM == nil || f.TM.World == nil || f.Data == nil {
		return false
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return false
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return false
	}
	if err := SendGroupInfoWithCopy(a, f.Cfg, f.TM, team.ID, copyName); err != nil {
		log.Printf("shajie_flow: 重登 648 发送失败 uid=%d: %v", uid, err)
	}
	if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 重登 647 发送失败 uid=%d: %v", uid, err)
	}
	cp := f.Data.CopyByName(copyName)
	if step > 0 && cp != nil && cp.HasStep(step) {
		if err := SendGroupUpdateTaskDescWithData(a, f.Cfg, f.Data, copyName, step); err != nil {
			log.Printf("shajie_flow: 重登 649 发送失败 uid=%d: %v", uid, err)
		}
	} else {
		// step=0 是主表全通后的合法状态：仍要给“可点击离开”提示。
		if err := SendGroupUpdateTaskDescWithValues(a, f.Cfg, "副本已完成，可点击离开", 1); err != nil {
			log.Printf("shajie_flow: 重登 649(全通) 发送失败 uid=%d: %v", uid, err)
		}
	}
	if err := SendGroupUpdateTimeWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 重登 650 发送失败 uid=%d: %v", uid, err)
	}
	return true
}
