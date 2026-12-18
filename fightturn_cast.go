package fs2server

// fightturn_cast.go —— 施法计划/技能格/死亡结算/魂火（由 fightturn.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	"hash/crc32"
	"log"
	"strings"

	"fs2server/internal/config"
	"fs2server/internal/fightbuilder"
)

// castPlan 单条 CastPlan 的下发（composer 唯一出口，设计 §4.5——handler 与
// 敌方 AI 都不允许直接拼字节）：markDies 补死亡结算 → ComposeCast/ComposeTick
// （Tick 计划走无施法动作壳）组流 → CheckSeq 守卫 → 发包 → applyPlan 数值落库。
// 组流/守卫失败只记日志跳过本条且不落库（保证"客户端看到的流"与"服务端状态"
// 同进退），其余操作者与回合收尾不受单条废计划阻断。返回是否成功下发。
func (svc *FightService) castPlan(sess *session, plan *CastPlan, tables *fightpkg.FightTables) bool {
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
			if wire, ok := config.StatusWireKey("清谈"); ok {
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
	svc.broadcastBattle(sess.getBattle(), BuildFightMsg(cmds, planNeedsUTF8(plan)))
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
		svc.fireStandaloneTriggers(sess, tables, plan.CasterID, TriggerMeta{Skill: plan.SkillID}, TriggerCast)
		// 八景宫 162010/162040：状态持有者施法钩子——「反噬状态下的目标
		// 每次施放技能都会叠加一层反噬」「木强则折状态下每次使用法术增加
		// 一层迟缓并刷新」。挂在敌方身上的状态，cast 触发（只对施法者已学
		// 被动生效）覆盖不到，故在此按状态 Params.on_cast_stack 叠层。
		svc.fireStateCastHooks(sess, tables, plan.CasterID, plan.SkillID)
	}
	// M5 死亡后置钩子：on_death 状态触发（尸爆爆炸/玄火针复活）+ 死亡单位
	// 状态/标记/挂账清理。递归深度 3 防连环尸爆死循环。
	died := planDiedIDs(plan)
	if len(died) > 0 {
		// 死亡喊话（设计 §13.2）：本批死亡里配了 death_bubble 的单位在头顶留一句
		// （「哪吒小儿……你赢了……」「碎！」）。放在死亡记账之前——玩家看到它倒下
		// 的同时听到这句，叙事才连贯；晚到下一回合就成了没来由的鬼话。
		svc.fireDeathBubbles(sess.getBattle(), died)
		// 阵亡狂暴（death_enrage）：倒下的单位（如护着主怪的黏蛭）把它那份加成
		// 永久交还给存活的主怪——「拆一根柱子，它就凶一分」。
		svc.applyDeathEnrage(sess.getBattle(), died)
		// 器魂被拆：面板立刻改口（「器魂 2 具在位」→「1 具」），不等回合末——
		// 拆完的即时反馈正是设计里那个核心博弈的奖励。
		svc.refreshBattlePanel(sess.getBattle())
		// 掠骨 131060：死亡当刻实时入账并下发 50/52（用户口径：任意单位死亡
		// +1、自己本系技能击杀共 +2，战斗内必须实时可见）。放在 runOnDeath
		// 之前：本组直接击杀先结算，on_death 连锁打死的单位由递归 castPlan
		// 各自入账，不会重复也不会漏。
		for _, d := range died {
			sess.getBattle().Ctx.NoteDeath(d, plan.CasterID, plan.SkillID)
		}
		svc.awardSkulls(sess, tables)
		svc.runOnDeath(sess, tables, died, 1)
		// 死亡分裂（杀劫副本「大宝→小宝→小小宝」）：on_death 之后处理，爆炸扣血
		// 与 40 即时添加战士入场；分裂组若把玩家打死，由主流程的全灭检查收口。
		svc.spawnSplits(sess, tables, died)
		// 杀劫 BOSS 战分阶段（东海敖丙）：按 BOSS 血量阈值补充新单位/变身/哪吒助战。
		svc.spawnPhases(sess, tables)
		// 无极玄关机制死亡结算（设计 §9 OnActionResolved）：复仇/尸爆/同命锁链。
		svc.XuanGuan().xuanGuanAfterPlan(sess, tables, plan)
	}
	// 骷髅数变化（获得/消耗）实时同步：命令 75，不占动作组。
	svc.flushSkull(sess, false)
	// 灵魂数变化（化魄入账/耗灵魂技能消耗）实时同步：命令 74，不占动作组。
	svc.flushSoul(sess, false)
	// 同袍（132110）格子罩子：施放成功即把罩子钉在**点选格**（88 添加格子特效，
	// 固定位置不跟单位走）；池被击爆或 3 回合到期由 syncGridEffects 发 89 收掉。
	// Python 基线 _pao_grid_effect（stub_login.py:5943）同款。
	//
	// 2026-12-15 修两个真机现象：
	//  1) 罩子有时跟着灵兽跑：那不是本条，而是状态 50 的 effect_list={6} 把
	//     00006 挂在单位身上（fighter.add_effect）。客户端数据已把同袍状态的
	//     effect_list 清空，罩子只走这条格子特效。
	//  2) 罩子有时完全看不见、减伤仍在：早期 effect_type 传的是 "pao_fixed"，
	//     它只是本地 resource/effect 下的松散副本，客户端真正加载的 effect.db
	//     资源包里没有这个文件 → 客户端 add_grid_effect 取不到资源静默不画。
	//     改用资源包里确实存在的 00006（同袍罩子原始美术）。
	// 另外不再限定 primaryUID：队友施放的同袍同样要看得见；force 按点选格所在
	// 阵营归一（客户端 pos_rule 只认 1=我方 / 2=敌方）。
	if len(plan.SkillID) >= 6 && plan.SkillID[:6] == "132110" {
		svc.spawnGridEffect(sess, plan.Force, plan.Order, "同袍", "00006", 3)
	}
	// 任意计划后检查：同袍池已被击爆 → 立即收掉格子（不等回合末）。
	svc.syncGridEffects(sess, false)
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
	svc.maybeFinishOnWipe(sess, tables)
	return true
}

// maybeFinishOnWipe 敌方必须击杀单位全灭时立即收场。
//
// 只在「真的再也打不下去」时收场：canFinish 仍会拦住假死/护主等待复活的情形，
// 因此不会把同生共死降级成普通怪。收场失败（composer 拒绝等）时不动状态，
// 让回合末的常规 checkVictory 兜底。
func (svc *FightService) maybeFinishOnWipe(sess *session, tables *fightpkg.FightTables) {
	if svc.Server == nil || sess == nil || sess.getBattle() == nil {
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
	if svc.checkVictory(sess, fs, tables) {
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
	Force   int32
	Order   int32
	Left    int32
	PoolKey string
	Type    string
}

// gridEffectForce 把点选格的阵营归一成客户端 pos_rule 认的两个值（1=我方、2=敌方）。
// 客户端 325 上来的 force 是 1 己方 / 2 友方 / 3 我方队伍 / 4 敌方 / 5 他方，
// 而 get_pixel_pos_by_logic_pos 只查 pos_rule[1..2]，传 4/5 会取到 nil 当场不画，
// 这正是"罩子时有时无"的另一条来源。
func gridEffectForce(force int32) int32 {
	switch force {
	case 2, 3:
		return 1
	case 4, 5, 6:
		return 2
	default:
		return 1
	}
}

// gridEffectID 生成格子特效 id：纯 ASCII（池名走 crc32 摘要）。
// 池名是中文（"同袍"），字符集消息默认按 GBK 打包，中文 id 虽然两头编码一致、
// 仍能对上 89，但没必要把中文塞进协议键，摘要更稳。
func gridEffectID(poolKey string, turn int32) string {
	return fmt.Sprintf("ge_%08x_%d", crc32.ChecksumIEEE([]byte(poolKey)), turn)
}

// gridEffectAddWire 88「添加格子特效」壳组（7…1…2…8，客户端在这一组里执行）。
// 字段顺序与客户端 fight_protocol 的解析一致：
// 88,force,order,effect_id,effect_type,last_time,delay_frame。
func gridEffectAddWire(force, order int32, id, effectType string) string {
	return fmt.Sprintf("7,1110101;1;88,%d,%d,%s,%s,-1,0;2;8", force, order, id, effectType)
}

// gridEffectDelWire 89「删除特效」壳组：一条消息里可以删多个。
func gridEffectDelWire(ids ...string) string {
	var b strings.Builder
	b.WriteString("7,1110101;1")
	for _, id := range ids {
		b.WriteString(";89,")
		b.WriteString(id)
	}
	b.WriteString(";2;8")
	return b.String()
}

// spawnGridEffect 发 88「添加格子特效」（7/1 … 2/8 壳组，固定 force/order、
// 无限播放），并登记 3 回合倒计时。
// 同池再次施放：位置没变就只续倒计时；位置变了先 89 收旧的、再 88 挂新位置
// （早期版本直接 return，导致"罩子搬到新格但画面上还在老地方"）。
func (svc *FightService) spawnGridEffect(sess *session, force, order int32, poolKey, effectType string, turns int32) {
	fs := sess.getBattle()
	force = gridEffectForce(force)
	// 把罩子格坐标记回池子：76「同袍」蓝字浮字要按格子定位（见 shieldPool.CellForce）。
	// force 用归一后的值（客户端 pos_rule 只认 1/2）。
	if pool := fs.Ctx.ShieldPool(poolKey); pool != nil {
		pool.CellForce, pool.CellOrder = force, order
	}
	kept := make([]gridEffectRow, 0, len(fs.GridEffects)+1)
	var staleID string
	for _, ge := range fs.GridEffects {
		if ge.PoolKey != poolKey {
			kept = append(kept, ge)
			continue
		}
		if ge.Order == order && ge.Force == force {
			ge.Left = turns
			kept = append(kept, ge)
			fs.GridEffects = kept
			return
		}
		staleID = ge.ID
	}
	fs.GridEffects = kept
	if staleID != "" {
		svc.broadcastBattle(fs, buildFightMsgString(gridEffectDelWire(staleID), false))
	}
	id := gridEffectID(poolKey, fs.Turn.Load())
	fs.GridEffects = append(fs.GridEffects, gridEffectRow{
		ID: id, Force: force, Order: order, Left: turns, PoolKey: poolKey, Type: effectType,
	})
	svc.broadcastBattle(fs, buildFightMsgString(gridEffectAddWire(force, order, id, effectType), false))
}

// syncGridEffects 回收格子特效：dec=true 时先递减回合数；池已被移除（击爆/到期）
// 或倒计时归零 → 发 89「删除特效」收掉。dec=false 只做击爆即时回收。
func (svc *FightService) syncGridEffects(sess *session, dec bool) {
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
	svc.broadcastBattle(fs, buildFightMsgString(gridEffectDelWire(removed...), false))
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
func (svc *FightService) runOnDeath(sess *session, tables *fightpkg.FightTables, died []int32, depth int) {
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
			// 玄火针 163050：desc 明确「下回合开始时复活」——不能与死亡同帧复活。
			// 带 defer_next_turn 的 revive 单独进延迟队列，回合末 tick 阶段执行。
			deferred := make([]Effect, 0, len(defs))
			immediate := make([]Effect, 0, len(defs))
			for _, d := range defs {
				if d.Type == "revive" && effBool(d.Params, "defer_next_turn") {
					deferred = append(deferred, d)
					continue
				}
				immediate = append(immediate, d)
			}
			for _, d := range deferred {
				fs.DelayedRevives = append(fs.DelayedRevives, delayedRevive{
					Fid: fid, Def: d, Scope: scope, SkillID: "163050",
					CmdForce: force, CmdOrder: order,
				})
			}
			if len(immediate) > 0 {
				if err := runEffectDefs(fs.Ctx, g, immediate, env); err != nil {
					log.Printf("fight: on_death 结算失败 fid=%d: %v", fid, err)
				}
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
			svc.castPlan(sess, &plan, tables) // 递归：嵌套致死再触发 runOnDeath
		}
		if !revived {
			svc.summonReinforcement(sess, tables, fid)
		}
		// master_death 派发放到死亡计划之后：客户端先看主人倒地，再接收灵兽
		// 状态变化（减益/免疫解除），顺序与画面一致。
		for _, sfid := range masterSummons {
			svc.fireStandaloneTriggers(sess, tables, sfid, TriggerMeta{Other: fid}, TriggerMasterDeath)
		}
	}
}

// settleChongjie 重劫（九黎 131110 被动）回合末结算：目标本回合在重劫状态下
// 累计的直接伤害 × 冻结比例（20/25/30%）再打一次地属性伤害。
//
// 时序：settleTurn 在 tickLingers 之后调用——dot 跳伤已结算，turns=1 的重劫
// 状态也已由 tick 清掉（发 51）；但账本独立于状态表，因此仍可结算。
// 结算走 tick 壳（无 11/12/13），4 行负伤害 + 15 血条与 dot 同帧形态一致。
func (svc *FightService) settleChongjie(sess *session, tables *fightpkg.FightTables) {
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
		g.Percents = appendHPWire(g.Percents, fid, int32(remain), battlePct(int32(remain), maxHP))
		log.Printf("fight: [重劫] fid=%d 累计=%d pct=%d 追加=%d", fid, dmg, pct, v)
	}
	if len(g.Rows) == 0 {
		return
	}
	svc.castPlan(sess, &plan, tables)
}

// settleHealAcc 化魄（九黎 132080 被动）回合末结算：本回合累计有效治疗
// 每满 10000 点 +1 灵魂（冻结口径；基线 stub_login.py:4319-4324 写死 10000，
// 132080 数据无阈值 formula）。账本独立于状态表，emitHeal 与 tickLingers
// HOT 两条治疗路径都写入，回合末一次结算并清零。
func (svc *FightService) settleHealAcc(sess *session, tables *fightpkg.FightTables) {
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
func (svc *FightService) awardSkulls(sess *session, tables *fightpkg.FightTables) {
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
func (svc *FightService) pushSkullCount(sess *session, uid, n int32) {
	svc.sendPacket(sess, skullCountPayload(uid, n))
}

// flushSkull 把当前骷髅数同步给客户端（force=false 只在变化时发；回合末
// force=true 必发——客户端 fight_prop_wnd.set_hero 会 clear 掉所有图标，
// 不重发会导致"图标消失后再也不回来"）。
// 骷髅数只发给资源持有者本人（S2-21），且按持有者逐个比较/记账（S2-36）：
// 多玩家/多持有者各持各的 131060，谁的数变了就只给谁发，互不覆盖。
func (svc *FightService) flushSkull(sess *session, force bool) {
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
		svc.sendBattleTo(fs, owner, skullCountPayload(holder, n))
		fs.Ctx.SetSkullShownBy(holder, n)
	}
}

// refreshSkulls 回合末强制重发骷髅数（客户端清帧后图标需要重新挂）。
func (svc *FightService) refreshSkulls(sess *session, tables *fightpkg.FightTables) {
	svc.flushSkull(sess, true)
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
func (svc *FightService) pushSoulCount(sess *session, uid, n int32) {
	svc.sendPacket(sess, soulCountPayload(uid, n))
}

// flushSoul 把当前灵魂数同步给客户端（force=false 只在变化时发；回合末
// force=true 必发——客户端 fight_prop_wnd.set_hero 会 clear 掉所有图标）。
// 灵魂数只发给资源持有者本人（S2-21），按持有者逐个比较/记账（S2-36）。
func (svc *FightService) flushSoul(sess *session, force bool) {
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
		svc.sendBattleTo(fs, owner, soulCountPayload(holder, n))
		fs.Ctx.SetSoulShownBy(holder, n)
	}
}

// refreshSouls 回合末强制重发灵魂数（客户端清帧后图标需要重新挂）。
func (svc *FightService) refreshSouls(sess *session, tables *fightpkg.FightTables) {
	svc.flushSoul(sess, true)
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
				cur := int32(hp) + int32(heal)
				pct := battlePct(cur, maxHP)
				g.Rows = append(g.Rows, EffectRow{Target: pool.caster, Value: int32(heal), Kind: "hp", Hit: true})
				g.Percents = appendHPWire(g.Percents, pool.caster, cur, int32(pct))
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
// keepBodyOnDeath 死亡后尸体是否留在战场（markDies 据此登记 CastPlan.KeepBody）。
// 口径（2026-12-14 真机验收）：英雄死亡一律留尸（设定里角色死亡不退场、可复活）；
// 灵兽与法宝只在「自身能复活」时留尸——495 重生，或身上挂着 on_death 的 revive
// （玄火针 163050「下回合开始复活」）——其余灵兽/法宝一律 82 离场，与客户端对
// 召唤物、法宝的表现一致。
func keepBodyOnDeath(fs *BattleState, fid int32) bool {
	if fs == nil {
		return false
	}
	if fs.playerOfFID(fid) != nil {
		return true
	}
	if fs.summonHasGroup(fid, "495") {
		return true
	}
	if fs.Ctx == nil {
		return false
	}
	// on_death 的 revive 声明：此刻状态尚未被 cleanupDead 清掉，能查到。
	for _, st := range fs.Ctx.StatesOf(fid) {
		raw, ok := st.Params["on_death"].([]any)
		if !ok {
			continue
		}
		for _, d := range effectsFromJSON(raw) {
			if d.Type == "revive" {
				return true
			}
		}
	}
	return false
}

// markDies 依赖 fs 判死，同时登记「留尸」集合。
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
				// 留尸口径见 keepBodyOnDeath：英雄一律留尸；灵兽/法宝只在自身能
				// 复活时留尸（495 重生、163050 等 on_death revive），其余发 82 离场。
				if keepBodyOnDeath(fs, t) {
					if plan.KeepBody == nil {
						plan.KeepBody = map[int32]bool{}
					}
					plan.KeepBody[t] = true
				}
			}
		}
	}
}
