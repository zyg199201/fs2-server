package fs2server

import (
	"log"
	"strings"
)

// quest_cancel.go —— 任务面板发起的两个服务端动作：
//   - 483 cancel_mission：放弃任务（主线不可放弃）
//   - 487 trans_to_mission_npc：面板点任务目标 → 寻路到交接 NPC / 目标坐标
//
// 客户端位置：net/task.lua.dec（任务面板按钮），两个包都带 [str task_id]。

// npcByNameAndScene 按名字 + 场景查 NPC（NPC 数据未加载时返回 false，不 panic）。
func npcByNameAndScene(name string, scene int32) (NPC, bool) {
	d, err := LoadNPCData()
	if err != nil || d == nil || name == "" {
		return NPC{}, false
	}
	return d.NPCByNameAndScene(name, scene)
}

// HandleCancelMission 处理 pid=483：放弃任务。
//
// 规则（P0）：
//   - 没这个任务槽 → 提示；
//   - 主线（名字含“主线”或 cancelable=false）→ 拒绝，避免玩家把自己锁死在链外；
//   - 支线/日常 → 删槽 + 清旧字段 + 发 469 移除入栏 + 落盘。
func (svc *QuestService) HandleCancelMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	taskID, _ := readStrLE(payload, 4)
	if taskID == "" {
		return
	}
	// 斩妖：清任务与击杀进度，移除斩妖怪实体 299999（id 见 fightflow.go zhanmoFighterID）。
	// 必须放在槽检查之前：zhixian_zyM001 不在 quest_config.json，MigrateQuestState 登录时
	// 会为未配置的 st.QuestID 建一个空槽，这里若先查槽就永远走不进放弃分支。
	if taskID == zhanmoTask {
		if st.QuestID != taskID {
			svc.tipQuest(sess, "你没有这个任务。")
			return
		}
		st.QuestID = ""
		st.ZhanmoKills = 0
		st.ZhanmoNeed = 0
		delete(st.Quests, taskID)
		svc.sendPacket(sess, buildSceneDelCharPacket(uint32(zhanmoFighterID)))
		svc.sendPacket(sess, BuildDelMission(taskID, 0))
		svc.SaveQuestProgress(st)
		log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
		return
	}
	// 杀劫副本节点（sj_*）：放弃 = 真退出副本 + 同时离队，清理交给退本链路。
	// 与斩妖同理放在槽检查之前：sj_* 不在 quest_config.json，登录迁移可能留下空槽。
	if strings.HasPrefix(taskID, "sj_") {
		if st.QuestID != taskID {
			svc.tipQuest(sess, "你没有这个任务。")
			return
		}
		if st.ShajieCopyName == "" {
			// 脏档：任务在但人已不在副本，直接清任务下架。
			st.QuestID = ""
			delete(st.Quests, taskID)
			svc.sendPacket(sess, BuildDelMission(taskID, 0))
			svc.SaveQuestProgress(st)
			log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
			return
		}
		if svc.ShajieAbandon == nil || !svc.ShajieAbandon(st.UID) {
			svc.tipQuest(sess, "当前无法退出副本，请稍后再试。")
			return
		}
		log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
		return
	}
	// 序章任务链：线性强制任务，没有重接入口，拒绝并让客户端按钮保持置灰。
	if strings.HasPrefix(taskID, "newbie_jq") {
		svc.tipQuest(sess, "序章任务不能放弃。")
		return
	}
	if st.QuestSlot(taskID) == nil {
		// 护送（每日护送与星灵护送共用 EscortTaskID）：清字段、移除跟随实体、469。
		if st.EscortTaskID != "" && taskID == st.EscortTaskID {
			svc.escort().removeEscortFollower(sess, st)
			st.EscortTaskID = ""
			st.EscortKind = 0
			st.EscortEndScene = 0
			st.EscortInDest = false
			st.EscortArrived = false
			svc.sendPacket(sess, BuildDelMission(taskID, 0))
			escortSave(svc.Server, st)
			log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
			return
		}
		// 万兽鼎常规任务：清阶段与击杀数、469。
		if st.WanshouQuestID != "" && taskID == st.WanshouQuestID {
			st.WanshouQuestID = ""
			st.WanshouKills = 0
			svc.sendPacket(sess, BuildDelMission(taskID, 0))
			svc.saveWanshouState(st)
			log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
			return
		}
		svc.tipQuest(sess, "你没有这个任务。")
		return
	}
	q, ok := QuestByID(taskID)
	if !ok || !q.Cancelable || strings.Contains(q.Name, "主线") || taskID == st.ActiveQuestID {
		svc.tipQuest(sess, "主线任务不能放弃。")
		return
	}
	delete(st.Quests, taskID)
	if st.QuestID == taskID {
		st.QuestID = ""
	}
	delete(st.QuestProgress, taskID)
	purgeQuestDoneFlags(st, taskID)
	svc.sendPacket(sess, BuildDelMission(taskID, 0))
	svc.SaveQuestProgress(st)
	log.Printf("quest: uid=%d 放弃任务 %q", st.UID, taskID)
}

// HandleTransToMissionNPC 处理 pid=487：任务面板点目标 → 寻路。
//
// payload: [str task_id][str npc_name]（npc_name 可空，空则用配置里的目标 NPC）。
// 行为三分支：
//   - 目标 NPC 在当前场景 → 发 494 到 NPC 坐标，再弹 326 菜单；
//   - 目标在别的场景（或 travel 带坐标）→ 直接重进场景到目标点；
//   - 没有可用目标 → 提示。
func (svc *QuestService) HandleTransToMissionNPC(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	taskID, pos := readStrLE(payload, 4)
	npcName, _ := readStrLE(payload, pos)
	if taskID == "" {
		return
	}
	q, ok := QuestByID(taskID)
	if !ok {
		svc.tipQuest(sess, "任务目标暂不可寻路。")
		return
	}
	idx := st.QuestStepOf(taskID)
	if idx < 0 || int(idx) >= len(q.Steps) {
		svc.tipQuest(sess, "任务目标暂不可寻路。")
		return
	}
	step := q.Steps[idx]

	// 目标 NPC：优先用配置，其次用客户端传上来的名字。
	name := step.NPCName
	if name == "" {
		name = npcName
	}
	if name != "" {
		scene := step.NPCScene
		if scene == 0 {
			scene = st.SceneID
		}
		if npc, found := npcByNameAndScene(name, scene); found {
			if scene == st.SceneID {
				svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), scene, npc.X, npc.Y))
				svc.NPC().HandleClickNPC(sess, npc.NpcID)
				return
			}
			if svc.Login().ReenterSceneFor(st.UID, scene, npc.X, npc.Y) {
				return
			}
		}
	}
	// travel / 配了坐标的步骤：直接送过去。
	if step.Scene != 0 {
		if step.Scene == st.SceneID {
			svc.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), step.Scene, step.X, step.Y))
			return
		}
		if svc.Login().ReenterSceneFor(st.UID, step.Scene, step.X, step.Y) {
			return
		}
	}
	svc.tipQuest(sess, "任务目标暂不可寻路。")
}
