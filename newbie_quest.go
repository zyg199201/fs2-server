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
	questcfg "fs2server/internal/quest"
	"log"
	"math/rand"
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

// NewbieCurrentStep 返回当前环/步骤；不在序章中返回 false。
func NewbieCurrentStep(st *PlayerState) (*questcfg.NewbieStageCfg, *questcfg.NewbieStepCfg, bool) {
	if st == nil || st.NewbieStage < 1 || st.NewbieStage > 17 {
		return nil, nil, false
	}
	cfg := questcfg.NewbieStageCfgByNo(st.NewbieStage)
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
	cfg := questcfg.NewbieStageCfgByNo(1)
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
	cfg := questcfg.NewbieStageCfgByNo(1)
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
func newbieStepActionText(step *questcfg.NewbieStepCfg, task *NewbieTask) string {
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

// newbieSave 落盘（测试环境 Cfg 为空时跳过）。
func newbieSave(s *Server, st *PlayerState) {
	if s == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" || st == nil {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("newbie: uid=%d 落盘失败: %v", st.UID, err)
	}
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

// newbieAmbushStep 返回当前步骤的暗雷配置；不是暗雷步骤返回 nil。
func newbieAmbushStep(st *PlayerState) *questcfg.NewbieStepCfg {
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
// questcfg.NewbieAmbushRadius 的切比雪夫圆（与杀劫阶段引擎 auto_fight_radius 同口径）。
func newbieInAmbushArea(st *PlayerState, step *questcfg.NewbieStepCfg) bool {
	if st == nil || step == nil {
		return false
	}
	if step.Scene != 0 && st.SceneID != step.Scene {
		return false
	}
	r := questcfg.NewbieAmbushRadius(step)
	return absI32(st.PosX-step.X) <= r && absI32(st.PosY-step.Y) <= r
}

// newbieAmbushAccumulate 累计暗雷区内的走动格数，达到阈值返回 true（该遇敌了）。
//
// 只在区内累计：区外走动清零并刷新坐标基准，避免从远处一路攒步数、进区一步
// 就遇敌。单帧位移封顶 8 格：37 移动包按时间积分，卡顿后一次可能算十几格，
// 那不是真实走动。返回 true 时累计清零，调用方负责开战。
func newbieAmbushAccumulate(st *PlayerState, step *questcfg.NewbieStepCfg) bool {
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
	if st.NewbieAmbushAcc < questcfg.NewbieAmbushStepLen(step) {
		return false
	}
	st.NewbieAmbushAcc = 0
	return true
}

// newbieAmbushEnemyCount 是一场暗雷战斗的敌人数量（M010：每场 5 只石精）。
const newbieAmbushEnemyCount = 5

// newbieAmbushEnemyOrders 是暗雷 5 只敌人的站位：与普通遇敌 5 敌阵容同口径
// （13 主位 + 8/18/12/14 四个侧位，客户端按 order 摆位）。
var newbieAmbushEnemyOrders = [newbieAmbushEnemyCount]int32{13, 8, 18, 12, 14}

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

// ---- 动态 NPC ----

const newbieNPCEntityBase int32 = 310000

// newbieIsTargetNPC 判断当前步骤是否要跟这个 NPC 交互。
func newbieIsTargetNPC(st *PlayerState, name string) bool {
	_, step, ok := NewbieCurrentStep(st)
	return ok && step.Kind == "talk" && step.NPC == name
}

// newbieFightStep 判断当前步骤是否可以点 NPC 开战（M005 抓宝宝 / M006 抓蛇）。
func newbieFightStep(st *PlayerState) *questcfg.NewbieStepCfg {
	_, step, ok := NewbieCurrentStep(st)
	if !ok {
		return nil
	}
	if step.Kind == "fight" || step.Kind == "count" {
		return step
	}
	return nil
}
