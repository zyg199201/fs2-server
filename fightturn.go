package fs2server

// fightturn.go —— 操作者队列：一回合多个操作者（玩家 + 灵兽）（设计 §4.4，
// Task 4.1）。手册 §7.2 的"玩家指令缓存等灵兽"机制，作为引擎通用能力实现：
// 按 66 列表驱动，不写死"只有一个玩家"。
//
// 流程：66 可操作列表 = 玩家 + 存活参战灵兽（读 Flags，被控单位不在列表）；
// 每收到 325：校验 op ∈ 本回合列表 → 缓存 → 发 6,op 熄角标（设计 §3.2）；
// 集齐全部操作者（或 30s 超时，超时者按 defense 兜底）才进入结算，
// 顺序按 66 列表（玩家先、灵兽后）。
//
// 结算主体（handler 注册表 Resolve → ComposeCast → 发包 → enemyTurn → 收尾）
// 属 T4.2 回合引擎；本版结算入口 settleTurn 沿用 T1.2 的过渡 damage 流程
// （settleFightCmd），只把"收到即结算"改造成"集齐后结算"。超时兜底、防御
// 标志收尾清除与 TurnCtx 交互已按多操作者口径实现，T4.2 换结算内核时无需
// 再动队列层。

import (
	"fmt"
	"log"
	"time"

	"fs2server/fightbuilder"
)

// fightTurnTimeoutDefault 操作者收集超时（设计 §4.4：30s 超时按 defense 兜底）。
// BattleState.TurnTimeout<=0 时生效；测试注入短阈值避免真等。
const fightTurnTimeoutDefault = 30 * time.Second

// ---------- 队列状态（BattleState 的方法） ----------

// turnOperators 生成本回合 66 可操作列表（设计 §4.4）：玩家先、存活参战
// 灵兽后（Ctx 登记 UnitSummon 的单位，fighter_id 升序保证稳定）；带控制标记
// （FlagNoAct）的单位不在列表。存活判定：HPInfoOf 查得到且 hp<=0 视为死亡
// （灵兽血量源 M5 接入，查不到的单位视作存活）。
func (fs *BattleState) turnOperators() []int32 {
	ops := []int32{int32(fs.PlayerUID)}
	if fs.Ctx == nil {
		return ops
	}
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
	for _, id := range fs.TurnOps {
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
		fs.TurnMu.Lock()
		valid := fs.TurnSeq == seq && !fs.TurnTimerKilled
		fs.TurnMu.Unlock()
		if valid && fs.Active && !fs.Finishing {
			s.maybeSettleTurn(sess, true)
		}
	})
}

// HandleFightCmd 处理 pid=325 战斗指令（T4.1 队列化改造，设计 §4.4）。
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
	// 校验 op ∈ 本回合 66 操作者列表（设计 §4.4）
	if !fs.operatorInTurn(cmd.OpID) {
		log.Printf("fight: 325 op=%d 不在本回合操作者列表，忽略 uid=%d", cmd.OpID, sess.actor.State.UID)
		return
	}
	// 缓存（同 op 重复指令忽略：防重复熄角标/重复计数）
	fs.TurnMu.Lock()
	if fs.TurnOps == nil {
		// 结算中/已被取走（与超时定时器竞态）：本条指令丢弃，回合照常推进
		fs.TurnMu.Unlock()
		log.Printf("fight: 325 op=%d 到达时本回合已结算，丢弃", cmd.OpID)
		return
	}
	if _, dup := fs.TurnCmds[cmd.OpID]; dup {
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

// settleTurn 回合结算入口（T4.1 最小切割）：按 66 列表顺序结算各操作者
// 指令 → 全灭/逃跑检查 → 敌方反击 → 防御标志收尾清除 → 回合推进 →
// 开启下一回合队列。指令→命令流的组装仍是 T1.2 过渡 damage 流程，
// T4.2 接 handler 注册表 + composer 时替换。
func (s *Server) settleTurn(sess *session, ops []int32, cmds map[int32]FightCmd) {
	fs := sess.battle
	// 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4，与 defenseHandler
	// 同语义：置 FlagDefending，enemyTurn 读到后伤害减半）
	for _, op := range ops {
		if _, got := cmds[op]; !got {
			fs.Ctx.SetFlag(op, FlagDefending)
			log.Printf("fight: 操作者 %d 超时未指令，按 defense 兜底", op)
		}
	}
	// 按 66 列表顺序结算（玩家先、灵兽后）；20 只在整回合动作末尾发一次
	//（设计 §4.5）：列表顺序中最后一条有指令的操作者携带 boutEnd
	lastIdx := -1
	for i, op := range ops {
		if _, got := cmds[op]; got {
			lastIdx = i
		}
	}
	for i, op := range ops {
		if cmd, got := cmds[op]; got {
			s.settleFightCmd(sess, cmd, i == lastIdx)
		}
	}
	// 全灭检查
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
	//（不记斩妖，设计 §3.2/§3.4）；T4.2 接注册表后由结算统一消费。
	if fs.Ctx != nil && fs.Ctx.HasFlag(int32(fs.PlayerUID), FlagEscapeRequested) {
		s.FinishFight(sess, false)
		return
	}
	// 敌方反击（简化：每只活怪打玩家一次，20 不重复发）
	s.enemyTurn(sess)
	// 防御免伤标志回合收尾清除（设计 §3.2"回合收尾清除"，与回合推进同点）：
	// 多操作者口径——本回合列表内全员清（含超时兜底置上的）
	for _, op := range ops {
		fs.Ctx.ClearFlag(op, FlagDefending)
	}
	// 下一回合
	fs.Turn++
	s.sendPacket(sess, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn), false))
	s.sendPacket(sess, buildFightMsgString("19", false))
	s.sendPacket(sess, buildFightMsgString("16,60", false))
	// 开启下一回合操作者队列并重新武装超时定时器
	fs.beginTurn()
	s.armTurnFightTimer(sess)
}

// settleFightCmd 单条指令的过渡结算（原 HandleFightCmd damage 流程，T1.2）：
// 目标寻址 → calcDamage 伤害 → WireBuilder 组流下发。boutEnd=true 时动作包
// 末尾带 20（整回合只有最后一条指令携带，设计 §4.5）。目标缺失时跳过本条
// （旧路径整次 return 会连收尾一起吞掉；队列模式下其余操作者与回合收尾
// 不受单条废指令阻断，T4.2 接注册表后走 error 兜底口径）。
func (s *Server) settleFightCmd(sess *session, cmd FightCmd, boutEnd bool) {
	fs := sess.battle
	skillID := cmd.SkillID
	targetOrder := cmd.Order
	// 13 是首槽怪的 order（槽位表见 StartFight）：defense/hold 等不带目标的
	// 指令 order 缺省为 0 时，兜底打首槽
	if targetOrder == 0 {
		targetOrder = 13
	}
	var target *FightEnemy
	for _, e := range fs.Enemies {
		if e.Order == targetOrder && e.HP > 0 {
			target = e
			break
		}
	}
	if target == nil {
		for _, e := range fs.Enemies {
			if e.HP > 0 {
				target = e
				break
			}
		}
	}
	if target == nil {
		log.Printf("fight: op=%d %s 无有效目标，本条跳过", cmd.OpID, cmd.Action)
		return
	}

	// 用 WireBuilder 组一次施法命令流（施法者 = 指令的 op，玩家/灵兽通用）
	b := fightbuilder.NewWireBuilder(cmd.OpID, skillID)
	_ = b.Cast([]int32{target.ID}, 2, target.Order)
	dmg := s.calcDamage(sess, skillID)
	target.HP -= dmg
	b.Damage(target.ID, -dmg, "hp", false, true)
	pct := int32(100)
	if target.MaxHP > 0 && target.HP > 0 {
		// TODO(T4.2)：hp*100 与 attackHandler 同款 int32 回绕风险（hp 上界 MaxHP，
		// >~2.1×10⁷ 时溢出）；修不修旧路径由 T4.2 统一决定，先标注
		pct = target.HP * 100 / target.MaxHP
	}
	if target.HP <= 0 {
		pct = 0
	}
	b.Percent(target.ID, "iHpPercent", pct)
	if target.HP <= 0 {
		_ = b.Die(target.ID)
	}
	// 20 只在整回合动作包末尾发一次（设计 §4.5）
	cmds, err := b.Build(boutEnd)
	if err != nil {
		log.Printf("fight: WireBuilder 失败: %v", err)
		return
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		log.Printf("fight: 序列守卫失败: %v", err)
		return
	}
	s.sendPacket(sess, BuildFightMsg(cmds, false))
}
