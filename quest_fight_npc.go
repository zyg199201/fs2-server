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
func (svc *QuestService) questFightClear(sess *session) {
	if svc.Server == nil || sess == nil {
		return
	}
	for i := int32(0); i < questFightEntityMax; i++ {
		svc.sendPacket(sess, buildSceneDelCharPacket(uint32(questFightEntityBase+i+1)))
	}
}

// questFightSpawn 按当前 fight 步骤刷出剩余的怪物实体。
// 调用点：进场景/战斗回场/重登（pushSceneNPCs）、场景切换、追踪刷新、
// 以及上一场胜利后（把剩下的重新铺出来）。
func (svc *QuestService) questFightSpawn(sess *session, st *PlayerState) {
	if svc.Server == nil || sess == nil || st == nil {
		return
	}
	// 先清掉上一批，否则步骤推进/数量变化后会残留旧实体。
	svc.questFightClear(sess)
	q, _, step, ok := questFightCurrentStep(st)
	if !ok {
		return
	}
	// 没配落点或玩家不在目标场景：不刷（调用方回退到旧的自动开战逻辑）。
	if !questFightHasSpot(step) || step.Scene != st.SceneID {
		return
	}
	if svc.IsInBattle(st.UID) {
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
	// occupied 记录本批已占位的格子，避免怪与怪、怪与静态 NPC、怪与玩家叠在一起。
	occupied := map[int32]bool{}
	for i := int32(0); i < remain; i++ {
		id := questFightEntityBase + i + 1
		x, y := questFightSpawnSpot(step.Scene, step.X, step.Y, i,
			st.PosX, st.PosY, occupied)
		svc.sendPacket(sess, BuildPlayerDetail(id, shape, PlayerDetailVersion, 1, name, "", "", 1, 1))
		svc.sendPacket(sess, BuildAddNPC(id, shape, name, x, y, "", NpcDirFor(sess, x, y)))
		svc.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
		svc.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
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

// questFightSpawnSpot 在基准点附近找一个不与静态 NPC、玩家及已占位怪重叠的落点。
// 生成期补坐标时直接借用了场景里某个 NPC 的格子（如 jq_newM031 的
// 梦魇妖物落在周公旦 400,229），运行期若不避让，怪就贴在 NPC 身上，玩家点不到。
// 做法：以基准点为圆心环形向外搜索；碰 NPC/玩家/已占位格就换格，最多扩 6 圈；
// 全被占满时退回网格错开坐标兜底。
func questFightSpawnSpot(scene, baseX, baseY, i, playerX, playerY int32, occupied map[int32]bool) (int32, int32) {
	npcs := NPCsInScene(scene)
	blocked := func(x, y int32) bool {
		if occupied[packPos(x, y)] {
			return true
		}
		if abs32(x-playerX) <= 1 && abs32(y-playerY) <= 1 {
			return true
		}
		for _, n := range npcs {
			if n.X == 0 && n.Y == 0 {
				continue
			}
			if abs32(x-n.X) <= 2 && abs32(y-n.Y) <= 2 {
				return true
			}
		}
		return false
	}
	for ring := int32(0); ring <= 6; ring++ {
		for dx := -ring; dx <= ring; dx++ {
			for dy := -ring; dy <= ring; dy++ {
				if maxAbs32(dx, dy) != ring {
					continue
				}
				x, y := baseX+dx, baseY+dy
				if !blocked(x, y) {
					occupied[packPos(x, y)] = true
					return x, y
				}
			}
		}
	}
	x := baseX + (i%3)*7
	y := baseY + (i/3)*7
	occupied[packPos(x, y)] = true
	return x, y
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func maxAbs32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
