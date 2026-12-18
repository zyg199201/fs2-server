package fs2server

import (
	worldpkg "fs2server/internal/world"
	"log"
	"os"
	"time"
)

// quest.go —— 斩妖任务链（Python stub_login.py:8663-8711 / 1592-1700 移植）。
// 任务 id / 经验取自 embed/data/tasks.json 的 zhixian_zyM001（exp=10000）。

const (
	zhanmoTask     = "zhixian_zyM001"
	zhanmoNeed     = int32(5)
	zhanmoDailyCap = int32(6)
	questIDTest    = "stub_test_mission_1"
)

// zhanmoExpFor 返回交一次斩妖的经验：当前等级升级需求的 10%。
//
// 原值固定 10000（客户端表 zhixian_zyM001 的 exp）：1 级玩家交一次就从 1 级
// 跳到 4 级（1→4 只要 1700），37 级才 7%——前后价值差 50 倍，前期完全盖过主线。
// 改成按等级缩放后 1 级给 20、37 级给 13710，再配 zhanmoDailyCap（每天 6 次
// ≈ 0.6 级），斩妖回到「练级辅助」，不再是跳级捷径。
func zhanmoExpFor(level uint32) uint32 {
	need := ExpNextForLevel(level)
	if need == 0 {
		return 0
	}
	return need / 10
}

// HandleAcceptMission 处理 pid=488：接任务。
// payload: [str task_id][i32 npcid]。
func (svc *QuestService) HandleAcceptMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	// QuestEngine 主线（jq_newM*）：独立状态机（467/482、step 推进、自动接下一环）。
	// 此前未分派，客户端面板点“接受”会落到下方通用逻辑，主线永远接不上。
	if isQuestEngineID(taskID) {
		svc.AcceptQuest(sess, taskID)
		return
	}
	st := sess.actor.State
	// 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004）：独立状态机，不走斩妖。
	if _, ok := WanshouStageByID(taskID); ok {
		svc.acceptWanshouQuest(sess, taskID)
		return
	}
	if taskID == zhanmoTask {
		// 每日次数上限：斩妖可以反复接，不设上限就是无限经验泵。
		if used := ActivityDailyUsed(st, ActivityZhanYaoFinish); used >= zhanmoDailyCap {
			svc.tipQuest(sess, "今日斩妖次数已用完（"+itoaI32(zhanmoDailyCap)+" 次），明天再来。")
			return
		}
		st.QuestID = taskID
		st.ZhanmoKills = 0
		st.ZhanmoNeed = zhanmoNeed
		// 刷一只斩妖怪实体（可点击战斗，见 Task 9）
		svc.spawnZhanmoMonster(sess)
		// 入栏 + 追踪（不发 471：客户端本地 const_task_table 已有定义，
		// 发 471 会整表覆盖并把奖励清 0，Python 踩过这个坑）
		svc.sendPacket(sess, BuildAddMission(taskID, 0))
		svc.sendPacket(sess, BuildTrackDesc(taskID, 0, "找到斩妖怪并击杀",
			[]string{"击杀斩妖怪，然后回来复命"}, []TrackTarget{{st.SceneID, st.PosX, st.PosY, "斩妖怪"}}))
		return
	}
	// 日常/活动任务（kind=daily/event）：路由到 QuestEngine（AcceptQuest）。
	// 赏金(20)/师门(21-26)/传闻(69)/寻宝(44)/大侠(59) 等任务池全部走这里，
	// 池上限由 dailyLimitReached 读活动剩余次数，不写永久完成。
	if q, ok := QuestByID(taskID); ok && (q.Kind == "daily" || q.Kind == "event") {
		svc.AcceptQuest(sess, taskID)
		return
	}
	// P0：删掉旧的「假兜底」——以前这里只记 QuestID 再发一句「到安阳各处走走」，
	// 任务永远做不完也交不掉（cg_/zj_/hd_ 等 400+ 条全是这个下场）。
	// 现在未实现的任务一律拒绝，状态零变更，等 P3 逐条接入。
	svc.tipQuest(sess, "该任务暂未开放。")
	log.Printf("quest: uid=%d 接取未实现任务 %q，已拒绝", st.UID, taskID)
}

// HandleFinishMission 处理 pid=489：交任务。
// payload: [str task_id][i32 npcid][...]。
func (svc *QuestService) HandleFinishMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	// QuestEngine 主线：交任务面板点“完成”→ 489，走 FinishQuest（468/469 + 自动接下一环）。
	if isQuestEngineID(taskID) {
		svc.FinishQuest(sess, taskID)
		return
	}
	st := sess.actor.State
	// 护送任务：客户端到达目的地后可能自己发 489 交任务。与到点自动完成
	// （EscortOnSceneEntered）共用同一套完成逻辑，completeEscort 幂等。
	if st.EscortTaskID != "" && taskID == st.EscortTaskID {
		// 只有到达目的地（或已经弹过 474）才允许结算；防止客户端在起点
		// 直接发 489 白拿经验。正常路径是 474 面板点「完成」→ 489。
		if !st.EscortArrived && st.SceneID != st.EscortEndScene {
			svc.escort().escortTip(sess, "还没到达护送目的地。")
			return
		}
		svc.escort().completeEscort(st, sess)
		return
	}
	// 万兽鼎常规任务：独立状态机，不走斩妖的击杀校验与经验奖励。
	if _, ok := WanshouStageByID(taskID); ok {
		svc.finishWanshouQuest(sess, taskID)
		return
	}
	if taskID == zhanmoTask && st.ZhanmoKills < st.ZhanmoNeed {
		svc.sendPacket(sess, BuildNPCTalk(10001, "", "",
			"斩妖还没完成，还需击杀 "+itoaI32(st.ZhanmoNeed-st.ZhanmoKills)+" 只斩妖怪。"))
		return
	}
	// 日常/活动任务：走 QuestEngine（FinishQuest）交任务 + 计数。
	if q, ok := QuestByID(taskID); ok && (q.Kind == "daily" || q.Kind == "event") {
		svc.FinishQuest(sess, taskID)
		return
	}
	// P0：只认已实现的三套引擎（斩妖 / 护送 / 万兽鼎）+ 主线，其余一律拒绝，
	// 不再回 470/469 让客户端以为交成功了。
	if taskID != zhanmoTask {
		svc.tipQuest(sess, "该任务暂未开放。")
		log.Printf("quest: uid=%d 交付未实现任务 %q，已拒绝", st.UID, taskID)
		return
	}
	svc.sendPacket(sess, BuildFinishMission(taskID))
	svc.sendPacket(sess, BuildDelMission(taskID, 1))
	st.QuestID = ""
	st.ZhanmoKills = 0
	// 活动面板「斩妖」按交任务次数计次，与任务状态一起在下方落盘。
	if taskID == zhanmoTask {
		ActivityProgress(st, ActivityZhanYaoFinish, 1)
	}
	// 发经验
	exp := uint32(0)
	if taskID == zhanmoTask {
		exp = zhanmoExpFor(st.Level)
	}
	GrantExp(sess, exp)
	// 经验可能已转移到灵兽（万兽鼎），与任务状态一起立即落盘，
	// 不再只依赖下线保存；Cfg 缺失的测试环境跳过。
	if svc.Cfg != nil && svc.Cfg.PlayersDir != "" {
		if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("quest: uid=%d 交任务落盘失败: %v", st.UID, err)
		}
	}
}

// ---- 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004） ----

// acceptWanshouQuest 处理 488：接取万兽鼎阶段任务。
// 幂等：同一任务重复接取不重置击杀数；已有其它阶段则拒绝。
func (svc *QuestService) acceptWanshouQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	stage, ok := WanshouStageByID(taskID)
	if !ok {
		return
	}
	if st.Level < WanshouQuestLevelMin() {
		svc.sendWanshouTip(sess, "达到 41 级后可领取万兽鼎任务。")
		return
	}
	if wanshouRewardTarget(st) == nil {
		svc.sendWanshouTip(sess, "请先将灵兽放入万兽鼎或设置参战灵兽，再领取万兽鼎任务。")
		return
	}
	if ActivityRemaining(st, ActivityWanshouDing) == 0 {
		// 每日 6 轮上限（info_fs2_view_activity 45 的 act_acount），跨天自动恢复。
		svc.sendWanshouTip(sess, "今日万兽鼎 6 轮已满，明天再来。")
		svc.saveWanshouState(st)
		return
	}
	if st.WanshouQuestID != "" && st.WanshouQuestID != taskID {
		svc.sendWanshouTip(sess, "请先完成当前万兽鼎任务。")
		return
	}
	if st.WanshouQuestID == taskID {
		// 继续：重发任务栏与导航，不重置进度。
		svc.sendWanshouQuestTrack(sess, stage)
		svc.saveWanshouState(st)
		return
	}
	first, ok := WanshouFirstStage()
	if !ok {
		return
	}
	if taskID != first.ID {
		svc.sendWanshouTip(sess, "万兽鼎任务一轮从"+first.Monster+"开始，请重新打开仙子菜单。")
		return
	}
	st.WanshouQuestID = first.ID
	st.WanshouKills = 0
	log.Printf("wanshou: uid=%d 领取一轮任务 %s（%s）", st.UID, first.ID, first.Monster)
	svc.sendWanshouQuestTrack(sess, first)
	svc.saveWanshouState(st)
}

// advanceWanshouAfterKill 在击杀当前阶段魔念后调用：立即结算经验、完成当前
// 任务，并把任务栏导航到下一阶段；最后一杀清空任务、轮完成 +1。
// sess 可能为 nil（离线收场）：仍结算经验与状态，只是不发帧。
func (svc *QuestService) advanceWanshouAfterKill(sess *session, st *PlayerState, stageID string) {
	if st == nil || stageID == "" || st.WanshouQuestID != stageID {
		return
	}
	stage, ok := WanshouStageByID(stageID)
	if !ok {
		return
	}
	if target := wanshouRewardTarget(st); target != nil {
		before := target.Grade
		reward := WanshouRewardExp(target)
		left := SummonGainExp(target, reward)
		if left > 0 {
			if stored := StoreSummonGourd(st, SummonGourdExpType, left); stored > 0 {
				log.Printf("wanshou: uid=%d 灵兽满级，溢出 %d 经验转存灵葫", st.UID, stored)
			}
		}
		if sess != nil {
			notifySummonExp(sess, st, SummonExpResult{
				Routed:     true,
				SummonID:   target.SummonID,
				ExpChanged: true,
				LevelUp:    target.Grade > before,
			})
		}
		log.Printf("wanshou: uid=%d 击杀 %s，灵兽 %d 获得 %d 经验",
			st.UID, stage.Monster, target.SummonID, reward)
	} else {
		if sess != nil {
			svc.sendWanshouTip(sess, "当前没有可结算的灵兽，本次经验未发放。")
		}
		log.Printf("wanshou: uid=%d 击杀 %s，但没有可结算的灵兽", st.UID, stage.Monster)
	}
	if sess != nil {
		svc.sendPacket(sess, BuildFinishMission(stageID)) // 470 完成当前阶段
	}
	next, hasNext := WanshouStageAfter(stageID)
	if hasNext {
		st.WanshouQuestID = next.ID
		st.WanshouKills = 0
		if sess != nil {
			svc.sendWanshouQuestTrack(sess, next) // 467 + 482 导航下一目标
		}
		log.Printf("wanshou: uid=%d 推进到下一阶段 %s（%s）", st.UID, next.ID, next.Monster)
	} else {
		st.WanshouQuestID = ""
		st.WanshouKills = 0
		st.WanshouFinishCount++
		// 活动面板「万兽之鼎」每完成一轮计 1 次（act_acount=6，做满发赏金）。
		ActivityProgress(st, ActivityWanshouDing, 1)
		if sess != nil {
			svc.sendPacket(sess, BuildDelMission(stageID, 1)) // 469 清任务栏
			svc.sendWanshouTip(sess, "万兽鼎任务一轮完成，回灵兽仙子可领取下一轮。")
		}
		log.Printf("wanshou: uid=%d 完成一轮（累计 %d 轮）", st.UID, st.WanshouFinishCount)
	}
	svc.saveWanshouState(st)
}

// finishWanshouQuest 处理 489：旧客户端手动提交入口。
// 击杀已在战斗收场自动结算并推进，这里只给提示，避免重复发奖。
func (svc *QuestService) finishWanshouQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	svc.sendWanshouTip(sess, "万兽鼎任务击杀后自动结算，无需手动提交。")
}

// sendWanshouQuestTrack 发 467 入栏 + 482 追踪（目标坐标取 npcs.json）。
//
// 追踪文字里的魔念名用客户端标准富文本标记
// `#c(LookNpc,0,scene,x,y,task_id)显示文字#c()`：任务栏渲染成可点击的
// 下划线文字，点击后按坐标自动寻路（与客户端任务表 cg_chiyou 同款写法）。
func (svc *QuestService) sendWanshouQuestTrack(sess *session, stage WanshouStage) {
	svc.sendPacket(sess, BuildAddMission(stage.ID, 0))
	targets := []TrackTarget{}
	line := "前往昆仑山山脚，击败" + stage.Monster
	if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByID(stage.NPCID); ok {
			targets = append(targets, TrackTarget{SceneID: n.Scene, X: n.X, Y: n.Y, Name: n.Name})
			line = "前往昆仑山山脚，击败#cffdc6400#c(LookNpc,0," +
				itoaI32(n.Scene) + "," + itoaI32(n.X) + "," + itoaI32(n.Y) + "," + stage.ID + ")" +
				stage.Monster + "#c()#n"
		}
	}
	svc.sendPacket(sess, BuildTrackDesc(stage.ID, 0, stage.Desc, []string{line}, targets))
}

// sendWanshouTip 用灵兽仙子自己的头像发一句提示。
func (svc *QuestService) sendWanshouTip(sess *session, text string) {
	icon, title := int32(10001), ""
	if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByID(WanshouQuestNPCID()); ok {
			icon, title = n.Icon, n.Title
		}
	}
	svc.sendPacket(sess, BuildNPCTalk(icon, "灵兽仙子", title, text))
}

// saveWanshouState 任务状态变化后立即落盘（不依赖下线保存）。
func (svc *QuestService) saveWanshouState(st *PlayerState) {
	if svc.Server == nil || st == nil || svc.Cfg == nil || svc.Cfg.PlayersDir == "" {
		return
	}
	if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("wanshou: uid=%d 落盘失败: %v", st.UID, err)
	}
}

// ExpNextForLevel 返回从 level 升到 level+1 所需经验。
// 用户拍板：平方成长，系数 100 —— 100 + level² × 100
// （60 级 360100，90 级 810100），不再是固定 3700。
func ExpNextForLevel(level uint32) uint32 {
	if level == 0 {
		level = 1
	}
	return 100 + level*level*100
}

const (
	// MaxLevel 设计等级上限：等级与属性都硬封顶在 150 级。
	MaxLevel uint32 = 150
	// 属性成长以 0 为基础：每级默认 +5。
	levelAttrGainDefault uint64 = 5
	// 攻击与四系强法每级 +20。
	levelAttrGainHigh uint64 = 20
	// 气血/法力上限：200×等级、100×等级。
	levelHPMaxGain uint32 = 200
	levelMPMaxGain uint32 = 100
)

// levelCritAttrKeys 暴击相关键：不参与等级成长，只由 EnsureCombatBaseCrit
// 按当前等级落基础值（其余键为 0）。
var levelCritAttrKeys = map[string]bool{
	"iWuliBaojiji":  true,
	"iFashuBaoji":   true,
	"iWuliBaoji":    true,
	"iWuliBaojidu":  true,
	"iFashuBaojidu": true,
}

// levelSyncedAttrKeys 与等级/上限字段**同步**的属性键：值由 Normalize 按
// st.Level / st.HPMax / st.MPMax 直接赋值（幂等），growLevelAttrs 绝不能累加它们
// —— 否则 st.Attrs["iHpMax"] += 5 会与 st.HPMax += 200 脱钩、st.Attrs["iGrade"]
// += 5 会与 st.Level += 1 脱钩，偏差随等级持续放大。
var levelSyncedAttrKeys = map[string]bool{
	"iGrade": true,
	"iHpMax": true,
	"iMpMax": true,
}

// levelHighGainAttrs 每级 +20 的属性键：攻击与四系强法；其余战斗属性每级 +5。
var levelHighGainAttrs = map[string]bool{
	"iAttack":    true,
	"iQiangdi":   true,
	"iQiangshui": true,
	"iQiangfeng": true,
	"iQianghuo":  true,
}

// clampLevel 把等级压到设计上限 MaxLevel。
func clampLevel(level uint32) uint32 {
	if level > MaxLevel {
		return MaxLevel
	}
	return level
}

// LevelAttrValue 返回基础为 0 时某属性在指定等级的累计值（等级封顶 150）。
func LevelAttrValue(key string, level uint32) uint64 {
	level = clampLevel(level)
	if levelHighGainAttrs[key] {
		return uint64(level) * levelAttrGainHigh
	}
	return uint64(level) * levelAttrGainDefault
}

// levelGrowAttrKeys 参与等级成长的全部战斗属性键（与建号/补算共用）。
// 不含暴击键：暴击等级/程度不随等级成长。
var levelGrowAttrKeys = []string{
	"iAttack", "iDefence", "iSpeed", "iMingzhong",
	"iQiangdi", "iQiangshui", "iQiangfeng", "iQianghuo",
	"iKangdi", "iKangshui", "iKangfeng", "iKanghuo",
	"iFashuChuantou", "iFashuKangxing",
}

// LevelAttrs 返回基础为 0 时指定等级的全套战斗属性。
func LevelAttrs(level uint32) map[string]uint64 {
	attrs := make(map[string]uint64, len(levelGrowAttrKeys))
	for _, key := range levelGrowAttrKeys {
		attrs[key] = LevelAttrValue(key, level)
	}
	return attrs
}

// LevelHPMax / LevelMPMax 返回基础为 0 时指定等级的气血/法力上限（等级封顶 150）。
func LevelHPMax(level uint32) uint32 { return clampLevel(level) * levelHPMaxGain }
func LevelMPMax(level uint32) uint32 { return clampLevel(level) * levelMPMaxGain }

// growLevelAttrs 每升一级：攻击/强系 +20，其余战斗属性 +5；
// 气血上限 +200、法力上限 +100，并回满。
func growLevelAttrs(st *PlayerState) {
	if st == nil {
		return
	}
	if st.Attrs == nil {
		st.Attrs = map[string]uint64{}
	}
	for k, v := range st.Attrs {
		if levelCritAttrKeys[k] || levelSyncedAttrKeys[k] {
			continue // 暴击键不随等级成长；等级/上限同步键由 Normalize 直接赋值
		}
		if levelHighGainAttrs[k] {
			st.Attrs[k] = v + levelAttrGainHigh
		} else {
			st.Attrs[k] = v + levelAttrGainDefault
		}
	}
	st.HPMax += levelHPMaxGain
	st.HP = st.HPMax
	st.MPMax += levelMPMaxGain
	st.MP = st.MPMax
}

// GrantExp 给玩家加经验，满 exp_next 则升级（可能连升多级）。
// 每级门槛由 ExpNextForLevel 按新等级重算；每升一级属性同步成长。
// ApplyExpGain 是 GrantExp 的纯运算部分（无推帧、无灵兽路由）：
// 校正升级门槛 → 累加经验 → 循环升级（每级重算成长属性）→ 满级封顶。
// GM 离线写等级/经验走它（§5.5「等级/经验离线写 ✅，需把 GrantExp 拆出纯运算」）；
// 在线推帧部分留在 GrantExp 调用侧。返回升了几级（0 = 没升级）。
func ApplyExpGain(st *PlayerState, exp uint32) int {
	if st == nil || exp == 0 {
		return 0
	}
	// 门槛以等级为权威：旧档或测试里残留的固定 exp_next 先按当前等级校正。
	st.ExpNext = ExpNextForLevel(st.Level)
	st.Exp += exp
	levels := 0
	for st.Level < MaxLevel && st.Exp >= st.ExpNext {
		st.Exp -= st.ExpNext
		st.Level++
		levels++
		st.ExpNext = ExpNextForLevel(st.Level)
		growLevelAttrs(st)
		EnsureCombatBaseCrit(st) // 升级后基础暴击等级按新等级重算（纯基础值才动）
	}
	if st.Level >= MaxLevel {
		// 150 级硬封顶：经验清零，门槛固定为 150 级值，不再升级。
		st.Exp = 0
		st.ExpNext = ExpNextForLevel(MaxLevel)
	}
	if levels > 0 {
		st.Normalize() // 境界校正
	}
	return levels
}

func GrantExp(sess *session, exp uint32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil || exp == 0 {
		return
	}
	st := sess.actor.State
	// 万兽鼎开启时历练经验 100% 转移给灵兽/亲密/灵葫（用户拍板 A），
	// 玩家本笔经验为 0；灵兽失效或类型非法时自动回退。
	if r := SummonTrainRoute(st, exp); r.Routed {
		notifySummonExp(sess, st, r)
		return
	}
	levels := ApplyExpGain(st, exp)
	if levels > 0 {
		// 刷新面板：290 + 495
		s := sess.s
		if s != nil {
			s.sendPacket(sess, BuildPlayerDetail(int32(st.UID), st.Icon, PlayerDetailVersion, int32(st.Level),
				st.Name, st.Title, st.Faction, st.School, int32(st.JIngjie)))
			s.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
			// 境界随等级重算，灵兽栏上限（3×境界）同步下发 424。
			s.Login().pushSummonMaxCount(sess, st)
		}
		log.Printf("quest: uid=%d 升 %d 级 -> Lv%d（下级经验 %d）", st.UID, levels, st.Level, st.ExpNext)
		// 升级后主线若因等级/境界门槛断着（上一环已交、下一环当时接不了），
		// 此刻门槛可能已满足：自动把主线下一环接回来，免得升完级任务栏还是空的。
		// 只在完全空闲（没有任何任务槽、没护送、序章已结束）时做，不打断并行任务。
		if s != nil && st.ActiveQuestID == "" && len(st.Quests) == 0 && st.EscortTaskID == "" && st.NewbieStage >= 18 {
			if !s.Quest().autoAcceptNextQuest(sess, st) {
				QuestAutoAcceptAfterNewbie(s, sess, st)
			}
		}
	}
}

// spawnZhanmoMonster 在玩家附近刷一只斩妖怪实体（NPC 段，特殊 type）。
func (svc *QuestService) spawnZhanmoMonster(sess *session) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	id := int32(299999) // 斩妖怪专用实体 id，避开普通 NPC 与玩家
	n := NPC{Scene: st.SceneID, X: st.PosX + 2, Y: st.PosY, Icon: 21001, Type: "zhanmo", Name: "斩妖怪", Title: ""}
	svc.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
	svc.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title, NpcDirFor(sess, n.X, n.Y)))
	svc.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
	svc.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
	menu := NPCMenuFor(id, n)
	// 覆盖斩妖怪菜单为"攻击它"
	menu.Title = "一只斩妖怪拦住了去路！"
	menu.Options = []MenuOption{{Type: "text", Text: "攻击它", State: 0}, {Type: "text", Text: "算了", State: 0}}
	menu.Actions = []MenuAction{{Kind: "zhanmo_fight"}, {Kind: "nothing"}}
	menuMu.Lock()
	menuTable[id] = menu
	menuMu.Unlock()
}

// BuildGotoPositionReturn 构造 pid=494：[i32 uid][i32 scene][i32 x][i32 y]。
func BuildGotoPositionReturn(uid, scene, x, y int32) []byte {
	p := u32LE(494)
	for _, v := range []int32{uid, scene, x, y} {
		p = append(p, i32LE(v)...)
	}
	return p
}

// BuildPlayerLock 构造 291 rpc_client_player_lock（cmd/user，单 int32 实参）：
// 1=锁定本机角色（禁止自由移动，由服务端驱动），0=解锁（暂离/离队后自由行动）。
// 客户端处理（game/net/protocol.lua.dec:264-283）：lock==1 → player.stand() +
// server_lock()，lock!=1 → server_unlock()。
func BuildPlayerLock(lock int32) []byte {
	p := u32LE(291)
	return append(p, i32LE(lock)...)
}

// sendPlayerLock 给 uid 下发 291（根包内部使用，HandleMove 落点后发）。
// lock 只接受 0/1；超范围静默忽略（避免脏值被当解锁/锁定乱发）。
func (svc *QuestService) sendPlayerLock(uid uint32, lock int32) {
	if svc.Server == nil || lock > 1 {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		log.Printf("team: 291 下发失败 uid=%d lock=%d sess=nil", uid, lock)
		return
	}
	svc.sendPacket(sess, BuildPlayerLock(lock))
	log.Printf("team: 291 下发 uid=%d lock=%d len=%d", uid, lock, len(BuildPlayerLock(lock)))
}

// 跟随驱动的节奏参数（格坐标单位，0-999）。
//
// 真机教训：原来 150ms 无条件重发 494，客户端每次收到都重算寻路路径，
// 队员实际速度掉到 1~2 格/秒，越追越远（队长 13 格/秒）。所以改成两段式：
//   - 队长**还在跑**：低频 900ms 只发 494 指方向，不打断寻路；
//   - 队长**已停下**：400ms 一次校正，距离超过 followWarpCells 时额外补一条
//     自 30 把角色直接摆到队长格上，保证停稳后坐标一致。
const (
	followIdleAfter = 400 * time.Millisecond // 这么久没有新落点 = 队长已停下
	followMoveGap   = 900 * time.Millisecond // 移动中两次下发的间隔
	followStopGap   = 400 * time.Millisecond // 停下后两次校正的间隔
	followNearCells = 2                      // 距离 <= 2 格视为已到位，不再打扰
	followWarpCells = 12                     // 已停下且距离 > 12 格时补自 30 直接落位
)

// followDue 判断"队长→队员"这一对是否可以再次下发（节流）。gap 为本次要求的
// 最小间隔；可下发时顺手刷新时刻表。所有 map 懒初始化，零值可用。
func (svc *QuestService) followDue(leader, follower uint32, now time.Time, gap time.Duration) bool {
	svc.followMu.Lock()
	defer svc.followMu.Unlock()
	if svc.followLast == nil {
		svc.followLast = map[followKey]time.Time{}
	}
	k := followKey{leader: leader, follower: follower}
	if t, ok := svc.followLast[k]; ok && now.Sub(t) < gap {
		return false
	}
	svc.followLast[k] = now
	return true
}

// driveFollowers 在队长移动落点后调用：只记录"队长还在动"的时刻，并尝试做一次
// 低频驱动。真正"停下后把队员拉到位"由 TickFollow（400ms 周期）负责——落点之后
// 就不会再有调用了，只靠这里的话队长一停，队员永远停在最后一次下发的位置上，
// 这就是真机"两个界面坐标不一致"的直接原因。
func (svc *QuestService) driveFollowers(leader *PlayerState) {
	if svc.Server == nil || leader == nil || svc.Teams == nil {
		return
	}
	svc.followMu.Lock()
	if svc.followMoveAt == nil {
		svc.followMoveAt = map[uint32]time.Time{}
	}
	svc.followMoveAt[leader.UID] = time.Now()
	svc.followMu.Unlock()
	svc.followDrive(leader.UID, true)
}

// TickFollow 由 main 起的 400ms 定时器调用：遍历所有队伍，把队员校正到队长位置。
// 队长停下后仍会持续校正，直到距离 <= followNearCells 或跨场景为止。
func (svc *QuestService) TickFollow() {
	if svc.Server == nil || svc.Teams == nil {
		return
	}
	for _, pair := range svc.Teams.AllFollowPairs() {
		svc.followDrive(pair.Leader, false)
	}
}

// followDrive 对齐一支队伍的跟随位置。leaderMoving 为 true 表示刚收到落点（移动中），
// 为 false 表示周期检查（可能队长已停）。跨场景、无会话、无 State 一律跳过。
func (svc *QuestService) followDrive(leaderUID uint32, leaderMoving bool) {
	if svc.Teams == nil {
		return
	}
	lSess := svc.lookupSession(leaderUID)
	if lSess == nil || lSess.actor == nil || lSess.actor.State == nil {
		return
	}
	lst := lSess.actor.State

	svc.followMu.Lock()
	moveAt := svc.followMoveAt[leaderUID]
	svc.followMu.Unlock()
	now := time.Now()
	moving := leaderMoving || (!moveAt.IsZero() && now.Sub(moveAt) < followIdleAfter)

	followers := svc.Teams.FollowersOf(leaderUID)
	for _, uid := range followers {
		sess := svc.lookupSession(uid)
		if sess == nil || sess.actor == nil || sess.actor.State == nil {
			continue
		}
		fst := sess.actor.State
		if fst.SceneID != lst.SceneID {
			continue
		}
		// 飞行中的队员不能被跟随逻辑拖拽（真机 bug 2026-12-07，uid=100003
		// 卡在 549,195）：飞行由客户端按飞行轨迹自行移动，此处若再下发 494
		// （起点寻路）+ 30（强制位移），会把飞行反复打断，角色既落不到队长身边
		// 也飞不完，表现为落地后永久卡住。等落地（789/793）后自动恢复跟随。
		if svc.Teams.IsFlying(uid) {
			continue
		}
		dist := absCell(fst.PosX - lst.PosX)
		if d := absCell(fst.PosY - lst.PosY); d > dist {
			dist = d
		}
		if dist <= followNearCells {
			continue
		}
		// 移动中放宽节奏（不打断寻路）；停下后加密并允许补自 30。
		gap := followMoveGap
		warp := false
		if !moving {
			gap = followStopGap
			warp = dist > followWarpCells
		}
		if !svc.followDue(leaderUID, uid, now, gap) {
			continue
		}
		svc.sendPacket(sess, BuildGotoPositionReturn(int32(lst.UID), lst.SceneID, lst.PosX, lst.PosY))
		if warp {
			// 距离太远时寻路要跑很久，且会被下一次落点重置；直接给本人一条他自己
			// uid 的 30，把角色摆到队长当前格（服务端权威位置）。
			svc.sendPacket(sess, buildSceneMovePacket(uid, packPos(fst.PosX, fst.PosY), packPos(lst.PosX, lst.PosY)))
		}
		log.Printf("team: follow uid=%d dist=%d moving=%v warp=%v (%d,%d)->(%d,%d)",
			uid, dist, moving, warp, fst.PosX, fst.PosY, lst.PosX, lst.PosY)
	}
}

// absCell 取格坐标差的绝对值。
func absCell(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// posPersistDue 判断某玩家坐标上报是否到达落盘时间窗（interval 内只落一次）。
// 只用于 498 客户端上报；战斗回城/NPC 传送等关键点仍直接 saveCoord。
func (svc *QuestService) posPersistDue(uid uint32, interval time.Duration) bool {
	svc.posPersistMu.Lock()
	defer svc.posPersistMu.Unlock()
	if svc.posPersistAt == nil {
		svc.posPersistAt = make(map[uint32]time.Time)
	}
	now := time.Now()
	if t, ok := svc.posPersistAt[uid]; ok && now.Sub(t) < interval {
		return false
	}
	svc.posPersistAt[uid] = now
	return true
}

// saveCoord 在服务端权威点（战斗回城、NPC 传送）落盘坐标。
// 这些坐标由服务端自己构造，不依赖客户端上报，是重登录位置还原的最终来源。
func (svc *QuestService) saveCoord(st *PlayerState, reason string) {
	if svc.Server == nil || svc.Cfg == nil || st == nil {
		return
	}
	// 落盘前最后一道钳制：任何路径改出来的坐标都不许越界
	st.PosX, st.PosY = worldpkg.ClampToScene(st.SceneID, st.PosX, st.PosY)
	if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("saveCoord(%s): uid=%d 落盘失败: %v", reason, st.UID, err)
	} else if os.Getenv("FS2_DUMP_MOVE") != "" {
		log.Printf("SAVE_COORD reason=%s uid=%d scene=%d (%d,%d)",
			reason, st.UID, st.SceneID, st.PosX, st.PosY)
	}
}

// 方向字节 1-8 对应的格坐标增量。
// Lua DIR_* 表（waiter.lua.dec:3-10）是 0-7：0=RIGHT_DOWN 1=LEFT_DOWN 2=LEFT_UP
// 3=RIGHT_UP 4=DOWN 5=LEFT 6=UP 7=RIGHT；抓包字节为 1-8（+1 编码，无 0）。
//
//	1 RIGHT_DOWN  2 LEFT_DOWN  3 LEFT_UP  4 RIGHT_UP
//	5 DOWN        6 LEFT       7 UP       8 RIGHT
//
// 方向表来自 C++ 客户端反编译（2026-12-01，权威）：
// fsrunner.exe 的 0xA44810 把 (dx,dy) 与全局表 0xC82DE0 的 9 组 [dx,dy] 逐一比对，
// 命中即返回方向字节 0..8；该表即 path 字节的编码定义。原样抄录：
//
//	dir:  0       1       2       3       4       5       6       7       8
//	dx:   0      +1      -1      -1      +1       0      -1       0      +1
//	dy:   0      -1      -1      +1      +1      -1       0      +1       0
//
// 即 8=RIGHT 只有 x 分量（dy=0）。此前按抓包过拟合曾把 dy[8] 误设为 +1，
// 反编译证实应回退为 0。y 轴与 Lua 语义相反（UP 使存档 y 增大）。
// 说明：37 包发送频率不稳定（timestamp 恒 0），按包数×固定步长估算有固有误差，
// 目标是重登录回到下线附近、不跳回固定点/边界即可，不追求逐格精确。
var moveDirDX = [9]int32{0, 1, -1, -1, 1, 0, -1, 0, 1}
var moveDirDY = [9]int32{0, -1, -1, 1, 1, -1, 0, 1, 0}

// envI32 读整数字段的环境变量，非法/缺省返回 def。
func envI32(key string, def int32) int32 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	var x int32
	neg := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if i == 0 && (c == '-' || c == '+') {
			neg = c == '-'
			continue
		}
		if c < '0' || c > '9' {
			return def
		}
		x = x*10 + int32(c-'0')
	}
	if neg {
		x = -x
	}
	return x
}
