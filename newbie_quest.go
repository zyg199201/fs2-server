package fs2server

// newbie_quest.go —— 序章任务链状态机（P1：M001–M006）。
//
// 设计文档：docs/superpowers/specs/2026-12-10-序章任务链-design.md
//
// 推进方式：
//   登录 → NewbieStage==0 且等级<=10：自动送到安阳，接 M001
//   点目标 NPC（newbie_talk）→ 播全量对白 → 推进步骤/环
//   步骤要求战斗 → 开一场 FightModeNewbie 战斗，胜利推进
//   步骤要求到达 → 移动落点判定距离
//   每环完成：470/469 + 任务经验 + 下一环 467/482

import (
	"fmt"
	"log"
	"math/rand"

	"fs2server/proto"
)

// NormalizeNewbie 夹紧序章状态。
func NormalizeNewbie(st *PlayerState) {
	if st == nil {
		return
	}
	if st.NewbieStage < 0 {
		st.NewbieStage = 0
	}
	if st.NewbieStage > 18 {
		st.NewbieStage = 18
	}
	if st.NewbieStep < 0 {
		st.NewbieStep = 0
	}
	if st.NewbieCount < 0 {
		st.NewbieCount = 0
	}
	if st.NewbieAmbushAcc < 0 {
		st.NewbieAmbushAcc = 0
	}
	if st.NewbieStage == 0 || st.NewbieStage >= 18 {
		st.NewbieStep = 0
		st.NewbieCount = 0
		st.NewbieAmbushAcc = 0
		st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
	}
}

// newbiePrepareLogin 在 sendEnterGame 发 28 之前调用：
// 1 级号首次登录自动送到安阳并接 M001。
// 返回 true 表示**本次调用触发了首次序章激活**（caller 可据此弹接任务对话框）。
func (s *Server) newbiePrepareLogin(st *PlayerState) bool {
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

// NewbieCurrentStep 返回当前环/步骤；不在序章中返回 false。
func NewbieCurrentStep(st *PlayerState) (*NewbieStageCfg, *NewbieStepCfg, bool) {
	if st == nil || st.NewbieStage < 1 || st.NewbieStage > 17 {
		return nil, nil, false
	}
	cfg := NewbieStageCfgByNo(st.NewbieStage)
	if cfg == nil || st.NewbieStep < 0 || int(st.NewbieStep) >= len(cfg.Steps) {
		return nil, nil, false
	}
	return cfg, &cfg.Steps[st.NewbieStep], true
}

// newbieActive 判断玩家是否还在序章链里。
func newbieActive(st *PlayerState) bool {
	return st != nil && st.NewbieStage >= 1 && st.NewbieStage <= 17
}

// newbieFirstNpcName 返回当前序章任务第一环第一步的 NPC 名字（用于首次登录弹窗）。
// 找不到返回 "追踪目标" 兜底。
func newbieFirstNpcName(st *PlayerState) string {
	if st == nil {
		return "追踪目标"
	}
	cfg := NewbieStageCfgByNo(1)
	if cfg == nil {
		return "追踪目标"
	}
	for _, step := range cfg.Steps {
		if step.NPC != "" {
			return step.NPC
		}
	}
	return "追踪目标"
}

// newbieFirstNpcScene 返回当前序章任务第一环第一步 NPC 所在场景（用于查 icon）。
func newbieFirstNpcScene(st *PlayerState) int32 {
	if st == nil {
		return 1001
	}
	cfg := NewbieStageCfgByNo(1)
	if cfg == nil {
		return 1001
	}
	for _, step := range cfg.Steps {
		if step.NPC != "" {
			return step.Scene
		}
	}
	return 1001
}

// newbieStepActionText 生成"当前这一步要做什么"的描述。
//
// 配置里的 hint 描述的是任务整体目标（如"去打造一身工服""把蛇交给收蛇官"），
// 直接拿来当当前步骤提示会误导玩家去找最终的 NPC，而实际当前 step 是
// talk 前一个 NPC（颜母/朝廷钦官）。2026-12-11 用户反馈即此问题。
func newbieStepActionText(step *NewbieStepCfg, task *NewbieTask) string {
	if task == nil {
		return ""
	}
	if step == nil {
		return task.Name
	}
	switch step.Kind {
	case "talk":
		if step.NPC != "" {
			return "与" + step.NPC + "交谈"
		}
	case "fight":
		if step.NPC != "" {
			return "击败" + step.NPC
		}
	}
	if step.Hint != "" {
		return step.Hint
	}
	return task.Name
}

// newbieSendTask 发当前环的完整任务三连：471(MissionInfo) + 467(AddMission) + 482(TrackDesc)。
// 顺序必须是 471→467→482——客户端 HUD 追踪条需要 471 里的任务详情才能渲染。
func (s *Server) newbieSendTask(sess *session, st *PlayerState, add bool) {
	if s == nil || sess == nil || st == nil {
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
	s.sendPacket(sess, BuildMissionInfo(task.ID, task.Name, "【一章一回】商纣无道民生怨", task.Bg,
		[][2]interface{}{{0, missionDesc}}))
	if add {
		s.sendPacket(sess, BuildAddMission(task.ID, 0))
	}
	s.sendPacket(sess, BuildTrackDesc(task.ID, 0, desc, lines, []TrackTarget{target}))
}

// newbieSave 落盘（测试环境 Cfg 为空时跳过）。
func newbieSave(s *Server, st *PlayerState) {
	if s == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" || st == nil {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("newbie: uid=%d 落盘失败: %v", st.UID, err)
	}
}

// newbieAdvance 完成当前步骤；跨环时发 470/469 + 经验 + 下一环。
func (s *Server) newbieAdvance(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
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
		s.newbieSendTask(sess, st, false)
		s.newbieSyncSpawn(sess, st)
		sess.newbieSpawnConfirm = false // 推送可能撞过场，待移动上报确认
		newbieSave(s, st)
		return
	}
	// 本环完成
	task := NewbieTaskByNo(st.NewbieStage)
	if task != nil {
		s.sendPacket(sess, BuildFinishMission(task.ID))
		s.sendPacket(sess, BuildDelMission(task.ID, 1))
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
		QuestAutoAcceptAfterNewbie(s, sess, st)
	} else {
		// 用户口径（2026-12-11）：收服灵宠（M005）开始前把角色提升到 6 级。
		if st.NewbieStage == 5 {
			s.newbieForceLevel(sess, st, 6)
		}
		s.newbieSendTask(sess, st, true)
	}
	s.newbieSyncSpawn(sess, st)
	sess.newbieSpawnConfirm = false // 推送可能撞过场，待移动上报确认
	newbieSave(s, st)
}

// newbieQuizNPCID 是 M013 答题菜单的临时 npc id（避开普通实体）。
const newbieQuizNPCID int32 = 319999

// newbieQuizBank 是宋异人教诲的三道题；Answer 为 1-based 选项下标。
var newbieQuizBank = []struct {
	Q      string
	Opts   []string
	Answer int32
}{
	{"轩辕古剑的主人是谁？", []string{"炎帝", "黄帝", "蚩尤", "大禹"}, 2},
	{"商朝如今的君主是谁？", []string{"周文王", "周武王", "商纣王", "成汤"}, 3},
	{"文王被关在哪里？", []string{"朝歌监牢", "西岐", "安阳", "轩辕坟"}, 1},
	{"闻太师北伐多年，征讨的是哪里？", []string{"东海", "西岐", "朝歌", "北海"}, 4},
	{"姜子牙后来辅佐哪位君主伐纣？", []string{"周文王", "周武王", "商纣王", "东伯侯"}, 2},
	{"以下哪个不属于封神世界的灵兽种族？", []string{"仙灵", "精怪", "龙族", "异物"}, 3},
	{"安阳附近逼村民抓蛇、克扣解药的是谁？", []string{"收蛇官", "羽然", "宋异人", "柏鉴"}, 1},
	{"宋异人和姜子牙是什么关系？", []string{"师徒", "父子", "仇人", "结拜兄弟"}, 4},
	{"商朝背后扶持它的是哪个教派？", []string{"阐教", "截教", "人教", "佛教"}, 2},
	{"各大门派齐聚哪里，准备助周伐纣？", []string{"西岐", "朝歌", "安阳", "轩辕坟"}, 1},
}

// newbieQuizAsk 发当前题（NewbieCount = 1..3）。
func (s *Server) newbieQuizAsk(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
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
	s.sendPacket(sess, BuildMenu(newbieQuizNPCID, "宋异人", q.Q, opts, 32029))
}

// NewbieQuizAnswer 处理答题选项：答对 Count++ 并出下一题，满题推进 M013。
func (s *Server) NewbieQuizAnswer(sess *session, choice int32) {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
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
			s.sendPacket(sess, BuildNPCTalk(32029, "宋异人", "", "错得太多了，我们从头再来一遍吧。"))
			st.NewbieCount = 1
			st.NewbieQuizWrong = 0
			s.newbieQuizAsk(sess, st)
			newbieSave(s, st)
			return
		}
		s.sendPacket(sess, BuildNPCTalk(32029, "宋异人", "", "答错了，再想想。"))
		s.newbieQuizAsk(sess, st)
		return
	}
	st.NewbieCount++
	if st.NewbieCount > int32(len(newbieQuizBank)) {
		s.newbieAdvance(sess, st)
		return
	}
	s.newbieQuizAsk(sess, st)
	newbieSave(s, st)
}

// sendNewbieDialog 把当前步骤的对白按"每条一页 + 说话人标注"下发。
// 每页独立 icon/char_name（NPCTalkPage），玩家台词用玩家名+玩家头像，
// 客户端 talk_panel.add_message 逐条渲染，对话因此在 NPC/玩家间切换
//（此前把全部台词合并单页，对话框一坨显示，用户实测反馈 2026-12-10）。
func (s *Server) sendNewbieDialog(sess *session, npcName string, ids []int, playerName string, npcScene int32) {
	st := sess.actor.State
	// 步骤 NPC 头像优先级：动态 NPC 配置 icon（柏鉴之魂=32027，与 story 过场一致）→
	// 静态 NPC 表 icon（M002 目标「轩辕」不在 spawn 表，用静态轩辕模型）→ 兜底 32027。
	icon := int32(32027)
	if found := newbieSpawnIconByName(npcName); found != 0 {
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
	s.sendPacket(sess, BuildNPCTalkPages(pages))
}

// NewbieTalk 处理点击序章目标 NPC：播全量对白并推进。
// 返回 false 表示这个 NPC 不是当前步骤目标（走普通对话）。
func (s *Server) NewbieTalk(sess *session, npcName string) bool {
	if s == nil || sess == nil || sess.actor == nil || sess.actor.State == nil {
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
		s.newbieQuizAsk(sess, st)
		return true
	}
	s.sendNewbieDialog(sess, npcName, step.Dialog, st.Name, step.Scene)
	// M013：对白播完先进入答题，答满 step.Quiz 题才推进。
	if step.Quiz > 0 {
		st.NewbieCount = 1
		st.NewbieQuizWrong = 0
		s.newbieQuizAsk(sess, st)
		newbieSave(s, st)
		return true
	}
	nextScene, nextX, nextY := step.NextScene, step.NextX, step.NextY
	s.newbieAdvance(sess, st)
	if nextScene != 0 {
		// 对话后传送（银月带下山 / 小猫带路）：放在推进之后，
		// 场景重建完成时 NewbieOnSceneEntered 会重发当前环追踪。
		if !s.ReenterSceneFor(st.UID, nextScene, nextX, nextY) {
			log.Printf("newbie: uid=%d 对话后传送失败 scene=%d", st.UID, nextScene)
		}
	}
	return true
}

// NewbieOnMove 在移动落点后判定 travel 步骤是否到达。
// 另负责序章动态 NPC 的补推确认：跨环推进时推的蛇可能撞上客户端过场
// （战斗回城收场演绎）被丢弃——能发移动上报说明客户端已恢复游戏状态，
// 此时幂等补推一次（spawnScene 先删后推，重复 AddNPC 同 id 刷新无害）。
func (s *Server) NewbieOnMove(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil {
		return
	}
	if !sess.newbieSpawnConfirm && newbieActive(st) {
		for _, n := range newbieSpawnForStep(st.NewbieStage, st.NewbieStep) {
			if n.Scene == st.SceneID {
				log.Printf("newbie: uid=%d 移动补推动态 NPC stage=%d step=%d scene=%d",
					st.UID, st.NewbieStage, st.NewbieStep, st.SceneID)
				s.newbieSpawnScene(sess, st)
				break
			}
		}
		sess.newbieSpawnConfirm = true
	}
	// 暗雷步骤（M010 忍怒捡石）：在暗雷区走动累计步数，达到阈值主动遇敌开战。
	s.newbieAmbushOnMove(st, sess)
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
	s.sendNewbieDialog(sess, who, step.Dialog, st.Name, step.Scene)
	s.newbieAdvance(sess, st)
}

// newbieAmbushStep 返回当前步骤的暗雷配置；不是暗雷步骤返回 nil。
func newbieAmbushStep(st *PlayerState) *NewbieStepCfg {
	_, step, ok := NewbieCurrentStep(st)
	if !ok || step == nil || !step.Ambush {
		return nil
	}
	switch step.Kind {
	case "count", "fight":
		return step
	default:
		return nil
	}
}

// newbieInAmbushArea 判断玩家当前坐标是否在暗雷步骤的暗雷区内。
// 区域 = 场景 step.Scene 内、以 (step.X, step.Y) 为圆心、半径为
// newbieAmbushRadius 的切比雪夫圆（与杀劫阶段引擎 auto_fight_radius 同口径）。
func newbieInAmbushArea(st *PlayerState, step *NewbieStepCfg) bool {
	if st == nil || step == nil {
		return false
	}
	if step.Scene != 0 && st.SceneID != step.Scene {
		return false
	}
	r := newbieAmbushRadius(step)
	return absI32(st.PosX-step.X) <= r && absI32(st.PosY-step.Y) <= r
}

// newbieAmbushAccumulate 累计暗雷区内的走动格数，达到阈值返回 true（该遇敌了）。
//
// 只在区内累计：区外走动清零并刷新坐标基准，避免从远处一路攒步数、进区一步
// 就遇敌。单帧位移封顶 8 格：37 移动包按时间积分，卡顿后一次可能算十几格，
// 那不是真实走动。返回 true 时累计清零，调用方负责开战。
func newbieAmbushAccumulate(st *PlayerState, step *NewbieStepCfg) bool {
	if st == nil || step == nil {
		return false
	}
	if !newbieInAmbushArea(st, step) {
		// 坐标基准作废（置 0,0）：进区第一步只对齐、不把进区那一大跳算成走动。
		st.NewbieAmbushAcc = 0
		st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
		return false
	}
	// 坐标基准未初始化（刚进步骤/刚进区）：只对齐，不累计。
	if st.NewbieAmbushX == 0 && st.NewbieAmbushY == 0 {
		st.NewbieAmbushX, st.NewbieAmbushY = st.PosX, st.PosY
		return false
	}
	dx := absI32(st.PosX - st.NewbieAmbushX)
	dy := absI32(st.PosY - st.NewbieAmbushY)
	st.NewbieAmbushX, st.NewbieAmbushY = st.PosX, st.PosY
	d := dx
	if dy > d {
		d = dy
	}
	if d > 8 {
		d = 8
	}
	if d > 0 {
		st.NewbieAmbushAcc += d
	}
	if st.NewbieAmbushAcc < newbieAmbushStepLen(step) {
		return false
	}
	st.NewbieAmbushAcc = 0
	return true
}

// newbieAmbushOnMove 在移动落点后判定暗雷遇敌；命中则服务端主动开战。
func (s *Server) newbieAmbushOnMove(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil || !newbieActive(st) {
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
	if s.IsInBattle(st.UID) {
		return
	}
	s.newbieStartAmbushFight(sess, st, step)
}

// newbieAmbushEnemyCount 是一场暗雷战斗的敌人数量（M010：每场 5 只石精）。
const newbieAmbushEnemyCount = 5

// newbieAmbushEnemyOrders 是暗雷 5 只敌人的站位：与普通遇敌 5 敌阵容同口径
// （13 主位 + 8/18/12/14 四个侧位，客户端按 order 摆位）。
var newbieAmbushEnemyOrders = [newbieAmbushEnemyCount]int32{13, 8, 18, 12, 14}

// newbieStartAmbushFight 发起一场暗雷战斗（不点 NPC，服务端主动开战）。
// 敌人按步骤配置生成 newbieAmbushEnemyCount 只同种怪（M010 石精），结算走
// NewbieOnFightEnd 的 count 分支，每场按 step.FightKillCount 计入进度。
func (s *Server) newbieStartAmbushFight(sess *session, st *PlayerState, step *NewbieStepCfg) {
	if s == nil || sess == nil || st == nil || step == nil {
		return
	}
	if s.IsInBattle(st.UID) {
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
	s.StartPartyFight(sess, []int32{int32(st.UID)}, enemies,
		FightOpts{Mode: FightModeNewbie, Step: st.NewbieStage})
	log.Printf("newbie: uid=%d 暗雷遇敌 stage=%d step=%d pos=(%d,%d) 敌人=%s×%d hp=%d shape=%d",
		st.UID, st.NewbieStage, st.NewbieStep, st.PosX, st.PosY, name, newbieAmbushEnemyCount, hp, shape)
}

// NewbieOnSceneEntered 在场景重建完成后重发当前环追踪并同步动态 NPC。
func (s *Server) NewbieOnSceneEntered(st *PlayerState, sess *session) {
	if s == nil || st == nil || sess == nil || !newbieActive(st) {
		return
	}
	s.newbieSendTask(sess, st, false)
	s.newbieSpawnScene(sess, st)
	sess.newbieSpawnConfirm = true // 进场景推蛇与场景重建帧同步，必达
	// 车夫/姜子牙的传送落点可能正好在 travel 目标上；进场景后补一次到达判定。
	s.NewbieOnMove(st, sess)
}

// NewbieOnFightEnd 战斗结算钩子：胜利推进 fight/count 步骤。
// slot>0 表示这场战斗的敌人来自序章动态 NPC 实体 base+slot（抓蛇环）：
// 胜利后把它记进 NewbieKillMask，重生成时不再刷出。
func (s *Server) NewbieOnFightEnd(st *PlayerState, sess *session, win bool, slot int32) {
	if s == nil || st == nil || sess == nil || !newbieActive(st) {
		return
	}
	_, step, ok := NewbieCurrentStep(st)
	if !ok {
		return
	}
	if !win {
		// 剧情战失败也推进（M012 御官战）：醒来在宋异人家。
		if step.FightLoseAdvance {
			s.newbieAdvance(sess, st)
			go s.ReenterSceneFor(st.UID, 1001, 89, 28)
		}
		return
	}
	switch step.Kind {
	case "fight":
		// 用户口径（2026-12-11）：收服灵宠战斗胜利 → 随机刺灵/小狐狸精入包。
		if step.FightName == "小灵宠" {
			s.grantNewbieFightSummon(sess, st)
		}
		s.newbieGrantFightExp(sess, step)
		s.newbieAdvance(sess, st)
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
		s.newbieGrantFightExp(sess, step)
		// 暗雷战斗结束：坐标基准对齐当前位置、累计清零——收场回场景的坐标
		// 回执不能算成下一场的前进距离（否则会原地连开第二场）。
		st.NewbieAmbushAcc = 0
		st.NewbieAmbushX, st.NewbieAmbushY = st.PosX, st.PosY
		if st.NewbieCount >= step.Count {
			s.newbieAdvance(sess, st)
			return
		}
		s.newbieSendTask(sess, st, false)
		// 同步动态 NPC：被这条打死的蛇（slot 位图）不再刷出。
		s.newbieSyncSpawn(sess, st)
		newbieSave(s, st)
	}
}

// newbieFightSummonPool 序章收服灵宠的候选池（灵兽图鉴 typeid，1 境界贴合序章）：
// 刺灵 11011（形象 resid 22001）/ 小狐狸精 22011（resid 22003）。
var newbieFightSummonPool = []uint32{11011, 22011}

// newbieFightSummonTypeID 取（惰性随机）本次收服的灵兽 typeid。
// 进 M005 首次需要展示时掷一次并记进存档字段 NewbieFightSummon，此后
// NPC 形象、战斗形象、胜利发放三处共用同一 typeid——看到什么收什么。
func newbieFightSummonTypeID(st *PlayerState) uint32 {
	if st.NewbieFightSummon == 0 {
		st.NewbieFightSummon = newbieFightSummonPool[rand.Intn(len(newbieFightSummonPool))]
	}
	return st.NewbieFightSummon
}

// grantNewbieFightSummon 发放序章收服的灵兽（M005 战斗胜利）：
// 按收服时随机选定的 typeid 建实例入包（NewSummonInstance 自带资质随机/
// 属性成长），推 406 灵兽面板（客户端立刻看到新宠）+ 系统提示。
func (s *Server) grantNewbieFightSummon(sess *session, st *PlayerState) {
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

	name := SummonProp(tid).Name
	// 406 rpc_client_summon_info：客户端灵兽面板立刻新增这一行
	//（组帧模式抄 summon_growth.go notifySummonExp）。
	if sess.actor != nil && sess.actor.Rpc != nil {
		if fi := sess.actor.Rpc.ByName("rpc_client_summon_info"); fi != nil {
			pak, err := proto.PackCall(sess.actor.Rpc, fi.ID, BuildSummonInfoValuesWith(st, &sum))
			if err != nil {
				log.Printf("newbie: uid=%d 组 summon_info 失败: %v", st.UID, err)
			} else {
				s.sendPacket(sess, pak.Bytes())
			}
		}
	}
	if s.SystemTip != nil && sess.actor != nil {
		s.SystemTip(sess.actor, fmt.Sprintf("收服成功！获得灵兽「%s」，可在灵兽面板查看。", name))
	}
	log.Printf("newbie: uid=%d 收服灵兽 typeid=%d name=%s summid=%d", st.UID, tid, name, sum.SummonID)
}

// newbieForceLevel 直接把角色等级提到 target（M005 收服灵宠前用）。
// 走 growLevelAttrs + Normalize 完整成长链路，再补推 290 面板 + 495 属性帧
//（与 GrantExp 升级帧同口径），并发系统提示。
func (s *Server) newbieForceLevel(sess *session, st *PlayerState, target uint32) {
	if st == nil || st.Level >= target {
		return
	}
	st.Level = target
	st.Exp = 0
	st.ExpNext = ExpNextForLevel(st.Level)
	growLevelAttrs(st)
	st.Normalize()
	s.sendPacket(sess, BuildPlayerDetail(int32(st.UID), st.Icon, PlayerDetailVersion, int32(st.Level),
		st.Name, st.Title, st.Faction, st.School, int32(st.JIngjie)))
	s.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
	if s.SystemTip != nil && sess.actor != nil {
		s.SystemTip(sess.actor, fmt.Sprintf("等级提升至 %d 级，去收服属于你的灵宠吧！", target))
	}
	log.Printf("newbie: uid=%d 等级提升至 %d（收服灵宠前）", st.UID, target)
}

// newbieGrantFightExp 发放序章战斗经验（步骤配置 fight_exp；0 = 不发）。
// 放在战斗胜利结算里：fight 步骤整场一次，count 步骤每胜一场一次（M010 暗雷
// 两场各 2000）。没有它，6 级角色走完序章只有 19400 任务经验，到不了 10 级
//（6→10 需 23400），序章结束时接不了西岐师门主线。
func (s *Server) newbieGrantFightExp(sess *session, step *NewbieStepCfg) {
	if s == nil || sess == nil || step == nil || step.FightExp == 0 {
		return
	}
	GrantExp(sess, step.FightExp)
	log.Printf("newbie: uid=%d 序章战斗经验 +%d", sess.actor.State.UID, step.FightExp)
}

// newbieStartFight 开一场序章战斗（抓宝宝 / 抓蛇）。
// slot>0：敌人来自动态 NPC 实体 base+slot（抓蛇环）——结算按它记账击杀位图。
func (s *Server) newbieStartFight(sess *session, st *PlayerState, step *NewbieStepCfg, slot int32) {
	if s == nil || sess == nil || st == nil || step == nil {
		return
	}
	if s.IsInBattle(st.UID) {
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
			if p := SummonProp(tid); p.Name != "" {
				name = p.Name
			}
			if r := SummonResid(tid); r > 0 {
				shape = int32(r)
			}
		}
	}
	enemies := []*FightEnemy{{
		ID: 330001, Name: name, Shape: shape,
		HP: hp, MaxHP: hp, MP: hp / 2, MaxMP: hp / 2, Order: 13,
	}}
	s.StartPartyFight(sess, []int32{int32(st.UID)}, enemies,
		FightOpts{Mode: FightModeNewbie, Step: st.NewbieStage, NewbieSlot: slot})
	log.Printf("newbie: uid=%d 开序章战斗 stage=%d step=%d enemy=%s hp=%d shape=%d slot=%d",
		st.UID, st.NewbieStage, st.NewbieStep, name, hp, shape, slot)
}

// ---- 动态 NPC ----

const newbieNPCEntityBase int32 = 310000

// newbieRemoveSpawned 删除所有序章动态 NPC 实体（没生成的客户端会忽略）。
func (s *Server) newbieRemoveSpawned(sess *session) {
	if s == nil || sess == nil {
		return
	}
	for i := int32(0); i < 24; i++ {
		s.sendPacket(sess, buildSceneDelCharPacket(uint32(newbieNPCEntityBase+i)))
	}
}

// newbieSpawnScene 按当前环/步骤生成动态 NPC。
func (s *Server) newbieSpawnScene(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || !newbieActive(st) {
		return
	}
	s.newbieRemoveSpawned(sess)
	list := newbieSpawnForStep(st.NewbieStage, st.NewbieStep)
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
				if p := SummonProp(tid); p.Name != "" {
					name = p.Name
				}
				if r := SummonResid(tid); r > 0 {
					icon = int32(r)
				}
			}
		}
		s.sendPacket(sess, BuildPlayerDetail(id, icon, PlayerDetailVersion, 1, name, "", "", 1, 1))
		s.sendPacket(sess, BuildAddNPC(id, icon, name, n.X, n.Y, ""))
		s.sendPacket(sess, BuildPlayerInfoFull(id, 0, "", name, 0))
		s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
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
func (s *Server) newbieSyncSpawn(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil {
		return
	}
	s.newbieSpawnScene(sess, st)
}

// newbieIsTargetNPC 判断当前步骤是否要跟这个 NPC 交互。
func newbieIsTargetNPC(st *PlayerState, name string) bool {
	_, step, ok := NewbieCurrentStep(st)
	return ok && step.Kind == "talk" && step.NPC == name
}

// newbieFightStep 判断当前步骤是否可以点 NPC 开战（M005 抓宝宝 / M006 抓蛇）。
func newbieFightStep(st *PlayerState) *NewbieStepCfg {
	_, step, ok := NewbieCurrentStep(st)
	if !ok {
		return nil
	}
	if step.Kind == "fight" || step.Kind == "count" {
		return step
	}
	return nil
}
