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
	"time"

	"fs2server/fightbuilder"
)

// fightTurnTimeoutDefault 操作者收集超时（设计 §4.4：30s 超时按 defense 兜底）。
// BattleState.TurnTimeout<=0 时生效；测试注入短阈值避免真等。
const fightTurnTimeoutDefault = 30 * time.Second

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
// 灵兽后（Ctx 登记 UnitSummon 的单位，fighter_id 升序保证稳定），再后是
// 出战法宝（Ctx 登记 UnitFabao；T7 C2 让客户端拿到 op 才能发 325）；
// 带控制标记（FlagNoAct）的单位不在列表。存活判定：HPInfoOf 查得到且 hp<=0
// 视为死亡（灵兽血量源 §5.5 接入，查不到的单位视作存活；法宝固定 1/1）。
// Ctx 不判 nil（T4.1 遗留②口径统一）：StartFight 在赋 sess.battle 前完成
// 登记，「battle 可见 ⇒ Ctx 就绪」是全局不变量，零散 nil 防御已去除。
func (fs *BattleState) turnOperators() []int32 {
	ops := []int32{int32(fs.PlayerUID)}
	// 灵兽、法宝共用同一套过滤口径（被控/死亡不入 66）；分段遍历保证
	// 顺序稳定：玩家 → 灵兽（id 升序）→ 法宝（编码 id 升序）。
	for _, ids := range [][]int32{fs.Ctx.SummonIDs(), fs.Ctx.FabaoIDs()} {
		for _, id := range ids {
			if fs.Ctx.HasFlag(id, FlagNoAct) {
				continue
			}
			if hp, _, ok := fs.Ctx.HPInfoOf(id); ok && hp <= 0 {
				continue
			}
			ops = append(ops, id)
		}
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
	fs.TurnMu.Unlock()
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
	// 操作者侧（玩家先、灵兽后，设计 §3.3）
	for _, op := range ops {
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
	// 防御免伤标志回合收尾清除（设计 §3.2"回合收尾清除"，与回合推进同点）：
	// 本回合列表内全员清（含超时兜底置上的）
	for _, op := range ops {
		fs.Ctx.ClearFlag(op, FlagDefending)
	}
	// 17 等待指令结束：关 16,60 等待窗口（客户端 cmd_wait_cmd_end 置我方
	// ready=true），设计 §3.3 收尾序列首位、20 之前
	s.sendPacket(sess, buildFightMsgString("17", false))
	// 20 只在整回合全部动作（含敌方反击）之后发一次（设计 §4.5）
	s.sendPacket(sess, buildFightMsgString("20", false))
	// CD 表递减 + 42 技能CD 包（设计 §4.5：42 在 20 之后；Python 基线同款，
	// 先 20 再发避免客户端 cmd_bout_end(20) 把刚设的值又减 1。42 值取递减后
	// 的 CDLeft，与服务端 CDLeft、客户端显示逐回合同步）
	fs.Ctx.TickCDs()
	s.sendPendingCDs(sess)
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
	// 下一回合
	fs.Turn++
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
	for i := range plans {
		if !s.castPlan(sess, &plans[i], tables) {
			// 组流失败：本计划不落库，CD 登记与待发 42 一并回滚（技能没施放
			// 成功就不留 CD，双端认知不分叉）
			fs.Ctx.undoSetCD(plans[i].CasterID, plans[i].SkillID)
		}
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
	}
	items := make([]tickItem, 0, len(fs.Ctx.Lingers))
	acc := map[int32]int32{} // 本回合各目标已累计扣减（同目标多 dot 顺序结算）
	for _, lt := range fs.Ctx.Lingers {
		it := tickItem{lt: lt, rounds: lt.Rounds - 1}
		if lt.Formula != "" {
			if lt.Heal {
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
				}
			}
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
	plan := CastPlan{CasterID: fs.Ctx.Lingers[0].Target, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{}}, Tick: true} // CasterID 仅过日志/占位，不上线（ComposeTick 不消费：无 11/12/13）
	g := &plan.Groups[0]
	for _, it := range items { // 跳伤/跳血行：4 行 + 15 血条（hit=true 进 3 受击）
		if it.hasVal {
			v := -it.val
			if it.heal {
				v = it.val
			}
			g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: v, Kind: "hp", Hit: true})
			g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iHpPercent", Value: it.pct})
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
				if wire, ok := statusWireKey(it.lt.Key); ok {
					bt := int32(3)
					g.Addons = append(g.Addons, AddonRow{Target: fid, Key: wire, Bout: &bt})
				}
				scope := copyScope(it.lt.Scope)
				spreadRows = append(spreadRows, LingerTick{Target: fid, Key: it.lt.Key,
					Formula: it.lt.Formula, Rounds: 3, Scope: scope})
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
			if it.lt.Flag != "" {
				fs.Ctx.ClearFlag(it.lt.Target, it.lt.Flag)
				if it.lt.Flag == FlagTaunted {
					fs.Ctx.ClearTaunt(it.lt.Target)
				}
			}
			if it.lt.Flag == FlagNoAct || it.lt.Flag == FlagUntargetable {
				// 同标记的其它状态仍存活则保留标记（T4.6 遗留 TODO 收口）
				keep := false
				for _, o := range items {
					if o.lt.Target == it.lt.Target && !expired[lingerKey{o.lt.Target, o.lt.Key}] && o.lt.Flag == it.lt.Flag {
						keep = true
						break
					}
				}
				if keep {
					fs.Ctx.SetFlag(it.lt.Target, it.lt.Flag)
				}
			}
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
	if plan.Tick {
		compose = ComposeTick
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
