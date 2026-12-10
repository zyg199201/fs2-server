package fs2server

import (
	"log"
	"strings"
)

// NormalizeQuest 在登录回放的 Normalize 阶段被调用，做两件事：
//  1. 所有 map 字段惰性建表（老档缺字段读出来是 nil，不能直接写）；
//  2. ActiveQuestID 非空时校验合法性（quest 必须存在于 quest_config.json，
//     QuestStepIndex 必须在该 quest 的 steps 范围内，非法则清空避免后续
//     读脏数据崩）。
func NormalizeQuest(st *PlayerState) {
	if st.QuestProgress == nil {
		st.QuestProgress = map[string]int32{}
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	if st.CompletedQuests == nil {
		st.CompletedQuests = map[string]bool{}
	}
	if st.ActiveQuestID == "" {
		return
	}
	q, ok := QuestByID(st.ActiveQuestID)
	if !ok {
		// 配置里找不到（可能是 Step 1 只补了链的一段，重登时 active 了一个
		// 暂未配置的节点）—— 清掉，让玩家自然接后续配置的节点。
		st.ActiveQuestID = ""
		st.QuestStepIndex = 0
		return
	}
	if st.QuestStepIndex < 0 || int(st.QuestStepIndex) >= len(q.Steps) {
		st.QuestStepIndex = 0
	}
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
	return q, st.QuestStepIndex, true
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
	for i, s := range q.Steps {
		doneKey := questID + "__" + itoaI(i)
		switch s.Kind {
		case "fight":
			if s.EnemyCount > 0 && st.QuestProgress[questID] < s.EnemyCount {
				return false
			}
		case "collect":
			if s.Count > 0 {
				key := questID + "__" + s.ItemID
				if st.QuestProgress[key] < s.Count {
					return false
				}
			}
		case "talk_npc", "travel":
			if !st.QuestDoneFlags[doneKey] {
				return false
			}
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
	if st.CompletedQuests[questID] {
		return false
	}
	q, ok := QuestByID(questID)
	if !ok {
		return false
	}
	if st.Level < uint32(q.LevelReq) {
		return false
	}
	if st.JIngjie < uint32(q.JingjieReq) {
		return false
	}
	if q.Prev != "" && !st.CompletedQuests[q.Prev] {
		return false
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

// QuestAutoAcceptAfterNewbie 序章完成（NewbieStage=18）时被调用：
// 遍历所有解锁的 QuestEngine 节点，找到 prev="" 的链头（没有前置的起始节点），
// 直接写入 ActiveQuestID + 下发 469 入栏 + 473 追踪。
//
// 条件不满足（等级不够 / 未解锁 / 没有 prev="" 的链头）时静默跳过，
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
		if q.Prev != "" {
			continue // 只看链头
		}
		if !IsQuestUnlocked(st, id) {
			continue // 等级/境界/前置条件不满足
		}
		// 激活！
		st.ActiveQuestID = id
		st.QuestStepIndex = 0
		if st.QuestProgress == nil {
			st.QuestProgress = map[string]int32{}
		}
		if st.QuestDoneFlags == nil {
			st.QuestDoneFlags = map[string]bool{}
		}
		if len(q.Steps) > 0 && q.Steps[0].Kind == "talk_npc" {
			st.QuestDoneFlags[id+"__0"] = true
			if len(q.Steps) > 1 {
				st.QuestStepIndex = 1
			}
		}
		// 激活！只发 467(Add) + 482(Track)——本地表已有正确任务类别，
		// 不发 471 避免覆盖导致 HUD 追踪条被丢弃。
		desc := firstStepHint(q)
		s.sendPacket(sess, BuildAddMission(id, 0))
		targets := s.questTrackTargets(q)
		s.sendPacket(sess, BuildTrackDesc(id, 0, desc,
			[]string{"序章完成，主线任务自动接取。", desc}, targets))
		// ★ 弹接任务对话框：用真实 NPC 的 icon（从 NPCData 按 step[0] 的 scene+name 查），
		// 不再硬写 0。NPC 不存在时 icon 兜底 32028。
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
func (s *Server) restoreMainQuest(sess *session, st *PlayerState) {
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
	// 按当前 step 构造精确 target（比 questTrackTargets 更准，因为登录恢复时任务可能已推进到中间 step）。
	var target TrackTarget
	switch cur.Kind {
	case "travel":
		target = TrackTarget{cur.Scene, cur.X, cur.Y, cur.Hint}
	case "talk_npc":
		target = TrackTarget{cur.NPCScene, 0, 0, cur.NPCName}
	default:
		target = TrackTarget{st.SceneID, 0, 0, cur.Hint}
	}
	s.sendPacket(sess, BuildAddMission(st.ActiveQuestID, 0))
	s.sendPacket(sess, BuildTrackDesc(st.ActiveQuestID, 0, desc,
		[]string{q.Name, desc}, []TrackTarget{target}))
	log.Printf("quest_engine: uid=%d 登录恢复主线 %q step=%d", st.UID, st.ActiveQuestID, idx)
}
