package fs2server

import "log"

// quest_fight_npc.go —— 主线战斗实体（2026-12-14 用户口径）
//
// 以前的 fight step 是「暗雷」：refreshQuestTrack 一看到当前步是 fight，
// 1.5 秒后自动开战；QuestOnFightWin 打不完还自动续战。玩家屏上根本看不见怪，
// 也没有「走过去、点它」的环节。
//
// 现在改成：在 step.scene 的 (x,y) 刷出 enemy_count 个怪物 NPC，
// 每个挂「动手」菜单（action=quest_fight），玩家点它才开战。
// 一场只打一只，胜利后计数 +1，剩余实体按 N-已完成 重刷。
//
// 兼容：step 没配 scene/x/y 的 fight 仍走原来的自动开战（旧配置不会因此卡死）；
// 支线/日常与非主线槽位也不抢战斗（只处理 ActiveQuestID 那一条）。

const (
	// questFightEntityBase 主线战斗实体的 id 段（320000 起）。
	// 已占用段：299980/299990 承唐、300000 护送、310000 序章。
	questFightEntityBase int32 = 320000
	questFightEntityMax  int32 = 5
)

// questFightCurrentStep 返回主线当前正在进行的 fight 步骤。
func questFightCurrentStep(st *PlayerState) (*QuestConfig, int32, QuestStepCfg, bool) {
	if st == nil {
		return nil, 0, QuestStepCfg{}, false
	}
	q, idx, ok := CurrentQuest(st)
	if !ok || q == nil || int(idx) >= len(q.Steps) {
		return nil, 0, QuestStepCfg{}, false
	}
	step := q.Steps[idx]
	if step.Kind != "fight" {
		return nil, 0, QuestStepCfg{}, false
	}
	return q, idx, step, true
}

// questFightHasSpot 判断该 fight 步骤是否配了可刷怪的落点。
// 只有「scene + x + y」齐全才实体化；缺一项的旧配置继续走自动开战，
// 否则支线（只补了 scene、没有坐标）会既不刷怪也不自动续战，直接卡死。
func questFightHasSpot(step QuestStepCfg) bool {
	return step.Scene != 0 && step.X != 0 && step.Y != 0
}

// questFightIsEntity 判断 npcID 是否属于主线战斗实体段。
func questFightIsEntity(npcID int32) bool {
	return npcID > questFightEntityBase && npcID <= questFightEntityBase+questFightEntityMax
}

// questFightClear 删除全部主线战斗实体（没刷过的客户端会忽略 del_char）。
func (s *Server) questFightClear(sess *session) {
	if s == nil || sess == nil {
		return
	}
	for i := int32(0); i < questFightEntityMax; i++ {
		s.sendPacket(sess, buildSceneDelCharPacket(uint32(questFightEntityBase+i+1)))
	}
}

// questFightSpawn 按当前 fight 步骤刷出剩余的怪物实体。
// 调用点：进场景/战斗回场/重登（pushSceneNPCs）、场景切换、追踪刷新、
// 以及上一场胜利后（把剩下的重新铺出来）。
func (s *Server) questFightSpawn(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
		return
	}
	// 先清掉上一批，否则步骤推进/数量变化后会残留旧实体。
	s.questFightClear(sess)
	q, _, step, ok := questFightCurrentStep(st)
	if !ok {
		return
	}
	// 没配落点或玩家不在目标场景：不刷（调用方回退到旧的自动开战逻辑）。
	if !questFightHasSpot(step) || step.Scene != st.SceneID {
		return
	}
	if s.IsInBattle(st.UID) {
		return
	}
	need := step.EnemyCount
	if need <= 0 {
		need = 1
	}
	if need > questFightEntityMax {
		need = questFightEntityMax
	}
	done := st.QuestCount(q.ID, q.ID)
	remain := need - done
	if remain <= 0 {
		return
	}
	name := step.EnemyName
	if name == "" {
		name = "妖物"
	}
	shape := step.EnemyShape
	if shape <= 0 {
		shape = 32033
	}
	for i := int32(0); i < remain; i++ {
		id := questFightEntityBase + i + 1
		x, y := questFightSpot(step, i)
		s.sendPacket(sess, BuildPlayerDetail(id, shape, PlayerDetailVersion, 1, name, "", "", 1, 1))
		s.sendPacket(sess, BuildAddNPC(id, shape, name, x, y, ""))
		s.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
		s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
		menu := NPCMenu{NPCID: id, Name: name, Icon: shape}
		menu.Options = []MenuOption{
			{Type: "text", Text: "动手", State: 0},
			{Type: "text", Text: "离开", State: 0},
		}
		menu.Actions = []MenuAction{{Kind: "quest_fight"}, {Kind: "nothing"}}
		menuMu.Lock()
		menuTable[id] = menu
		menuMu.Unlock()
	}
	log.Printf("quest_fight_npc: uid=%d 刷出战斗实体 quest=%q scene=%d 剩余=%d/%d 名=%q",
		st.UID, q.ID, step.Scene, remain, need, name)
}

// questFightSpot 在步骤落点附近按序号错开，避免多只怪叠在一格。
func questFightSpot(step QuestStepCfg, i int32) (int32, int32) {
	return step.X + (i%3)*7, step.Y + (i/3)*7
}

