package fs2server

import (
	"log"
	"strings"
	"time"
)

// NormalizeQuest 在登录回放的 Normalize 阶段被调用，做四件事：
//  1. 所有 map 字段惰性建表（老档缺字段读出来是 nil，不能直接写）；
//  2. 把老档的单任务字段迁移进任务槽 Quests（Idempotent，见 quest_runtime.go）；
//  3. ActiveQuestID 非空时校验合法性（quest 必须存在于 quest_config.json，
//     step 必须在该 quest 的 steps 范围内，非法则清空避免后续读脏数据崩）；
//  4. 跳过已完成的 step，并把结果写回槽与旧镜像字段。
func NormalizeQuest(st *PlayerState) {
	if st == nil {
		return
	}
	if st.QuestProgress == nil {
		st.QuestProgress = map[string]int32{}
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	if st.CompletedQuests == nil {
		st.CompletedQuests = map[string]bool{}
	}
	MigrateQuestState(st, time.Now().Unix())
	if st.ActiveQuestID == "" {
		return
	}
	q, ok := QuestByID(st.ActiveQuestID)
	if !ok {
		// 配置里找不到（可能是 Step 1 只补了链的一段，重登时 active 了一个
		// 暂未配置的节点）—— 清掉，让玩家自然接后续配置的节点。
		delete(st.Quests, st.ActiveQuestID)
		st.ActiveQuestID = ""
		st.QuestStepIndex = 0
		return
	}
	rt := st.EnsureQuestSlot(st.ActiveQuestID, time.Now().Unix())
	// 槽是新权威，但要兼容「镜像比槽新」（迁移前旧代码只写镜像）与
	// 「槽比镜像新」（新代码只写槽）两种情况：取较大者再校验边界。
	step := rt.Step
	if st.QuestStepIndex > step {
		step = st.QuestStepIndex
	}
	if step < 0 || int(step) >= len(q.Steps) {
		step = 0
	}
	// 跳过已完成的 step：配置调整（如把单步任务改成 talk→fight→talk）后，
	// Step 可能停在已 done 的 talk 步——既不会再推进，也交不了任务
	//（2026-12-11 用户反馈“姬发领不了任务”：M028 卡在已完成的 step0）。
	for int(step) < len(q.Steps)-1 && st.QuestStepIsDone(q.ID, step) {
		step++
	}
	rt.Step = step
	st.QuestStepIndex = step
}

// CurrentQuest 返回玩家当前激活的主线任务配置 + 当前 step index，
// 以及一个 bool 表示是否有激活任务（false 时前两个返回值都是零值，不要读）。
//
// 调用方须知：返回的 *QuestConfig 指向 quest_config.json 加载时的共享
// 内存，只读即可——不要改它。
func CurrentQuest(st *PlayerState) (*QuestConfig, int32, bool) {
	if st == nil || st.ActiveQuestID == "" {
		return nil, 0, false
	}
	q, ok := QuestByID(st.ActiveQuestID)
	if !ok {
		return nil, 0, false
	}
	return q, st.QuestStepOf(st.ActiveQuestID), true
}

// IsQuestComplete 判断给定 quest_id 是否**所有 step 都完成了但未交**。
// （已交的 quest 在 CompletedQuests 里，该函数只看 step 全 done 的状态。）
//
// 判定逻辑：逐 step 检查，四种 kind 各有自己的完成条件。
// doneFlag 改成 step 粒度，key = questID + "__" + stepIndex，避免一个 step
// 被标记 done 就污染整个 quest 的判定。
func IsQuestComplete(st *PlayerState, questID string) bool {
	if st == nil {
		return false
	}
	q, ok := QuestByID(questID)
	if !ok {
		return false
	}
	for i, step := range q.Steps {
		if !questStepDone(st, questID, i, step) {
			return false
		}
	}
	return true
}

// questStepDone 判断单个 step 是否达标（读任务槽，无槽回落旧字段）。
// 显式 done 位优先：hook 已经判定过（如击杀达标）就直接算完成，
// 避免「进度计数与 done 位口径不一致」导致交不了任务。
func questStepDone(st *PlayerState, questID string, i int, step QuestStepCfg) bool {
	if st.QuestStepIsDone(questID, int32(i)) {
		return true
	}
	switch step.Kind {
	case "fight":
		return step.EnemyCount <= 0 || st.QuestCount(questID, questID) >= step.EnemyCount
	case "collect":
		if step.Count <= 0 {
			return true
		}
		return st.QuestCount(questID, questID+"__"+step.ItemID) >= step.Count
	case "talk_npc", "travel":
		return st.QuestStepIsDone(questID, int32(i))
	case "daily_done":
		// 【升级推荐】：今天已完成的不同日常条数（可限定族）。
		return DailyDoneCount(st, step.DailyFamily) >= step.Count
	case "daily_kill":
		// 【升级推荐】每日历练：今天普通战斗胜利场次。
		return DailyKillCount(st) >= step.Count
	case "daily_party_kill":
		// 阵法修炼：今天「队伍≥2 人」的普通战斗胜利场次。
		return DailyTeamKillCount(st) >= step.Count
	}
	return true
}

// questReadyToFinish 判断能否在交任务 NPC 处交付。
//
// 关键：最后一步 talk_npc 是**交付动作本身**，它要等玩家点“完成”才写 doneFlag，
// 所以不能用 IsQuestComplete 判定（否则“完成”选项永远出不来——2026-12-11 用户
// 反馈“点击武王完成不了任务”的根因之一）。其余步骤必须全部达标。
func questReadyToFinish(st *PlayerState, q *QuestConfig) bool {
	if st == nil || q == nil || len(q.Steps) == 0 {
		return false
	}
	lastIdx := len(q.Steps) - 1
	if q.Steps[lastIdx].Kind != "talk_npc" {
		return IsQuestComplete(st, q.ID)
	}
	for i, step := range q.Steps {
		if i == lastIdx {
			continue
		}
		if !questStepDone(st, q.ID, i, step) {
			return false
		}
	}
	return true
}

// itoaI 把 int → string（零分配，包内私有）。
func itoaI(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// IsQuestUnlocked 判定给定 quest_id 当前是否对玩家**可接**：
//  1. 玩家尚未接也未交（ActiveQuestID ≠ id && CompletedQuests[id] != true）；
//  2. 等级 >= level_req，境界 >= jingjie_req；
//  3. 前置 quest 已完成（prev 为空表示链头，自动解锁）。
//
// 调用方须知：配置未加载或配置里找不到该 quest 时返回 false，不会 panic。
func IsQuestUnlocked(st *PlayerState, questID string) bool {
	if st == nil {
		return false
	}
	if st.ActiveQuestID == questID {
		return false
	}
	q, ok := QuestByID(questID)
	if !ok {
		return false
	}
	// 日常/活动可重复：不看永久完成，只看当天的次数上限。
	if questRepeatable(q) {
		if dailyLimitReached(st, q) {
			return false
		}
	} else if st.CompletedQuests[questID] {
		return false
	}
	// 活动任务只在开放窗口内可接。
	if !questEventOpen(q) {
		return false
	}
	if st.Level < uint32(q.LevelReq) {
		return false
	}
	if st.JIngjie < uint32(q.JingjieReq) {
		return false
	}
	if q.Prev != "" {
		// 日常/活动链的前置是**今天做过**，不是永久完成（它们不进 CompletedQuests）。
		if questRepeatable(q) {
			if DailyQuestUsed(st, q.Prev) == 0 {
				return false
			}
		} else if !st.CompletedQuests[q.Prev] {
			return false
		}
	}
	return true
}

// UnlockedQuests 返回当前所有对玩家可接的主线任务（按 quest_config.json
// 里的原始顺序返回，不排序）。空切片 = 没有任何可接的主线任务。
func UnlockedQuests(st *PlayerState) []*QuestConfig {
	if st == nil {
		return nil
	}
	var out []*QuestConfig
	for _, id := range QuestIDs() {
		if IsQuestUnlocked(st, id) {
			if q, ok := QuestByID(id); ok {
				out = append(out, q)
			}
		}
	}
	return out
}

// MatchNPC 判定给定 (sceneID, npcName) 是否是玩家**当前激活的主线任务**的
// 接/交 NPC，以及属于"接"还是"交"。返回 (quest, isAccept, isFinish, ok)：
//   - ok=false 说明这个 NPC 跟任何主线任务接/交都没关系；
//   - isAccept=true 说明它是该 quest 的接任务 NPC（第一步 step）；
//   - isFinish=true 说明它是该 quest 的交任务 NPC（最后一步 step）。
//
// 调用方须知：一个 NPC 理论上可以同时出现在多个 quest 的 accept/finish
// 配置里（比如姜子牙同时是 M015 和 M017 的接/交 NPC），但本函数只匹配
// **玩家激活的那个 quest**——这符合"同一时刻只进行一个主线任务"的设计。
func MatchNPC(st *PlayerState, sceneID int32, npcName string) (q *QuestConfig, isAccept, isFinish bool, ok bool) {
	if st == nil || st.ActiveQuestID == "" {
		return nil, false, false, false
	}
	q, ok = QuestByID(st.ActiveQuestID)
	if !ok {
		return nil, false, false, false
	}
	steps := q.Steps
	if len(steps) == 0 {
		return q, false, false, false
	}
	// 接任务 NPC = 第一步；交任务 NPC = 最后一步。两步都是 talk_npc 类型。
	first, last := steps[0], steps[len(steps)-1]
	isAccept = matchNpcStep(first, sceneID, npcName)
	isFinish = matchNpcStep(last, sceneID, npcName)
	if isAccept || isFinish {
		return q, isAccept, isFinish, true
	}
	return q, false, false, false
}

// matchNpcStep 判断 step 是否匹配给定 (sceneID, npcName)，供 MatchNPC 调用。
func matchNpcStep(s QuestStepCfg, sceneID int32, npcName string) bool {
	return s.Kind == "talk_npc" &&
		s.NPCScene == sceneID &&
		s.NPCName == npcName
}

// npcNameOfFirstStep 返回 quest 里第一个 talk_npc step 的 NPC 名字（用于自动激活时弹对话）。
// 找不到返回 "任务指引"（兜底，不影响流程）。
func npcNameOfFirstStep(q *QuestConfig) string {
	if q == nil {
		return "任务指引"
	}
	for _, s := range q.Steps {
		if s.Kind == "talk_npc" && s.NPCName != "" {
			return s.NPCName
		}
	}
	return "任务指引"
}

// npcSceneOfFirstStep 返回 quest 里第一个 talk_npc step 的场景（用于查 NPC icon）。
func npcSceneOfFirstStep(q *QuestConfig) int32 {
	if q == nil {
		return 1002
	}
	for _, s := range q.Steps {
		if s.Kind == "talk_npc" && s.NPCScene != 0 {
			return s.NPCScene
		}
	}
	return 1002
}

// firstStepHint 返回 quest 当前激活 step 的 hint（用于 BuildMissionInfo/BuildTrackDesc 描述）。
func firstStepHint(q *QuestConfig) string {
	if q == nil || len(q.Steps) == 0 {
		return q.Name
	}
	for _, s := range q.Steps {
		if s.Hint != "" {
			return s.Hint
		}
	}
	return q.Name
}

// purgeQuestDoneFlags 清掉指定 questID 的所有 step 粒度 doneFlag（接新任务前/交任务前）。
func purgeQuestDoneFlags(st *PlayerState, questID string) {
	if st == nil || st.QuestDoneFlags == nil {
		return
	}
	prefix := questID + "__"
	for k := range st.QuestDoneFlags {
		if strings.HasPrefix(k, prefix) {
			delete(st.QuestDoneFlags, k)
		}
	}
}

// prologueEquiv 把主线前 14 环（jq_newM001–M014）映射到序章 id
// （newbie_jqM001–newbie_jqM014）。序章 17 环（柏鉴之魂起手）已经把这个
// 开局段落演过一遍，自动接主线时这几环不必再弹一次同样的对白。
// 不在映射范围返回 ""。
func prologueEquiv(id string) string {
	const prefix = "jq_newM"
	if !strings.HasPrefix(id, prefix) {
		return ""
	}
	num := id[len(prefix):]
	if len(num) != 3 {
		return ""
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return ""
		}
	}
	if num > "014" {
		return ""
	}
	return "newbie_jqM" + num
}

// isMainlineQuestKind 主线口径（与 AcceptQuest 一致）：kind 显式为 mainline，
// 或旧配置/测试数据未写 kind（空串）都按主线算；side/daily/event/guide 不算。
func isMainlineQuestKind(q *QuestConfig) bool {
	return q != nil && (q.Kind == "" || q.Kind == "mainline")
}

// QuestAutoAcceptAfterNewbie 序章完成（NewbieStage=18）时被调用：
// 只沿**主线**（kind=mainline）找 prev="" 的链头（没有前置的起始节点），
// 直接写入 ActiveQuestID + 下发 469 入栏 + 473 追踪。
// 必须限定主线：合并后的配置里支线/日常/引导/活动任务大多 prev=""，
// 按 QuestIDs() 顺序 event.json 排在 main_ch*.json 之前，不过滤会接到活动任务
// （hd_qm2013M013【不朽的老树根】，next=""，交完就断链，主线再也没接上）。
//
// 条件不满足（等级不够 / 未解锁 / 没有 prev="" 的主线链头）时静默跳过，
// 玩家之后仍可手动找 NPC 接。幂等——已有 ActiveQuestID 时直接 return。
func QuestAutoAcceptAfterNewbie(s *Server, sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || st.ActiveQuestID != "" {
		return
	}
	for _, id := range QuestIDs() {
		q, ok := QuestByID(id)
		if !ok {
			continue
		}
		if !isMainlineQuestKind(q) {
			continue // 只接主线，活动/支线/日常/引导各自的链头不能顶替主线
		}
		if q.Prev != "" {
			continue // 只看链头
		}
		if !IsQuestUnlocked(st, id) {
			continue // 等级/境界/前置条件不满足
		}
		// 激活！（槽为权威，ActiveQuestID 作镜像）
		st.SetMainQuest(id, time.Now().Unix())
		if len(q.Steps) > 0 && q.Steps[0].Kind == "talk_npc" {
			st.MarkQuestStepDone(id, 0)
			if len(q.Steps) > 1 {
				st.SetQuestStep(id, 1)
			}
		}
		s.sendPacket(sess, BuildAddMission(id, 0))
		// 471+482 按当前 step 下发：talk_npc 接取已推进到 step1，小窗显示
		// 当前该做的事（带 LookNpc 链接），不再用 step0 文案。
		s.Quest().refreshQuestTrack(sess, st)
		// ★ 弹接任务对话框：用真实 NPC 的 icon（从 NPCData 按 step[0] 的 scene+name 查），
		// 不再硬写 0。NPC 不存在时 icon 兜底 32028。
		// 前 14 环与序章同源，序章已演过一遍，就不再弹重复对白。
		if prologueEquiv(id) != "" {
			log.Printf("quest_engine: uid=%d 序章完成自动激活 %q（序章同源环节，不弹对白）", st.UID, id)
			return
		}
		popupIcon := NPCIconByNameAndScene(npcNameOfFirstStep(q), npcSceneOfFirstStep(q))
		if popupIcon == 0 {
			popupIcon = 32028
		}
		s.sendPacket(sess, BuildNPCTalk(popupIcon, npcNameOfFirstStep(q), "序章完成",
			"序章历练已完成！接下来请去找 "+npcNameOfFirstStep(q)+" 继续主线任务——"+q.Name+"。"))
		log.Printf("quest_engine: uid=%d 序章完成自动激活 %q", st.UID, id)
		return
	}
}

// restoreMainQuest 登录恢复主线：根据 PlayerState 当前的 ActiveQuestID + QuestStepIndex，
// 重发 467(入栏) + 482(追踪条)。**不发 471**——客户端本地表已有正确任务类别。
func (svc *QuestService) restoreMainQuest(sess *session, st *PlayerState) {
	if sess == nil || st == nil || st.ActiveQuestID == "" {
		return
	}
	q, ok := QuestByID(st.ActiveQuestID)
	if !ok || q == nil {
		log.Printf("quest_engine: uid=%d 登录恢复但 quest_config 无 %q，跳过", st.UID, st.ActiveQuestID)
		return
	}
	idx := int(st.QuestStepIndex)
	if idx < 0 || idx >= len(q.Steps) {
		idx = 0
	}
	cur := q.Steps[idx]
	desc := cur.Hint
	if desc == "" {
		desc = q.Name
	}
	svc.sendPacket(sess, BuildAddMission(st.ActiveQuestID, 0))
	// 统一走 refreshQuestTrack：471+482（带 LookNpc 链接），并在当前步骤是
	// 战斗时自动排一场（登录后不必再点 NPC 才开打）。
	svc.refreshQuestTrack(sess, st)
	log.Printf("quest_engine: uid=%d 登录恢复主线 %q step=%d", st.UID, st.ActiveQuestID, idx)
}
