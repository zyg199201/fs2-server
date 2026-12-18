package fs2server

import (
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// fightflow.go —— 战斗四入口（Python stub_login.py:2111-2500 简化移植）。
// 范围：开战 → 玩家 325 指令 → 回合结算（WireBuilder 命令流）→ 敌方反击 →
// 全灭 → 结束回城。技能伤害走 skills_data.json 公式 + skillpkg.EvalExpr。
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
	// SurrenderDelay 服输后的延迟回合数（T5 消费）：0 = 立即逃跑（既有口径）；
	// >0 = 所有应击杀敌人清空后先愣住 N 回合再发 83 逃跑。零值兼容。
	SurrenderDelay int32
	// SplitInto / SplitBoomRatio 死亡分裂（官方 2011-05 玩法口径 + 用户 2026-12-05
	// 补充）：该单位死亡时**爆炸**——对全体玩家各扣 MaxHP*SplitBoomRatio 的气血
	// （原服 10%），并按 SplitInto 即时添加战士（40）入场新单位（大宝死→2 小宝，
	// 小宝死→2 小小宝）。SplitInto 空但 SplitBoomRatio>0 = 只爆炸不分裂（小小宝）。
	SplitBoomRatio float64
	SplitInto      []SplitEnemySpec
	// Invincible 无敌单位（白眼娘，用户 2026-12-05 拍板）：全程不吃任何伤害、
	// 不计入「必须击杀」；开战时由 StartFight 挂永久「无敌」状态。
	Invincible bool
	// InvincibleWhile 未解无敌的解除条件（玲珑塔「遁龙桩锁着木吒」）：值是另一个
	// 单位的名字。开战时同样挂「无敌」状态，但**它一死就摘掉**（spawnSplits 处理），
	// 且该单位本身仍计入「必须击杀」——先拆桩才能收尾这场。
	InvincibleWhile string
	// LinkSpawn 死亡刷怪（玲珑塔「桩碎刷宝剑」）：本单位阵亡时按此编成刷怪（40 入场，
	// 攻击/防御/技能一次带全）。与 SplitInto 可同时存在：爆炸/分裂照旧，刷怪另算。
	LinkSpawn []LinkSpawnSpec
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
	// DeathEnrageStat / DeathEnrageValue 本单位阵亡时给存活主怪的永久加成
	// （「黏蛭被拆→口水怪发狂」）：atk/def/speed 比例，同队累积。
	DeathEnrageStat  string
	DeathEnrageValue float64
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
	// ProtectDrain 保护单位每回合流失值（梦境朝歌「心防」）：>0 时，若本单位存活
	// 且当回合未被控制，回合末扣本场 protected 单位这么多气血，归零判负。
	ProtectDrain int32
	// ProtectDrainUnit 指定受流失的保护单位名（空 = 本场全部 protected 一起扣）。
	ProtectDrainUnit string
	// Devour 吞噬己方单位（梦境朝歌病魔）：nil = 不吞噬。
	Devour *DevourSpec

	// —— 临潼关（sj_ltg）机制（2026-12-14 用户拍板）——
	// ReviveTurns 死亡后 N 回合满血原地复活（0 = 不复生）；ReviveLeft 剩余次数
	// （-1 = 无限；0 = 用尽）。原服「小怪快速复活」，复生同时触发雷箭。
	ReviveTurns int32
	ReviveLeft  int32
	// SoulOnDeath 阵亡时给本场魂能 BOSS 加几层魂能。
	SoulOnDeath int32
	// SoulCredited 该单位的阵亡魂能是否已入账（复生后不再重复计）。
	SoulCredited bool
	// Soul 本单位的魂能配置（只配在 BOSS 上；nil = 无关）。
	Soul *ShajieFlowSoul
	// FleeAtHPRatio >0：气血跌到该比例即逃跑（不经击杀）；Fled 记已逃。
	FleeAtHPRatio float64
	// FleeOnlyIfPeerAlive 只有其它 BOSS 还活着才逃（先杀雷开 → 殷破败背水）。
	FleeOnlyIfPeerAlive bool
	// FleeBuffAtk / FleeBuffSpeed 逃跑时给存活 BOSS 的永久加成比例。
	FleeBuffAtk   float64
	FleeBuffSpeed float64
	Fled          bool
	// —— 冰冻岐山（sj_bdqs）机制 ——
	// Object 场景物件型敌方单位（营前火堆）：可以被攻击、但**不参与击杀计数**。
	// 它必须同时配 surrender，友军清空后由引擎发 83「逃跑」，战斗才收得掉；
	// 只配 object 不配 surrender 会让「敌方永远不全灭」，战斗拖到超时。
	Object bool
	// PurgeOnHit 被任意伤害命中时触发解封（清全队 cannot_act + 按比例回血）。
	// 每回合至多一次，回合号记在 BattleState.BonfireTurn。
	PurgeOnHit bool
	// PurgeHealRatio 解封时的回血比例（自身 MaxHP 口径）；0 = 默认 6%。
	PurgeHealRatio float64
	// PurgeBubble 解封喊话（389，火堆自己喊）。
	PurgeBubble string
	// —— 定时孵化（冰冻岐山蛛卵）——
	// HatchTurns >0：从第 HatchTurns 回合起，每到它的整数倍回合孵出 HatchUnits，
	// 卵自身退场（83 逃跑）。HatchLimit 是场上同类孵化物上限（0 = 不限）。
	HatchTurns  int32
	HatchUnits  []HatchUnitSpec
	HatchLimit  int32
	HatchBubble string
}

// HatchUnitSpec 是「孵出来的一只」的入场编成（40 即时添加战士）。
// 与 SplitEnemySpec 的区别：它按回合定时产出，不是死亡瞬间产出；
// HP 是显式值（蛛卵孵化的小蜘蛛血量固定，不按 BOSS 比例）。
type HatchUnitSpec struct {
	Name  string
	Shape int32
	HP    int32
	Order int32
	Skill string
}

// DevourSpec 是「BOSS 吞掉自己人」的机制参数（梦境朝歌病魔）。
// EveryTurns 每 N 回合一次；Target 按名字找被吞单位；HealPct / AtkPct 是
// 吞噬后 BOSS 回血（MaxHP 比例）与攻击提升（比例）。
type DevourSpec struct {
	EveryTurns int32
	Target     string
	HealPct    float64
	AtkPct     float64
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

// LinkSpawnSpec 是「死亡刷怪」的入场编成（玲珑塔「遁龙桩碎了 → 宝剑小怪出鞘」）。
// 与 SplitEnemySpec 的区别：它不是只有血量的分裂碎片，而是**完整单位**——攻击、
// 防御、速度、技能、喊话在开战时就按难度解析好，死亡瞬间只分配 fighter_id。
// 数据层是 shajie_flow_data.go 的 link_death_spawn，入口见 toLinkSpawnSpecs。
type LinkSpawnSpec struct {
	Name        string
	Shape       int32
	Order       int32
	HP          int32
	Atk         int32
	Def         int32
	Speed       int32
	Grade       int32
	Skill       string
	Skills      []string
	Bubble      string
	DeathBubble string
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
	// DevourCount 本场 BOSS 吞掉己方单位的次数（梦境朝歌：成就 31019「病魔没吃到
	// 双子就死」按它判定 0 次）。零值 = 从未吞噬，其它战斗恒 0。
	DevourCount int32
	// DrainTicks 心防已流失的回合数（调试/面板口径，不参与判定）。
	DrainTicks int32
	// bubbleMu / bubbleSaid 战斗内喊话去重（见 fight_bubble.go）：key 形如
	// "open:900001" / "hp:900001:0.70" / "phase:0" / "die:900004"。惰性建表，
	// 零值 BattleState（手工构图测试）可直接用，不需要额外初始化。
	bubbleMu   sync.Mutex
	bubbleSaid map[string]bool
	// PanelDesc 战斗内任务追踪面板模板（649，见 fight_panel.go）：{p}=主怪血量
	// 百分比、{k}=存活器魂数。空 = 不刷面板。
	PanelDesc string
	// EnrageAtk/EnrageDef/EnrageSpeed 阵亡累积加成（death_enrage）：己方单位倒下
	// 时给存活主怪永久加的比例，与器魂 aura 同口径叠加（TurnMu 保护写）。
	EnrageAtk, EnrageDef, EnrageSpeed float64
	// panelMu / panelSig 面板去重签名（十个百分点台阶 + 器魂数）：只在台阶变化
	// 或器魂被拆掉时才推 649，避免每回合刷同一条文本。
	panelMu  sync.Mutex
	panelSig string
	// CopyID 副本/场景关联（FightOpts.CopyID 落库；成汤之乱战斗携带妖仆所在
	// 场景 id，战胜战报用它查地图名。此前该字段一直未落库，本次启用）。
	CopyID    int32
	Zhado     bool // 是否斩妖战斗
	Finishing bool // 幂等：结束只发一次

	// —— 临潼关（sj_ltg）战场计数器 ——
	// SoulCfg / SoulEnergy 魂能（噬魂魔）：面板 {k} 与 BOSS 攻击加成同源；
	// SoulEnergyMax 本场曾达到的最高层数（成就 31023 判定用）。
	SoulCfg       *ShajieFlowSoul
	SoulEnergy    int32
	SoulEnergyMax int32
	SoulFeastDone bool
	// ArrowDamage / ArrowTimes 雷箭：复活事件射箭，记录每次发射时刻（31022）。
	ArrowDamage int32
	ArrowTimes  []int64
	// FleePeerHPPct 最近一次 BOSS 逃跑时，**另一只存活 BOSS** 的气血百分比
	// （31024「雷开 >90% 时击退殷破败」判定用）；FledNames 记逃跑者名字。
	FleePeerHPPct int32
	FledNames     []string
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

	// —— 组队阵法（2026-12-13）——
	// LineupID 队伍阵法 id（0 = 无阵法；单人/未选阵战斗恒 0，站位与属性逐帧等价）。
	// LineupLevel 队长在该阵上的等级（1..5），决定全队加成数值。
	// LineupEyes 阵眼号(=站位 order) → 占用者 fighter_id（只登记本场参战的英雄/
	// 灵兽；阵眼没人时该眼不加成）。加成按「阵眼占用者存活」动态生效，见 Attr。
	LineupID    int32
	LineupLevel int32
	LineupEyes  map[int32]int32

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

	// DelayedRevives 延迟复活队列（玄火针 163050「下回合开始」语义）：死亡当刻
	// 只登记，回合末 tick 阶段统一执行并下发（见 flushDelayedRevives）。
	DelayedRevives []delayedRevive

	// —— 杀劫副本特殊战斗机制 ——
	// SplitNext 死亡分裂新单位的 fighter_id 生成器（fightEnemySplitBase 起递增，
	// 与开战编成的 fightEnemyBase+i 不冲突）。
	SplitNext int32
	// AllDefendWin 智取门槛（杀劫副本 M003「守卫的抉择」，官方 2011-05 玩法口径）：
	// >0 时启用——全队操作者**主动防御**连续该回合数，守卫放行，战斗判胜。
	AllDefendWin int32
	// AllDefendTurns 已连续「全队主动防御」的回合数（智取计数，非全防回合清零）。
	AllDefendTurns int32
	// BonfireTurn 本回合已生效的解封火堆回合号（冰冻岐山）：同回合多次攻击火堆
	// 只解一次、只回一次血。0 = 本场还没生效过。
	BonfireTurn int32
	// Hatched 已孵化的卵 fighter_id → 孵化回合号（冰冻岐山蛛卵）：
	// 同一只卵只孵一次，避免它在 3/6/9 回合反复生。
	Hatched map[int32]int32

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

	// FinishWord 收场结果词（61「战斗结束」第二字段，客户端只存进
	// ctx.last_fight_result 供战报回放用）。空 = 按胜负取「胜利/失败」；
	// 最后一名玩家逃跑收场前置「逃跑」。
	FinishWord string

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

// fightFinishDelayDefault 收场前的最小让位窗口（默认路径）。
//
// 2026-12-15 口径变更：旧值 4s + 1s×动作组数（封顶 15s）是"猜客户端要演多久"，
// 因为那时发的是「战斗立即结束」（硬拆场），发早了会截断倒地/离场特效。改发 61
// 之后不需要猜了——61 只是排进客户端演绎队列的一条 end 命令，队列播放完、
// can_execute_end 闸门放行才拆场，所以服务端再等 4 秒纯属白等（用户实测：
// 敌我任一方全灭后要干等好几秒才切场景）。
//
// 现在这个值只负责一件事：保证 61 排在本回合最后一批动作组之后。同一会话的
// 写队列是有序的，动作组在 FinishFight 返回前就已入队，200ms 足够覆盖任何
// 异步结算写帧；留这点余量只为兜底"收场前还有一笔补帧在途"。
const fightFinishDelayDefault = 200 * time.Millisecond

// fightFinishLeaveGap 61 发出后到发 28 回场之间的间隔。
//
// 客户端收到 61 会在 cfight.end 里立刻 pause(true) 游戏 socket，此后到达的
// 28/角色重建帧全部落在缓冲里，等 _really_end 末尾 pause(false) 才按序处理
// （同一个模式客户端自己进场景时也在用：set_scene.lua.dec:104-114 加载地图
// 期间 pause，期间下发的 NPC 帧不能丢）。所以这里不需要等演绎——等得越久，
// 客户端拆场后反而要多等这么久才收到回场帧。300ms 只用来避免回场帧与收场
// 信号挤在同一批发送里。
const fightFinishLeaveGap = 300 * time.Millisecond

// fightEscapeReplayWait 单人逃跑退出时 61「战斗结束,逃跑」到 28 回场的间隔。
// 83 演出（"XX逃跑了!!!" + 灵兽离场）在 61 之前就已下发，客户端会先播完再拆场，
// 28 在暂停窗口里缓冲即可，不需要在这里干等 1.2s。
const fightEscapeReplayWait = 300 * time.Millisecond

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
// 当前 Go 侧没有该表的加载器——fightpkg.LoadFightTables 只加载 client_skill/fight_status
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
