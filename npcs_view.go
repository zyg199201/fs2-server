package fs2server

// npcs_view.go —— 视野 NPC 同步与场景查询（由 npcs.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"log"
	"sort"
)

// syncSceneNPCView 维护玩家视野内的静态 NPC 集合并增量同步到客户端：
// reset=true 用于进图/回场（客户端场景刚重建，直接重置集合只补视野内）；
// reset=false 用于移动上报，只对进出视野的 NPC 发 add_npc / 41 del_char。
// 服务端维护 sess.npcViewScene + sess.npcViewIDs，切场景不会残留旧实体。
func (svc *NPCService) syncSceneNPCView(sess *session, sceneID, px, py int32, reset bool, hasPlayer bool) {
	if svc.Server == nil || sess == nil || sceneID <= 0 {
		return
	}
	list := NPCsInScene(sceneID)
	stageCoords := ShajieStageOccupiedCoords(sceneID)
	type viewTarget struct {
		id  int32
		idx int
		npc NPC
	}
	desired := make(map[int32]viewTarget)
	order := make([]int32, 0, len(list))
	for i, n := range list {
		if stageCoords != nil && n.SubType == "副本" && stageCoords[[2]int32{n.X, n.Y}] {
			continue
		}
		if !npcInView(n, px, py) {
			continue
		}
		id := npcEntityIDFromList(list, sceneID, i)
		if _, dup := desired[id]; dup {
			continue
		}
		desired[id] = viewTarget{id: id, idx: i, npc: n}
		order = append(order, id)
	}

	sess.npcViewMu.Lock()
	defer sess.npcViewMu.Unlock()
	if reset || sess.npcViewScene != sceneID {
		sess.npcViewScene = sceneID
		sess.npcViewIDs = make(map[int32]bool)
	}
	if sess.npcViewIDs == nil {
		sess.npcViewIDs = make(map[int32]bool)
	}
	// 先移除已离开视野/已被流程占位的静态 NPC，通知客户端删实体（41）。
	for id := range sess.npcViewIDs {
		if _, ok := desired[id]; !ok {
			svc.sendPacket(sess, buildDelCharPacketByID(id))
			delete(sess.npcViewIDs, id)
		}
	}
	// 再补齐新进入视野的 NPC（290 player_detail → 16 add_npc → 82 → 金名）。
	for _, id := range order {
		if sess.npcViewIDs[id] {
			continue
		}
		vt := desired[id]
		n := vt.npc
		svc.sendPacket(sess, BuildPlayerDetail(id, n.Icon, PlayerDetailVersion, 1, n.Name, n.Title, "", 1, 1))
		npcDir := NpcDefaultDir
		if IsSingleDirIcon(n.Icon) {
			npcDir = 0
		}
		addPkt := BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title, npcDir)
		log.Printf("npcs: add_npc scene=%d id=%d npc_id=%d pos=(%d,%d) name=%q hex=%x",
			sceneID, id, n.NpcID, n.X, n.Y, n.Name, addPkt)
		svc.sendPacket(sess, addPkt)
		svc.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
		svc.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
		menu := NPCMenuFor(id, n)
		menuMu.Lock()
		menuTable[id] = menu
		menuMu.Unlock()
		sess.npcViewIDs[id] = true
	}
}

// BuildNPCTalk 构造 pid=327 npc_talk（单页）。
func BuildNPCTalk(icon int32, name, title, msg string) []byte {
	return BuildNPCTalkPages([]NPCTalkPage{{Icon: icon, Name: name, Title: title, Msg: msg}})
}

// NPCTalkPage 是 327 的一页对白。协议要求每页独立携带说话人头像/名字/头衔
// （msg_talk_page_s{icon:i32, char_name:str, char_title:str, msg:str}，
// 见 stub_login.py build_npc_talk 与客户端 net/npc.lua.dec 的 add_message）——
// 每页说话人可以不同，对话因此能逐条在"NPC 说 / 玩家说"之间切换。
type NPCTalkPage struct {
	Icon  int32
	Name  string
	Title string
	Msg   string
}

// BuildNPCTalkPages 构造 pid=327 npc_talk（多页）。
// 注意：icon/name/title 必须放在每页循环内。旧实现只发一份导致多页时
// 客户端按页结构解码越界（真机 0xC0000005），当时被迫把全部台词合并单页，
// 对话框才变成"所有台词一坨"。
func BuildNPCTalkPages(pages []NPCTalkPage) []byte {
	if len(pages) == 0 {
		pages = []NPCTalkPage{{}}
	}
	p := u32LE(327)
	p = append(p, i32LE(1)...)                  // talkid
	p = append(p, u32LE(uint32(len(pages)))...) // pages
	for _, pg := range pages {
		p = append(p, i32LE(pg.Icon)...)
		p = append(p, strLE(pg.Name)...)
		p = append(p, strLE(pg.Title)...)
		p = append(p, strLE(pg.Msg)...)
	}
	return p
}

// HandleClickNPC 处理 pid=36：点击 NPC -> 326 菜单。
func (svc *NPCService) HandleClickNPC(sess *session, npcID int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	m, ok := menuForSession(sess, npcID)
	if !ok {
		// 菜单表未登记且数据里也没有这个 NPC：给一句兜底话术。
		svc.sendPacket(sess, BuildNPCTalk(10001, "", "", "你好，这是本地 Go 服务端的 NPC。"))
		return
	}
	// 主线任务接/交：姬发这类世界 NPC 走的是静态/兜底菜单，本身没有主线项，
	// 这里按当前任务状态动态合并「接受【…】/完成【…】」（2026-12-11 用户反馈
	// 点击武王完成不了任务：该注入此前从未接入）。
	// P1 起一个 NPC 可能同时挂多条任务（324 节点只有 276 个 NPC），必须聚合，
	// 否则点开 NPC 只看得到链上第一条。
	if d, derr := LoadNPCData(); derr == nil {
		if n, found := d.NPCByID(npcID); found {
			if qs := questsOnNPC(sess.actor.State, n.Scene, n.Name); len(qs) > 0 {
				m = mergeQuestMenu(m, questEngineNPCMenuMulti(sess.actor.State, npcID, n, qs))
			}
		}
	}
	// 每次点击都存快照（不再只限动态 NPC）：331 回查的 index 必须与**本次**
	// 下发的菜单一致；任务状态变化会让主线选项增减，全局缓存会 index 漂移。
	sess.menuSnapshot = m
	sess.menuSnapshotNPC = npcID
	// 记录当前连接的菜单上下文（含 npc id），供 331 回查。
	if sess.menuNPC == 0 {
		sess.menuNPC = npcID
	}
	svc.sendPacket(sess, BuildMenu(npcID, m.Name, m.Title, m.Options, m.Icon))
}

// HandleMenuReturn 处理 pid=331：菜单返回。index 从 1 开始（Python 踩坑）。
func (svc *NPCService) HandleMenuReturn(sess *session, npcID, index int32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	// 动态 NPC 优先用点击时的 session 快照；静态 NPC（含杀劫临时出口）
	// 仍走全局缓存，缓存被 RemoveNPCMenu 删除后按数据重建/找不到即返回。
	m := NPCMenu{}
	if sess.menuSnapshotNPC == npcID && len(sess.menuSnapshot.Options) > 0 {
		m = sess.menuSnapshot
	} else {
		var ok bool
		m, ok = MenuForNPC(npcID)
		if !ok {
			d, derr := LoadNPCData()
			n, found := NPC{}, false
			if derr == nil {
				n, found = d.NPCByID(npcID)
			}
			if !found {
				return
			}
			m = NPCMenuFor(npcID, n)
		}
	}
	if index < 1 || int(index) > len(m.Actions) {
		return
	}
	act := m.Actions[index-1]
	st := sess.actor.State
	// 序章拦截优先于通用动作：M002「拔出轩辕古剑」的目标是静态 NPC 轩辕，
	// 通用菜单走 talk（普通台词），永远轮不到 newbie_talk。这里先按 NPC 名
	// 试 NewbieTalk——匹配当前序章 talk 步骤目标就播剧情对白并推进；返回
	// false（非序章目标）继续走通用动作，对普通 NPC 零影响。
	if act.Kind == "talk" && svc.newbie().NewbieTalk(sess, m.Name) {
		return
	}
	// 序章 talk 步骤目标 NPC 的「传送类」选项也先走剧情对话：M014 车夫任务要求
	// 先听车夫交代再去轩辕坟，玩家直接点「去轩辕坟」会跳过推进、人到了轩辕坟
	// 而任务还指回安阳车夫（可复现的卡任务）。NewbieTalk 命中后由步骤的
	// next_scene 负责把玩家送到任务指定落点，行为仍符合剧情。
	if act.Kind == "teleport" && svc.newbie().NewbieTalk(sess, m.Name) {
		return
	}
	switch act.Kind {
	case "teleport":
		if len(act.Args) < 3 {
			return
		}
		sid, _ := act.Args[0].(int32)
		gx, _ := act.Args[1].(int32)
		gy, _ := act.Args[2].(int32)
		// 切场景必须走 reenterScene 的**完整**重建序列：
		//   28 enter_scene / 284 hero_prop / 290 player_detail
		//   → 600ms（客户端建 player_prop_cache）
		//   → 17 add_player / 284 rebind / 82 player_info
		//   → pushSceneNPCs / 406 宠物栏 / 365 物品回放 / 其他玩家补推
		//   并同步 World.LeaveScene+JoinScene 与队伍成员快照，最后落盘坐标。
		//
		// 【历史 bug（真机：车夫「去安阳」卡在 loading，2026-12-07）】这里原来只发
		// pid=28 + pushSceneNPCs。客户端虽然切了场景，但**没有自己的 role 实体**——
		// 表现就是加载条不动、看不到角色、也无法移动（同一坑在 login.go:684-689 有
		// 注释记录，战斗回城/组队召回早已改走 reenterScene，只有 NPC 传送漏了）。
		// 另外本函数跑在**连接 goroutine**（handleLogin 的 331 分支），直写
		// st.SceneID/PosX/PosY 会与 actor goroutine 的移动落点（37/498）竞态，
		// 必须投递给玩家自己的 actor 执行。
		if !svc.Login().ReenterSceneFor(st.UID, sid, gx, gy) {
			log.Printf("npc: uid=%d 传送 scene=%d pos=(%d,%d) 投递失败（actor 已关闭或 In 队列满）",
				st.UID, sid, gx, gy)
		}
	case "talk":
		text := ""
		if len(act.Args) > 0 {
			text, _ = act.Args[0].(string)
		}
		// 使用 NPC 自己的头像，而不是硬编码的镇国府角色头像（10001）
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, text))
	case "quest_accept", "quest_finish":
		// 面板交给 Task 7 的 488/489 真接/交；这里只发 473/474 面板。
		taskID := "stub_test_mission_1"
		if len(act.Args) > 0 {
			taskID, _ = act.Args[0].(string)
		}
		// 万兽鼎任务：正文用阶段 desc，头像用灵兽仙子自己的 icon。
		if stage, ok := WanshouStageByID(taskID); ok {
			pid := uint32(473)
			if act.Kind == "quest_finish" {
				pid = 474
			}
			content := stage.Desc + "#r任务奖励：完成一轮可获得大量灵兽经验。"
			svc.sendPacket(sess, BuildShowQuestPanelContent(pid, taskID, content, m.Name, m.Icon, npcID))
			break
		}
		// 正文显示任务名+当前步骤目标，绝不把任务代码（jq_newM017）展示给玩家；
		// 头像用 NPC 自己的 icon，不再硬编码 10001（2026-12-11 用户反馈）。
		content := svc.questPanelContent(st, taskID)
		if act.Kind == "quest_accept" {
			svc.sendPacket(sess, BuildShowQuestPanelContent(473, taskID, content, m.Name, m.Icon, npcID))
		} else {
			svc.sendPacket(sess, BuildShowQuestPanelContent(474, taskID, content, m.Name, m.Icon, npcID))
		}
	case "escort_panel":
		// 灵隐「领取护送任务」：发 1481 + 1482 打开护送面板。
		svc.escort().pushEscortPanel(sess)
	case "escort_xgsh":
		// 灵隐「星灵护送」：接 xgshM001（不占每日 2 次额度）。
		svc.escort().HandleEscortXgshAccept(sess)
	case "zhanmo_fight":
		// 斩妖怪战斗入口：只有接过斩妖任务才开打（记功仍只算触发者，S4）
		if st.QuestID == "zhixian_zyM001" {
			svc.startFightFromNPC(sess, true)
		} else {
			svc.sendPacket(sess, BuildNPCTalk(10001, "", "", "这里已经没有可斩的妖了。"))
		}
	case "wanshou_fight":
		// 万兽鼎任务魔念：服务端再校验一次阶段，只有当前目标可开打。
		stageID := ""
		if len(act.Args) > 0 {
			stageID, _ = act.Args[0].(string)
		}
		svc.startWanshouFight(sess, stageID)
	case "chengtang_fight":
		// 成汤之乱挑战入口：门槛/选档/整队拉战都收在 chengtang.go。
		spotIndex := -1
		if len(act.Args) > 0 {
			if v, ok := act.Args[0].(int32); ok {
				spotIndex = int(v)
			}
		}
		svc.Chengtang().startChengtangFight(sess, spotIndex)
	case "fight":
		svc.startFightFromNPC(sess, false)
	case "shajie_query":
		// 杀劫副本信息：回 651 副本列表。面板打开由客户端 btn_detail 触发，
		// 服务端无对应 S2C，只回数据（见 shajie_entry.go 文件头）。
		svc.Shajie().replyShajieInfoFromMenu(sess)
	case "shajie_enter":
		// 组队进本入口：走 VoteManager 起票（>=2 人），不碰 handlers/vote.go。
		// 995 广播属 E3，由对方补齐。
		svc.Shajie().startShajieVoteFromMenu(sess, st, m.Name, m.Icon, act.Args)
	case "shajie_leave":
		// 临时离开入口：复用 main 注入的 658 GroupLeaveHook 同一套逻辑，
		// 回副本 ExitPos 并清理持久化副本状态；hook 未接线时静默跳过。
		// 已在副本外（副本名已清空）时忽略：重复点击的旧快照不应再触发一次退本/648。
		if st.ShajieCopyName == "" {
			return
		}
		if svc.ShajieLeave != nil {
			svc.ShajieLeave(st.UID)
		}
	case "shajie_boss_fight":
		// 副本内 BOSS NPC：只有当前关卡的目标才开战（flow 校验 step/boss）。
		bossName := ""
		if len(act.Args) > 0 {
			bossName, _ = act.Args[0].(string)
		}
		ok := svc.ShajieBossFight != nil && svc.ShajieBossFight(st.UID, bossName)
		if !ok {
			hint := "当前无需挑战它，先完成前面的关卡。"
			if svc.ShajieBossHint != nil {
				if custom := svc.ShajieBossHint(st.UID, bossName); custom != "" {
					hint = custom
				}
			}
			// 使用 NPC 自己的头像，而不是硬编码的镇国府角色头像（10001）
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, hint))
		}
	case "shop":
		// 打开 NPC 商店：下发 804 商品列表，客户端自动打开商店面板。
		if shop := NPCShopForName(m.Name); shop != nil {
			svc.sendPacket(sess, BuildNPCGoodsList(npcID, shop))
		}
	case "answer_start":
		// 每日答题入口（纪灵）：校验等级与剩余次数后下发第一题菜单。
		svc.Activity().handleAnswerStart(sess, m)
	case "answer":
		// 每日答题四选一：判对错、记 ActivityProgress(42,1)、推进下一题或收尾。
		var qNum, chosen int32
		if len(act.Args) >= 2 {
			qNum, _ = act.Args[0].(int32)
			chosen, _ = act.Args[1].(int32)
		}
		svc.Activity().handleAnswerChoice(sess, m, qNum, chosen)
	case "start_xuanguan":
		// 无极玄关挑战入口：先判断每日次数，0 次直接提示，避免打开无用面板。
		if can, _ := CheckXuanGuanDailyLimit(st); !can {
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "今日挑战次数已用完，请明天再来。"))
			break
		}
		// rpc_client_show_challenge_panel(ctx, level, best_level, total_level, exp, rewards)
		svc.XuanGuan().sendXuanGuanPanel(sess)
	case "shajie_stage_entity":
		// 副本内动态实体（任务链阶段引擎生成）：第一项动作由 handlers 阶段引擎判定。
		entityID, action := int32(0), ""
		if len(act.Args) > 0 {
			entityID, _ = act.Args[0].(int32)
		}
		if len(act.Args) > 1 {
			action, _ = act.Args[1].(string)
		}
		if svc.ShajieStageEntityAction == nil || !svc.ShajieStageEntityAction(st.UID, entityID, action) {
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不能这样做。"))
		}
	case "quest_fight":
		// 主线战斗实体「动手」：只有当前步骤确实是要打的怪、且玩家在任务场景才开战，
		// 防止点了别的任务残留在屏上的实体（2026-12-14：暗雷改实体）。
		_, _, step, ok := questFightCurrentStep(st)
		if !ok || !questFightIsEntity(npcID) {
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不是动手的时候。"))
			break
		}
		if step.Scene != 0 && step.Scene != st.SceneID {
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "回到任务地点再动手。"))
			break
		}
		svc.Quest().startQuestFight(sess, st, step)
	case "newbie_fight":
		// 序章动态 NPC「动手」：按当前 fight/count 步骤配置开战（M005 抓宝宝 / M006 抓蛇）。
		// npcID - newbieNPCEntityBase = 实体 slot（抓蛇环逐条打死记账）；静态目标为 0。
		slot := npcID - newbieNPCEntityBase
		if slot < 0 {
			slot = 0
		}
		// newbieFightStep 返回 nil 说明该步骤不允许开战——静默忽略（动手选项只挂在战斗目标上）。
		if step := newbieFightStep(st); step != nil {
			svc.newbie().newbieStartFight(sess, st, step, slot)
		} else {
			svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, "", "现在还不是动手的时候。"))
		}
	case "newbie_talk":
		// 序章动态 NPC「交谈」：播全量对白并推进步骤/环（M001 与伯鉴之魂交谈等）。
		// NewbieTalk 返回 false 说明该 NPC 不是当前步骤目标——静默忽略，
		// 不走普通对话（交谈选项只挂在序章目标 NPC 的菜单上）。
		svc.newbie().NewbieTalk(sess, m.Name)
	case "newbie_quiz":
		// 序章 M013 宋异人教诲答题：菜单选项（1-based）存在 Args[0]，交给
		// NewbieQuizAnswer 判对错、发下一题；答满 10 题推进到下一环。
		// 【2026-12-11 真机】此前没有这个分支：答题菜单能弹出，但点选项后
		// 331 落到 switch 无匹配静默返回，玩家永远答不完 M013（用户反馈
		// 「异人教诲无法完成」的直接原因）。
		if len(act.Args) > 0 {
			choice, _ := act.Args[0].(int32)
			log.Printf("newbie_quiz: uid=%d menu=%d index=%d choice=%d", st.UID, npcID, index, choice)
			svc.newbie().NewbieQuizAnswer(sess, choice)
		}
	case "nothing":
		// 不做任何事
	}
	_ = st
}

// startFightFromNPC NPC 菜单触发战斗（S3-5）：取触发者所在队伍，筛出同场景、
// 在线、正常状态（非暂离）、未在战斗中的成员一并参战。触发者永远排第一，
// 保证 slot0 站位与单人时一致；非队员/单人队至少含自己，仍照常开战。
func (svc *NPCService) startFightFromNPC(sess *session, zhanmo bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	// 已在战斗中不得重复开战。
	if svc.IsInBattle(st.UID) {
		return
	}
	uids := svc.partyMemberUIDs(sess)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	svc.Fight().StartPartyFight(sess, parts, buildFightEnemies(zhanmo), FightOpts{Zhanmo: zhanmo})
}

// partyMemberUIDs 取触发者所在队伍中可参战的成员：同场景、在线、正常状态
// （非暂离）、未在战斗中。触发者永远排第一，保证 slot0 站位与单人时一致。
func (svc *NPCService) partyMemberUIDs(sess *session) []uint32 {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return nil
	}
	st := sess.actor.State
	uids := []uint32{st.UID}
	if svc.Teams == nil {
		return uids
	}
	team := svc.Teams.ByUID(st.UID)
	if team == nil {
		return uids
	}
	for _, id := range svc.Teams.MemberUIDs(st.UID) {
		if id == st.UID {
			continue
		}
		// 暂离不拉；不在队伍/状态异常同样跳过。
		if ms, ok := svc.Teams.MemberStateOf(id); !ok || ms != TeamMemberNormal {
			continue
		}
		if svc.World == nil {
			continue
		}
		other := svc.World.ByUID(id)
		if other == nil || other.State == nil || other.State.SceneID != st.SceneID {
			continue
		}
		if svc.IsInBattle(id) {
			continue
		}
		// 活跃连接才有 session；掉线/未登录成员不拉。
		if svc.lookupSession(id) == nil {
			continue
		}
		uids = append(uids, id)
	}
	return uids
}

// buildWanshouEnemies 构造万兽鼎任务的敌方阵容，人数与成汤之乱一致：
// 本体 1 只（Order 13）+ 2×队伍人数 只爪牙（Order 14 起顺排，上限同成汤）。
// 名字/形象取 npcs.json 的魔念配置；没有独立爪牙配置，爪牙用「魔念残念」
// 同形象，血量按本体一半（真机后再按阶段调难度）。
func buildWanshouEnemies(stage WanshouStage, players int) []*FightEnemy {
	if players <= 0 {
		players = 1
	}
	if players > 6 {
		players = 6
	}
	name, shape := stage.Monster, int32(24001)
	if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByID(stage.NPCID); ok {
			name, shape = n.Name, n.Icon
		}
	}
	boss := &FightEnemy{
		ID: fightEnemyBase, Name: name, Shape: shape,
		HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
		Order: 13,
	}
	out := []*FightEnemy{boss}
	minionCount := 2 * players
	if minionCount > int(chengtangMaxMinions) {
		minionCount = int(chengtangMaxMinions)
	}
	for i := 0; i < minionCount; i++ {
		out = append(out, &FightEnemy{
			ID: fightEnemyBase + 1 + int32(i), Name: name + "残念", Shape: shape,
			HP: fightEnemyHP / 2, MaxHP: fightEnemyHP / 2,
			MP: fightEnemyHP / 4, MaxMP: fightEnemyHP / 4,
			Order: 14 + int32(i),
		})
	}
	return out
}

// startWanshouFight 从魔念 NPC 菜单开战：只允许当前任务阶段的目标开打。
func (svc *NPCService) startWanshouFight(sess *session, stageID string) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	stage, ok := WanshouStageByID(stageID)
	if !ok {
		return
	}
	if st.WanshouQuestID != stage.ID {
		icon, name, title := int32(10001), stage.Monster, ""
		if d, err := LoadNPCData(); err == nil {
			if n, ok := d.NPCByID(stage.NPCID); ok {
				icon, name, title = n.Icon, n.Name, n.Title
			}
		}
		svc.sendPacket(sess, BuildNPCTalk(icon, name, title, "它不是你要找的目标。"))
		return
	}
	if svc.IsInBattle(st.UID) {
		return
	}
	uids := svc.partyMemberUIDs(sess)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	svc.Fight().StartPartyFight(sess, parts, buildWanshouEnemies(stage, len(parts)), FightOpts{
		Mode:         FightModeWanshou,
		WanshouStage: stage.ID,
	})
}

// BuildShowQuestPanel 构造 473/474 任务面板。
// 协议（rpc.cfg 473/474，arg_count:7）客户端解包 6 参：
// [str task_id][str content][i32 isleader][str name][i32 icon][i32 npcid]。
// 旧实现漏发 isleader 且字段错位（name 顶到 isleader 位），客户端 read_string
// 读到错位长度（38.5 亿）越界崩溃（真机 14:05 铁匠铺领取任务闪退，minidump
// C0000005 网络协议错误）。isleader 客户端未使用（task.lua 硬编码 false），
// 补 0 占位。
func BuildShowQuestPanel(pid uint32, taskID, name string, icon, npcID int32) []byte {
	// 正文不再拼接 taskID（会显示成 jq_newM017 这种任务代码）。
	return BuildShowQuestPanelContent(pid, taskID, "任务奖励如下。", name, icon, npcID)
}

// questPanelContent 生成 473/474 任务面板正文：
//   - QuestEngine 主线：任务名 + 当前步骤目标；
//   - 其它任务：通用文案。
//
// 任何情况下都不把 task_id（jq_newM017 这类代码）贴给玩家看。
func (svc *NPCService) questPanelContent(st *PlayerState, taskID string) string {
	q, ok := QuestByID(taskID)
	if !ok || q == nil || q.Name == "" {
		return "任务奖励如下。"
	}
	desc := ""
	if st != nil && st.ActiveQuestID == q.ID && len(q.Steps) > 0 {
		idx := int(st.QuestStepIndex)
		if idx < 0 || idx >= len(q.Steps) {
			idx = 0
		}
		desc = q.Steps[idx].Hint
	}
	if desc == "" {
		desc = q.Name
	}
	return q.Name + "#r" + desc
}

// BuildShowQuestPanelContent 构造 473/474 任务面板（正文由调用方给）。
// 万兽鼎任务用阶段 desc，其它任务沿用「任务：<id>」。
func BuildShowQuestPanelContent(pid uint32, taskID, content, name string, icon, npcID int32) []byte {
	p := u32LE(pid)
	p = append(p, strLE(taskID)...)
	p = append(p, strLE(content)...)
	p = append(p, i32LE(0)...) // isleader（客户端未使用，占位）
	p = append(p, strLE(name)...)
	p = append(p, i32LE(icon)...)
	return append(p, i32LE(npcID)...)
}

// SortedScenes 返回场景 id 的有序列表（便于测试/诊断）。
func (d *NPCData) SortedScenes() []int {
	out := []int{}
	for k := range d.Scenes {
		var v int
		if _, err := fmt.Sscanf(k, "%d", &v); err == nil {
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}
