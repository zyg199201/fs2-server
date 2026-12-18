package fs2server

// newbie_service.go —— 序章任务链（M001–M006）服务方法。
// 这些方法原先挂在 Server 上；按业务域拆入 NewbieService，通过嵌入 *Server 访问运行时。

import (
	"fmt"
	proto "fs2server/internal/protocol"
	questcfg "fs2server/internal/quest"
	summonpkg "fs2server/internal/summon"
	"log"
)

type NewbieService struct {
	*Server
}

// newbie 返回序章服务视图（无自有状态，零值 Server 也可安全使用）。
func (s *Server) newbie() *NewbieService {
	return &NewbieService{Server: s}
}

// newbiePrepareLogin 在 sendEnterGame 发 28 之前调用：
// 1 级号首次登录自动送到安阳并接 M001。
// 返回 true 表示**本次调用触发了首次序章激活**（caller 可据此弹接任务对话框）。
func (m *NewbieService) newbiePrepareLogin(st *PlayerState) bool {
	if st == nil {
		return false
	}
	NormalizeNewbie(st)
	log.Printf("newbie: uid=%d prepare NewbieStage=%d Level=%d", st.UID, st.NewbieStage, st.Level)
	if st.NewbieStage == 0 && st.Level <= 10 {
		st.NewbieStage = 1
		st.NewbieStep = 0
		st.NewbieCount = 0
		st.SceneID = 1001
		st.PosX = 145
		st.PosY = 215
		return true
	}
	return false
}

// newbieSendTask 发当前环的完整任务三连：471(MissionInfo) + 467(AddMission) + 482(TrackDesc)。
// 顺序必须是 471→467→482——客户端 HUD 追踪条需要 471 里的任务详情才能渲染。
func (m *NewbieService) newbieSendTask(sess *session, st *PlayerState, add bool) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	task := NewbieTaskByNo(st.NewbieStage)
	_, step, ok := NewbieCurrentStep(st)
	if task == nil || !ok {
		return
	}
	// 小窗（482）按当前步骤生成提示：talk 步骤显示"与当前 NPC 交谈"，
	// 避免用任务整体目标（hint）误导玩家去找后续 NPC。
	desc := newbieStepActionText(step, task)
	// 任务面板（471）保留任务目标文案（hint），两者用途不同。
	missionDesc := step.Hint
	if missionDesc == "" {
		missionDesc = task.Name
	}
	targetName := step.NPC
	if targetName == "" {
		targetName = task.Name
	}
	// 目标行带 LookNpc 富文本：任务栏里可点击自动寻路到目标 NPC/地点。
	// 官方唯一原生写法（cg_chiyou.lua）：
	//   #cffdc6400#c(LookNpc,0,<scene>,<x>,<y>,<taskID>)<显示文字>#c()#n
	// 结尾必须 #c()#n（闭合链接+复位颜色）；scene 填场景 id 即可（resid==id）。
	// 没有 step 坐标的步骤（fight/count 类）保持纯文本。
	//
	// 第 2 参是 npc 引用 id（客户端 task_on_click_event → look_npc(ctx, npc_id, ...)）：
	// 玩家离目标 <16 格时 look_npc 不寻路，直接发 rpc_server_click_sysnpc(pid780)
	// （npc_id<1000）或 rpc_server_click_npc(pid36)（≥1000）。序章目标 NPC 都是
	// world NPC（id 21..345 <1000），必须传原版 id，否则近距点击静默无响应
	// （2026-12-11 用户反馈「铁匠忠劝不能自动寻路」的根因）。
	npcRef := int32(0)
	if step.NPC != "" {
		if d, err := LoadNPCData(); err == nil {
			if n, ok := d.NPCByNameAndScene(step.NPC, step.Scene); ok {
				npcRef = n.NpcID
			}
		}
	}
	targetLine := desc
	if step.Scene != 0 && step.X != 0 {
		targetLine = fmt.Sprintf("#cffdc6400#c(LookNpc,%d,%d,%d,%d,%s)%s#c()#n",
			npcRef, step.Scene, step.X, step.Y, task.ID, desc)
	}
	lines := []string{
		"任务：" + task.Name,
		targetLine,
	}
	target := TrackTarget{step.Scene, step.X, step.Y, targetName}
	if step.Scene == 0 {
		target.SceneID = st.SceneID
	}
	// 序章任务必须补发 471：客户端本地 newbie_jq.lua 的任务类别是
	// "[序章一回] 商纣无道民生怨"（半角方括号），不在 data/task_track_type.lua
	// 的 task_type_to_track_type 表里，HUD 追踪小窗会因 track_type=nil 丢弃 482。
	// 这里用映射表内、语义最接近的「【一章一回】商纣无道民生怨」（剧情页签）
	// 覆盖类别；任务名/背景/描述均取自本地同源数据，不改任务内容。
	// 主线任务（jq_newM*）类别本身合法，继续只发 467+482、不发 471。
	m.sendPacket(sess, BuildMissionInfo(task.ID, task.Name, "【一章一回】商纣无道民生怨", task.Bg,
		[][2]interface{}{{0, missionDesc}}))
	if add {
		m.sendPacket(sess, BuildAddMission(task.ID, 0))
	}
	m.sendPacket(sess, BuildTrackDesc(task.ID, 0, desc, lines, []TrackTarget{target}))
}

// newbieAdvance 完成当前步骤；跨环时发 470/469 + 经验 + 下一环。
func (m *NewbieService) newbieAdvance(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	cfg, step, ok := NewbieCurrentStep(st)
	if !ok {
		return
	}
	_ = step
	st.NewbieStep++
	// 换步骤即清暗雷走动累计：上一环/上一步的步数不能带进下一个暗雷步骤，
	// 否则走到第一个暗雷步骤时会少走几格就遇敌（甚至原地秒触发）。
	st.NewbieAmbushAcc = 0
	st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
	if int(st.NewbieStep) < len(cfg.Steps) {
		m.newbieSendTask(sess, st, false)
		m.newbieSyncSpawn(sess, st)
		sess.newbieSpawnConfirm = false // 推送可能撞过场，待移动上报确认
		newbieSave(m.Server, st)
		return
	}
	// 本环完成
	task := NewbieTaskByNo(st.NewbieStage)
	if task != nil {
		m.sendPacket(sess, BuildFinishMission(task.ID))
		m.sendPacket(sess, BuildDelMission(task.ID, 1))
		if task.Exp > 0 {
			GrantExp(sess, task.Exp)
		}
		log.Printf("newbie: uid=%d 完成 %s，经验 +%d", st.UID, task.ID, task.Exp)
	}
	st.NewbieStage++
	st.NewbieStep = 0
	st.NewbieCount = 0
	st.NewbieKillMask = 0 // 每环 count 重新开始，上一环的击杀位图一并清（M017 复用）
	st.NewbieQuizWrong = 0
	if st.NewbieStage > 17 {
		st.NewbieStage = 18
		log.Printf("newbie: uid=%d 序章全部完成，等级=%d", st.UID, st.Level)
		// 序章→主线衔接：达到 10 级后自动检查 QuestEngine 主线链，
		// 满足解锁条件则直接激活第一个节点（jq_newM015 及之后的节点），
		// 玩家无需再手动找 NPC 接。后续若有多个 10 级起步节点，
		// 以 IsQuestUnlocked 的结果取链头（prev="" 的那个）。
		QuestAutoAcceptAfterNewbie(m.Server, sess, st)
	} else {
		// 用户口径（2026-12-11）：收服灵宠（M005）开始前把角色提升到 6 级。
		if st.NewbieStage == 5 {
			m.newbieForceLevel(sess, st, 6)
		}
		m.newbieSendTask(sess, st, true)
	}
	m.newbieSyncSpawn(sess, st)
	sess.newbieSpawnConfirm = false // 推送可能撞过场，待移动上报确认
	newbieSave(m.Server, st)
}

// newbieQuizAsk 发当前题（NewbieCount = 1..3）。
func (m *NewbieService) newbieQuizAsk(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	idx := st.NewbieCount
	if idx < 1 || int(idx) > len(newbieQuizBank) {
		return
	}
	q := newbieQuizBank[idx-1]
	opts := make([]MenuOption, 0, len(q.Opts))
	acts := make([]MenuAction, 0, len(q.Opts))
	for i, o := range q.Opts {
		opts = append(opts, MenuOption{Type: "text", Text: o, State: 0})
		acts = append(acts, MenuAction{Kind: "newbie_quiz", Args: []interface{}{int32(i + 1)}})
	}
	menu := NPCMenu{NPCID: newbieQuizNPCID, Name: "宋异人", Title: q.Q, Options: opts, Actions: acts}
	menuMu.Lock()
	menuTable[newbieQuizNPCID] = menu
	menuMu.Unlock()
	m.sendPacket(sess, BuildMenu(newbieQuizNPCID, "宋异人", q.Q, opts, 32029))
}

// NewbieQuizAnswer 处理答题选项：答对 Count++ 并出下一题，满题推进 M013。
func (m *NewbieService) NewbieQuizAnswer(sess *session, choice int32) {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	if st.NewbieStage != 13 {
		return
	}
	_, step, ok := NewbieCurrentStep(st)
	if !ok || step.Quiz <= 0 {
		return
	}
	idx := st.NewbieCount
	if idx < 1 || int(idx) > len(newbieQuizBank) {
		return
	}
	if choice != newbieQuizBank[idx-1].Answer {
		st.NewbieQuizWrong++
		if st.NewbieQuizWrong > 5 {
			// 原版规则：答对 10 道、最多错 5 道；超过就重头再来。
			m.sendPacket(sess, BuildNPCTalk(32029, "宋异人", "", "错得太多了，我们从头再来一遍吧。"))
			st.NewbieCount = 1
			st.NewbieQuizWrong = 0
			m.newbieQuizAsk(sess, st)
			newbieSave(m.Server, st)
			return
		}
		m.sendPacket(sess, BuildNPCTalk(32029, "宋异人", "", "答错了，再想想。"))
		m.newbieQuizAsk(sess, st)
		return
	}
	st.NewbieCount++
	if st.NewbieCount > int32(len(newbieQuizBank)) {
		m.newbieAdvance(sess, st)
		return
	}
	m.newbieQuizAsk(sess, st)
	newbieSave(m.Server, st)
}

// sendNewbieDialog 把当前步骤的对白按"每条一页 + 说话人标注"下发。
// 每页独立 icon/char_name（NPCTalkPage），玩家台词用玩家名+玩家头像，
// 客户端 talk_panel.add_message 逐条渲染，对话因此在 NPC/玩家间切换
// （此前把全部台词合并单页，对话框一坨显示，用户实测反馈 2026-12-10）。
func (m *NewbieService) sendNewbieDialog(sess *session, npcName string, ids []int, playerName string, npcScene int32) {
	st := sess.actor.State
	// 步骤 NPC 头像优先级：动态 NPC 配置 icon（柏鉴之魂=32027，与 story 过场一致）→
	// 静态 NPC 表 icon（M002 目标「轩辕」不在 spawn 表，用静态轩辕模型）→ 兜底 32027。
	icon := int32(32027)
	if found := questcfg.NewbieSpawnIconByName(npcName); found != 0 {
		icon = found
	} else if d, err := LoadNPCData(); err == nil {
		if n, ok := d.NPCByNameAndScene(npcName, npcScene); ok && n.Icon != 0 {
			icon = n.Icon
		}
	}
	pages := make([]NPCTalkPage, 0, len(ids))
	for _, id := range ids {
		if pg, ok := newbieDialogPage(id, npcName, icon, npcScene, playerName, st.Icon); ok {
			pages = append(pages, pg)
		}
	}
	if len(pages) == 0 {
		return
	}
	m.sendPacket(sess, BuildNPCTalkPages(pages))
}

// NewbieTalk 处理点击序章目标 NPC：播全量对白并推进。
// 返回 false 表示这个 NPC 不是当前步骤目标（走普通对话）。
func (m *NewbieService) NewbieTalk(sess *session, npcName string) bool {
	if m.Server == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
		return false
	}
	st := sess.actor.State
	_, step, ok := NewbieCurrentStep(st)
	if !ok || step.Kind != "talk" || step.NPC != npcName {
		return false
	}
	log.Printf("newbie: uid=%d 序章对话命中 NPC=%s stage=%d step=%d quiz=%d count=%d",
		st.UID, npcName, st.NewbieStage, st.NewbieStep, step.Quiz, st.NewbieCount)
	// M013 答题：对白已播过（Count>=1）就直接重发当前题，不重播 12 句。
	if step.Quiz > 0 && st.NewbieCount >= 1 {
		m.newbieQuizAsk(sess, st)
		return true
	}
	m.sendNewbieDialog(sess, npcName, step.Dialog, st.Name, step.Scene)
	// M013：对白播完先进入答题，答满 step.Quiz 题才推进。
	if step.Quiz > 0 {
		st.NewbieCount = 1
		st.NewbieQuizWrong = 0
		m.newbieQuizAsk(sess, st)
		newbieSave(m.Server, st)
		return true
	}
	nextScene, nextX, nextY := step.NextScene, step.NextX, step.NextY
	m.newbieAdvance(sess, st)
	if nextScene != 0 {
		// 对话后传送（银月带下山 / 小猫带路）：放在推进之后，
		// 场景重建完成时 NewbieOnSceneEntered 会重发当前环追踪。
		if !m.Login().ReenterSceneFor(st.UID, nextScene, nextX, nextY) {
			log.Printf("newbie: uid=%d 对话后传送失败 scene=%d", st.UID, nextScene)
		}
	}
	return true
}

// NewbieOnMove 在移动落点后判定 travel 步骤是否到达。
// 另负责序章动态 NPC 的补推确认：跨环推进时推的蛇可能撞上客户端过场
// （战斗回城收场演绎）被丢弃——能发移动上报说明客户端已恢复游戏状态，
// 此时幂等补推一次（spawnScene 先删后推，重复 AddNPC 同 id 刷新无害）。
func (m *NewbieService) NewbieOnMove(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil {
		return
	}
	if !sess.newbieSpawnConfirm && newbieActive(st) {
		for _, n := range questcfg.NewbieSpawnForStep(st.NewbieStage, st.NewbieStep) {
			if n.Scene == st.SceneID {
				log.Printf("newbie: uid=%d 移动补推动态 NPC stage=%d step=%d scene=%d",
					st.UID, st.NewbieStage, st.NewbieStep, st.SceneID)
				m.newbieSpawnScene(sess, st)
				break
			}
		}
		sess.newbieSpawnConfirm = true
	}
	// 暗雷步骤（M010 忍怒捡石）：在暗雷区走动累计步数，达到阈值主动遇敌开战。
	m.newbieAmbushOnMove(st, sess)
	_, step, ok := NewbieCurrentStep(st)
	if !ok || step.Kind != "travel" {
		return
	}
	if step.Scene != 0 && st.SceneID != step.Scene {
		return
	}
	if absI32(st.PosX-step.X) > 5 || absI32(st.PosY-step.Y) > 5 {
		return
	}
	// 对话发送人取步骤 NPC（M015 travel 的「快走…前面有个驿馆」是哪吒说的）；
	// 未配置时沿用旧兜底「汉文」（M005 travel 用汉文）。
	who := step.NPC
	if who == "" {
		who = "汉文"
	}
	m.sendNewbieDialog(sess, who, step.Dialog, st.Name, step.Scene)
	m.newbieAdvance(sess, st)
}

// newbieAmbushOnMove 在移动落点后判定暗雷遇敌；命中则服务端主动开战。
func (m *NewbieService) newbieAmbushOnMove(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil || !newbieActive(st) {
		return
	}
	step := newbieAmbushStep(st)
	if step == nil {
		return
	}
	if step.Scene != 0 && st.SceneID != step.Scene {
		return
	}
	if !newbieAmbushAccumulate(st, step) {
		return
	}
	// 已在战斗中（上一场尚未收场 / 重登窗口）：累计已在上面清零，等下次走够。
	if m.IsInBattle(st.UID) {
		return
	}
	m.newbieStartAmbushFight(sess, st, step)
}

// newbieStartAmbushFight 发起一场暗雷战斗（不点 NPC，服务端主动开战）。
// 敌人按步骤配置生成 newbieAmbushEnemyCount 只同种怪（M010 石精），结算走
// NewbieOnFightEnd 的 count 分支，每场按 step.FightKillCount 计入进度。
func (m *NewbieService) newbieStartAmbushFight(sess *session, st *PlayerState, step *questcfg.NewbieStepCfg) {
	if m.Server == nil || sess == nil || st == nil || step == nil {
		return
	}
	if m.IsInBattle(st.UID) {
		return
	}
	hp := step.FightHP
	if hp <= 0 {
		hp = 120
	}
	name := step.FightName
	if name == "" {
		name = "石精"
	}
	shape := step.FightShape
	if shape <= 0 {
		shape = 32044
	}
	enemies := make([]*FightEnemy, 0, newbieAmbushEnemyCount)
	for i := 0; i < newbieAmbushEnemyCount; i++ {
		enemies = append(enemies, &FightEnemy{
			ID: fightEnemyBase + int32(i), Name: name, Shape: shape,
			HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2,
			Order: newbieAmbushEnemyOrders[i],
			// Attack>0 时覆盖引擎默认 fightEnemyATK=500：6 级角色 1200 血，
			// 5 只石精按默认攻击力一回合就灭队（配置层 M010 给 30）。
			Attack: step.FightAttack,
		})
	}
	// 开战前固定坐标基准：收场回场景时客户端会回发坐标，不能把那一次
	// 「瞬移回原地」的位移算进下一场。
	st.NewbieAmbushAcc = 0
	st.NewbieAmbushX, st.NewbieAmbushY = st.PosX, st.PosY
	m.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies,
		FightOpts{Mode: FightModeNewbie, Step: st.NewbieStage})
	log.Printf("newbie: uid=%d 暗雷遇敌 stage=%d step=%d pos=(%d,%d) 敌人=%s×%d hp=%d shape=%d",
		st.UID, st.NewbieStage, st.NewbieStep, st.PosX, st.PosY, name, newbieAmbushEnemyCount, hp, shape)
}

// NewbieOnSceneEntered 在场景重建完成后重发当前环追踪并同步动态 NPC。
func (m *NewbieService) NewbieOnSceneEntered(st *PlayerState, sess *session) {
	if m.Server == nil || st == nil || sess == nil || !newbieActive(st) {
		return
	}
	m.newbieSendTask(sess, st, false)
	m.newbieSpawnScene(sess, st)
	sess.newbieSpawnConfirm = true // 进场景推蛇与场景重建帧同步，必达
	// 车夫/姜子牙的传送落点可能正好在 travel 目标上；进场景后补一次到达判定。
	m.NewbieOnMove(st, sess)
}

// NewbieOnFightEnd 战斗结算钩子：胜利推进 fight/count 步骤。
// slot>0 表示这场战斗的敌人来自序章动态 NPC 实体 base+slot（抓蛇环）：
// 胜利后把它记进 NewbieKillMask，重生成时不再刷出。
func (m *NewbieService) NewbieOnFightEnd(st *PlayerState, sess *session, win bool, slot int32) {
	if m.Server == nil || st == nil || sess == nil || !newbieActive(st) {
		return
	}
	_, step, ok := NewbieCurrentStep(st)
	if !ok {
		return
	}
	if !win {
		// 剧情战失败也推进（M012 御官战）：醒来在宋异人家。
		if step.FightLoseAdvance {
			m.newbieAdvance(sess, st)
			go m.Login().ReenterSceneFor(st.UID, 1001, 89, 28)
		}
		return
	}
	switch step.Kind {
	case "fight":
		// 用户口径（2026-12-11）：收服灵宠战斗胜利 → 随机刺灵/小狐狸精入包。
		if step.FightName == "小灵宠" {
			m.grantNewbieFightSummon(sess, st)
		}
		m.newbieGrantFightExp(sess, step)
		m.newbieAdvance(sess, st)
	case "count":
		// FightKillCount：一场战斗胜利计入的进度数（M010 暗雷每场 5 只石精
		// → +5，10 颗玉石两场完成）；未配置时按一场 +1（抓蛇环等旧步骤）。
		add := step.FightKillCount
		if add <= 0 {
			add = 1
		}
		st.NewbieCount += add
		if slot > 0 {
			st.NewbieKillMask |= 1 << (slot - 1)
		}
		m.newbieGrantFightExp(sess, step)
		// 暗雷战斗结束：坐标基准对齐当前位置、累计清零——收场回场景的坐标
		// 回执不能算成下一场的前进距离（否则会原地连开第二场）。
		st.NewbieAmbushAcc = 0
		st.NewbieAmbushX, st.NewbieAmbushY = st.PosX, st.PosY
		if st.NewbieCount >= step.Count {
			m.newbieAdvance(sess, st)
			return
		}
		m.newbieSendTask(sess, st, false)
		// 同步动态 NPC：被这条打死的蛇（slot 位图）不再刷出。
		m.newbieSyncSpawn(sess, st)
		newbieSave(m.Server, st)
	}
}

// grantNewbieFightSummon 发放序章收服的灵兽（M005 战斗胜利）：
// 按收服时随机选定的 typeid 建实例入包（NewSummonInstance 自带资质随机/
// 属性成长），推 406 灵兽面板（客户端立刻看到新宠）+ 系统提示。
func (m *NewbieService) grantNewbieFightSummon(sess *session, st *PlayerState) {
	tid := st.NewbieFightSummon
	if tid == 0 {
		return
	}
	// 实例 id 分配与 handlers.nextSummonID 同款：现有最大 id + 1。
	var maxID uint32
	for _, su := range st.Summons {
		if su.SummonID > maxID {
			maxID = su.SummonID
		}
	}
	sum := NewSummonInstance(maxID+1, tid)
	sum.Pos = int32(len(st.Summons) + 1)
	st.Summons = append(st.Summons, sum)

	name := summonpkg.SummonProp(tid).Name
	// 406 rpc_client_summon_info：客户端灵兽面板立刻新增这一行
	//（组帧模式抄 summon_growth.go notifySummonExp）。
	if sess.actor != nil && sess.actor.Rpc != nil {
		if fi := sess.actor.Rpc.ByName("rpc_client_summon_info"); fi != nil {
			pak, err := proto.PackCall(sess.actor.Rpc, fi.ID, BuildSummonInfoValuesWith(st, &sum))
			if err != nil {
				log.Printf("newbie: uid=%d 组 summon_info 失败: %v", st.UID, err)
			} else {
				m.sendPacket(sess, pak.Bytes())
			}
		}
	}
	if m.SystemTip != nil && sess.actor != nil {
		m.SystemTip(sess.actor, fmt.Sprintf("收服成功！获得灵兽「%s」，可在灵兽面板查看。", name))
	}
	log.Printf("newbie: uid=%d 收服灵兽 typeid=%d name=%s summid=%d", st.UID, tid, name, sum.SummonID)
}

// newbieForceLevel 直接把角色等级提到 target（M005 收服灵宠前用）。
// 走 growLevelAttrs + Normalize 完整成长链路，再补推 290 面板 + 495 属性帧
// （与 GrantExp 升级帧同口径），并发系统提示。
func (m *NewbieService) newbieForceLevel(sess *session, st *PlayerState, target uint32) {
	if st == nil || st.Level >= target {
		return
	}
	st.Level = target
	st.Exp = 0
	st.ExpNext = ExpNextForLevel(st.Level)
	growLevelAttrs(st)
	EnsureCombatBaseCrit(st)
	st.Normalize()
	m.sendPacket(sess, BuildPlayerDetail(int32(st.UID), st.Icon, PlayerDetailVersion, int32(st.Level),
		st.Name, st.Title, st.Faction, st.School, int32(st.JIngjie)))
	m.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
	if m.SystemTip != nil && sess.actor != nil {
		m.SystemTip(sess.actor, fmt.Sprintf("等级提升至 %d 级，去收服属于你的灵宠吧！", target))
	}
	log.Printf("newbie: uid=%d 等级提升至 %d（收服灵宠前）", st.UID, target)
}

// newbieGrantFightExp 发放序章战斗经验（步骤配置 fight_exp；0 = 不发）。
// 放在战斗胜利结算里：fight 步骤整场一次，count 步骤每胜一场一次（M010 暗雷
// 两场各 2000）。没有它，6 级角色走完序章只有 19400 任务经验，到不了 10 级
// （6→10 需 23400），序章结束时接不了西岐师门主线。
func (m *NewbieService) newbieGrantFightExp(sess *session, step *questcfg.NewbieStepCfg) {
	if m.Server == nil || sess == nil || step == nil || step.FightExp == 0 {
		return
	}
	GrantExp(sess, step.FightExp)
	log.Printf("newbie: uid=%d 序章战斗经验 +%d", sess.actor.State.UID, step.FightExp)
}

// newbieStartFight 开一场序章战斗（抓宝宝 / 抓蛇）。
// slot>0：敌人来自动态 NPC 实体 base+slot（抓蛇环）——结算按它记账击杀位图。
func (m *NewbieService) newbieStartFight(sess *session, st *PlayerState, step *questcfg.NewbieStepCfg, slot int32) {
	if m.Server == nil || sess == nil || st == nil || step == nil {
		return
	}
	if m.IsInBattle(st.UID) {
		return
	}
	hp := step.FightHP
	if hp <= 0 {
		hp = 100
	}
	name := step.FightName
	if name == "" {
		name = "小蛇"
	}
	shape := step.FightShape
	if shape <= 0 {
		shape = 24001
	}
	// 用户口径（2026-12-11）：收服灵宠的战斗形象随机为刺灵/小狐狸精
	// （与场景 NPC 形象、胜利发放同一 typeid，见 newbieFightSummonTypeID）。
	if name == "小灵宠" {
		if tid := newbieFightSummonTypeID(st); tid > 0 {
			if p := summonpkg.SummonProp(tid); p.Name != "" {
				name = p.Name
			}
			if r := summonpkg.SummonResid(tid); r > 0 {
				shape = int32(r)
			}
		}
	}
	enemies := []*FightEnemy{{
		ID: 330001, Name: name, Shape: shape,
		HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2, Order: 13,
	}}
	m.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies,
		FightOpts{Mode: FightModeNewbie, Step: st.NewbieStage, NewbieSlot: slot})
	log.Printf("newbie: uid=%d 开序章战斗 stage=%d step=%d enemy=%s hp=%d shape=%d slot=%d",
		st.UID, st.NewbieStage, st.NewbieStep, name, hp, shape, slot)
}

// newbieRemoveSpawned 删除所有序章动态 NPC 实体（没生成的客户端会忽略）。
func (m *NewbieService) newbieRemoveSpawned(sess *session) {
	if m.Server == nil || sess == nil {
		return
	}
	for i := int32(0); i < 24; i++ {
		m.sendPacket(sess, buildSceneDelCharPacket(uint32(newbieNPCEntityBase+i)))
	}
}

// newbieSpawnScene 按当前环/步骤生成动态 NPC。
func (m *NewbieService) newbieSpawnScene(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil || !newbieActive(st) {
		return
	}
	m.newbieRemoveSpawned(sess)
	list := questcfg.NewbieSpawnForStep(st.NewbieStage, st.NewbieStep)
	if len(list) == 0 {
		return
	}
	// 自愈脏状态：count 环的不变式是"击杀位图置位数 ≤ NewbieCount"。
	// Count=0（刚进环）时位图必为 0；非 0 说明被旧版重置漏清过（2026-12-11
	// 事故：重置清了 Count 没清 KillMask，3 条蛇全被"已击杀"过滤不刷出）。
	if st.NewbieCount == 0 && st.NewbieKillMask != 0 {
		log.Printf("newbie: uid=%d 自愈清零击杀位图 %d→0（count=0 的脏状态）", st.UID, st.NewbieKillMask)
		st.NewbieKillMask = 0
	}
	idx := int32(1)
	pushed := 0
	for _, n := range list {
		if n.Scene != st.SceneID {
			continue
		}
		// 击杀位图：该玩家已打死的蛇（slot 编号）不再刷出（重登/重进场景复验）。
		if n.Slot > 0 && st.NewbieKillMask&(1<<(n.Slot-1)) != 0 {
			continue
		}
		var id int32
		if n.Slot > 0 {
			id = newbieNPCEntityBase + n.Slot
		} else {
			id = newbieNPCEntityBase + idx
			idx++
		}
		// 收服灵宠（M005）：NPC 显示名与形象用本次随机选定的灵兽。
		// "动手"按钮判定仍用配置名（小灵宠）匹配 FightName——开战时
		// newbieStartFight 会做同样的形象替换，两处一致。
		name, icon := n.Name, n.Icon
		if n.Name == "小灵宠" {
			if tid := newbieFightSummonTypeID(st); tid > 0 {
				if p := summonpkg.SummonProp(tid); p.Name != "" {
					name = p.Name
				}
				if r := summonpkg.SummonResid(tid); r > 0 {
					icon = int32(r)
				}
			}
		}
		m.sendPacket(sess, BuildPlayerDetail(id, icon, PlayerDetailVersion, 1, name, "", "", 1, 1))
		m.sendPacket(sess, BuildAddNPC(id, icon, name, n.X, n.Y, "", NpcDirFor(sess, n.X, n.Y)))
		m.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
		m.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
		menu := NPCMenu{NPCID: id, Name: name, Icon: icon}
		label, kind := "交谈", "newbie_talk"
		if step := newbieFightStep(st); step != nil && n.Name == step.FightName {
			label, kind = "动手", "newbie_fight"
		}
		menu.Options = []MenuOption{{Type: "text", Text: label, State: 0}, {Type: "text", Text: "离开", State: 0}}
		menu.Actions = []MenuAction{{Kind: kind}, {Kind: "nothing"}}
		menuMu.Lock()
		menuTable[id] = menu
		menuMu.Unlock()
		pushed++
	}
	if pushed > 0 {
		log.Printf("newbie: uid=%d 推动态 NPC stage=%d step=%d scene=%d 共 %d 条",
			st.UID, st.NewbieStage, st.NewbieStep, st.SceneID, pushed)
	}
}

// newbieSyncSpawn 在推进/切步骤后同步动态 NPC（先删旧，再按新步骤生成）。
func (m *NewbieService) newbieSyncSpawn(sess *session, st *PlayerState) {
	if m.Server == nil || sess == nil || st == nil {
		return
	}
	m.newbieSpawnScene(sess, st)
}
