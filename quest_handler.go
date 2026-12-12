package fs2server

import (
	"fmt"
	"log"
	"strings"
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
func (s *Server) AcceptQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	if st.ActiveQuestID != "" {
		s.tipQuest(sess, "已有主线任务进行中，先交完再来。")
		return
	}
	q, ok := QuestByID(taskID)
	if !ok {
		s.tipQuest(sess, "服务器暂无此任务配置。")
		return
	}
	if !IsQuestUnlocked(st, taskID) {
		s.tipQuest(sess, "未满足接取条件（等级/境界/前置任务）。")
		return
	}
	// 写入状态。
	st.ActiveQuestID = taskID
	st.QuestStepIndex = 0
	if st.QuestProgress == nil {
		st.QuestProgress = map[string]int32{}
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	// 接任务前的旧 progress / doneFlag 清掉（避免残留上一个任务）。
	delete(st.QuestProgress, taskID)
	purgeQuestDoneFlags(st, taskID)
	// 接任务本身就是 talk_npc 触发 → 如果 step[0] 是 talk_npc，
	// 把它标记为已完成并自动推进到 step[1]。
	// doneFlag 改成 step 粒度：key = questID + "__" + stepIndex。
	if len(q.Steps) > 0 && q.Steps[0].Kind == "talk_npc" {
		st.QuestDoneFlags[taskID+"__0"] = true
		if len(q.Steps) > 1 {
			st.QuestStepIndex = 1
			log.Printf("quest_engine: uid=%d 接任务 %q，自动推进 step 0→1 (talk_npc)", st.UID, taskID)
		}
	}
	s.sendPacket(sess, BuildAddMission(taskID, 0))
	// 471+482 按**当前** step 下发（talk_npc 接取已自动推进到 step1），
	// 步骤行带 LookNpc 链接；同时 471 覆盖本地表清掉「客户端任务指引=追踪」。
	s.refreshQuestTrack(sess, st)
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
func (s *Server) FinishQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	if st.ActiveQuestID != taskID {
		s.tipQuest(sess, "这不是你当前进行的主线任务。")
		return
	}
	q, ok := QuestByID(taskID)
	if !ok {
		s.tipQuest(sess, "任务配置丢失。")
		st.ActiveQuestID = ""
		return
	}
	// FinishQuest 由玩家点交任务 NPC（talk_npc）触发 → 自动把最后一步
	// talk_npc 标记 doneFlag，让 IsQuestComplete 能判定全 step 达标。
	// （quest 的典型结构：talk_npc[0] 接 + 中间 steps + talk_npc[last] 交）
	if len(q.Steps) > 0 {
		lastIdx := len(q.Steps) - 1
		if q.Steps[lastIdx].Kind == "talk_npc" {
			st.QuestDoneFlags[taskID+"__"+itoaI(lastIdx)] = true
		}
	}
	if !IsQuestComplete(st, taskID) {
		s.tipQuest(sess, "任务还没完成，继续加油。")
		return
	}
	// 标记已完成 + 清激活。
	if st.CompletedQuests == nil {
		st.CompletedQuests = map[string]bool{}
	}
	st.CompletedQuests[taskID] = true
	st.ActiveQuestID = ""
	st.QuestStepIndex = 0
	delete(st.QuestProgress, taskID)
	purgeQuestDoneFlags(st, taskID)

	// 发 468 完成通知 + 469 删旧入栏。
	s.sendPacket(sess, BuildFinishMission(taskID))
	s.sendPacket(sess, BuildDelMission(taskID, 1))

	// 自动推进：next quest 满足条件 → 激活并下发。
	// 同样自动标记 step[0]（talk_npc 接任务门禁）doneFlag + 推进 step index。
	if q.Next != "" && IsQuestUnlocked(st, q.Next) {
		st.ActiveQuestID = q.Next
		st.QuestStepIndex = 0
		purgeQuestDoneFlags(st, q.Next) // 清新 quest 的残留（防重复接）
		nq, _ := QuestByID(q.Next)
		if nq != nil && len(nq.Steps) > 0 && nq.Steps[0].Kind == "talk_npc" {
			st.QuestDoneFlags[q.Next+"__0"] = true
			if len(nq.Steps) > 1 {
				st.QuestStepIndex = 1
				log.Printf("quest_engine: uid=%d 自动推进 %q→%q，step 0→1 (talk_npc)", st.UID, taskID, q.Next)
			}
		}
		if nq != nil {
			s.sendPacket(sess, BuildAddMission(q.Next, 0))
			// 按**推进后的 step**下发 471+482：此前用 firstStepHint（=step0 文案）
			// 且是纯文本，导致“接上了但小窗还显示上一环目标、也无法寻路”
			//（2026-12-11 用户反馈“后续任务没接上、没有自动寻路”）。
			s.refreshQuestTrack(sess, st)
			log.Printf("quest_engine: uid=%d 自动推进到 %q", st.UID, q.Next)
		}
	}

	// 发奖励。
	s.grantQuestReward(sess, q)
	log.Printf("quest_engine: uid=%d 交任务 %q 完成", st.UID, taskID)
}

// autoAcceptNextQuest 玩家没有进行中的主线时，自动接取“前置已完成、自身未完成”的
// 下一环。用于：任务链后续节点是新补的（交完旧链尾后不会凭空接上）、或登录时链断开。
// 返回 true 表示已接上。
func (s *Server) autoAcceptNextQuest(sess *session, st *PlayerState) bool {
	if s == nil || sess == nil || st == nil || st.ActiveQuestID != "" {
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
		s.AcceptQuest(sess, id)
		return st.ActiveQuestID == id
	}
	return false
}

// refreshQuestTrack 重新下发当前 step 的 482 追踪条（任务名 + 带 LookNpc 链接的步骤行），
// 供 travel/fight/collect 步骤自动完成、QuestStepIndex 推进后即时刷新任务小窗。
func (s *Server) refreshQuestTrack(sess *session, st *PlayerState) {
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
	// 每步刷新都重发 471 覆盖本地任务表：清掉「客户端任务指引=追踪」，
	// 否则小窗会再次长出“点击下划线内容自动寻路”提示。
	s.sendPacket(sess, BuildMissionInfo(st.ActiveQuestID, q.Name, "【一章一回】商纣无道民生怨", "",
		[][2]interface{}{{0, desc}}))
	s.sendPacket(sess, BuildTrackDesc(st.ActiveQuestID, 0, desc,
		[]string{q.Name, questStepTrackLine(desc, cur)}, []TrackTarget{target}))
	log.Printf("quest_engine: uid=%d 刷新追踪 quest=%q step=%d kind=%s", st.UID, st.ActiveQuestID, idx, cur.Kind)
	// 当前步骤是战斗：自动开战（延迟到 482 下发后，避免与场景重建/收场动画打架）。
	if cur.Kind == "fight" {
		s.scheduleQuestFight(sess, st, cur)
	}
}

// questTrackTargets 根据 quest_config 的 steps 构造追踪 target 列表。
// 接任务时用：如果第一步是 travel → target 是目标场景坐标；
// 如果是 talk_npc → target 是该 NPC 所在场景坐标；
// 如果是 fight → target 是怪物当前可能的刷新场景（暂用玩家当前场景兜底）。
func (s *Server) questTrackTargets(q *QuestConfig) []TrackTarget {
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
func (s *Server) grantQuestReward(sess *session, q *QuestConfig) {
	if sess == nil || q == nil {
		return
	}
	if q.Reward.Exp > 0 {
		GrantExp(sess, uint32(q.Reward.Exp))
	}
	// money 暂时没实装到 PlayerState（现有 PlayerState 没有 Money 字段），跳过。
	if s.ItemRewardFn != nil {
		for _, itemID := range q.Reward.Items {
			if itemID == "" {
				continue
			}
			s.ItemRewardFn(sess.actor, itemID, 1)
		}
	}
}

// tipQuest 给玩家发一个简短的 NPC 对话提示（复用现有 BuildNPCTalk）。
func (s *Server) tipQuest(sess *session, msg string) {
	s.sendPacket(sess, BuildNPCTalk(0, "", "", msg))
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
func (s *Server) SaveQuestProgress(st *PlayerState) {
	if st == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("quest_engine: uid=%d 落盘失败: %v", st.UID, err)
	}
}

// errQuestInternal 内部占位错误（QuestEngine 不需要对外抛 error，
// 所有错误都通过 tipQuest 给玩家发提示）。
func errQuestInternal(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}
