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
	"strings"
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
func (s *Server) sendBoutEndOnce(sess *session, fs *BattleState) {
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
	s.broadcastBattle(fs, buildFightMsgString("20", false))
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
func (s *Server) armTurnFightTimer(sess *session) {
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
			s.maybeSettleTurn(fs, true)
		}
	})
}

// HandleFightCmd 处理 pid=325 战斗指令（T4.1 队列化，设计 §4.4）。
// payload 由 parseFightCmd 严格解析；畸形包/白名单外命令/列表外 op 一律
// 忽略（静默 return）。指令本身不立即结算：缓存进本回合队列并熄角标，
// 集齐全部操作者后才进入 settleTurn。
func (s *Server) HandleFightCmd(sess *session, payload []byte) {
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
	s.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("6,%d", cmd.OpID), false))
	// 集齐 → 结算
	s.maybeSettleTurn(fs, false)
}

// maybeSettleTurn 判断本回合是否到结算时机（集齐或超时），到则取走队列并
// 结算。force=true 为超时定时器路径。tryCompleteTurn 保证集齐与超时二者
// 只可能有一个真正结算。
//
// S2-26：不再依赖"调用方会话"——超时定时器与 325 收包都可能触发，结算所需
// 的下行会话统一从 fs.anySession 取（优先队长）。全部离线时不取走队列，
// 避免吞回合。
func (s *Server) maybeSettleTurn(fs *BattleState, force bool) {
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
	s.settleTurn(fs, sess, ops, cmds)
	fs.settleWG.Done()
}

// broadcastEscapeFollowers 把退出者的跟随单位放进一条完整 7…8 动作组广播给
// 仍在本场的玩家。客户端只在该动作组上下文里解析 83（fight_protocol.lua.dec
// 的 `if cur_action then`），独立 83 会被静默丢弃；因此这里统一走 composer，
// 不直接拼 83 字节。已战死（HP<=0）的单位客户端已按 82 离场，不再重复 83。
func (s *Server) broadcastEscapeFollowers(fs *BattleState, casterID int32, followers []int32) {
	if s == nil || fs == nil || len(followers) == 0 {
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
	tables, err := LoadFightTables()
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
	s.broadcastBattle(fs, BuildFightMsg(cmds, false))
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
func (s *Server) exitPlayerFromFight(fs *BattleState, uid uint32, reason string) {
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
		sess = s.lookupSession(uid)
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
			s.FinishFight(fs, sess, false)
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
	s.broadcastEscapeFollowers(fs, heroFID, followers)
	// 非末位逃跑者只退出自己这一路战斗。必须先给其客户端单独发
	// 「战斗立即结束」：客户端 _really_end 会清命令队列、删全部 fighter（含宠物）、
	// 恢复 normal mode；否则仅 28 回场时战斗 UI/「准备中」仍残留。
	// 末位逃跑已由 FinishFight 排了同一条延迟收场，不再重复发。
	if reason == "escape" && !finishHandled && sess != nil {
		s.sendPacket(sess, buildFightMsgString("战斗立即结束", true))
	}
	fs.dropSession(uid)
	s.unregisterBattle(uid, fs)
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
		s.saveCoord(st, "fight_exit_"+reason)
	}
	// 回场 + 清 sess.battle（宠物栏/角色实体全序列由 reenterScene 负责）。
	// 最后一名参战者若已交给 FinishFight，收场包/回场/宠物栏/清战斗引用
	// 都由那条延迟路径统一完成；这里只做摘表、存档和宠物 83，避免重复回场。
	if !finishHandled {
		s.leaveFightTo(uid, p.BackScene, p.BackX, p.BackY)
	}
	// 队伍关系保留，成员显示暂离（召唤/归队仍可用）。
	if s.Teams != nil {
		s.Teams.SetTempLeave(uid, true)
		// 队长逃跑/掉线：队长位转给任意一名剩余队员（队伍关系不移除，仅换
		// LeaderUID），并同步战斗侧 LeaderUID——否则任何会话/归属默认反查
		// 仍指向已退出的队长。须在 339/342 广播之前转，队友才能看到新队长。
		if s.Teams.TransferLeaderOnExit(uid) {
			newLeader := s.Teams.LeaderOf(uid)
			if newLeader != 0 {
				fs.LeaderUID = newLeader
				log.Printf("fight: uid=%d %s 队长退出，队长转给 uid=%d", uid, reason, newLeader)
			}
		}
		// 根包不能反向 import handlers 广播 339/342，经注入钩子推给队友客户端，
		// 否则队友面板上看不到此人变灰（S4-6 广播缺口）。
		if s.TeamStatePush != nil {
			s.TeamStatePush(uid)
		}
	}
	log.Printf("fight: uid=%d %s 退出战斗，剩余参战者=%d", uid, reason, len(fs.Participants))
}

// settleEscape 逐参战者处理逃跑标记（S2-33 → S4-6 收口）：
// 置了 FlagEscapeRequested 的玩家交给 exitPlayerFromFight 做单人退出，
// 不再保留第二套摘除逻辑。返回 true 表示战斗已收场，调用方直接 return。
func (s *Server) settleEscape(fs *BattleState, sess *session) bool {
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
		s.exitPlayerFromFight(fs, uid, "escape")
	}
	return fs.Finishing
}

// checkVictory 胜利判定（服输型收场，官方 2011-05 玩法口径）：必须击杀的敌方
// （非保护、非服输）全灭即胜；若仍有存活的服输型主怪（白眼娘/监斩官），先在
// 动作组内发 83 逃跑（客户端只在 cur_action 上下文消费 83，见
// broadcastEscapeFollowers 注释）再收场。返回 true 表示战斗已收场。
// tables 沿用调用方的战斗资源表（composer 白名单校验需要）。
func (s *Server) checkVictory(sess *session, fs *BattleState, tables *FightTables) bool {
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
		if s.castPlan(sess, plan, tables) {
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
			s.broadcastEscapeFollowers(fs, ids[0], ids)
		}
	}
	s.FinishFight(fs, sess, true)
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

// spawnSplits 处理死亡分裂（杀劫副本「大宝→小宝→小小宝」，官方 2011-05 玩法
// 口径 + 用户 2026-12-05 补充爆炸机制）：本次死亡的单位带 SplitInto 时——
// ① 爆炸：对全体参战玩家各扣 MaxHP*SplitBoomRatio（原服 10%，治疗职业必须有，
//
//	否则连环爆炸会全灭——这正是原服副本需要治疗的设计意图）；
//
// ② 分裂单位经 40「即时添加战士」入场（客户端 cur_action.add_fighter_list）。
//
// 独立一条 tick 壳计划下发（无施法动作；含中文名，castPlan 按 UTF-8 选择下发，
// 见 castPlan 内 planNeedsUTF8）。爆炸打死的玩家由 markDies 自动追加死亡行。
// 分裂单位不再二次分裂（spec 不带 SplitInto）。tables 沿用外层 castPlan 的
// 战斗资源表（composer 白名单校验需要，传 nil 会被拒）。
func (s *Server) spawnSplits(sess *session, tables *FightTables, died []int32) {
	fs := sess.getBattle()
	if fs == nil || sess == nil || len(died) == 0 {
		return
	}
	rows := []FighterRow{}
	boomGroup := ActionGroup{}
	newEnemies := []*FightEnemy{}
	caster := int32(0)
	for _, fid := range died {
		en := fs.enemyByID(fid)
		if en == nil {
			continue
		}
		// 只爆炸不分裂（小小宝）也要走一遍：SplitInto 为空但 SplitBoomRatio>0。
		if len(en.SplitInto) == 0 && en.SplitBoomRatio <= 0 {
			continue
		}
		if en.SplitBoomRatio > 0 {
			// 全体型 AOE 伤害：每个我方单位（英雄 + 出战灵兽）各扣自身最大气血的
			// SplitBoomRatio。必须走 emitDamage 咽喉——同袍/蚩尤之力/长生散的吸收池
			// 才能抵挡（用户口径：当成全体 AOE 伤害），iHpPercent 也会自动补齐，
			// 客户端血条按真实比例下降。旧实现直接写 EffectRow：漏掉灵兽、绕过护盾，
			// 且没有 iHpPercent，真机只掉了 1%（2026-12-05）。
			eng := &engine{ctx: fs.Ctx, g: &boomGroup, env: &EffectEnv{}}
			for _, pfid := range fs.Participants {
				p := fs.playerOfFID(pfid)
				if p == nil {
					continue
				}
				targets := make([]int32, 0, 1+len(p.SummonFIDs))
				targets = append(targets, p.HeroFID)
				targets = append(targets, p.SummonFIDs...)
				for _, t := range targets {
					hp, maxHP, ok := fs.Ctx.HPInfoOf(t)
					if !ok || hp <= 0 || maxHP <= 0 {
						continue
					}
					dmg := int64(math.Round(float64(maxHP) * en.SplitBoomRatio))
					if dmg <= 0 {
						continue
					}
					eng.emitDamage(t, dmg, false)
				}
			}
		}
		for _, spec := range en.SplitInto {
			id := fs.nextSplitID()
			mp := spec.HP / 2
			rows = append(rows, FighterRow{
				FighterID: id, Name: spec.Name, Force: 2, Order: spec.Order, ShapeID: spec.Shape,
			})
			// 分裂单位继承自身的爆炸/再分裂配置（小宝死 → 2 小小宝，且爆炸 10%）。
			newEnemies = append(newEnemies, &FightEnemy{
				ID: id, Name: spec.Name, Shape: spec.Shape, HP: spec.HP, MaxHP: spec.HP,
				MP: mp, MaxMP: mp, Order: spec.Order, SkillID: spec.SkillID,
				SplitBoomRatio: spec.SplitBoomRatio, SplitInto: spec.Split,
			})
			if caster == 0 {
				caster = id
			}
		}
		// 旧单位的分裂配置清掉：分裂只在死亡瞬间发生一次。
		en.SplitInto, en.SplitBoomRatio = nil, 0
	}
	if len(rows) == 0 && len(boomGroup.Rows) == 0 {
		return
	}
	// 先落库再下发：客户端收到 40 时服务端状态已就绪（目标解析/受击/AI 全通）。
	for _, ne := range newEnemies {
		fs.Enemies = append(fs.Enemies, ne)
		fs.Ctx.RegisterAt(ne.ID, UnitEnemy, 2, ne.Order)
	}
	// 血条/蓝条：40「即时添加战士」只建单位不设属性，客户端 fighter 的 iHpMax
	// 为空 → 头顶不显示血条（真机 2026-12-05）。builder 的 15 属性帧排在 40 之前，
	// 所以放到第二个动作组：客户端先建出单位，再刷 iHpMax/iHp/iHpPercent。
	attrs := make([]PercentRow, 0, len(newEnemies)*6)
	for _, ne := range newEnemies {
		attrs = append(attrs,
			PercentRow{Target: ne.ID, Prop: "iHpMax", Value: ne.MaxHP},
			PercentRow{Target: ne.ID, Prop: "iHp", Value: ne.HP},
			PercentRow{Target: ne.ID, Prop: "iHpPercent", Value: 100},
			PercentRow{Target: ne.ID, Prop: "iMpMax", Value: ne.MaxMP},
			PercentRow{Target: ne.ID, Prop: "iMp", Value: ne.MP},
			PercentRow{Target: ne.ID, Prop: "iMpPercent", Value: 100},
		)
	}
	groups := []ActionGroup{{Rows: boomGroup.Rows, Percents: boomGroup.Percents, AddFighters: rows}}
	if len(attrs) > 0 {
		groups = append(groups, ActionGroup{Percents: attrs})
	}
	plan := &CastPlan{Tick: true, CasterID: caster, SkillID: tickShellSkillID,
		Groups: groups}
	if s.castPlan(sess, plan, tables) {
		names := ""
		for _, ne := range newEnemies {
			if names != "" {
				names += ","
			}
			names += ne.Name
		}
		log.Printf("fight: 分裂入场 %s（爆炸伤害 %d 行）", names, len(boomGroup.Rows))
	}
}

// spawnPhases 按 BOSS 血量阈值推进战斗阶段：补入新单位、套用变身、启用哪吒助战。
// 数据来自 FightPhaseSpec（已由 shajie_bridge 按难度解析好单位模板）。
// 只在阶段未触发且主怪仍存活时执行；客户端用 40 即时添加战士 + 15 属性帧展示。
func (s *Server) spawnPhases(sess *session, tables *FightTables) {
	if sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	if fs == nil || !fs.Active || len(fs.Phases) == 0 {
		return
	}
	boss := (*FightEnemy)(nil)
	for _, e := range fs.Enemies {
		if e != nil && e.IsBoss && e.HP > 0 {
			boss = e
			break
		}
	}
	if boss == nil {
		return
	}
	for i, ph := range fs.Phases {
		if i < len(fs.PhaseDone) && fs.PhaseDone[i] {
			continue
		}
		if ph.HPRatio <= 0 || float64(boss.HP) > float64(boss.MaxHP)*ph.HPRatio {
			continue
		}
		if i < len(fs.PhaseDone) {
			fs.PhaseDone[i] = true
		}
		if ph.TransformResID > 0 {
			boss.TransformResID = ph.TransformResID
			boss.TransformHPRatio = ph.TransformHPRatio
		}
		// 阶段切技能组：敖丙 P2 换横扫+无为、P3 换凌梦。放在 spawn 之前，新单位
		// 入场时 BOSS 已经是新打法，玩家看到的是「同一回合内画风突变」。
		if len(ph.Skills) > 0 {
			applyEnemySkills(boss, ph.Skills, true, int(i))
		}
		if ph.AllyDamage > 0 {
			fs.AllyDamage = ph.AllyDamage
		}
		rows := make([]FighterRow, 0, len(ph.Units))
		spawned := make([]int32, 0, len(ph.Units))
		attrs := make([]PercentRow, 0, len(ph.Units)*6)
		for _, tmpl := range ph.Units {
			if tmpl == nil {
				continue
			}
			id := fs.nextSplitID()
			ne := *tmpl
			ne.ID = id
			mp := ne.HP / 2
			ne.MaxHP = ne.HP
			ne.MP, ne.MaxMP = mp, mp
			fs.Enemies = append(fs.Enemies, &ne)
			spawned = append(spawned, id)
			fs.Ctx.RegisterAt(id, UnitEnemy, 2, ne.Order)
			rows = append(rows, FighterRow{
				FighterID: id, Name: ne.Name, Force: 2, Order: ne.Order, ShapeID: ne.Shape,
			})
			attrs = append(attrs,
				PercentRow{Target: id, Prop: "iHpMax", Value: ne.MaxHP},
				PercentRow{Target: id, Prop: "iHp", Value: ne.HP},
				PercentRow{Target: id, Prop: "iHpPercent", Value: 100},
				PercentRow{Target: id, Prop: "iMpMax", Value: ne.MaxMP},
				PercentRow{Target: id, Prop: "iMp", Value: ne.MP},
				PercentRow{Target: id, Prop: "iMpPercent", Value: 100},
			)
		}
		if len(rows) == 0 {
			// 纯变身/纯助战阶段（敖丙 40%「三太子本相——现！」没有新单位入场）：
			// 没有 40 包可发，但台词必须喊——否则玩家只看到外形突变、没有任何解释。
			s.firePhaseBubble(fs, i, ph)
			continue
		}
		groups := []ActionGroup{{AddFighters: rows}}
		if len(attrs) > 0 {
			groups = append(groups, ActionGroup{Percents: attrs})
		}
		plan := &CastPlan{Tick: true, CasterID: boss.ID, SkillID: tickShellSkillID, Groups: groups}
		s.castPlan(sess, plan, tables)
		// 增援登场喊话（设计 §13.2）：青龙/绿龙/白龙各自揭一句（「毒染碧波，碰者
		// 皆腐！」）。放在 castPlan 之后，实体已经进场，台词才落得上头。
		s.fireSpawnBubbles(fs, spawned)
		// 阶段喊话（设计 §13.2）：BOSS 本人在头顶揭一句（「龙鳞已开！刀来——三将
		// 出阵！」「三太子本相——现！」）。放在 castPlan 之后，保证增援先落地，
		// 玩家看到新单位的同时听到解释，而不是「莫名其妙多出几个人」。
		s.firePhaseBubble(fs, i, ph)
		log.Printf("fight: 阶段 %d 触发（BOSS HP=%d/%d），补入 %d 个单位", i+1, boss.HP, boss.MaxHP, len(rows))
	}
}

// settleTurn 回合结算（T4.2 内核，设计 §3.3/§4.5）：//
//	① 入口再查 Finishing：超时定时器与收场的竞态窗口收口（T4.1 遗留①，
//	   窗口良性——见 armTurnFightTimer 回调注释），已收场直接退出；
//	② 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4，与 defenseHandler
//	   同语义：置 FlagDefending，enemyTurn 读到后伤害减半）；
//	③ 操作者侧：按 66 列表顺序，每条缓存指令走 handler 注册表 Resolve →
//	   castPlan（composer 组流发包 + 落库），一条 CastPlan 一条 7…8；
//	④ 敌方全灭 → 胜利收场；逃跑标记按人处理（S2-33）→ 逃跑者移出战斗，剩余
//	   继续，全员逃走才失败收场（保留 T4.1 检查位置：enemyTurn 之前，规格评审
//	   已判定优于指示）；
//	⑤ 敌方行动（enemyTurn）→ 玩家死亡 → 失败收场；
//	⑥ 防御标志收尾清除 → 17（等待指令结束，关 16,60 窗口）→ 20（整回合唯一
//	   一次，T4.1 遗留④决策：20 由 settleTurn 统一发送，composer 各条 7…8 均
//	   不带，Build/CheckSeq 失败不再造成 20 缺失）→ CD 表递减 + 42 技能CD 包
//	   （42 在 20 之后，设计 §4.5；Python 基线同款，否则客户端 cmd_bout_end
//	   会把刚设的值又减 1）→ 18/19/16 → 下一回合队列。
func (s *Server) settleTurn(fs *BattleState, sess *session, ops []int32, cmds map[int32]FightCmd) {
	if fs == nil || fs.Finishing {
		return // 收场竞态收口（T4.1 遗留①）：取走队列后战斗可能已收场
	}
	// S2-26 补口（真机 2026-12-05 12:26 崩服实证）：fs 由 maybeSettleTurn 直接传入，
	// 不再从 sess.battle 反取——定时器路径在「校验通过后战斗被并发收场」的竞态窗口里
	// 会拿到 sess.battle=nil 的会话，旧代码在入口解引用即崩。
	// 会话若已离场（sess.battle != fs），换仍在本场的会话；没有则跳过结算。
	if sess == nil || sess.getBattle() != fs {
		if next := fs.anySession(); next != nil && next.getBattle() == fs {
			sess = next
		} else {
			log.Printf("fight: turn=%d 结算会话已离场，跳过本回合", fs.Turn.Load())
			return
		}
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
	// 收场守卫（2026-12-09）：每个操作者出手前查 fs.Finishing —— 前一个
	// 操作者的 castPlan 可能已把敌方清空并触发 maybeFinishOnWipe→FinishFight
	// （置 Finishing=true）。此时后出手的操作者**不应再出手**：既不该发战斗包
	// （客户端已在播收场帧，再插一条施法动画就是「技能打到空白处」），
	// 也不该再扣蓝/登记 CD（战斗已结束）。
	//
	// 旧实现缺这道闸，靠 FinishFight 里 `fp.St = nil`（fightflow.go 的生命
	// 周期收口）**意外**挡住英雄路径 —— 那是副作用不是战斗语义闸门：
	// 灵兽/法宝路径不依赖 p.St，仍会漏出去。参照 releasePendingCharges
	// 的同款守卫（fightturn.go 内 `if fs.Finishing { return true }`）。
	for _, op := range normalOps {
		if fs.Finishing {
			log.Printf("fight: turn=%d 战斗已收场，跳过后续操作者 %d 的出手", fs.Turn.Load(), op)
			break
		}
		if cmd, got := cmds[op]; got {
			s.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	for _, op := range chargeOps {
		if fs.Finishing {
			log.Printf("fight: turn=%d 战斗已收场，跳过后续蓄力操作者 %d 的出手", fs.Turn.Load(), op)
			break
		}
		if cmd, got := cmds[op]; got {
			s.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	// 法宝自动施放（自动释放型法宝，8 个）：玩家/灵兽动作出完之后、敌方行动
	// 之前，保证加盾/回血在敌方出手前生效；法宝不在 66，无等待窗口。
	//
	// 收场守卫（2026-12-09）：战斗已收场时不再自动施放法宝 —— 客户端正在
	// 播收场帧，此时插一条法宝施法包同样是「收场后还在打」。
	if !fs.Finishing {
		s.fabaoAutoCast(sess, tables)
	}
	// 保护单位死亡 → 判负收场（设计方案 §9 A6；玩家范围技波及殿下时才会发生）
	if fs.protectedDead() {
		s.FinishFight(fs, sess, false)
		return
	}
	// 敌方全灭检查：服输型主怪（白眼娘/监斩官）不要求击杀——其余敌方全灭后
	// 它 83 逃跑，战斗判胜（官方 2011-05 玩法口径）；无服输型时退化为传统
	// 全灭判胜（保护单位不计入：玩家单体不可选中它们）。
	if s.checkVictory(sess, fs, tables) {
		return
	}
	// 战斗已收场（上面的操作者出手已触发即时收场）→ 剩余回合流程不再执行。
	// 继续往下走会发 17/20/42/tick 等回合收尾包，客户端在收场帧之后又收到
	// 一整套回合结束序列（表现：战斗结束后又闪一次回合条）。
	if fs.Finishing {
		log.Printf("fight: turn=%d 战斗已收场，跳过回合收尾流程", fs.Turn.Load())
		return
	}
	// 智取守卫（杀劫副本 M003，官方 2011-05 玩法口径 + 2026-12-05 用户拍板）：
	// 全队操作者**主动防御**（超时兜底的被动 defense 不算）连续 AllDefendWin
	// 个回合 → 守卫放行，战斗判胜。任何非全防回合清零计数。
	if fs.AllDefendWin > 0 {
		if allOpsDefended(ops, cmds) {
			fs.AllDefendTurns++
			if fs.AllDefendTurns >= fs.AllDefendWin {
				log.Printf("fight: 全队连续 %d 回合主动防御，守卫放行（智取）", fs.AllDefendTurns)
				s.FinishFight(fs, sess, true)
				return
			}
		} else {
			fs.AllDefendTurns = 0
		}
	}
	// 逃跑处理（S2-33 按人）：把置了 FlagEscapeRequested 的参战者逐个移出战斗，
	// 其余继续；只剩逃兵/全员逃走才失败收场（真正的回城/存档在 S4-6）。
	if s.settleEscape(fs, sess) {
		return
	}
	// 队长本人逃跑时 settleEscape→exitPlayerFromFight→leaveFightTo 会清空
	// sess.battle（本回合结算会话正是队长，见 maybeSettleTurn 的 anySession）。
	// 后续 enemyTurn/castPlan/tickLingers 全都解引用 sess.battle，必须换成
	// 仍在本场的会话；否则 nil 解引用崩服（真机 2026-12-04 17:36 实证）。
	if sess == nil || sess.getBattle() != fs {
		if next := fs.anySession(); next != nil && next.getBattle() == fs {
			sess = next
		} else {
			log.Printf("fight: turn=%d 逃跑后无有效结算会话，跳过本回合剩余流程", fs.Turn.Load())
			return
		}
	}
	// 敌方行动：每只活怪独立一条 7…8（设计 §3.3）
	s.enemyTurn(sess, tables)
	// 玩家死亡 / 保护单位死亡 → 失败收场（50,die+82 已由 markDies 追加进致死怪的组内）
	if fs.allHeroesDead() || fs.protectedDead() {
		s.FinishFight(fs, sess, false)
		return
	}
	// 蓄力释放（用户 2026-12-03 拍板：保持「蓄力当回合末释放」口径）：
	// 本回合全部动作（含敌方反击）播完后，按蓄力单位速度降序依次打出；
	// 时序在 17/20 之前。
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
	s.broadcastBattle(fs, buildFightMsgString("17", false))
	// 同生共死复活（用户口径：回合结束后复活、原位）。
	//
	// 位置：17 之后、20 之前。原先放在 20 之后，真机复现「待机那一回合看不到
	// 敌方实体」——20 是回合桶边界（客户端 bout_end + normal_cmd_end），紧随其
	// 后的 7…8 会被整条归入**下一回合**的演绎队列；而下一回合的 66/6/18/19/16
	// 先到，玩家进入待机态时复活帧还没播到，实体自然看不见。
	// 放在 20 之前，复活与死亡同属本回合，播完即进待机，实体已就位。
	s.flushTwinRevives(sess, tables)
	// 20 只在整回合全部动作（含敌方反击）之后发一次（设计 §4.5；哨兵保证
	// 同回合至多一条，见 sendBoutEndOnce）
	s.sendBoutEndOnce(sess, fs)
	// CD 表递减 + 42 技能CD 包（设计 §4.5：42 在 20 之后；Python 基线同款，
	// 先 20 再发避免客户端 cmd_bout_end(20) 把刚设的值又减 1。42 值取递减后
	// 的 CDLeft，与服务端 CDLeft、客户端显示逐回合同步）
	fs.Ctx.TickCDs()
	// 玄关敌方技能冷却每回合递减（设计 §7.5：回合末全体 −1，最低 0）。
	fs.tickEnemyCDs()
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
	// 元清散（163040）受击回血计数每回合清零（desc「每回合最多发动 3 次」）。
	fs.Ctx.ResetHitHealCounts()
	// 八景宫 161080 道生一：「道生一状态下每回合获得一层冲盈」——回合末按
	// 状态参数 per_round_stack 自叠（独立 tick 壳计划）。
	s.settleRoundStateStacks(sess, tables)
	// 八景宫 161010 清净：回合末条件回蓝（round_end + when_state）。
	s.fireRoundEndTriggers(sess, tables)
	// 无极玄关机制回合末（设计 §9 OnRoundEnd）：狂暴/自爆/燃法/CD 诅咒/处决/嘲讽。
	s.xuanGuanRoundEnd(sess, tables)
	// 玉虚 152070 天雷噬法：每 4 回合给金光神盾（独立 tick 壳，Linger 队列为空
	// 时也必须执行，故放在 tickLingers 之外）。
	s.tickVxTianleiShield(sess, tables)
	// 玉虚 153090 幸运记录回合递减（5 回合后移除）。
	fs.Ctx.TickLucky()
	// 格子特效倒计时（同袍罩子）：3 回合到期或池已被击爆 → 89 删除。
	s.syncGridEffects(sess, true)
	// 九黎 131 巫毒系回合末结算：重劫 131110 追加本回合累计伤害。
	// 掠骨 131060 已改为死亡当刻实时入账（见 castPlan），这里不再统一结算，
	// 否则同一批死亡会被 TakeDeaths 重复消费一次（空跑）或延迟发包。
	s.settleChongjie(sess, tables)
	// 化魄 132080 回合末结算：本回合累计有效治疗每满 10000 点 +1 灵魂。
	s.settleHealAcc(sess, tables)
	// 掠骨补发：实时包之后客户端可能因宠物离场演绎丢掉刷新，回合末按当前
	// 资源值再发一次（无变化则跳过）。
	s.refreshSkulls(sess, tables)
	// 血量档喊话（设计 §13）：BOSS 跌破 70%/40% 的台词。判"当前比例"不判"本回合
	// 跨档"，暴跌一次跨两档会连着补喊，玩家不会漏掉中间那句。
	s.tickBubbles(fs)
	// 战斗内任务追踪面板（649）：主怪血量台阶 / 器魂在位数变化时才推。
	s.refreshBattlePanel(fs)
	// 化魄补发：与骷髅同款，回合末按当前灵魂数强制重发一次（无变化跳过），
	// 防客户端清帧后 74 图标消失不再回来。
	s.refreshSouls(sess, tables)
	// tick 可能致死/全灭 → 补收场判定（基线 _xk_tick 末尾全灭补查同款：
	// 全灭检查在 tick 之前已跑过，毒伤打死最后一只/玩家必须在这里收口，
	// 否则"敌人都死完了还卡在战斗里"）
	if fs.allHeroesDead() || fs.protectedDead() {
		s.FinishFight(fs, sess, false) // 毒伤打死玩家 / 保护单位 = 失败收场
		return
	}
	if s.checkVictory(sess, fs, tables) {
		return // 毒伤打死最后一只（含服输型收场）= 胜利收场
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
	armedFor := fs.Turn.Load()
	fs.TurnMu.Lock()
	active := len(fs.activeParticipantUIDs())
	if fs.DrawDoneEarlyBy == nil {
		fs.DrawDoneEarlyBy = map[uint32]bool{}
	}
	// 全员都在结算前发过 324（单人恒成立）：结算后内联推进；未全员早到时把
	// 已到的 uid 结转为下一回合门控的"已完成"集合，继续等剩余玩家（S2-27）。
	allEarly := active == 0 || len(fs.DrawDoneEarlyBy) >= active
	if allEarly {
		fs.DrawDoneEarlyBy = map[uint32]bool{}
		fs.DrawDoneBy = map[uint32]bool{}
		fs.NextTurnPending = false
	} else {
		fs.DrawDoneBy = fs.DrawDoneEarlyBy
		fs.DrawDoneEarlyBy = map[uint32]bool{}
		fs.NextTurnPending = true
	}
	fs.PendingFor = armedFor
	pendingFor := armedFor
	fs.TurnMu.Unlock()
	if allEarly {
		log.Printf("fight: uid=%d turn=%d 全员 324 先到，同步推进", sess.actor.State.UID, armedFor)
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
		// 超时兜底推进后，仍未交 324 的玩家，其紧邻到达的 324 属于刚被超时
		// 跳过的回合（迟到信号），不是新回合的演绎完成——按 uid 丢弃一次
		// （S2-28：只丢该 uid，不影响其他玩家），避免下一回合结算误判跳回合。
		if fs.IgnoreDrawDoneFor == nil {
			fs.IgnoreDrawDoneFor = map[uint32]bool{}
		}
		for _, uid := range fs.activeParticipantUIDs() {
			if !fs.DrawDoneBy[uid] {
				fs.IgnoreDrawDoneFor[uid] = true
			}
		}
		fs.DrawDoneBy = map[uint32]bool{}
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
	if fs.Finishing || !fs.Active || fs.Turn.Load() != armedFor {
		fs.TurnMu.Unlock()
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
		s.sendBattleTo(fs, playerUID,
			buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
	}
	s.broadcastBattleActive(fs, buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn.Load()), false))
	s.broadcastBattleActive(fs, buildFightMsgString("19", false))
	s.broadcastBattleActive(fs, buildFightMsgString("16,60", false))
	// 16,60 之后重发本机操作者的 6 就绪帧（Python 基线 _fight_round_tail
	// 同款）：客户端收到才激活输入、玩家点技能才发 325。漏发则每回合客户端都
	// 卡"等待中"，我方全程零出手（真机 08:22 录像 10 回合零施法帧实证）。
	// 与开战段 sendReadyFrames 同一函数，按玩家只发本机 op。
	for _, playerUID := range fs.activeParticipantUIDs() {
		s.sendReadyFrames(fs, playerUID)
	}
	// 器魂回血 / 哪吒助战：结算在下回合开始前，并把 BOSS 血条变化下发。
	s.applyAuraTick(fs, sess)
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

// releasePendingCharges 回合末释放本回合缓存的蓄力指令：
// 姿势阶段只缓存指令（不执行效果），这里在**敌方行动之后**重新 Resolve 执行
// 完整效果并下发释放组（用户 2026-12-03 拍板口径：蓄力当回合末释放，
// 不推迟到下一回合）。
//
// 按蓄力单位速度降序释放；招差术 142060 的延时计数 >0 时指令保留到下一回合。
// 返回 true 表示释放过程中已收场（敌方全灭/玩家被尸爆打死），调用方须立即
// return 不再发 17/20/tick。
func (s *Server) releasePendingCharges(sess *session, tables *FightTables) bool {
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
			s.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("51,%d,xuli", cmd.OpID), false))
			continue
		}
		for i := range plans {
			plan := &plans[i]
			if !s.castPlan(sess, plan, tables) {
				// 组流失败：本计划不落库（与普通施法同口径）
				log.Printf("fight: 蓄力释放组流失败 op=%d skill=%s", cmd.OpID, cmd.SkillID)
				continue
			}
			if fs.Finishing {
				return true
			}
			if fs.allHeroesDead() || fs.protectedDead() {
				s.FinishFight(fs, sess, false) // 释放触发的尸爆可能反噬玩家 / 波及保护单位
				return true
			}
			if s.checkVictory(sess, fs, tables) {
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
func (s *Server) resolveOperatorCmd(sess *session, cmd FightCmd, tables *FightTables) {
	fs := sess.getBattle()
	// 「召唤/换宠」分流（用户口径：宠物战死后可召唤另一只上场）：客户端契约里
	// cmd="summon" 的 op 是**玩家 uid**（fightcmd.go 头注释 + 70 面板按钮串），
	// 而 summonHandler 的出手语义要求 op 是已登记灵兽。两者必须按 op 的单位
	// 类型分开路由，否则玩家的召唤指令会被当"异常输入"拒绝（历史缺陷：
	// 换宠 100% 失效，日志「summon 施法者 X 不是已登记灵兽单位」）。
	if cmd.Action == "summon" && fs != nil && fs.Ctx != nil {
		if ut, ok := fs.Ctx.UnitOf(cmd.OpID); !ok || ut == UnitHero {
			s.playerSummonSwitch(sess, cmd, tables)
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
			fs.Turn.Load(), release.CasterID, release.SkillID)
	}
}

// sendPendingCDs 下发本回合 SetCD 登记过的 42 技能CD 包（设计 §4.5：42 在
// 20 之后；调用前 settleTurn 已 TickCDs，故值取递减后的 CDLeft——含 0，保留
// "42,uid,skill,0"完整信息）。发送集合只含本回合实际施放登记项（含 cd=0）：
// 双端在每次 20 同步整表减 1（客户端 cmd_bout_end / 服务端 TickCDs），历史
// 条目无需重发（Python 基线发整表绝对值覆盖是保守做法，两端口径见任务报告）。
// 通知项必在 cds 表中（同进退由 undoSetCD 保证），直接取值不设 ok 防御。
func (s *Server) sendPendingCDs(sess *session) {
	fs := sess.getBattle()
	for _, n := range fs.Ctx.takeCDNotices() {
		left, _ := fs.Ctx.CDLeft(n.uid, n.skill)
		s.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("42,%d,%s,%d", n.uid, n.skill, left), false))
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
func (s *Server) planPerTurnDispel(fs *BattleState, g *ActionGroup) []dispelTarget {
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
			if wire, ok := statusWireKey(victim.Key); ok {
				g.Addons = append(g.Addons, AddonRow{Target: lt.Target, Key: wire, Clear: true})
			}
			break
		}
	}
	return out
}

func (s *Server) tickLingers(sess *session, tables *FightTables) *CastPlan {
	fs := sess.getBattle()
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
	// 本跳各目标的累计增量（正=回血/回蓝，负=掉血/掉蓝）。同一目标的多条 DOT/HOT
	// 必须按 Linger 顺序累计后再算 iHpPercent/iMpPercent，否则每条都按「tick 前
	// 血量」独立计算，最后一条百分比与 applyPlan 落库后的真值不一致（H-4）。
	hpAcc := map[int32]int32{}
	mpAcc := map[int32]int32{}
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
		if lt.Formula != "" || lt.HealPctMax > 0 {
			if lt.RestoreMP {
				// 持续回蓝（镜天 desc「持续回复 (q+3273)/4 法力」）：5 行 + 15 iMpPercent
				if mp, maxMP, ok := fs.Ctx.MPInfoOf(lt.Target); ok && maxMP > 0 {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						cur := int64(mp) + int64(mpAcc[lt.Target])
						if cur < 0 {
							cur = 0
						}
						remain := cur + int64(v)
						if remain > int64(maxMP) {
							remain = int64(maxMP)
						}
						if eff := remain - cur; eff > 0 {
							it.val = int32(eff)
							mpAcc[lt.Target] += int32(eff)
							it.pct = battlePct(int32(remain), maxMP)
							it.hasVal = true
							it.mp = true
						}
					}
				}
			} else if lt.HealPctMax > 0 {
				// 按目标血量上限比例回血（玉虚 153070 请君入梦：每回合 10% 上限）。
				if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp >= 0 && maxHP > 0 {
					v := uint64(math.Round(float64(maxHP) * lt.HealPctMax))
					cur := int64(hp) + int64(hpAcc[lt.Target])
					if cur < 0 {
						cur = 0
					}
					remain := cur + int64(v)
					if remain > int64(maxHP) {
						remain = int64(maxHP)
					}
					effective := remain - cur
					if effective > 0 {
						it.val = int32(effective)
						hpAcc[lt.Target] += int32(effective)
						it.pct = battlePct(int32(remain), maxHP)
						it.hasVal = true
						it.heal = true
					}
				}
			} else if lt.Heal {
				if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp >= 0 {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						// 圣巫（132090）施法侧输出加成：HOT 也吃"所有治疗效果
						// +50%"——按 LingerTick.Owner 查施法者状态，与 emitHeal
						// 同参数 out_heal_bonus_pct（禁止 traits 写法）。
						if lt.Owner != 0 {
							for _, st := range fs.Ctx.StatesOf(lt.Owner) {
								if bonus, ok2 := stateParamFloat(st.Params, "out_heal_bonus_pct"); ok2 && bonus > 0 {
									v = uint64(int64(v) * (100 + int64(bonus)) / 100)
								}
							}
						}
						cur := int64(hp) + int64(hpAcc[lt.Target])
						if cur < 0 {
							cur = 0
						}
						remain := cur + int64(v)
						if remain > int64(maxHP) {
							remain = int64(maxHP)
						}
						// 有效回血量（满血 → 0）：用户口径 2026-12-03——满血时 HOT
						// 不再显示治疗量（雨泽咒/露华引每回合不再对满血目标弹数字），
						// 状态续期 50 行不受影响。
						effective := remain - cur
						if effective > 0 {
							it.val = int32(effective)
							hpAcc[lt.Target] += int32(effective)
							it.pct = battlePct(int32(remain), maxHP)
							it.hasVal = true
							it.heal = true
							// 化魄（132080）条件②：HOT 也算有效治疗，按 Owner
							// 累计实际回血量（满血不累计），回合末 settleHealAcc 结算。
							if lt.Owner != 0 {
								for _, sid := range fs.Ctx.PassivesOf(lt.Owner) {
									if len(sid) >= 6 && sid[:6] == "132080" {
										fs.Ctx.AddHealAcc(lt.Owner, effective)
										break
									}
								}
							}
						}
						// 同帧回蓝（镜天 142070：heal_from_value + restore_mp_from_value
						// 共用同一条 Linger）——hp 行后紧跟 mp 行。
						if lt.MPFormula != "" {
							if mp, maxMP, ok2 := fs.Ctx.MPInfoOf(lt.Target); ok2 && maxMP > 0 {
								if mv, err2 := evalSkillExpr(lt.MPFormula, lt.Scope); err2 == nil && mv > 0 {
									cur := int64(mp) + int64(mpAcc[lt.Target])
									if cur < 0 {
										cur = 0
									}
									rm := cur + int64(mv)
									if rm > int64(maxMP) {
										rm = int64(maxMP)
									}
									if eff := rm - cur; eff > 0 {
										it.mpVal = int32(eff)
										mpAcc[lt.Target] += int32(eff)
										it.mpPct = battlePct(int32(rm), maxMP)
										it.hasMp = true
									}
								}
							}
						}
					}
				}
			} else if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp > 0 && !fs.Ctx.HasState(lt.Target, "无敌") &&
				(lt.Key != "火种" || fireSeedHolderAlive(fs)) {
				// 圣巫无敌（132090）：desc"无敌"全免，DOT 每回合跳伤也拦。
				// 无敌时整段跳过（本跳伤害记 0、不进 convertItems），Rounds 仍由
				// 外层统一递减；不复用 emitDamage，避免暴击/重劫账本重复累计。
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
					hpAcc[lt.Target] -= dmg
					remain := int64(hp) + int64(hpAcc[lt.Target])
					if remain < 0 {
						remain = 0
					}
					it.val = dmg
					it.pct = battlePct(int32(remain), maxHP)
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
	// 破甲层数推进（111040 desc「每回合增加1层，最多5层」）：每回合 +1 层，
	// max_layers 封顶；攻击力加成 = 基础攻击*5%*层数，重发 15 与 52，否则
	// 客户端只有首层数值、层数不涨。
	for _, it := range items {
		if !it.lt.LayerUp || expired[lingerKey{it.lt.Target, it.lt.Key}] {
			continue
		}
		st := fs.Ctx.FindState(it.lt.Target, it.lt.Key)
		if st == nil {
			continue
		}
		maxL := int32(5)
		if v, ok := effInt(st.Params, "max_layers"); ok && v > 0 {
			maxL = v
		}
		if st.Layers < maxL {
			st.Layers++
		}
		if base, ok := effInt(st.Params, "__base_atk"); ok && base > 0 {
			v := int32(math.Round(float64(base) * 0.05 * float64(st.Layers)))
			if st.Attrs == nil {
				st.Attrs = map[string]int32{}
			}
			st.Attrs["iAttack"] = v
			g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iAttack", Value: v})
		}
		if wire, ok := statusWireKey(it.lt.Key); ok {
			g.Addons = append(g.Addons, AddonRow{Target: it.lt.Target, Key: wire, Params: []int32{st.Layers}})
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
		if it.lt.LayerUp { // 破甲常驻：不按回合续期（避免客户端显示 99 回合）
			continue
		}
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
			// 逆境归还（112030/112040 desc「逆境状态消失时，归还所扣除法力值的
			// 一半」）：drain 时把吞噬量的一半写进结算参数，到期与 51 同帧回蓝。
			if st := fs.Ctx.FindState(it.lt.Target, it.lt.Key); st != nil {
				if rf, ok := effInt(st.Params, "refund_mp"); ok && rf > 0 {
					if cur, mx, ok2 := fs.Ctx.MPInfoOf(it.lt.Target); ok2 && mx > 0 {
						add := int32(rf)
						if cur+add > mx {
							add = mx - cur
						}
						if add > 0 {
							pct := battlePct(cur+add, mx)
							g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: add, Kind: "mp", Hit: true})
							g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iMpPercent", Value: pct})
						}
					}
				}
			}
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
	// 玉虚 151020 直线额外自燃：横/纵/斜任一直线上有 ≥3 个火种目标时，
	// 该直线上的所有存活目标再受一次同公式火伤（追加进本 tick 计划）。
	s.appendFireLineBurns(fs, g)
	// 除秽每回合驱散：51 行随本 tick 计划下发，状态表写回在 castPlan 成功后
	dispelDone := s.planPerTurnDispel(fs, g)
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
			// 护盾（同袍 132110）自然到期撤池：状态只挂中心，池成员仍记全部；
			// 到期只撤池、不发雨泽咒（与"被打爆"的 breakPool 区分）。
			if pool := fs.Ctx.ShieldPool(it.lt.Key); pool != nil {
				expirePool(fs, pool, g)
			}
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
	// 除秽驱散真正落状态表（必须在 items 写回之后，否则被快照复活）
	for _, d := range dispelDone {
		fs.Ctx.RemoveState(d.target, d.key)
		fs.Ctx.RecomputeFlags(d.target)
	}
	// 80 变身还原：本回合到期的状态里如果有"变身来源"，把外形改回原样。
	// 客户端 set_resid 只改外观、不会自己恢复，所以还原也必须服务端下发。
	// 与状态到期同一个 tick 包里发，避免出现"状态没了但人还是变的"一帧。
	if len(expired) > 0 {
		e := &engine{ctx: fs.Ctx, g: g}
		for k := range expired {
			e.restoreShape(k.t)
		}
	}
	return &plan
}

// fightTickDebug 回合尾 DOT 跳伤取证日志开关（设计块 F 第 5 步）：打印每个
// Linger 的 key/target/layers/mult/rounds/__base、到期集合与传染登记点，用于
// 定位实战 "327→654 翻倍" 与 "风魂提前传染"。取证已完成（根因=挽歌叠层/层数
// 显示，见 22:43 真机验证），置 false 关闭；保留开关供后续复核。
var fightTickDebug = false

// fireSeedHolderAlive 场上是否有存活的 151020「火种」持有者。151020 desc：
// 「当你在场且非死亡状态，有火种的目标每回合会受到自燃伤害」——持有者阵亡
// 时火种不再跳伤（状态照常到期）。
func fireSeedHolderAlive(fs *BattleState) bool {
	for id := range fs.Ctx.positions {
		if hp, _, ok := fs.Ctx.HPInfoOf(id); ok && hp <= 0 {
			continue
		}
		ids, ok := fs.Ctx.SkillsOf(id)
		if !ok {
			continue
		}
		for _, sid := range ids {
			s := strconv.FormatUint(uint64(sid), 10)
			if len(s) >= 6 && s[:6] == "151020" {
				return true
			}
		}
	}
	return false
}

// appendFireLineBurns 玉虚 151020 直线额外自燃：按阵营内同为 5 列的网格
// （order → row/col），统计横向（同一行）、纵向（同一列）、两条斜线（r-c、
// r+c 相同）上的火种目标数；任一直线 ≥3 个火种目标时，该直线上的**所有
// 存活目标**追加一次同公式火伤（取该线上首个火种 Linger 的冻结公式/快照）。
// 行直接追加进本回合 tick 计划，走与 dot 跳伤相同的血行 + 15 血条口径。
func (s *Server) appendFireLineBurns(fs *BattleState, g *ActionGroup) {
	if g == nil || !fireSeedHolderAlive(fs) {
		return
	}
	type seedUnit struct {
		target  int32
		force   int32
		r, c    int
		formula string
		scope   map[string]uint64
	}
	seeds := []seedUnit{}
	for _, lt := range fs.Ctx.Lingers {
		if lt.Key != "火种" || lt.Formula == "" {
			continue
		}
		hp, _, ok := fs.Ctx.HPInfoOf(lt.Target)
		if !ok || hp <= 0 {
			continue
		}
		pos, ok := fs.Ctx.positions[lt.Target]
		if !ok {
			continue
		}
		r, c := fightRowCol(pos.order)
		seeds = append(seeds, seedUnit{target: lt.Target, force: pos.force, r: r, c: c,
			formula: lt.Formula, scope: lt.Scope})
	}
	if len(seeds) == 0 {
		return
	}
	// line key = "force/kind/value"（kind: r 横 / c 纵 / d 主斜 r-c / a 副斜 r+c）
	lines := map[string][]seedUnit{}
	for _, sd := range seeds {
		pre := strconv.FormatInt(int64(sd.force), 10) + "/"
		lines[pre+"r/"+strconv.Itoa(sd.r)] = append(lines[pre+"r/"+strconv.Itoa(sd.r)], sd)
		lines[pre+"c/"+strconv.Itoa(sd.c)] = append(lines[pre+"c/"+strconv.Itoa(sd.c)], sd)
		lines[pre+"d/"+strconv.Itoa(sd.r-sd.c)] = append(lines[pre+"d/"+strconv.Itoa(sd.r-sd.c)], sd)
		lines[pre+"a/"+strconv.Itoa(sd.r+sd.c)] = append(lines[pre+"a/"+strconv.Itoa(sd.r+sd.c)], sd)
	}
	// 已累计扣减（含本次 tick 已产出的 dot 行），保证 15 血条按累计后血量算。
	acc := map[int32]int32{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value < 0 {
			acc[r.Target] += -r.Value
		}
	}
	for key, list := range lines {
		uniq := map[int32]bool{}
		for _, sd := range list {
			uniq[sd.target] = true
		}
		if len(uniq) < 3 {
			continue
		}
		var force int32
		var kind string
		var lineVal int
		parts := strings.Split(key, "/")
		if len(parts) != 3 {
			continue
		}
		fv, errF := strconv.Atoi(parts[0])
		lv, errL := strconv.Atoi(parts[2])
		if errF != nil || errL != nil {
			continue
		}
		force, kind, lineVal = int32(fv), parts[1], lv
		proto := list[0]
		v64, err := evalSkillExpr(proto.formula, proto.scope)
		if err != nil || v64 == 0 {
			continue
		}
		if v64 > skillMaxDamage {
			v64 = skillMaxDamage
		}
		for id, pos := range fs.Ctx.positions {
			if pos.force != force {
				continue
			}
			hp, maxHP, ok := fs.Ctx.HPInfoOf(id)
			if !ok || hp <= 0 || maxHP <= 0 || fs.Ctx.HasState(id, "无敌") {
				continue
			}
			r, c := fightRowCol(pos.order)
			on := false
			switch kind {
			case "r":
				on = r == lineVal
			case "c":
				on = c == lineVal
			case "d":
				on = r-c == lineVal
			case "a":
				on = r+c == lineVal
			}
			if !on {
				continue
			}
			acc[id] += int32(v64)
			remain := hp - acc[id]
			if remain < 0 {
				remain = 0
			}
			g.Rows = append(g.Rows, EffectRow{Target: id, Value: -int32(v64), Kind: "hp", Hit: true})
			g.Percents = append(g.Percents, PercentRow{Target: id, Prop: "iHpPercent",
				Value: battlePct(int32(remain), maxHP)})
		}
	}
}

// tickVxTianleiShield 玉虚 152070 天雷噬法：每 4 回合获得一个金光神盾，被控制
// （FlagNoAct）时不发动；吸收量按**角色实际学习的 152040 金光神盾等级公式**
// 计算（未学回落该组最高档）。盾持续 3 回合（desc 未写，与同袍 132110 同口径）。
func (s *Server) tickVxTianleiShield(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	if fs.Turn.Load()%4 != 0 {
		return
	}
	holders := fs.Ctx.HoldersOfPassive("152070")
	if len(holders) == 0 {
		return
	}
	plan := CastPlan{CasterID: holders[0], SkillID: tickShellSkillID,
		Groups: []ActionGroup{{}}, Tick: true}
	g := &plan.Groups[0]
	applied := false
	for _, fid := range holders {
		if fs.Ctx.HasFlag(fid, FlagNoAct) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
			continue
		}
		attrs, ok := fs.Ctx.AttrsOf(fid)
		if !ok {
			continue
		}
		eng := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{
			Caster: fid, SkillID: "152070", Scope: copyScope(attrs)}}
		expr, ok := eng.knownSkillFormulaExpr(fid, "152040")
		if !ok {
			log.Printf("fight: [天雷噬法] fid=%d 无可用 152040 公式，跳过本次给盾", fid)
			continue
		}
		def := Effect{Type: "shield", Params: map[string]any{
			"state":           "金光神盾",
			"absorb_formula":  expr,
			"turns":           float64(3),
			"heal_pct_on_end": float64(50),
			"target":          map[string]any{"side": "self"},
		}}
		if err := eng.applyShield(def); err != nil {
			log.Printf("fight: [天雷噬法] fid=%d 给盾失败: %v", fid, err)
			continue
		}
		applied = true
	}
	if !applied {
		return
	}
	if s.castPlan(sess, &plan, tables) {
		return
	}
	// 组流失败：撤回已写入的状态/池/Linger（与 tick 同进退）。
	for _, fid := range holders {
		fs.Ctx.RemoveState(fid, "金光神盾")
	}
	fs.Ctx.RemoveShieldPool("金光神盾")
	kept := fs.Ctx.Lingers[:0]
	for _, lt := range fs.Ctx.Lingers {
		if lt.Key == "金光神盾" {
			continue
		}
		kept = append(kept, lt)
	}
	fs.Ctx.Lingers = kept
}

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
	// 转化治疗不是「主动治疗技能」：满血时也保留行（用户口径 2026-12-03 只约束
	// 主动治疗不弹数字），落库由 applyPlan 上限钳制防溢出。
	return e.emitHeal(targets[0], amount, false)
}

// randomAliveEnemy 随机一只与 exclude 不同的活怪（风魂传染用）；保护单位不入选。
func (s *Server) randomAliveEnemy(fs *BattleState, exclude int32) int32 {
	cands := []int32{}
	for _, e := range fs.Enemies {
		if e.ID != exclude && e.HP > 0 && !e.Protected {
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
	markDies(sess.getBattle(), plan)
	// 清谈（162070）：desc「持续火伤害，每回合增加，直到目标攻击或者使用技能」
	// ——目标做出攻击/施法动作即结束清谈：移除状态 + Linger，51 行随本组下发。
	// tick 壳（dot 结算）不触发，否则清谈在每回合末跳伤时被自己清掉。
	//
	// 这里只**登记 51 行**，真正 RemoveState 延后到组流成功之后：组流失败时
	// 客户端收不到 51，若服务端先删状态就会出现双端分叉（H-9）。
	removeQingtan := false
	if !plan.Tick && len(plan.Groups) > 0 {
		if fs := sess.getBattle(); fs != nil && fs.Ctx != nil && fs.Ctx.HasState(plan.CasterID, "清谈") {
			if wire, ok := statusWireKey("清谈"); ok {
				plan.Groups[0].Addons = append(plan.Groups[0].Addons,
					AddonRow{Target: plan.CasterID, Key: wire, Clear: true})
			}
			removeQingtan = true
		}
	}
	// 元清散（163040）：「此状态下的目标每次施放技能…会回复 (强地+常数)*0.3
	// 气血」——施放侧在此结算（受击侧在 emitDamage）；公式与属性快照在挂状态
	// 时冻结到状态 Params.__scope。
	if !plan.Tick && len(plan.Groups) > 0 {
		if fs := sess.getBattle(); fs != nil && fs.Ctx != nil {
			if st := fs.Ctx.FindState(plan.CasterID, "元清散"); st != nil {
				if expr, ok := effString(st.Params, "on_cast_heal_formula"); ok && expr != "" {
					var scope map[string]uint64
					if sc, ok3 := st.Params["__scope"].(map[string]uint64); ok3 {
						scope = copyScope(sc)
					}
					if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
						e := &engine{ctx: fs.Ctx, g: &plan.Groups[0], env: &EffectEnv{Caster: plan.CasterID}}
						e.emitHeal(plan.CasterID, int64(v), true)
					}
				}
			}
		}
	}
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
	if removeQingtan {
		if fs := sess.getBattle(); fs != nil && fs.Ctx != nil {
			fs.Ctx.RemoveState(plan.CasterID, "清谈")
			e := &engine{ctx: fs.Ctx, g: &plan.Groups[0], env: &EffectEnv{Caster: plan.CasterID}}
			e.recomputeFlags(plan.CasterID)
		}
	}
	// 动作流是整回合的世界事件，全员广播（S2-20）。单人等价。
	// 含 40「即时添加战士」的组流整条 UTF-8 下发：40 行首词是中文
	// （fight_protocol.lua.dec 按文本首词分发），GBK 路径会把中文打成 '?'。
	s.broadcastBattle(sess.getBattle(), BuildFightMsg(cmds, planNeedsUTF8(plan)))
	// 本回合动作组计数：判胜收场时按它推算客户端播完队列还需多久（见 FinishFight）。
	if fs := sess.getBattle(); fs != nil {
		fs.TurnMu.Lock()
		fs.TurnActionGroups += len(plan.Groups)
		fs.TurnMu.Unlock()
	}
	applyPlan(sess.getBattle(), plan)
	// 触发框架（#59）：cast 事件——非壳计划发射后对施法者触发（玩家/灵兽/
	// 敌方统一覆盖；悔梦/沉梦「使用特定技能时」口径）。壳计划（dot/hot tick、
	// on_death/触发自身）不重入，防 trigger→cast→trigger 无限链。
	if !plan.Tick {
		s.fireStandaloneTriggers(sess, tables, plan.CasterID, TriggerMeta{Skill: plan.SkillID}, TriggerCast)
		// 八景宫 162010/162040：状态持有者施法钩子——「反噬状态下的目标
		// 每次施放技能都会叠加一层反噬」「木强则折状态下每次使用法术增加
		// 一层迟缓并刷新」。挂在敌方身上的状态，cast 触发（只对施法者已学
		// 被动生效）覆盖不到，故在此按状态 Params.on_cast_stack 叠层。
		s.fireStateCastHooks(sess, tables, plan.CasterID, plan.SkillID)
	}
	// M5 死亡后置钩子：on_death 状态触发（尸爆爆炸/玄火针复活）+ 死亡单位
	// 状态/标记/挂账清理。递归深度 3 防连环尸爆死循环。
	died := planDiedIDs(plan)
	if len(died) > 0 {
		// 死亡喊话（设计 §13.2）：本批死亡里配了 death_bubble 的单位在头顶留一句
		// （「哪吒小儿……你赢了……」「碎！」）。放在死亡记账之前——玩家看到它倒下
		// 的同时听到这句，叙事才连贯；晚到下一回合就成了没来由的鬼话。
		s.fireDeathBubbles(sess.getBattle(), died)
		// 器魂被拆：面板立刻改口（「器魂 2 具在位」→「1 具」），不等回合末——
		// 拆完的即时反馈正是设计里那个核心博弈的奖励。
		s.refreshBattlePanel(sess.getBattle())
		// 掠骨 131060：死亡当刻实时入账并下发 50/52（用户口径：任意单位死亡
		// +1、自己本系技能击杀共 +2，战斗内必须实时可见）。放在 runOnDeath
		// 之前：本组直接击杀先结算，on_death 连锁打死的单位由递归 castPlan
		// 各自入账，不会重复也不会漏。
		for _, d := range died {
			sess.getBattle().Ctx.NoteDeath(d, plan.CasterID, plan.SkillID)
		}
		s.awardSkulls(sess, tables)
		s.runOnDeath(sess, tables, died, 1)
		// 死亡分裂（杀劫副本「大宝→小宝→小小宝」）：on_death 之后处理，爆炸扣血
		// 与 40 即时添加战士入场；分裂组若把玩家打死，由主流程的全灭检查收口。
		s.spawnSplits(sess, tables, died)
		// 杀劫 BOSS 战分阶段（东海敖丙）：按 BOSS 血量阈值补充新单位/变身/哪吒助战。
		s.spawnPhases(sess, tables)
		// 无极玄关机制死亡结算（设计 §9 OnActionResolved）：复仇/尸爆/同命锁链。
		s.xuanGuanAfterPlan(sess, tables, plan)
	}
	// 骷髅数变化（获得/消耗）实时同步：命令 75，不占动作组。
	s.flushSkull(sess, false)
	// 灵魂数变化（化魄入账/耗灵魂技能消耗）实时同步：命令 74，不占动作组。
	s.flushSoul(sess, false)
	// 同袍（132110）格子罩子：施放成功即把罩子钉在**点选格**（88 添加格子特效，
	// 固定位置不跟单位走）；池被击爆或 3 回合到期由 syncGridEffects 发 89 收掉。
	// Python 基线 _pao_grid_effect（stub_login.py:5943）同款。
	if plan.CasterID == int32(sess.getBattle().primaryUID()) && len(plan.SkillID) >= 6 &&
		plan.SkillID[:6] == "132110" {
		s.spawnGridEffect(sess, plan.Order, "同袍", "pao_fixed", 3)
	}
	// 任意计划后检查：同袍池已被击爆 → 立即收掉格子（不等回合末）。
	s.syncGridEffects(sess, false)
	// 即时胜利收场（P0 修复，2026-12-08）：敌方在本条计划内被全部清空时必须
	// 当场收场，不能只等回合末 settleTurn 的 checkVictory。
	//
	// 根因（无极玄关第 21 层「同生共死」真机 uid=100008 卡死）：castPlan 只负责
	// 下发/落库/死亡结算，胜利判定只挂在 settleTurn 的回合末。一旦某个机制
	// （twin 复活、护主复活、假死补刀）在死亡结算里改动血量，或玩家在
	// 「本回合动作已全部出完」后客户端不再提交 325，回合就推进不到结算点，
	// 表现为「敌方全死但战斗永远不结束」。
	//
	// 放在这里而不是更早，是为了让 xuanGuanAfterPlan 的复活/待复活状态先落地
	// ——canFinish 会据此拒绝在复活额度未用尽时收场。
	s.maybeFinishOnWipe(sess, tables)
	return true
}

// maybeFinishOnWipe 敌方必须击杀单位全灭时立即收场。
//
// 只在「真的再也打不下去」时收场：canFinish 仍会拦住假死/护主等待复活的情形，
// 因此不会把同生共死降级成普通怪。收场失败（composer 拒绝等）时不动状态，
// 让回合末的常规 checkVictory 兜底。
func (s *Server) maybeFinishOnWipe(sess *session, tables *FightTables) {
	if s == nil || sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	if fs.Finishing || !fs.Active {
		return
	}
	if fs.aliveMustKillEnemies() > 0 {
		return
	}
	// 保护单位全死是判负路径，交给 settleTurn 处理，避免这里抢先判胜。
	if fs.protectedDead() {
		return
	}
	// 服输型主怪仍存活时不能在这里收场：checkVictory 会为它发一条 83 逃跑计划，
	// 那条计划又走 castPlan → maybeFinishOnWipe → checkVictory，形成无限递归
	// （单测实测栈溢出 1GB）。服输收场仍由 settleTurn 的常规路径处理。
	if fs.aliveSurrenderEnemy() != nil {
		return
	}
	// 防重入：用独立的标志而不是 Finishing。Finishing 是 FinishFight 的幂等
	// 哨兵，预置它会让真正的 FinishFight 直接 return（Active 永远不清、回城
	// 包永远不发）。
	if fs.wipeFinishing {
		return
	}
	fs.wipeFinishing = true
	defer func() { fs.wipeFinishing = false }()
	if s.checkVictory(sess, fs, tables) {
		log.Printf("fight: turn=%d 敌方全灭，即时收场", fs.Turn.Load())
	}
}

// planNeedsUTF8 判断组流是否必须以 UTF-8 下发：
//   - 40「即时添加战士」行首词是中文，GBK 路径会打成 '?'；
//   - 4/5 伤害行的「暴击」附加标记也是中文，客户端 action_check_damage 用
//     string.find(t,"暴击") 判断是否显示暴击样式，GBK 替换后暴击表现丢失。
func planNeedsUTF8(plan *CastPlan) bool {
	if plan == nil {
		return false
	}
	for _, g := range plan.Groups {
		if len(g.AddFighters) > 0 {
			return true
		}
		for _, r := range g.Rows {
			if r.Crit {
				return true
			}
		}
	}
	return false
}

// gridEffectRow 格子特效登记（同袍罩子）：客户端 88 挂固定格、89 删除。
// last_time=-1 无限播放，生命周期由服务端倒计时（Left）与池状态控制。
type gridEffectRow struct {
	ID      string
	Order   int32
	Left    int32
	PoolKey string
}

// spawnGridEffect 发 88「添加格子特效」（7/1 … 2/8 壳组，固定 force/order、
// pao_fixed、-1 无限），并登记 3 回合倒计时。同池已有格子时跳过（避免叠特效）。
func (s *Server) spawnGridEffect(sess *session, order int32, poolKey, effectType string, turns int32) {
	fs := sess.getBattle()
	for _, ge := range fs.GridEffects {
		if ge.PoolKey == poolKey {
			return
		}
	}
	id := fmt.Sprintf("ge_%s_%d", poolKey, fs.Turn.Load())
	fs.GridEffects = append(fs.GridEffects, gridEffectRow{
		ID: id, Order: order, Left: turns, PoolKey: poolKey,
	})
	msg := fmt.Sprintf("7,1110101;1;88,1,%d,%s,%s,-1,0;2;8", order, id, effectType)
	s.broadcastBattle(fs, buildFightMsgString(msg, false))
}

// syncGridEffects 回收格子特效：dec=true 时先递减回合数；池已被移除（击爆/到期）
// 或倒计时归零 → 发 89「删除特效」收掉。dec=false 只做击爆即时回收。
func (s *Server) syncGridEffects(sess *session, dec bool) {
	fs := sess.getBattle()
	if len(fs.GridEffects) == 0 {
		return
	}
	kept := make([]gridEffectRow, 0, len(fs.GridEffects))
	removed := []string{}
	for _, ge := range fs.GridEffects {
		if dec {
			ge.Left--
		}
		if fs.Ctx.ShieldPool(ge.PoolKey) == nil || ge.Left <= 0 {
			removed = append(removed, ge.ID)
			continue
		}
		kept = append(kept, ge)
	}
	fs.GridEffects = kept
	if len(removed) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("7,1110101;1")
	for _, id := range removed {
		b.WriteString(";89,")
		b.WriteString(id)
	}
	b.WriteString(";2;8")
	s.broadcastBattle(fs, buildFightMsgString(b.String(), false))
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
	fs := sess.getBattle()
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
		// 清场前的状态名快照：479 索命 death 触发的顶层
		// require_caster_state=梦魇 要在状态被 cleanupDead 清掉后仍能判定。
		stateSnapshot := []string{}
		for _, st := range fs.Ctx.StatesOf(fid) {
			stateSnapshot = append(stateSnapshot, st.Key)
		}
		// 特化钩子资格（#62）：重生/同仇敌忾持有者也进结算（数据管道不为
		// 这些组挂 trigger defs，钩子自带几率掷骰）
		special := fs.summonHasGroup(fid, "495", "375", "385")
		// 死亡单位清场：状态/标记/嘲讽/挂账（复活由 on_death 效果重新加血，
		// 51,die 行在 revive 内产出）
		cleanupDead(fs, fid)
		// 主人阵亡事件候选（神兽 960 生死劫）：死亡单位是英雄时，其在场灵兽
		// 收到 master_death（灵兽自身阵亡不派发——heroUIDOf 只认英雄）。
		masterSummons := []int32{}
		if uid := fs.heroUIDOf(fid); uid != 0 {
			for _, sfid := range fs.summonsOfOwner(uid) {
				if hp, _, ok := fs.Ctx.HPInfoOf(sfid); ok && hp > 0 {
					masterSummons = append(masterSummons, sfid)
				}
			}
		}
		if len(defs) == 0 && len(trigLeave) == 0 && len(trigDeath) == 0 && !special && len(masterSummons) == 0 {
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
		deathMeta := TriggerMeta{StateSnapshot: stateSnapshot}
		te.fireTriggers(TriggerLeave, fid, deathMeta)
		te.fireTriggers(TriggerDeath, fid, deathMeta)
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
		// master_death 派发放到死亡计划之后：客户端先看主人倒地，再接收灵兽
		// 状态变化（减益/免疫解除），顺序与画面一致。
		for _, sfid := range masterSummons {
			s.fireStandaloneTriggers(sess, tables, sfid, TriggerMeta{Other: fid}, TriggerMasterDeath)
		}
	}
}

// settleChongjie 重劫（九黎 131110 被动）回合末结算：目标本回合在重劫状态下
// 累计的直接伤害 × 冻结比例（20/25/30%）再打一次地属性伤害。
//
// 时序：settleTurn 在 tickLingers 之后调用——dot 跳伤已结算，turns=1 的重劫
// 状态也已由 tick 清掉（发 51）；但账本独立于状态表，因此仍可结算。
// 结算走 tick 壳（无 11/12/13），4 行负伤害 + 15 血条与 dot 同帧形态一致。
func (s *Server) settleChongjie(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	targets := fs.Ctx.ChongjieTargets()
	if len(targets) == 0 {
		return
	}
	plan := CastPlan{CasterID: targets[0], SkillID: tickShellSkillID, Groups: []ActionGroup{{}}, Tick: true}
	g := &plan.Groups[0]
	acc := map[int32]int32{}
	for _, fid := range targets {
		dmg, pct, ok := fs.Ctx.ChongjieAcc(fid)
		if !ok {
			continue
		}
		if pct <= 0 {
			pct = 30 // 数据缺失兜底取满级口径
		}
		v := int32(int64(dmg) * int64(pct) / 100)
		hp, maxHP, okHP := fs.Ctx.HPInfoOf(fid)
		fs.Ctx.ClearChongjie(fid) // 无论是否打出，账本只结算一次
		if v <= 0 || !okHP || maxHP <= 0 || hp <= 0 {
			continue
		}
		acc[fid] += v
		remain := hp - acc[fid]
		if remain < 0 {
			remain = 0
		}
		g.Rows = append(g.Rows, EffectRow{Target: fid, Value: -v, Kind: "hp", Hit: true})
		g.Percents = append(g.Percents, PercentRow{Target: fid, Prop: "iHpPercent",
			Value: battlePct(int32(remain), maxHP)})
		log.Printf("fight: [重劫] fid=%d 累计=%d pct=%d 追加=%d", fid, dmg, pct, v)
	}
	if len(g.Rows) == 0 {
		return
	}
	s.castPlan(sess, &plan, tables)
}

// settleHealAcc 化魄（九黎 132080 被动）回合末结算：本回合累计有效治疗
// 每满 10000 点 +1 灵魂（冻结口径；基线 stub_login.py:4319-4324 写死 10000，
// 132080 数据无阈值 formula）。账本独立于状态表，emitHeal 与 tickLingers
// HOT 两条治疗路径都写入，回合末一次结算并清零。
func (s *Server) settleHealAcc(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	const healPerSoul int64 = 10000
	for _, fid := range fs.Ctx.HealAccHolders() {
		acc := fs.Ctx.TakeHealAcc(fid)
		if acc <= 0 {
			continue
		}
		n := acc / healPerSoul
		if n > 10 {
			n = 10 // 单回合最多补满 cap，防异常累计
		}
		// 余数**跨回合累计**（基线 stub_login.py:4319-4324 `while _acc>=10000:
		// _acc-=10000` 保留余数）：旧实现 Take 后整段丢弃，单回合有效治疗不足
		// 10000 时化魄永远攒不到灵魂（真机 12-03「灵魂积攒不对/变身缺 2 灵魂」）。
		if n == 0 {
			fs.Ctx.AddHealAcc(fid, acc)
			continue
		}
		before := fs.Ctx.ResourceOf(fid, "soul")
		after := fs.Ctx.AddResource(fid, "soul", int32(n))
		if after == before {
			continue // 已达 132080 登记的 soul cap（10）
		}
		// 满额部分扣掉，余数放回账本继续跨回合累计。
		if rest := acc - n*healPerSoul; rest > 0 {
			fs.Ctx.AddHealAcc(fid, rest)
		}
		fs.Ctx.MarkSoulDirty()
		log.Printf("fight: [化魄] fid=%d 有效治疗=%d 灵魂 %d->%d（+%d）", fid, acc, before, after, n)
	}
}

// awardSkulls 掠骨（九黎 131060 被动）实时入账：本回合的死亡事件每有一个
// 单位，所有学会掠骨的单位 +1 骷髅；若致死归属是该单位且技能属 131 系，再 +1
// （即自己技能击杀共 +2）。上限由掠骨等级在开战时登记的 skull cap 收口（8/9/10）。
//
// 调用点：castPlan 判死之后、runOnDeath 之前——用户口径要求战斗内实时看到
// 骷髅数变化，不能等到回合末（旧实现在 settleTurn 统一入账，图标延迟一整回合）。
func (s *Server) awardSkulls(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	events := fs.Ctx.TakeDeaths()
	if len(events) == 0 {
		return
	}
	holders := fs.Ctx.HoldersOfPassive("131060")
	if len(holders) == 0 {
		return
	}
	for _, h := range holders {
		add := skullIncrements(events, h)
		if add <= 0 {
			continue
		}
		before := fs.Ctx.ResourceOf(h, "skull")
		after := fs.Ctx.AddResource(h, "skull", add)
		if after == before {
			continue // 已达掠骨上限
		}
		fs.Ctx.MarkSkullDirty()
		log.Printf("fight: [掠骨] fid=%d 骷髅 %d->%d（本回合死亡 %d）", h, before, after, len(events))
	}
}

// skullIncrements 掠骨单单位的入账增量（纯函数，便于守卫测试）：
// 战场任何单位死亡 +1；致死归属是该单位且技能属 131 系时再 +1。
func skullIncrements(events []deathEvent, holder int32) int32 {
	n := int32(0)
	for _, ev := range events {
		n++
		if ev.killer == holder && len(ev.skill) >= 3 && ev.skill[:3] == "131" {
			n++
		}
	}
	return n
}

// skullCountPayload 构造骷髅数命令流（75 有值 / 51 归零撤图标，包在 7…8 内）。
// 75 的原因见 pushSkullCount 注释。
func skullCountPayload(uid, n int32) []byte {
	cmds := []fightbuilder.Cmd{{7, "1110101"}, {1}}
	if n > 0 {
		cmds = append(cmds, fightbuilder.Cmd{75, uid, n})
	} else {
		cmds = append(cmds, fightbuilder.Cmd{51, uid, "kulou"})
	}
	cmds = append(cmds, fightbuilder.Cmd{2}, fightbuilder.Cmd{8})
	return BuildFightMsg(cmds, false)
}

// pushSkullCount 下发骷髅数：战斗命令 **75**（不是 50/52）。
//
// 客户端把 75 硬编码成 addon_id=kulou、bout=999（永久）、param_list={数量}，
// 「当前骷髅数：%s」角标读的是 param_list[1]；而 [50] 只能带 bout、带不了
// param_list，数量结构上就显示不出来，bout 还会被当成"剩余回合"
// （2026-12-03 用户看到"剩余 6 回合"即此）。量归零改用 51 撤图标。
func (s *Server) pushSkullCount(sess *session, uid, n int32) {
	s.sendPacket(sess, skullCountPayload(uid, n))
}

// flushSkull 把当前骷髅数同步给客户端（force=false 只在变化时发；回合末
// force=true 必发——客户端 fight_prop_wnd.set_hero 会 clear 掉所有图标，
// 不重发会导致"图标消失后再也不回来"）。
// 骷髅数只发给资源持有者本人（S2-21），且按持有者逐个比较/记账（S2-36）：
// 多玩家/多持有者各持各的 131060，谁的数变了就只给谁发，互不覆盖。
func (s *Server) flushSkull(sess *session, force bool) {
	fs := sess.getBattle()
	if fs == nil || fs.Ctx == nil {
		return
	}
	dirty := fs.Ctx.TakeSkullDirty()
	if !force && !dirty {
		return
	}
	holders := fs.Ctx.HoldersOfPassive("131060")
	if len(holders) == 0 {
		return
	}
	for _, holder := range holders {
		n := fs.Ctx.ResourceOf(holder, "skull")
		if !force && n == fs.Ctx.SkullShownBy(holder) {
			continue
		}
		owner, ok := fs.ownerOfFID(holder)
		if !ok {
			owner = fs.primaryUID()
		}
		s.sendBattleTo(fs, owner, skullCountPayload(holder, n))
		fs.Ctx.SetSkullShownBy(holder, n)
	}
}

// refreshSkulls 回合末强制重发骷髅数（客户端清帧后图标需要重新挂）。
func (s *Server) refreshSkulls(sess *session, tables *FightTables) {
	s.flushSkull(sess, true)
}

// soulCountPayload 构造灵魂数命令流（74 有值 / 51 归零撤图标，包在 7…8 内）。
func soulCountPayload(uid, n int32) []byte {
	cmds := []fightbuilder.Cmd{{7, "1110101"}, {1}}
	if n > 0 {
		cmds = append(cmds, fightbuilder.Cmd{74, uid, n})
	} else {
		cmds = append(cmds, fightbuilder.Cmd{51, uid, "linghun"})
	}
	cmds = append(cmds, fightbuilder.Cmd{2}, fightbuilder.Cmd{8})
	return BuildFightMsg(cmds, false)
}

// pushSoulCount 下发灵魂数：战斗命令 **74**（不是 50/52，仿 pushSkullCount 的 75）。
// 客户端把 74 硬编码成 addon_id=linghun、bout=999、param_list={数量}，
// 「当前灵魂数：%s」角标读 param_list[1]；50 带不了 param_list，bout 还会被
// 当成剩余回合。归零发 51,uid,linghun 撤图标。
func (s *Server) pushSoulCount(sess *session, uid, n int32) {
	s.sendPacket(sess, soulCountPayload(uid, n))
}

// flushSoul 把当前灵魂数同步给客户端（force=false 只在变化时发；回合末
// force=true 必发——客户端 fight_prop_wnd.set_hero 会 clear 掉所有图标）。
// 灵魂数只发给资源持有者本人（S2-21），按持有者逐个比较/记账（S2-36）。
func (s *Server) flushSoul(sess *session, force bool) {
	fs := sess.getBattle()
	if fs == nil || fs.Ctx == nil {
		return
	}
	dirty := fs.Ctx.TakeSoulDirty()
	if !force && !dirty {
		return
	}
	// 灵魂源是化魄 132080（与骷髅源掠骨 131060 同款登记口径）。
	holders := fs.Ctx.HoldersOfPassive("132080")
	if len(holders) == 0 {
		return
	}
	for _, holder := range holders {
		n := fs.Ctx.ResourceOf(holder, "soul")
		if !force && n == fs.Ctx.SoulShownBy(holder) {
			continue
		}
		owner, ok := fs.ownerOfFID(holder)
		if !ok {
			owner = fs.primaryUID()
		}
		s.sendBattleTo(fs, owner, soulCountPayload(holder, n))
		fs.Ctx.SetSoulShownBy(holder, n)
	}
}

// refreshSouls 回合末强制重发灵魂数（客户端清帧后图标需要重新挂）。
func (s *Server) refreshSouls(sess *session, tables *FightTables) {
	s.flushSoul(sess, true)
}

// expirePool 护盾自然到期（turns 走完）撤池：清成员状态 + 移除池。
// 客户端 51 行已由 tickLingers 的到期 Linger 统一发（中心），非中心成员本就
// 没有 50 行/状态，无需补发。**不触发 on_break_rain**——雨泽咒是"被打爆"
// 才给（breakPool），desc 明确"3 回合到期没打爆不给"。
func expirePool(fs *BattleState, pool *shieldPool, g *ActionGroup) {
	// 玉虚 152040：自然到期同样视为「盾消失」，按已吸收量的 50% 回血。
	// 用户拍板：含自然到期（非仅被打碎）。回血行走本回合 tick 计划，与 51 同帧。
	if g != nil && pool.HealPctOnEnd > 0 && pool.Absorbed > 0 && pool.caster != 0 {
		if hp, maxHP, ok := fs.Ctx.HPInfoOf(pool.caster); ok && maxHP > 0 {
			heal := pool.Absorbed * pool.HealPctOnEnd / 100
			if int64(hp)+heal > int64(maxHP) {
				heal = int64(maxHP - hp)
			}
			if heal > 0 {
				pct := battlePct(int32(hp)+int32(heal), maxHP)
				g.Rows = append(g.Rows, EffectRow{Target: pool.caster, Value: int32(heal), Kind: "hp", Hit: true})
				g.Percents = append(g.Percents, PercentRow{Target: pool.caster, Prop: "iHpPercent", Value: int32(pct)})
			}
		}
	}
	for fid := range pool.Members {
		fs.Ctx.RemoveState(fid, pool.Key)
	}
	fs.Ctx.RemoveShieldPool(pool.Key)
}

// cleanupDead 死亡单位清场（状态表/控制标记/嘲讽/Linger/吸收池成员移除）。
func cleanupDead(fs *BattleState, fid int32) {
	for _, st := range append([]*activeState{}, fs.Ctx.StatesOf(fid)...) {
		// 尸爆 131100：desc「尸爆状态下无法复活」——状态即将被清，先把禁复活
		// 标记落到 ctx（复活技在清场之后才查，查状态表已经查不到）。数据驱动：
		// 读 block_revive 声明，不硬编码状态名，后续同类状态可直接复用。
		if blk, ok := st.Params["block_revive"].(bool); ok && blk {
			fs.Ctx.MarkBlockRevive(fid)
		}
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

// clampUnit 把一次增量落到 [0, max] 区间（max<=0 只钳下限）。
func clampUnit(cur, delta, max int32) int32 {
	n := int64(cur) + int64(delta)
	if n < 0 {
		n = 0
	}
	if max > 0 && n > int64(max) {
		n = int64(max)
	}
	return int32(n)
}

// applyPlan 把 CastPlan 的数值行落库到 BattleState：目标为玩家写
// FightPlayer.HP/MP，为灵兽写回 SummonInstance.HP/MP（T7 M1：灵兽真掉血，
// 与 HPInfo/S2C 406 的实例 HP 一致），否则查 Enemies 写对应字段。
// 法宝无血蓝字段，不落库（固定 1/1）。血/蓝钳 0 下限兜底状态非负（计划行
// 数值与 15 百分比的一致性由 handler/markDies 保证，这里只管状态）。
func applyPlan(fs *BattleState, plan *CastPlan) {
	for _, g := range plan.Groups {
		for _, r := range g.Rows {
			if p := fs.playerOfFID(r.Target); p != nil {
				switch r.Kind {
				case "hp":
					mx, _ := fs.unitMaxHP(p.HeroFID)
					p.HP = clampUnit(p.HP, r.Value, mx)
				case "mp":
					mx, _ := fs.unitMaxMP(p.HeroFID)
					p.MP = clampUnit(p.MP, r.Value, mx)
				}
				continue
			}
			if s := fs.summonByID(r.Target); s != nil {
				switch r.Kind {
				case "hp":
					mx, _ := fs.unitMaxHP(r.Target)
					s.HP = uint32(clampUnit(int32(s.HP), r.Value, mx))
				case "mp":
					mx, _ := fs.unitMaxMP(r.Target)
					s.MP = uint32(clampUnit(int32(s.MP), r.Value, mx))
				}
				continue
			}
			for _, e := range fs.Enemies {
				if e.ID != r.Target {
					continue
				}
				switch r.Kind {
				case "hp":
					alive := e.HP > 0
					e.HP = clampUnit(e.HP, r.Value, e.MaxHP)
					// 记录死亡回合（31030「两个小宝同一回合内死亡」的判定数据）：
					// 只记首次死亡，复活后再死沿用首次回合号。
					if alive && e.HP <= 0 && e.DeathTurn == 0 {
						e.DeathTurn = fs.Turn.Load()
					}
				case "mp":
					e.MP = clampUnit(e.MP, r.Value, e.MaxMP)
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
	// 候选池：全部存活英雄（S2-30，多玩家化）+ 全部存活灵兽；法宝永不入选。
	// aliveHeroes 已按 HP>0 过滤，这里再按 FlagUntargetable（封印/隐身）过滤；
	// 灵兽仍遍历 Ctx.SummonIDs（全部灵兽），逐个过滤 hp<=0 / FlagUntargetable。
	cands := []int32{}
	for _, fid := range fs.aliveHeroes() {
		if fs.Ctx.HasFlag(fid, FlagUntargetable) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp > 0 {
			cands = append(cands, fid)
		}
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

// buildEnemySpellPlan 法系敌人施放法术（用户 2026-12-03：普通遇敌 5 个敌人、
// 其中 2 个会释放法术）。与玩家施法共用同一效果引擎与 composer 唯一出口：
// 13 放法动画 + 技能表 effect_defs 效果，目标固定为本次 AI 选中的玩家单位。
// skill 是本次选中的技能（玄关职业组或旧的单技能），零值（ID 空）返回 nil。
func (s *Server) buildEnemySpellPlan(fs *BattleState, e *FightEnemy, target int32, skill EnemySkill) *CastPlan {
	if e == nil || skill.ID == "" {
		return nil
	}
	data, err := LoadSkillData()
	if err != nil {
		return nil
	}
	info := data.ByID[skill.ID]
	if info == nil {
		return nil
	}
	defs := data.EffectDefsOf(skill.ID)
	if len(defs) == 0 {
		return nil
	}
	resolved, err := resolveEffectFormulas(defs, info.Formulas)
	if err != nil {
		log.Printf("fight: 敌方法术公式解析失败 enemy=%d skill=%s: %v", e.ID, skill.ID, err)
		return nil
	}
	// 敌方面板化公式作用域（设计 §4.5）：普攻与技能共用同一套面板口径，
	// 状态/机制加成（狂暴、复仇、嘲讽降攻等）同时作用于普攻与技能。
	scope := enemySkillScope(fs, e)
	// 组目标（设计 §4.2）：统一走 enemySkillGroupSpec —— 组审核 target、scope
	// 范围、效果声明阵营（治疗/增益）依次回退，最后才是敌方点选单体。side 交给
	// targetsOf 按 EnemyCast 视角翻转。
	groupSpec := enemySkillGroupSpec(data, info, skill.ID)
	// 中心 = AI 选中的单位（敌对=玩家、友方=友军）；CmdForce/CmdOrder 与 13
	// 放法落点保持一致（设计 §4.2）。目标未登记站位时沿用旧口径玩家位。
	centerForce, centerOrder := int32(1), fightSelfOrder
	if f, o, ok := fs.Ctx.PositionOf(target); ok {
		centerForce, centerOrder = f, o
	}
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: e.ID, SkillID: skill.ID, Scope: scope,
		CmdForce: centerForce, CmdOrder: centerOrder,
		GroupSpec: groupSpec, EnemyCast: true,
	}
	if err := runEffectDefs(fs.Ctx, g, resolved, env); err != nil {
		log.Printf("fight: 敌方法术结算失败 enemy=%d skill=%s: %v", e.ID, skill.ID, err)
		return nil
	}
	if len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0 {
		return nil
	}
	return &CastPlan{CasterID: e.ID, SkillID: skill.ID, Force: centerForce, Order: centerOrder,
		Groups: []ActionGroup{*g}}
}

// maybeTransform 战斗内变身（杀劫副本「刽子手」，2026-12-05 用户拍板）：
// 单位气血首次降到 MaxHP*TransformHPRatio 及以下时，在它本次出手的动作组里
// 追加一条 80「变身」换外形，并置 Transformed=true（成就 31031「刽子手在不变身
// 情况下死亡」的判定数据）。只换表现，不改数值。
// 触发条件在**出手时**判定：被控制/被残废跳过出手的回合不会变身。
func (fs *BattleState) maybeTransform(e *FightEnemy, plan *CastPlan) {
	if fs == nil || e == nil || plan == nil || len(plan.Groups) == 0 {
		return
	}
	if e.TransformResID <= 0 || e.Transformed || e.MaxHP <= 0 {
		return
	}
	if float64(e.HP) > float64(e.MaxHP)*e.TransformHPRatio {
		return
	}
	e.Transformed = true
	plan.Groups[0].Shapes = append(plan.Groups[0].Shapes, ShapeRow{Target: e.ID, ResID: e.TransformResID})
	log.Printf("fight: 敌方单位 %d(%s) 变身 res_id=%d（气血 %d/%d）", e.ID, e.Name, e.TransformResID, e.HP, e.MaxHP)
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
// 英雄被打死：该怪组内由 markDies 补 50,die+82（负伤害/3 受击/血条 0 同组已
// 满足，设计 §3.3），全部参战英雄倒下后余怪不再出手，失败收场判定归 settleTurn。
// 返回实际下发的 CastPlan（测试 oracle 回环用，生产忽略）。
func (s *Server) enemyTurn(sess *session, tables *FightTables) []*CastPlan {
	fs := sess.getBattle()
	sent := []*CastPlan{}
	for _, e := range fs.Enemies {
		if e.HP <= 0 {
			continue
		}
		// 保护单位（殿下）不出手：敌方 AI 也不以其为目标（设计方案 §9 A6）。
		if e.Protected {
			continue
		}
		// 器魂（support_only）只挂增益、绝不出手：存活即通过 aura 强化 BOSS，自身
		// 不施放技能也不普攻。原版东海三器魂是柱子——它们若会打人，玩家「先拆还是
		// 先打本体」的判断就失效了。仍可被玩家攻击（拆器魂正是设计里的核心博弈）。
		if e.SupportOnly {
			continue
		}
		// 封印控制（①修复：冰封术/凌梦冰冻的敌人仍可行动）：applyControl 给
		// 被封印目标置 FlagNoAct（cannot_act，Linger 到期由 tickLingers 清），
		// 操作者侧 turnOperators 已按它过滤，敌方行动此前漏查——被 seal 的怪
		// 照常出手。本回合无法行动 = 整条跳过（不出手、不空挥）。
		if fs.Ctx.HasFlag(e.ID, FlagNoAct) {
			continue
		}
		// 残废（玉虚 153050 神机莫测 / 153040 听天由命 / 153100 否极泰来）：
		// desc「无法使用攻击或物理系技能」。玄关职业敌人（有 Skills）进选择器
		// 剔除物理技能，不整条跳过；旧法系敌人（e.SkillID != ""）释放的是法术，
		// 不受残废限制；旧物理敌人整条跳过。
		if len(e.Skills) == 0 && e.SkillID == "" && fs.Ctx.HasState(e.ID, "残废") {
			continue
		}
		// 蓄力释放（设计 §4.6.2）：上回合已发姿势，本回合未被控制（上面的
		// FlagNoAct 已跳过）且 MP 足够时释放完整效果。扣蓝/CD 在释放时结算，
		// 组末追加 51,self,xuli 清姿势；MP 不足/无目标/组流失败则取消蓄力回落。
		if e.ChargingSkill != "" {
			released := false
			if sk := fs.enemySkillByID(e, e.ChargingSkill); sk != nil && e.MP >= sk.MPNeed {
				if target, ok := s.enemySkillTarget(fs, e, *sk); ok {
					if plan := s.buildEnemySpellPlan(fs, e, target, *sk); plan != nil {
						plan.Groups[0].Addons = append(plan.Groups[0].Addons,
							AddonRow{Target: e.ID, Key: chargeStateKey, Clear: true})
						plan.Release = true
						fs.maybeTransform(e, plan)
						if s.castPlan(sess, plan, tables) {
							sent = append(sent, plan)
							if sk.MPNeed > 0 {
								e.MP -= sk.MPNeed
								if e.MP < 0 {
									e.MP = 0
								}
							}
							fs.setEnemySkillCD(e.ID, sk.ID, sk.CD)
							e.ChargingSkill = ""
							released = true
							if fs.allHeroesDead() {
								break
							}
							continue
						}
					}
				}
			}
			if !released {
				e.ChargingSkill = "" // 释放条件不满足：取消蓄力，本回合改用普攻
			}
		}
		// 模仿（设计 §8.2 mimic）：复制玩家上回合用过的有害技能。
		if m := fs.Ctx.Mech; m != nil && m.has("mimic") {
			if plan := s.mimicCastPlan(fs, e); plan != nil {
				fs.maybeTransform(e, plan)
				if s.castPlan(sess, plan, tables) {
					sent = append(sent, plan)
					m.mimicCD = int(m.param("mimic", "cd", 2))
					m.mimicReady = ""
					if fs.allHeroesDead() {
						break
					}
					continue
				}
			}
		}
		// 玄关职业敌人：先选技能，再按技能组目标选目标（设计 §4.3）——敌对技能
		// 打玩家/灵兽（嘲讽优先），友方技能选残血友军，self/全体不需要玩家目标。
		// 无可用技能或施放失败回落普攻。
		if len(e.Skills) > 0 {
			sk := s.chooseEnemySkill(fs, e)
			if sk != nil {
				if target, ok := s.enemySkillTarget(fs, e, *sk); ok {
					// 蓄力起手（设计 §4.6.2）：本回合只发姿势组，不执行效果、
					// 不扣蓝、不登记 CD，记录到 ChargingSkill 等下一回合释放。
					if sk.Xuli > 0 {
						f, o := int32(1), fightSelfOrder
						if pf, po, ok2 := fs.Ctx.PositionOf(target); ok2 {
							f, o = pf, po
						}
						pose := chargePosePlan(FightCmd{OpID: e.ID, SkillID: sk.ID, Force: f, Order: o})
						if s.castPlan(sess, &pose, tables) {
							sent = append(sent, &pose)
							e.ChargingSkill = sk.ID
							continue
						}
					}
					if plan := s.buildEnemySpellPlan(fs, e, target, *sk); plan != nil {
						fs.maybeTransform(e, plan)
						if s.castPlan(sess, plan, tables) {
							sent = append(sent, plan)
							if sk.MPNeed > 0 {
								e.MP -= sk.MPNeed
								if e.MP < 0 {
									e.MP = 0
								}
							}
							fs.setEnemySkillCD(e.ID, sk.ID, sk.CD)
							if fs.allHeroesDead() {
								break
							}
							continue
						}
					}
				}
			}
			// 技能不可用/施放失败：落到下面的普攻路径。
		} else if e.SkillID != "" {
			// 旧法系敌人（用户 2026-12-03：普通遇敌 2 个会释放法术）：13 放法 +
			// 技能表 effect_defs 效果，与玩家施法共用 composer/效果引擎（可触发
			// 木强则折→迟缓、清谈停止、反噬叠层等法术响应钩子）。
			target := s.enemyPickTarget(fs, e.ID)
			if target == 0 {
				continue
			}
			if plan := s.buildEnemySpellPlan(fs, e, target, EnemySkill{ID: e.SkillID}); plan != nil {
				fs.maybeTransform(e, plan)
				if s.castPlan(sess, plan, tables) {
					sent = append(sent, plan)
				}
			}
			continue
		}
		target := s.enemyPickTarget(fs, e.ID)
		if target == 0 {
			continue // 玩家被封印且灵兽不可选：怪空过
		}
		// 敌方攻击力叠加状态减益（金刚指 152050/怒雷指 152080 等 taunt 的
		// iAttack 降值写在 activeState.Attrs，旧实现直接用常量 fightEnemyATK，
		// 导致「降攻」只显示在状态行、实战伤害不变——用户 2026-12-03 实证）。
		atk := int64(fightEnemyATK)
		if e.Attack > 0 {
			atk = int64(e.Attack) // 玄关敌人属性快照；零值回退旧常量
		}
		if mods := fs.Ctx.StateAttrMods(e.ID); mods != nil {
			atk += mods["iAttack"]
		}
		if atk < 0 {
			atk = 0
		}
		dmg := int64(float64(atk) * (enemyDmgMin + (enemyDmgMax-enemyDmgMin)*rand.Float64()))
		// 防御免伤按「本怪实际打到的目标」判定（S2-31）：A 防御只减 A 承受的伤害，
		// 不因队长/他人处于防御而连带减别人。法系分支在上面已另行处理。
		if fs.Ctx.HasFlag(target, FlagDefending) {
			dmg /= 2
		}
		// M5：伤害走咽喉（含护持转移/吸收池/不屈免死）
		g := &ActionGroup{}
		env := &EffectEnv{Caster: e.ID, SkillID: enemyAttackSkillID}
		eng := &engine{ctx: fs.Ctx, g: g, env: env}
		eng.emitDamage(target, dmg, true)
		if len(g.Rows) == 0 {
			// 全免（蚩尤之力/同袍盾吸完/无敌）：**仍要出手**。
			// 旧实现此处直接 continue，真机表现为「施放蚩尤之力后对面集体不攻击」
			// （2026-12-03 用户反馈，录像 12-50-09 回合 4/5 敌方无动作组实证）。
			// 全吸收时伤害为 0、不产 4 行，但客户端播敌方出手（7/8/11/12/13）
			// 需要非空动作组：补一条血条百分比（值不变，吸收表现由状态图标承担）。
			if hp, maxHP, ok := fs.Ctx.HPInfoOf(target); ok && maxHP > 0 {
				g.Percents = append(g.Percents, PercentRow{Target: target,
					Prop: "iHpPercent", Value: battlePct(hp, maxHP)})
			}
			if len(g.Percents) == 0 {
				continue // 无可寻址血量（异常防御）
			}
		}
		plan := CastPlan{
			CasterID: e.ID,
			SkillID:  enemyAttackSkillID,
			Force:    1,
			Order:    fightSelfOrder,
			Groups:   []ActionGroup{*g},
		}
		fs.maybeTransform(e, &plan)
		if s.castPlan(sess, &plan, tables) {
			sent = append(sent, &plan)
		}
		if fs.allHeroesDead() {
			break // 全部参战英雄都已倒下，失败收场，余怪不再出手
		}
	}
	return sent
}

// fightFids 战斗内全部单位 id（稳定排序；回合钩子遍历用）。
func fightFids(ctx *TurnCtx) []int32 {
	ids := make([]int32, 0, len(ctx.positions))
	for id := range ctx.positions {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// settleRoundStateStacks 回合末状态自叠（八景宫 161080 道生一「道生一状态下
// 每回合获得一层冲盈」）：遍历所有单位状态表，Params 带 per_round_stack 的
// 状态每回合给持有者叠一层目标状态（stack_on_recast 叠层 + max_layers 封顶 +
// turns 刷新）。独立 tick 壳计划下发（无 11/12/13，与 dot 结算同帧形态）。
// 数据契约：state.Params["per_round_stack"] = {state, add, max, turns}。
func (s *Server) settleRoundStateStacks(sess *session, tables *FightTables) {
	fs := sess.getBattle()
	if fs == nil || fs.Finishing || fs.Ctx == nil {
		return
	}
	g := &ActionGroup{}
	firstFid := int32(0)
	for _, fid := range fightFids(fs.Ctx) {
		for _, st := range fs.Ctx.StatesOf(fid) {
			ps := mapOf(st.Params["per_round_stack"])
			if ps == nil {
				continue
			}
			state, _ := effString(ps, "state")
			if state == "" {
				continue
			}
			add, _ := effInt(ps, "add")
			if add <= 0 {
				add = 1
			}
			turns, _ := effInt(ps, "turns")
			if turns <= 0 {
				turns = 1
			}
			force, order := int32(1), fightSelfOrder
			if p, ok := fs.Ctx.positions[fid]; ok {
				force, order = p.force, p.order
			}
			env := &EffectEnv{Caster: fid, SkillID: "161080", Scope: map[string]uint64{},
				CmdForce: force, CmdOrder: order,
				GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
			for i := int32(0); i < add; i++ {
				params := map[string]any{
					"state": state, "turns": float64(turns), "stack_on_recast": true,
					"target": map[string]any{"side": "self", "selector": "single"},
				}
				maxL, hasMax := effInt(ps, "max_layers")
				if !hasMax {
					maxL, hasMax = effInt(ps, "max")
				}
				if hasMax && maxL > 0 {
					params["max_layers"] = float64(maxL)
				}
				if err := runEffectDefs(fs.Ctx, g, []Effect{{Type: "buff", Params: params}}, env); err != nil {
					log.Printf("fight: 每回合状态叠层失败 fid=%d state=%s: %v", fid, state, err)
					break
				}
			}
			if firstFid == 0 {
				firstFid = fid
			}
		}
	}
	if firstFid == 0 || (len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0) {
		return
	}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[firstFid]; ok {
		force, order = p.force, p.order
	}
	plan := CastPlan{CasterID: firstFid, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	s.castPlan(sess, &plan, tables)
}

// fireStateCastHooks 状态持有者施法钩子（八景宫 162010 反噬「反噬状态下的
// 目标每次施放技能都会叠加一层」/ 162040 木强则折「每次使用法术增加一层迟缓
// 并刷新」）：cast 触发只对「施法者已学被动」生效，挂在敌方身上的状态覆盖
// 不到，故在 castPlan 发射后按状态 Params.on_cast_stack 给持有者自身叠层。
// 数据契约：state.Params["on_cast_stack"] = {state, add, turns, max_layers,
// kind:dot|buff, element, spell_only}。
func (s *Server) fireStateCastHooks(sess *session, tables *FightTables, caster int32, skillID string) {
	fs := sess.getBattle()
	if fs == nil || fs.Finishing || fs.Ctx == nil || fs.Ctx.TriggerDepth > 2 {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	physical := skillIsPhysical(data, skillID)
	g := &ActionGroup{}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[caster]; ok {
		force, order = p.force, p.order
	}
	anyHit := false
	for _, st := range fs.Ctx.StatesOf(caster) {
		ps := mapOf(st.Params["on_cast_stack"])
		if ps == nil {
			continue
		}
		if effBool(ps, "spell_only") && physical {
			continue // 「每次使用法术」：物理技能不触发
		}
		state, _ := effString(ps, "state")
		if state == "" {
			continue
		}
		kind, _ := effString(ps, "kind")
		if kind != "dot" {
			kind = "buff"
		}
		add, _ := effInt(ps, "add")
		if add <= 0 {
			add = 1
		}
		turns, _ := effInt(ps, "turns")
		if turns <= 0 {
			turns = 1
		}
		for i := int32(0); i < add; i++ {
			params := map[string]any{
				"state": state, "turns": float64(turns),
				"target": map[string]any{"side": "self", "selector": "single"},
			}
			if kind == "buff" {
				params["stack_on_recast"] = true
			}
			if maxL, _ := effInt(ps, "max_layers"); maxL > 0 {
				params["max_layers"] = float64(maxL)
			}
			if el, _ := effString(ps, "element"); el != "" {
				params["element"] = el
			}
			env := &EffectEnv{Caster: caster, SkillID: skillID, Scope: map[string]uint64{},
				CmdForce: force, CmdOrder: order,
				GroupSpec: &targetSpec{FixedSet: true, Fixed: caster}, NoTrigger: true}
			if err := runEffectDefs(fs.Ctx, g, []Effect{{Type: kind, Params: params}}, env); err != nil {
				log.Printf("fight: 状态施法叠层失败 caster=%d state=%s: %v", caster, state, err)
				break
			}
		}
		// 迟缓：「使目标施法延时增加，增加数为迟缓叠加层数」——与招差术
		// delay_charge 同源（releasePendingCharges 消费延时计数）。
		if state == "迟缓" {
			fs.Ctx.AddChargeDelay(caster, add)
		}
		anyHit = true
	}
	if !anyHit || (len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0) {
		return
	}
	plan := CastPlan{CasterID: caster, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	s.castPlan(sess, &plan, tables)
}
