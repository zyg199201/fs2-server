package fs2server

import (
	"log"
	"time"
)

// quest_hooks.go — QuestEngine 主线任务链的 5 种事件钩子。
//
// 统一风格：
//   1. 判空保护（st == nil / sess == nil / ActiveQuestID == "" 快速跳过）
//   2. 取当前激活 quest + 当前 step index
//   3. 检查当前 step 的 kind 是否匹配该事件
//   4. 更新 PlayerState（progress / doneFlag / step index）
//
// doneFlag 都是 step 粒度：key = questID + "__" + stepIndex。
// 这样每个 step 独立判完成，不会互相污染（一个 quest 里有多个 travel / fight step 时）。
//
// 挂载位置（都在现有任务钩子旁边，保持风格一致）：
//   - QuestOnFightWin       → fightflow.go 战后斩妖计数旁边
//   - QuestOnSceneEnter     → 玩家场景切换/战斗回场后（login.go reenterScene 后）
//   - QuestOnMove           → quest.go HandleMove 落点后
//   - QuestOnNpcDialog      → npcs.go HandleClickNPC 生成菜单时
//   - QuestOnItemGain       → 根包物品发放后（ItemRewardFn 注入钩子，由 main 接 handlers）

// QuestOnFightWin 战斗胜利时调用，推进 fight 类型 step。
func (s *Server) QuestOnFightWin(sess *session, st *PlayerState, win bool) {
	if st == nil || st.ActiveQuestID == "" || !win {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || int(idx) >= len(q.Steps) {
		return
	}
	step := q.Steps[idx]
	if step.Kind != "fight" {
		return
	}
	if st.QuestProgress == nil {
		st.QuestProgress = map[string]int32{}
	}
	st.QuestProgress[st.ActiveQuestID]++
	need := step.EnemyCount
	if need <= 0 {
		need = 1
	}
	log.Printf("quest_engine: uid=%d fight progress %d/%d (quest=%q)",
		st.UID, st.QuestProgress[st.ActiveQuestID], need, st.ActiveQuestID)
	if st.QuestProgress[st.ActiveQuestID] < need {
		// 还差几场：稍后自动再开一场（同一 step 的多只怪）。
		s.scheduleQuestFight(sess, st, step)
		return
	}
	st.QuestDoneFlags[st.ActiveQuestID+"__"+itoaI(int(idx))] = true
	log.Printf("quest_engine: uid=%d fight step %d done (quest=%q)", st.UID, idx, st.ActiveQuestID)
	s.advanceQuestStep(st)
	s.refreshQuestTrack(sess, st)
}

// startQuestFight 按 fight step 的配置发起一场主线战斗。
// 敌人形象/名字/血量都来自 quest_config，缺省有兜底（不会 panic）。
func (s *Server) startQuestFight(sess *session, st *PlayerState, step QuestStepCfg) {
	if s == nil || sess == nil || st == nil {
		return
	}
	if s.IsInBattle(st.UID) {
		return
	}
	hp := step.FightHP
	if hp <= 0 {
		hp = 220
	}
	name := step.EnemyName
	if name == "" {
		name = "妖物"
	}
	shape := step.EnemyShape
	if shape <= 0 {
		shape = 32033
	}
	n := step.EnemyCount
	if n <= 0 {
		n = 1
	}
	if n > 5 {
		n = 5
	}
	orders := []int32{13, 8, 18, 12, 14}
	enemies := make([]*FightEnemy, 0, n)
	for i := int32(0); i < n; i++ {
		enemies = append(enemies, &FightEnemy{
			ID: fightEnemyBase + int32(i), Name: name, Shape: shape,
			HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2,
			Order: orders[int(i)%len(orders)], Attack: step.EnemyAttack,
		})
	}
	s.StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{Mode: FightModeQuest})
	log.Printf("quest_engine: uid=%d 发起主线战斗 quest=%q enemy=%s×%d hp=%d shape=%d",
		st.UID, st.ActiveQuestID, name, n, hp, shape)
}

// scheduleQuestFight 延迟一小段时间再开战：避免在发包序列/结算回调里直接
// 再次进入战斗（客户端收场动画未结束时 StartPartyFight 会被拒）。
func (s *Server) scheduleQuestFight(sess *session, st *PlayerState, step QuestStepCfg) {
	if s == nil || st == nil {
		return
	}
	if s.World == nil {
		return
	}
	uid := st.UID
	time.AfterFunc(1500*time.Millisecond, func() {
		a := s.World.ByUID(uid)
		if a == nil || a.State == nil || a.State.ActiveQuestID == "" {
			return
		}
		q, idx, ok := CurrentQuest(a.State)
		if !ok || int(idx) >= len(q.Steps) || q.Steps[idx].Kind != "fight" {
			return
		}
		cur := s.lookupSession(uid)
		if cur == nil {
			return
		}
		s.startQuestFight(cur, a.State, q.Steps[idx])
	})
}

// QuestOnSceneEnter 玩家进入场景时调用，推进 travel 类型 step。
func (s *Server) QuestOnSceneEnter(sess *session, st *PlayerState) {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || int(idx) >= len(q.Steps) {
		return
	}
	step := q.Steps[idx]
	if step.Kind != "travel" {
		return
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	if step.Scene == st.SceneID {
		st.QuestDoneFlags[st.ActiveQuestID+"__"+itoaI(int(idx))] = true
		log.Printf("quest_engine: uid=%d travel step %d done scene=%d (quest=%q)",
			st.UID, idx, st.SceneID, st.ActiveQuestID)
		s.advanceQuestStep(st)
		s.refreshQuestTrack(sess, st)
	}
}

// QuestOnMove 玩家移动落点时调用，推进 travel 类型 step（带坐标条件）。
func (s *Server) QuestOnMove(sess *session, st *PlayerState) {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || int(idx) >= len(q.Steps) {
		return
	}
	step := q.Steps[idx]
	if step.Kind != "travel" {
		return
	}
	if st.QuestDoneFlags == nil {
		st.QuestDoneFlags = map[string]bool{}
	}
	if step.X == 0 && step.Y == 0 {
		return // 纯 travel 不带坐标
	}
	dx := st.PosX - step.X
	dy := st.PosY - step.Y
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	if dx <= 10 && dy <= 10 && st.SceneID == step.Scene {
		doneKey := st.ActiveQuestID + "__" + itoaI(int(idx))
		if !st.QuestDoneFlags[doneKey] {
			st.QuestDoneFlags[doneKey] = true
			log.Printf("quest_engine: uid=%d travel coord step %d done (%d,%d) (quest=%q)",
				st.UID, idx, st.PosX, st.PosY, st.ActiveQuestID)
			s.advanceQuestStep(st)
			s.refreshQuestTrack(sess, st)
		}
	}
}

// QuestOnNpcDialog 玩家点击 NPC 生成菜单时调用。
// 不推进 step（talk_npc 的 step 完成由 AcceptQuest / FinishQuest 入口本身触发），
// 但返回匹配信息让调用方决定是否在 NPC 菜单里注入主线任务选项。
func (s *Server) QuestOnNpcDialog(st *PlayerState, sceneID int32, npcName string) (
	q *QuestConfig, isAccept, isFinish bool, ok bool,
) {
	if st == nil || st.ActiveQuestID == "" {
		return nil, false, false, false
	}
	q, isAccept, isFinish, ok = MatchNPC(st, sceneID, npcName)
	return
}

// QuestOnItemGain 玩家获得物品时调用，推进 collect 类型 step。
func (s *Server) QuestOnItemGain(st *PlayerState, cType string, amount uint32) {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || int(idx) >= len(q.Steps) {
		return
	}
	step := q.Steps[idx]
	if step.Kind != "collect" {
		return
	}
	if step.ItemID != cType {
		return
	}
	key := st.ActiveQuestID + "__" + step.ItemID
	st.QuestProgress[key] += int32(amount)
	log.Printf("quest_engine: uid=%d collect %s %d -> total %d/%d (quest=%q)",
		st.UID, cType, amount, st.QuestProgress[key], step.Count, st.ActiveQuestID)
	if st.QuestProgress[key] >= step.Count {
		st.QuestDoneFlags[st.ActiveQuestID+"__"+itoaI(int(idx))] = true
		log.Printf("quest_engine: uid=%d collect step %d done (quest=%q)", st.UID, idx, st.ActiveQuestID)
		s.advanceQuestStep(st)
	}
}

// advanceQuestStep 当前 step 完成后把 QuestStepIndex 推进到下一个。
func (s *Server) advanceQuestStep(st *PlayerState) {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	q, idx, ok := CurrentQuest(st)
	if !ok {
		return
	}
	if int(idx)+1 < len(q.Steps) {
		st.QuestStepIndex = idx + 1
		log.Printf("quest_engine: uid=%d step advance %d -> %d (quest=%q)",
			st.UID, idx, idx+1, st.ActiveQuestID)
	}
}

// questEngineNPCMenu 为匹配主线接/交 NPC 生成动态菜单。
func questEngineNPCMenu(st *PlayerState, id int32, n NPC, q *QuestConfig, isAccept, isFinish bool) NPCMenu {
	m := NPCMenu{NPCID: id, Name: n.Name, Title: n.Title, Icon: n.Icon}
	textOpt := func(text string) MenuOption {
		return MenuOption{Type: "text", Text: text, State: 0}
	}
	talk := MenuAction{Kind: "talk", Args: []interface{}{n.Title}}
	none := MenuAction{Kind: "nothing"}

	var opts []MenuOption
	var acts []MenuAction

	// 同名 NPC 既是接任务人又是交任务人（姬发：M015 step0 接、step2 交）。
	// 必须按“是否进行中”分流，否则 isAccept 永远抢先，玩家只能看到“接受”。
	inProgress := q != nil && st != nil && st.ActiveQuestID == q.ID
	switch {
	case inProgress:
		if isFinish && questReadyToFinish(st, q) {
			opts = append(opts, MenuOption{Type: "text", Text: "完成【" + q.Name + "】", State: 3})
			acts = append(acts, MenuAction{Kind: "quest_finish", Args: []interface{}{q.ID}})
		}
	case isAccept && q != nil && IsQuestUnlocked(st, q.ID):
		opts = append(opts, MenuOption{Type: "text", Text: "接受【" + q.Name + "】", State: 1})
		acts = append(acts, MenuAction{Kind: "quest_accept", Args: []interface{}{q.ID}})
	}
	if len(opts) == 0 {
		m.Title = n.Title
		m.Options = []MenuOption{textOpt("说说话"), textOpt("离开")}
		m.Actions = []MenuAction{talk, none}
		return m
	}
	opts = append(opts, textOpt("说说话"), textOpt("离开"))
	acts = append(acts, talk, none)
	m.Options = opts
	m.Actions = acts
	return m
}
