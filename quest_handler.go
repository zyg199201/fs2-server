package fs2server

import (
	"fmt"
	"log"
	"strings"
	"time"
)

// QuestEngine 主线任务链的接/交/完成核心逻辑（与 quest.go 里的斩妖/护送/
// 万兽鼎三套引擎并行不互斥）。
//
// 协议入口：488 接任务 / 489 交任务，复用 quest.go 的 HandleAcceptMission /
// HandleFinishMission；quest.go 按 task_id 前缀分派到这里。

// AcceptQuest 接取主线任务。
// 门禁：
//   - IsQuestUnlocked 必须返回 true（等级/境界/前置已完成/未接未交）；
//   - 玩家当前没有进行中的主线任务（ActiveQuestID 为空）。
//
// 写入状态：ActiveQuestID = id，QuestStepIndex=0，Progress/DoneFlag
// 初始化（已完成前置的 progress/flag 可能残留，但没关系，接新任务会覆盖）。
//
// 下发：469 入栏 + 473 追踪（接任务 NPC 可能同时是 travel/后续 fight 的起点，
// 追踪内容走 quest_config 里的 hint）。
func (svc *QuestService) AcceptQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	MigrateQuestState(st, time.Now().Unix())
	q, ok := QuestByID(taskID)
	if !ok {
		svc.tipQuest(sess, "服务器暂无此任务配置。")
		return
	}
	mainline := isMainlineQuestKind(q)
	// 主线同一时刻只能有一条；支线/日常可以和主线并行（槽本来就支持多条，
	// 这里只是把 ActiveQuestID 这个「显示位」留给主线）。
	if mainline && st.ActiveQuestID != "" {
		svc.tipQuest(sess, "已有主线任务进行中，先交完再来。")
		return
	}
	if questRepeatable(q) && dailyLimitReached(st, q) {
		svc.tipQuest(sess, "今天的次数已经用完了，明天再来。")
		return
	}
	if q.Kind == "event" && !questEventOpen(q) {
		svc.tipQuest(sess, "这个活动还没开放，留意一下开放时间。")
		return
	}
	if !IsQuestUnlocked(st, taskID) {
		svc.tipQuest(sess, "未满足接取条件（等级/境界/前置任务）。")
		return
	}
	if mainline || st.ActiveQuestID == "" {
		// 写入状态（P0：槽是权威，ActiveQuestID/QuestStepIndex 作镜像）。
		st.SetMainQuest(taskID, time.Now().Unix())
	} else {
		// 并行任务：只建槽，不动主线镜像。
		st.EnsureQuestSlot(taskID, time.Now().Unix())
		st.SetQuestStep(taskID, 0)
	}
	// 接任务前的旧 progress / done 位清掉（避免残留上一个任务）。
	purgeQuestDoneFlags(st, taskID)
	// 接任务本身就是 talk_npc 触发 → 如果 step[0] 是 talk_npc，
	// 把它标记为已完成并自动推进到 step[1]。
	if len(q.Steps) > 0 && q.Steps[0].Kind == "talk_npc" {
		st.MarkQuestStepDone(taskID, 0)
		if len(q.Steps) > 1 {
			st.SetQuestStep(taskID, 1)
			log.Printf("quest_engine: uid=%d 接任务 %q，自动推进 step 0→1 (talk_npc)", st.UID, taskID)
		}
	}
	svc.sendPacket(sess, BuildAddMission(taskID, 0))
	// 471+482 按**当前** step 下发（talk_npc 接取已自动推进到 step1），
	// 步骤行带 LookNpc 链接；同时 471 覆盖本地表清掉「客户端任务指引=追踪」。
	svc.refreshQuestTrack(sess, st)
	log.Printf("quest_engine: uid=%d 接任务 %q", st.UID, taskID)
}

// FinishQuest 提交主线任务。
// 门禁：
//   - ActiveQuestID == taskID（只能交当前进行中的那个）；
//   - IsQuestComplete 必须为 true（所有 step 达标）。
//
// 写入状态：CompletedQuests[id]=true，清 ActiveQuestID；自动推进：
// 若 quest_config 里有 next → 自动设置 ActiveQuestID=next 的 id、下发
// 入栏 + 追踪（但**不自动接**，IsQuestUnlocked 会判断前置是否满足；
// 如果不满足则保持未激活状态，等玩家手动从 NPC 接）。
//
// 下发：468 完成通知 + 469 入栏（如果自动接了下一环） + 473 追踪 + 经验奖励。
func (svc *QuestService) FinishQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	MigrateQuestState(st, time.Now().Unix())
	if st.QuestSlot(taskID) == nil {
		svc.tipQuest(sess, "这不是你当前进行的主线任务。")
		return
	}
	q, ok := QuestByID(taskID)
	if !ok {
		svc.tipQuest(sess, "任务配置丢失。")
		st.RemoveQuestSlot(taskID)
		return
	}
	// FinishQuest 由玩家点交任务 NPC（talk_npc）触发 → 自动把最后一步
	// talk_npc 标记完成，让 IsQuestComplete 能判定全 step 达标。
	// （quest 的典型结构：talk_npc[0] 接 + 中间 steps + talk_npc[last] 交）
	if len(q.Steps) > 0 {
		lastIdx := len(q.Steps) - 1
		if q.Steps[lastIdx].Kind == "talk_npc" {
			st.MarkQuestStepDone(taskID, int32(lastIdx))
		}
	}
	if !IsQuestComplete(st, taskID) {
		svc.tipQuest(sess, "任务还没完成，继续加油。")
		return
	}
	// 标记已完成 + 写完成时刻 + 清任务槽（槽删掉后重复交付会被门禁挡住）。
	if st.CompletedQuests == nil {
		st.CompletedQuests = map[string]bool{}
	}
	if st.QuestLog == nil {
		st.QuestLog = map[string]int64{}
	}
	// 日常/活动是**可重复**任务：只记次数，不写永久完成，否则下次（第二天/下个窗口）接不到。
	if questRepeatable(q) {
		AddDailyQuestDone(st, taskID)
		// 日常任务池：完成一次 → 活动账本 +1（满额自动结算赏金，同一天只发一次）。
		if isDailyPoolQuest(q) {
			if aid, ok := PoolActivityIDForQuest(st, taskID); ok {
				ActivityProgress(st, aid, 1)
			}
		}
	} else {
		st.CompletedQuests[taskID] = true
	}
	st.QuestLog[taskID] = time.Now().Unix()
	if st.ActiveQuestID == taskID {
		st.ClearMainQuest()
	} else {
		st.RemoveQuestSlot(taskID)
	}
	delete(st.QuestProgress, taskID)
	purgeQuestDoneFlags(st, taskID)

	// 发 468 完成通知 + 469 删旧入栏。本服任务奖励一次性发放，没有「任选其一」的
	// 语义，不再弹 477 奖励面板——该面板要求先点中一个物品图标才放行完成按钮，
	// 纯经验/金钱任务没有可点图标，点「完成」只会被「请选择一样奖励」卡住。
	svc.sendPacket(sess, BuildFinishMission(taskID))
	svc.sendPacket(sess, BuildDelMission(taskID, 1))
	// 剧情类任务有歌词就播第一句（475 是逐帧推进的歌词条，last_frame=1 表示单句）。
	if len(q.Lyric) > 0 && q.Lyric[0] != "" {
		svc.sendPacket(sess, BuildShowLyric(q.Lyric[0], 1))
	}

	// 自动推进：next quest 满足条件 → 激活并下发。
	// 同样自动标记 step[0]（talk_npc 接任务门禁）+ 推进 step index。
	if q.Next != "" && IsQuestUnlocked(st, q.Next) {
		st.SetMainQuest(q.Next, time.Now().Unix())
		nq, _ := QuestByID(q.Next)
		if nq != nil && len(nq.Steps) > 0 && nq.Steps[0].Kind == "talk_npc" {
			st.MarkQuestStepDone(q.Next, 0)
			if len(nq.Steps) > 1 {
				st.SetQuestStep(q.Next, 1)
				log.Printf("quest_engine: uid=%d 自动推进 %q→%q，step 0→1 (talk_npc)", st.UID, taskID, q.Next)
			}
		}
		if nq != nil {
			svc.sendPacket(sess, BuildAddMission(q.Next, 0))
			// 按**推进后的 step**下发 471+482：此前用 firstStepHint（=step0 文案）
			// 且是纯文本，导致“接上了但小窗还显示上一环目标、也无法寻路”
			//（2026-12-11 用户反馈“后续任务没接上、没有自动寻路”）。
			svc.refreshQuestTrack(sess, st)
			log.Printf("quest_engine: uid=%d 自动推进到 %q", st.UID, q.Next)
		}
	} else if q.Next != "" {
		// 下一环存在但门槛未到（等级/境界不够）：明确告诉玩家差什么，不能
		// 交完任务就静默断链——那样任务栏清空，玩家不知道要干什么。
		if nq, ok := QuestByID(q.Next); ok {
			var need []string
			if int32(st.Level) < nq.LevelReq {
				need = append(need, "等级"+itoaI32(nq.LevelReq)+"级")
			}
			if int32(st.JIngjie) < nq.JingjieReq {
				need = append(need, "境界"+itoaI32(nq.JingjieReq))
			}
			if len(need) > 0 {
				svc.tipQuest(sess, "下一环【"+nq.Name+"】需要"+strings.Join(need, "、")+"后自动接取，先去历练提升吧。")
			}
		}
	}
	// 发奖励。
	svc.grantQuestReward(sess, q)
	// 发奖可能升级跨过门槛：主线槽还空着时（例如刚交的是支线/日常，或上一环
	// 因等级/境界没接上）顺手把主线下一环接回来，别让任务栏空着没引导。
	if st.ActiveQuestID == "" {
		svc.autoAcceptNextQuest(sess, st)
	}
	// 奖励一次性到账，用对话小窗回一条奖励小结（替代原来的 477 选择奖励面板）。
	svc.tipQuest(sess, questRewardSummary(q, st))
	log.Printf("quest_engine: uid=%d 交任务 %q 完成", st.UID, taskID)
}

// questRewardSummary 拼交任务的奖励小结：经验/金钱/物品按一次性发放口径列出。
// 日常/活动配置 exp=0，实际补发的是等级缩放经验，按补发口径显示。
func questRewardSummary(q *QuestConfig, st *PlayerState) string {
	parts := []string{"任务完成"}
	if q.Reward.Exp > 0 {
		parts = append(parts, "经验 "+itoaI32(q.Reward.Exp))
	} else if questRepeatable(q) && st != nil && !isDailyPoolQuest(q) {
		if bonus := dailyQuestBonusExp(st); bonus > 0 {
			parts = append(parts, "经验 "+itoaI32(int32(bonus)))
		}
	}
	if q.Reward.Money > 0 {
		parts = append(parts, "金钱 "+itoaI32(q.Reward.Money))
	}
	for _, itemID := range q.Reward.Items {
		if itemID != "" {
			parts = append(parts, "物品 "+itemID)
		}
	}
	return strings.Join(parts, "、")
}

// autoAcceptNextQuest 玩家没有进行中的主线时，自动接取“前置已完成、自身未完成”的
// 下一环。用于：任务链后续节点是新补的（交完旧链尾后不会凭空接上）、或登录时链断开。
// 返回 true 表示已接上。
func (svc *QuestService) autoAcceptNextQuest(sess *session, st *PlayerState) bool {
	if svc.Server == nil || sess == nil || st == nil || st.ActiveQuestID != "" {
		return false
	}
	for _, id := range QuestIDs() {
		if st.CompletedQuests[id] {
			continue
		}
		q, ok := QuestByID(id)
		if !ok || q.Prev == "" || !st.CompletedQuests[q.Prev] {
			continue
		}
		if !IsQuestUnlocked(st, id) {
			continue
		}
		svc.AcceptQuest(sess, id)
		return st.ActiveQuestID == id
	}
	return false
}

// questNeedsMissionInfo 判断是否需要下发 471（客户端本地表里没有该任务才发）。
func questNeedsMissionInfo(q *QuestConfig) bool {
	return q != nil && !q.ClientKnown
}

// refreshQuestTrack 重新下发当前 step 的 482 追踪条（任务名 + 带 LookNpc 链接的步骤行），
// 供 travel/fight/collect 步骤自动完成、QuestStepIndex 推进后即时刷新任务小窗。
func (svc *QuestService) refreshQuestTrack(sess *session, st *PlayerState) {
	if sess == nil || st == nil || st.ActiveQuestID == "" {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || int(idx) >= len(q.Steps) {
		return
	}
	cur := q.Steps[idx]
	desc := cur.Hint
	if desc == "" {
		desc = q.Name
	}
	var target TrackTarget
	switch cur.Kind {
	case "travel":
		target = TrackTarget{cur.Scene, cur.X, cur.Y, cur.Hint}
	case "talk_npc":
		target = TrackTarget{cur.NPCScene, 0, 0, cur.NPCName}
	default:
		// fight/collect：配置了场景坐标就用它（客户端追踪箭头/寻路目标更准）。
		if cur.Scene != 0 {
			target = TrackTarget{cur.Scene, cur.X, cur.Y, cur.Hint}
		} else {
			target = TrackTarget{st.SceneID, 0, 0, cur.Hint}
		}
	}
	// 471 只有「客户端本地表没有这个任务」时才发（client_known=false）：
	// 471 是整表覆盖，服务端缺的字段会被客户端置 0——历史上奖励全 0、章节归属
	// 写错成「【一章一回】商纣无道民生怨」都是这条造成的。
	if questNeedsMissionInfo(q) {
		cat := q.Category
		if cat == "" {
			cat = q.Name
		}
		svc.sendPacket(sess, BuildMissionInfo(st.ActiveQuestID, q.Name, cat, q.Background,
			[][2]interface{}{{0, desc}}))
	}
	svc.sendPacket(sess, BuildTrackDesc(st.ActiveQuestID, 0, desc,
		[]string{q.Name, questStepTrackLine(desc, cur)}, []TrackTarget{target}))
	log.Printf("quest_engine: uid=%d 刷新追踪 quest=%q step=%d kind=%s", st.UID, st.ActiveQuestID, idx, cur.Kind)
	// 当前步骤是战斗：有落点的刷出怪物实体，等玩家点「动手」；没落点的才自动开战
	//（2026-12-14 用户口径：不要暗雷，要看得见、点得到的怪）。
	if cur.Kind == "fight" {
		if questFightHasSpot(cur) {
			svc.questFightSpawn(sess, st)
		} else {
			svc.scheduleQuestFight(sess, st, cur)
		}
	}
}

// questTrackTargets 根据 quest_config 的 steps 构造追踪 target 列表。
// 接任务时用：如果第一步是 travel → target 是目标场景坐标；
// 如果是 talk_npc → target 是该 NPC 所在场景坐标；
// 如果是 fight → target 是怪物当前可能的刷新场景（暂用玩家当前场景兜底）。
func (svc *QuestService) questTrackTargets(q *QuestConfig) []TrackTarget {
	if q == nil || len(q.Steps) == 0 {
		return nil
	}
	// 取第一个 step 构造一个 target（客户端只需要知道大致方向）。
	first := q.Steps[0]
	switch first.Kind {
	case "travel":
		return []TrackTarget{{first.Scene, first.X, first.Y, first.Hint}}
	case "talk_npc":
		return []TrackTarget{{first.NPCScene, 0, 0, first.Hint}}
	case "fight":
		return []TrackTarget{{1001, 0, 0, first.Hint}} // fight 暂时用玩家当前场景
	case "collect":
		return []TrackTarget{{1001, 0, 0, first.Hint}}
	}
	return nil
}

// grantQuestReward 发任务奖励。经验走 GrantExp，物品走 s.ItemRewardFn
// 注入钩子（main.go 注入为 handlers.GrantItem；nil 时跳过物品，安全兜底）。
func (svc *QuestService) grantQuestReward(sess *session, q *QuestConfig) {
	if sess == nil || q == nil {
		return
	}
	if q.Reward.Exp > 0 {
		GrantExp(sess, uint32(q.Reward.Exp))
	} else if questRepeatable(q) && sess.actor != nil && sess.actor.State != nil && !isDailyPoolQuest(q) {
		// 日常/活动配置经验为 0（客户端表如此），按等级补一份，否则做完没有收益。
		// 活动任务池除外：真实奖励是活动面板赏金，再补经验会让「师门 20 次/天」打穿升级曲线。
		if bonus := dailyQuestBonusExp(sess.actor.State); bonus > 0 {
			GrantExp(sess, bonus)
			log.Printf("quest_engine: uid=%d 日常/活动 %q 补发经验 +%d（等级 %d 的 1/20 升级经验）",
				sess.actor.State.UID, q.ID, bonus, sess.actor.State.Level)
		}
	}
	// 金钱直接进 Cash（客户端 471/477 面板展示的奖励数就是这个口径）。
	if q.Reward.Money > 0 && sess.actor != nil && sess.actor.State != nil {
		sess.actor.State.Cash += uint64(q.Reward.Money)
		log.Printf("quest_engine: uid=%d 任务 %q 奖励金钱 +%d (Cash=%d)",
			sess.actor.State.UID, q.ID, q.Reward.Money, sess.actor.State.Cash)
	}
	if svc.ItemRewardFn != nil {
		for _, itemID := range q.Reward.Items {
			if itemID == "" {
				continue
			}
			svc.ItemRewardFn(sess.actor, itemID, 1)
		}
	}
}

// tipQuest 给玩家发一个简短的 NPC 对话提示（复用现有 BuildNPCTalk）。
func (svc *QuestService) tipQuest(sess *session, msg string) {
	svc.sendPacket(sess, BuildNPCTalk(0, "", "", msg))
}

// isQuestEngineID 判断 task_id 是否属于 QuestEngine 管辖的主线任务。
// 目前以 "jq_new" 开头识别（jq_newM* 是客户端主线任务的标准前缀），
// 后续按需要扩展。
func isQuestEngineID(taskID string) bool {
	return strings.HasPrefix(taskID, "jq_new")
}

// SaveQuestProgress 如果启用了立即落盘（与 quest.go 里斩妖交任务一致），
// 调 SavePlayer。quest_engine 内部不自动调用——因为状态变更点（接/交）
// 是同步的，调用方（quest.go 分派处）或 FinishQuest 内部按需调。
func (svc *QuestService) SaveQuestProgress(st *PlayerState) {
	if st == nil || svc.Cfg == nil || svc.Cfg.PlayersDir == "" {
		return
	}
	if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("quest_engine: uid=%d 落盘失败: %v", st.UID, err)
	}
}

// errQuestInternal 内部占位错误（QuestEngine 不需要对外抛 error，
// 所有错误都通过 tipQuest 给玩家发提示）。
func errQuestInternal(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}
