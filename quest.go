package fs2server

import (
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
func (s *Server) HandleAcceptMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	// QuestEngine 主线（jq_newM*）：独立状态机（467/482、step 推进、自动接下一环）。
	// 此前未分派，客户端面板点“接受”会落到下方通用逻辑，主线永远接不上。
	if isQuestEngineID(taskID) {
		s.AcceptQuest(sess, taskID)
		return
	}
	st := sess.actor.State
	// 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004）：独立状态机，不走斩妖。
	if _, ok := WanshouStageByID(taskID); ok {
		s.acceptWanshouQuest(sess, taskID)
		return
	}
	if taskID == zhanmoTask {
		// 每日次数上限：斩妖可以反复接，不设上限就是无限经验泵。
		if used := ActivityDailyUsed(st, ActivityZhanYaoFinish); used >= zhanmoDailyCap {
			s.tipQuest(sess, "今日斩妖次数已用完（"+itoaI32(zhanmoDailyCap)+" 次），明天再来。")
			return
		}
		st.QuestID = taskID
		st.ZhanmoKills = 0
		st.ZhanmoNeed = zhanmoNeed
		// 刷一只斩妖怪实体（可点击战斗，见 Task 9）
		s.spawnZhanmoMonster(sess)
		// 入栏 + 追踪（不发 471：客户端本地 const_task_table 已有定义，
		// 发 471 会整表覆盖并把奖励清 0，Python 踩过这个坑）
		s.sendPacket(sess, BuildAddMission(taskID, 0))
		s.sendPacket(sess, BuildTrackDesc(taskID, 0, "找到斩妖怪并击杀",
			[]string{"击杀斩妖怪，然后回来复命"}, []TrackTarget{{st.SceneID, st.PosX, st.PosY, "斩妖怪"}}))
		return
	}
	// 日常/活动任务（kind=daily/event）：路由到 QuestEngine（AcceptQuest）。
	// 赏金(20)/师门(21-26)/传闻(69)/寻宝(44)/大侠(59) 等任务池全部走这里，
	// 池上限由 dailyLimitReached 读活动剩余次数，不写永久完成。
	if q, ok := QuestByID(taskID); ok && (q.Kind == "daily" || q.Kind == "event") {
		s.AcceptQuest(sess, taskID)
		return
	}
	// P0：删掉旧的「假兜底」——以前这里只记 QuestID 再发一句「到安阳各处走走」，
	// 任务永远做不完也交不掉（cg_/zj_/hd_ 等 400+ 条全是这个下场）。
	// 现在未实现的任务一律拒绝，状态零变更，等 P3 逐条接入。
	s.tipQuest(sess, "该任务暂未开放。")
	log.Printf("quest: uid=%d 接取未实现任务 %q，已拒绝", st.UID, taskID)
}

// HandleFinishMission 处理 pid=489：交任务。
// payload: [str task_id][i32 npcid][...]。
func (s *Server) HandleFinishMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	// QuestEngine 主线：交任务面板点“完成”→ 489，走 FinishQuest（468/469 + 自动接下一环）。
	if isQuestEngineID(taskID) {
		s.FinishQuest(sess, taskID)
		return
	}
	st := sess.actor.State
	// 护送任务：客户端到达目的地后可能自己发 489 交任务。与到点自动完成
	// （EscortOnSceneEntered）共用同一套完成逻辑，completeEscort 幂等。
	if st.EscortTaskID != "" && taskID == st.EscortTaskID {
		// 只有到达目的地（或已经弹过 474）才允许结算；防止客户端在起点
		// 直接发 489 白拿经验。正常路径是 474 面板点「完成」→ 489。
		if !st.EscortArrived && st.SceneID != st.EscortEndScene {
			s.escortTip(sess, "还没到达护送目的地。")
			return
		}
		s.completeEscort(st, sess)
		return
	}
	// 万兽鼎常规任务：独立状态机，不走斩妖的击杀校验与经验奖励。
	if _, ok := WanshouStageByID(taskID); ok {
		s.finishWanshouQuest(sess, taskID)
		return
	}
	if taskID == zhanmoTask && st.ZhanmoKills < st.ZhanmoNeed {
		s.sendPacket(sess, BuildNPCTalk(10001, "", "",
			"斩妖还没完成，还需击杀 "+itoaI32(st.ZhanmoNeed-st.ZhanmoKills)+" 只斩妖怪。"))
		return
	}
	// 日常/活动任务：走 QuestEngine（FinishQuest）交任务 + 计数。
	if q, ok := QuestByID(taskID); ok && (q.Kind == "daily" || q.Kind == "event") {
		s.FinishQuest(sess, taskID)
		return
	}
	// P0：只认已实现的三套引擎（斩妖 / 护送 / 万兽鼎）+ 主线，其余一律拒绝，
	// 不再回 470/469 让客户端以为交成功了。
	if taskID != zhanmoTask {
		s.tipQuest(sess, "该任务暂未开放。")
		log.Printf("quest: uid=%d 交付未实现任务 %q，已拒绝", st.UID, taskID)
		return
	}
	s.sendPacket(sess, BuildFinishMission(taskID))
	s.sendPacket(sess, BuildDelMission(taskID, 1))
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
	if s.Cfg != nil && s.Cfg.PlayersDir != "" {
		if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("quest: uid=%d 交任务落盘失败: %v", st.UID, err)
		}
	}
}

// ---- 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004） ----

// acceptWanshouQuest 处理 488：接取万兽鼎阶段任务。
// 幂等：同一任务重复接取不重置击杀数；已有其它阶段则拒绝。
func (s *Server) acceptWanshouQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	stage, ok := WanshouStageByID(taskID)
	if !ok {
		return
	}
	if st.Level < WanshouQuestLevelMin() {
		s.sendWanshouTip(sess, "达到 41 级后可领取万兽鼎任务。")
		return
	}
	if wanshouRewardTarget(st) == nil {
		s.sendWanshouTip(sess, "请先将灵兽放入万兽鼎或设置参战灵兽，再领取万兽鼎任务。")
		return
	}
	if ActivityRemaining(st, ActivityWanshouDing) == 0 {
		// 每日 6 轮上限（info_fs2_view_activity 45 的 act_acount），跨天自动恢复。
		s.sendWanshouTip(sess, "今日万兽鼎 6 轮已满，明天再来。")
		s.saveWanshouState(st)
		return
	}
	if st.WanshouQuestID != "" && st.WanshouQuestID != taskID {
		s.sendWanshouTip(sess, "请先完成当前万兽鼎任务。")
		return
	}
	if st.WanshouQuestID == taskID {
		// 继续：重发任务栏与导航，不重置进度。
		s.sendWanshouQuestTrack(sess, stage)
		s.saveWanshouState(st)
		return
	}
	first, ok := WanshouFirstStage()
	if !ok {
		return
	}
	if taskID != first.ID {
		s.sendWanshouTip(sess, "万兽鼎任务一轮从"+first.Monster+"开始，请重新打开仙子菜单。")
		return
	}
	st.WanshouQuestID = first.ID
	st.WanshouKills = 0
	log.Printf("wanshou: uid=%d 领取一轮任务 %s（%s）", st.UID, first.ID, first.Monster)
	s.sendWanshouQuestTrack(sess, first)
	s.saveWanshouState(st)
}

// advanceWanshouAfterKill 在击杀当前阶段魔念后调用：立即结算经验、完成当前
// 任务，并把任务栏导航到下一阶段；最后一杀清空任务、轮完成 +1。
// sess 可能为 nil（离线收场）：仍结算经验与状态，只是不发帧。
func (s *Server) advanceWanshouAfterKill(sess *session, st *PlayerState, stageID string) {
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
			s.sendWanshouTip(sess, "当前没有可结算的灵兽，本次经验未发放。")
		}
		log.Printf("wanshou: uid=%d 击杀 %s，但没有可结算的灵兽", st.UID, stage.Monster)
	}
	if sess != nil {
		s.sendPacket(sess, BuildFinishMission(stageID)) // 470 完成当前阶段
	}
	next, hasNext := WanshouStageAfter(stageID)
	if hasNext {
		st.WanshouQuestID = next.ID
		st.WanshouKills = 0
		if sess != nil {
			s.sendWanshouQuestTrack(sess, next) // 467 + 482 导航下一目标
		}
		log.Printf("wanshou: uid=%d 推进到下一阶段 %s（%s）", st.UID, next.ID, next.Monster)
	} else {
		st.WanshouQuestID = ""
		st.WanshouKills = 0
		st.WanshouFinishCount++
		// 活动面板「万兽之鼎」每完成一轮计 1 次（act_acount=6，做满发赏金）。
		ActivityProgress(st, ActivityWanshouDing, 1)
		if sess != nil {
			s.sendPacket(sess, BuildDelMission(stageID, 1)) // 469 清任务栏
			s.sendWanshouTip(sess, "万兽鼎任务一轮完成，回灵兽仙子可领取下一轮。")
		}
		log.Printf("wanshou: uid=%d 完成一轮（累计 %d 轮）", st.UID, st.WanshouFinishCount)
	}
	s.saveWanshouState(st)
}

// finishWanshouQuest 处理 489：旧客户端手动提交入口。
// 击杀已在战斗收场自动结算并推进，这里只给提示，避免重复发奖。
func (s *Server) finishWanshouQuest(sess *session, taskID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	s.sendWanshouTip(sess, "万兽鼎任务击杀后自动结算，无需手动提交。")
}

// sendWanshouQuestTrack 发 467 入栏 + 482 追踪（目标坐标取 npcs.json）。
//
// 追踪文字里的魔念名用客户端标准富文本标记
// `#c(LookNpc,0,scene,x,y,task_id)显示文字#c()`：任务栏渲染成可点击的
// 下划线文字，点击后按坐标自动寻路（与客户端任务表 cg_chiyou 同款写法）。
func (s *Server) sendWanshouQuestTrack(sess *session, stage WanshouStage) {
	s.sendPacket(sess, BuildAddMission(stage.ID, 0))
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
	s.sendPacket(sess, BuildTrackDesc(stage.ID, 0, stage.Desc, []string{line}, targets))
}

// sendWanshouTip 用灵兽仙子自己的头像发一句提示。
func (s *Server) sendWanshouTip(sess *session, text string) {
	icon, title := int32(10001), ""
	if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByID(WanshouQuestNPCID()); ok {
			icon, title = n.Icon, n.Title
		}
	}
	s.sendPacket(sess, BuildNPCTalk(icon, "灵兽仙子", title, text))
}

// saveWanshouState 任务状态变化后立即落盘（不依赖下线保存）。
func (s *Server) saveWanshouState(st *PlayerState) {
	if s == nil || st == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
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
// 落基础值（iWuliBaojiji/iFashuBaoji=79，其余=0）。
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
			s.pushSummonMaxCount(sess, st)
		}
		log.Printf("quest: uid=%d 升 %d 级 -> Lv%d（下级经验 %d）", st.UID, levels, st.Level, st.ExpNext)
		// 升级后主线若因等级/境界门槛断着（上一环已交、下一环当时接不了），
		// 此刻门槛可能已满足：自动把主线下一环接回来，免得升完级任务栏还是空的。
		// 只在完全空闲（没有任何任务槽、没护送、序章已结束）时做，不打断并行任务。
		if s != nil && st.ActiveQuestID == "" && len(st.Quests) == 0 && st.EscortTaskID == "" && st.NewbieStage >= 18 {
			if !s.autoAcceptNextQuest(sess, st) {
				QuestAutoAcceptAfterNewbie(s, sess, st)
			}
		}
	}
}

// spawnZhanmoMonster 在玩家附近刷一只斩妖怪实体（NPC 段，特殊 type）。
func (s *Server) spawnZhanmoMonster(sess *session) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	id := int32(299999) // 斩妖怪专用实体 id，避开普通 NPC 与玩家
	n := NPC{Scene: st.SceneID, X: st.PosX + 2, Y: st.PosY, Icon: 21001, Type: "zhanmo", Name: "斩妖怪", Title: ""}
	s.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
	s.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title))
	s.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
	s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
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
func (s *Server) sendPlayerLock(uid uint32, lock int32) {
	if s == nil || lock > 1 {
		return
	}
	sess := s.lookupSession(uid)
	if sess == nil {
		log.Printf("team: 291 下发失败 uid=%d lock=%d sess=nil", uid, lock)
		return
	}
	s.sendPacket(sess, BuildPlayerLock(lock))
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
func (s *Server) followDue(leader, follower uint32, now time.Time, gap time.Duration) bool {
	s.followMu.Lock()
	defer s.followMu.Unlock()
	if s.followLast == nil {
		s.followLast = map[followKey]time.Time{}
	}
	k := followKey{leader: leader, follower: follower}
	if t, ok := s.followLast[k]; ok && now.Sub(t) < gap {
		return false
	}
	s.followLast[k] = now
	return true
}

// driveFollowers 在队长移动落点后调用：只记录"队长还在动"的时刻，并尝试做一次
// 低频驱动。真正"停下后把队员拉到位"由 TickFollow（400ms 周期）负责——落点之后
// 就不会再有调用了，只靠这里的话队长一停，队员永远停在最后一次下发的位置上，
// 这就是真机"两个界面坐标不一致"的直接原因。
func (s *Server) driveFollowers(leader *PlayerState) {
	if s == nil || leader == nil || s.Teams == nil {
		return
	}
	s.followMu.Lock()
	if s.followMoveAt == nil {
		s.followMoveAt = map[uint32]time.Time{}
	}
	s.followMoveAt[leader.UID] = time.Now()
	s.followMu.Unlock()
	s.followDrive(leader.UID, true)
}

// TickFollow 由 main 起的 400ms 定时器调用：遍历所有队伍，把队员校正到队长位置。
// 队长停下后仍会持续校正，直到距离 <= followNearCells 或跨场景为止。
func (s *Server) TickFollow() {
	if s == nil || s.Teams == nil {
		return
	}
	for _, pair := range s.Teams.AllFollowPairs() {
		s.followDrive(pair.Leader, false)
	}
}

// followDrive 对齐一支队伍的跟随位置。leaderMoving 为 true 表示刚收到落点（移动中），
// 为 false 表示周期检查（可能队长已停）。跨场景、无会话、无 State 一律跳过。
func (s *Server) followDrive(leaderUID uint32, leaderMoving bool) {
	if s.Teams == nil {
		return
	}
	lSess := s.lookupSession(leaderUID)
	if lSess == nil || lSess.actor == nil || lSess.actor.State == nil {
		return
	}
	lst := lSess.actor.State

	s.followMu.Lock()
	moveAt := s.followMoveAt[leaderUID]
	s.followMu.Unlock()
	now := time.Now()
	moving := leaderMoving || (!moveAt.IsZero() && now.Sub(moveAt) < followIdleAfter)

	followers := s.Teams.FollowersOf(leaderUID)
	for _, uid := range followers {
		sess := s.lookupSession(uid)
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
		if s.Teams.IsFlying(uid) {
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
		if !s.followDue(leaderUID, uid, now, gap) {
			continue
		}
		s.sendPacket(sess, BuildGotoPositionReturn(int32(lst.UID), lst.SceneID, lst.PosX, lst.PosY))
		if warp {
			// 距离太远时寻路要跑很久，且会被下一次落点重置；直接给本人一条他自己
			// uid 的 30，把角色摆到队长当前格（服务端权威位置）。
			s.sendPacket(sess, buildSceneMovePacket(uid, packPos(fst.PosX, fst.PosY), packPos(lst.PosX, lst.PosY)))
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
func (s *Server) posPersistDue(uid uint32, interval time.Duration) bool {
	s.posPersistMu.Lock()
	defer s.posPersistMu.Unlock()
	if s.posPersistAt == nil {
		s.posPersistAt = make(map[uint32]time.Time)
	}
	now := time.Now()
	if t, ok := s.posPersistAt[uid]; ok && now.Sub(t) < interval {
		return false
	}
	s.posPersistAt[uid] = now
	return true
}

// saveCoord 在服务端权威点（战斗回城、NPC 传送）落盘坐标。
// 这些坐标由服务端自己构造，不依赖客户端上报，是重登录位置还原的最终来源。
func (s *Server) saveCoord(st *PlayerState, reason string) {
	if s == nil || s.Cfg == nil || st == nil {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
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

// applyMovePath 从 37 包推算这一秒的位移。
//
// speed01 是本次位移使用的速度，单位 0.01 格/秒（地面 = MoveSpeedHundredths()，
// 飞行 = 786 下发的格/秒 × 100，见 HandleMove 的调用点）。
// limitByPath=true 时单包位移不超过路径步数 n（地面寻路语义：路径短就不该多走）；
// 飞行时客户端是连续推进，n 不代表实际走过的距离，必须传 false，否则一包只走
// n 格 —— 这正是"飞行中服务端坐标越落越远"的原因之一。
// 37 包没有绝对坐标：msg_player_move_path_s 只有 path（方向序列）+ timestamp
// （客户端恒填 0，见 rpc.cfg）。path 是「当前寻路方向序列」，不是已走增量。
// 旧实现按固定步长 7 格/包估算，实际走速或发包间隔一变就漂移十几格——真机
// 表现为客户端站在传送阵上、服务端却认为在 10 格外（2026-12-05 传送阵无法触发）。
//
// 新实现按相邻 37 包的时间差积分：位移 = 速度(格/秒) × dt，方向取包内净方向。
// 速度可用 FS2_MOVE_SPEED 覆盖（单位 0.01 格/秒，默认 600 = 6 格/秒，来自
// 「走 25 格共 4 包」的真机实测反推）。
func applyMovePath(payload []byte, dt time.Duration, speed01 int32, limitByPath bool) (sx, sy int32, ok bool) {
	if len(payload) < 12 {
		return 0, 0, false
	}
	n := int(readI32(payload, 4))
	// 真机校准：n=1 的单方向包是转向/起步瞬间（如启程第一帧 07、02、06），
	// 不代表走过的位移；把它们计入会多算 20 格。真正寻路包恒为 11 字节。
	if n < 2 || n > 64 || 8+n+4 > len(payload) {
		return 0, 0, false
	}
	var dx, dy int32
	for _, d := range payload[8 : 8+n] {
		if d >= 1 && d <= 8 {
			dx += moveDirDX[d]
			dy += moveDirDY[d]
		}
	}
	if dx == 0 && dy == 0 {
		return 0, 0, false
	}
	// 时间积分：无基准（重登/进场景后首包）按 1 秒计；挂机卡顿后封顶 2 秒，
	// 避免一次大 dt 把角色瞬移出十几格。
	ms := dt.Milliseconds()
	if ms <= 0 {
		ms = 1000
	}
	if ms > 2000 {
		ms = 2000
	}
	if speed01 <= 0 {
		speed01 = MoveSpeedHundredths()
	}
	length := speed01 * int32(ms) / 100000 // 格
	if length < 1 {
		length = 1
	}
	if limitByPath && length > int32(n) {
		length = int32(n) // 地面：一包最多覆盖 n 步路径
	}
	// 净方向归一化：主轴吃满 length，副轴按比例，斜向不额外多走。
	if ax, ay := absI32(dx), absI32(dy); ax >= ay {
		sx = signI32(dx) * length
		sy = signI32(dy) * (length * ay / ax)
	} else {
		sy = signI32(dy) * length
		sx = signI32(dx) * (length * ax / ay)
	}
	return sx, sy, true
}

// absI32 / signI32 是 37 位移归一化的最小辅助。
// moveSpeedHundredthsDefault 是玩家走路速度，单位 0.01 格/秒：600 = 6 格/秒。
// 真机实测反推（走 25 格共 4 包），与 applyMovePath 的积分口径同源。
const moveSpeedHundredthsDefault int32 = 600

// MoveSpeedHundredths 返回玩家走路速度，单位 0.01 格/秒（默认 600 = 6 格/秒）。
// 可用 FS2_MOVE_SPEED 覆盖，与 applyMovePath 的移动模型保持同一口径。
//
// 为什么飞行也要读它：客户端 do_flight 把 786 的 speed **直接**写进
// fchar+0x334（= get_fly_speed()），与 get_run_speed()（fchar+0x328）同一单位���
// （C++ 0xA4DAFD `fild [speed]` → 0xA4DB03 `fstp [fchar+0x334]`）。
// 所以「飞行速度 220%」的正确换算就是 walkSpeed × 220%，不能另设基数。
func MoveSpeedHundredths() int32 {
	v := envI32("FS2_MOVE_SPEED", moveSpeedHundredthsDefault)
	if v < 100 {
		v = 100
	}
	return v
}

func absI32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func signI32(v int32) int32 {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

// HandleMove 处理 37/498。
// 37：客户端寻路方向序列 → 按 FS2_MOVE_STEP 缩放推算坐标并落盘（重登录还原用）。
// 498：点地面，客户端上报绝对 x/y → 直接落库 + 回 494（权威坐标）。
func (s *Server) HandleMove(sess *session, payload []byte, reply bool) {
	dump := os.Getenv("FS2_DUMP_MOVE") != ""
	if dump {
		log.Printf("DUMP_MOVE reply=%v len=%d payload=%x", reply, len(payload), payload)
	}
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State

	// 注意：291 lock=1 只禁止玩家**手动点击地面**（客户端 is_following() 拦输入），
	// 不拦服务端位置上报。被 494 驱动的跟随队员，客户端 goto_dest 仍会正常发 37；
	// 服务端必须接收并落库/广播，否则队长屏幕上队员原地不动、30 不同步、341 蓝点也不动。
	// 因此这里**不**按队伍状态拦截移动包：跟随位置同样走 37 上报，服务端需权威坐标。
	if !reply {
		oldX, oldY := st.PosX, st.PosY
		// 时间积分基准：相邻 37 包的到达间隔（见 applyMovePath）。停止/转向包也
		// 更新时间基准，否则停下后重新起步的第一包会按大 dt 一次跳很远。
		now := time.Now()
		var dt time.Duration
		if !sess.lastMoveAt.IsZero() {
			dt = now.Sub(sess.lastMoveAt)
		}
		sess.lastMoveAt = now
		// 【飞行中一律不按 37 积分】—— 真机 2026-12-07 12:14 飞行卡死的根因。
		//
		// 飞行位移完全由客户端 fs.fmoveaction 用 get_fly_speed() 自主完成，
		// 客户端一边飞一边发的 37 只是**稀疏的方向采样**：日志实测同一段飞行里
		// dt=1.55s 一次跳 21 格、下一包又倒退 10 格（474,162 -> 464,162）。
		// 用这些采样按速度积分，服务端算出的位置必然大幅抖动；
		// 而这个抖出来的坐标会被 793/784 当作落地坐标下行，
		// 客户端 do_landing 的 char.force_to(x,y) 把角色硬拉到不可走格
		//（或直接卡在寻路中间点上），表现就是"飞行后卡在一个坐标无法移动"。
		//
		// 正确口径：飞行中 st.PosX/PosY 只由 498 绝对坐标上报（下方 ⓪ 分支）
		// 维护；37 在飞行期间只用来刷新 sess.lastMoveAt（落地后走速积分的基准），
		// 不产生任何位移。落地（793/789 清 FlySpeed）后 37 恢复正常积分。
		if st.FlySpeed > 0 {
			return
		}
		speed01 := MoveSpeedHundredths()
		limitByPath := true
		sx, sy, ok := applyMovePath(payload, dt, speed01, limitByPath)
		if ok {
			st.PosX += sx
			st.PosY += sy
			// 格坐标保护（0 是合法边界值）
			if st.PosX < 0 {
				st.PosX = 0
			}
			if st.PosY < 0 {
				st.PosY = 0
			}
			if st.PosX >= 1000 {
				st.PosX = 999
			}
			if st.PosY >= 1000 {
				st.PosY = 999
			}
			if dump {
				log.Printf("MOVE_CALC uid=%d (%d,%d) -> (%d,%d) d=(%d,%d) net=(%d,%d)",
					st.UID, oldX, oldY, st.PosX, st.PosY, st.PosX-oldX, st.PosY-oldY, sx, sy)
			}
			s.saveCoord(st, "move_path")
			s.sceneOnMove(st)
			// 序章 travel 到达判定（37 积分落点；与 EscortAfterMove 同样挂移动钩子）。
			s.NewbieOnMove(st, sess)
			// 主线 travel 到达判定（jq_newM* 走到配置坐标后自动推进 step）。
			s.QuestOnMove(sess, st)
			s.EscortAfterMove(st, sess, oldX, oldY)
			if s.ShajieStageMove != nil {
				s.ShajieStageMove(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			// 队伍成员快照同点回写（S0-5）：341 位置广播/队伍面板读的是 TeamMember
			if s.Teams != nil {
				s.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			// 移动落点后主动推 341：只改快照不发包，队友客户端的小地图蓝点不会动。
			if s.TeamPosPush != nil {
				s.TeamPosPush(st.UID)
			}
			// 踩上传送阵则自动传送（客户端只在点小地图/寻路经过时判定，
			// 自己走到阵上站着不会触发 —— 真机 2026-12-07 药店进不去）。
			s.maybeAutoTransport(st, sess)
			// 队长落点后驱动未暂离队员跟随（发 494，客户端自动寻路）。
			s.driveFollowers(st)
		}
		return
	}

	// pid=498：rpc_server_goto_position，客户端**只发一个 int32**。
	//
	// 【历史 bug（A19）】此前误按 [i32 x][i32 y] 两个 int32 读，第二个越界得 0，
	// 于是 st.PosY 被写成 0 —— 玩家坐标被写坏。本玩法的坐标判定（就近匹配 + 容差）
	// 直接依赖坐标，不修则判定必然误判。
	//
	// 【实参的真实语义】客户端两类调用点：
	//   - game/scene/transport.lua:205/226/260 → point.index，是**跨场景传送表的
	//     1-based 索引**（ipairs，见 scene_transport.go）；
	//   - game/panel/team/return_team_panel.lua:68/77 与 game/other/addition_func.lua:1879
	//     → **玩家 uid**（跟随队长 / 跟随玩家）。
	//
	// 【分派顺序】先客户端定时坐标上报（魔术区间 10 亿级，见 ⓪ 分支），
	// 再玩家 uid（uid 数量级远大于传送表的 56，天然不撞车），再传送表索引；
	// 都不中则保守回退 —— 回 494 带自己当前坐标，客户端原地不动。
	// 除 ⓪ 上报分支外，其余分支都不把该值直写 st.PosX/st.PosY。
	if len(payload) < 8 {
		s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
		return
	}
	target := readI32(payload, 4)

	// 诊断探针（临时）：客户端在 enter_fight / 战斗定时器里上报 2000000001/2，
	// 用来确认战斗期间 498 通道是否可用。确认后删除本段。
	if target == 2000000001 || target == 2000000002 {
		has := sess.getBattle() != nil
		active, finishing := false, false
		if has {
			active, finishing = sess.getBattle().Active, sess.getBattle().Finishing
		}
		log.Printf("PROBE498 uid=%d target=%d battle=%v active=%v finishing=%v", st.UID, target, has, active, finishing)
		return
	}

	// ⓪-a 客户端战斗全灭确认：客户端检测到敌方全部死亡后主动上报固定值
	// 2,000,000,000（见 scene/scene.lua），请求立即收场。服务端再校验一次
	// 全灭，防止误报；收场等待中收到则直接结束等待，尚未收场则用短延迟收场。
	if target == 2000000000 {
		if fs := sess.getBattle(); fs != nil {
			if fs.Finishing {
				fs.finishConfirmOnce.Do(func() {
					if fs.FinishConfirm != nil {
						close(fs.FinishConfirm)
					}
					log.Printf("fight: uid=%d 客户端确认全灭，提前结束收场等待", st.UID)
				})
			} else if fs.Active && fs.aliveMustKillEnemies() == 0 {
				fs.FinishDelay = 1500 * time.Millisecond
				log.Printf("fight: uid=%d 客户端确认全灭，立即收场", st.UID)
				s.FinishFight(fs, sess, true)
			}
		}
		return
	}

	// ⓪ 客户端定时坐标上报：10 亿 + x*10000 + y（见客户端 scene/scene.lua）。
	// 37 移动包不带绝对坐标，服务端按方向/时间积分必然漂移；客户端在副本场景
	// 2202 每 0.5 秒主动上报一次真实格坐标，用于把推算值校正回权威值。
	// 该区间远高于玩家 uid（10 万级）与传送表索引（<100），不会冲突。
	// 不回 494：否则客户端每秒触发一次 rpc_client_goto_position 寻路动画。
	if target >= 1000000000 {
		v := int64(target) - 1000000000
		x, y := int32(v/10000), int32(v%10000)
		if x >= 0 && y >= 0 && x < 10000 && y < 10000 && (x != st.PosX || y != st.PosY) {
			oldX, oldY := st.PosX, st.PosY
			st.PosX, st.PosY = x, y
			// 只在开启移动调试或校正幅度较大（>3 格，说明推算已漂移）时打印，避免刷屏。
			if dump || absI32(x-oldX) > 3 || absI32(y-oldY) > 3 {
				log.Printf("POS_REPORT uid=%d (%d,%d) -> (%d,%d)", st.UID, oldX, oldY, x, y)
			}
			// 坐标上报可达数包/秒，落盘按 2 秒节流，避免逐包写玩家 JSON。
			if s.posPersistDue(st.UID, 2*time.Second) {
				s.saveCoord(st, "pos_report")
			}
			s.sceneOnMove(st)
			// 序章 travel 到达判定（498 客户端坐标上报点，每 0.5s 校正）。
			s.NewbieOnMove(st, sess)
			// 主线 travel 到达判定（同一落点口径）。
			s.QuestOnMove(sess, st)
			s.EscortAfterMove(st, sess, oldX, oldY)
			if s.ShajieStageMove != nil {
				s.ShajieStageMove(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			if s.Teams != nil {
				s.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
			}
			// 同上：站着也可能正踩在传送阵上（客户端不会自己检测）。
			s.maybeAutoTransport(st, sess)
		}
		return
	}

	// ① 跟随语义：目标是某个在线玩家 → 回 494 带对方的场景与坐标。
	if target >= 0 {
		if other := s.PlayerOf(uint32(target)); other != nil {
			log.Printf("goto: uid=%d 跟随 uid=%d -> scene=%d pos=(%d,%d)",
				st.UID, target, other.SceneID, other.PosX, other.PosY)
			s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), other.SceneID, other.PosX, other.PosY))
			return
		}
	}

	// ② 跨场景传送语义：目标是传送表的 1-based 索引 → **真正把玩家传送过去**。
	//
	// 【历史 bug（真机 2026-12-07 12:14 飞行卡死）】这里原来只回 494 带 dest 坐标、
	// 不切场景。客户端 goto_dest 收到异场景坐标后会再走一遍 search_path，而
	// search_path 的第一站又是**当前场景的传送点**，于是 hero 在传送点原地打转：
	// 表现就是"飞行路过传送阵后卡住不动"（客户端反复 498→494，坐标不再前进）。
	//
	// 正确做法：走 ReenterSceneFor（28 进图全序列；飞行中会先下发 784 落地再重建
	// 场景，见 login.go reenterSceneMsg.Apply）。客户端落地后 on_fly_end 会触发
	// on_hero_enter_scene，goto_dest 在新场景里继续走向最终目的地。
	if e, ok := s.SceneTransport.ByIndex(target); ok {
		// 【飞行中屏蔽传送节点】—— 用户需求 + 真机卡死根因（2026-12-07）。
		//
		// 客户端 context2.lua 的 get_dest 判定是
		//     if dx*dx + dy*dy < 36 then  return dest_pos  end   -- 6 格半径
		// 并**不判断是否在飞行**。于是飞过传送点 6 格内就会被自动判定"踏入"，
		// 客户端发 498 请求传送，飞行轨迹被生生打断；落地坐标又被 784 拉到
		// 积分的抖动值上，最终卡在传送点原地（12:14 卡在 (474,162) 即此）。
		//
		// 处理：飞行中一律拒绝，只回 494 带自己当前坐标（客户端原地不动、
		// 继续飞）。落地后（793/789 清 FlySpeed）再走正常传送。
		if s.isFlying(st.UID) {
			log.Printf("transport: uid=%d 飞行中拒绝传送 index=%d（落地后再试）", st.UID, target)
			s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
			return
		}
		// 目标场景落地后先锁存，避免落点正好压在本场景出口传送阵的 6 格触发圈里
		// 被立刻弹回（真机 2026-12-07 13:03：进药店 2 秒就被弹回主城）。
		s.markTransportLanding(st.UID, e.DestScene)
		if s.ReenterSceneFor(st.UID, e.DestScene, e.DestX, e.DestY) {
			log.Printf("transport: uid=%d 传送阵 index=%d (%d,%d,%d) -> scene=%d pos=(%d,%d)",
				st.UID, target, e.StartScene, e.StartX, e.StartY, e.DestScene, e.DestX, e.DestY)
			return
		}
		// 投递失败（actor 已关闭 / In 队列满）才退回只回 494，至少不让客户端干等。
		log.Printf("transport: uid=%d 传送阵 index=%d 投递失败，退回 494", st.UID, target)
		s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), e.DestScene, e.DestX, e.DestY))
		return
	}

	// ③ 不可识别：保守回退，回自己当前坐标（客户端原地不动）。
	// 这条以前**没有任何日志**，真机排障时完全看不见线索（2026-12-07 卡死
	// 排查就因为这里静默而多绕了几轮）。现在补一条，方便定位客户端发来的怪 target。
	log.Printf("goto: uid=%d 无法识别的 target=%d（非玩家/非传送 index），回 494 原地",
		st.UID, target)
	s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
}

// isFlying 判断玩家此刻是否处于飞行状态。
//
// 双判据（任一成立即视为飞行中）：
//   - st.FlySpeed > 0：786 下发时写入、793/789 清零，是最直接的"客户端正在飞"信号；
//   - Teams.IsFlying(uid)：起飞时置位、落地/下线清除，跨组件共享的同义状态。
//
// 两个都查是有意为之：FlySpeed 只活在一次飞行内（切场景也会被清零），
// 而 Teams 标记能覆盖"起飞后 actor 尚未处理落地消息"的窗口。
func (s *Server) isFlying(uid uint32) bool {
	if s == nil {
		return false
	}
	// 先查档案表（生产路径：Players 里一定有条目）。
	if st := s.PlayerOf(uid); st != nil && st.FlySpeed > 0 {
		return true
	}
	if s.Teams != nil {
		return s.Teams.IsFlying(uid)
	}
	return false
}

// isFlyingState 直接按给定的 State 判定飞行（优先用调用方手里那份，
// 避免依赖 Players 表里一定登记过——测试与"建号后未 SetPlayer"的窗口都依赖这点）。
func (s *Server) isFlyingState(st *PlayerState) bool {
	if st != nil && st.FlySpeed > 0 {
		return true
	}
	if s != nil && s.Teams != nil && st != nil {
		return s.Teams.IsFlying(st.UID)
	}
	return false
}

// sceneOnMove 把玩家最新格坐标同步进场景并广播给同场景其他人（S0-8）。
// HandleMove 是"移动落点"的权威点（37 路径推算 / 498 点地面）；此前只改
// st.PosX/PosY 落盘，从不通知 Scene，导致别人看不到你移动。
// 场景不存在（未登录/未 JoinScene）时静默忽略。
func (s *Server) sceneOnMove(st *PlayerState) {
	if s == nil || st == nil || s.World == nil {
		return
	}
	sc := s.World.SceneOf(st.UID)
	if sc == nil {
		return
	}
	sc.OnMove(st.UID, float32(st.PosX), float32(st.PosY))
}

// itoaI32 简单 int32 -> 十进制字符串（避免 strconv 导入冲突）。
func itoaI32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// BuildStoryStart 构造 pid=481 rpc_client_start_story：
//
//	[u32 pid=481][str story_id][str selfid][i32 story_args.id]
//
// story_id 客户端必须存在对应的 data/story/<story_id>.lua 脚本；
// selfid 传 uid 字符串（客户端 story_runner 用它定位玩家角色外观）。
func BuildStoryStart(storyID string, selfID string, argsID int32) []byte {
	p := u32LE(481)
	p = append(p, strLE(storyID)...)
	p = append(p, strLE(selfID)...)
	p = append(p, i32LE(argsID)...)
	return p
}
