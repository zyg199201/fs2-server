package handlers

import (
	proto "fs2server/internal/protocol"
	shajiepkg "fs2server/internal/shajie"
	"log"
	"sync"
	"time"

	"fs2server"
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
	CopyIDs *shajiepkg.ShajieCopyIDDataFile
	Rewards *shajiepkg.ShajieRewardDataFile
	Runs    *fs2server.ShajieRunManager
	Quests  *shajiepkg.ShajieQuestDataFile

	// QuestAdd / QuestFinish 把服务端任务链同步到客户端任务栏（467/482/470/469）。
	// handlers 包不能碰 session，闭包由 main.go 用 Server 能力注入。
	// QuestAdd 带 targets：追踪栏要靠它驱动司南寻路到当前节点目标。
	QuestAdd    func(uid uint32, q shajiepkg.ShajieQuest, targets []fs2server.TrackTarget)
	QuestFinish func(uid uint32, q shajiepkg.ShajieQuest)

	// Flow 是任务链阶段流程配置（shajie_flow_data.json）。nil = 不跑阶段引擎，
	// 退回「点 BOSS 批量补齐前置节点」的旧行为。
	Flow *fs2server.ShajieFlowDataFile
	// Achievements 是杀劫成就配置（shajie_achievement_data.json）。nil = 不判定成就。
	Achievements *shajiepkg.ShajieAchievementDataFile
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
	// StartFight 启动副本战斗（Server.Shajie().StartPartyFightByUIDs 的闭包）。
	StartFight func(leaderUID uint32, participants []int32, enemies []*fs2server.FightEnemy, opts fs2server.FightOpts)
	// GrantExp 发经验（Server.Shajie().GrantExpByUID 的闭包）。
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
	// patrolBlind：队伍局 → 任务 id → 巡逻失明截止 unix 秒（真眼识破，玲珑塔）。
	patrolBlind map[stageRunKey]map[string]int64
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
		fs2server.SetShajieCopy(st, "", 0, "")
	} else {
		fs2server.SetShajieCopy(st, name, step, diff)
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
func (f *ShajieFlow) currentQuest(uid uint32) (shajiepkg.ShajieQuest, bool) {
	if f == nil || f.Quests == nil {
		return shajiepkg.ShajieQuest{}, false
	}
	f.mu.Lock()
	name, idx := f.questCopy[uid], f.questIndex[uid]
	f.mu.Unlock()
	nodes := f.chainNodes(name)
	if idx < 0 || idx >= len(nodes) {
		return shajiepkg.ShajieQuest{}, false
	}
	if q, ok := f.Quests.Quest(name, nodes[idx].Quest); ok {
		return q, true
	}
	// 阶段节点引用的任务键在任务表缺失时，仍按 quest id 入栏（文案为空），
	// 启动期数据守卫会拦下这种脏配置；这里只做兜底，不臆造任务名。
	return shajiepkg.ShajieQuest{ID: nodes[idx].Quest}, true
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
	q := shajiepkg.ShajieQuest{ID: nodes[idx].Quest}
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
				q = shajiepkg.ShajieQuest{ID: nodes[cur].Quest}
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
	// 通关即解散队伍：杀劫队伍是临时组队，不需要玩家再点「离开杀劫」走散队流程。
	// 那条流程会先经过 TeamLeave/templeave，最容易留下队长/暂离错位（真机 12-14）。
	f.dissolveTeamAfterClear(uid)
}

// dissolveTeamAfterClear 通关（任务链末节点完成）后自动解散 uid 所在队伍。
//
// 背景（2026-12-14 真机反馈）：「杀完 boss 通关后要点离开杀劫再散队，不然队伍
// 状态异常，无法解散队伍，也无法回归队伍」。根因是散队要经过 352/353/364 那一套
// 离队+暂离路径，任何一步的顺序错位都会留下「队长看到自己是队长、队友看到自己
// 只是暂离」的脏状态。改成通关即散：此时 boss 已死、副本已判定通关，队伍关系
// 直接拆掉，玩家随后从单人出口离开即可，永远不会再走到那两条路径上。
//
// 口径：只拆关系 + 发面板帧；不动场景、不传副本进度（人还在副本里，单人随时可走）。
// 解散前先把暂离标记清零——解散后残留 temp_leave 正是之前"归不了队"的那个坑。
func (f *ShajieFlow) dissolveTeamAfterClear(uid uint32) {
	if f == nil || f.TM == nil || f.Cfg == nil {
		return
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return
	}
	uids := f.TM.MemberUIDs(uid)
	if len(uids) <= 1 {
		return // 单人队伍没有解散语义
	}
	teamID := team.ID
	for _, u := range uids {
		f.TM.SetTempLeave(u, false) // 错位状态先抹平，再拆关系
	}
	// uids 是快照：HandleLeave 会改成员表，不能边遍历边问 MemberUIDs。
	// 逐个离队（队长走时自动转让，最后一人离开时整队销毁）。
	for _, u := range uids {
		f.TM.HandleLeave(u)
		// 334 含本人：客户端靠这一帧关队伍面板/播离队。
		broadcastLeaveTeam(f.Cfg, f.TM, u, uids)
		if a := f.TM.World.ByUID(u); a != nil {
			sendPlayerLockTo(a, f.Cfg, 0)
		}
	}
	// 补空 648：杀劫组队面板走 group_info 那一套，队伍销毁后要确定性归零。
	for _, u := range uids {
		if a := f.TM.World.ByUID(u); a != nil {
			if err := SendGroupInfoEmpty(a, f.Cfg); err != nil {
				log.Printf("shajie: 通关解散后空 648 发送失败 uid=%d: %v", u, err)
			}
		}
	}
	log.Printf("shajie: 通关自动解散队伍 team=%d 成员=%v", teamID, uids)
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
			// P3 局内状态、东海按人玩法状态按新一局清零。
			fs2server.ResetShajieRun(a.State, startUnix, true)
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
