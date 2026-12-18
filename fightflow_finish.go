package fs2server

// fightflow_finish.go —— 开局帧与结束战斗（由 fightflow.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"fs2server/internal/fightbuilder"
)

// sendBattleOpenFrames 开战发包段：广播 60/65，逐单位 62（英雄/灵兽/敌人），
// 逐 owner 64 法宝，全员 15 初始血蓝，按 owner 67/70 面板，按玩家个性化 66/6，
// 再广播 18/19/16 并重发 6 就绪帧。
//
// only=0 为正常开战：所有帧广播给本场全员。
// only=uid 为重连/顶号重放：只把完整开场快照发给指定玩家，其他玩家零收帧。
// 状态构造（开始时机/敌方阵容/单位登记/满血初始化）在 StartFight 完成；本方法
// 只负责下行，拆分后 S3 的 StartPartyFight 可复用同一段发包逻辑。fs 为 nil
// 时静默返回。
func (svc *FightService) sendBattleOpenFrames(fs *BattleState, only uint32) {
	if fs == nil {
		return
	}
	send := func(payload []byte) {
		if only == 0 {
			svc.broadcastBattle(fs, payload)
			return
		}
		svc.sendBattleTo(fs, only, payload)
	}
	allow := func(uid uint32) bool { return only == 0 || only == uid }
	// 60 开战（only=0 广播给本场所有参战玩家；重放时只给目标 uid）
	send(buildFightMsgString("60,1,1,1001,0,0,0", false))
	// 65 战斗目的：UTF-8（Python 专门踩过这个坑）
	goal := "击败所有刀客"
	if fs.Zhado {
		goal = "击杀斩妖怪"
	}
	send(buildFightMsgString("65,"+goal, true))
	// 62 添加战士：每个参战英雄各一条（name/order/icon 取各自），全员广播——
	// 只给"自己"发自己的 62 会让其他玩家看不到你的英雄入场（S2-14）。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil || p.St == nil {
			continue
		}
		send(buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
			p.HeroFID, p.St.Name, p.Order, p.St.Icon), true))
	}
	// 敌人 62 是公共单位，全员广播。
	for _, e := range fs.Enemies {
		send(buildFightMsgString(fmt.Sprintf("62,%d,%s,2,%d,%d,",
			e.ID, e.Name, e.Order, e.Shape), true))
	}
	// 62 同步多发灵兽（force=1，name/shape 取实例字段；灵兽 shape 用 resid）。
	// 站位取 FightPlayer.SummonOrder（无阵法=旧槽位表，组队阵法=宠k 阵眼号），
	// 与开战登记进 Ctx 的是同一个值；只下发真正在该站位登记的那只灵兽。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil {
			continue
		}
		summonOrder := p.SummonOrder
		for _, sFID := range p.SummonFIDs {
			su := fs.summonInstance(p.UID, uint32(sFID))
			if su == nil {
				continue
			}
			if fs.Ctx != nil {
				_, o, ok := fs.Ctx.PositionOf(sFID)
				if !ok || o != summonOrder {
					continue
				}
			}
			name := su.Name
			if name == "" {
				name = strconv.FormatUint(uint64(su.TypeID), 10)
			}
			send(buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
				su.SummonID, name, summonOrder, su.Resid), true))
			break
		}
	}
	// 64 添加法宝（fight_protocol.lua.dec「添加法宝」分支 / add_fabao.lua.dec:3-47）：
	// 法宝不是战士——62 会让客户端按战斗单位建出灵兽式模型（真机"法宝被当成
	// 宠物入场"实证）。参数 = fabao_id,owner_id,type_id,jingjie；客户端用 owner 的
	// force/order 自动定位法宝漂浮位（add_fabao.lua.dec:12-21），所以不传站位。
	// fabao_id 用 Ctx/325 同一编码空间（fabaoFighterID），保持全链路一致。
	// 每个参战玩家各自的法宝各一条，全员广播（S2-16）。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil || p.FabaoFID == 0 {
			continue
		}
		_, instanceID, ok := fabaoInstanceOf(p.FabaoFID)
		if !ok {
			continue
		}
		fa := fs.fabaoInstance(p.UID, instanceID)
		if fa == nil {
			continue
		}
		// fabao_id 直接复用注册时的 p.FabaoFID，保证 64/15/Ctx/325/CD 全链路同一个值。
		send(buildFightMsgString(fmt.Sprintf("64,%d,%d,%d,%d",
			p.FabaoFID, p.UID, fa.TypeID, fa.Jingjie), true))
	}
	// 15 初始气血/法力（包在 7..8 里，因为 15 只在动作列表内生效）
	init := []fightbuilder.Cmd{{7, "1110101"}, {1}}
	addProps := func(id int32) {
		hp, hpMax, ok := fs.HPInfo(id)
		if !ok {
			return
		}
		mp, mpMax, _ := fs.MPInfo(id)
		pct := int32(100)
		if hpMax > 0 {
			pct = battlePct(hp, hpMax)
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		mpPct := int32(100)
		if mpMax > 0 {
			mpPct = battlePct(mp, mpMax)
		}
		if mpPct < 0 {
			mpPct = 0
		}
		if mpPct > 100 {
			mpPct = 100
		}
		init = append(init,
			fightbuilder.Cmd{15, id, "iHpMax", hpMax},
			fightbuilder.Cmd{15, id, "iHp", hp},
			fightbuilder.Cmd{15, id, "iHpPercent", pct},
			fightbuilder.Cmd{15, id, "iMpMax", mpMax},
			fightbuilder.Cmd{15, id, "iMp", mp},
			fightbuilder.Cmd{15, id, "iMpPercent", mpPct},
		)
	}
	// 15 覆盖所有参战 fid：每个英雄、每只敌人、每个英雄的出战灵兽（S2-15）。
	// 顺序保持原单人口径（英雄 → 敌人 → 灵兽），单人时逐字等价。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil {
			continue
		}
		addProps(fid)
	}
	for _, e := range fs.Enemies {
		addProps(e.ID)
	}
	// 15 初始气血帧：灵兽取实例 HP/MP/上限。法宝不是战斗单位（64 添加法宝，
	// 客户端 _fighter_list 里没有它），15 对未知 id 静默 no-op，不发。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil {
			continue
		}
		for _, sFID := range p.SummonFIDs {
			su := fs.summonInstance(p.UID, uint32(sFID))
			if su == nil {
				continue
			}
			addProps(int32(su.SummonID))
		}
	}
	init = append(init, fightbuilder.Cmd{2}, fightbuilder.Cmd{8})
	send(BuildFightMsg(init, false))
	// 67/70/66 技能与操作面板（严格对齐 stub_login.py:2490-2537）：
	//   67 = [67, uid, skillId...] —— 第二个字段必须是 uid
	//   70 = [70, uid, "attack","skill",...] —— 必须是英文操作名，
	//        客户端拿它查本地文本；发技能 id 会显示 ???（真机踩过）
	//   66 = [66, uid...] —— 可操作列表（设计 §4.4：玩家 + 存活参战灵兽；
	//        法宝不在列表——客户端从不出 op=法宝 的 325，法宝施法由玩家点
	//        法宝按钮发 cmd="fabao"（fight_fabao_wnd.lua.dec:31），把法宝放
	//        进 66 会让回合引擎每回合等它 30 秒超时（真机日志实证）；
	//        准备完毕是独立命令 6，曾误拼成 "66,uid,6,uid"，6 会被客户端
	//        当成 fighter_id=6 的幽灵单位
	// 67/70 必须逐单位下发：Python 权威录像玩家与宠物各有独立两条，
	// 宠物不单独发 70 就没有任何按钮（stub_login.py:2495-2545）。
	// 按钮名一律英文小写，客户端拿它查本地文本；发中文/技能 id 会显示 ???。
	// 67/70 按 owner 单发（S2-17）：每个玩家只收自己英雄 + 自己灵兽的面板，
	// 别人的技能面板绝不发给本机（会串台）。单人时 owner==发起者，逐字等价。
	sendPanel67 := func(target uint32, id int32, ids []uint32) {
		if len(ids) == 0 {
			return
		}
		parts := make([]string, 0, len(ids))
		for _, sid := range ids {
			parts = append(parts, strconv.FormatUint(uint64(sid), 10))
		}
		svc.sendBattleTo(fs, target, buildFightMsgString("67,"+strconv.Itoa(int(id))+","+
			strings.Join(parts, ","), false))
	}
	sendPanel70 := func(target uint32, id int32, buttons string) {
		svc.sendBattleTo(fs, target, buildFightMsgString(fmt.Sprintf("70,%d,%s", id, buttons), false))
	}
	// 玩家：完整按钮面板；67 技能列表走 castableSkillIDs 过滤管道
	//（剔被动/触发技 + 按当前装备系过滤 + 每组最高级——基线 castable_skill_list
	// 同口径）。325 施法校验仍用全量 st.Skills（玩家 FightPlayer.St 实时引用），
	// [67] 只过滤给客户端看的面板，存档不裁剪（基线同款两层口径）。
	// 出战灵兽：67 技能取实例 Skills（数字 id 原样发，短 id 如 9601 也保留），
	// 70 按钮更少（Python 同款）。法宝不发 67/70——它不是战斗单位，没有
	// 独立操作面板；玩家的 70 面板已含 "fabao" 按钮（施法入口见上 66 注释）。
	for _, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil || p.St == nil || !allow(p.UID) {
			continue
		}
		sendPanel67(p.UID, int32(p.UID), castableSkillIDs(p.St))
		sendPanel70(p.UID, int32(p.UID), "attack,skill,defense,item,auto,escape,hold,summon,fabao,catch")
		for _, sFID := range p.SummonFIDs {
			// 灵兽 67 面板只剔「不可手动释放」的技能（纯被动 + 纯触发技），
			// 无 CD 无耗蓝的主动技必须保留（filterSummonSkillIDs 头注释）。
			if ids, ok := fs.SkillList(sFID); ok {
				sendPanel67(p.UID, sFID, filterSummonSkillIDs(ids))
			}
			sendPanel70(p.UID, sFID, "attack,skill,defense,hold")
		}
	}
	// 66 可操作列表按玩家个性化（S2-18）：每个玩家只收本机英雄 + 本机灵兽。
	for _, playerUID := range fs.playerUIDs() {
		if !allow(playerUID) {
			continue
		}
		svc.sendBattleTo(fs, playerUID,
			buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
	}
	// 92 不可召唤列表：客户端召唤面板默认列出英雄全部宠物
	// （fight_info.lua.dec:789 get_summon_prop_list），必须靠这条命令把「已在场/
	// 已战死」的实例剔除，否则玩家会反复召唤同一只、服务端只能空过。开战时
	// 先发一次，换宠后由 summonSwapField 重发。
	svc.Summon().sendSummonForbidden(fs, only)
	// 6 准备完毕：66 里每个 op 都必须单独发一条 6（stub_login.py 同款）。
	// 旧实现只发玩家，客户端一直等灵兽/法宝就位 → 真机"点了技能没反应"。
	for _, playerUID := range fs.playerUIDs() {
		if !allow(playerUID) {
			continue
		}
		svc.sendReadyFrames(fs, playerUID)
	}
	// 18 当前回合 + 19 回合开始 + 16 等待指令（整回合 19 只发一次）
	send(buildFightMsgString(fmt.Sprintf("18,%d", fs.Turn.Load()), false))
	send(buildFightMsgString("19", false))
	send(buildFightMsgString("16,60", false))
	// 16,60 之后必须重发 6 就绪帧（Python 帧 75-76）：客户端收到才激活输入、
	// 玩家点技能才会发 325。旧实现只在 66 后发一次、16,60 后不重发 → 客户端
	// 一直"等待中"，全程零玩家施法帧（真机 08:22 录像实证）。
	for _, playerUID := range fs.playerUIDs() {
		if !allow(playerUID) {
			continue
		}
		svc.sendReadyFrames(fs, playerUID)
	}
}

// sendReadyFrames 给单个玩家发其本机可操作者的 6 就绪帧（localOperators(uid)）。
// 两个调用点——开战 66 之后（Python 帧 70-71）、每回合 16,60 之后（Python 帧
// 75-76）。客户端在 16,60 后收到这批 6 才进入可输入状态；漏发则玩家点技能
// 不发 325，表现成"点了技能没反应、全程我方零出手"。
// 多人时每个玩家只收到自己英雄/灵兽的 6（别人的 op 由别人自己收），避免串台；
// 单人时 localOperators(uid)==turnOperators()，输出与改造前一致。
func (svc *FightService) sendReadyFrames(fs *BattleState, uid uint32) {
	for _, op := range fs.localOperators(uid) {
		svc.sendBattleTo(fs, uid, buildFightMsgString(fmt.Sprintf("6,%d", op), false))
	}
}

// enemyTurn 旧实现已删除（T4.2）：单 builder casterID 固定 900001 把所有怪
// 的攻击合并成一次施法，是"敌方只有一人动作"的根因；新版在 fightturn.go，
// 每只活怪独立一条 7…8、走 composer 唯一出口。

// FinishFight 结束战斗（胜利/失败/逃跑三路径统一收场，设计 §3.4）：
// 发 61「战斗结束」收场（2026-12-15 用户口径：演绎完才退回进入战斗时的坐标），
// **不再发**「战斗立即结束」——两者互斥（Python 踩坑：_really_end 二次执行崩客户端），
// 而 61 走的是客户端演绎队列，会等离场/倒地特效和飘字播完才拆场（详见收场帧注释）。
// 回满血蓝、回原场景；win=true 仅在敌方全灭时传入，斩妖计数只记胜利（设计 §3.2：逃跑不记）。
// HandleDrawDone 处理 324 rpc_server_draw_done：客户端演绎队列执行到桶尾
// normal_cmd_end 时发出（紧邻 prepare_next_turn 的回合 +1，fight.lua.dec:570-590）。
// 这是"客户端已画完本回合、回合数 +1 即将/已经执行"的唯一精确信号——下一回合
// 的 66/18/19/16/6 必须等它（或超时兜底）再发：18,N 由客户端协议层 parse 时
// **立即**硬设 set_cur_turn（fight_protocol.lua.dec:776，不入演绎队列），若在
// 队列 +1 之前到达，+1 后显示恒偏 +1（"第一回合直接跳到第三回合"根因；
// 固定 sleep 只是近似，长动画回合仍跳——20:36 版本实测）。
// 324 先到（客户端队列短于 TickGap）时记 DrawDoneTurn，settleTurn 挂起时见
// 即推进；后到时直接推进。读循环 goroutine 调用（与 325 同路）。
// HandleDrawDone 处理 324 rpc_server_draw_done：客户端演绎队列执行到桶尾
// normal_cmd_end 时先发 324 再 prepare_next_turn(+1)，是下一回合 18/19/16
// 的精确推进信号（见 settleTurn 的 324 门控）。实测客户端 payload 只有
// [i32 324]（len=4，不带回合号），因此不能用回合号判先后，改用三种状态：
//   - pending 挂起中：按 uid 记入 DrawDoneBy，全员到齐才推进（S2-27；单人
//     len==1，等价改造前"收到即推进"）；
//   - 结算前先到：记 DrawDoneEarlyBy，settleTurn 在全员早到时内联推进；
//   - 超时兜底后的迟到 324：IgnoreDrawDoneFor 按 uid 丢弃一次（S2-28）。
func (svc *FightService) HandleDrawDone(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil {
		return
	}
	fs := sess.getBattle()
	if fs == nil {
		return
	}
	// 收场等待中：客户端 324 = 本回合演绎队列播完，作为「可立即结束」确认。
	// 关闭 FinishConfirm 让 FinishFight 的演出等待提前结束。
	if fs.Finishing {
		fs.finishConfirmOnce.Do(func() {
			if fs.FinishConfirm != nil {
				close(fs.FinishConfirm)
			}
			log.Printf("fight: 收场等待中收到 324，客户端已播完最后一回合，提前结束等待")
		})
		return
	}
	if !fs.Active {
		return
	}
	uid := sess.actor.State.UID
	fs.TurnMu.Lock()
	if fs.IgnoreDrawDoneFor[uid] {
		delete(fs.IgnoreDrawDoneFor, uid)
		fs.TurnMu.Unlock()
		log.Printf("fight: uid=%d 丢弃迟到 324（超时兜底后）", uid)
		return
	}
	pending := fs.NextTurnPending
	armedFor := fs.PendingFor
	if pending {
		if fs.DrawDoneBy == nil {
			fs.DrawDoneBy = map[uint32]bool{}
		}
		fs.DrawDoneBy[uid] = true // 按人记账，幂等
		fs.DrawDoneTurn = fs.Turn.Load()
		// S4-8：324 分母按当前在线未暂离参战者实时计算——中途逃跑/掉线的人
		// 不再阻塞剩余玩家的推进。
		activeCount := len(fs.activeParticipantUIDs())
		if len(fs.DrawDoneBy) < activeCount {
			fs.TurnMu.Unlock()
			log.Printf("fight: uid=%d 收到 324，等待其余参战者（%d/%d）",
				uid, len(fs.DrawDoneBy), activeCount)
			return
		}
		fs.NextTurnPending = false // 全员到齐：take-once，超时回调作废
		fs.DrawDoneBy = map[uint32]bool{}
	} else {
		if fs.DrawDoneEarlyBy == nil {
			fs.DrawDoneEarlyBy = map[uint32]bool{}
		}
		fs.DrawDoneEarlyBy[uid] = true // 先到：settleTurn 全员早到后立即消费
	}
	fs.TurnMu.Unlock()
	if pending {
		log.Printf("fight: uid=%d 收到 324，全员到齐推进下一回合（挂起回合 %d）", uid, armedFor)
		svc.beginNextTurn(sess, fs, armedFor)
	}
}

// onFightEnd 每名参战者战斗结束后的结算钩子（S4-1，决策 6）。
// fs 是本场战斗状态：按 Mode 分发来源专属结算，避免玄关等玩法把普通战斗
// 也当成自己的胜利。fs 为 nil（测试手工调用）时只走杀劫钩子，保持旧行为。
func (svc *FightService) onFightEnd(fs *BattleState, uid uint32, r FightResult) {
	// E5：杀劫副本按人结算；nil 钩子保持甲阶段空行为不变。
	if svc.ShajieFightEnd != nil {
		svc.ShajieFightEnd(uid, r)
	}
	// 无极玄关战斗结算：仅本场来源为玄关时触发。
	if fs != nil && fs.Mode == FightModeXuanGuan && svc.XuanGuanFightEnd != nil {
		svc.XuanGuanFightEnd(uid, r)
	}
	// 成汤之乱按人结算：经验+物品（战报在 FinishFight 收场时一次性发出）。
	if fs != nil && fs.Mode == FightModeChengtang {
		svc.Chengtang().onChengtangFightEnd(uid, r.Win)
	}
	// 主线 QuestEngine 战斗结算：胜利推进 fight 步骤（可多场）。
	if fs != nil && fs.Mode == FightModeQuest {
		if actor := svc.World.ByUID(uid); actor != nil && actor.State != nil {
			if sess := svc.lookupSession(uid); sess != nil {
				svc.Quest().QuestOnFightWin(sess, actor.State, r.Win)
			}
		}
	}
	// 序章引擎战斗结算：胜利推进 fight/count 步骤，失败时按 FightLoseAdvance 标记推进到下一个对话点。
	if fs != nil && fs.Mode == FightModeNewbie {
		if actor := svc.World.ByUID(uid); actor != nil && actor.State != nil {
			if sess := svc.lookupSession(uid); sess != nil {
				svc.newbie().NewbieOnFightEnd(actor.State, sess, r.Win, fs.NewbieSlot)
			}
		}
	}
	// 普通遇敌胜利：记入当天战斗场次（【升级推荐】每日历练的计数来源）。
	// 只认 FightModeNone，副本/玄关/序章/任务战都不混进来。
	if fs != nil && fs.Mode == FightModeNone && r.Win {
		if svc.World != nil {
			if actor := svc.World.ByUID(uid); actor != nil && actor.State != nil {
				AddDailyKill(actor.State)
				// 队伍≥2 人的胜利另记一份，给「阵法修炼」日常用。
				if svc.Teams != nil && len(svc.Teams.MemberUIDs(uid)) >= 2 {
					AddDailyTeamKill(actor.State)
				}
			}
		}
	}
	// 装备耐久损耗：新旧装备共用一套，只扣当前组，胜/负点数由规则表给。
	// s.World 在纯逻辑测试里可能为 nil（无 World 上下文），需判空。
	if svc.World != nil {
		if actor := svc.World.ByUID(uid); actor != nil && actor.State != nil {
			if ApplyFightDurabilityLoss(actor.State, r.Win) > 0 && svc.EquipDurabilityChanged != nil {
				svc.EquipDurabilityChanged(uid)
			}
		}
	}
}

func (svc *FightService) FinishFight(fs *BattleState, sess *session, win bool) {
	if fs == nil || fs.Finishing {
		return
	}
	// 收场即停整场兜底定时器，避免收场后的残留回调再触发一次。
	fs.stopBattleTimer()
	fs.Finishing = true
	fs.Active = false
	// 战斗登记表注销：收场后 IsInBattle 立即返回 false，允许下一场开场。
	for _, fp := range fs.Players {
		if fp != nil {
			svc.unregisterBattle(fp.UID, fs)
		}
	}
	// 收场确认通道：客户端最后一回合播完（324）时由 HandleDrawDone 关闭。
	fs.FinishConfirm = make(chan struct{})
	// 取消挂起的下一回合 324 门控定时器（收场后 beginNextTurn 不允许再推进——
	// 双保险：beginNextTurn 入口还查 Finishing）
	fs.TurnMu.Lock()
	if fs.NextTurnTimer != nil {
		fs.NextTurnTimer.Stop()
		fs.NextTurnTimer = nil
	}
	fs.TurnMu.Unlock()
	// 体感修复（#70）+ 2026-12-08 用户口径：收场把参战玩家的**所有**灵兽回满血蓝。
	//
	// 旧实现遍历 fs.Ctx.SummonIDs()，但换宠时原宠已被 unregisterSummonUnit 摘出
	// Ctx、未参战宠从未登记，二者都不在集合里——战死原宠 HP=0 会永久残留
	// （"永残"只修了一半）。改为按玩家存档 Summons 全量回满，四类一起覆盖：
	// 参战 / 被换下 / 战死 / 从未上场。
	//
	// 必须在玩家 St 置 nil 前处理；也在下面 saveCoord（整档落盘）与
	// leaveFightTo→reenterScene（重发 406/395）之前，落盘与客户端显示自动跟上。
	for _, uid := range fs.playerUIDs() {
		p := fs.Players[uid]
		if p == nil || p.St == nil {
			continue
		}
		for i := range p.St.Summons {
			su := &p.St.Summons[i]
			su.HP, su.MP = su.MaxHP, su.MaxMP
		}
	}
	// 80 变身收尾：战斗结束必须回到原形象。
	//
	// 回城走 reenterScene 的 17 add_player（icon 取存档的 st.Icon），理论上
	// 客户端会按存档形象重建；但逃跑/掉线等路径不一定重建角色实体，
	// 所以这里把变身登记清空，并在**收场那一帧**补发还原行 —— 双保险。
	// 注意：此时 plan 还没发出去，收场包序列里会带上这行 80。
	fs.Ctx.ClearAllShapes()
	// 回满血蓝 + 回场景（S4-2/3：按人结算）——服务端状态同步写；客户端可见的
	// 收场包延迟发（测试断言战后状态依赖同步语义）。
	//
	// 真机根因（2026-12-04 组队战斗）：旧实现只取 sess（入口/队长）与其 p.St，
	// 只回写队长存档、只给队长发「战斗立即结束」+ 28 场景重建。队友的 sess 从头
	// 到尾没收到收场包，也没清 sess.battle，所以卡在战斗场景出不来。
	// 现在按「仍在参战」的玩家逐人结算，每人各自回满/回场/存盘/收场/重建角色/
	// 清会话引用。
	//
	// 不能遍历 fs.Players：逃跑/掉线者（S4-6/S4-7）刻意保留在 Players 里供
	// 全灭判定与回血收口，但已经 leaveFightTo 回过原场景。若再给他们发一次
	// 「战斗立即结束」+ 28/284/290/406/395 全序列，会在原场景二次进图/闪屏。
	type fightEndFrame struct {
		sess        *session
		uid         uint32
		scene, x, y int32 // 回场点：同步写 st 后由 leaveFightTo 读实时 State 重建
	}
	frames := make([]fightEndFrame, 0, len(fs.Players))
	for _, uid := range fs.playerUIDs() {
		p := fs.Players[uid]
		if p == nil || p.St == nil {
			continue
		}
		st := p.St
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
		svc.Quest().saveCoord(st, "fight_return")
		// 斩妖计数：仅胜利，且只给接了任务的人记（S4-5 决策 9）。
		if win && fs.Zhado && st.QuestID == "zhixian_zyM001" {
			st.ZhanmoKills++
			log.Printf("fight: uid=%d 斩妖击杀 %d/%d", st.UID, st.ZhanmoKills, st.ZhanmoNeed)
		}
		// 万兽鼎任务：胜利且只给接了同一阶段任务的人推进；队友帮打但阶段
		// 不同/未接任务不推进，避免蹭任务。经验结算与下一目标导航都在
		// advanceWanshouAfterKill 内完成（离线时仍结算，只是不发帧）。
		// 收场帧优先取 byUID（最新连接）；fs.Sessions 只作战斗归属兜底，
		// 重登后不会再把「战斗立即结束」写进旧连接。
		ps := svc.lookupSession(uid)
		if win && fs.Mode == FightModeWanshou && fs.WanshouStage != "" &&
			st.WanshouQuestID == fs.WanshouStage {
			svc.Quest().advanceWanshouAfterKill(ps, st, fs.WanshouStage)
		}
		if ps == nil {
			ps = fs.sessionOf(uid)
		}
		if ps == nil {
			log.Printf("fight: uid=%d 收场时会话已离线，仅回写存档 scene=%d", uid, p.BackScene)
			continue
		}
		frames = append(frames, fightEndFrame{
			sess: ps, uid: uid, scene: p.BackScene, x: p.BackX, y: p.BackY,
		})
	}
	// 生命周期收口（M2）：收场后战斗不再持有 PlayerState 实时引用，
	// 残留定时器/在途结算不会继续读写玩家实例状态（后续回血蓝走 st 本身）。
	for _, fp := range fs.Players {
		if fp != nil {
			fp.St = nil
		}
	}
	// 收场演绎等待（2026-12-02 用户报告"最后一回合还没演绎动作直接退出战斗"）
	// 与 2026-12-15 口径（演绎播完才回原坐标）：
	//
	// 时序 = delay（200ms 让位）→ 61「战斗结束」→ 300ms → 28 回场。
	// 旧实现 delay 后发的是「战斗立即结束」：客户端 `_really_end` 直接清命令队列，
	// 离场/倒地特效被截断（delay 估短了就是"看着像瞬移回城"）。改发 61 后：
	//  1) 客户端把它当一条 `end` 命令排进演绎队列尾（fight_protocol.lua.dec:638-649
	//     → cfight.end(fight,false)），执行前过 can_execute_end 闸门
	//     （init_cmd/end.lua.dec:45-116）：_moving_fighter_list（82 离场特效、
	//     跑位、倒地；action_quit_fight 入表、特效 on_finish 出表）或
	//     _block_end_list（飘字 float_tip、delay_frame 延迟帧）任一非空就不执行，
	//     命令分发层每 3ms 重试（command_list.lua.dec:132-160）。
	//  2) 闸门放行才置 _is_end → 下一次心跳 _really_end（fight.lua.dec:644-657），
	//     即"能拆场"的条件 = 客户端自己认定演绎播完，不再依赖服务端估算。
	//  3) cfight.end 已把游戏 socket 暂停（fight.lua.dec:119-122），后续 28/回场/结算
	//     帧在缓冲里，等 _really_end 末尾 pause(false)（:319-321）才按序处理，
	//     所以回场永远发生在拆场之后——演绎期间不会切坐标。
	// delay 现在只是"让 61 排在本回合动作组之后"的让位窗口（见
	// fightFinishDelayDefault 注释），不再估算演绎时长——演绎播没播完由客户端
	// can_execute_end 闸门判定，闸门放行才拆场，拆场后缓冲的 28 才被处理。
	delay := fs.FinishDelay
	if delay <= 0 {
		delay = fightFinishDelayDefault
	}
	// 每个参战玩家独立一路：同一时刻收到收场包，各自 1.5s 后重建自己的场景角色。
	// 旧实现只有入口 sess 一路，队友因此永远卡在战斗场景。
	// 成汤之乱战报：收场时刻全服广播一次（结果已定，不等演绎；
	// 钩子 nil 时静默跳过——测试/未接公告环境安全）。
	if win && fs.Mode == FightModeChengtang {
		svc.Chengtang().chengtangVictoryReport(fs)
	}
	for _, f := range frames {
		go func(f fightEndFrame) {
			select {
			case <-fs.FinishConfirm:
				// 客户端已确认播完，跳过剩余让位窗口。
			case <-time.After(delay):
				// 未收到确认：按最小让位窗口继续（不再等演绎）。
			}
			// 收场等待期间可能发生顶号/重连：优先取 byUID 最新连接，其次战斗
			// 会话表，最后才回退收场时刻捕获的旧 session（H-6）。
			ps := svc.lookupSession(f.uid)
			if ps == nil {
				ps = fs.sessionOf(f.uid)
			}
			if ps == nil {
				ps = f.sess
			}
			if ps != nil && !ps.closed.Load() {
				svc.sendPacket(ps, buildFightMsgString(fightEndSignal(win, fs.FinishWord), true))
			}
			// 61 之后客户端立刻暂停 socket 并播完队列，28 在缓冲里等 resume：
			// 只要给一个不与之同批发送的间隔即可，等太久只会拖慢切场景。
			time.Sleep(fightFinishLeaveGap)
			// 回城必须重建场景内角色实体（28 只切场景，不建 role）：旧实现只发
			// 28 + NPC，真机表现为看不到角色、无法移动（2026-12-03 用户报告）。
			// S4-4：统一走 leaveFightTo——回场全序列 + 宠物栏重建 + 清 sess.battle
			// 一条路径收口（逃跑/掉线复用同一函数）。
			svc.Login().leaveFightTo(f.uid, f.scene, f.x, f.y)
			// 结算钩子（S4-1）：按人调用，空实现不改变现有行为；乙阶段在此挂
			// 经验/掉落/副本进度。
			svc.onFightEnd(fs, f.uid, FightResult{
				Win: win, ProtectedDied: fs.protectedDead(), Enemies: fs.enemyStats(),
				DevourCount:   fs.DevourCount,
				SoulEnergyMax: fs.SoulEnergyMax, ArrowTimes: fs.ArrowTimes,
				FledNames: fs.FledNames, FleePeerHPPct: fs.FleePeerHPPct,
				LastTurn: fs.Turn.Load(),
			})
			log.Printf("fight: uid=%d 战斗结束回城 scene=%d（收场演绎等待 %v）", f.uid, f.scene, delay)
		}(f)
	}
}

// fightEndSignal 收场信号串（61「战斗结束」）。
//
// 客户端契约（见 FinishFight 收场演绎注释）：61 是唯一会走 can_execute_end
// 闸门的收场指令——闸门等离场/倒地特效、飘字播完才拆场，所以"演绎播完"
// 由客户端自己判定，服务端不再用固定时长猜。「战斗立即结束」是硬拆场，
// 与 61 互斥，只在 61 丢失的兜底路径才会用到（当前不发）。
//
// 第二字段只落进客户端 ctx.last_fight_result（战报回放标题），不带业务语义。
func fightEndSignal(win bool, word string) string {
	if word == "" {
		if win {
			word = "胜利"
		} else {
			word = "失败"
		}
	}
	return "战斗结束," + word
}

// Resid 实现 UnitStateSource：返回单位的原始外形 res_id（80 变身还原用）。
// 敌人取 FightEnemy.Shape（62 添加战士下发的形象字段），
// 玩家取 PlayerState.Icon；查不到返回 0。
func (fs *BattleState) Resid(fighterID int32) int32 {
	if fs == nil || fighterID == 0 {
		return 0
	}
	for _, en := range fs.Enemies {
		if en != nil && en.ID == fighterID {
			return en.Shape
		}
	}
	if fs.Players != nil {
		if p := fs.playerOfFID(fighterID); p != nil && p.St != nil && p.St.Icon > 0 {
			return p.St.Icon
		}
	}
	return 0
}
