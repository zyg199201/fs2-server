package handlers

// shajie_flow_start.go —— 开局/Boss 战流程与任务重发（由 shajie_flow.go 拆分，仅文件组织调整，语义不变）。

import (
	zhenfacfg "fs2server/internal/zhenfa"
	"log"
	"time"

	"fs2server"
)

// StartBossFight 副本内点击 BOSS NPC 的开战入口（Server.ShajieBossFight hook）。
// 只有 NPC 名与当前关卡 Process[step-1].Boss 完全一致才开打，避免乱点小怪
// 进入错误战斗；已在战斗/未进本/非队员都拒绝。
func (f *ShajieFlow) StartBossFight(uid uint32, bossName string) bool {
	if f == nil || f.Data == nil || f.TM == nil || bossName == "" {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return false
	}
	f.mu.Lock()
	name, step := f.active[uid], f.steps[uid]
	f.mu.Unlock()
	cp := f.Data.CopyByName(name)
	if cp == nil {
		return false
	}
	if !cp.HasStep(step) || cp.Process[step-1].Boss != bossName {
		// 兜底：当前任务链已推进到该 BOSS 的 quest、但 steps 还滞后（重登恢复 /
		// 守卫战补齐路径不会累加 steps）。按当前 quest 反推关卡步并回写。
		matched := int32(0)
		if q, ok := f.currentQuest(uid); ok {
			for i := range cp.Process {
				if cp.Process[i].Quest == q.ID && cp.Process[i].Boss == bossName {
					matched = int32(i + 1)
					break
				}
			}
		}
		if matched == 0 {
			return false
		}
		step = matched
		f.mu.Lock()
		if f.steps == nil {
			f.steps = map[uint32]int32{}
		}
		f.steps[uid] = step
		f.mu.Unlock()
	}
	// 【顺序门禁】strict_order 副本（东海）要求当前任务节点就是这个 BOSS 节点。
	// 不能只按 step 判断：东海在章鱼头领（step 2）打完后即可点敖丙（step 3），
	// 若允许会跳过礁石/避水珠/口水怪四个节点。
	if f.Flow != nil {
		if flowCp := f.Flow.Copy(name); flowCp != nil && flowCp.StrictOrder {
			if curNode, _, ok := f.currentNode(uid); !ok ||
				curNode.Kind != fs2server.ShajieNodeBoss || curNode.Quest != cp.Process[step-1].Quest {
				return false
			}
		}
	}
	// 开战前置道具（如 M007 每人至少 1 颗冰晶）：不足拒绝，提示由 BossHint 给。
	if curNode, _, ok := f.currentNode(uid); ok && len(curNode.RequireItems) > 0 {
		if a := f.actorOf(uid); a != nil && a.State != nil {
			for _, r := range curNode.RequireItems {
				if a.State.Items[r.Item] < uint32(r.Amount) {
					return false
				}
			}
		}
	}
	// 当前关卡的 boss quest 是任务链锚点：玩家直接点 BOSS 时把前置节点按权威链
	// 补齐并切到 boss quest（不卡链兜底）；正常流程由阶段引擎逐步推进。
	if f.Quests != nil {
		f.advanceQuestTo(uid, name, cp.Process[step-1].Quest)
	}
	// 触发者排第一，其余按队伍顺序取在场、正常、未战斗的成员。
	uids := f.partyParticipants(uid)
	_, _, diff := f.VM.Selection(team.ID)
	if d := f.currentDifficulty(uid); d != "" {
		diff = d
	}
	copyID := f.VM.CopyID(team.ID)
	participants := make([]int32, 0, len(uids))
	for _, u := range uids {
		participants = append(participants, int32(u))
	}
	if f.StartFight == nil {
		return false
	}
	// 编成优先取阶段流程数据（shajie_flow_data.json 的 fights，按任务 id 索引）；
	// 无配置时回退通用模板（不臆造编成与数值）。
	enemies, ok := fs2server.BuildShajieFightEnemiesForParty(f.Flow, name, cp.Process[step-1].Quest, diff, len(uids))
	if !ok {
		enemies = fs2server.BuildShajieEnemies(name, bossName)
	}
	winMode, phases := fs2server.BuildShajieFightOptions(f.Flow, name, cp.Process[step-1].Quest, diff)
	// 战斗内任务追踪面板模板（649）：与编成同一份 fights 数据，{p}/{k} 由战斗
	// 引擎按实时血量与器魂数替换。无配置 = 不刷面板。
	panelDesc := ""
	if f.Flow != nil {
		if fx, ok := f.Flow.Fight(name, cp.Process[step-1].Quest); ok {
			panelDesc = fx.PanelDesc
		}
	}
	// 逐人解析本次要结算的关卡：优先按各自的当前任务链 quest 反推，
	// 避免队友 steps 滞后（重登/守卫战补齐路径）导致结算成上一关、永远清不完。
	usteps := make(map[uint32]int32, len(uids))
	for _, u := range uids {
		s := step
		if q, ok := f.currentQuest(u); ok {
			for i := range cp.Process {
				if cp.Process[i].Quest == q.ID && cp.Process[i].Boss == bossName {
					s = int32(i + 1)
					break
				}
			}
		}
		usteps[u] = s
		if s > 0 && cp.HasStep(s) && f.Quests != nil {
			f.advanceQuestTo(u, name, cp.Process[s-1].Quest)
		}
	}
	f.mu.Lock()
	if f.bossStep == nil {
		f.bossStep = map[uint32]int32{}
	}
	// 按参战者逐人登记：onFightEnd 是按人调用的，队友也要各自结算经验/精力/任务链
	// （设计方案 §9 A16）。步数以本次解析结果为准，并回写 steps 修正滞后。
	for _, u := range uids {
		s := usteps[u]
		if s <= 0 {
			s = step
		}
		f.bossStep[u] = s
		if f.steps == nil {
			f.steps = map[uint32]int32{}
		}
		f.steps[u] = s
	}
	f.mu.Unlock()
	f.StartFight(uid, participants, enemies, fs2server.FightOpts{CopyID: copyID, Step: step, WinMode: winMode, Phases: phases, PanelDesc: panelDesc,
		ArrowDamage: fs2server.BuildShajieArrowDamage(f.Flow, name, cp.Process[step-1].Quest)})
	log.Printf("shajie_flow: 副本开战 uid=%d boss=%q name=%q step=%d diff=%q members=%d enemies=%d",
		uid, bossName, name, step, diff, len(uids), len(enemies))
	return true
}

// currentDifficulty 读玩家本局难度（进本时记下的；重登恢复后仍在）。
func (f *ShajieFlow) currentDifficulty(uid uint32) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.difficulty[uid]
}

// partyParticipants 取一次副本战斗的参战者：触发者排第一，其余按队伍顺序取
// 在场、正常状态（非暂离）、未在战斗中的成员。BOSS 战与阶段实体战斗共用。
func (f *ShajieFlow) partyParticipants(uid uint32) []uint32 {
	uids := []uint32{uid}
	if f == nil || f.TM == nil {
		return uids
	}
	for _, other := range f.TM.MemberUIDs(uid) {
		if other == uid {
			continue
		}
		ms, ok := f.TM.MemberStateOf(other)
		if !ok || ms != fs2server.TeamMemberNormal {
			continue
		}
		if f.IsInBattle != nil && f.IsInBattle(other) {
			continue
		}
		uids = append(uids, other)
	}
	return uids
}

// broadcastEnterCopy 给全队发 991（wire 1 值：副本中文名）。
func (f *ShajieFlow) broadcastEnterCopy(uids []uint32, name string) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientEnterCopy)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientEnterCopy)
		return
	}
	for _, uid := range uids {
		a := f.TM.World.ByUID(uid)
		if a == nil {
			continue
		}
		if err := Send(a, f.Cfg, fi.ID, []interface{}{name}); err != nil {
			log.Printf("shajie_flow: 991 发送失败 uid=%d: %v", uid, err)
		}
	}
}

// FinishRun 由 Server.onFightEnd 钩子按人调用。结算时机（设计方案 §5.7）：
//   - 只有登记过的 BOSS 战才结算；阶段实体战斗走 FinishStageFight，普通遇敌/斩妖不参与；
//   - 失败（含保护单位死亡）：不结算、不推进、不发 652/654，节点实体保留可无限重试；
//   - 胜利：按 Process[step-1] 发本关经验、累计扣精力并刷新 647、推进任务链与关卡，
//     **不发** 652/654、不发奖励；
//   - 整链完成（主表全部关卡已清）：才发 652（经验合计）/654（pop=1）并把奖励真实
//     入包落盘，同时判定整链类成就（完成次数 / 避开刍狗 / 工匠秒杀 / 赶官兵）。
func (f *ShajieFlow) FinishRun(uid uint32, r fs2server.FightResult) {
	if f == nil || f.Runs == nil || f.Data == nil {
		return
	}
	win, protectedDied := r.Win, r.ProtectedDied
	f.mu.Lock()
	step, isBoss := f.bossStep[uid]
	delete(f.bossStep, uid)
	name, diff := f.active[uid], f.difficulty[uid]
	f.mu.Unlock()
	if !isBoss || name == "" {
		return
	}
	cp := f.Data.CopyByName(name)
	if cp == nil || !cp.HasStep(step) {
		return
	}
	// 战斗内成就（31030 同回合死亡 / 31031 未变身死亡 / 31032 敌方全灭后误杀殿下）
	// 胜负都判：31032 出现在判负局。
	f.judgeFightAchievements(uid, name, diff, r)
	if !win {
		f.Runs.AddDie(uid)
		log.Printf("shajie_flow: BOSS 战失败 uid=%d name=%q step=%d 保护单位死亡=%v（不结算、不推进，可重试）",
			uid, name, step, protectedDied)
		return
	}
	// 开战消耗（如 M007 每人扣 1 颗冰晶）：胜利才扣，失败可保留重试。
	if node, _, ok := f.currentNode(uid); ok {
		if a := f.actorOf(uid); a != nil {
			for _, c := range node.ConsumeItems {
				if c.Item != "" && c.Amount > 0 {
					if err := ConsumeItem(a, f.Cfg, c.Item, uint32(c.Amount)); err != nil {
						log.Printf("shajie_flow: 开战消耗失败 uid=%d item=%s×%d: %v", uid, c.Item, c.Amount, err)
					}
				}
			}
		}
	}
	// 战斗掉落（如章鱼头领掉避水珠）：按人各发一份，失败不发。
	if f.Flow != nil {
		if fight, ok := f.Flow.Fight(name, cp.Process[step-1].Quest); ok {
			if a := f.actorOf(uid); a != nil {
				for _, g := range fight.Drops {
					if g.Item != "" && g.Amount > 0 {
						if err := GrantItem(a, f.Cfg, g.Item, uint32(g.Amount)); err != nil {
							log.Printf("shajie_flow: 战斗掉落失败 uid=%d item=%s×%d: %v", uid, g.Item, g.Amount, err)
						}
					}
				}
			}
		}
	}
	// 逐关经验：Process[step-1].ExpByDifficulty[难度]，无权威配置不发。
	exp := int32(0)
	if cp.HasDifficulty(step, diff) {
		exp = cp.Process[step-1].ExpByDifficulty[diff]
	}
	if exp > 0 && f.GrantExp != nil {
		f.GrantExp(uid, uint32(exp))
	}
	// 宠物同步获得历练经验（出战灵兽；没有出战宠时给第一只）。
	if exp > 0 && f.GrantSummonExp != nil {
		f.GrantSummonExp(uid, uint32(exp))
	}
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		fs2server.AddShajieExpGranted(a.State, exp)
		// 心法声望产出：杀劫副本（蚩尤重生 / 地宫挑战等）每通关 1 关 30 点。
		// 与 ShajieExpGranted 同一处写，随后的 advanceStep → persistState 落盘。
		if gained := fs2server.AddXinfaShengWang(a.State, fs2server.XinfaShengWangPerCopyStep); gained > 0 {
			log.Printf("shajie_flow: 心法声望 +%d uid=%d copy=%q step=%d", gained, uid, name, step)
		}
	}
	// 逐关精力：Process[step-1].Energy 累计扣减并刷新 647。
	f.consumeEnergy(uid, name, cp, step)
	// 推进任务链与关卡（649 刷新在 advanceStep 里）。
	f.finishCurrentQuest(uid)
	f.advanceStep(uid, name, step)
	f.mu.Lock()
	next := f.steps[uid]
	f.mu.Unlock()
	log.Printf("shajie_flow: 关卡结算 uid=%d name=%q step=%d diff=%q exp=%d 剩余关卡=%d",
		uid, name, step, diff, exp, next)
	if next > 0 {
		return
	}
	f.settleCopy(uid, name)
}

// consumeEnergy 累计扣本关精力并刷新 647（remain = total - 已扣）。
func (f *ShajieFlow) consumeEnergy(uid uint32, copyName string, cp *fs2server.ShajieCopy, step int32) {
	if f == nil || cp == nil || !cp.HasStep(step) {
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return
	}
	fs2server.AddShajieEnergyUsed(a.State, cp.Process[step-1].Energy)
	f.persistState(uid)
	if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 647 刷新失败 uid=%d: %v", uid, err)
	}
}

// settleCopy 整链完成后的总结算：652（经验合计 / 用时 / item_list）+ 654（结算面板），
// 奖励真实入包并落盘。
func (f *ShajieFlow) settleCopy(uid uint32, copyName string) {
	run, ok := f.Runs.Finish(uid)
	if !ok {
		log.Printf("shajie_flow: 整链完成但无进行中的统计 uid=%d name=%q（跳过 652/654）", uid, copyName)
		return
	}
	total := int32(0)
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		total = a.State.ShajieExpGranted
		fs2server.SetShajieExpGranted(a.State, 0)
	}
	// item_list 来自 info_sj_reward.lua.dec 的奖励预览表（按副本名+难度选列）：
	// 取**新版装备列**（item_ids）而不是 alpha 测试列，避免发 70 级以下旧装备盒。
	// 物品 ID 权威，数量无权威源 → 固定 1，dyn_tips 空串；summon_exp/rank → 0。
	// 奖励真实写入 PlayerState.Items 并落盘（每个 ID 各 1 个），与面板预览同口径。
	items := []interface{}{}
	if f.Rewards != nil {
		for _, id := range f.Rewards.ItemIDs(run.CopyName, run.Difficulty, true) {
			items = append(items, map[string]interface{}{
				"type": id, "amount": int32(1), "dyn_tips": "",
			})
			if a := f.TM.World.ByUID(uid); a != nil {
				if err := GrantShajieItem(a, f.Cfg, id, 1); err != nil {
					log.Printf("shajie_flow: 365 发奖失败 uid=%d item=%s: %v", uid, id, err)
				}
			}
		}
		if f.SaveItems != nil {
			f.SaveItems(uid)
		}
	}
	// 杀妖活动额外掉落祭炼材料（按玩家当前境界），并展示在结算面板。
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		for _, it := range zhenfacfg.FazhenActivityLoot(int32(a.State.JIngjie)) {
			items = append(items, map[string]interface{}{
				"type": it.Item, "amount": int32(it.Count), "dyn_tips": "",
			})
			if err := GrantShajieItem(a, f.Cfg, it.Item, it.Count); err != nil {
				log.Printf("shajie_flow: 祭炼材料发奖失败 uid=%d item=%s: %v", uid, it.Item, err)
			}
		}
		if f.SaveItems != nil {
			f.SaveItems(uid)
		}
	}
	f.sendResult(uid, total, run.TimeMinutes, items)
	f.showResult(uid, run, true)
	// 整链类成就（完成次数 / 避开刍狗 / 工匠秒杀 / 赶官兵）：整链走完才判。
	f.judgeCopyAchievements(uid, copyName, run.Difficulty)
	f.persistState(uid)
	log.Printf("shajie_flow: 整链结算 uid=%d name=%q diff=%q exp=%d time=%d items=%d",
		uid, run.CopyName, run.Difficulty, total, run.TimeMinutes, len(items))
}

// advanceStep 标记已通关并推进到下一关，刷新 649 任务描述。
func (f *ShajieFlow) advanceStep(uid uint32, copyName string, doneStep int32) {
	if f == nil || f.Data == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	cp := f.Data.CopyByName(copyName)
	if cp == nil {
		return
	}
	f.mu.Lock()
	if f.cleared == nil {
		f.cleared = map[uint32]map[int32]bool{}
	}
	if f.cleared[uid] == nil {
		f.cleared[uid] = map[int32]bool{}
	}
	f.cleared[uid][doneStep] = true
	next := int32(0)
	for i := int32(1); i <= int32(len(cp.Process)); i++ {
		if !f.cleared[uid][i] {
			next = i
			break
		}
	}
	if f.steps == nil {
		f.steps = map[uint32]int32{}
	}
	f.steps[uid] = next
	f.mu.Unlock()
	// step 推进（含全通置 0）必须落盘；全通时 QuestID 已由 finishCurrentQuest 清空，
	// 仍保留 copyName/difficulty，让重登后能看到“可点击离开”。
	f.persistState(uid)

	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	desc, state := "", int32(0)
	if next > 0 && cp.HasStep(next) {
		desc = cp.Process[next-1].Boss
	} else {
		desc = "副本已完成，可点击离开"
		state = 1
	}
	if err := SendGroupUpdateTaskDescWithValues(a, f.Cfg, desc, state); err != nil {
		log.Printf("shajie_flow: 649 推进失败 uid=%d: %v", uid, err)
	}
}

// sendResult 发 652：exp, summon_exp, time, item_list（wire 4 值）。
func (f *ShajieFlow) sendResult(uid uint32, exp, minutes int32, items []interface{}) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientShajieResult)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientShajieResult)
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	if err := Send(a, f.Cfg, fi.ID, []interface{}{exp, int32(0), minutes, items}); err != nil {
		log.Printf("shajie_flow: 652 发送失败 uid=%d: %v", uid, err)
	}
}

// showResult 发 654：msg_shajie_result_t 八字段 + pop（wire 2 值）。
// 排名类字段无权威源恒 0；客户端 set_result 只展示，不参与准入。
func (f *ShajieFlow) showResult(uid uint32, run *fs2server.ShajieRun, win bool) {
	if f.Cfg == nil || f.TM == nil || f.TM.World == nil || run == nil {
		return
	}
	fi := f.Cfg.ByName(fnClientShowResult)
	if fi == nil {
		log.Printf("shajie_flow: rpc.cfg 缺 %s", fnClientShowResult)
		return
	}
	a := f.TM.World.ByUID(uid)
	if a == nil {
		return
	}
	result := map[string]interface{}{
		"name":             run.CopyName,
		"time":             run.TimeMinutes,
		"time_rank":        int32(0),
		"die_times":        run.DieTimes,
		"die_times_rank":   int32(0),
		"kill_amount":      run.KillAmount,
		"kill_amount_rank": int32(0),
		"total_rank":       int32(0),
	}
	pop := int32(0)
	if win {
		pop = 1 // 胜利才弹结算面板；失败不弹，避免误报通关
	}
	if err := Send(a, f.Cfg, fi.ID, []interface{}{result, pop}); err != nil {
		log.Printf("shajie_flow: 654 发送失败 uid=%d: %v", uid, err)
	}
}

// CopyNameOf 查玩家当前所在副本（658 退本 hook 用）；未进本返回空串。
func (f *ShajieFlow) CopyNameOf(uid uint32) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[uid]
}

// ClearActive 清除玩家副本状态（658 退本回城后调用），重复调用幂等。
func (f *ShajieFlow) ClearActive(uid uint32) {
	if f == nil {
		return
	}
	// 中途退本要清掉任务栏，不能复用 finishCurrentQuest——那个函数会入栏下一节点，
	// 退本时反而留下 M006 这种任务残留。这里只结束当前节点，不再推进。
	f.mu.Lock()
	leaveCopy, leaveDiff := f.active[uid], f.difficulty[uid]
	f.mu.Unlock()
	if leaveCopy != "" {
		f.judgeLeaveAchievements(uid, leaveCopy, leaveDiff)
	}
	if q, ok := f.currentQuest(uid); ok && f.QuestFinish != nil {
		f.QuestFinish(uid, q)
	}
	// 退本必须撤掉副本内动态实体并清掉阶段引擎状态，否则重进会残留旧实体。
	f.despawn(uid)
	f.clearDisguise(uid)
	f.mu.Lock()
	delete(f.active, uid)
	delete(f.steps, uid)
	delete(f.difficulty, uid)
	delete(f.cleared, uid)
	delete(f.questCopy, uid)
	delete(f.questIndex, uid)
	delete(f.stageFight, uid)
	delete(f.bossStep, uid)
	delete(f.stageDisguiseRebuilt, uid)
	f.mu.Unlock()
	if f.Runs != nil {
		f.Runs.Finish(uid) // 未结算就退本：清掉统计，不发奖励
	}
	// 局内累计（已扣精力 / 已发经验 / 计时起点）随退本清零。
	if a := f.TM.World.ByUID(uid); a != nil && a.State != nil {
		fs2server.ResetShajieRun(a.State, 0, false)
		// 退本恢复角色模型（可能死在沙土里/中途退本）。
		f.setUndergroundVisual(uid, false)
		// 退本必须把本次投放的道具**用 367 删实例**（A3 / A18）。
		// 不能用 366 置 0：客户端 find_least_item_id_by_type 取 count 最小的实例，
		// 置 0 会留下 count=0 的僵尸实例 —— 快捷栏点击永远选中它，383 反查失败，
		// 道具永久失效。
		f.clearItemUseTools(uid, a)
	}
	// 释放按人槽位（实体 id 段随之归还）。
	f.releaseStageSlot(uid)
	// 清内存 + 清磁盘：重复调用只会把零值再写一次，幂等。
	f.persistState(uid)
}

// clearItemUseTools 退本时删掉本次副本投放的道具。
//
// 删的是**实例**（367），不是把数量置 0 —— 理由见 ClearActive 里的注释（A18）。
// 必须同步清 st.Items 与 st.ItemInst，否则存档里道具还在，重登又出现；
// 且下次进副本发 365 时会复用已失效的实例 id，客户端 add_item 拒绝重复 id → 道具回不来。
func (f *ShajieFlow) clearItemUseTools(uid uint32, a *fs2server.PlayerActor) {
	f.clearItemUseToolsExcept(uid, a, nil)
}

// ClearQuestItems 清理副本任务道具。
// keepCurrentReq=true（暂离回城）时保留当前节点的 RequireItems/ConsumeItems，
// 保证重新进入 M007 时冰晶仍在；真退本传 false，全部清掉。
func (f *ShajieFlow) ClearQuestItems(uid uint32, keepCurrentReq bool) {
	if f == nil {
		return
	}
	a := f.actorOf(uid)
	if a == nil || a.State == nil {
		return
	}
	keep := map[string]bool{}
	if keepCurrentReq {
		// 暂离/回城后重进仍可能需要的前置道具（如 M007 冰晶）：全副本范围保留，
		// 不依赖当前节点是否还能取到（重登时内存任务链可能尚未恢复）。
		if f.Flow != nil {
			for _, c := range f.Flow.Copies {
				for _, n := range c.Nodes {
					for _, g := range n.RequireItems {
						if g.Item != "" {
							keep[g.Item] = true
						}
					}
					for _, g := range n.ConsumeItems {
						if g.Item != "" {
							keep[g.Item] = true
						}
					}
				}
			}
		}
		if node, _, ok := f.currentNode(uid); ok {
			for _, g := range node.RequireItems {
				if g.Item != "" {
					keep[g.Item] = true
				}
			}
			for _, g := range node.ConsumeItems {
				if g.Item != "" {
					keep[g.Item] = true
				}
			}
		}
	}
	f.clearItemUseToolsExcept(uid, a, keep)
}

// clearItemUseToolsExcept 是 clearItemUseTools 的可保留版本（keep 中的类型不删）。
func (f *ShajieFlow) clearItemUseToolsExcept(uid uint32, a *fs2server.PlayerActor, keep map[string]bool) {
	if f == nil || a == nil || a.State == nil || f.RemoveShortcutItems == nil {
		return
	}
	// 收集本局可能投放/发放过的任务道具类型：
	//   - item_use 的工具、入口发放、领奖实体、完成发放；
	//   - 节点完成发放、BOSS 前置/消耗（如 M007 冰晶）。
	// 退本时任务链可能已推进到别的节点，所以**遍历所有节点**收集，
	// 避免漏清已经完成、但道具还留在背包/快捷栏里的那些。
	types := map[string]bool{}
	if f.Flow != nil {
		for _, c := range f.Flow.Copies {
			for _, n := range c.Nodes {
				if iu := n.ItemUse; iu != nil {
					for _, t := range iu.Tools {
						if t.Item != "" {
							types[t.Item] = true
						}
					}
					if iu.Entry != nil {
						for _, g := range iu.Entry.Grants {
							if g.Item != "" {
								types[g.Item] = true
							}
						}
					}
					if iu.RewardEntity != nil {
						for _, g := range iu.RewardEntity.Grants {
							if g.Item != "" {
								types[g.Item] = true
							}
						}
					}
					for _, g := range iu.CompleteGrants {
						if g.Item != "" {
							types[g.Item] = true
						}
					}
				}
				for _, g := range n.GrantOnComplete {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
				for _, g := range n.RequireItems {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
				for _, g := range n.ConsumeItems {
					if g.Item != "" {
						types[g.Item] = true
					}
				}
			}
		}
	}
	if len(types) == 0 {
		return
	}
	list := make([]string, 0, len(types))
	for cType := range types {
		if keep[cType] {
			continue
		}
		// 只清「确实还在身上」的道具：GrantItem 只写 BagStacks，不能只看 ItemInst。
		if bagHasCType(a.State, cType) || a.State.ItemInst[cType] != 0 {
			list = append(list, cType)
		}
	}
	if len(list) == 0 {
		return
	}
	f.RemoveShortcutItems(uid, list)
}

// RestoreActive 依据 PlayerState 的持久化字段重建本进程内的副本上下文。
// 只恢复权威副本名/关卡/难度/任务链下标，不切场景、不重开战、不重新投票。
func (f *ShajieFlow) RestoreActive(uid uint32, copyName string, step int32, difficulty, questID string) bool {
	return f.restoreActive(uid, copyName, step, difficulty, questID, true)
}

// restoreActive 是 RestoreActive 的可控落盘版本。登录 Pre 阶段传 persist=false，
// 等 ResendCurrentQuest 改写 PlayerState.QuestID 之后再由调用方统一 persistState，
// 避免磁盘上短暂保留旧 QuestID（质量门 CONCERNS #4）。
func (f *ShajieFlow) restoreActive(uid uint32, copyName string, step int32, difficulty, questID string, persist bool) bool {
	if f == nil || f.Data == nil || f.Quests == nil || copyName == "" || difficulty == "" {
		return false
	}
	cp := f.Data.CopyByName(copyName)
	if cp == nil || step < 0 || (step > 0 && !cp.HasStep(step)) {
		return false
	}
	// 任务链锚点三级回退：存档 QuestID → 当前 step 的主表 Process[].Quest →
	// 权威链首节点。绝不猜一个不在权威链里的任务 id。
	// 下标一律取 nodes[] 链（与推进逻辑同源），避免任务表额外变体导致错位。
	idx := f.chainIndex(copyName, questID)
	if idx < 0 && step > 0 && cp.HasStep(step) {
		idx = f.chainIndex(copyName, cp.Process[step-1].Quest)
	}
	if idx < 0 {
		idx = 0
	}
	cleared := map[int32]bool{}
	for i := int32(1); i <= int32(len(cp.Process)); i++ {
		if i <= step {
			cleared[i] = true
		}
	}
	// step=0 表示主表全通：不重发任何任务节点，只清掉可能残留的旧任务，
	// 让 649 显示“副本已完成，可点击离开”。
	if step == 0 && questID != "" {
		if q, ok := f.Quests.Quest(copyName, questID); ok && f.QuestFinish != nil {
			f.QuestFinish(uid, q)
		}
	}
	f.mu.Lock()
	if f.active == nil {
		f.active = map[uint32]string{}
	}
	if f.steps == nil {
		f.steps = map[uint32]int32{}
	}
	if f.difficulty == nil {
		f.difficulty = map[uint32]string{}
	}
	if f.cleared == nil {
		f.cleared = map[uint32]map[int32]bool{}
	}
	if f.questCopy == nil {
		f.questCopy = map[uint32]string{}
	}
	if f.questIndex == nil {
		f.questIndex = map[uint32]int{}
	}
	f.active[uid] = copyName
	f.steps[uid] = step
	f.difficulty[uid] = difficulty
	f.cleared[uid] = cleared
	if step == 0 {
		delete(f.questCopy, uid)
		delete(f.questIndex, uid)
	} else {
		f.questCopy[uid] = copyName
		f.questIndex[uid] = idx
	}
	f.mu.Unlock()
	// 重登恢复：把存档里的计时起点接回统计，已扣精力 / 已发经验直接在 PlayerState
	// 上读（647 与 652 合计都取那里），不重置为当前时刻。
	if f.Runs != nil && f.TM != nil && f.TM.World != nil {
		if _, ok := f.Runs.Get(uid); !ok {
			var start time.Time
			if a := f.TM.World.ByUID(uid); a != nil && a.State != nil && a.State.ShajieStartUnix > 0 {
				start = time.Unix(a.State.ShajieStartUnix, 0)
			}
			f.Runs.Restore(uid, copyName, step, difficulty, start)
		}
	}
	if persist {
		f.persistState(uid)
	}
	return true
}

// SeedActiveForExit 只为“离开副本”hook 种下副本名，不恢复任务、不写盘。
// 用于 Pre 阶段失败（如 difficulty 为空）但存档仍有 copyName 的场景：
// 临时 NPC 点击后仍能找到主表权威 ExitPos，而不是静默清不掉状态。
func (f *ShajieFlow) SeedActiveForExit(uid uint32, copyName string) {
	if f == nil || copyName == "" {
		return
	}
	f.mu.Lock()
	if f.active == nil {
		f.active = map[uint32]string{}
	}
	if _, ok := f.active[uid]; !ok {
		f.active[uid] = copyName
	}
	f.mu.Unlock()
}

// ResendCurrentQuest 重登后把当前任务链节点重新入栏并追踪（467/482）。
func (f *ShajieFlow) ResendCurrentQuest(uid uint32) {
	q, ok := f.currentQuest(uid)
	if !ok || f.QuestAdd == nil {
		return
	}
	f.mu.Lock()
	name := f.questCopy[uid]
	f.mu.Unlock()
	f.QuestAdd(uid, q, f.trackTargets(name, q.ID))
}
