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
	fightpkg "fs2server/internal/fight"
	"log"
	"sort"
	"time"

	"fs2server/internal/fightbuilder"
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

// turnOperators 生成本回合 66 可操作列表（设计 §4.4，S2-23 全员化）：按参战
// 玩家 Order 升序（同序按 uid），每人产出「存活英雄 → 其灵兽」；灵兽按
// Ctx.SummonIDs 原序（fighter_id 升序）保证稳定，归属优先 OpOwner、无登记回退
// FightPlayer.SummonFIDs。单人时输出与改造前逐项一致。法宝不进列表：客户端
// 从不出 op=法宝 的 325（法宝施法由玩家点法宝按钮发 cmd="fabao"，op=玩家 uid），
// 法宝在 66 里只会让回合引擎每回合等 30 秒超时（真机日志实证）。
// 带控制标记（FlagNoAct）的单位不在列表。存活判定：HPInfoOf 查得到且 hp<=0
// 视为死亡（灵兽血量源 §5.5 接入，查不到的单位视作存活）。
// Ctx 不判 nil（T4.1 遗留②口径统一）：StartFight 在赋 sess.battle 前完成
// 登记，「battle 可见 ⇒ Ctx 就绪」是全局不变量，零散 nil 防御已去除。
func (fs *BattleState) turnOperators() []int32 {
	uids := fs.activeParticipantUIDs()
	summons := fs.Ctx.SummonIDs()
	if len(uids) == 0 {
		// 无玩家登记（手工构图/退化状态）：保持改造前口径——主英雄 + 全部灵兽。
		ops := []int32{int32(fs.primaryUID())}
		for _, id := range summons {
			if fs.summonActable(id) {
				ops = append(ops, id)
			}
		}
		return ops
	}
	// 全员化（S2-23）：按参战玩家 Order 升序（同序按 uid）逐个产出
	// 「英雄（存活才列）→ 其灵兽（按 Ctx.SummonIDs 原序）」。
	sort.SliceStable(uids, func(i, j int) bool {
		oi, oj := int32(0), int32(0)
		if p := fs.playerOfUID(uids[i]); p != nil {
			oi = p.Order
		}
		if p := fs.playerOfUID(uids[j]); p != nil {
			oj = p.Order
		}
		if oi != oj {
			return oi < oj
		}
		return uids[i] < uids[j]
	})
	ops := make([]int32, 0, len(uids)+len(summons))
	seen := map[int32]bool{}
	for _, uid := range uids {
		p := fs.playerOfUID(uid)
		if p == nil {
			continue
		}
		if fs.heroActable(p) {
			ops = append(ops, p.HeroFID)
		}
		for _, id := range summons {
			if seen[id] || !fs.summonOwnedBy(p, id) {
				continue
			}
			if !fs.summonActable(id) {
				continue
			}
			seen[id] = true
			ops = append(ops, id)
		}
	}
	return ops
}

// heroActable 英雄是否可下指令：血量 > 0。手工构图的 FightPlayer 未初始化血量
// （MaxHP==0）视作存活，保持改造前「主英雄恒在 66」的单人等价语义。
func (fs *BattleState) heroActable(p *FightPlayer) bool {
	if p == nil {
		return false
	}
	if p.HP > 0 {
		return true
	}
	return p.MaxHP == 0
}

// summonActable 灵兽是否可下指令：未被控（FlagNoAct）且未死亡。HP 源查不到时
// 视作存活（与改造前一致）。
func (fs *BattleState) summonActable(id int32) bool {
	if fs.Ctx.HasFlag(id, FlagNoAct) {
		return false
	}
	if hp, _, ok := fs.Ctx.HPInfoOf(id); ok && hp <= 0 {
		return false
	}
	return true
}

// summonOwnedBy 灵兽归属判定（S2-23）：OpOwner 有登记以登记为准；无登记回退
// FightPlayer.SummonFIDs。两者都查不到时，唯一玩家的战斗视作归其所有
// （手工构图/过渡期，保证单人等价）。
func (fs *BattleState) summonOwnedBy(p *FightPlayer, fid int32) bool {
	if p == nil {
		return false
	}
	if fs.OpOwner != nil {
		if o, ok := fs.OpOwner[fid]; ok {
			return o == p.UID
		}
	}
	if fidInList(p.SummonFIDs, fid) {
		return true
	}
	return len(fs.Players) <= 1
}

// localOperators 返回单个玩家本机的 66 可操作列表（该玩家英雄 + 其出战灵兽），
// 用于多玩家下按人下发「本回合可下指令的单位」：别人的英雄/灵兽不该出现在
// 你的 66 里（否则客户端会切到别人的操作面板、325 串台）。仍过滤
// FlagNoAct/HP<=0，顺序保持「英雄先、灵兽按 fighter_id 升序」。
//
// 单人战斗（Players<=1）直接复用 turnOperators()，保证与改造前逐字节等价。
// 多玩家下英雄只覆盖各自本人（存活才列），灵兽按归属分派；turnOperators()
// 的全员集合用于服务端 325 门控，这里只负责"66 发给谁"的分离。
func (fs *BattleState) localOperators(uid uint32) []int32 {
	if fs == nil {
		return nil
	}
	if len(fs.Players) <= 1 {
		return fs.turnOperators()
	}
	p := fs.playerOfUID(uid)
	if p == nil {
		return nil
	}
	ops := make([]int32, 0, 1+len(p.SummonFIDs))
	if fs.heroActable(p) {
		ops = append(ops, p.HeroFID)
	}
	if fs.Ctx == nil {
		return ops
	}
	owned := make([]int32, 0, len(p.SummonFIDs))
	seen := map[int32]bool{}
	for _, fid := range fs.Ctx.SummonIDs() {
		if seen[fid] {
			continue
		}
		owns := fidInList(p.SummonFIDs, fid)
		// OpOwner 有登记时以它为准（灵兽 fid → owner uid）。
		if fs.OpOwner != nil {
			if o, ok := fs.OpOwner[fid]; ok {
				owns = o == uid
			}
		}
		if !owns {
			continue
		}
		if fs.Ctx.HasFlag(fid, FlagNoAct) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
			continue
		}
		seen[fid] = true
		owned = append(owned, fid)
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i] < owned[j] })
	return append(ops, owned...)
}

// fidInList 判断 fid 是否在列表中（localOperators 归属兜底用）。
func fidInList(list []int32, fid int32) bool {
	for _, v := range list {
		if v == fid {
			return true
		}
	}
	return false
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
	fs.TurnActionGroups = 0   // 本回合动作组计数归零（收场等待按它推算）
	fs.TurnMu.Unlock()
}

// sendBoutEndOnce 回合关桶 20：整回合至多一条（TurnFinishSent 哨兵）。
// 客户端契约（fight_protocol.lua.dec:778-787 + command_list.lua.dec:151）：
// 每条 20 → TURNFINISH → 战斗回合数 +1，且全部状态角标/技能 CD 本地 -1——
// 同回合双发即右上角回合数跳号 + 持续技能/CD 提前一期到期。Python 基线
// 曾因 legacy 构造器与 bridge 收尾各发一次踩过此坑（stub_login.py:6671
// 注释"同一回合两个 20，客户端回合数跳号"），以 _fight_20_seen 哨兵修复；
// Go 侧同款防御，保证即便未来新增发送路径也不可能同回合双发。
func (svc *FightService) sendBoutEndOnce(sess *session, fs *BattleState) {
	fs.TurnMu.Lock()
	dup := fs.TurnFinishSent
	fs.TurnFinishSent = true
	fs.LastBoutEndTurn = fs.Turn.Load() // 324 归属记账：客户端 324 永远确认「最近收到的 20」
	fs.TurnMu.Unlock()
	if dup {
		log.Printf("fight: 回合 %d 检测到重复 20 关桶，已拦截（每回合至多一条）", fs.Turn.Load())
		return
	}
	// 20 关桶是整回合的世界事件，全员广播（S2-22）。单人等价。
	svc.broadcastBattle(fs, buildFightMsgString("20", false))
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

// fightMaxDurationDefault 整场战斗兜底时长（只有回合级 60s 与连接级 90s 时，
// 全员卡死既不发指令也不超时的战斗会永久留在战斗场景）。
const fightMaxDurationDefault = 10 * time.Minute

// armBattleTimer 武装整场战斗兜底定时器（StartPartyFight 成功后调用）。
func (fs *BattleState) armBattleTimer(d time.Duration, fn func()) {
	if fs == nil || fn == nil {
		return
	}
	fs.timerMu.Lock()
	defer fs.timerMu.Unlock()
	if fs.BattleTimer != nil {
		fs.BattleTimer.Stop()
	}
	fs.BattleStartedAt = time.Now()
	fs.BattleTimer = time.AfterFunc(d, fn)
}

// stopBattleTimer 停掉整场战斗兜底定时器（FinishFight 首部调用）。
func (fs *BattleState) stopBattleTimer() {
	if fs == nil {
		return
	}
	fs.timerMu.Lock()
	defer fs.timerMu.Unlock()
	if fs.BattleTimer != nil {
		fs.BattleTimer.Stop()
		fs.BattleTimer = nil
	}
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
	// 等在途结算跑完：调用方随后读 HP/Turn 时与 settleTurn 的写入形成
	// happens-before，消除「停表后仍有半状态」的竞态（H-7）。
	fs.settleWG.Wait()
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
	// S4-8：分母以「当前在线且未暂离的参战者」实时计算。成员中途逃跑/掉线后
	// 残留的 op / 已缓存 cmd 一律剔除——不能让退出者卡住回合，也不能把他的
	// 指令算进剩余人的推进条件。Sessions 为空（手工构图/全员离线）时不过滤，
	// 保持既有口径。
	activeUIDs := fs.activeParticipantUIDs()
	if fs.hasSessionTable() && len(activeUIDs) > 0 {
		activeSet := make(map[uint32]bool, len(activeUIDs))
		for _, uid := range activeUIDs {
			activeSet[uid] = true
		}
		liveOps := fs.TurnOps[:0]
		for _, op := range fs.TurnOps {
			uid := fs.opOwnerUID(op)
			if uid == 0 || activeSet[uid] {
				liveOps = append(liveOps, op) // 无法反查的 op 保持旧口径
			}
		}
		fs.TurnOps = liveOps
		for op := range fs.TurnCmds {
			uid := fs.opOwnerUID(op)
			if uid != 0 && !activeSet[uid] {
				delete(fs.TurnCmds, op)
			}
		}
	}
	// 空操作者集合（全灭/全被控/全员暂离）：无需等待任何 325，直接可结算，
	// 否则回合会卡到超时才推进（S2-25）。
	if len(fs.TurnOps) == 0 {
		ops := fs.TurnOps
		cmds := fs.TurnCmds
		fs.TurnOps = nil
		fs.TurnCmds = nil
		return ops, cmds, true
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
func (svc *FightService) armTurnFightTimer(sess *session) {
	fs := sess.getBattle()
	if fs == nil {
		return
	}
	// S4-8：当前无在线未暂离参战者时不武装空转定时器（全员退出场景）。
	if len(fs.activeParticipantUIDs()) == 0 {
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
		//
		// S2-26：闭包只捕获 fs + 世代号，不捕获触发武装的 sess——超时结算
		// 与"最后一个交 325 的玩家会话"无关；结算时会话由 fs.anySession 取。
		fs.TurnMu.Lock()
		valid := fs.TurnSeq == seq && !fs.TurnTimerKilled
		fs.TurnMu.Unlock()
		if valid && fs.Active && !fs.Finishing {
			svc.maybeSettleTurn(fs, true)
		}
	})
}

// HandleFightCmd 处理 pid=325 战斗指令（T4.1 队列化，设计 §4.4）。
// payload 由 parseFightCmd 严格解析；畸形包/白名单外命令/列表外 op 一律
// 忽略（静默 return）。指令本身不立即结算：缓存进本回合队列并熄角标，
// 集齐全部操作者后才进入 settleTurn。
func (svc *FightService) HandleFightCmd(sess *session, payload []byte) {
	if sess == nil || sess.getBattle() == nil || !sess.getBattle().Active {
		return
	}
	fs := sess.getBattle()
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
	// 跨玩家指令归属校验（S2-24）：只有登记过 owner 的 op 才校验；法宝技能 op 的
	// owner 编码要到 S2-38 才补，未登记时保持放行（否则单人战斗的法宝施法会被误拒）。
	if fs.OpOwner != nil {
		if owner, ok := fs.OpOwner[cmd.OpID]; ok && owner != 0 && owner != sess.actor.State.UID {
			fs.TurnMu.Unlock()
			log.Printf("fight: 忽略跨玩家指令 uid=%d op=%d owner=%d", sess.actor.State.UID, cmd.OpID, owner)
			return
		}
	}
	if cached, dup := fs.TurnCmds[cmd.OpID]; dup {
		// 同 op 重复指令忽略：防重复熄角标/重复计数。
		// 打日志：自动战斗先提交技能、玩家随后点待机时，后到的 defense 会被
		// 静默丢弃——这是"点待机却仍在出手"的典型现场，必须可追溯。
		fs.TurnMu.Unlock()
		log.Printf("fight: uid=%d 325 op=%d 重复指令被忽略 action=%q skill=%q（已缓存 action=%q skill=%q）",
			sess.actor.State.UID, cmd.OpID, cmd.Action, cmd.SkillID, cached.Action, cached.SkillID)
		return
	}
	fs.TurnCmds[cmd.OpID] = cmd
	fs.TurnMu.Unlock()
	log.Printf("fight: uid=%d 325 op=%d 指令已缓存 action=%q skill=%q force=%d order=%d",
		sess.actor.State.UID, cmd.OpID, cmd.Action, cmd.SkillID, cmd.Force, cmd.Order)
	// 6,op 熄角标：每条 325 缓存后发（设计 §3.2/§4.4）。多人时向全队广播，
	// 让所有客户端同步「该单位已就绪」的进度牌（S2-19）。单人等价。
	svc.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("6,%d", cmd.OpID), false))
	// 集齐 → 结算
	svc.maybeSettleTurn(fs, false)
}

// maybeSettleTurn 判断本回合是否到结算时机（集齐或超时），到则取走队列并
// 结算。force=true 为超时定时器路径。tryCompleteTurn 保证集齐与超时二者
// 只可能有一个真正结算。
//
// S2-26：不再依赖"调用方会话"——超时定时器与 325 收包都可能触发，结算所需
// 的下行会话统一从 fs.anySession 取（优先队长）。全部离线时不取走队列，
// 避免吞回合。
func (svc *FightService) maybeSettleTurn(fs *BattleState, force bool) {
	if fs == nil {
		return
	}
	sess := fs.anySession()
	if sess == nil {
		log.Printf("fight: turn=%d 结算需会话但全员离线，跳过", fs.Turn.Load())
		return
	}
	ops, cmds, due := fs.tryCompleteTurn(force)
	if !due {
		return
	}
	fs.stopTurnTimer()
	fs.settleWG.Add(1)
	svc.settleTurn(fs, sess, ops, cmds)
	fs.settleWG.Done()
}

// broadcastEscapeFollowers 把退出者的跟随单位放进一条完整 7…8 动作组广播给
// 仍在本场的玩家。客户端只在该动作组上下文里解析 83（fight_protocol.lua.dec
// 的 `if cur_action then`），独立 83 会被静默丢弃；因此这里统一走 composer，
// 不直接拼 83 字节。已战死（HP<=0）的单位客户端已按 82 离场，不再重复 83。
func (svc *FightService) broadcastEscapeFollowers(fs *BattleState, casterID int32, followers []int32) {
	if svc.Server == nil || fs == nil || len(followers) == 0 {
		return
	}
	ids := make([]int32, 0, len(followers))
	seen := map[int32]bool{}
	for _, fid := range followers {
		if fid == 0 || seen[fid] {
			continue
		}
		seen[fid] = true
		if fs.Ctx != nil {
			if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
				continue
			}
		}
		ids = append(ids, fid)
	}
	if len(ids) == 0 {
		return
	}
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		log.Printf("fight: uid=%d 跟随单位退场组流失败（加载战斗表）: %v", casterID, err)
		return
	}
	plan := CastPlan{
		CasterID: casterID,
		SkillID:  escapeSkillID,
		NoCast:   true,
		Groups:   []ActionGroup{{Escapes: ids}},
	}
	cmds, err := ComposePose(&plan, tables)
	if err != nil {
		log.Printf("fight: uid=%d 跟随单位退场组流失败: %v", casterID, err)
		return
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		log.Printf("fight: uid=%d 跟随单位退场序列守卫失败: %v", casterID, err)
		return
	}
	svc.broadcastBattle(fs, BuildFightMsg(cmds, false))
}

// exitPlayerFromFight 单人退出战斗（S4-6 逃跑 / S4-7 掉线，决策 7/8）。
//
// 从参战集合、回合队列、324 记账、归属表、会话表摘除该玩家（含其灵兽/法宝
// fid），单独回写满血蓝 + 回场点并存盘，复用 leaveFightTo 重建场景并清
// sess.battle，队伍保留但成员显示暂离。其余玩家继续本回合/本场战斗。
//
// 最后一名参战者退出时借其会话先 FinishFight(false) 收场（收场需 fs.Sessions
// 仍在，故在摘表前调用）；fs.Players 刻意保留，存活/收场判定仍按原口径，
// 单人战斗的 primaryHP 等既有语义不变。
// reason 仅用于日志与存盘原因（"escape" / "disconnect"）。
func (svc *FightService) exitPlayerFromFight(fs *BattleState, uid uint32, reason string) {
	if fs == nil {
		return
	}
	p := fs.playerOfUID(uid)
	if p == nil {
		return // 不在本场参战者中（退化/重复退出）：幂等
	}
	st := p.St // FinishFight 收尾会把 fp.St 置 nil，先留快照
	sess := fs.sessionOf(uid)
	if sess == nil {
		sess = svc.lookupSession(uid)
	}

	// 最后一名参战者：先收场再摘表，保证 FinishFight 能取到会话与玩家列表。
	// finishHandled 表示该玩家的回场已交给 FinishFight 的延迟收场路径，
	// 本函数不能再 leaveFightTo 一次——真机 19:33 录像实证：同玩家 0s 与
	// 5.5s 各走一遍完整 reenterScene，客户端角色实体被二次重建/清掉，
	// 表现为「出了战斗场景但看不到人物」。
	finishHandled := false
	if len(fs.Participants) <= 1 && sess != nil {
		// 已在收场（例如超时/全灭与逃跑竞态）：本场已有统一延迟收场路径，
		// 同样不得再同步回场。
		finishHandled = fs.Finishing
		if !fs.Finishing {
			// 结果词交给 61「战斗结束」的第二个字段（只影响战报回放标题）：
			// 全员逃跑收场 = 失败，但玩家该看到"逃跑"，不是"失败"。
			if reason == "escape" && fs.FinishWord == "" {
				fs.FinishWord = "逃跑"
			}
			svc.FinishFight(fs, sess, false)
			finishHandled = true
		}
	}

	heroFID := p.HeroFID
	remove := map[int32]bool{heroFID: true}
	for _, sid := range p.SummonFIDs {
		remove[sid] = true
	}
	if p.FabaoFID != 0 {
		remove[p.FabaoFID] = true
	}

	// 参战集合与回合队列同锁摘除：325/324 结算不会读到半更新状态。
	fs.TurnMu.Lock()
	kept := fs.Participants[:0]
	for _, fid := range fs.Participants {
		if !remove[fid] {
			kept = append(kept, fid)
		}
	}
	fs.Participants = kept
	ops := fs.TurnOps[:0]
	for _, op := range fs.TurnOps {
		if !remove[op] {
			ops = append(ops, op)
		}
	}
	fs.TurnOps = ops
	delete(fs.DrawDoneBy, uid)
	delete(fs.DrawDoneEarlyBy, uid)
	delete(fs.IgnoreDrawDoneFor, uid)
	fs.TurnMu.Unlock()

	// 随主人退场（真机录像 + 客户端代码实证）：逃跑者的灵兽若仍留在 Ctx
	// 单位池且 HP>0，会被敌方 AI 继续选为目标；客户端也仍显示实体并挂着
	// 「准备中...」。先给退出者全部 fid 打 FlagUntargetable，让 enemyPickTarget/
	// resolveTargets 过滤掉。
	for fid := range remove {
		delete(fs.OpOwner, fid)
		if fs.Ctx != nil {
			fs.Ctx.SetFlag(fid, FlagUntargetable)
		}
	}
	// 客户端 fight_protocol.lua.dec:575 只在 cur_action 非空时消费 83；独立发
	// 「83,fid」会被静默丢弃。必须把灵兽 83 放进一条完整 7…8 无施法动作组。
	// 逃跑者本人的 83 已在 escapeHandler 的动作组里；掉线没有该组，补英雄 fid。
	followers := make([]int32, 0, len(p.SummonFIDs)+1)
	if reason != "escape" {
		followers = append(followers, heroFID)
	}
	followers = append(followers, p.SummonFIDs...)
	svc.broadcastEscapeFollowers(fs, heroFID, followers)
	// 非末位逃跑者只退出自己这一路战斗。收场信号发 61「战斗结束,逃跑」而不是
	// 「战斗立即结束」：61 会作为一条 end 命令排进客户端演绎队列（在刚下发的
	// 83 组之后），can_execute_end 闸门等「XX逃跑了!!!/宠物离场」演完才拆场；
	// 旧的硬拆场直接 _really_end 清队列，83 组连播都没播（用户反馈"逃跑没有
	// 演出，人瞬间消失"的根因）。末位逃跑已由 FinishFight 排了同一条收场帧，
	// 不再重复发。
	if reason == "escape" && !finishHandled && sess != nil {
		svc.sendPacket(sess, buildFightMsgString(fightEndSignal(false, "逃跑"), true))
	}
	fs.dropSession(uid)
	svc.unregisterBattle(uid, fs)
	// 不删 fs.Players：存活/收场/单人 primaryHP 仍按原口径。

	// 单独回写该玩家满血蓝 + 入战前坐标并存盘（不依赖整场 FinishFight，
	// 其他玩家还在打，整场收场不会替他写）。
	if st != nil {
		maxHP, maxMP := p.MaxHP, p.MaxMP
		if maxHP <= 0 {
			maxHP = int32(st.HPMax)
		}
		if maxMP <= 0 {
			maxMP = int32(st.MPMax)
		}
		st.HPMax, st.HP = uint32(maxHP), uint32(maxHP)
		st.MPMax, st.MP = uint32(maxMP), uint32(maxMP)

		st.SceneID, st.PosX, st.PosY = p.BackScene, p.BackX, p.BackY
		svc.Quest().saveCoord(st, "fight_exit_"+reason)
	}
	// 回场 + 清 sess.battle（宠物栏/角色实体全序列由 reenterScene 负责）。
	// 最后一名参战者若已交给 FinishFight，收场包/回场/宠物栏/清战斗引用
	// 都由那条延迟路径统一完成；这里只做摘表、存档和宠物 83，避免重复回场。
	if !finishHandled {
		if reason == "escape" {
			// 61 之后客户端要先播完 83 演出（含宠物离场）才 _really_end 并恢复
			// socket（fight.lua.dec:319-321），这里给演出让出窗口再回场：28 落在
			// 暂停窗口里也只是被缓冲，resume 后按序处理，不会抢在拆场之前切坐标。
			// 用 goroutine 是因为本函数在 settleTurn 主链上同步执行，不能阻塞
			// 其余玩家的回合结算。
			scene, x, y := p.BackScene, p.BackX, p.BackY
			go func() {
				time.Sleep(fightEscapeReplayWait)
				svc.Login().leaveFightTo(uid, scene, x, y)
			}()
		} else {
			svc.Login().leaveFightTo(uid, p.BackScene, p.BackX, p.BackY)
		}
	}
	// 队伍关系保留，成员显示暂离（召唤/归队仍可用）。
	if svc.Teams != nil {
		svc.Teams.SetTempLeave(uid, true)
		// 队长逃跑/掉线：队长位转给任意一名剩余队员（队伍关系不移除，仅换
		// LeaderUID），并同步战斗侧 LeaderUID——否则任何会话/归属默认反查
		// 仍指向已退出的队长。须在 339/342 广播之前转，队友才能看到新队长。
		if svc.Teams.TransferLeaderOnExit(uid) {
			newLeader := svc.Teams.LeaderOf(uid)
			if newLeader != 0 {
				fs.LeaderUID = newLeader
				log.Printf("fight: uid=%d %s 队长退出，队长转给 uid=%d", uid, reason, newLeader)
			}
		}
		// 根包不能反向 import handlers 广播 339/342，经注入钩子推给队友客户端，
		// 否则队友面板上看不到此人变灰（S4-6 广播缺口）。
		if svc.TeamStatePush != nil {
			svc.TeamStatePush(uid)
		}
	}
	log.Printf("fight: uid=%d %s 退出战斗，剩余参战者=%d", uid, reason, len(fs.Participants))
}

// settleEscape 逐参战者处理逃跑标记（S2-33 → S4-6 收口）：
// 置了 FlagEscapeRequested 的玩家交给 exitPlayerFromFight 做单人退出，
// 不再保留第二套摘除逻辑。返回 true 表示战斗已收场，调用方直接 return。
func (svc *FightService) settleEscape(fs *BattleState, sess *session) bool {
	if fs == nil || fs.Ctx == nil || len(fs.Participants) == 0 {
		return false
	}
	escapedUIDs := make([]uint32, 0, len(fs.Participants))
	for _, fid := range fs.Participants {
		if !fs.Ctx.HasFlag(fid, FlagEscapeRequested) {
			continue
		}
		uid, ok := fs.ownerOfFID(fid)
		if !ok || uid == 0 {
			uid = uint32(fid)
		}
		escapedUIDs = append(escapedUIDs, uid)
	}
	if len(escapedUIDs) == 0 {
		return false
	}
	for _, uid := range escapedUIDs {
		svc.exitPlayerFromFight(fs, uid, "escape")
	}
	return fs.Finishing
}

// checkVictory 胜利判定（服输型收场，官方 2011-05 玩法口径）：必须击杀的敌方
// （非保护、非服输）全灭即胜；若仍有存活的服输型主怪（白眼娘/监斩官），先在
// 动作组内发 83 逃跑（客户端只在 cur_action 上下文消费 83，见
// broadcastEscapeFollowers 注释）再收场。返回 true 表示战斗已收场。
// tables 沿用调用方的战斗资源表（composer 白名单校验需要）。
func (svc *FightService) checkVictory(sess *session, fs *BattleState, tables *fightpkg.FightTables) bool {
	if fs == nil || sess == nil {
		return false
	}
	// 玄关机制：有假死/待复活时暂不结算胜利（设计 §9 CanFinishFight）。
	if fs.Ctx != nil && fs.Ctx.Mech != nil && !fs.Ctx.Mech.canFinish(fs) {
		return false
	}
	if fs.aliveMustKillEnemies() > 0 {
		return false
	}
	if sur := fs.aliveSurrenderEnemy(); sur != nil {
		// SkillID 用 tick 壳占位普攻（composer 白名单要求，本组无 13 行不播技能）。
		plan := &CastPlan{Tick: true, CasterID: sur.ID, SkillID: tickShellSkillID,
			Groups: []ActionGroup{{Escapes: []int32{sur.ID}}}}
		if svc.castPlan(sess, plan, tables) {
			log.Printf("fight: %s 服输/逃跑，战斗胜利", sur.Name)
		}
	} else if fs.WinMode == "boss" {
		// 东海等杀劫：BOSS 死即胜，其余小怪补一条 83 逃跑组流（客户端会
		// 删除战士并弹「XX 逃跑了」，避免小怪残留到收场帧）。
		ids := make([]int32, 0, len(fs.Enemies))
		for _, e := range fs.Enemies {
			if e != nil && e.HP > 0 && !e.Protected {
				ids = append(ids, e.ID)
			}
		}
		if len(ids) > 0 {
			svc.broadcastEscapeFollowers(fs, ids[0], ids)
		}
	}
	svc.FinishFight(fs, sess, true)
	return true
}

// allOpsDefended 判断本回合全部操作者是否都**主动**提交了 defense 指令
// （超时兜底置 FlagDefending 的不算——那是被动防御，智取要求全队主动防御）。
func allOpsDefended(ops []int32, cmds map[int32]FightCmd) bool {
	if len(ops) == 0 {
		return false
	}
	for _, op := range ops {
		cmd, got := cmds[op]
		if !got || cmd.Action != "defense" {
			return false
		}
	}
	return true
}

// fightEnemySplitBase 死亡分裂新单位的 fighter_id 起点：开战编成用
// fightEnemyBase+i（i 为编成下标，量级个位数），分裂流从 +64 起递增，两段不重叠。
const fightEnemySplitBase = fightEnemyBase + 64

// nextSplitID 取下一个分裂单位 id（简单递增；单场战斗分裂总量十只级，不回卷）。
func (fs *BattleState) nextSplitID() int32 {
	if fs.SplitNext < fightEnemySplitBase {
		fs.SplitNext = fightEnemySplitBase
	}
	id := fs.SplitNext
	fs.SplitNext++
	return id
}
