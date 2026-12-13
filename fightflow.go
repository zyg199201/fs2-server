package fs2server

import (
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fs2server/fightbuilder"
)

// fightflow.go —— 战斗四入口（Python stub_login.py:2111-2500 简化移植）。
// 范围：开战 → 玩家 325 指令 → 回合结算（WireBuilder 命令流）→ 敌方反击 →
// 全灭 → 结束回城。技能伤害走 skills_data.json 公式 + EvalExpr。
// 出战灵兽/法宝的单位登记与属性源见 §5.5；状态/DOT/三系专用效果仍属 M5 延后项。

const (
	fightSelfOrder = int32(8)
	// 站位对齐 Python 权威口径（stub_login.py:2495-2545，录像 62 帧实测）：
	// delta_x=(order-1)%5, delta_y=floor((order-1)/5)，玩家 order=8 → 格(2,1)；
	// FIGHT_PET_ORDER=3 → 格(2,0)，正是玩家正前方一格（录像 `62,10000103,宠物,1,3,...`）。
	// 旧值 10 是 Go 自造槽位，宠物被排到后排，真机表现为站位不对。
	fightSummonOrder = int32(3)
	// 法宝无 Python 参考：取相邻前排空位 order=4 → 格(3,0)，force=1 阵型内，
	// 与玩家 8 / 宠物 3 不冲突。RegisterAt / 62 / FighterAt / 66 全用同一常量。
	fightFabaoOrder = int32(4)
	// 法宝实例没有 HP/MP 字段：给 1/1 让 15 初始气血帧可下发，存活判定不误伤。
	fightFabaoHP    = int32(1)
	fightEnemyBase  = int32(900001)
	fightEnemyHP    = int32(5000)
	fightEnemyATK   = int32(500)
	zhanmoFighterID = int32(299999)
	// fabaoFighterIDOffset 法宝战斗 fighter_id 编码偏移（T7 C3）：默认档灵兽
	// 与法宝实例 id 都是 1，直接拿实例 id 登记会互相覆盖 units/positions，
	// 属性源先查 summonByID 还会把法宝读成灵兽（HP=0）。法宝统一用
	// offset+实例 id 作为战斗 id：Ctx 登记/62/15/66/325 全用编码值，状态源
	// 按偏移反解回实例 id；客户端 op 来自 66 列表天然一致，S2C fabao_setfight
	// 传的仍是实例 id 不受影响。
	// 偏移取 1 亿：灵兽实例 id 已对齐 Python 基线的 uid*100+pos（6 位 uid 约
	// 千万级），旧的 100 万偏移会让灵兽 id 落进法宝空间 → summonByID 反解失败、
	// 灵兽读不到血量（2026-12-03 实测）。
	fabaoFighterIDOffset int32 = 100000000
	// fabaoFighterIDOwnerLimit 编码可容纳的 owner 上界（S2-38）：单段 1000 存放
	// 实例 id，owner 段占 rest/1000。rest = owner*1000 + instance，int32 上限
	// 2,147,483,647，offset 1 亿后留给 owner 的空间约 204 万；这里保守钳到
	// 200 万（owner=2,000,000、instance=999 时 fid=2,100,000,999，仍安全）。
	fabaoFighterIDOwnerLimit int32 = 2000000
	fabaoFighterIDSlotBase   int32 = 1000
)

// fabaoFighterID 把「owner uid + 法宝实例 id」编码成战斗 fighter_id（S2-38）。
//
// 旧实现只编实例 id（offset+instance），而默认法宝实例 id 恒为 1，两个玩家的
// 法宝 fighter_id 必然相同 → Ctx 单位表/CD key/64 帧互相覆盖。现改为
//
//	fid = offset + owner*1000 + instance
//
// 反解见 fabaoOwnerOf / fabaoInstanceOf。
//
// 越界降级：owner==0（未归属）、instance>=1000（实例 id 破千）、owner 超过
// 200 万（int32 溢出）时打日志并退回旧格式 offset+instance——宁可跨玩家撞号，
// 也不能静默算出一个溢出后的负 id/错误归属。
func fabaoFighterID(owner uint32, instanceID uint32) int32 {
	if owner == 0 || instanceID >= uint32(fabaoFighterIDSlotBase) ||
		owner > uint32(fabaoFighterIDOwnerLimit) {
		log.Printf("fight: 法宝 fighter_id 编码越界降级旧格式 owner=%d instance=%d", owner, instanceID)
		return fabaoFighterIDOffset + int32(instanceID)
	}
	return fabaoFighterIDOffset + int32(owner)*fabaoFighterIDSlotBase + int32(instanceID)
}

// fabaoOwnerOf 从法宝 fighter_id 反解 owner uid。
func fabaoOwnerOf(fid int32) (uint32, bool) {
	owner, _, ok := fabaoInstanceOf(fid)
	return owner, ok
}

// fabaoInstanceOf 从法宝 fighter_id 反解 (owner, instanceID)。
// fid 不在法宝编码空间（<= offset）、owner 段为 0、实例段为 0 或 owner 超界
// 都返回 ok=false。
func fabaoInstanceOf(fid int32) (owner uint32, instanceID uint32, ok bool) {
	if fid <= fabaoFighterIDOffset {
		return 0, 0, false
	}
	rest := fid - fabaoFighterIDOffset
	owner = uint32(rest / fabaoFighterIDSlotBase)
	instanceID = uint32(rest % fabaoFighterIDSlotBase)
	if owner == 0 || instanceID == 0 || owner > uint32(fabaoFighterIDOwnerLimit) {
		return 0, 0, false
	}
	return owner, instanceID, true
}

// FightEnemy 是一只敌方战士。
type FightEnemy struct {
	ID    int32
	Name  string
	Shape int32
	HP    int32
	MaxHP int32
	MP    int32
	MaxMP int32
	Order int32
	// SkillID 法系敌人在回合内释放的法术技能 id（空 = 普通物理攻击）。
	// 用户 2026-12-03 指定：普通遇敌 5 个敌人，其中 2 个会释放法术
	// （用于验证法术响应机制：木强则折叠迟缓、清谈停止、反噬叠层等）。
	SkillID string

	// —— 无极玄关职业化快照（2026-12-06 设计，全部零值兼容）——
	// 属性快照：玄关敌人生成时算好；零值回退旧口径（普攻 fightEnemyATK、
	// iSpeed=Order、grade=60），普通遇敌/杀劫完全不受影响。
	Attack  int32 // 普攻与法术强度基准（0 = fightEnemyATK）
	Defence int32 // 物理减伤（0 = 不减伤）
	Speed   int32 // 速度曲线快照（iSpeed 仍取 Order，见 enemyAttrs 注释）
	// SpeedOverride 出手顺序覆盖（仅杀劫编成写入）；0 = enemyAttrs 仍取 Order。
	SpeedOverride int32
	Qiang         map[string]int32 // 四系强法：iQianghuo/iQiangshui/iQiangfeng/iQiangdi
	Chuantou      int32            // iFashuChuantou 法术穿透
	Kangxing      map[string]int32 // iFashuKangxing + iKanghuo/iKangshui/iKangfeng/iKangdi
	Mingzhong     int32            // iMingzhong 命中
	Grade         int32            // iGrade 等级口径（0 = 60）
	Jingjie       int32            // iJingjie 境界口径（0 = 60）
	// Faction 人形门派名；Race 怪物种族名；Role 定位（damage/control/support）。
	Faction string
	Race    string
	Role    string
	// Skills 玄关职业技能组（普通 3 个、首领 4 个）。空 = 走旧 SkillID 单技能/
	// 纯普攻路径。
	Skills []EnemySkill
	// ChargingSkill 正在蓄力的技能 id（设计 §4.6.2）：本回合发姿势后记录，
	// 下回合未被控制且 MP 足够时释放完整效果；被控延后、MP 不足取消。
	ChargingSkill string
	// Protected 保护单位（杀劫副本「殿下」）：登记为 UnitProtected——玩家单体
	// 不可选中、敌方 AI 不以其为目标、本身不出手；只有玩家范围技按格子波及；
	// 死亡即判负。胜利判定不把它计入「敌方全灭」。
	Protected bool
	// Surrender 服输/逃跑型主怪（杀劫副本：白眼娘「服输」、监斩官「逃跑」，官方
	// 2011-05 玩法口径）：不要求击杀；其余敌方全灭后由引擎发 83 逃跑并判胜。
	Surrender bool
	// SplitInto / SplitBoomRatio 死亡分裂（官方 2011-05 玩法口径 + 用户 2026-12-05
	// 补充）：该单位死亡时**爆炸**——对全体玩家各扣 MaxHP*SplitBoomRatio 的气血
	// （原服 10%），并按 SplitInto 即时添加战士（40）入场新单位（大宝死→2 小宝，
	// 小宝死→2 小小宝）。SplitInto 空但 SplitBoomRatio>0 = 只爆炸不分裂（小小宝）。
	SplitBoomRatio float64
	SplitInto      []SplitEnemySpec
	// Invincible 无敌单位（白眼娘，用户 2026-12-05 拍板）：全程不吃任何伤害、
	// 不计入「必须击杀」；开战时由 StartFight 挂永久「无敌」状态。
	Invincible bool
	// TransformResID / TransformHPRatio 是战斗内变身配置（杀劫副本「刽子手」，
	// 2026-12-05 用户拍板）：气血首次降到 MaxHP*TransformHPRatio 及以下时，
	// 在它下一次出手的动作组里发 80「变身」换外形。零值 = 不变身。
	TransformResID   int32
	TransformHPRatio float64
	// Transformed 本场是否已经变过身（31031「刽子手在不变身情况下死亡」的判定数据）。
	Transformed bool
	// DeathTurn 该单位死亡的回合号（0 = 未死亡/已复活）。
	// 31030「两个小宝在同一回合内死亡」的判定数据。
	DeathTurn int32
	// IsBoss 主怪标记（win_mode="boss" 时只有它计入必须击杀）。
	IsBoss bool
	// AuraStat / AuraValue 器魂增益：存活时给主怪加成（atk/def/speed 比例，heal 每回合回血）。
	AuraStat  string
	AuraValue float64
	// SupportOnly 只挂增益、不出手（器魂口径）：存活即通过 aura 强化 BOSS，自身不
	// 施放任何技能也不普攻。原版东海的三具器魂是柱子，不是打手——它们若会打人，
	// 玩家对「拆不拆」的判断就变了。
	SupportOnly bool
	// Bubble / DeathBubble / HPBubble 战斗内头顶喊话（389 rpc_client_npc_say）：
	// 开场一句、死亡一句、血量跌破各档一句。去重表挂在 BattleState 上
	// （bubbleSaid），每个单位每类事件全场只喊一次。
	Bubble      string
	DeathBubble string
	HPBubble    []ShajieFlowBubble
	// RallyBubble 同伴阵亡喊话（BOSS 看到自己的翼/器魂被拆）：任一其他敌方单位
	// 阵亡时喊一次，全场只喊一次。
	RallyBubble string
}

// SplitEnemySpec 是死亡分裂出的新单位（40 即时添加战士的编成）。
// Name/Shape/HP/Order/SkillID 必填（校验期拦下缺字段）；Split/SplitBoomRatio
// 支持嵌套（小宝死亡再分裂出小小宝，且本身也会爆炸）。
type SplitEnemySpec struct {
	Name           string `json:"name"`
	Shape          int32  `json:"shape"`
	HP             int32  `json:"hp"`
	Order          int32  `json:"order"`
	SkillID        string `json:"skill"`
	SplitBoomRatio float64
	Split          []SplitEnemySpec
}

// atomicTurn 是回合号的原子计数器。回合推进在 324/超时定时器 goroutine 里
// 执行，而日志、协议组包、机关判定会在其他 goroutine 读它；普通 int32 的
// 并发读写会被 -race 判为 data race（H-7）。
// 用 int32 作为底层类型，既有 `Turn: 1` 复合字面量仍可直接使用。
type atomicTurn int32

func (t *atomicTurn) Load() int32   { return atomic.LoadInt32((*int32)(t)) }
func (t *atomicTurn) Store(v int32) { atomic.StoreInt32((*int32)(t), v) }
func (t *atomicTurn) Add(d int32) int32 {
	return atomic.AddInt32((*int32)(t), d)
}

// BattleState 一场战斗的状态，挂在 session 上。
type BattleState struct {
	Active  bool
	Turn    atomicTurn
	Enemies []*FightEnemy
	Mode    FightMode // 战斗来源（结算钩子按来源分发）
	// WanshouStage 万兽鼎任务阶段 id（FightModeWanshou 时由 FightOpts 传入）：
	// 收场按它判断「这场打的是不是当前任务目标」。
	WanshouStage string
	// XuanGuanLevel 无极玄关层号（FightModeXuanGuan 时由 FightOpts.Step 传入）：
	// 机制抽签/喊话按层确定性生成。
	XuanGuanLevel int32
	// NewbieSlot 序章动态 NPC 实体槽位（FightModeNewbie 时由 FightOpts 传入）：
	// 结算按它把该蛇记进玩家 NewbieKillMask，重生成时不再刷出。
	NewbieSlot int32
	// WinMode / Phases / PhaseDone / AllyDamage：杀劫 BOSS 战扩展（零值兼容）。
	WinMode    string
	Phases     []FightPhaseSpec
	PhaseDone  []bool
	AllyDamage int32
	// bubbleMu / bubbleSaid 战斗内喊话去重（见 fight_bubble.go）：key 形如
	// "open:900001" / "hp:900001:0.70" / "phase:0" / "die:900004"。惰性建表，
	// 零值 BattleState（手工构图测试）可直接用，不需要额外初始化。
	bubbleMu   sync.Mutex
	bubbleSaid map[string]bool
	// PanelDesc 战斗内任务追踪面板模板（649，见 fight_panel.go）：{p}=主怪血量
	// 百分比、{k}=存活器魂数。空 = 不刷面板。
	PanelDesc string
	// panelMu / panelSig 面板去重签名（十个百分点台阶 + 器魂数）：只在台阶变化
	// 或器魂被拆掉时才推 649，避免每回合刷同一条文本。
	panelMu  sync.Mutex
	panelSig string
	// CopyID 副本/场景关联（FightOpts.CopyID 落库；成汤之乱战斗携带妖仆所在
	// 场景 id，战胜战报用它查地图名。此前该字段一直未落库，本次启用）。
	CopyID    int32
	Zhado     bool // 是否斩妖战斗
	Finishing bool // 幂等：结束只发一次
	// wipeFinishing 即时收场的防重入哨兵（见 maybeFinishOnWipe）。与 Finishing
	// 分开：Finishing 是 FinishFight 的幂等闸，预置它会让真正的收场被跳过
	// （Active 不清、回城包不发）。
	wipeFinishing bool
	CD            map[string]int32
	Ctx           *TurnCtx // 回合上下文：单位表/Flags/Linger（设计 §4.1/§4.3）

	// enemyCD 玄关敌方技能冷却（fighter_id → skill_id → 剩余回合）。与玩家 CD
	// 分表：玩家 CD 走 Ctx.SetCD 并下发 42 包，敌方 CD 只服务 AI 选技，不下发。
	// 每回合结束全体递减 1（tickEnemyCDs）。
	enemyCD map[int32]map[string]int

	// —— 多玩家状态（S2-A，设计 §4.3）——
	// Players 是参战玩家的状态层（属性/血量/技能/回场点/实例归属），属性/
	// 血量/技能查询统一按 fighter_id 分派到这里的 owner。单人战斗只含 1 人。
	Players      map[uint32]*FightPlayer
	Participants []int32          // 本场参战英雄 fighter_id（按站位/入场顺序）
	LeaderUID    uint32           // 队长 uid（过渡期 owner 反查默认值）
	OpOwner      map[int32]uint32 // 战斗 fighter_id → 玩家 uid
	DrawDoneBy   map[uint32]bool  // 324 门控按人记账（S2-C 使用）

	// Sessions 是本场参战玩家的下行会话（uid → *session）：开战时由入口登记，
	// 战斗内所有按人下发都走这张表。测试环境（captureSession）不会注册
	// Server.byUID，靠这张表才能收到包；S3 的队伍开战入口会给其余成员补登记。
	// 读写统一走 bindSession/rebindSession/dropSession/sessionOf/sessionsSnapshot，
	// sessMu 保护并发（顶号重绑与战斗帧下发会同时发生）。
	Sessions map[uint32]*session
	sessMu   sync.RWMutex

	// Teams 是动态参战者门控（S4-8）的队伍状态源：成员暂离后不再计入
	// 325/324 分母。由 StartPartyFight 注入；手工构图为 nil 时不做队伍过滤，
	// 单人/既有测试逐项等价。
	Teams *TeamManager

	// stat_mod 属性叠加层（#61，设计 §6.5）：灵兽登记时一次性结算的被动属性
	// 增减（怒目/狂怒等暴击类），Attr/Attrs 查询时叠加（可能为负，钳 0 下限）。
	SummonAttrMods map[int32]map[string]int64

	// 战斗中途上场灵兽（#62 同仇敌忾替补）：SummonID → 实例指针（直挂
	// PlayerState.Summons 元素，血量改动随存档实时持久化）。开战出战灵兽
	// 不进本表（summonInstance 走 PlayerState 扫描），本表只补查表层。
	Summons map[int32]*SummonInstance

	// PendingCharges 本回合待释放的蓄力计划（设计块 B，key = 施法者 fighter_id）：
	// 蓄力技的指令在施放阶段只发姿势组（50,self,xuli 状态特效），释放组缓存到
	// 这里；settleTurn 在敌方行动之后按蓄力单位**速度降序**逐个 castPlan 释放，
	// 释放前按当前 hp 剥掉已阵亡目标的行（基线 _charge_drop_dead_targets 同款）。
	// 每回合结算末尾必清空——跨回合残留会让上一回合的蓄力技在下一回合凭空打出。
	PendingCharges map[int32]*CastPlan

	// GridEffects 格子特效登记（同袍罩子等）：客户端 88 命令挂固定格、89 删除。
	// castPlan 施放登记，settleTurn 每回合递减并回收（池被击爆/到期）。
	GridEffects []gridEffectRow

	// —— 杀劫副本特殊战斗机制 ——
	// SplitNext 死亡分裂新单位的 fighter_id 生成器（fightEnemySplitBase 起递增，
	// 与开战编成的 fightEnemyBase+i 不冲突）。
	SplitNext int32
	// AllDefendWin 智取门槛（杀劫副本 M003「守卫的抉择」，官方 2011-05 玩法口径）：
	// >0 时启用——全队操作者**主动防御**连续该回合数，守卫放行，战斗判胜。
	AllDefendWin int32
	// AllDefendTurns 已连续「全队主动防御」的回合数（智取计数，非全防回合清零）。
	AllDefendTurns int32

	// —— 操作者队列（设计 §4.4，T4.1）——
	TurnTimeout time.Duration // 操作者收集超时阈值（<=0 用 fightTurnTimeoutDefault；测试注入短阈值）
	TurnMu      sync.Mutex    // 队列状态锁（325 收包与超时定时器双 goroutine）
	// settleWG 跟踪在途回合结算。killTurnTimer 等收尾方等待它，保证「停表后」
	// 不会再读到结算中的半状态（也用于测试读取 HP/Turn 的 happens-before）。
	settleWG sync.WaitGroup
	// BattleTimer 是整场战斗兜底定时器（P2-4）：到期强制 FinishFight(false)。
	// timerMu 只保护这两个字段，避免与 TurnMu 形成锁顺序问题。
	BattleTimer     *time.Timer
	BattleStartedAt time.Time
	timerMu         sync.Mutex
	TurnOps         []int32            // 本回合待收集操作者（66 顺序：玩家先、灵兽后）；nil=结算中/已取走
	TurnCmds        map[int32]FightCmd // 已缓存指令 op -> cmd
	TurnTimer       *time.Timer        // 超时定时器（超时者按 defense 兜底）
	TurnSeq         uint64             // 定时器世代号：arm/stop 递增使旧回调失效（防链式续 timer 漏停）
	TurnTimerKilled bool               // 定时器终止旗标：置位后 arm 不再武装（测试收尾断链用）
	TurnFinishSent  bool               // 本回合 20 关桶哨兵：settleTurn 发 20 前置位，beginTurn 复位。
	// 每回合至多一条 20 由构造保证——客户端每条 20 都会战斗回合数 +1 且全部
	// 状态角标/CD 本地 -1，双发即"右上角回合数跳号 + 持续技能提前到期"
	// （Python 基线 _fight_20_seen 哨兵同款防御，stub_login.py:6671 实证案例）。
	//
	// TurnActionGroups 本回合已下发到客户端的动作组数（castPlan 累加，beginTurn
	// 清零）。判定胜负收场时按它推算客户端还需要多久播完——固定 4s 在「一回合
	// 内动作扎堆（群攻秒全团 + 灵兽 + 法宝）」时不够，0 提前终止演绎队列，
	// 玩家看到敌方还站着就退出战斗（2026-12-05 真机录像实证）。
	TurnActionGroups int

	// FinishDelay 收场演绎等待（2026-12-02 对齐基线 _finish_fight sleep 4.0）：
	// 发「战斗立即结束」前等死亡/倒地动画播完（约 3~4s）——旧实现同步立即发，
	// 客户端 _really_end 直接终止演绎队列，"还没演绎回合动作就退出战斗"。
	// <=0 用 fightFinishDelayDefault；测试注入短阈值避免真等。
	FinishDelay time.Duration

	// FinishConfirm / finishConfirmOnce：客户端收场确认。
	// 胜利收场时，客户端在最后一回合演绎队列播完会发 324（draw done）；
	// HandleDrawDone 在 Finishing 状态下关闭此 channel，让 FinishFight 的
	// 演出等待提前结束，不必等满 4s+动作组×1s。未收到 324 时仍按 FinishDelay
	// 兜底，行为与旧版一致。
	FinishConfirm     chan struct{}
	finishConfirmOnce sync.Once

	// DrawDoneTurn/NextTurnPending/NextTurnTimer：下一回合 324 门控（2026-12-02
	// 跳回合终修）。客户端契约（fight.lua.dec:570-590）：演绎队列执行到桶尾
	// normal_cmd_end 时**先发 324（rpc_server_draw_done，rpc.cfg:1887）再
	// prepare_next_turn(+1)**；而 18,N 由协议层 parse 时立即硬设 set_cur_turn。
	// 固定 sleep（基线 0.9+0.4s 配方）只是近似——动画长短不定，长动画回合
	// 队列 +1 晚于 18,N 到达，显示仍偏 +1（20:36 版本实测仍跳）。本字段组把
	// 推进改为事件驱动：settleTurn 发完 20/42/tick 后挂起 NextTurnPending，
	// 收到 324（HandleDrawDone → DrawDoneTurn=N）才发 66/18/19/16/6；324 丢失
	// 由 NextTurnTimer 超时兜底。DrawDoneTurn 由 TurnMu 保护。
	DrawDoneTurn      int32           // 客户端最后确认演绎完毕的回合号（324 到达时 = fs.Turn.Load()，供日志/排障）
	LastBoutEndTurn   int32           // 最近一条 20 关桶所对应的回合号（sendBoutEndOnce 记账；324 归属判定用）
	PendingFor        int32           // 挂起等待 324 的回合号（settleTurn 设置；beginNextTurn 的 armedFor 用它，迟到 324 不会重复推进）
	DrawDoneEarlyBy   map[uint32]bool // 324 在 settleTurn 之前到达（按人记账；全员早到才内联推进）
	IgnoreDrawDoneFor map[uint32]bool // 超时兜底推进后置位：丢弃该 uid 紧邻的迟到 324（它不是新回合的完成信号）
	NextTurnPending   bool            // 已结算待推进旗标（take-once：324/超时先到者推进）
	NextTurnTimer     *time.Timer     // 324 超时兜底定时器（FinishFight 时 Stop）
	DrawDoneWait      time.Duration   // 等 324 的兜底超时；<=0 用 fightDrawDoneWaitDefault

	// 回合尾节奏缓冲（对齐基线 _fight_round_tail sleep(0.9)）：42 之后、DOT
	// tick 之前给客户端留出接收/排队本回合动作流的时间（tick 行排在客户端
	// 队列 normal_cmd_end 之后，时序与基线一致）。下一回合推进已由 324 门控
	// 接管（见 DrawDoneTurn 注释），0.4s 固定缓冲废除。
	TickGapDelay time.Duration // 敌方结算/42 之后、DOT tick 之前（基线 0.9s）
}

// 回合尾节奏默认值（stub_login.py _fight_round_tail：sleep(0.9) 后 _xk_tick）。
const fightTickGapDefault = 900 * time.Millisecond

// fightDrawDoneWaitDefault 等客户端 324 的兜底超时：正常情况客户端队列演完
// 即发（动画 1~5s，多目标 DOT 长回合可能到 15s+）；8s 会在大动画回合提前兜底
// 推进，玩家看到"18,N 之后立刻 18,N+1"跳回合。放到 30s，只兜底真丢失。
const fightDrawDoneWaitDefault = 30 * time.Second

// fightFinishDelayDefault 收场演绎等待默认值（stub_login.py:2130 基线口径：
// "几个怪一起倒地时动画还没结束就被战斗立即结束打断，看着像瞬移回城，给 4 秒"）。
const fightFinishDelayDefault = 4 * time.Second

// summonInstance / fabaoInstance 按「owner + 实例 id」在对应玩家的 PlayerState
// 里查实例（设计 §5.5）。返回的是切片内元素指针，结算引擎 applyPlan 对血量的
// 就地写回对状态源实时可见（灵兽真掉血，且与 S2C 406 发的实例 HP 一致）。
func (fs *BattleState) summonInstance(owner uint32, instanceID uint32) *SummonInstance {
	if instanceID == 0 {
		return nil
	}
	st := fs.playerStateOfOwner(owner)
	if st == nil {
		return nil
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == instanceID {
			return &st.Summons[i]
		}
	}
	return nil
}

func (fs *BattleState) fabaoInstance(owner uint32, instanceID uint32) *FabaoInstance {
	if instanceID == 0 {
		return nil
	}
	st := fs.playerStateOfOwner(owner)
	if st == nil {
		return nil
	}
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == instanceID {
			return &st.FabaoList[i]
		}
	}
	return nil
}

// summonByID / fabaoByID 由战斗 fighter_id 反解实例：灵兽直接用实例 id，
// 法宝按 fabaoFighterIDOffset 偏移反解（T7 C3）。两段编码空间必须互斥，
// 否则 id=1 的默认法宝会被当成灵兽读到 0 血。
//
// 归属反查（S2-E 第零步）：旧实现固定查队长（primaryUID），多玩家下非队长的
// 灵兽/法宝一律查不到。现改为「先按 OpOwner 精确反查 → 遍历全部参战玩家兜底」。
// 灵兽实例 id 在多玩家下可能撞号（同一 fid 属于两人），OpOwner 有登记时以登记
// 为准；未登记时按 uid 升序遍历取第一个命中，保证确定性。彻底解决要等 S3 的
// 槽位分配；此处口径是"能查到一个正确的"优先于"查不到"。
// 法宝 fid 自 S2-38 起已编码 owner（offset+owner*1000+instance），反解即得
// 归属，跨玩家不再撞号；OpOwner/遍历仍作为降级兜底保留。
func (fs *BattleState) summonByID(fighterID int32) *SummonInstance {
	if fighterID <= 0 || fighterID >= fabaoFighterIDOffset {
		return nil
	}
	if s, ok := fs.Summons[fighterID]; ok && s != nil {
		return s
	}
	if s, _, ok := fs.findSummon(fighterID); ok {
		return s
	}
	return nil
}

// findSummon 灵兽 fighter_id 的实例与 owner uid：先按 OpOwner 精确反查，
// 未登记或该 owner 名下查不到时按 uid 升序遍历全部参战玩家兜底。
// owner 未知（实例只挂在 fs.Summons 表）时 uid 返回 0。
func (fs *BattleState) findSummon(fighterID int32) (*SummonInstance, uint32, bool) {
	if fighterID <= 0 || fighterID >= fabaoFighterIDOffset {
		return nil, 0, false
	}
	if uid, ok := fs.ownerOfFID(fighterID); ok {
		if s := fs.summonInstance(uid, uint32(fighterID)); s != nil {
			return s, uid, true
		}
	}
	for _, uid := range fs.sortedPlayerUIDs() {
		if s := fs.summonInstance(uid, uint32(fighterID)); s != nil {
			return s, uid, true
		}
	}
	return nil, 0, false
}

// heroUIDOf 英雄 fighter_id → 玩家 uid（非参战英雄返回 0）。
func (fs *BattleState) heroUIDOf(fid int32) uint32 {
	for uid, p := range fs.Players {
		if p != nil && p.HeroFID == fid {
			return uid
		}
	}
	return 0
}

// summonsOfOwner 主人 uid 的全部在场灵兽 fighter_id（升序，派发顺序稳定）。
func (fs *BattleState) summonsOfOwner(uid uint32) []int32 {
	out := []int32{}
	for fid, owner := range fs.OpOwner {
		if owner != uid {
			continue
		}
		if ut, ok := fs.Ctx.UnitOf(fid); !ok || ut != UnitSummon {
			continue
		}
		out = append(out, fid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// findFabao 法宝 fighter_id 的实例与 owner uid：先用 fabaoInstanceOf 反解
// owner+实例，再按 OpOwner 精确反查、编码 owner、uid 升序遍历三级兜底。
// fid 不在法宝编码空间时直接返回 false（S2-38 起 fid 必含 owner）。
func (fs *BattleState) findFabao(fighterID int32) (*FabaoInstance, uint32, bool) {
	encOwner, instanceID, ok := fabaoInstanceOf(fighterID)
	if !ok {
		return nil, 0, false
	}
	if uid, ok := fs.ownerOfFID(fighterID); ok {
		if f := fs.fabaoInstance(uid, instanceID); f != nil {
			return f, uid, true
		}
	}
	if f := fs.fabaoInstance(encOwner, instanceID); f != nil {
		return f, encOwner, true
	}
	for _, uid := range fs.sortedPlayerUIDs() {
		if f := fs.fabaoInstance(uid, instanceID); f != nil {
			return f, uid, true
		}
	}
	return nil, 0, false
}

// sortedPlayerUIDs 参战玩家 uid 升序（归属反查兜底遍历用，保证多玩家撞号时
// 结果确定；与 playerUIDs 的 Participants 顺序无关）。
func (fs *BattleState) sortedPlayerUIDs() []uint32 {
	if fs == nil || len(fs.Players) == 0 {
		return nil
	}
	out := make([]uint32, 0, len(fs.Players))
	for uid := range fs.Players {
		if uid != 0 {
			out = append(out, uid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (fs *BattleState) fabaoByID(fighterID int32) *FabaoInstance {
	if f, _, ok := fs.findFabao(fighterID); ok {
		return f
	}
	return nil
}

// summonAttrs 把灵兽实例的五维/五行/血蓝映射成战斗属性键（设计 §5.5：
// "实例五维映射到 iAttack/iDefence/iSpeed/iQianghuo/..."，与 skills_data.json
// 宠物技能公式引用的键名同源，不新造公式）。
func summonAttrs(s *SummonInstance) map[string]uint64 {
	return map[string]uint64{
		"iAttack":    uint64(s.Att),
		"iDefence":   uint64(s.Def),
		"iSpeed":     uint64(s.Spe),
		"iQiangdi":   uint64(s.QiangDi),
		"iQiangshui": uint64(s.QiangShui),
		"iQiangfeng": uint64(s.QiangFeng),
		"iQianghuo":  uint64(s.QiangHuo),
		"iKangdi":    uint64(s.KangDi),
		"iKangshui":  uint64(s.KangShui),
		"iKangfeng":  uint64(s.KangFeng),
		"iKanghuo":   uint64(s.KangHuo),
		"iHp":        uint64(s.HP),
		"iHpMax":     uint64(s.MaxHP),
		"iMp":        uint64(s.MP),
		"iMpMax":     uint64(s.MaxMP),
		"iJingjie":   uint64(s.Jingjie),
		"iGrade":     uint64(s.Grade),
		// 暴击等级（设计 §6.5）：存档字段首次带进战斗；率在引擎内由
		// BaojiRate 换算（fightcrit.go），程度由 stat_mod/buff 注入（缺省 0）。
		// 键名对齐客户端 data_prop_rule：物理是 iWuliBaojiji（双 ji），
		// 旧键 iWuliBaoji 保留 0 值，供 skills_data 里仍用旧键的 stat_mod 叠加。
		"iWuliBaojiji":  uint64(s.PhyBaoji),
		"iFashuBaoji":   uint64(s.MagicBaoji),
		"iWuliBaoji":    0,
		"iWuliBaojidu":  0,
		"iFashuBaojidu": 0,
		// 内丹会给出这些「无基础值」的属性（破防/免疫/穿透/抗性/全抗）；
		// baseAttrs 的 applyAttrMod 只叠加已存在的键，缺键会让增量被静默丢弃。
		"iQuankang":      0,
		"iWuliPofang":    0,
		"iFashuChuantou": 0,
		"iWuliMianyi":    0,
		"iFashuKangxing": 0,
		// 抗暴击两项（内丹会给，抗暴击减伤口径）：
		// 不占位就会被 baseAttrs 的键集合吞掉。
		"iKangWuliBaoji":  0,
		"iKangFashuBaoji": 0,
	}
}

// fabaoPropNames 是 fabao_prop_rule.lua.dec 的 map_id2name（1 起）中与战斗
// 公式相关的子集：1=iAttack 2=iQiangfeng 3=iQiangshui 4=iQiangdi 5=iQianghuo
// 6=iDefence 7=iAgile 8=iSpeed 41=iGrade 42=iJingjie。法宝 Props 用 int32 键
// 存这些属性，转成公式变量名后与 skills_data.json 的 kind=fabao 公式对齐。
var fabaoPropNames = map[int32]string{
	1: "iAttack", 2: "iQiangfeng", 3: "iQiangshui", 4: "iQiangdi", 5: "iQianghuo",
	6: "iDefence", 7: "iAgile", 8: "iSpeed", 41: "iGrade", 42: "iJingjie",
}

// fabaoSkillIDs 由 info_fabao_config 的 skill1..skill4 口径推导：resid 340NN
// 对应 181NN0{1..4}。已核对 embed/info/info_fabao_config.lua.dec 的
// [104] skill1..4=1810401..1810404 与推导一致（设计 §3 约束 6：配置表不硬编码）。
// 当前 Go 侧没有该表的加载器——LoadFightTables 只加载 client_skill/fight_status
// 的导出 JSON，lua.dec 未导出；故保留按 TypeID 推导，待加载器接入后
// 改为读配置表。#73 修复：TypeID 范围 101..110（旧 101..109 漏 110 招妖幡
// skill1..4=1811001..1811004——info_fabao_config 实测全部 TypeID 共 101..110）。
func fabaoSkillIDs(typeID uint32) []uint32 {
	if typeID < 101 || typeID > 110 {
		return nil
	}
	base := (typeID-100)*100 + 1810000
	return []uint32{base + 1, base + 2, base + 3, base + 4}
}

// fabaoResid 把配置 id 映射成客户端形象资源 id（62 帧 shape）。
// 来源：embed/info/info_fabao_config.lua.dec 实测 [101].resid=34001、[104].resid=34004、
// [109].resid=34009 —— 即 101..109 → 34001..34009（resid = 34000 + typeID - 100）。
// 旧实现直接把 TypeID=101 当 shape，客户端按 101 找形象资源失败 → "战斗没法宝"。
// 1..9 口径也兼容（存档若只存序号则 resid = 34000 + typeID）。
// 当前按公式推导，待配置表加载器接入后改为查表（同 fabaoSkillIDs）。
func fabaoResid(typeID uint32) int32 {
	switch {
	case typeID >= 101:
		return int32(34000 + typeID - 100)
	case typeID >= 1:
		return int32(34000 + typeID)
	default:
		return 0
	}
}

// fabaoAttrs 把法宝 Props 的 int32 属性键转成公式变量名（设计 §5.5）。
// Props 为空时返回全零表——handler 的效果闸会把 0 伤害明确拒绝，不静默放行。
func fabaoAttrs(f *FabaoInstance) map[string]uint64 {
	m := map[string]uint64{}
	if f != nil {
		for k, v := range f.Props {
			name, ok := fabaoPropNames[k]
			if !ok {
				continue
			}
			if v > 0 {
				m[name] = uint64(v)
			} else {
				m[name] = 0
			}
		}
	}
	// iAgile/iSpeed 双写：配置里两键都可能出现，公式按引用名取值。
	if m["iSpeed"] == 0 {
		m["iSpeed"] = m["iAgile"]
	}
	if m["iAgile"] == 0 {
		m["iAgile"] = m["iSpeed"]
	}
	return m
}

// enemyByID 按 fighter_id 查敌方单位（HPInfo/MPInfo/Attr 同源遍历口径）。
func (fs *BattleState) enemyByID(fighterID int32) *FightEnemy {
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e
		}
	}
	return nil
}

// aliveEnemies 仍需击杀的敌方单位数（保护单位不计入：玩家单体不可选中它们，
// 计入会让战斗永远打不赢）。
func (fs *BattleState) aliveEnemies() int {
	n := 0
	for _, e := range fs.Enemies {
		if !e.Protected && e.HP > 0 {
			n++
		}
	}
	return n
}

// protectedDead 是否有保护单位死亡（死亡即判负，见设计方案 §9 A6）。
func (fs *BattleState) protectedDead() bool {
	for _, e := range fs.Enemies {
		if e.Protected && e.HP <= 0 {
			return true
		}
	}
	return false
}

// mustKillEnemies 返回「必须击杀」的敌方单位（非保护、非服输、非无敌）。
// 服输型主怪（白眼娘/监斩官，官方 2011-05 玩法口径）不要求击杀：其余敌方
// 全灭后它自己 83 逃跑，战斗判胜。无敌单位（白眼娘）同理打不死，不计入。
func (fs *BattleState) mustKillEnemies() []*FightEnemy {
	if fs.WinMode == "boss" {
		out := []*FightEnemy{}
		for _, e := range fs.Enemies {
			if e == nil || e.Protected || e.Surrender || e.Invincible {
				continue
			}
			if e.IsBoss {
				out = append(out, e)
			}
		}
		return out
	}
	out := []*FightEnemy{}
	for _, e := range fs.Enemies {
		if !e.Protected && !e.Surrender && !e.Invincible {
			out = append(out, e)
		}
	}
	return out
}

// aliveMustKillEnemies 数「必须击杀」的存活敌方。
func (fs *BattleState) aliveMustKillEnemies() int {
	n := 0
	for _, e := range fs.mustKillEnemies() {
		if e.HP > 0 {
			n++
		}
	}
	return n
}

// aliveSurrenderEnemy 取存活中的服输型主怪（至多一只；无则 nil）。
func (fs *BattleState) aliveSurrenderEnemy() *FightEnemy {
	for _, e := range fs.Enemies {
		if e.Surrender && e.HP > 0 {
			return e
		}
	}
	return nil
}

// enemyAttrsFor 在敌方基础属性上叠加存活器魂对 BOSS 的增益（atk/def/speed）。
func (fs *BattleState) enemyAttrsFor(e *FightEnemy) map[string]uint64 {
	m := enemyAttrs(e)
	if fs == nil || e == nil || !e.IsBoss {
		return m
	}
	atk, def, spd := 0.0, 0.0, 0.0
	for _, a := range fs.Enemies {
		if a == nil || a.HP <= 0 || a.AuraStat == "" {
			continue
		}
		switch a.AuraStat {
		case "atk":
			atk += a.AuraValue
		case "def":
			def += a.AuraValue
		case "speed":
			spd += a.AuraValue
		}
	}
	if atk > 0 {
		base := int64(m["iAttack"])
		if base == 0 {
			base = int64(fightEnemyATK)
		}
		m["iAttack"] = uint64(float64(base) * (1 + atk))
	}
	if def > 0 {
		base := int64(m["iDefence"])
		if base == 0 {
			// 敌方没有防御基值时，用普攻基准作为兜底，保证器魂的防御加成
			// 在 AttrOf（伤害减伤实际读的路径）上真实生效。
			base = int64(fightEnemyATK)
		}
		m["iDefence"] = uint64(float64(base) * (1 + def))
	}
	if spd > 0 {
		base := int64(m["iSpeed"])
		if base == 0 {
			base = int64(e.Order)
		}
		m["iSpeed"] = uint64(float64(base) * (1 + spd))
	}
	return m
}

// applyAuraTick 每回合开始的器魂回血 / 哪吒助战结算，并把 BOSS 血条变化用
// 完整 15 属性组流下发（客户端血条不需要等玩家下次伤害才刷新）。
func (s *Server) applyAuraTick(fs *BattleState, sess *session) {
	if s == nil || fs == nil || sess == nil {
		return
	}
	tables, err := LoadFightTables()
	if err != nil {
		log.Printf("fight: 器魂血条组流加载战斗表失败: %v", err)
		return
	}
	heal := 0.0
	for _, a := range fs.Enemies {
		if a != nil && a.HP > 0 && a.AuraStat == "heal" {
			heal += a.AuraValue
		}
	}
	if heal <= 0 && fs.AllyDamage <= 0 {
		return
	}
	rows := make([]PercentRow, 0, 4)
	bossID := int32(0)
	for _, e := range fs.Enemies {
		if e == nil || !e.IsBoss || e.HP <= 0 {
			continue
		}
		bossID = e.ID
		old := e.HP
		if heal > 0 {
			e.HP += int32(heal)
			if e.HP > e.MaxHP {
				e.HP = e.MaxHP
			}
		}
		if fs.AllyDamage > 0 {
			e.HP -= fs.AllyDamage
			if e.HP <= 0 {
				e.HP = 0
				e.DeathTurn = fs.Turn.Load()
			}
		}
		if e.HP != old {
			pct := int32(0)
			if e.MaxHP > 0 {
				pct = int32(int64(e.HP) * 100 / int64(e.MaxHP))
			}
			rows = append(rows,
				PercentRow{Target: e.ID, Prop: "iHp", Value: e.HP},
				PercentRow{Target: e.ID, Prop: "iHpPercent", Value: pct},
			)
		}
	}
	if len(rows) == 0 || bossID == 0 {
		return
	}
	plan := &CastPlan{Tick: true, CasterID: bossID, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{Percents: rows}}}
	s.castPlan(sess, plan, tables)
}

// enemyAttrs 敌方单位的可查属性。敌方无独立属性表（设计 §3.3，敌方伤害固定值），
// 唯一可用的是站位号 Order —— StartFight 的 slots 表 {13,8,18,12,14,7} 是**非顺序
// 分布**，即设计者给敌方单位的排序键。把 Order 当 iSpeed 供 `sort by speed` 使用，
// 否则全部 key=0 并列、按站位号升序兜底（fighttargets.go:525），风寒/星落的
// 「敌方速度最高 4」会退化成「站位号最小 4」，与 desc 相反。
func enemyAttrs(e *FightEnemy) map[string]uint64 {
	spd := uint64(e.Order)
	if e.SpeedOverride > 0 {
		spd = uint64(e.SpeedOverride)
	}
	m := map[string]uint64{"iSpeed": spd}
	// 玄关职业化快照（零值不注入，旧敌人仍只有 iSpeed——保持既有测试/语义）。
	if e.Attack > 0 {
		m["iAttack"] = uint64(e.Attack)
	}
	if e.Defence > 0 {
		m["iDefence"] = uint64(e.Defence)
	}
	if e.Mingzhong > 0 {
		m["iMingzhong"] = uint64(e.Mingzhong)
	}
	if e.Chuantou > 0 {
		m["iFashuChuantou"] = uint64(e.Chuantou)
	}
	if e.Grade > 0 {
		m["iGrade"] = uint64(e.Grade)
	}
	if e.Jingjie > 0 {
		m["iJingjie"] = uint64(e.Jingjie)
	}
	for k, v := range e.Qiang {
		if v > 0 {
			m[k] = uint64(v)
		}
	}
	for k, v := range e.Kangxing {
		if v > 0 {
			m[k] = uint64(v)
		}
	}
	// 暴击等级取战斗规则表配置（crit.enemyLevel，0 = 敌人不暴击）。
	if cfg := CombatRulesTable(); cfg != nil && cfg.Crit.EnemyLevel > 0 {
		m["iWuliBaojiji"] = cfg.Crit.EnemyLevel
		m["iFashuBaoji"] = cfg.Crit.EnemyLevel
		m["iWuliBaoji"] = 0
		m["iWuliBaojidu"] = 0
		m["iFashuBaojidu"] = 0
	}
	return m
}

// enemySkillScope 敌方法术公式作用域（设计 §4.5）：以 enemyAttrs 为底，经
// BattleState.Attrs 叠加状态属性层与机制加成，补齐技能公式可能引用的血量/
// 防御/抗性/暴击等面板键。旧敌人零值快照沿用 fightEnemyATK / grade=60，
// 行为不变；技能与普攻从此共用同一套面板口径（普攻已在 enemyTurn 手动叠加
// StateAttrMods）。iHpMax/iHp 此前缺失，引用它们的技能公式取 0。
func enemySkillScope(fs *BattleState, e *FightEnemy) map[string]uint64 {
	scope := map[string]uint64{}
	if e == nil {
		return scope
	}
	if fs != nil {
		if attrs, ok := fs.Attrs(e.ID); ok {
			for k, v := range attrs {
				scope[k] = v
			}
		}
	}
	if len(scope) == 0 {
		for k, v := range enemyAttrs(e) {
			scope[k] = v
		}
	}
	atk := e.Attack
	if atk <= 0 {
		atk = fightEnemyATK
	}
	if _, ok := scope["iAttack"]; !ok {
		scope["iAttack"] = uint64(atk)
	}
	power := uint64(atk * 2)
	if _, ok := scope["iFashu"]; !ok {
		scope["iFashu"] = power
	}
	// 低段强法曲线从 0 起步：缺键回退 attack*2，避免法术打出 0 伤害。
	for _, k := range []string{"iQianghuo", "iQiangshui", "iQiangfeng", "iQiangdi"} {
		if _, ok := scope[k]; !ok {
			scope[k] = power
		}
	}
	if _, ok := scope["iGrade"]; !ok {
		scope["iGrade"] = 60
	}
	if _, ok := scope["iJingjie"]; !ok {
		scope["iJingjie"] = 60
	}
	if e.MaxHP > 0 {
		scope["iHpMax"] = uint64(e.MaxHP)
	}
	if e.HP > 0 {
		scope["iHp"] = uint64(e.HP)
	} else {
		scope["iHp"] = 0
	}
	return scope
}

// Attr 实现 UnitStateSource：玩家查 PlayerState.Attrs（实时引用）；灵兽查实例
// 五维/五行映射；法宝查 Props 映射；敌方查 enemyAttrs（仅 iSpeed，见其注释）。
// 状态属性层（风怒 iQiangfeng 增量等，设计块 G 第 3 点）统一在 baseAttr 之上叠加。
func (fs *BattleState) Attr(fighterID int32, key string) (uint64, bool) {
	v, ok := fs.baseAttr(fighterID, key)
	if !ok {
		return 0, false
	}
	return fs.applyStateAttr(fighterID, key, v), true
}

// baseAttr 单位自身属性源（不含状态层叠加）：玩家实时属性表 / 灵兽实例映射
// （含 stat_mod 叠加）/ 法宝 Props / 敌方站位号。
func (fs *BattleState) baseAttr(fighterID int32, key string) (uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		v, ok := summonAttrs(s)[key]
		if ok {
			v = fs.applyAttrMod(fighterID, key, v)
		}
		return v, ok
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		v, ok := fabaoAttrs(f)[key]
		return v, ok
	}
	if e := fs.enemyByID(fighterID); e != nil {
		v, ok := fs.enemyAttrsFor(e)[key]
		return v, ok
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil || p.St.Attrs == nil {
		return 0, false
	}
	v, ok := p.St.Attrs[key]
	// 装备暴击类属性（等级/程度/抗暴击）：开战时快照在 FightPlayer 上，
	// 与基础属性相加；存档 st.Attrs 不写入，避免战斗结束污染角色面板。
	if b := p.BattleCritAttrs[key]; b > 0 {
		if ok {
			v += b
		} else {
			v, ok = b, true
		}
	}
	return v, ok
}

// applyStateAttr 把状态携带的属性增量叠加到基础值（activeState.Attrs 同键累加，
// 见 TurnCtx.StateAttrMods）：风怒用 value_formula 写 iQiangfeng，此前只挂在
// 状态表上、公式 scope 取不到（设计块 G"属性生效点缺"）。增量可负（降攻类
// debuff），钳 0 下限与 applyAttrMod 同口径。
func (fs *BattleState) applyStateAttr(fighterID int32, key string, v uint64) uint64 {
	if fs.Ctx == nil {
		return v
	}
	mods := fs.Ctx.StateAttrMods(fighterID)
	if len(mods) == 0 {
		return v
	}
	d, ok := mods[key]
	if !ok || d == 0 {
		return v
	}
	nv := int64(v) + d
	if nv < 0 {
		nv = 0
	}
	return uint64(nv)
}

// GearHPMaxBonus 装备 + 心法的气血上限加成（C-8 口径 A：战斗上限与面板一致）。
// 只作为 unitMaxHP 的 mods 层使用，绝不并入 FightPlayer.MaxHP。
func GearHPMaxBonus(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	var sum int64
	if b := EquipAttrBonus(st); b != nil {
		sum += b["iHpMax"]
	}
	if b := XinfaAttrBonus(st.Xinfa.Levels); b != nil {
		sum += b["iHpMax"]
	}
	return clampInt32(sum)
}

// GearMPMaxBonus 装备 + 心法的法力上限加成（与 GearHPMaxBonus 同构）。
func GearMPMaxBonus(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	var sum int64
	if b := EquipAttrBonus(st); b != nil {
		sum += b["iMpMax"]
	}
	if b := XinfaAttrBonus(st.Xinfa.Levels); b != nil {
		sum += b["iMpMax"]
	}
	return clampInt32(sum)
}

func clampInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// battlePct 是「当前值 / 上限」百分比的**唯一口径**：四舍五入到整数百分比，并钳到 0..100。
//
// 两条硬性约定：
//  1. 中间量用 int64 —— `hp * 100` 在 hp > 21,474,836 时会溢出 int32，
//     溢出后的负数会被下游 `if pct < 0 { pct = 0 }` 钳成 0（满血血条直接空）。
//  2. 同一血量在开战 15 帧 / 伤害帧 / 回蓝帧 / 换宠帧必须算出**同一个**百分比，
//     否则头顶血条会在帧之间跳动。所有下发 iHpPercent / iMpPercent 的地方
//     都必须走它，禁止再写第二套公式（历史问题 N-1 / N-5）。
func battlePct(cur, max int32) int32 {
	if max <= 0 {
		return 0
	}
	if cur < 0 {
		cur = 0
	}
	if cur > max {
		cur = max
	}
	return int32((int64(cur)*100 + int64(max)/2) / int64(max))
}

// unitMaxHP 是战斗内"某单位血上限"的唯一入口：按单位类型取 base，
// 再叠加状态层与灵兽 stat_mod 的 iHpMax；玩家额外叠加装备/心法（口径 A）。
// HPInfo、applyPlan、开战 15 帧、玄关百分比都只调它，禁止再写第二套公式。
func (fs *BattleState) unitMaxHP(fid int32) (int32, bool) {
	if fs == nil {
		return 0, false
	}
	if s := fs.summonByID(fid); s != nil {
		return fs.hpMaxWithMods(fid, int32(s.MaxHP)), true
	}
	if fs.fabaoByID(fid) != nil {
		return fightFabaoHP, true
	}
	if p := fs.playerOfFID(fid); p != nil {
		base := clampInt32(int64(p.MaxHP) + int64(p.GearHPMax))
		return fs.hpMaxWithMods(fid, base), true
	}
	for _, e := range fs.Enemies {
		if e.ID == fid {
			// 敌方与玩家/灵兽同口径：状态层 iHpMax 也要进入上限，
			// 否则公式 scope 已叠加、HPInfo/15 行却没叠加（H-10）。
			return fs.hpMaxWithMods(fid, e.MaxHP), true
		}
	}
	return 0, false
}

// unitMaxMP 是战斗内"某单位法力上限"的唯一入口（与 unitMaxHP 同构）。
func (fs *BattleState) unitMaxMP(fid int32) (int32, bool) {
	if fs == nil {
		return 0, false
	}
	if s := fs.summonByID(fid); s != nil {
		return fs.mpMaxWithMods(fid, int32(s.MaxMP)), true
	}
	if fs.fabaoByID(fid) != nil {
		return 0, true
	}
	if p := fs.playerOfFID(fid); p != nil {
		base := clampInt32(int64(p.MaxMP) + int64(p.GearMPMax))
		return fs.mpMaxWithMods(fid, base), true
	}
	for _, e := range fs.Enemies {
		if e.ID == fid {
			return fs.mpMaxWithMods(fid, e.MaxMP), true
		}
	}
	return 0, false
}

// HPInfo 实现 UnitStateSource：玩家在 PlayerHP/PlayerMax，灵兽在 SummonInstance，
// 法宝在固定 1/1（无血量字段），敌方在 Enemies。血量由结算引擎就地维护
// （fightturn.go applyPlan 直改字段），源只读不做快照，保证 handler 结算前
// 看到的始终是实时值。
func (fs *BattleState) HPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		mx, _ := fs.unitMaxHP(fighterID)
		return int32(s.HP), mx, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		_ = f
		return fightFabaoHP, fightFabaoHP, true
	}
	if p := fs.playerOfFID(fighterID); p != nil {
		mx, _ := fs.unitMaxHP(fighterID)
		return p.HP, mx, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.HP, e.MaxHP, true
		}
	}
	return 0, 0, false
}

// hpMaxWithMods 血量上限 + 状态层 iHpMax 增量（一夫当关 / 狂血 / 热血沸腾 /
// 固脉：desc「提高气血上限」「提高气血上限并回复」的**实际生效点**）。
//
// 背景（133 保真 E-F）：StateAttrMods 只把 iHpMax 叠加进公式属性 scope
// （fightplan.go StateAttrMods / fightflow 属性层），HPInfo 的 max 一直是字段原值
// → 上限只有 15 行显示、不参与血条百分比/回血钳制/承伤判定。
// 本函数让状态携带的 iHpMax 进入 HPInfo：状态到期即消失（自动恢复），
// 战斗收场写回存档仍用 PlayerMax 原值（fightflow.go 收场段），不污染角色面板。
func (fs *BattleState) hpMaxWithMods(fid int32, base int32) int32 {
	if fs.Ctx == nil {
		return base
	}
	d := fs.Ctx.StateAttrMods(fid)["iHpMax"] // nil map 读取返回 0
	// 灵兽 stat_mod 的 iHpMax（神兽 910 圣血「气血总共提升32106」）同样进入
	// 实际血上限——否则该被动只有属性面板值、不参与血条/承伤判定。
	if m := fs.SummonAttrMods[fid]; m != nil {
		d += m["iHpMax"]
	}
	if d == 0 {
		return base
	}
	n := int64(base) + d
	if n < 0 {
		n = 0
	}
	return clampInt32(n)
}

// mpMaxWithMods 法力上限 + 状态层/灵兽 stat_mod 的 iMpMax 增量（与 hpMaxWithMods 同构）。
func (fs *BattleState) mpMaxWithMods(fid int32, base int32) int32 {
	if fs.Ctx == nil {
		return base
	}
	d := fs.Ctx.StateAttrMods(fid)["iMpMax"]
	if m := fs.SummonAttrMods[fid]; m != nil {
		d += m["iMpMax"]
	}
	if d == 0 {
		return base
	}
	n := int64(base) + d
	if n < 0 {
		n = 0
	}
	return clampInt32(n)
}

// MPInfo 实现 UnitStateSource（T3.3）：玩家在 PlayerMP/PlayerMaxMP，灵兽在
// SummonInstance，法宝无法力概念（0/0，零耗蓝技能不查此源），敌方在 Enemies
// （StartFight 下发 15 时同一来源）。
func (fs *BattleState) MPInfo(fighterID int32) (int32, int32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		mx, _ := fs.unitMaxMP(fighterID)
		return int32(s.MP), mx, true
	}
	if fs.fabaoByID(fighterID) != nil {
		return 0, 0, true
	}
	if p := fs.playerOfFID(fighterID); p != nil {
		mx, _ := fs.unitMaxMP(fighterID)
		return p.MP, mx, true
	}
	for _, e := range fs.Enemies {
		if e.ID == fighterID {
			return e.MP, e.MaxMP, true
		}
	}
	return 0, 0, false
}

// Attrs 实现 UnitStateSource（T3.3 + §5.5）：玩家整套属性表（实时引用），
// 灵兽/法宝按实例字段映射，公式求值 scope 需全量注入；敌方取 enemyAttrs
// （仅 iSpeed=站位号，敌方无独立属性表，设计 §3.3）。
// 状态属性层与 Attr 同口径叠加：有增量时返回**拷贝**（PlayerAttrs 是存档实时
// 引用，绝不能把风怒的 iQiangfeng 增量写回存档——战斗结束会永久涨属性）。
func (fs *BattleState) Attrs(fighterID int32) (map[string]uint64, bool) {
	base, ok := fs.baseAttrs(fighterID)
	if !ok {
		return nil, false
	}
	if fs.Ctx == nil {
		return base, true
	}
	mods := fs.Ctx.StateAttrMods(fighterID)
	if len(mods) == 0 {
		return base, true
	}
	out := make(map[string]uint64, len(base)+len(mods))
	for k, v := range base {
		out[k] = v
	}
	for k, d := range mods {
		nv := int64(out[k]) + d
		if nv < 0 {
			nv = 0
		}
		out[k] = uint64(nv)
	}
	return out, true
}

// baseAttrs 单位自身属性表（不含状态层叠加）。
func (fs *BattleState) baseAttrs(fighterID int32) (map[string]uint64, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		attrs := summonAttrs(s)
		for k := range attrs {
			attrs[k] = fs.applyAttrMod(fighterID, k, attrs[k])
		}
		return attrs, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoAttrs(f), true
	}
	if e := fs.enemyByID(fighterID); e != nil {
		return fs.enemyAttrsFor(e), true
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil || p.St.Attrs == nil {
		return nil, false
	}
	if len(p.BattleCritAttrs) == 0 {
		return p.St.Attrs, true
	}
	out := make(map[string]uint64, len(p.St.Attrs)+len(p.BattleCritAttrs))
	for k, v := range p.St.Attrs {
		out[k] = v
	}
	for k, v := range p.BattleCritAttrs {
		out[k] += v
	}
	return out, true
}

// SkillList 实现 UnitStateSource（T3.3 + §5.5）：玩家技能表（PlayerState.Skills
// 实时引用，与 67 下发同一集合）；灵兽用 SummonInstance.Skills（字符串转 uint32，
// 非数字跳过）；法宝用 info_fabao_config 的 skill1..4（fabaoSkillIDs）；敌方无技能表。
// 技能公式仍从 skills_data.json 同一张表取（按 Kind 区分），不另建技能目录。
func (fs *BattleState) SkillList(fighterID int32) ([]uint32, bool) {
	if s := fs.summonByID(fighterID); s != nil {
		ids := make([]uint32, 0, len(s.Skills))
		for _, raw := range s.Skills {
			v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
			if err != nil || v == 0 {
				continue
			}
			ids = append(ids, uint32(v))
		}
		return ids, true
	}
	if f := fs.fabaoByID(fighterID); f != nil {
		return fabaoSkillIDs(f.TypeID), true
	}
	p := fs.playerOfFID(fighterID)
	if p == nil || p.St == nil {
		return nil, false
	}
	return p.St.Skills, true
}

// departPrefixOf 当前装备系（depart）对应的 3 位技能前缀；未配置返回空（不过滤）。
func departPrefixOf(st *PlayerState) string {
	g, ok := departGroup[st.School]
	if !ok {
		return ""
	}
	dep := st.Depart
	if dep == 0 {
		dep = departDefault
	}
	return g[dep]
}

// skillsForDepart 只保留当前系技能（被动/触发登记用）。真机 2026-12-03：
// 3 系被动串触发（风火/天命角色也吃到金光神盾/幸运）——技能表存的是全系已学
// 技能，但只有当前装备系的被动/触发应当生效。
func skillsForDepart(st *PlayerState) []uint32 {
	prefix := departPrefixOf(st)
	if prefix == "" || len(st.Skills) == 0 {
		return st.Skills
	}
	out := make([]uint32, 0, len(st.Skills))
	for _, sid := range st.Skills {
		if skillDepartPrefix(sid) == prefix {
			out = append(out, sid)
		}
	}
	return out
}

// castableSkillIDs 战斗 67 技能面板的唯一过滤管道（基线 castable_skill_list
// 同口径，stub_login.py:7294）：
//  1. 剔「不可放」：被动技（export 的 Passive 标记，is_passive 同源）+ 触发型
//     技（CD==0 且无耗蓝公式——热血沸腾/火种这类服务端自动生效技，_trigger_skill
//     同判据；desc 不以「被动」开头所以 Passive 抓不到）；
//  2. 只留当前装备系：前 3 位 == departGroup[school][depart]（每门派三职业，
//     三系技能完全不同；depart 0/未知回退 11，school 不认识时不做系过滤）；
//  3. 每组只留最高级：组键 = 去末 2 位（客户端 sub(skill_id,1,-3) 同款）；
//  4. 升序输出。
//
// 技能数据加载失败时退回原表（防御性：宁可面板多显示也不开天窗）。
func castableSkillIDs(st *PlayerState) []uint32 {
	raw := st.Skills
	if len(raw) == 0 {
		return nil
	}
	prefix := ""
	if g, ok := departGroup[st.School]; ok {
		dep := st.Depart
		if dep == 0 {
			dep = departDefault
		}
		prefix = g[dep]
	}

	data, err := LoadSkillData()
	out := make([]uint32, 0, len(raw))
	if err != nil {
		// 数据缺失：只做系过滤，不做被动/触发剔除
		for _, sid := range raw {
			if prefix != "" && skillDepartPrefix(sid) != prefix {
				continue
			}
			out = append(out, sid)
		}
		return out
	}

	blocked := func(sid uint32, info *SkillData) bool {
		if info == nil {
			return false
		}
		if info.Passive {
			return true
		}
		need := strings.TrimSpace(info.Need)
		return info.CD == 0 && (need == "" || need == "0")
	}
	// 每组最高级：last digit 大者胜（基线 _top_skills 组键 sid[:-2] 同款）
	best := map[uint32]uint32{}
	for _, sid := range raw {
		if prefix != "" && skillDepartPrefix(sid) != prefix {
			continue
		}
		if blocked(sid, data.ByID[skillIDString(sid)]) {
			continue
		}
		base := sid / 10 // 去末 1 位（等级位）；7 位 id 组键即前 5 位系+技能序号
		if cur, ok := best[base]; !ok || sid%10 > cur%10 {
			best[base] = sid
		}
	}
	for _, sid := range best {
		out = append(out, sid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// skillDepartPrefix 技能 id 的系前缀（前 3 位，151=玉虚宫风火等）。
func skillDepartPrefix(sid uint32) string {
	s := strconv.FormatUint(uint64(sid), 10)
	if len(s) < 3 {
		return ""
	}
	return s[:3]
}

// skillIDString 供 LoadSkillData.ByID 查表的技能 id 字符串。
//
// 必须是**自然长度**（"6455"、"1110101"），与导出表键一致；不能用 %07d 补零。
// 补零会让 `data.ByID["0006455"]` 查不到 → castableSkillIDs 的被动过滤直接放行，
// 同时客户端 `data.skill_config["0006455"]` 也查不到 → 技能名变 "???"、等级兜底为 1
// （2026-12-12 复核，对应反馈第 5、7 条）。
func skillIDString(sid uint32) string {
	return strconv.FormatUint(uint64(sid), 10)
}

// filterCastableSkillIDs 只做「被动/无耗蓝触发技剔除 + 每组最高级」，
// 不做职业系过滤——供灵兽 67 面板复用（灵兽没有装备系）。
func filterCastableSkillIDs(ids []uint32) []uint32 {
	if len(ids) == 0 {
		return nil
	}
	data, err := LoadSkillData()
	if err != nil {
		return ids
	}
	best := map[uint32]uint32{}
	for _, sid := range ids {
		if info := data.ByID[skillIDString(sid)]; info != nil {
			if info.Passive {
				continue
			}
			need := strings.TrimSpace(info.Need)
			if info.CD == 0 && (need == "" || need == "0") {
				continue
			}
		}
		// 每组（去末位等级）只保留最高级。
		base := sid / 10
		if cur, ok := best[base]; !ok || sid%10 > cur%10 {
			best[base] = sid
		}
	}
	out := make([]uint32, 0, len(best))
	for _, sid := range best {
		out = append(out, sid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// departGroup 门派 → 职业(depart) → 技能系 3 位前缀（基线 stub_login.py
// DEPART_GROUP 同表）：镇国府 致命/执言/问强、河洛 定远/无忧/风乱、
// 九黎 巫毒/圣巫/木正、西昆仑 重明/霜骨/雷翼、玉虚宫 风火/仁佑/天命、
// 八景宫 逍遥/混仪/太上。切换走 pid=635（login.go）。
var departGroup = map[int32]map[int32]string{
	1: {11: "111", 12: "112", 13: "113"},
	2: {11: "122", 12: "121", 13: "123"},
	3: {11: "131", 12: "132", 13: "133"},
	4: {11: "141", 12: "142", 13: "143"},
	5: {11: "151", 12: "152", 13: "153"},
	6: {11: "161", 12: "162", 13: "163"},
}

const departDefault = int32(11)

// BuildFightMsg 把命令流转成 321 帧（GBK 默认；中文命令需 UTF-8）。
func BuildFightMsg(cmds []fightbuilder.Cmd, utf8 bool) []byte {
	parts := make([]string, len(cmds))
	for i, c := range cmds {
		fs := make([]string, len(c))
		for j, v := range c {
			fs[j] = fmt.Sprint(v)
		}
		parts[i] = strings.Join(fs, ",")
	}
	return buildFightMsgString(strings.Join(parts, ";"), utf8)
}

// buildFightMsgString 构造 pid=321：[u32 len][bytes]。
// Python 用 GBK（errors=replace），个别命令（65/立即结束）用 UTF-8。
func buildFightMsgString(msg string, utf8 bool) []byte {
	p := u32LE(321)
	var b []byte
	if utf8 {
		b = []byte(msg)
	} else {
		// GBK 路径只发数字/英文，非 ASCII 用 ? 替换（与 Python errors=replace 一致）
		b = []byte(strings.Map(func(r rune) rune {
			if r < 128 {
				return r
			}
			return '?'
		}, msg))
	}
	p = append(p, u32LE(uint32(len(b)))...)
	return append(p, b...)
}

// BuildFightOperatorCmd 构造 66 可操作列表命令串。
// 客户端契约（fight_protocol.lua.dec「可操作列表」分支）：从第 2 个字段起
// 每个字段都必须是已登记 fighter_id（谁能下指令），混入其它数字会产生
// 幽灵单位。fighters 需按操作优先级排列（玩家在前，灵兽、法宝随后；
// 法宝用 fabaoFighterID 编码后的 id——T7 C3）。
func BuildFightOperatorCmd(fighters []int32) string {
	parts := make([]string, len(fighters)+1)
	parts[0] = "66"
	for i, f := range fighters {
		parts[i+1] = strconv.FormatInt(int64(f), 10)
	}
	return strings.Join(parts, ",")
}

// buildFightEnemies 按战斗类型构造敌方阵容（S3-1：从 StartFight 抽出，纯搬运）。
func buildFightEnemies(zhanmo bool) []*FightEnemy {
	if zhanmo {
		return []*FightEnemy{{ID: zhanmoFighterID, Name: "斩妖怪", Shape: 21001,
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2, Order: 13}}
	}
	// 用户 2026-12-03 指定：普通遇敌 5 个敌人，其中 2 个会释放法术
	// （道士 1510101 火海无涯 / 和尚 1510102，法系敌人在 enemyTurn 走
	// buildEnemySpellPlan，13 放法动画 + 技能表 effect_defs 效果）。
	slots := []int32{13, 8, 18, 12, 14}
	names := []string{"刀客", "剑客", "道士", "和尚", "山贼"}
	shapes := []int32{24001, 24002, 24003, 24004, 24006}
	skills := []string{"", "", "1510101", "1510102", ""}
	enemies := make([]*FightEnemy, 0, len(slots))
	for i, order := range slots {
		enemies = append(enemies, &FightEnemy{
			ID: fightEnemyBase + int32(i), Name: names[i], Shape: shapes[i],
			HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2,
			Order: order, SkillID: skills[i],
		})
	}
	return enemies
}

// FightMode 战斗来源标识：结算钩子按来源分发，避免普通战斗/副本战斗
// 误触发其他玩法的结算逻辑（玄关曾因无此标识而对所有战斗生效）。
type FightMode int32

const (
	FightModeNone     FightMode = 0 // 普通遇敌/未标注
	FightModeXuanGuan FightMode = 1 // 无极玄关挑战
	// FightModeChengtang 成汤之乱妖仆战：胜利结算走经验/物品发放+全服战报
	//（chengtang.go onChengtangFightEnd），普通遇敌/其它玩法不受影响。
	FightModeChengtang FightMode = 2
	// FightModeWanshou 万兽鼎任务魔念战：胜利只给接了对应阶段任务的玩家计数。
	FightModeWanshou FightMode = 3
	// FightModeNewbie 序章任务链战斗（杀蛇/打怪等简单战）。
	FightModeNewbie FightMode = 4
	// FightModeQuest 主线 QuestEngine 的 fight 步骤战斗：胜利推进 step 进度。
	FightModeQuest FightMode = 5
)

// FightOpts 战斗入口附加参数（S3-2 / S4 收口）。
// Zhanmo 由调用方显式传入，不再靠敌方阵容反推（旧做法"单敌且 ID 为
// zhanmoFighterID"在敌人配置变化时极易误判，影响 65 战斗目的与斩妖记功）。
type FightOpts struct {
	CopyID int32     // 副本/场景关联（暂未使用，留给乙阶段）
	Step   int32     // 战斗步骤/关卡（暂未使用，留给乙阶段）
	Mode   FightMode // 战斗来源：FightModeXuanGuan 时结算走玄关逻辑
	Zhanmo bool      // 是否斩妖战斗：决定 65 文案与胜利后的 ZhanmoKills 记功
	// WanshouStage 万兽鼎任务阶段 id（FightModeWanshou 时结算按它记击杀）。
	WanshouStage string
	// NewbieSlot 序章动态 NPC 槽位（FightModeNewbie：抓蛇环逐条打死记账）。
	NewbieSlot int32
	// AllDefendWin 智取门槛（杀劫副本 M003「守卫的抉择」，官方 2011-05 玩法口径）：
	// >0 时全队操作者主动防御连续该回合数 → 守卫放行判胜。0 = 不启用。
	AllDefendWin int32
	// WinMode 胜利口径："" = 敌方全灭；"boss" = 主怪死亡即胜，其余敌方逃跑。
	WinMode string
	// Phases 分阶段配置（BOSS 血量阈值触发）。
	Phases []FightPhaseSpec
	// AllyDamage 玩家侧助战每回合固定伤害（哪吒）。
	AllyDamage int32
	// PanelDesc 战斗内任务追踪面板模板（649）：支持 {p}=主怪血量百分比、
	// {k}=存活器魂数。空 = 本场不刷面板（普通战斗零开销）。
	PanelDesc string
}

// FightPhaseSpec 是一场战斗的一个阶段：BOSS 血量降到 HPRatio 及以下时触发。
type FightPhaseSpec struct {
	HPRatio          float64
	Units            []*FightEnemy
	TransformResID   int32
	TransformHPRatio float64
	AllyDamage       int32
	// Bubble 阶段切换喊话（BOSS 头顶，由 shajie_flow_data.json 的 phases[].bubble 下沉）。
	Bubble string
	// Skills 阶段切技能组（phases[].skills）：非空时把 BOSS 的技能换成这一组。
	// 敖丙 P1 用冰封+水击、P2 换横扫+无为、P3 换凌梦——不切组的话三个阶段
	// 打法完全一样，「阶段」就只剩外形变化。
	Skills []string
}

// FightResult 单名参战者的战斗结果（S4-1，决策 6）。
// 甲阶段只回满血蓝/回场/斩妖记功；乙阶段在此结构上挂经验/掉落/副本进度。
type FightResult struct {
	Win bool
	// ProtectedDied 本场有保护单位（杀劫副本「殿下」）死亡：判负原因之一，
	// 副本统计（成就 31032）用。
	ProtectedDied bool
	// Enemies 本场敌方单位的结算快照：杀劫副本成就（31030 同回合死亡 /
	// 31031 未变身死亡 / 31032 保护单位死亡）按它判定。
	Enemies []EnemyFightStat
}

// EnemyFightStat 是战斗结束时一个敌方单位的统计快照。
type EnemyFightStat struct {
	ID          int32
	Name        string
	Protected   bool
	Dead        bool
	DeathTurn   int32
	Transformed bool
}

// enemyStats 采集本场全部敌方单位的结算快照（成就判定数据）。
func (fs *BattleState) enemyStats() []EnemyFightStat {
	if fs == nil {
		return nil
	}
	out := make([]EnemyFightStat, 0, len(fs.Enemies))
	for _, e := range fs.Enemies {
		if e == nil {
			continue
		}
		out = append(out, EnemyFightStat{
			ID: e.ID, Name: e.Name, Protected: e.Protected,
			Dead: e.HP <= 0, DeathTurn: e.DeathTurn, Transformed: e.Transformed,
		})
	}
	return out
}

// StartFight 单人开战包装（S3-3）：旧签名与帧序不变，内部委托 StartPartyFight。
func (s *Server) StartFight(sess *session, zhanmo bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	s.StartPartyFight(sess, []int32{int32(sess.actor.State.UID)}, buildFightEnemies(zhanmo), FightOpts{Zhanmo: zhanmo})
}

// StartPartyFight 队伍战斗入口（S3-2..S3-4）：按 participants 顺序逐人建
// FightPlayer 与单位登记，slot0 保留旧站位（单人逐帧等价）；触发者排第一。
// 会话/存档缺失的成员跳过并告警，绝不 panic。
func (s *Server) StartPartyFight(leaderSess *session, participants []int32, enemies []*FightEnemy, opts FightOpts) *BattleState {
	if leaderSess == nil || leaderSess.actor == nil || leaderSess.actor.State == nil {
		return nil
	}
	st := leaderSess.actor.State
	uid := st.UID
	// 已在战斗中拒绝重复入场：session 指针可能因重登失效，battleReg 是权威。
	if fs := leaderSess.getBattle(); fs != nil && fs.Active && !fs.Finishing {
		log.Printf("fight: uid=%d 已在战斗中，拒绝重复入场", uid)
		return nil
	}
	if s.IsInBattle(uid) {
		log.Printf("fight: uid=%d 已在战斗登记表中，拒绝重复入场", uid)
		return nil
	}

	fs := &BattleState{
		Active: true, Turn: 1,
		Mode: opts.Mode, Zhado: opts.Zhanmo, CopyID: opts.CopyID, CD: map[string]int32{}, AllDefendWin: opts.AllDefendWin,
		NewbieSlot:     opts.NewbieSlot,
		WanshouStage:   opts.WanshouStage,
		PendingCharges: map[int32]*CastPlan{},
		FinishDelay:    s.FinishDelay,
		TickGapDelay:   s.TickGap,
		DrawDoneWait:   s.DrawDoneWait,
		Sessions:       map[uint32]*session{},
		Teams:          s.Teams,
	}
	fs.WinMode = opts.WinMode
	fs.Phases = opts.Phases
	fs.AllyDamage = opts.AllyDamage
	fs.PanelDesc = opts.PanelDesc
	if len(fs.Phases) > 0 {
		fs.PhaseDone = make([]bool, len(fs.Phases))
	}
	if opts.Mode == FightModeXuanGuan {
		fs.XuanGuanLevel = opts.Step
	}

	// joining 保存每名参战者的玩家状态/会话/槽位，后续各阶段按同一顺序处理。
	// 槽位按下标（原始 participants 下标）取，跳过的成员不会让后面的人前移。
	type joiningPlayer struct {
		fp   *FightPlayer
		sess *session
		slot [3]int32
	}
	joining := make([]joiningPlayer, 0, len(participants))
	for i, fid := range participants {
		playerUID := uint32(fid)
		sess := leaderSess
		if playerUID != uid {
			sess = s.lookupSession(playerUID)
			if sess == nil || sess.actor == nil || sess.actor.State == nil {
				log.Printf("fight: 参战 uid=%d 无有效会话/存档，跳过", playerUID)
				continue
			}
		}
		pst := sess.actor.State
		slot := fightSlotForIndex(i)
		fp := &FightPlayer{
			UID: playerUID, St: pst, HeroFID: fid, Order: fightSlotHeroOrder(slot),
			MaxHP: clampInt32(int64(pst.HPMax)), HP: clampInt32(int64(pst.HPMax)),
			MaxMP: clampInt32(int64(pst.MPMax)), MP: clampInt32(int64(pst.MPMax)),
			GearHPMax: GearHPMaxBonus(pst), GearMPMax: GearMPMaxBonus(pst),
			BackScene: pst.SceneID, BackX: pst.PosX, BackY: pst.PosY,
			BattleCritAttrs: BattleCritEquipAttrs(pst),
		}
		fs.addPlayer(fp)
		fs.Participants = append(fs.Participants, fid)
		joining = append(joining, joiningPlayer{fp: fp, sess: sess, slot: slot})
	}
	fs.LeaderUID = uid
	fs.Enemies = enemies

	// 单位登记（设计 §4.3）：先在 Ctx 里建齐全部单位，再赋 sess.battle，
	// 保证「battle 可见 ⇒ Ctx 就绪」不变量。顺序与旧单人口径一致：
	// Ctx → 各英雄 → 各灵兽/法宝 → 敌人 → SetSource。
	fs.Ctx = NewTurnCtx()
	for _, j := range joining {
		fp, pst, slot := j.fp, j.fp.St, j.slot
		fs.Ctx.RegisterAt(fp.HeroFID, UnitHero, 1, fightSlotHeroOrder(slot))
		// §5.5：出战灵兽/法宝按存档 id 追加登记（force=1，站位取英雄之后连续值）。
		// 未出战（id=0）或实例缺失时不登记，避免幽灵单位进 66 列表。
		if su := fs.summonInstance(fp.UID, pst.FightSummonID); su != nil {
			// 登记口径统一到 registerSummonUnit（开战 / 玩家召唤 / 同仇敌忾
			// 375·385 三条路径共用，避免各自维护一份而漂移）。
			registerSummonUnit(fs, fp, su, fightSlotSummonOrder(slot))
		}
		if fa := fs.fabaoInstance(fp.UID, pst.FightFabaoID); fa != nil {
			fid := fabaoFighterID(fp.UID, fa.FabaoID)
			fs.Ctx.RegisterAt(fid, UnitFabao, 1, fightSlotFabaoOrder(slot))
			fs.OpOwner[fid] = fp.UID
			fp.FabaoFID = fid
		}
	}
	for _, e := range fs.Enemies {
		ut := UnitEnemy
		if e.Protected {
			ut = UnitProtected
		}
		fs.Ctx.RegisterAt(e.ID, ut, 2, e.Order)
		// 无敌单位（白眼娘）：挂永久「无敌」状态，emitDamage 全免（含 DOT），
		// 客户端打上去只见 0 伤害；胜利只依赖清完全部分裂小怪。
		if e.Invincible {
			fs.Ctx.AddState(e.ID, &activeState{Key: "无敌"})
		}
	}
	// 注入实时状态源：attackHandler 经 TurnCtx 读 iAttack 与目标血量（设计 §4.2）
	fs.Ctx.SetSource(fs)

	// 逐人算被动技能/自动技/满血/触发（顺序与旧单人实现一致）。
	for _, j := range joining {
		fp, pst := j.fp, j.fp.St
		activeSkills := skillsForDepart(pst)
		registerPassivesAtStart(fs.Ctx, fp.HeroFID, activeSkills, pst.Attrs)
		// 服务端自动生效技（热血沸腾 +33% 上限、求诊常驻仰生）不上 67 面板。
		applyAutoStartSkills(fs, pst, activeSkills)
		// 开战满血：按最终上限（状态层 + 装备/心法）初始化当前血量与法力。
		if mx, ok := fs.unitMaxHP(fp.HeroFID); ok && mx > 0 {
			fp.HP = mx
		}
		if mx, ok := fs.unitMaxMP(fp.HeroFID); ok && mx > 0 {
			fp.MP = mx
		}
		// 玩家技能表里的 trigger 声明登记（风怒等）。
		registerPlayerTriggers(fs.Ctx, fp.HeroFID, activeSkills)
	}

	// Ctx 就绪后再绑 sess.battle 与会话表（每个队友都要绑定，否则队友的
	// 325/324 无处投递）。S2-B 的发包通道按 Sessions 表逐人下发。
	for _, j := range joining {
		j.sess.setBattle(fs)
		fs.bindSession(j.fp.UID, j.sess)
		s.registerBattle(j.fp.UID, fs)
	}

	// 开战发包段（60/65/62/64/15/67/70/66/6/18/19/16）：复用 S2-B 按人改造
	// 后的 sendBattleOpenFrames，绝不退回到按 sess 单发。
	s.sendBattleOpenFrames(fs, 0)
	// 开启第 1 回合操作者队列并武装 30s 超时定时器（设计 §4.4）
	fs.beginTurn()
	// 无极玄关：机制抽签/来源改名/开战喊话（普通战斗 Mode!=XuanGuan 时静默）。
	s.xuanGuanBattleStart(fs)
	// 编成开场喊话（设计 §13.2）：BOSS 与机制怪各揭第一句（「巡海夜叉在此！左护
	// 海魂，右随海魄，谁敢近前！」「这片海，是我的墨池。」）。只对配了 bubble 的
	// 单位发，普通战斗零开销。
	s.fireBattleOpenBubbles(fs)
	// 战斗内任务追踪面板首刷（649）：进战就看到「李艮 100% · 左海魂封治疗，右
	// 海魄群伤」，玩家第一回合就知道该先处理谁。
	s.refreshBattlePanel(fs)
	s.armTurnFightTimer(leaderSess)
	// 整场超时兜底：回合级/连接级都失效时，至少有一处能强制收场。
	maxDur := s.FightMaxDuration
	if maxDur <= 0 {
		maxDur = fightMaxDurationDefault
	}
	fs.armBattleTimer(maxDur, func() {
		if !fs.Active || fs.Finishing {
			return
		}
		log.Printf("fight: 整场超时强制收场 uid=%d turn=%d", uid, fs.Turn.Load())
		s.FinishFight(fs, fs.anySession(), false)
	})
	log.Printf("fight: uid=%d 开战 zhanmo=%v 敌人=%d", uid, fs.Zhado, len(fs.Enemies))
	return fs
}

// sendBattleOpenFrames 开战发包段：广播 60/65，逐单位 62（英雄/灵兽/敌人），
// 逐 owner 64 法宝，全员 15 初始血蓝，按 owner 67/70 面板，按玩家个性化 66/6，
// 再广播 18/19/16 并重发 6 就绪帧。
//
// only=0 为正常开战：所有帧广播给本场全员。
// only=uid 为重连/顶号重放：只把完整开场快照发给指定玩家，其他玩家零收帧。
// 状态构造（开始时机/敌方阵容/单位登记/满血初始化）在 StartFight 完成；本方法
// 只负责下行，拆分后 S3 的 StartPartyFight 可复用同一段发包逻辑。fs 为 nil
// 时静默返回。
func (s *Server) sendBattleOpenFrames(fs *BattleState, only uint32) {
	if fs == nil {
		return
	}
	send := func(payload []byte) {
		if only == 0 {
			s.broadcastBattle(fs, payload)
			return
		}
		s.sendBattleTo(fs, only, payload)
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
	// 每个玩家各自出战的灵兽各一条，全员广播。
	for slotIdx, fid := range fs.Participants {
		p := fs.playerOfFID(fid)
		if p == nil {
			continue
		}
		summonOrder := fightSlotSummonOrder(fightSlotForIndex(slotIdx))
		for _, sFID := range p.SummonFIDs {
			su := fs.summonInstance(p.UID, uint32(sFID))
			if su == nil {
				continue
			}
			name := su.Name
			if name == "" {
				name = strconv.FormatUint(uint64(su.TypeID), 10)
			}
			send(buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
				su.SummonID, name, summonOrder, su.Resid), true))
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
		s.sendBattleTo(fs, target, buildFightMsgString("67,"+strconv.Itoa(int(id))+","+
			strings.Join(parts, ","), false))
	}
	sendPanel70 := func(target uint32, id int32, buttons string) {
		s.sendBattleTo(fs, target, buildFightMsgString(fmt.Sprintf("70,%d,%s", id, buttons), false))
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
			// 灵兽 67 面板与玩家同口径过滤：被动/触发技不进战斗法术栏（反馈第 5 条）。
			if ids, ok := fs.SkillList(sFID); ok {
				sendPanel67(p.UID, sFID, filterCastableSkillIDs(ids))
			}
			sendPanel70(p.UID, sFID, "attack,skill,defense,hold")
		}
	}
	// 66 可操作列表按玩家个性化（S2-18）：每个玩家只收本机英雄 + 本机灵兽。
	for _, playerUID := range fs.playerUIDs() {
		if !allow(playerUID) {
			continue
		}
		s.sendBattleTo(fs, playerUID,
			buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
	}
	// 92 不可召唤列表：客户端召唤面板默认列出英雄全部宠物
	// （fight_info.lua.dec:789 get_summon_prop_list），必须靠这条命令把「已在场/
	// 已战死」的实例剔除，否则玩家会反复召唤同一只、服务端只能空过。开战时
	// 先发一次，换宠后由 summonSwapField 重发。
	s.sendSummonForbidden(fs, only)
	// 6 准备完毕：66 里每个 op 都必须单独发一条 6（stub_login.py 同款）。
	// 旧实现只发玩家，客户端一直等灵兽/法宝就位 → 真机"点了技能没反应"。
	for _, playerUID := range fs.playerUIDs() {
		if !allow(playerUID) {
			continue
		}
		s.sendReadyFrames(fs, playerUID)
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
		s.sendReadyFrames(fs, playerUID)
	}
}

// sendReadyFrames 给单个玩家发其本机可操作者的 6 就绪帧（localOperators(uid)）。
// 两个调用点——开战 66 之后（Python 帧 70-71）、每回合 16,60 之后（Python 帧
// 75-76）。客户端在 16,60 后收到这批 6 才进入可输入状态；漏发则玩家点技能
// 不发 325，表现成"点了技能没反应、全程我方零出手"。
// 多人时每个玩家只收到自己英雄/灵兽的 6（别人的 op 由别人自己收），避免串台；
// 单人时 localOperators(uid)==turnOperators()，输出与改造前一致。
func (s *Server) sendReadyFrames(fs *BattleState, uid uint32) {
	for _, op := range fs.localOperators(uid) {
		s.sendBattleTo(fs, uid, buildFightMsgString(fmt.Sprintf("6,%d", op), false))
	}
}

// enemyTurn 旧实现已删除（T4.2）：单 builder casterID 固定 900001 把所有怪
// 的攻击合并成一次施法，是"敌方只有一人动作"的根因；新版在 fightturn.go，
// 每只活怪独立一条 7…8、走 composer 唯一出口。

// FinishFight 结束战斗（胜利/失败/逃跑三路径统一收场，设计 §3.4）：
// 只发"战斗立即结束"(UTF-8)，不发 61（互斥，Python 踩坑：_really_end 二次执行崩客户端）；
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
func (s *Server) HandleDrawDone(sess *session, payload []byte) {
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
		s.beginNextTurn(sess, fs, armedFor)
	}
}

// onFightEnd 每名参战者战斗结束后的结算钩子（S4-1，决策 6）。
// fs 是本场战斗状态：按 Mode 分发来源专属结算，避免玄关等玩法把普通战斗
// 也当成自己的胜利。fs 为 nil（测试手工调用）时只走杀劫钩子，保持旧行为。
func (s *Server) onFightEnd(fs *BattleState, uid uint32, r FightResult) {
	// E5：杀劫副本按人结算；nil 钩子保持甲阶段空行为不变。
	if s.ShajieFightEnd != nil {
		s.ShajieFightEnd(uid, r)
	}
	// 无极玄关战斗结算：仅本场来源为玄关时触发。
	if fs != nil && fs.Mode == FightModeXuanGuan && s.XuanGuanFightEnd != nil {
		s.XuanGuanFightEnd(uid, r)
	}
	// 成汤之乱按人结算：经验+物品（战报在 FinishFight 收场时一次性发出）。
	if fs != nil && fs.Mode == FightModeChengtang {
		s.onChengtangFightEnd(uid, r.Win)
	}
	// 主线 QuestEngine 战斗结算：胜利推进 fight 步骤（可多场）。
	if fs != nil && fs.Mode == FightModeQuest {
		if actor := s.World.ByUID(uid); actor != nil && actor.State != nil {
			if sess := s.lookupSession(uid); sess != nil {
				s.QuestOnFightWin(sess, actor.State, r.Win)
			}
		}
	}
	// 序章引擎战斗结算：胜利推进 fight/count 步骤，失败时按 FightLoseAdvance 标记推进到下一个对话点。
	if fs != nil && fs.Mode == FightModeNewbie {
		if actor := s.World.ByUID(uid); actor != nil && actor.State != nil {
			if sess := s.lookupSession(uid); sess != nil {
				s.NewbieOnFightEnd(actor.State, sess, r.Win, fs.NewbieSlot)
			}
		}
	}
	// 普通遇敌胜利：记入当天战斗场次（【升级推荐】每日历练的计数来源）。
	// 只认 FightModeNone，副本/玄关/序章/任务战都不混进来。
	if fs != nil && fs.Mode == FightModeNone && r.Win {
		if s.World != nil {
			if actor := s.World.ByUID(uid); actor != nil && actor.State != nil {
				AddDailyKill(actor.State)
				// 队伍≥2 人的胜利另记一份，给「阵法修炼」日常用。
				if s.Teams != nil && len(s.Teams.MemberUIDs(uid)) >= 2 {
					AddDailyTeamKill(actor.State)
				}
			}
		}
	}
	// 装备耐久损耗：新旧装备共用一套，只扣当前组，胜/负点数由规则表给。
	// s.World 在纯逻辑测试里可能为 nil（无 World 上下文），需判空。
	if s.World != nil {
		if actor := s.World.ByUID(uid); actor != nil && actor.State != nil {
			if ApplyFightDurabilityLoss(actor.State, r.Win) > 0 && s.EquipDurabilityChanged != nil {
				s.EquipDurabilityChanged(uid)
			}
		}
	}
}

func (s *Server) FinishFight(fs *BattleState, sess *session, win bool) {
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
			s.unregisterBattle(fp.UID, fs)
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
		s.saveCoord(st, "fight_return")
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
		ps := s.lookupSession(uid)
		if win && fs.Mode == FightModeWanshou && fs.WanshouStage != "" &&
			st.WanshouQuestID == fs.WanshouStage {
			s.advanceWanshouAfterKill(ps, st, fs.WanshouStage)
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
	// 收场演绎等待（2026-12-02 用户报告"最后一回合还没演绎动作直接退出战斗"）：
	// 对齐基线 _finish_fight 时序（stub_login.py:2128-2147）——发「战斗立即结束」
	// 前等死亡/倒地动画播完（默认 4s；_really_end 直接终止演绎队列，提前发
	// 就是"看着像瞬移回城"）。基线顺序：sleep 4.0 → 立即结束 → sleep 1.5 → 回城。
	delay := fs.FinishDelay
	if delay <= 0 {
		delay = fightFinishDelayDefault
		// 一回合内动作组越多，客户端演绎队列越长：固定 4s 在「群攻秒全团 +
		// 灵兽 + 法宝」这种扎堆回合里不够，0 提前打断播放。按每组 1s 递增，
		// 封顶 15s（录像实证：M001 一回合 7 组动作，4s 只能播完一半）。
		// 仅生产默认路径生效；测试显式注入的短 FinishDelay 不受影响。
		fs.TurnMu.Lock()
		groups := fs.TurnActionGroups
		fs.TurnMu.Unlock()
		if extra := time.Duration(groups) * time.Second; extra > 0 {
			delay += extra
			if delay > 15*time.Second {
				delay = 15 * time.Second
			}
		}
	}
	// 每个参战玩家独立一路：同一时刻收到收场包，各自 1.5s 后重建自己的场景角色。
	// 旧实现只有入口 sess 一路，队友因此永远卡在战斗场景。
	// 成汤之乱战报：收场时刻全服广播一次（结果已定，不等演绎；
	// 钩子 nil 时静默跳过——测试/未接公告环境安全）。
	if win && fs.Mode == FightModeChengtang {
		s.chengtangVictoryReport(fs)
	}
	for _, f := range frames {
		go func(f fightEndFrame) {
			if win {
				// 胜利：客户端把最后一回合演绎队列播完会发 324，这里收到即
				// 立即收场；没收到则按原延迟兜底（与原行为一致）。
				select {
				case <-fs.FinishConfirm:
					// 客户端已确认播完，跳过剩余演绎等待。
				case <-time.After(delay):
					// 未收到确认：保持原有兜底延迟。
				}
			} else {
				time.Sleep(delay)
			}
			// 收场等待期间可能发生顶号/重连：优先取 byUID 最新连接，其次战斗
			// 会话表，最后才回退收场时刻捕获的旧 session（H-6）。
			ps := s.lookupSession(f.uid)
			if ps == nil {
				ps = fs.sessionOf(f.uid)
			}
			if ps == nil {
				ps = f.sess
			}
			if ps != nil && !ps.closed.Load() {
				s.sendPacket(ps, buildFightMsgString("战斗立即结束", true))
			}
			time.Sleep(1500 * time.Millisecond)
			// 回城必须重建场景内角色实体（28 只切场景，不建 role）：旧实现只发
			// 28 + NPC，真机表现为看不到角色、无法移动（2026-12-03 用户报告）。
			// S4-4：统一走 leaveFightTo——回场全序列 + 宠物栏重建 + 清 sess.battle
			// 一条路径收口（逃跑/掉线复用同一函数）。
			s.leaveFightTo(f.uid, f.scene, f.x, f.y)
			// 结算钩子（S4-1）：按人调用，空实现不改变现有行为；乙阶段在此挂
			// 经验/掉落/副本进度。
			s.onFightEnd(fs, f.uid, FightResult{
				Win: win, ProtectedDied: fs.protectedDead(), Enemies: fs.enemyStats(),
			})
			log.Printf("fight: uid=%d 战斗结束回城 scene=%d（收场演绎等待 %v）", f.uid, f.scene, delay)
		}(f)
	}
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
