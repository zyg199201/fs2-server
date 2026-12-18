package fs2server

import (
	"log"
	"sort"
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

// questSlotsMatching 返回「当前 step 满足 match」的任务 id 列表（按字典序，
// 保证同一事件里多条任务的处理顺序稳定、测试可复现）。
//
// P0 的多槽化关键：以前所有钩子只看 ActiveQuestID 那一条，支线/日常永远推不动。
func (svc *QuestService) questSlotsMatching(st *PlayerState,
	match func(q *QuestConfig, step QuestStepCfg) bool) []string {
	if st == nil {
		return nil
	}
	cand := make([]string, 0, len(st.Quests)+1)
	for id, rt := range st.Quests {
		if rt != nil && id != "" {
			cand = append(cand, id)
		}
	}
	// 兼容：主线还停在旧字段（未迁移 / 测试直接构造）时也要能被钩子推到。
	if st.ActiveQuestID != "" && st.QuestSlot(st.ActiveQuestID) == nil {
		cand = append(cand, st.ActiveQuestID)
	}
	ids := make([]string, 0, len(cand))
	for _, id := range cand {
		q, ok := QuestByID(id)
		if !ok {
			continue
		}
		step := st.QuestStepOf(id)
		if step < 0 || int(step) >= len(q.Steps) {
			continue
		}
		if match(q, q.Steps[step]) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// QuestOnFightWin 战斗胜利时调用，推进**所有**处于 fight step 的任务。
func (svc *QuestService) QuestOnFightWin(sess *session, st *PlayerState, win bool) {
	if st == nil || !win {
		return
	}
	ids := svc.questSlotsMatching(st, func(q *QuestConfig, step QuestStepCfg) bool {
		return step.Kind == "fight"
	})
	for _, id := range ids {
		q, ok := QuestByID(id)
		if !ok {
			continue
		}
		idx := st.QuestStepOf(id)
		if int(idx) >= len(q.Steps) {
			continue
		}
		step := q.Steps[idx]
		total := st.AddQuestCount(id, id, 1)
		need := step.EnemyCount
		if need <= 0 {
			need = 1
		}
		log.Printf("quest_engine: uid=%d fight progress %d/%d (quest=%q)", st.UID, total, need, id)
		if total < need {
			// 还差几场：有落点的主线改成「刷出剩下的怪，等玩家走过去点」；
			// 没落点 / 非主线仍自动续战（旧行为，避免旧配置卡死）。
			if id == st.ActiveQuestID && questFightHasSpot(step) {
				svc.questFightSpawn(sess, st)
			} else {
				svc.scheduleQuestFight(sess, st, step)
			}
			continue
		}
		st.MarkQuestStepDone(id, idx)
		log.Printf("quest_engine: uid=%d fight step %d done (quest=%q)", st.UID, idx, id)
		svc.advanceQuestSlot(st, id)
		if id == st.ActiveQuestID {
			// refreshQuestTrack 里会按新步骤重刷/清掉战斗实体。
			svc.refreshQuestTrack(sess, st)
		}
	}
}

// startQuestFight 按 fight step 的配置发起一场主线战斗。
// 敌人形象/名字/血量都来自 quest_config，缺省有兜底（不会 panic）。
// 有落点（scene/x/y）时一场只打一只——落点上的每只怪对应一次点击；
// 没落点的旧配置仍按 enemy_count 一次打一群。
func (svc *QuestService) startQuestFight(sess *session, st *PlayerState, step QuestStepCfg) {
	if svc.Server == nil || sess == nil || st == nil {
		return
	}
	if svc.IsInBattle(st.UID) {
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
	if questFightHasSpot(step) {
		n = 1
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
	svc.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{Mode: FightModeQuest})
	log.Printf("quest_engine: uid=%d 发起主线战斗 quest=%q enemy=%s×%d hp=%d shape=%d",
		st.UID, st.ActiveQuestID, name, n, hp, shape)
}

// scheduleQuestFight 延迟一小段时间再开战：避免在发包序列/结算回调里直接
// 再次进入战斗（客户端收场动画未结束时 StartPartyFight 会被拒）。
func (svc *QuestService) scheduleQuestFight(sess *session, st *PlayerState, step QuestStepCfg) {
	if svc.Server == nil || st == nil {
		return
	}
	if svc.World == nil {
		return
	}
	uid := st.UID
	time.AfterFunc(1500*time.Millisecond, func() {
		a := svc.World.ByUID(uid)
		if a == nil || a.State == nil || a.State.ActiveQuestID == "" {
			return
		}
		q, idx, ok := CurrentQuest(a.State)
		if !ok || int(idx) >= len(q.Steps) || q.Steps[idx].Kind != "fight" {
			return
		}
		cur := svc.lookupSession(uid)
		if cur == nil {
			return
		}
		svc.startQuestFight(cur, a.State, q.Steps[idx])
	})
}

// QuestOnSceneEnter 玩家进入场景时调用，推进**所有**目标场景匹配的 travel step，
// 并把主线战斗实体刷到当前场景（进图就有怪可点，而不是等他重新刷新追踪）。
func (svc *QuestService) QuestOnSceneEnter(sess *session, st *PlayerState) {
	if st == nil {
		return
	}
	svc.questFightSpawn(sess, st)
	ids := svc.questSlotsMatching(st, func(q *QuestConfig, step QuestStepCfg) bool {
		return step.Kind == "travel" && step.Scene == st.SceneID
	})
	for _, id := range ids {
		idx := st.QuestStepOf(id)
		if st.QuestStepIsDone(id, idx) {
			continue
		}
		st.MarkQuestStepDone(id, idx)
		log.Printf("quest_engine: uid=%d travel step %d done scene=%d (quest=%q)",
			st.UID, idx, st.SceneID, id)
		svc.advanceQuestSlot(st, id)
		if id == st.ActiveQuestID {
			svc.refreshQuestTrack(sess, st)
		}
	}
}

// QuestOnMove 玩家移动落点时调用，推进**所有**坐标/场景匹配的 travel step。
func (svc *QuestService) QuestOnMove(sess *session, st *PlayerState) {
	if st == nil {
		return
	}
	near := func(step QuestStepCfg) bool {
		if step.X == 0 && step.Y == 0 {
			return false // 纯 travel 不带坐标，交给 QuestOnSceneEnter
		}
		if step.Scene != st.SceneID {
			return false
		}
		dx := st.PosX - step.X
		dy := st.PosY - step.Y
		if dx < 0 {
			dx = -dx
		}
		if dy < 0 {
			dy = -dy
		}
		return dx <= 10 && dy <= 10
	}
	ids := svc.questSlotsMatching(st, func(q *QuestConfig, step QuestStepCfg) bool {
		return step.Kind == "travel" && near(step)
	})
	for _, id := range ids {
		idx := st.QuestStepOf(id)
		if st.QuestStepIsDone(id, idx) {
			continue
		}
		st.MarkQuestStepDone(id, idx)
		log.Printf("quest_engine: uid=%d travel coord step %d done (%d,%d) (quest=%q)",
			st.UID, idx, st.PosX, st.PosY, id)
		svc.advanceQuestSlot(st, id)
		if id == st.ActiveQuestID {
			svc.refreshQuestTrack(sess, st)
		}
	}
}

// QuestOnNpcDialog 玩家点击 NPC 生成菜单时调用。
// 不推进 step（talk_npc 的 step 完成由 AcceptQuest / FinishQuest 入口本身触发），
// 但返回匹配信息让调用方决定是否在 NPC 菜单里注入主线任务选项。
func (svc *QuestService) QuestOnNpcDialog(st *PlayerState, sceneID int32, npcName string) (
	q *QuestConfig, isAccept, isFinish bool, ok bool,
) {
	if st == nil || st.ActiveQuestID == "" {
		return nil, false, false, false
	}
	q, isAccept, isFinish, ok = MatchNPC(st, sceneID, npcName)
	return
}

// QuestOnItemGain 玩家获得物品时调用，推进**所有**在收该物品的 collect step。
// 注意：不改写旧整体 bag 计数口径，只对当前 step 的物品做累加。
func (svc *QuestService) QuestOnItemGain(st *PlayerState, cType string, amount uint32) {
	if st == nil || amount == 0 {
		return
	}
	ids := svc.questSlotsMatching(st, func(q *QuestConfig, step QuestStepCfg) bool {
		return step.Kind == "collect" && step.ItemID == cType && step.Count > 0
	})
	for _, id := range ids {
		idx := st.QuestStepOf(id)
		if st.QuestStepIsDone(id, idx) {
			continue
		}
		q, ok := QuestByID(id)
		if !ok || int(idx) >= len(q.Steps) {
			continue
		}
		step := q.Steps[idx]
		key := id + "__" + step.ItemID
		total := st.AddQuestCount(id, key, int32(amount))
		log.Printf("quest_engine: uid=%d collect %s %d -> total %d/%d (quest=%q)",
			st.UID, cType, amount, total, step.Count, id)
		if total >= step.Count {
			st.MarkQuestStepDone(id, idx)
			log.Printf("quest_engine: uid=%d collect step %d done (quest=%q)", st.UID, idx, id)
			svc.advanceQuestSlot(st, id)
		}
	}
}

// advanceQuestStep 主线当前 step 完成后推进（保留旧签名，内部走 advanceQuestSlot）。
func (svc *QuestService) advanceQuestStep(st *PlayerState) {
	if st == nil || st.ActiveQuestID == "" {
		return
	}
	svc.advanceQuestSlot(st, st.ActiveQuestID)
}

// advanceQuestSlot 把指定任务的步号推进到下一个（只在 id 是主线时同步镜像）。
func (svc *QuestService) advanceQuestSlot(st *PlayerState, id string) {
	if st == nil || id == "" {
		return
	}
	q, ok := QuestByID(id)
	if !ok {
		return
	}
	idx := st.QuestStepOf(id)
	if int(idx)+1 < len(q.Steps) {
		st.SetQuestStep(id, idx+1)
		log.Printf("quest_engine: uid=%d step advance %d -> %d (quest=%q)", st.UID, idx, idx+1, id)
	}
}

// questsOnNPC 返回某个 NPC 身上当前对玩家有意义的任务：
//   - 可交：正在该 NPC 处能交的（末步是他、且已到最后一步）；
//   - 可接：链上前置已完成的。
//
// 按 level_req 升序，最多 5 条（菜单太长客户端点不过来）。324 个主线节点只有
// 276 个 NPC，同一 NPC 必然会挂多条，必须聚合。
func questsOnNPC(st *PlayerState, sceneID int32, npcName string) []*QuestConfig {
	if st == nil || npcName == "" {
		return nil
	}
	var finish, accept []*QuestConfig
	for _, id := range QuestIDs() {
		q, ok := QuestByID(id)
		if !ok || len(q.Steps) == 0 {
			continue
		}
		first, last := q.Steps[0], q.Steps[len(q.Steps)-1]
		if matchNpcStep(last, sceneID, npcName) {
			if st.QuestSlot(id) != nil && questReadyToFinish(st, q) {
				finish = append(finish, q)
				continue
			}
		}
		if matchNpcStep(first, sceneID, npcName) && IsQuestUnlocked(st, id) {
			accept = append(accept, q)
		}
	}
	sortQuestByLevel(finish)
	sortQuestByLevel(accept)
	out := append(finish, accept...)
	// 客户端菜单条数是变长数组（326 里带 count），本身没有 5 条限制；
	// 原来是「每个 NPC 最多 5 条」的实现假设。日常铺开后 1002 的百晓生挂了 10 条
	// 传闻、轩辕挂了 9 条师门，5 条会把后面的一律吞掉（玩家看不到也接不到），
	// 所以放宽到 12 条，并按「交付 > 主线 > 支线 > 日常」排在前面。
	if len(out) > questMenuMax {
		out = out[:questMenuMax]
	}
	return out
}

// questMenuMax 是单个 NPC 菜单里最多列出的任务条数（只影响列表长度，不是协议上限）。
const questMenuMax = 12

// sortQuestByLevel 同等级时按链序（prev 关系）不稳定，退化为 id 升序，保证
// 同一玩家每次点开菜单顺序一致。
// 先按大类排：主线 > 支线 > 日常。否则日常（level_req 常为 1）会把主线
// 挤出「每人最多 5 条」的菜单窗口，玩家在主线使者那里就看不到主线了。
func sortQuestByLevel(qs []*QuestConfig) {
	sort.SliceStable(qs, func(i, j int) bool {
		if ri, rj := questKindRank(qs[i]), questKindRank(qs[j]); ri != rj {
			return ri < rj
		}
		if qs[i].LevelReq != qs[j].LevelReq {
			return qs[i].LevelReq < qs[j].LevelReq
		}
		return qs[i].ID < qs[j].ID
	})
}

// questKindRank 任务大类在菜单里的优先级：主线 0、支线/其它 1、日常 2。
func questKindRank(q *QuestConfig) int {
	switch q.Kind {
	case "mainline", "":
		return 0
	case "daily":
		return 2
	default:
		return 1
	}
}

// questEngineNPCMenuMulti 把该 NPC 上的多条任务逐条列进菜单。
func questEngineNPCMenuMulti(st *PlayerState, id int32, n NPC, qs []*QuestConfig) NPCMenu {
	m := NPCMenu{NPCID: id, Name: n.Name, Title: n.Title, Icon: n.Icon}
	textOpt := func(text string) MenuOption {
		return MenuOption{Type: "text", Text: text, State: 0}
	}
	talk := MenuAction{Kind: "talk", Args: []interface{}{n.Title}}
	none := MenuAction{Kind: "nothing"}

	var opts []MenuOption
	var acts []MenuAction
	for _, q := range qs {
		switch {
		case st.ActiveQuestID == q.ID:
			opts = append(opts, MenuOption{Type: "text", Text: "完成【" + q.Name + "】", State: 3})
			acts = append(acts, MenuAction{Kind: "quest_finish", Args: []interface{}{q.ID}})
		case st.QuestSlot(q.ID) != nil:
			// 已接但还没到最后一步：不显示，避免玩家点了个交不掉的项。
		default:
			opts = append(opts, MenuOption{Type: "text", Text: "接受【" + q.Name + "】", State: 1})
			acts = append(acts, MenuAction{Kind: "quest_accept", Args: []interface{}{q.ID}})
		}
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
