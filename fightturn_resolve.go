package fs2server

// fightturn_resolve.go —— 下一回合/蓄力/指令解析/延迟复活（由 fightturn.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	"log"
	"math/rand"
	"sort"

	"fs2server/internal/config"
)

// beginNextTurn 推进下一回合：Turn++ → 66 可操作列表重发 → 18/19/16,60 →
// 6 就绪帧 → beginTurn 复位哨兵/操作者队列 → 重新武装超时定时器。触发源：
// HandleDrawDone（324 精确同步）或 NextTurnTimer 超时兜底。
// 双重护栏：①armedFor——fs.Turn 必须仍等于挂起回合号才允许 Turn++（同一
// 回合的重复触发/并发触发只有第一次生效，Turn++ 在 TurnMu 锁内完成）；②
// Finishing/Active——收场竞态（等 324 期间逃跑/死亡）时静默放弃。
func (svc *FightService) beginNextTurn(sess *session, fs *BattleState, armedFor int32) {
	fs.TurnMu.Lock()
	if fs.Finishing || !fs.Active || fs.Turn.Load() != armedFor {
		fs.TurnMu.Unlock()
		return
	}
	// 团灭兜底（2026-12-14 真机录像 07:58 实证）：回合末的一条群体伤害（1110101
	// 那次 7545×2）把两名玩家同时打死时，个别路径没走到 settleTurn 的全灭检查就
	// 进了推进分支——客户端在「两人已 die/82」的状态下又收到 66/18/19/16,60，
	// 表现就是团灭后还在一路倒数 60 秒，之后还给尸体补刀才收场。
	// 这里在 Turn++ 之前再兜一次：发现全灭直接收场，绝不再开新回合。
	if fs.allHeroesDead() || fs.protectedDead() {
		fs.TurnMu.Unlock()
		log.Printf("fight: uid=%d turn=%d 推进前检出我方全灭，直接收场（不发下一回合帧）",
			sess.actor.State.UID, armedFor)
		svc.FinishFight(fs, sess, false)
		return
	}
	fs.Turn.Add(1)
	fs.TurnMu.Unlock()
	log.Printf("fight: uid=%d 回合推进 %d→%d", sess.actor.State.UID, armedFor, armedFor+1)
	// 66 可操作列表每回合重发（③④修复：灵兽指令尚未选择时所有单位已开始
	// 行动 / 灵兽已死亡仍弹出灵兽操作面板）。客户端契约
	// （fight_operate_mgr.lua.dec:35-43）：16(cmd_begin) 触发 begin_bout，
	// 从 cfight._opertable_fighter_list（66 写入，set_operator_list.lua.dec:4）
	// 拷贝本回合操作者队列，玩家交完指令后依次切到下一操作者的面板。
	// 66 只在开战发一次时，灵兽死后客户端队列仍含死灵兽：玩家交完指令 →
	// 客户端切到死灵兽的操作面板（④弹死灵兽面板）→ 灵兽 325 永远到不齐 →
	// 服务端 30s 超时兜底才结算（③体感"所有单位突然一齐行动"）。
	// 手册 §7.2 语义："66 一次性给出**本回合**可下指令的 fighter"——按
	// turnOperators()（已过滤死亡/被控）在 16 之前刷新。开局首条 66 仍在
	// StartFight。
	// 66 按玩家个性化重发（S2-18）：每个玩家只收本机英雄 + 本机灵兽。
	// S4-8：只发给当前在线未暂离参战者，退出者不再收到回合帧。
	for _, playerUID := range fs.activeParticipantUIDs() {
		svc.sendBattleTo(fs, playerUID,
			buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
	}
	svc.broadcastBattleActive(fs, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn.Load()), false))
	svc.broadcastBattleActive(fs, buildFightMsgString("19", false))
	svc.broadcastBattleActive(fs, buildFightMsgString("16,60", false))
	// 16,60 之后重发本机操作者的 6 就绪帧（Python 基线 _fight_round_tail
	// 同款）：客户端收到才激活输入、玩家点技能才发 325。漏发则每回合客户端都
	// 卡"等待中"，我方全程零出手（真机 08:22 录像 10 回合零施法帧实证）。
	// 与开战段 sendReadyFrames 同一函数，按玩家只发本机 op。
	for _, playerUID := range fs.activeParticipantUIDs() {
		svc.sendReadyFrames(fs, playerUID)
	}
	// 器魂回血 / 哪吒助战：结算在下回合开始前，并把 BOSS 血条变化下发。
	svc.applyAuraTick(fs, sess)
	// 开启下一回合操作者队列并重新武装超时定时器
	fs.beginTurn()
	svc.armTurnFightTimer(sess)
}

// settleTurnOrder 本回合操作者执行顺序（设计块 B 规则 3）：非蓄力单位速度
// 降序 → 蓄力单位速度降序；同速保 66 列表原序（SliceStable，客户端队列
// 可复现）。蓄力单位在正常阶段只发姿势、释放延后到回合末。
// 速度来源 ctx.AttrOf("iSpeed")：玩家/灵兽有真实速度，查不到按 0 参与排序
// （不改变相对顺序，稳定排序兜底）。
func (fs *BattleState) settleTurnOrder(ops []int32, cmds map[int32]FightCmd) (normal, charge []int32) {
	for _, op := range ops {
		cmd, got := cmds[op]
		if got && isChargeCmd(cmd) {
			charge = append(charge, op)
		} else {
			normal = append(normal, op)
		}
	}
	speed := func(op int32) uint64 {
		v, _ := fs.Ctx.AttrOf(op, "iSpeed")
		return v
	}
	bySpeedDesc := func(list []int32) {
		sort.SliceStable(list, func(i, j int) bool { return speed(list[i]) > speed(list[j]) })
	}
	bySpeedDesc(normal)
	bySpeedDesc(charge)
	return normal, charge
}

// releasePendingCharges 回合末释放本回合缓存的蓄力指令：
// 姿势阶段只缓存指令（不执行效果），这里在**敌方行动之后**重新 Resolve 执行
// 完整效果并下发释放组（用户 2026-12-03 拍板口径：蓄力当回合末释放，
// 不推迟到下一回合）。
//
// 按蓄力单位速度降序释放；招差术 142060 的延时计数 >0 时指令保留到下一回合。
// 返回 true 表示释放过程中已收场（敌方全灭/玩家被尸爆打死），调用方须立即
// return 不再发 17/20/tick。
func (svc *FightService) releasePendingCharges(sess *session, tables *fightpkg.FightTables) bool {
	fs := sess.getBattle()
	cmds := fs.Ctx.TakePendingChargeCmds()
	if len(cmds) == 0 {
		return false
	}
	// 清理"没有蓄力指令却挂着延时"的残留（招差术对非蓄力目标施放时写入的
	// chargeDelay 无意义，避免残留影响该目标未来的蓄力）。
	for id := range fs.Ctx.chargeDelay {
		found := false
		for _, c := range cmds {
			if c.OpID == id {
				found = true
				break
			}
		}
		if !found {
			fs.Ctx.ClearChargeDelay(id)
		}
	}
	if fs.allHeroesDead() {
		return false // 玩家已阵亡：蓄力技作废（Python 玩家死亡直接 finish，不 flush）
	}
	sort.SliceStable(cmds, func(i, j int) bool {
		vi, _ := fs.Ctx.AttrOf(cmds[i].OpID, "iSpeed")
		vj, _ := fs.Ctx.AttrOf(cmds[j].OpID, "iSpeed")
		return vi > vj
	})
	for _, cmd := range cmds {
		// 蓄力延时（招差术 142060：desc「使目标的施法蓄力延时+1」）：延时计数
		// >0 → 本回合不释放，指令保留到下一回合末（客户端 xuli 蓄力动画保持、
		// 51 不清），延时计数递减；消费后指令会随下一回合末再次进入本函数。
		if d := fs.Ctx.ConsumeChargeDelay(cmd.OpID); d > 0 {
			fs.Ctx.AddPendingChargeCmd(cmd)
			log.Printf("fight: 蓄力延时 op=%d：本回合不释放（剩余延时 %d 回合）", cmd.OpID, d-1)
			continue
		}
		// 释放阶段重新 Resolve：效果（状态/扣蓝/CD）此刻才执行并落库。
		fs.Ctx.ReleasePhase = true
		plans, err := actionHandlers["skill"].Resolve(fs.Ctx, cmd)
		fs.Ctx.ReleasePhase = false
		if err != nil {
			log.Printf("fight: 蓄力释放结算失败 op=%d skill=%s: %v", cmd.OpID, cmd.SkillID, err)
			// 兜底清姿势：xuli 状态 bout=999 永续，不发 51 客户端角标永久挂。
			svc.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("51,%d,xuli", cmd.OpID), false))
			continue
		}
		for i := range plans {
			plan := &plans[i]
			if !svc.castPlan(sess, plan, tables) {
				// 组流失败：本计划不落库（与普通施法同口径）
				log.Printf("fight: 蓄力释放组流失败 op=%d skill=%s", cmd.OpID, cmd.SkillID)
				continue
			}
			if fs.Finishing {
				return true
			}
			if fs.allHeroesDead() || fs.protectedDead() {
				svc.FinishFight(fs, sess, false) // 释放触发的尸爆可能反噬玩家 / 波及保护单位
				return true
			}
			if svc.checkVictory(sess, fs, tables) {
				return true // 蓄力技打死最后一只（含服输型收场）= 胜利收场
			}
		}
	}
	return false
}

// dropDeadChargeRows 蓄力释放前的存活校验（基线 _charge_drop_dead_targets 1:1）：
// 目标在指令构造时活着、延后到回合末可能已阵亡。按当前 hp 剥掉指向死者的
// 4/5/15 行、状态行与 50,die/82；整组是否打空由调用方用 planHasRealHit 判。
// 只剥「当前 hp<=0 且查得到血量」的单位（HPInfo 查不到的照旧——与基线只对
// 敌方表判死的口径一致，避免把己方回血/增益行误剥）。
func dropDeadChargeRows(fs *BattleState, plan *CastPlan) int {
	isDead := func(t int32) bool {
		hp, _, ok := fs.HPInfo(t)
		return ok && hp <= 0
	}
	dropped := 0
	for gi := range plan.Groups {
		g := &plan.Groups[gi]
		rows := g.Rows[:0]
		for _, r := range g.Rows {
			if isDead(r.Target) {
				dropped++
				continue
			}
			rows = append(rows, r)
		}
		g.Rows = rows
		percents := g.Percents[:0]
		for _, p := range g.Percents {
			if isDead(p.Target) {
				dropped++
				continue
			}
			percents = append(percents, p)
		}
		g.Percents = percents
		addons := g.Addons[:0]
		for _, a := range g.Addons {
			if isDead(a.Target) {
				dropped++
				continue
			}
			addons = append(addons, a)
		}
		g.Addons = addons
		dies := g.Dies[:0]
		for _, d := range g.Dies {
			if isDead(d) {
				dropped++
				continue
			}
			dies = append(dies, d)
		}
		g.Dies = dies
		quits := g.Quits[:0]
		for _, q := range g.Quits {
			if isDead(q) {
				dropped++
				continue
			}
			quits = append(quits, q)
		}
		g.Quits = quits
		hits := g.Hits[:0]
		for _, h := range g.Hits {
			if isDead(h) {
				dropped++
				continue
			}
			hits = append(hits, h)
		}
		g.Hits = hits
	}
	return dropped
}

// planHasRealHit 计划内是否还有「真打」：任一组有负值 hp 伤害行、对**其他单位**
// 的负值 mp 行，或已登记死亡即算。整组打空时释放计划不能带 13/12（基线
// _group_hits_left 同款：有 3 受击或负数伤害才算真打）；自身扣蓝行（施法代价）
// 不算真打——蓄力技目标全灭时释放只清状态，不该对着空地播施法动作。
func planHasRealHit(plan *CastPlan) bool {
	for _, g := range plan.Groups {
		if len(g.Dies) > 0 {
			return true
		}
		for _, r := range g.Rows {
			if r.Value >= 0 {
				continue
			}
			switch r.Kind {
			case "hp":
				return true
			case "mp":
				if r.Target != plan.CasterID {
					return true
				}
			}
		}
		// 控制/增益类蓄力技的释放组只有状态行（凌梦 142080 seal / 剑指亡魂
		// control / 各类 buff）：不能当"打空"——否则 composer 走去壳流、没有 13，
		// 客户端看不到施法动画（真机表现 = 蓄力完什么都没发生）。排除项只有
		// 51 清除行与施法者自身的 xuli 姿势清除行。
		for _, a := range g.Addons {
			if a.Clear {
				continue
			}
			if a.Target == plan.CasterID && a.Key == "xuli" {
				continue
			}
			return true
		}
	}
	return false
}

// resolveOperatorCmd 操作者侧单条指令结算（T4.2 内核，替换 T1.2 过渡 damage
// 流程 settleFightCmd）：actionHandlers[cmd.Action].Resolve 产出 CastPlan →
// castPlan 组流下发。handler 出错只记日志跳过本条（设计 §4.2"消费方据此跳过
// 施法、回合照常推进"），不阻断其余操作者与回合收尾。
func (svc *FightService) resolveOperatorCmd(sess *session, cmd FightCmd, tables *fightpkg.FightTables) {
	fs := sess.getBattle()
	// 「召唤/换宠」分流（用户口径：宠物战死后可召唤另一只上场）：客户端契约里
	// cmd="summon" 的 op 是**玩家 uid**（fightcmd.go 头注释 + 70 面板按钮串），
	// 而 summonHandler 的出手语义要求 op 是已登记灵兽。两者必须按 op 的单位
	// 类型分开路由，否则玩家的召唤指令会被当"异常输入"拒绝（历史缺陷：
	// 换宠 100% 失效，日志「summon 施法者 X 不是已登记灵兽单位」）。
	if cmd.Action == "summon" && fs != nil && fs.Ctx != nil {
		if ut, ok := fs.Ctx.UnitOf(cmd.OpID); !ok || ut == UnitHero {
			svc.Summon().playerSummonSwitch(sess, cmd, tables)
			return
		}
	}
	h, ok := actionHandlers[cmd.Action]
	if !ok {
		log.Printf("fight: 指令 %q 无 handler，跳过 op=%d", cmd.Action, cmd.OpID)
		return
	}
	plans, err := h.Resolve(fs.Ctx, cmd)
	if err != nil {
		log.Printf("fight: op=%d %s 结算失败，跳过本条: %v", cmd.OpID, cmd.Action, err)
		return
	}
	// 蓄力技产出两条计划：[姿势组, 释放组]。姿势立即走 composer 下发；
	// 释放组缓存到 PendingCharges，回合末（敌方行动之后）由
	// releasePendingCharges 释放（设计块 B 规则 2/3）。
	var release *CastPlan
	poseOK := true
	for i := range plans {
		if plans[i].Release {
			release = &plans[i]
			continue
		}
		if !svc.castPlan(sess, &plans[i], tables) {
			// 组流失败：本计划不落库，CD 登记与待发 42 一并回滚（技能没施放
			// 成功就不留 CD，双端认知不分叉）
			poseOK = false
			fs.Ctx.undoSetCD(plans[i].CasterID, plans[i].SkillID)
		}
	}
	if release != nil {
		if !poseOK {
			// 姿势发不出去：释放也一并作废（客户端根本没看到蓄力状态）
			log.Printf("fight: 蓄力姿势组流失败，释放计划作废 op=%d skill=%s",
				release.CasterID, release.SkillID)
			return
		}
		if fs.PendingCharges == nil {
			fs.PendingCharges = map[int32]*CastPlan{}
		}
		fs.PendingCharges[release.CasterID] = release
		log.Printf("fight: turn=%d op=%d 蓄力技 %s：姿势已发，释放延后到本回合最后",
			fs.Turn.Load(), release.CasterID, release.SkillID)
	}
}

// sendPendingCDs 下发本回合 SetCD 登记过的 42 技能CD 包（设计 §4.5：42 在
// 20 之后；调用前 settleTurn 已 TickCDs，故值取递减后的 CDLeft——含 0，保留
// "42,uid,skill,0"完整信息）。发送集合只含本回合实际施放登记项（含 cd=0）：
// 双端在每次 20 同步整表减 1（客户端 cmd_bout_end / 服务端 TickCDs），历史
// 条目无需重发（Python 基线发整表绝对值覆盖是保守做法，两端口径见任务报告）。
// 通知项必在 cds 表中（同进退由 undoSetCD 保证），直接取值不设 ok 防御。
func (svc *FightService) sendPendingCDs(sess *session) {
	fs := sess.getBattle()
	for _, n := range fs.Ctx.takeCDNotices() {
		left, _ := fs.Ctx.CDLeft(n.uid, n.skill)
		svc.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("42,%d,%s,%d", n.uid, n.skill, left), false))
	}
}

// tickShellSkillID tick 壳的 SkillID（基线 _xk_tick"DOT 结算下发"壳同款：
// 7,1110101;1;…;2;8——壳上 skill id 仅占位过白名单，无 13 不播施法动画）。
const tickShellSkillID = "1110101"

// tickLingers 回合收尾的 dot/hot/控制统一结算（T4.6 基础 + M5 扩展：hot 跳血、
// growth 递增、层数叠乘、到期传染、状态表清理；基线 _fight_round_tail 末尾
// _xk_tick 同款时序：20/42 之后、下一回合 18 之前）。逐登记项：
//   - 回合数递减（施放当回合尾即递减——与基线封印 XK_TIMED 同款，turns=N
//     恰好 N 次跳伤/控 N-1 个后续整回合）；
//   - dot 项按登记时冻结的公式+变量快照求值跳伤（Scope[__base] 优先——
//     bonus 在登记时已乘入），跳伤 = 基值×层数×递增乘数；同目标多 dot 顺序
//     累计扣减，血条按累计后的剩余血量算（基线 _frames 逐帧结算同款）；
//     目标已死或缺血量信息跳过本跳；
//   - hot 项（Heal=true）发回血行（不受竭泽降疗影响——只降"主动非持续回血"）；
//   - 到期项发 51 清状态行并同步清状态表/控制标记（同标记多状态不误放，
//     T4.6 遗留 TODO 的 M5 收口）/嘲讽关系；Spread 项到期时传染随机敌人
//     （风魂）；
//   - 存活项发 50 续期行（服务端权威模型：每回合按最新剩余回合重发 50，
//     手册 §8.6）。
//
// 全部行合成一条 tick CastPlan 走 castPlan（composer 唯一出口：markDies 补
// 死亡 50,die+82 → ComposeTick 壳 → CheckSeq → 发包 → applyPlan 落库）；
// castPlan 后置钩子会处理 tick 致死的 on_death 触发（尸爆爆炸）。
// 组流失败只记日志跳过本次结算（登记项原样保留，下回合重试——"客户端看到
// 的流"与"服务端状态"同进退）。返回实际下发的 CastPlan（测试 oracle 用，
// 生产忽略）。
// dispelTarget 本回合被除秽驱散的 (目标, 状态键)——行先发、状态表后写回。
type dispelTarget struct {
	target int32
	key    string
}

// planPerTurnDispel 除秽（629/630）通用原语：状态数据声明 dispel_per_turn
// trait + value_formula 时，每回合按概率把目标身上一枚负面状态发 51 清除行。
// 只追加行、不写状态表——状态写回必须与 items 快照同进退，实际 RemoveState
// 由 tickLingers 在 castPlan 成功后执行（否则会被 items 快照覆盖复活）。
// 引擎不认技能 id / 状态名，判定完全走 trait 与数据参数。
func (svc *FightService) planPerTurnDispel(fs *BattleState, g *ActionGroup) []dispelTarget {
	var out []dispelTarget
	seen := map[dispelTarget]bool{}
	for _, lt := range fs.Ctx.Lingers {
		st := fs.Ctx.FindState(lt.Target, lt.Key)
		if st == nil || !st.hasTrait("dispel_per_turn") {
			continue
		}
		expr, ok := st.Params["value_formula"].(string)
		if !ok || expr == "" {
			continue
		}
		chance, err := evalSkillExpr(expr, lt.Scope)
		if err != nil || (chance < 100 && uint64(rand.Intn(100)) >= chance) {
			continue
		}
		for _, victim := range fs.Ctx.StatesOf(lt.Target) {
			if !victim.Negative || victim == st {
				continue
			}
			d := dispelTarget{target: lt.Target, key: victim.Key}
			if seen[d] {
				break
			}
			seen[d] = true
			out = append(out, d)
			if wire, ok := config.StatusWireKey(victim.Key); ok {
				g.Addons = append(g.Addons, AddonRow{Target: lt.Target, Key: wire, Clear: true})
			}
			break
		}
	}
	return out
}

// echoLowestAllyTarget 回响治疗选人（121040 溯源第三段）：己方（与目标同 force）
// 存活单位中血量百分比最低者，排除回血目标本身；并列按 fighter_id 升序稳定。
// 返回实际可治疗量（按上限截断）与治疗后百分比行。
func echoLowestAllyTarget(fs *BattleState, self int32, amount int32) (int32, int32, int32, bool) {
	if amount <= 0 {
		return 0, 0, 0, false
	}
	force := int32(1)
	if p, ok := fs.Ctx.positions[self]; ok {
		force = p.force
	}
	bestID := int32(0)
	var bestPct int64 = -1
	for id, p := range fs.Ctx.positions {
		if id == self || p.force != force {
			continue
		}
		hp, maxHP, ok := fs.Ctx.HPInfoOf(id)
		if !ok || hp <= 0 || maxHP <= 0 {
			continue
		}
		pct := int64(hp) * 1000 / int64(maxHP)
		if bestID == 0 || pct < bestPct || (pct == bestPct && id < bestID) {
			bestID, bestPct = id, pct
		}
	}
	if bestID == 0 {
		return 0, 0, 0, false
	}
	hp, maxHP, ok := fs.Ctx.HPInfoOf(bestID)
	if !ok || maxHP <= 0 {
		return 0, 0, 0, false
	}
	eff := amount
	if int64(hp)+int64(eff) > int64(maxHP) {
		eff = int32(int64(maxHP) - int64(hp))
	}
	if eff <= 0 {
		return 0, 0, 0, false
	}
	return bestID, eff, battlePct(hp+eff, maxHP), true
}

// flushDelayedRevives 执行延迟复活队列（玄火针 163050）：回合末 tick 阶段调用，
// 此时客户端尚未收到下一回合 18/19——行序正好落在「回合边界/下回合开始」。
func (svc *FightService) flushDelayedRevives(sess *session, tables *fightpkg.FightTables) {
	fs := sess.getBattle()
	if fs == nil || len(fs.DelayedRevives) == 0 {
		return
	}
	list := fs.DelayedRevives
	fs.DelayedRevives = nil
	for _, dr := range list {
		hp, _, ok := fs.Ctx.HPInfoOf(dr.Fid)
		if !ok || hp > 0 {
			continue // 已被别的路径复活（同生共死/重生 495）或单位已不存在
		}
		g := &ActionGroup{}
		env := &EffectEnv{Caster: dr.Fid, SkillID: dr.SkillID, Scope: dr.Scope,
			CmdForce: dr.CmdForce, CmdOrder: dr.CmdOrder}
		if err := runEffectDefs(fs.Ctx, g, []Effect{dr.Def}, env); err != nil {
			log.Printf("fight: 玄火针延迟复活失败 fid=%d: %v", dr.Fid, err)
			continue
		}
		if len(g.Rows) > 0 || len(g.Addons) > 0 || len(g.Percents) > 0 {
			plan := CastPlan{CasterID: dr.Fid, SkillID: tickShellSkillID, Force: dr.CmdForce,
				Order: dr.CmdOrder, Groups: []ActionGroup{*g}, Tick: true}
			svc.castPlan(sess, &plan, tables)
		}
	}
}
