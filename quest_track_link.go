package fs2server

import "fmt"

// questTrackLine 生成 482 追踪行文本。有场景与坐标时返回官方 LookNpc 富文本，
// 任务小窗里点击即可自动寻路（与序章 newbieSendTask 完全同一种写法）：
//
//	#cffdc6400#c(LookNpc,<npcID>,<scene>,<x>,<y>,<taskID>)<文字>#c()#n
//
// taskID 排在第 6 位；客户端 task_panel.task_on_click_event 只解析第 2..5 位
// （npc_id/scene/x/y），第 6 位不参与寻路，主线字符串 id 统一传 0。
//
// 约定（2026-12-11 用户要求“主线也像序章一样自动寻路”）：
//   - npcID=0 表示只寻路不点 NPC，适合 travel 步骤；
//   - npcID 必须是客户端本地 world_npc_list 的原版 id（<1000 走 click_sysnpc，
//     ≥1000 走 click_npc），否则近距点击静默无响应；
//   - 结尾必须 #c()#n 闭合链接并复位颜色。
func questTrackLine(taskID int32, text string, scene, x, y, npcID int32) string {
	if scene == 0 || (x == 0 && y == 0) {
		return text
	}
	return fmt.Sprintf("#cffdc6400#c(LookNpc,%d,%d,%d,%d,%d)%s#c()#n",
		npcID, scene, x, y, taskID, text)
}

// questStepTrackLine 按 step 类型生成带链接的追踪行：
//   - talk_npc：从 NPC 表按 name+scene 查真实坐标与 npc id（客户端近距点击要用原版 id）；
//   - travel：直接用 step 的 scene/x/y；
//   - 其他（fight/collect）：有坐标也能点，没有则退化为纯文本。
func questStepTrackLine(text string, step QuestStepCfg) string {
	const taskID int32 = 0
	if step.Kind == "talk_npc" {
		if step.NPCName != "" && step.NPCScene != 0 {
			if d, err := LoadNPCData(); err == nil {
				if n, ok := d.NPCByNameAndScene(step.NPCName, step.NPCScene); ok {
					return questTrackLine(taskID, text, n.Scene, n.X, n.Y, n.NpcID)
				}
			}
		}
		return questTrackLine(taskID, text, step.NPCScene, step.X, step.Y, 0)
	}
	return questTrackLine(taskID, text, step.Scene, step.X, step.Y, 0)
}
