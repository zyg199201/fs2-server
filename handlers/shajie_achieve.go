package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/shajie_achieve.go —— 杀劫副本成就与 stats（P4）。
//
// 权威源：客户端 info_achievement.lua.dec / info_statics.lua.dec（条目字段）与
// achieve.lua.dec（516/517/520/522 的消费口径）；判定口径见
// embed/data/shajie_achievement_data.json 的 trigger / difficulties / count /
// window_sec / unit 字段。
//
// 数据驱动纪律：Go 侧只按 trigger 分派，**不写死副本名、任务 id 与成就 id**。
//
// 协议（rpc.cfg 实测）：
//   - 516 rpc_client_achieve_finish  arg_count=2 → wire 1 值：achievestats_t
//     {achieve: achieve_t{event,finishtime}, stats: [stats_t{event,value}]}
//   - 517 rpc_client_achieve_get     arg_count=4 → wire 3 值：uid / point / achievedata_t
//     {version, type, stats[], achieve[]}
//   - 520 rpc_client_achieve_progress arg_count=2 → wire 1 值：[progress_t{type,finish_cnt}]
//   - 522 rpc_client_update_stats    arg_count=2 → wire 1 值：[stats_info_t{event,statslimit}]
//   - 523 rpc_server_achieve_get     arg_count=4 → wire 3 值：version / type / id（C2S）
//   - 525 rpc_server_achieve_progress arg_count=1 → wire 0 值（C2S）
//
// 客户端没有成就进度上报 C2S（achieve.lua.dec 只有 rpc_client_*），所以达成判定
// 全部由服务端在副本流程里做，写进 PlayerState 后推 516；登录与 523/525 补发 517/520。

const (
	fnClientAchieveFinish   = "rpc_client_achieve_finish"
	fnClientAchieveGet      = "rpc_client_achieve_get"
	fnClientAchieveProgress = "rpc_client_achieve_progress"
	fnClientUpdateStats     = "rpc_client_update_stats"
	fnServerAchieveGet      = "rpc_server_achieve_get"
	fnServerAchieveProgress = "rpc_server_achieve_progress"
)

// achieveDataVersion 是 517/523 的版本号口径：服务端成就数据每次变更 +1。
// 客户端把它记进 adata.versions[type]，下次请求带回来；本实现不区分版本，
// 任何版本都回全量（数据量是十量级，不做增量）。
const achieveDataVersion int32 = 1

// achieveState 读玩家存档里的成就表（nil 时返回空表，调用方按需写回）。
func achieveState(a *fs2server.PlayerActor) (map[int32]int32, map[int32]int64) {
	if a == nil || a.State == nil {
		return nil, nil
	}
	st := a.State
	if st.AchieveStats == nil {
		st.AchieveStats = map[int32]int32{}
	}
	if st.AchieveDone == nil {
		st.AchieveDone = map[int32]int64{}
	}
	return st.AchieveStats, st.AchieveDone
}

// grantAchievement 记一条成就达成并推 516。
//
// add 是本次给 stats 加的值：完成类（copy_clear）传 1 累加通关次数；特殊类传 1
// 作达成标记。已达成过的成就不重复推 516（客户端会重新弹「获得成就」面板），
// 但完成类的 stats 仍按次数累加。
func (f *ShajieFlow) grantAchievement(uid uint32, a fs2server.ShajieAchievement, add int32) {
	f.grantAchievementStat(uid, a, a.Stats, add)
}

// grantAchievementStat 按指定 stats id 记一条成就并推 516。
// 双统计数据（31036 的称赞/嘲讽）用它分别累加。
func (f *ShajieFlow) grantAchievementStat(uid uint32, a fs2server.ShajieAchievement, statID int32, add int32) {
	actor := f.actorOf(uid)
	if actor == nil || actor.State == nil || statID <= 0 {
		return
	}
	stats, done := achieveState(actor)
	stats[statID] += add
	if _, ok := done[a.ID]; ok {
		f.persistState(uid)
		return
	}
	now := f.clock().Unix()
	done[a.ID] = now
	f.persistState(uid)
	f.sendAchieveFinishStat(uid, a, statID, stats[statID], now)
	log.Printf("shajie_achieve: 成就达成 uid=%d id=%d stats=%d value=%d name=%q",
		uid, a.ID, statID, stats[statID], a.Name)
}

// sendAchieveFinish 发 516：achievestats_t（achieve 单条 + stats 数组）。
func (f *ShajieFlow) sendAchieveFinish(uid uint32, a fs2server.ShajieAchievement, value int32, finishUnix int64) {
	f.sendAchieveFinishStat(uid, a, a.Stats, value, finishUnix)
}

// sendAchieveFinishStat 按指定 stats id 发 516。
func (f *ShajieFlow) sendAchieveFinishStat(uid uint32, a fs2server.ShajieAchievement, statID int32, value int32, finishUnix int64) {
	if f == nil || f.Cfg == nil {
		return
	}
	actor := f.actorOf(uid)
	if actor == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientAchieveFinish)
	if fi == nil {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnClientAchieveFinish)
		return
	}
	data := map[string]interface{}{
		"achieve": map[string]interface{}{"event": a.ID, "finishtime": int32(finishUnix)},
		"stats": []interface{}{
			map[string]interface{}{"event": statID, "value": value},
		},
	}
	if err := Send(actor, f.Cfg, fi.ID, []interface{}{data}); err != nil {
		log.Printf("shajie_achieve: 516 发送失败 uid=%d id=%d: %v", uid, a.ID, err)
	}
}

// judgeCopyAchievements 整链完成时判定整链类成就（copy_clear / dogs_avoided /
// craft_kills / drive_same_second / drive_all_within）。中途退本不判：这些成就
// 都要求「在午门法场中」完成，整链走完才有意义。
func (f *ShajieFlow) judgeCopyAchievements(uid uint32, copyName, difficulty string) {
	if f == nil || f.Achievements == nil {
		return
	}
	cp := f.Achievements.Copy(copyName)
	if cp == nil {
		return
	}
	actor := f.actorOf(uid)
	if actor == nil || actor.State == nil {
		return
	}
	st := actor.State
	for _, a := range cp.All() {
		if !a.AllowsDifficulty(difficulty) {
			continue
		}
		switch a.Trigger {
		case fs2server.ShajieAchievePearlRating:
			// 挖满 3 颗 → 称赞；1~2 颗 → 嘲讽；0 颗不判定。
			if st.ShajiePearlCount >= 3 {
				f.grantAchievementStat(uid, a, a.Stats, 1)
			} else if st.ShajiePearlCount >= 1 {
				f.grantAchievementStat(uid, a, a.Stats2, 1)
			}
			continue
		case fs2server.ShajieAchieveFirstKillMythic:
			// 组队口径：只要首杀记录属于本队，每个队员都发「服务器首杀」。
			if f.claimTeamFirstBlood(copyName, difficulty, uid) {
				f.grantAchievementStat(uid, a, a.Stats, 1)
			}
			continue
		}
		if f.copyAchievementMet(a, st, copyName) {
			f.grantAchievement(uid, a, 1)
		}
	}
}

// judgeLeaveAchievements 中途退本时只判定「本局累计类」成就（31036）。
// 完整通关类成就必须整链完成才判。
func (f *ShajieFlow) judgeLeaveAchievements(uid uint32, copyName, difficulty string) {
	if f == nil || f.Achievements == nil {
		return
	}
	cp := f.Achievements.Copy(copyName)
	if cp == nil {
		return
	}
	a2 := f.actorOf(uid)
	if a2 == nil || a2.State == nil {
		return
	}
	st := a2.State
	if st.ShajiePearlCount <= 0 {
		return
	}
	for _, a := range cp.All() {
		if a.Trigger != fs2server.ShajieAchievePearlRating || !a.AllowsDifficulty(difficulty) {
			continue
		}
		if st.ShajiePearlCount >= 3 {
			f.grantAchievementStat(uid, a, a.Stats, 1)
		} else {
			f.grantAchievementStat(uid, a, a.Stats2, 1)
		}
	}
}

// judgeNodeAchievements 在节点完成时判定节点级成就（拾贝限时 / 连根拔起无修复）。
func (f *ShajieFlow) judgeNodeAchievements(uid uint32, node fs2server.ShajieFlowNode, copyName, difficulty string) {
	if f == nil || f.Achievements == nil {
		return
	}
	cp := f.Achievements.Copy(copyName)
	if cp == nil {
		return
	}
	a2 := f.actorOf(uid)
	if a2 == nil || a2.State == nil {
		return
	}
	st := a2.State
	for _, a := range cp.All() {
		if !a.AllowsDifficulty(difficulty) {
			continue
		}
		switch a.Trigger {
		case fs2server.ShajieAchievePearlSpeed:
			if node.SpeedCheck != nil && st.ShajiePearlFast {
				f.grantAchievement(uid, a, 1)
			}
		case fs2server.ShajieAchieveBudNoRepair:
			if node.ItemUse != nil && len(node.ItemUse.Repairers) > 0 && !st.ShajieBudRepaired {
				f.grantAchievement(uid, a, 1)
			}
		}
	}
}

// copyAchievementMet 按 trigger 判定一条整链类成就是否达成。
func (f *ShajieFlow) copyAchievementMet(a fs2server.ShajieAchievement, st *fs2server.PlayerState, copyName string) bool {
	switch a.Trigger {
	case fs2server.ShajieAchieveCopyClear:
		return true // 整链完成即达成（难度门槛已由 AllowsDifficulty 过滤）
	case fs2server.ShajieAchieveDogsAvoided:
		return !st.ShajieDogSpotted
	case fs2server.ShajieAchieveCraftKills:
		return st.ShajieCraftKills >= a.Count
	case fs2server.ShajieAchieveDriveSameSecond:
		return maxSameSecond(st.ShajieDriveTimes) >= int(a.Count)
	case fs2server.ShajieAchieveDriveAllWithin:
		need := f.driveEntityCount(copyName)
		if need <= 0 || len(st.ShajieDriveTimes) < need {
			return false
		}
		lo, hi := st.ShajieDriveTimes[0], st.ShajieDriveTimes[0]
		for _, t := range st.ShajieDriveTimes {
			if t < lo {
				lo = t
			}
			if t > hi {
				hi = t
			}
		}
		return hi-lo <= int64(a.WindowSec)
	}
	return false
}

// maxSameSecond 统计同一 unix 秒内出现的最大次数（31028「同一秒赶走 3 个不同官兵」）。
// 每名官兵只会被赶走一次，所以同一秒的条数就是不同官兵数。
func maxSameSecond(times []int64) int {
	if len(times) == 0 {
		return 0
	}
	count := map[int64]int{}
	best := 0
	for _, t := range times {
		count[t]++
		if count[t] > best {
			best = count[t]
		}
	}
	return best
}

// driveEntityCount 数该副本全部节点里 action=drive 的实体数（31029「赶走所有官兵」的分母）。
// 数据驱动：按 action 统计，不写死任务 id。
func (f *ShajieFlow) driveEntityCount(copyName string) int {
	if f == nil || f.Flow == nil {
		return 0
	}
	cp := f.Flow.Copy(copyName)
	if cp == nil {
		return 0
	}
	n := 0
	for _, node := range cp.Nodes {
		for _, e := range node.Entities {
			if e.Action == fs2server.ShajieEntityDrive {
				n++
			}
		}
	}
	return n
}

// judgeFightAchievements BOSS 战结束时判定战斗内成就（31030 同回合死亡 /
// 31031 未变身死亡 / 31032 敌方全灭后保护单位死亡）。胜负都判：31032 出现在
// 判负局（殿下死亡即判负）。
func (f *ShajieFlow) judgeFightAchievements(uid uint32, copyName, difficulty string, r fs2server.FightResult) {
	if f == nil || f.Achievements == nil {
		return
	}
	cp := f.Achievements.Copy(copyName)
	if cp == nil {
		return
	}
	for _, a := range cp.All() {
		if !a.AllowsDifficulty(difficulty) {
			continue
		}
		if fightAchievementMet(a, r) {
			f.grantAchievement(uid, a, 1)
		}
	}
}

// fightAchievementMet 按 trigger 判定一条战斗内成就是否达成。
func fightAchievementMet(a fs2server.ShajieAchievement, r fs2server.FightResult) bool {
	switch a.Trigger {
	case fs2server.ShajieAchieveUnitsSameTurnDeath:
		// 同名单位 count 个在同一回合死亡：按 DeathTurn 分组取最大个数。
		turns := map[int32]int{}
		for _, e := range r.Enemies {
			if e.Name != a.Unit || !e.Dead || e.DeathTurn <= 0 {
				continue
			}
			turns[e.DeathTurn]++
		}
		for _, n := range turns {
			if n >= int(a.Count) {
				return true
			}
		}
		return false
	case fs2server.ShajieAchieveUnitDeathNoTransform:
		for _, e := range r.Enemies {
			if e.Name == a.Unit && e.Dead && !e.Transformed {
				return true
			}
		}
		return false
	case fs2server.ShajieAchieveProtectedDeadAfterClear:
		// 敌方（可击杀单位）全灭后保护单位死亡——被玩家误杀。
		hasProtected, protectedAllDead, enemiesAllDead := false, true, true
		for _, e := range r.Enemies {
			if e.Protected {
				hasProtected = true
				if !e.Dead {
					protectedAllDead = false
				}
				continue
			}
			if !e.Dead {
				enemiesAllDead = false
			}
		}
		return hasProtected && protectedAllDead && enemiesAllDead
	case fs2server.ShajieAchieveQihunAllAlive:
		// 指定器魂全部存活（只在胜利局判定）。
		if !r.Win {
			return false
		}
		for _, name := range a.Units {
			alive := false
			for _, e := range r.Enemies {
				if e.Name == name {
					alive = !e.Dead
					break
				}
			}
			if !alive {
				return false
			}
		}
		return true
	}
	return false
}

// SendShajieAchievements 登录补发：517 全量（按顶层分类过滤）+ 522 statslimit。
// typ 为空 = 按分类逐个发（客户端按 type 记 versions[type]，一个分类一帧）；
// 523 请求时客户端传的是顶层分类名（如「杀劫」），按它过滤。
func (f *ShajieFlow) SendShajieAchievements(uid uint32, typ string) {
	if f == nil || f.Cfg == nil || f.Achievements == nil {
		return
	}
	if typ != "" {
		f.sendAchievementData(uid, typ)
		return
	}
	for _, cat := range f.Achievements.Categories() {
		f.sendAchievementData(uid, cat)
	}
}

// sendAchievementData 发一帧 517（指定分类）+ 522 statslimit。
func (f *ShajieFlow) sendAchievementData(uid uint32, typ string) {
	actor := f.actorOf(uid)
	if actor == nil || actor.State == nil {
		return
	}
	stats, done := achieveState(actor)
	fi := f.Cfg.ByName(fnClientAchieveGet)
	if fi == nil {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnClientAchieveGet)
		return
	}
	statsRows := []interface{}{}
	achieveRows := []interface{}{}
	point := int32(0)
	limitRows := []interface{}{}
	for _, cp := range f.Achievements.Copies {
		if cp == nil {
			continue
		}
		for _, a := range cp.Achievements {
			if typ != "" && a.Category != typ && a.Type != typ {
				continue
			}
			statsRows = append(statsRows, map[string]interface{}{
				"event": a.Stats, "value": stats[a.Stats],
			})
			limitRows = append(limitRows, map[string]interface{}{
				"event": a.Stats, "statslimit": a.StatsLimit,
			})
			if a.Stats2 > 0 {
				statsRows = append(statsRows, map[string]interface{}{
					"event": a.Stats2, "value": stats[a.Stats2],
				})
				limitRows = append(limitRows, map[string]interface{}{
					"event": a.Stats2, "statslimit": a.StatsLimit2,
				})
			}
			if t, ok := done[a.ID]; ok {
				achieveRows = append(achieveRows, map[string]interface{}{
					"event": a.ID, "finishtime": int32(t),
				})
				point += a.Point
			}
		}
	}
	arg := map[string]interface{}{
		"version": achieveDataVersion,
		"type":    typ,
		"stats":   statsRows,
		"achieve": achieveRows,
	}
	if err := Send(actor, f.Cfg, fi.ID, []interface{}{int32(uid), point, arg}); err != nil {
		log.Printf("shajie_achieve: 517 发送失败 uid=%d type=%q: %v", uid, typ, err)
	}
	f.sendUpdateStats(uid, limitRows)
}

// sendUpdateStats 发 522：客户端按 event 覆盖 info.statslimit。
func (f *ShajieFlow) sendUpdateStats(uid uint32, rows []interface{}) {
	actor := f.actorOf(uid)
	if actor == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientUpdateStats)
	if fi == nil {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnClientUpdateStats)
		return
	}
	if err := Send(actor, f.Cfg, fi.ID, []interface{}{rows}); err != nil {
		log.Printf("shajie_achieve: 522 发送失败 uid=%d: %v", uid, err)
	}
}

// SendShajieAchieveProgress 发 520：各分类的达成数（客户端进度面板）。
func (f *ShajieFlow) SendShajieAchieveProgress(uid uint32) {
	if f == nil || f.Cfg == nil || f.Achievements == nil {
		return
	}
	actor := f.actorOf(uid)
	if actor == nil || actor.State == nil {
		return
	}
	_, done := achieveState(actor)
	total := map[string]int{}
	finished := map[string]int{}
	for _, cp := range f.Achievements.Copies {
		if cp == nil {
			continue
		}
		for _, a := range cp.Achievements {
			total[a.Category]++
			if _, ok := done[a.ID]; ok {
				finished[a.Category]++
			}
		}
	}
	rows := []interface{}{}
	for cat := range total {
		rows = append(rows, map[string]interface{}{"type": cat, "finish_cnt": int32(finished[cat])})
	}
	fi := f.Cfg.ByName(fnClientAchieveProgress)
	if fi == nil {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnClientAchieveProgress)
		return
	}
	if err := Send(actor, f.Cfg, fi.ID, []interface{}{rows}); err != nil {
		log.Printf("shajie_achieve: 520 发送失败 uid=%d: %v", uid, err)
	}
}

// ShajieAchieveGet 处理 523 rpc_server_achieve_get：wire 3 值 [version, type, id]。
// 回 517 全量（不区分版本，见 achieveDataVersion）。
type ShajieAchieveGet struct {
	Flow *ShajieFlow
}

func (h ShajieAchieveGet) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Flow == nil || a == nil {
		return
	}
	typ, _ := argString(args, 1)
	h.Flow.SendShajieAchievements(a.UID, typ)
}

// ShajieAchieveProgress 处理 525 rpc_server_achieve_progress：wire 0 值，回 520。
type ShajieAchieveProgress struct {
	Flow *ShajieFlow
}

func (h ShajieAchieveProgress) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Flow == nil || a == nil {
		return
	}
	_ = args
	h.Flow.SendShajieAchieveProgress(a.UID)
}

// RegisterShajieAchieveHandlers 注册成就的 C2S（523 拉全量 / 525 拉进度）。
func RegisterShajieAchieveHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, flow *ShajieFlow) {
	if dispatch == nil || cfg == nil || flow == nil {
		return
	}
	if fi := cfg.ByName(fnServerAchieveGet); fi != nil {
		dispatch[fi.ID] = ShajieAchieveGet{Flow: flow}
	} else {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnServerAchieveGet)
	}
	if fi := cfg.ByName(fnServerAchieveProgress); fi != nil {
		dispatch[fi.ID] = ShajieAchieveProgress{Flow: flow}
	} else {
		log.Printf("shajie_achieve: rpc.cfg 缺 %s", fnServerAchieveProgress)
	}
}
