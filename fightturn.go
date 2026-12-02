package fs2server

// fightturn.go —— 回合引擎：操作者队列（设计 §4.4，Task 4.1）+ 回合结算内核
//（设计 §3.3/§4.5，Task 4.2）。手册 §7.2 的"玩家指令缓存等灵兽"机制，作为
// 引擎通用能力实现：按 66 列表驱动，不写死"只有一个玩家"。
//
// 流程：66 可操作列表 = 玩家 + 存活参战灵兽 + 出战法宝（读 Flags，被控单位
// 不在列表；T7 C2 法宝必须列入，否则客户端拿不到 op、325 到不了 handler）；
// 每收到 325：校验 op ∈ 本回合列表 → 缓存 → 发 6,op 熄角标（设计 §3.2）；
// 集齐全部操作者（或 30s 超时，超时者按 defense 兜底）才进入结算，
// 顺序按 66 列表（玩家先、灵兽后、法宝再后）。
//
// 结算内核（T4.2，替换 T1.2 过渡 damage 流程）：操作者侧每条缓存指令走
// handler 注册表 Resolve → composer（ComposeCast）组流发包，一条 CastPlan
// 一条 7…8；敌方每只活怪独立一条 7…8（修复"敌方只有一人动作"根因）；
// 死亡/逃跑/全灭收场归 FinishFight；20 由 settleTurn 末尾统一发一次
//（设计 §4.5"只在整回合全部动作之后发一次"）。

import (
	"fmt"
	"log"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"time"

	"fs2server/fightbuilder"
)

// fightTurnTimeoutDefault 操作者收集超时（2026-12-02 用户裁决：60s 对齐客户端
// `16,60` 倒计时——旧 30s < 客户端演绎/倒计时 60s，玩家还在看上回合动画时
// 回合已被兜底跳过，体感"第一回合直接跳到第三回合"）。超时按 defense 兜底。
// BattleState.TurnTimeout<=0 时生效；测试注入短阈值避免真等。
const fightTurnTimeoutDefault = 60 * time.Second

// enemyAttackSkillID 敌方普攻的 13 放法动画 id（设计 §3.3 骨架 7,1110103）：
// client_skill 表内存在的战击动画 id（已 grep 确认），客户端据此播怪出手特效。
const enemyAttackSkillID = "1110103"

// 敌方伤害浮动区间（设计 §3.3：fightEnemyATK×0.9~1.1）。
const (
	enemyDmgMin = 0.9
	enemyDmgMax = 1.1
)

// ---------- 队列状态（BattleState 的方法） ----------

// turnOperators 生成本回合 66 可操作列表（设计 §4.4）：玩家先、存活参战
// 灵兽后（Ctx 登记 UnitSummon 的单位，fighter_id 升序保证稳定）。法宝不进
// 列表：客户端从不出 op=法宝 的 325（法宝施法由玩家点法宝按钮发 cmd="fabao"，
// op=玩家 uid），法宝在 66 里只会让回合引擎每回合等 30 秒超时（真机日志实证）。
// 带控制标记（FlagNoAct）的单位不在列表。存活判定：HPInfoOf 查得到且 hp<=0
// 视为死亡（灵兽血量源 §5.5 接入，查不到的单位视作存活）。
// Ctx 不判 nil（T4.1 遗留②口径统一）：StartFight 在赋 sess.battle 前完成
// 登记，「battle 可见 ⇒ Ctx 就绪」是全局不变量，零散 nil 防御已去除。
func (fs *BattleState) turnOperators() []int32 {
	ops := []int32{int32(fs.PlayerUID)}
	for _, id := range fs.Ctx.SummonIDs() {
		if fs.Ctx.HasFlag(id, FlagNoAct) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(id); ok && hp <= 0 {
			continue
		}
		ops = append(ops, id)
	}
	return ops
}

// operatorInTurn 判断 op 是否在本回合 66 操作者列表内（设计 §4.4 的 325
// 前置校验）；列表外的 op 一律忽略。
func (fs *BattleState) operatorInTurn(op int32) bool {
	fs.TurnMu.Lock()
	defer fs.TurnMu.Unlock()
	return opInList(fs.TurnOps, op)
}

// opInList 判断 op 是否在列表内（HandleFightCmd 持锁内联校验与
// operatorInTurn 共用）。
func opInList(ops []int32, op int32) bool {
	for _, id := range ops {
		if id == op {
			return true
		}
	}
	return false
}

// beginTurn 开启新回合的操作者队列：按 66 列表重置待收集集合。
func (fs *BattleState) beginTurn() {
	ops := fs.turnOperators()
	fs.TurnMu.Lock()
	fs.TurnOps = ops
	fs.TurnCmds = map[int32]FightCmd{}
	fs.TurnFinishSent = false // 新回合重新允许关桶（20 每回合一条哨兵）
	fs.TurnMu.Unlock()
}

// sendBoutEndOnce 回合关桶 20：整回合至多一条（TurnFinishSent 哨兵）。
// 客户端契约（fight_protocol.lua.dec:778-787 + command_list.lua.dec:151）：
// 每条 20 → TURNFINISH → 战斗回合数 +1，且全部状态角标/技能 CD 本地 -1——
// 同回合双发即右上角回合数跳号 + 持续技能/CD 提前一期到期。Python 基线
// 曾因 legacy 构造器与 bridge 收尾各发一次踩过此坑（stub_login.py:6671
// 注释"同一回合两个 20，客户端回合数跳号"），以 _fight_20_seen 哨兵修复；
// Go 侧同款防御，保证即便未来新增发送路径也不可能同回合双发。
func (s *Server) sendBoutEndOnce(sess *session, fs *BattleState) {
	fs.TurnMu.Lock()
	dup := fs.TurnFinishSent
	fs.TurnFinishSent = true
	fs.LastBoutEndTurn = fs.Turn // 324 归属记账：客户端 324 永远确认「最近收到的 20」
	fs.TurnMu.Unlock()
	if dup {
		log.Printf("fight: 回合 %d 检测到重复 20 关桶，已拦截（每回合至多一条）", fs.Turn)
		return
	}
	s.sendPacket(sess, buildFightMsgString("20", false))
}

// stopTurnTimer 停掉本回合超时定时器（结算入口取走队列后调用，不终止
// 后续回合的武装）。
func (fs *BattleState) stopTurnTimer() {
	fs.TurnMu.Lock()
	fs.TurnSeq++
	if fs.TurnTimer != nil {
		fs.TurnTimer.Stop()
		fs.TurnTimer = nil
	}
	fs.TurnMu.Unlock()
}

// killTurnTimer 终止定时器链：置 TurnTimerKilled 后 arm 一律不再武装，
// 在途结算末尾的重新武装也被拦下。测试收尾断链专用（生产上每场战斗一个
// BattleState，战斗结束 Active/Finishing 守卫即足够）。
func (fs *BattleState) killTurnTimer() {
	fs.TurnMu.Lock()
	fs.TurnSeq++
	fs.TurnTimerKilled = true
	if fs.TurnTimer != nil {
		fs.TurnTimer.Stop()
		fs.TurnTimer = nil
	}
	fs.TurnMu.Unlock()
}

// tryCompleteTurn 原子判定并取走本回合待结算队列：
//   - 集齐全部操作者（len(TurnCmds)==len(TurnOps)），或
//   - force=true（超时定时器触发）。
//
// 返回取走的 (ops, cmds, due)；due=false 表示尚未到结算时机（或队列已被
// 取走/结算中），调用方不得结算。取走即置空 TurnOps，保证集齐结算与超时
// 结算二者只可能有一个真正执行。
func (fs *BattleState) tryCompleteTurn(force bool) ([]int32, map[int32]FightCmd, bool) {
	fs.TurnMu.Lock()
	defer fs.TurnMu.Unlock()
	if fs.TurnOps == nil {
		return nil, nil, false
	}
	if len(fs.TurnCmds) < len(fs.TurnOps) && !force {
		return nil, nil, false
	}
	ops := fs.TurnOps
	cmds := fs.TurnCmds
	fs.TurnOps = nil
	fs.TurnCmds = nil
	return ops, cmds, true
}

// ---------- Server 侧：定时器 / 缓存入口 / 结算 ----------

// armTurnFightTimer 武装本回合操作者收集超时定时器（每回合开始时调用）。
// 阈值取 BattleState.TurnTimeout（<=0 用 fightTurnTimeoutDefault）；回调先校验
// 世代号（arm/stop 都会递增）——过期的回调直接退出，防止旧 timer 在新 timer
// 已武装后仍触发造成重复结算；回调只在战斗仍活跃时强制结算（超时者按
// defense 兜底）。
func (s *Server) armTurnFightTimer(sess *session) {
	fs := sess.battle
	if fs == nil {
		return
	}
	fs.TurnMu.Lock()
	defer fs.TurnMu.Unlock()
	if fs.TurnTimerKilled {
		return
	}
	fs.TurnSeq++
	seq := fs.TurnSeq
	if fs.TurnTimer != nil {
		fs.TurnTimer.Stop()
	}
	d := fs.TurnTimeout
	if d <= 0 {
		d = fightTurnTimeoutDefault
	}
	fs.TurnTimer = time.AfterFunc(d, func() {
		// 竞态窗口说明（T4.1 遗留①注释收口）：此处世代校验与后续结算之间
		// 非原子——校验通过后战斗仍可能被并发收场。窗口良性：settleTurn
		// 入口再查 fs.Finishing（T4.2 收口），且队列被取走后 tryCompleteTurn
		// 直接拒绝，不会重复结算。
		fs.TurnMu.Lock()
		valid := fs.TurnSeq == seq && !fs.TurnTimerKilled
		fs.TurnMu.Unlock()
		if valid && fs.Active && !fs.Finishing {
			s.maybeSettleTurn(sess, true)
		}
	})
}

// HandleFightCmd 处理 pid=325 战斗指令（T4.1 队列化，设计 §4.4）。
// payload 由 parseFightCmd 严格解析；畸形包/白名单外命令/列表外 op 一律
// 忽略（静默 return）。指令本身不立即结算：缓存进本回合队列并熄角标，
// 集齐全部操作者后才进入 settleTurn。
func (s *Server) HandleFightCmd(sess *session, payload []byte) {
	if sess == nil || sess.battle == nil || !sess.battle.Active {
		return
	}
	fs := sess.battle
	if fs.Finishing {
		return
	}
	cmd, ok := parseFightCmd(payload)
	if !ok {
		// 契约（fightcmd.go / 设计 §3.1）：畸形包与白名单外命令由调用侧忽略并日志
		log.Printf("fight: 325 指令解析失败忽略 uid=%d len=%d", sess.actor.State.UID, len(payload))
		return
	}
	// 单次取锁完成"列表校验 + 去重 + 缓存"（T4.1 遗留③：原先 operatorInTurn
	// 与缓存块两次取锁，两锁之间队列可能被超时结算取走而状态判错）。
	fs.TurnMu.Lock()
	if fs.TurnOps == nil {
		fs.TurnMu.Unlock()
		// 结算中/已被取走（与超时定时器竞态）：本条指令丢弃，回合照常推进
		log.Printf("fight: 325 op=%d 到达时本回合已结算，丢弃", cmd.OpID)
		return
	}
	if !opInList(fs.TurnOps, cmd.OpID) {
		fs.TurnMu.Unlock()
		log.Printf("fight: 325 op=%d 不在本回合操作者列表，忽略 uid=%d", cmd.OpID, sess.actor.State.UID)
		return
	}
	if _, dup := fs.TurnCmds[cmd.OpID]; dup {
		// 同 op 重复指令忽略：防重复熄角标/重复计数
		fs.TurnMu.Unlock()
		return
	}
	fs.TurnCmds[cmd.OpID] = cmd
	fs.TurnMu.Unlock()
	// 6,op 熄角标：每条 325 缓存后发（设计 §3.2/§4.4）
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("6,%d", cmd.OpID), false))
	// 集齐 → 结算
	s.maybeSettleTurn(sess, false)
}

// maybeSettleTurn 判断本回合是否到结算时机（集齐或超时），到则取走队列并
// 结算。force=true 为超时定时器路径。tryCompleteTurn 保证集齐与超时二者
// 只可能有一个真正结算。
func (s *Server) maybeSettleTurn(sess *session, force bool) {
	fs := sess.battle
	ops, cmds, due := fs.tryCompleteTurn(force)
	if !due {
		return
	}
	fs.stopTurnTimer()
	s.settleTurn(sess, ops, cmds)
}

// settleTurn 回合结算（T4.2 内核，设计 §3.3/§4.5）：
//
//	① 入口再查 Finishing：超时定时器与收场的竞态窗口收口（T4.1 遗留①，
//	   窗口良性——见 armTurnFightTimer 回调注释），已收场直接退出；
//	② 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4，与 defenseHandler
//	   同语义：置 FlagDefending，enemyTurn 读到后伤害减半）；
//	③ 操作者侧：按 66 列表顺序，每条缓存指令走 handler 注册表 Resolve →
//	   castPlan（composer 组流发包 + 落库），一条 CastPlan 一条 7…8；
//	④ 敌方全灭 → 胜利收场；逃跑标记 → 失败收场（保留 T4.1 检查位置：
//	   enemyTurn 之前，规格评审已判定优于指示）；
//	⑤ 敌方行动（enemyTurn）→ 玩家死亡 → 失败收场；
//	⑥ 防御标志收尾清除 → 17（等待指令结束，关 16,60 窗口）→ 20（整回合唯一
//	   一次，T4.1 遗留④决策：20 由 settleTurn 统一发送，composer 各条 7…8 均
//	   不带，Build/CheckSeq 失败不再造成 20 缺失）→ CD 表递减 + 42 技能CD 包
//	   （42 在 20 之后，设计 §4.5；Python 基线同款，否则客户端 cmd_bout_end
//	   会把刚设的值又减 1）→ 18/19/16 → 下一回合队列。
func (s *Server) settleTurn(sess *session, ops []int32, cmds map[int32]FightCmd) {
	fs := sess.battle
	if fs.Finishing {
		return // 收场竞态收口（T4.1 遗留①）：取走队列后战斗可能已收场
	}
	// 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4）
	for _, op := range ops {
		if _, got := cmds[op]; !got {
			fs.Ctx.SetFlag(op, FlagDefending)
			log.Printf("fight: 操作者 %d 超时未指令，按 defense 兜底", op)
		}
	}
	// 战斗客户端资源表：composer 白名单校验用（SkillID∈client_skill、
	// AddonID∈fight_status）。加载失败置 nil——castPlan 会逐条拒绝组流并
	// 记日志（回合照常推进，不死锁）；embed 内置表正常环境不会走到。
	tables, err := LoadFightTables()
	if err != nil {
		log.Printf("fight: 战斗资源表加载失败，本回合施法流将被跳过: %v", err)
		tables = nil
	}
	// 触发框架（#59）：回合开始的调度型触发——round 每回合、enter 首回合
	// 一次性（入场技保佑/瞩目先于本回合出手生效）。无登记单位时空转。
	s.fireScheduledTriggers(sess, tables)
	// 操作者侧执行顺序（设计块 B 规则 3）：非蓄力单位速度降序 → 蓄力单位速度
	// 降序；同速保 66 列表原序（稳定排序）。蓄力单位的指令在正常阶段只发姿势组
	// 并把释放计划压进 PendingCharges，真正出手在敌方行动之后（见
	// releasePendingCharges）。
	normalOps, chargeOps := fs.settleTurnOrder(ops, cmds)
	for _, op := range normalOps {
		if cmd, got := cmds[op]; got {
			s.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	for _, op := range chargeOps {
		if cmd, got := cmds[op]; got {
			s.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	// 敌方全灭检查
	alive := 0
	for _, e := range fs.Enemies {
		if e.HP > 0 {
			alive++
		}
	}
	if alive == 0 {
		s.FinishFight(sess, true) // 敌方全灭 = 胜利收场
		return
	}
	// 逃跑收场（T3.4 口径）：任一环节置 FlagEscapeRequested 即直接结束
	//（不记斩妖，设计 §3.2/§3.4）
	if fs.Ctx.HasFlag(int32(fs.PlayerUID), FlagEscapeRequested) {
		s.FinishFight(sess, false)
		return
	}
	// 敌方行动：每只活怪独立一条 7…8（设计 §3.3）
	s.enemyTurn(sess, tables)
	// 玩家死亡 → 失败收场（50,die+82 已由 markDies 追加进致死怪的组内）
	if fs.PlayerHP <= 0 {
		s.FinishFight(sess, false)
		return
	}
	// 蓄力释放（设计块 B 规则 3/4，基线 stub_login._charge_cmds flush 同款）：
	// 本回合全部动作（含敌方反击）播完后，按蓄力单位速度降序依次打出；释放前
	// 按当前 hp 剥掉已阵亡目标的行，整组打空则连 13/12 都不发、只留 51,self,xuli。
	// 时序在 17/20 之前——蓄力动作仍属本回合。
	if s.releasePendingCharges(sess, tables) {
		return // 释放导致收场（敌方全灭/玩家被尸爆打死），FinishFight 已处理
	}
	// 防御免伤标志回合收尾清除（设计 §3.2"回合收尾清除"，与回合推进同点）：
	// 本回合列表内全员清（含超时兜底置上的）
	for _, op := range ops {
		fs.Ctx.ClearFlag(op, FlagDefending)
	}
	// 17 等待指令结束：关 16,60 等待窗口（客户端 cmd_wait_cmd_end 置我方
	// ready=true），设计 §3.3 收尾序列首位、20 之前
	s.sendPacket(sess, buildFightMsgString("17", false))
	// 20 只在整回合全部动作（含敌方反击）之后发一次（设计 §4.5；哨兵保证
	// 同回合至多一条，见 sendBoutEndOnce）
	s.sendBoutEndOnce(sess, fs)
	// CD 表递减 + 42 技能CD 包（设计 §4.5：42 在 20 之后；Python 基线同款，
	// 先 20 再发避免客户端 cmd_bout_end(20) 把刚设的值又减 1。42 值取递减后
	// 的 CDLeft，与服务端 CDLeft、客户端显示逐回合同步）
	fs.Ctx.TickCDs()
	s.sendPendingCDs(sess)
	// 节奏缓冲①（对齐基线 _fight_round_tail sleep(0.9)，42 之后 _xk_tick 之前）：
	// 给客户端执行队列时间消化本回合动作与 normal_cmd_end 的回合 +1——客户端
	// 18,N 由协议层立即硬设而 +1 在队列尾部，无缓冲时 18,N 先到、+1 后执行，
	// 显示恒偏 +1（"第一回合直接跳到第三回合"根因，见 BattleState.TickGapDelay）。
	gapTick := fs.TickGapDelay
	if gapTick <= 0 {
		gapTick = fightTickGapDefault
	}
	time.Sleep(gapTick)
	// dot/控制回合结算（T4.6，设计 §4.7③；基线 stub_login._fight_round_tail
	// 末尾 _xk_tick 同款时序：20/42 之后、下一回合 18 之前）——跳伤、到期 51、
	// 控制解除都在这一步
	s.tickLingers(sess, tables)
	// tick 可能致死/全灭 → 补收场判定（基线 _xk_tick 末尾全灭补查同款：
	// 全灭检查在 tick 之前已跑过，毒伤打死最后一只/玩家必须在这里收口，
	// 否则"敌人都死完了还卡在战斗里"）
	if fs.PlayerHP <= 0 {
		s.FinishFight(sess, false) // 毒伤打死玩家 = 失败收场
		return
	}
	alive = 0
	for _, e := range fs.Enemies {
		if e.HP > 0 {
			alive++
		}
	}
	if alive == 0 {
		s.FinishFight(sess, true) // 毒伤打死最后一只 = 胜利收场
		return
	}
	// 下一回合推进：等客户端 324（draw_done）再发 66/18/19/16/6（2026-12-02
	// 跳回合终修）。客户端契约：演绎队列执行到桶尾 normal_cmd_end 时先发 324
	// 再 prepare_next_turn(+1)——此时发 18,N 硬设与 +1 结果一致（幂等覆盖），
	// 任何动画长度下都不跳号。固定 sleep（基线 0.9+0.4s 配方）只是近似，长
	// 动画回合仍跳（20:36 版本实测）；324 丢失由 DrawDoneWait 超时兜底。
	// 324 已先到（客户端队列短于 TickGap）时同步推进，否则挂定时器等。
	//
	// armedFor 护栏（2026-12-02 20:56 录像 T3→T4→T5 背靠背双推进实证）：
	// beginNextTurn 必须校验 fs.Turn 仍等于挂起时的回合号才 Turn++——同一
	// closedTurn 的多次触发（324/超时/竞态重复）只有第一次生效，"一次结算
	// 推进两回合、跳过整个 T4 的 17/20 结算"被构造性排除。
	armedFor := fs.Turn
	fs.TurnMu.Lock()
	ready := fs.DrawDoneEarly // 324 在结算前已到（先到场景）：结算后立即推进
	fs.DrawDoneEarly = false
	fs.NextTurnPending = !ready // 只有定时器等待路径才挂 pending（ready 内联推进不再残留）
	fs.PendingFor = armedFor
	pendingFor := armedFor
	fs.TurnMu.Unlock()
	if ready {
		log.Printf("fight: uid=%d turn=%d 324 先到，同步推进", sess.actor.State.UID, armedFor)
		s.beginNextTurn(sess, fs, armedFor)
		return
	}
	wait := fs.DrawDoneWait
	if wait <= 0 {
		wait = fightDrawDoneWaitDefault
	}
	fs.TurnMu.Lock()
	// 挂新定时器前先停旧的：上一回合的兜底定时器若残留，30s 后触发时会把
	// **下一回合**的 NextTurnPending 误当成自己的（全局 bool），清掉挂起标志
	// 后用旧 armedFor 推进被护栏拒绝 → 该回合既没推进也没重挂定时器 = 卡死。
	if fs.NextTurnTimer != nil {
		fs.NextTurnTimer.Stop()
	}
	fs.NextTurnTimer = time.AfterFunc(wait, func() {
		s.beginNextTurnIfPending(sess, fs, pendingFor)
	})
	fs.TurnMu.Unlock()
}

// beginNextTurnIfPending 定时器触发入口：pending 仍挂着（324 未抢先）才推进，
// take-once 与 HandleDrawDone 互斥。
func (s *Server) beginNextTurnIfPending(sess *session, fs *BattleState, armedFor int32) {
	fs.TurnMu.Lock()
	// 必须是"当前挂起的那个回合"的定时器才消费：旧定时器（未停干净/竞态）
	// 的 armedFor 与新 PendingFor 不同，直接作废，不清新回合的挂起标志。
	pending := fs.NextTurnPending && fs.PendingFor == armedFor
	if pending {
		fs.NextTurnPending = false
		// 超时兜底推进后，紧邻到达的 324 属于刚被超时跳过的回合（迟到信号），
		// 不是新回合的演绎完成——丢弃一次，避免下一回合结算误判 ready 跳回合。
		fs.IgnoreOneDrawDone = true
	}
	fs.TurnMu.Unlock()
	if pending {
		log.Printf("fight: uid=%d turn=%d 超时未收到 324，兜底推进", sess.actor.State.UID, armedFor)
		s.beginNextTurn(sess, fs, armedFor)
	}
}

// beginNextTurn 推进下一回合：Turn++ → 66 可操作列表重发 → 18/19/16,60 →
// 6 就绪帧 → beginTurn 复位哨兵/操作者队列 → 重新武装超时定时器。触发源：
// HandleDrawDone（324 精确同步）或 NextTurnTimer 超时兜底。
// 双重护栏：①armedFor——fs.Turn 必须仍等于挂起回合号才允许 Turn++（同一
// 回合的重复触发/并发触发只有第一次生效，Turn++ 在 TurnMu 锁内完成）；②
// Finishing/Active——收场竞态（等 324 期间逃跑/死亡）时静默放弃。
func (s *Server) beginNextTurn(sess *session, fs *BattleState, armedFor int32) {
	fs.TurnMu.Lock()
	if fs.Finishing || !fs.Active || fs.Turn != armedFor {
		fs.TurnMu.Unlock()
		return
	}
	fs.Turn++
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
	s.sendPacket(sess, buildFightMsgString(BuildFightOperatorCmd(fs.turnOperators()), false))
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn), false))
	s.sendPacket(sess, buildFightMsgString("19", false))
	s.sendPacket(sess, buildFightMsgString("16,60", false))
	// 16,60 之后重发所有存活操作者的 6 就绪帧（Python 基线 _fight_round_tail
	// 同款）：客户端收到才激活输入、玩家点技能才发 325。漏发则每回合客户端都
	// 卡"等待中"，我方全程零出手（真机 08:22 录像 10 回合零施法帧实证）。
	// 用当前 turnOperators()（已过滤死亡/被控），与开战段 sendReadyFrames 同一函数。
	s.sendReadyFrames(sess, fs.turnOperators())
	// 开启下一回合操作者队列并重新武装超时定时器
	fs.beginTurn()
	s.armTurnFightTimer(sess)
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

// releasePendingCharges 回合末释放本回合缓存的蓄力计划（设计块 B 规则 3/4，
// 基线 stub_login._charge_cmds flush 同款）：本回合全部动作（含敌方反击）
// 播完后，按蓄力单位**速度降序**依次打出。返回 true 表示释放过程中已收场
// （敌方全灭/玩家被尸爆打死），调用方须立即 return 不再发 17/20/tick。
//
// 释放前按当前 hp 校验（指令构造时目标还活着，敌方/宠物可能已经把它打倒）：
// 剥掉指向已阵亡单位的相关行；剥完组里没有任何「真打」（无负伤害行）时连
// 13/12 一起不发——13 是施法/攻击动画的唯一开关，留着就是对着尸体空挥一次；
// 51,self,xuli（撤蓄力状态与特效）必须留下，否则客户端蓄力角标永远挂着
// （基线 _charge_drop_dead_targets 注释同款）。
func (s *Server) releasePendingCharges(sess *session, tables *FightTables) bool {
	fs := sess.battle
	charges := fs.PendingCharges
	if len(charges) == 0 {
		return false
	}
	// 先取走清空：无论本次释放成功/失败/收场，蓄力计划都只属于本回合，
	// 跨回合残留会让上一回合的蓄力技在下一回合凭空打出。
	fs.PendingCharges = map[int32]*CastPlan{}
	// 清理"没有蓄力计划却挂着延时"的残留（招差术对非蓄力目标施放时写入的
	// chargeDelay 无意义，避免残留影响该目标未来的蓄力）。
	for id := range fs.Ctx.chargeDelay {
		if _, ok := charges[id]; !ok {
			fs.Ctx.ClearChargeDelay(id)
		}
	}
	if fs.PlayerHP <= 0 {
		return false // 玩家已阵亡：蓄力技作废（Python 玩家死亡直接 finish，不 flush）
	}
	ids := make([]int32, 0, len(charges))
	for id := range charges {
		ids = append(ids, id)
	}
	sort.SliceStable(ids, func(i, j int) bool {
		vi, _ := fs.Ctx.AttrOf(ids[i], "iSpeed")
		vj, _ := fs.Ctx.AttrOf(ids[j], "iSpeed")
		return vi > vj
	})
	for _, id := range ids {
		plan := charges[id]
		if plan == nil {
			continue
		}
		// 蓄力延时（招差术 142060：desc「使目标的施法蓄力延时+1」）：延时计数
		// >0 → 本回合不释放，计划保留到下一回合末（客户端 xuli 蓄力动画保持、
		// 51 不清），延时计数递减；消费后计划会随下一回合末再次进入本函数。
		if d := fs.Ctx.ConsumeChargeDelay(id); d > 0 {
			fs.PendingCharges[id] = plan
			log.Printf("fight: 蓄力延时 op=%d：本回合不释放（剩余延时 %d 回合）", id, d-1)
			continue
		}
		dropped := dropDeadChargeRows(fs, plan)
		if dropped > 0 {
			log.Printf("fight: 蓄力技 %s 延迟出手时目标已阵亡 -> 剥掉 %d 条打空包 op=%d",
				plan.SkillID, dropped, id)
		}
		if dropped > 0 && !planHasRealHit(plan) {
			// 只有「原本打得到、但目标已被打倒导致整组打空」才去 13/12：
			// 连 13/12 一起不发，只留 51,self,xuli 清蓄力状态（基线
			// _charge_drop_dead_targets 同款：dropped>0 且 !_group_hits_left）。
			// 纯状态/控制/治疗型蓄力技（如凌梦 142080 只挂冰封）本就没有伤害
			// 行，dropped==0 → 照常播施法动作，不能被误判成"空挥"。
			plan.NoCast = true
		}
		if !s.castPlan(sess, plan, tables) {
			// 组流失败：本计划不落库（与普通施法同口径，CD 已在施放阶段登记
			// 成功——姿势组已发，客户端已看到蓄力状态，不再回滚 CD）
			log.Printf("fight: 蓄力释放组流失败 op=%d skill=%s", id, plan.SkillID)
			continue
		}
		if fs.Finishing {
			return true
		}
		if fs.PlayerHP <= 0 {
			s.FinishFight(sess, false) // 释放触发的尸爆可能反噬玩家
			return true
		}
		alive := 0
		for _, e := range fs.Enemies {
			if e.HP > 0 {
				alive++
			}
		}
		if alive == 0 {
			s.FinishFight(sess, true) // 蓄力技打死最后一只 = 胜利收场
			return true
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
func (s *Server) resolveOperatorCmd(sess *session, cmd FightCmd, tables *FightTables) {
	fs := sess.battle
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
		if !s.castPlan(sess, &plans[i], tables) {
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
			fs.Turn, release.CasterID, release.SkillID)
	}
}

// sendPendingCDs 下发本回合 SetCD 登记过的 42 技能CD 包（设计 §4.5：42 在
// 20 之后；调用前 settleTurn 已 TickCDs，故值取递减后的 CDLeft——含 0，保留
// "42,uid,skill,0"完整信息）。发送集合只含本回合实际施放登记项（含 cd=0）：
// 双端在每次 20 同步整表减 1（客户端 cmd_bout_end / 服务端 TickCDs），历史
// 条目无需重发（Python 基线发整表绝对值覆盖是保守做法，两端口径见任务报告）。
// 通知项必在 cds 表中（同进退由 undoSetCD 保证），直接取值不设 ok 防御。
func (s *Server) sendPendingCDs(sess *session) {
	fs := sess.battle
	for _, n := range fs.Ctx.takeCDNotices() {
		left, _ := fs.Ctx.CDLeft(n.uid, n.skill)
		s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("42,%d,%s,%d", n.uid, n.skill, left), false))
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
func (s *Server) tickLingers(sess *session, tables *FightTables) *CastPlan {
	fs := sess.battle
	if len(fs.Ctx.Lingers) == 0 {
		return nil
	}
	// 快照递减 + 跳伤/跳血求值（不写 ctx——写回以 tick 包成功下发为前提，同进退）
	type tickItem struct {
		lt     LingerTick
		rounds int32 // 递减后的剩余回合
		val    int32 // 本跳伤害（负意图）/治疗值
		pct    int32
		hasVal bool
		heal   bool // hot 回血
		mp     bool // hot 回蓝（镜天持续回法力，纯回蓝模式）
		mpVal  int32
		mpPct  int32
		hasMp  bool // 与 heal 同帧的回蓝行（MPFormula）
	}
	items := make([]tickItem, 0, len(fs.Ctx.Lingers))
	convertItems := make([]tickItem, 0, len(fs.Ctx.Lingers)) // 本跳需按 heal ratio 转化的 dot
	acc := map[int32]int32{}                                 // 本回合各目标已累计扣减（同目标多 dot 顺序结算）
	for _, lt := range fs.Ctx.Lingers {
		// 施法者归属回填（设计块 D）：登记点 applyDotState 只冻结环境快照，
		// 施法者/技能 id 由 skillHandler 写进公式 scope 的 __caster/__skillid；
		// 这里首次 tick 回填到 LingerTick（回合引擎是这些字段的唯一写者，
		// 不依赖效果引擎改动）。
		if lt.Owner == 0 {
			if cid := lt.Scope["__caster"]; cid != 0 {
				lt.Owner = int32(cid)
			}
		}
		it := tickItem{lt: lt, rounds: lt.Rounds - 1}
		if lt.Formula != "" {
			if lt.RestoreMP {
				// 持续回蓝（镜天 desc「持续回复 (q+3273)/4 法力」）：5 行 + 15 iMpPercent
				if mp, maxMP, ok := fs.Ctx.MPInfoOf(lt.Target); ok {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						remain := int64(mp) + int64(v)
						if remain > int64(maxMP) {
							remain = int64(maxMP)
						}
						it.val = int32(v)
						it.pct = int32(remain * 100 / int64(maxMP))
						it.hasVal = true
						it.mp = true
					}
				}
			} else if lt.Heal {
				if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp >= 0 {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						remain := int64(hp) + int64(v)
						if remain > int64(maxHP) {
							remain = int64(maxHP)
						}
						it.val = int32(v)
						it.pct = int32(remain * 100 / int64(maxHP))
						it.hasVal = true
						it.heal = true
						// 同帧回蓝（镜天 142070：heal_from_value + restore_mp_from_value
						// 共用同一条 Linger）——hp 行后紧跟 mp 行。
						if lt.MPFormula != "" {
							if mp, maxMP, ok2 := fs.Ctx.MPInfoOf(lt.Target); ok2 {
								if mv, err2 := evalSkillExpr(lt.MPFormula, lt.Scope); err2 == nil && mv > 0 {
									rm := int64(mp) + int64(mv)
									if rm > int64(maxMP) {
										rm = int64(maxMP)
									}
									it.mpVal = int32(mv)
									it.mpPct = int32(rm * 100 / int64(maxMP))
									it.hasMp = true
								}
							}
						}
					}
				}
			} else if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp > 0 {
				v := int64(0)
				if base, ok := lt.Scope["__base"]; ok && base > 0 {
					v = int64(base)
				} else {
					x, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err != nil {
						log.Printf("fight: tick 公式求值失败 target=%d state=%s: %v", lt.Target, lt.Key, err)
					}
					v = int64(x)
				}
				if v > 0 {
					if lt.Layers > 1 {
						v *= int64(lt.Layers)
					}
					if lt.Mult > 1 {
						v = int64(math.Round(float64(v) * lt.Mult))
					}
					if v > int64(skillMaxDamage) {
						v = int64(skillMaxDamage)
					}
					dmg := int32(v)
					acc[lt.Target] += dmg
					remain := hp - acc[lt.Target]
					if remain < 0 {
						remain = 0
					}
					it.val = dmg
					it.pct = int32(int64(remain) * 100 / int64(maxHP))
					it.hasVal = true
					// 实际跳伤累计（设计块 D 口径 A）：本跳伤害立即按 heal 段
					// ratio 结算转化治疗（不再等到期一次结——用户实测口径：
					// 每次回合末的持续伤害都应即时回复己方 30%）。
					it.lt.DealtTotal += int64(dmg)
					convertItems = append(convertItems, it)
				}
			}
		}
		// F 块取证日志（设计块 F 第 5 步，定位 327→654 翻倍 / 提前传染）：
		// 打印本跳全部输入输出——__base 冻结值、层数、递增乘数、剩余回合、
		// 本次跳伤。默认开启供 Lead 重编译复跑定位；定位完成后置 false 保留开关。
		if fightTickDebug {
			log.Printf("fight: [tickdbg] key=%s target=%d layers=%d mult=%.2f rounds=%d->%d base=%d dealt=%d heal=%v spread=%v instant=%v val=%d hasVal=%v",
				it.lt.Key, it.lt.Target, it.lt.Layers, it.lt.Mult,
				it.lt.Rounds, it.rounds, it.lt.Scope["__base"],
				it.lt.DealtTotal, it.lt.Heal, it.lt.Spread, lt.InstantSettled, it.val, it.hasVal)
		}
		items = append(items, it)
	}
	// 到期键集合（同键多项一起到期/共存续期——同键叠层属 M5，此处按键归并）
	type lingerKey struct {
		t int32
		k string
	}
	expired := map[lingerKey]bool{}
	for _, it := range items {
		if it.rounds <= 0 {
			expired[lingerKey{it.lt.Target, it.lt.Key}] = true
		}
	}
	if fightTickDebug && len(expired) > 0 {
		keys := make([]string, 0, len(expired))
		for k := range expired {
			keys = append(keys, fmt.Sprintf("%d/%s", k.t, k.k))
		}
		sort.Strings(keys)
		log.Printf("fight: [tickdbg] expired=%v", keys)
	}
	plan := CastPlan{CasterID: fs.Ctx.Lingers[0].Target, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{}}, Tick: true} // CasterID 仅过日志/占位，不上线（ComposeTick 不消费：无 11/12/13）
	g := &plan.Groups[0]
	for _, it := range items { // 跳伤/跳血行：4 行 + 15 血条（hit=true 进 3 受击）
		if it.hasVal {
			v := -it.val
			if it.heal || it.mp {
				v = it.val
			}
			kind, prop := "hp", "iHpPercent"
			if it.mp {
				kind, prop = "mp", "iMpPercent"
			}
			g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: v, Kind: kind, Hit: true})
			g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: prop, Value: it.pct})
			// 与 heal 同帧的回蓝行（镜天：每回合 hp 行 + mp 行各一条）
			if it.hasMp {
				g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: it.mpVal, Kind: "mp", Hit: true})
				g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iMpPercent", Value: it.mpPct})
			}
		}
	}
	// 每跳转化治疗（星落 30% 口径）：本回合末每一次持续伤害都即时按 heal 段
	// ratio 回复己方血量最少单位（用户实测口径："回合末也要回复己方血量"）；
	// 施放回合的即时首跳已由施放时 heal 段结算，两处相加即「直接+持续伤害
	// 的 30%」。治疗目标按 heal 段声明解析（count:1，血量百分比最低的 1 个）。
	for _, it := range convertItems {
		if amount := s.dotConvertHeal(fs, g, it.lt, int64(it.val)); amount > 0 && fightTickDebug {
			log.Printf("fight: [tickdbg] 本跳转化 key=%s target=%d dmg=%d heal=%d",
				it.lt.Key, it.lt.Target, it.val, amount)
		}
	}
	type renewal struct {
		t, rounds int32
		k         string
	}
	var renewals []renewal
	seen := map[lingerKey]int{}
	for _, it := range items { // 存活项续期 50（同键多项取最大剩余回合）
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] {
			continue
		}
		if i, ok := seen[k]; ok {
			if it.rounds > renewals[i].rounds {
				renewals[i].rounds = it.rounds
			}
			continue
		}
		seen[k] = len(renewals)
		renewals = append(renewals, renewal{t: it.lt.Target, k: it.lt.Key, rounds: it.rounds})
	}
	cleared := map[lingerKey]bool{}
	for _, it := range items { // 到期项 51 清除行（同键去重；无映射跳行）
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] && !cleared[k] {
			cleared[k] = true
			if wire, ok := statusWireKey(it.lt.Key); ok {
				g.Addons = append(g.Addons, AddonRow{Target: it.lt.Target, Key: wire, Clear: true})
			}
		}
	}
	// 到期传染（风魂 Spread）：给随机另一只活怪重新登记同名 dot（3 回合）
	spreadRows := []LingerTick{}
	for _, it := range items {
		if expired[lingerKey{it.lt.Target, it.lt.Key}] && it.lt.Spread && it.lt.Formula != "" {
			if fid := s.randomAliveEnemy(fs, it.lt.Target); fid != 0 {
				// F 块取证日志（设计块 F 第 5 步）：传染登记点——"源还剩 4 回合
				// 就传染"的提前传染只能从这里或 expired 集合的判定差异产生。
				if fightTickDebug {
					log.Printf("fight: [tickdbg] spread key=%s from=%d(rounds=%d) to=%d rounds=3 dealt=%d",
						it.lt.Key, it.lt.Target, it.lt.Rounds, fid, it.lt.DealtTotal)
				}
				if wire, ok := statusWireKey(it.lt.Key); ok {
					bt := int32(3)
					g.Addons = append(g.Addons, AddonRow{Target: fid, Key: wire, Bout: &bt})
				}
				scope := copyScope(it.lt.Scope)
				spreadRows = append(spreadRows, LingerTick{Target: fid, Key: it.lt.Key,
					Formula: it.lt.Formula, Rounds: 3, Scope: scope, Heal: it.lt.Heal,
					Owner: it.lt.Owner})
			}
		}
	}
	for _, r := range renewals { // 存活项续期 50（无映射跳行）
		if wire, ok := statusWireKey(r.k); ok {
			bt := r.rounds
			g.Addons = append(g.Addons, AddonRow{Target: r.t, Key: wire, Bout: &bt})
		}
	}
	if !s.castPlan(sess, &plan, tables) {
		return nil // 组流失败：登记项原样保留，下回合重试
	}
	// 写回：移除到期项（状态表/控制标记/嘲讽同步清）、存活项递减后的剩余回合、
	// growth 递增后的乘数；登记传染项。
	kept := make([]LingerTick, 0, len(items)+len(spreadRows))
	for _, it := range items {
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] {
			fs.Ctx.RemoveState(it.lt.Target, it.lt.Key)
			if it.lt.Flag == FlagTaunted {
				// 嘲讽不经 traits 映射，到期显式清关系与标记
				fs.Ctx.ClearFlag(it.lt.Target, FlagTaunted)
				fs.Ctx.ClearTaunt(it.lt.Target)
			}
			// 状态表权威重算控制标记（2026-12-02）：修两类录像实证缺陷——
			// ① heal/buff 类 linger Flag 为空，镜天/雪衣 untargetable 到期不清
			//  （玩家永久不可被选中 → 敌方全员空过，18-59-07 回合 5-23 实证）；
			// ② 同键多 linger 叠加时旧者到期误清存活项标记。
			// RecomputeFlags 按（剩余状态 × 原语）重算，同标记的其它状态仍存活
			// 则保留标记（T4.6 遗留 TODO 收口的最终口径）。
			fs.Ctx.RecomputeFlags(it.lt.Target)
			continue
		}
		nk := it.lt
		nk.Rounds = it.rounds
		if nk.Growth > 1 {
			if nk.Mult <= 1 {
				nk.Mult = nk.Growth
			} else {
				nk.Mult *= nk.Growth
			}
		}
		kept = append(kept, nk)
	}
	kept = append(kept, spreadRows...)
	fs.Ctx.Lingers = kept
	return &plan
}

// fightTickDebug 回合尾 DOT 跳伤取证日志开关（设计块 F 第 5 步）：打印每个
// Linger 的 key/target/layers/mult/rounds/__base、到期集合与传染登记点，用于
// 定位实战 "327→654 翻倍" 与 "风魂提前传染"。取证已完成（根因=挽歌叠层/层数
// 显示，见 22:43 真机验证），置 false 关闭；保留开关供后续复核。
var fightTickDebug = false

// dotConvertHeal DOT 到期转化治疗（星落 30% 口径 A，设计块 D）：
// 该 DOT 到期最后一跳时，按**施放技能 heal 段的 ratio** 对 tick 累计跳伤
// （lt.DealtTotal）结算一次转化治疗，追加 4 正行 + 15 iHpPercent 到 tick 组 g。
// 治疗目标按 heal 段目标声明解析（数据 count:1 = 血量百分比最低的 1 个己方），
// 出任何一环缺失（无施法者/无技能/无 ratio/无目标）都返回 0 不产行。
// 返回实际治疗量（0=无转化）。
func (s *Server) dotConvertHeal(fs *BattleState, g *ActionGroup, lt LingerTick, dmg int64) int64 {
	if dmg <= 0 || lt.Owner == 0 || lt.Scope == nil {
		return 0
	}
	sid := lt.Scope["__skillid"]
	if sid == 0 {
		return 0
	}
	data, err := LoadSkillData()
	if err != nil {
		return 0
	}
	skillID := strconv.FormatUint(sid, 10)
	var ratio float64
	var spec *targetSpec
	found := false
	for _, def := range data.EffectDefsOf(skillID) {
		if def.Type != "heal" {
			continue
		}
		r, ok := effFloat(def.Params, "ratio")
		if !ok || r <= 0 {
			continue
		}
		ratio = r
		if m, ok := def.Params["target"].(map[string]any); ok {
			spec = parseTargetSpec(m)
		}
		found = true
		break
	}
	if !found {
		return 0
	}
	amount := int64(math.Round(float64(dmg) * ratio))
	if amount <= 0 {
		return 0
	}
	targets := resolveTargets(fs.Ctx, spec, lt.Owner, 0, 0)
	if len(targets) == 0 {
		return 0
	}
	// 单目标结算（heal 段 count:1 口径）：数据缺 count 时也只治排序首位，
	// 不放大成"每个己方各发全额"（实测 392→两个单位各 392 的缺陷口径）。
	e := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{Caster: lt.Owner, SkillID: skillID}}
	return e.emitHeal(targets[0], amount, true)
}

// randomAliveEnemy 随机一只与 exclude 不同的活怪（风魂传染用）。
func (s *Server) randomAliveEnemy(fs *BattleState, exclude int32) int32 {
	cands := []int32{}
	for _, e := range fs.Enemies {
		if e.ID != exclude && e.HP > 0 {
			cands = append(cands, e.ID)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}

// castPlan 单条 CastPlan 的下发（composer 唯一出口，设计 §4.5——handler 与
// 敌方 AI 都不允许直接拼字节）：markDies 补死亡结算 → ComposeCast/ComposeTick
// （Tick 计划走无施法动作壳）组流 → CheckSeq 守卫 → 发包 → applyPlan 数值落库。
// 组流/守卫失败只记日志跳过本条且不落库（保证"客户端看到的流"与"服务端状态"
// 同进退），其余操作者与回合收尾不受单条废计划阻断。返回是否成功下发。
func (s *Server) castPlan(sess *session, plan *CastPlan, tables *FightTables) bool {
	markDies(sess.battle, plan)
	// tick 壳计划走 ComposeTick（无 11/12/13 壳，基线 _xk_tick 同款）；
	// 白名单/序列守卫/落库与其余步骤两路完全一致（composer 唯一出口不破）。
	compose := ComposeCast
	switch {
	case plan.Tick:
		compose = ComposeTick // tick 壳计划（dot/hot 回合结算，无 11/12/13）
	case plan.NoCast:
		compose = ComposePose // 蓄力姿势组 / 打空释放组（无 11/12/13）
	}
	cmds, err := compose(plan, tables)
	if err != nil {
		log.Printf("fight: CastPlan 组流失败 caster=%d skill=%s: %v", plan.CasterID, plan.SkillID, err)
		return false
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		log.Printf("fight: 序列守卫失败 caster=%d: %v", plan.CasterID, err)
		return false
	}
	s.sendPacket(sess, BuildFightMsg(cmds, false))
	applyPlan(sess.battle, plan)
	// 触发框架（#59）：cast 事件——非壳计划发射后对施法者触发（玩家/灵兽/
	// 敌方统一覆盖；悔梦/沉梦「使用特定技能时」口径）。壳计划（dot/hot tick、
	// on_death/触发自身）不重入，防 trigger→cast→trigger 无限链。
	if !plan.Tick {
		s.fireStandaloneTriggers(sess, tables, plan.CasterID, TriggerMeta{Skill: plan.SkillID}, TriggerCast)
	}
	// M5 死亡后置钩子：on_death 状态触发（尸爆爆炸/玄火针复活）+ 死亡单位
	// 状态/标记/挂账清理。递归深度 3 防连环尸爆死循环。
	died := planDiedIDs(plan)
	if len(died) > 0 {
		s.runOnDeath(sess, tables, died, 1)
	}
	return true
}

// planDiedIDs 收集计划内全部死亡单位（去重）。
func planDiedIDs(plan *CastPlan) []int32 {
	seen := map[int32]bool{}
	out := []int32{}
	for _, g := range plan.Groups {
		for _, d := range g.Dies {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// runOnDeath 死亡单位的 on_death 状态触发（M5）：尸爆 AoE 爆炸、玄火针复活。
// 语义权威：skills.json 131100/163050 _why（on_death 嵌套效果，公式在登记时
// 已解析；scope 取登记时的 __scope 快照——尸爆伤害来自施法者属性而非尸体）。
func (s *Server) runOnDeath(sess *session, tables *FightTables, died []int32, depth int) {
	if depth > 3 {
		return // 连环尸爆深度保险
	}
	fs := sess.battle
	for _, fid := range died {
		// 收集死亡单位身上的 on_death 声明 + 触发框架的 leave/death 声明（#59：
		// 灵兽离场只有死亡一条路——leave 效果在清场前收集、与 death 同组先后触发）
		defs := []Effect{}
		var scope map[string]uint64
		for _, st := range fs.Ctx.StatesOf(fid) {
			if raw, ok := st.Params["on_death"].([]any); ok {
				defs = append(defs, effectsFromJSON(raw)...)
			}
			if sc, ok := st.Params["__scope"].(map[string]uint64); ok && scope == nil {
				scope = sc
			}
		}
		trigLeave := fs.Ctx.TriggersOf(fid, TriggerLeave)
		trigDeath := fs.Ctx.TriggersOf(fid, TriggerDeath)
		// 特化钩子资格（#62）：重生/同仇敌忾持有者也进结算（数据管道不为
		// 这些组挂 trigger defs，钩子自带几率掷骰）
		special := fs.summonHasGroup(fid, "495", "375", "385")
		// 死亡单位清场：状态/标记/嘲讽/挂账（复活由 on_death 效果重新加血，
		// 51,die 行在 revive 内产出）
		cleanupDead(fs, fid)
		if len(defs) == 0 && len(trigLeave) == 0 && len(trigDeath) == 0 && !special {
			continue
		}
		force, order := int32(1), fightSelfOrder
		if p, ok := fs.Ctx.positions[fid]; ok {
			force = p.force
			order = p.order
		}
		if scope == nil {
			scope = map[string]uint64{}
		}
		g := &ActionGroup{}
		env := &EffectEnv{Caster: fid, SkillID: "on_death", Scope: scope, CmdForce: force, CmdOrder: order}
		if len(defs) > 0 {
			if err := runEffectDefs(fs.Ctx, g, defs, env); err != nil {
				log.Printf("fight: on_death 结算失败 fid=%d: %v", fid, err)
			}
		}
		// 触发框架（#59）：leave 先于 death（同组先后，注记口径），效果内
		// 自带目标寻址，缺省指向自身
		te := &engine{ctx: fs.Ctx, g: g, env: env}
		te.fireTriggers(TriggerLeave, fid, TriggerMeta{})
		te.fireTriggers(TriggerDeath, fid, TriggerMeta{})
		// 特化钩子（#62）：重生（495 几率递减复活）→ 同仇敌忾（375/385
		// 替补真实上场，62/15/66 三件套独立发包，设计 §6.9）
		revived := summonChongsheng(fs, fid, g, env)
		if len(g.Rows) > 0 || len(g.Addons) > 0 || len(g.Percents) > 0 {
			plan := CastPlan{CasterID: fid, SkillID: tickShellSkillID, Force: force, Order: order,
				Groups: []ActionGroup{*g}, Tick: true}
			s.castPlan(sess, &plan, tables) // 递归：嵌套致死再触发 runOnDeath
		}
		if !revived {
			s.summonReinforcement(sess, tables, fid)
		}
	}
}

// cleanupDead 死亡单位清场（状态表/控制标记/嘲讽/Linger/吸收池成员移除）。
func cleanupDead(fs *BattleState, fid int32) {
	for _, st := range append([]*activeState{}, fs.Ctx.StatesOf(fid)...) {
		fs.Ctx.RemoveState(fid, st.Key)
	}
	fs.Ctx.flags[fid] = map[string]bool{}
	fs.Ctx.ClearTaunt(fid)
	kept := fs.Ctx.Lingers[:0]
	for _, lt := range fs.Ctx.Lingers {
		if lt.Target != fid {
			kept = append(kept, lt)
		}
	}
	fs.Ctx.Lingers = kept
	for key, pool := range fs.Ctx.ShieldPools() {
		if pool.Members[fid] {
			delete(pool.Members, fid)
			if len(pool.Members) == 0 {
				fs.Ctx.RemoveShieldPool(key)
			}
		}
	}
}

// markDies 引擎侧死亡结算（设计 §4.2：Dies/82 归回合引擎，handler 只产出
// 伤害行）：把本计划各动作组内被打死的单位补进该组 Dies——同组负伤害由计划
// 行保证，15 血条 0 击杀时 handler 已算 0（否则 composer 自动补），三条件
// 由 composer 校验后产出 50,die + 82。只读 BattleState 当前血量、只写
// plan.Groups[].Dies，不触碰战斗状态（落库归 applyPlan）。
func markDies(fs *BattleState, plan *CastPlan) {
	for gi := range plan.Groups {
		g := &plan.Groups[gi]
		delta := map[int32]int32{}
		neg := []int32{}
		for _, r := range g.Rows {
			if r.Kind != "hp" {
				continue
			}
			delta[r.Target] += r.Value
			if r.Value < 0 && !hasI32(neg, r.Target) {
				neg = append(neg, r.Target)
			}
		}
		for _, t := range neg {
			if hasI32(g.Dies, t) {
				continue
			}
			hp, _, ok := fs.HPInfo(t)
			if ok && hp+delta[t] <= 0 {
				g.Dies = append(g.Dies, t)
			}
		}
	}
}

// applyPlan 把 CastPlan 的数值行落库到 BattleState：目标为玩家写
// PlayerHP/PlayerMP，为灵兽写回 SummonInstance.HP/MP（T7 M1：灵兽真掉血，
// 与 HPInfo/S2C 406 的实例 HP 一致），否则查 Enemies 写对应字段。
// 法宝无血蓝字段，不落库（固定 1/1）。血/蓝钳 0 下限兜底状态非负（计划行
// 数值与 15 百分比的一致性由 handler/markDies 保证，这里只管状态）。
func applyPlan(fs *BattleState, plan *CastPlan) {
	uid := int32(fs.PlayerUID)
	for _, g := range plan.Groups {
		for _, r := range g.Rows {
			if r.Target == uid {
				switch r.Kind {
				case "hp":
					fs.PlayerHP += r.Value
					if fs.PlayerHP < 0 {
						fs.PlayerHP = 0
					}
				case "mp":
					fs.PlayerMP += r.Value
					if fs.PlayerMP < 0 {
						fs.PlayerMP = 0
					}
				}
				continue
			}
			if s := fs.summonByID(r.Target); s != nil {
				switch r.Kind {
				case "hp":
					v := int32(s.HP) + r.Value
					if v < 0 {
						v = 0
					}
					s.HP = uint32(v)
				case "mp":
					v := int32(s.MP) + r.Value
					if v < 0 {
						v = 0
					}
					s.MP = uint32(v)
				}
				continue
			}
			for _, e := range fs.Enemies {
				if e.ID != r.Target {
					continue
				}
				switch r.Kind {
				case "hp":
					e.HP += r.Value
					if e.HP < 0 {
						e.HP = 0
					}
				case "mp":
					e.MP += r.Value
					if e.MP < 0 {
						e.MP = 0
					}
				}
			}
		}
	}
}

// enemyPickTarget 敌方出手目标选择（设计事实：战斗中法宝不可被攻击——
// 法宝永不进候选；候选 = 玩家 + 存活灵兽）：
// 嘲讽改向 > 存活候选随机（封印/隐身过滤），无候选返回 0（怪空过）。
func (s *Server) enemyPickTarget(fs *BattleState, enemyID int32) int32 {
	if by, ok := fs.Ctx.TauntBy(enemyID); ok {
		// 嘲讽者必须存活且可选，否则回落候选池
		if hp, _, ok2 := fs.Ctx.HPInfoOf(by); ok2 && hp > 0 && !fs.Ctx.HasFlag(by, FlagUntargetable) {
			return by
		}
	}
	cands := []int32{}
	pid := int32(fs.PlayerUID)
	if hp, _, ok := fs.Ctx.HPInfoOf(pid); ok && hp > 0 && !fs.Ctx.HasFlag(pid, FlagUntargetable) {
		cands = append(cands, pid)
	}
	for _, sid := range fs.Ctx.SummonIDs() {
		if hp, _, ok := fs.Ctx.HPInfoOf(sid); ok && hp > 0 && !fs.Ctx.HasFlag(sid, FlagUntargetable) {
			cands = append(cands, sid)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}

// enemyTurn 敌方行动（T4.2 重写 + M5 扩展）：每只活怪独立一条 7…8 消息
// （casterID=怪 eid 各异——修复"敌方只有一人动作"根因）。走 composer 唯一出口
// （设计 §4.5）：敌方 AI 出手本质也是一次施法计划。M5 语义：
//   - 目标改向：怪被嘲讽（FlagTaunted）时强制打 tauntBy 记录的嘲讽者；
//   - 目标池 = 玩家 + 存活灵兽随机（法宝按设计不可被攻击，永不入选；
//     封印/隐身过滤），无候选则怪空过；
//   - 伤害经 emitDamage 咽喉（无敌/同袍/蚩尤之力/苦行/护持/吸血蛊/太上法身/
//     不屈全收口）；防御减半保留。
//
// 玩家被打死：该怪组内由 markDies 补 50,die+82（负伤害/3 受击/血条 0 同组已
// 满足，设计 §3.3），死亡后余怪不再出手，失败收场判定归 settleTurn。
// 返回实际下发的 CastPlan（测试 oracle 回环用，生产忽略）。
func (s *Server) enemyTurn(sess *session, tables *FightTables) []*CastPlan {
	fs := sess.battle
	defending := fs.Ctx.HasFlag(int32(fs.PlayerUID), FlagDefending)
	sent := []*CastPlan{}
	for _, e := range fs.Enemies {
		if e.HP <= 0 {
			continue
		}
		// 封印控制（①修复：冰封术/凌梦冰冻的敌人仍可行动）：applyControl 给
		// 被封印目标置 FlagNoAct（cannot_act，Linger 到期由 tickLingers 清），
		// 操作者侧 turnOperators 已按它过滤，敌方行动此前漏查——被 seal 的怪
		// 照常出手。本回合无法行动 = 整条跳过（不出手、不空挥）。
		if fs.Ctx.HasFlag(e.ID, FlagNoAct) {
			continue
		}
		target := s.enemyPickTarget(fs, e.ID)
		if target == 0 {
			continue // 玩家被封印且灵兽不可选：怪空过
		}
		dmg := int64(float64(fightEnemyATK) * (enemyDmgMin + (enemyDmgMax-enemyDmgMin)*rand.Float64()))
		if defending {
			dmg /= 2
		}
		// M5：伤害走咽喉（含护持转移/吸收池/不屈免死）
		g := &ActionGroup{}
		env := &EffectEnv{Caster: e.ID, SkillID: enemyAttackSkillID}
		eng := &engine{ctx: fs.Ctx, g: g, env: env}
		eng.emitDamage(target, dmg, true)
		if len(g.Rows) == 0 {
			continue // 全免（无敌/吸完）：不出手
		}
		plan := CastPlan{
			CasterID: e.ID,
			SkillID:  enemyAttackSkillID,
			Force:    1,
			Order:    fightSelfOrder,
			Groups:   []ActionGroup{*g},
		}
		if s.castPlan(sess, &plan, tables) {
			sent = append(sent, &plan)
		}
		if fs.PlayerHP <= 0 {
			break // 玩家已死，失败收场，余怪不再出手
		}
	}
	return sent
}
