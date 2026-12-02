package fs2server

import "sort"

// fightplan.go —— 施法计划中间表示（IR）与回合上下文（设计 §4.1/§4.3/§4.5）。
// 所有指令（attack/skill/defense/escape/item/fabao…）的产出物统一为 CastPlan，
// composer（T2.2）把每个 CastPlan 机械映射成一条 WireBuilder 命令流（321 帧下发）。
// 本文件只做类型 + 单位登记 + Flags/Linger 存取；composer/handler/结算分别属 T2.2/T3.x/T4.x。

// CastPlan 一次施法计划（设计 §4.1）。
type CastPlan struct {
	CasterID int32         // 施法者 fighter_id（玩家/灵兽/法宝/怪物）
	SkillID  string        // 必须存在于客户端 client_skill 表（die/xuli 等内置键除外）
	Force    int32         // 13 放法落点 force
	Order    int32         // 13 放法落点 order
	Groups   []ActionGroup // 1..2 动作组（1 组或多组连击）
	Tick     bool          // tick 壳计划（T4.6 dot/控制回合结算）：castPlan 走 ComposeTick——壳无 11/12/13（基线 _xk_tick 同款），Force/Order/CasterID 不上线
	// NoCast 无施法动作壳（ComposePose：7,skill/1/…/2/8，不带 11/12/13）。
	// 两个用途（设计块 B，基线 stub_login._send_charge_pose /
	// _charge_drop_dead_targets 同款）：
	//  ① 蓄力姿势组：蓄力特效来自 50,self,xuli 状态本身（客户端
	//     fighter.update_addon_effect 读 fight_status_config.xuli.effect_list），
	//     带 13 会把施法动作先播一遍、释放时再播一遍；
	//  ② 蓄力释放组剥光已死目标后"整组打空"：13/12 是冲到那格打一下的开关，
	//     留着就是对着尸体空挥，但 51,self,xuli 必须保留清蓄力状态。
	NoCast bool
	// Release 蓄力释放计划（数据 xuli>0 的主动技）：handler 只打标记，缓存到
	// BattleState.PendingCharges 归回合引擎——settleTurn 在敌方行动之后按蓄力
	// 单位速度降序释放（设计块 B 规则 3"本回合所有人动作完成后依次释放"）。
	Release bool
}

// ActionGroup 一个动作组（321 消息内部 1…2 一段）。
// 行类型字段与 fightbuilder.WireBuilder 的方法签名一一对应（composer 直接映射）。
type ActionGroup struct {
	Hits     []int32      // 3 受击；派生字段（W3）：由 Rows(hit=true)/Dies 派生，不可独立成组
	Rows     []EffectRow  // 4 加血/5 加法（负=伤害）
	Percents []PercentRow // 15 属性（iHpPercent/iMpPercent/…）
	Addons   []AddonRow   // 50/51/52（addon_id 必须在 fight_status 表）
	Dies     []int32      // 50,die + 82（同组三条件由 composer 校验，W2）
	Quits    []int32      // 82 死亡离场
	Escapes  []int32      // 83 逃跑
}

// EffectRow 一条 4 加血/5 加法行，映射 WireBuilder.Damage(target, value, kind, crit, hit)。
type EffectRow struct {
	Target int32  // 目标 fighter_id
	Value  int32  // 正=治疗/回蓝，负=伤害
	Kind   string // "hp" 走 4 / "mp" 走 5
	Crit   bool   // 暴击标记（4 行第 4 字段"暴击"）
	Hit    bool   // 是否进 3 受击列表（W3）
}

// PercentRow 一条 15 属性行，映射 WireBuilder.Percent(target, prop, value)。
type PercentRow struct {
	Target int32
	Prop   string // 如 iHpPercent / iMpPercent
	Value  int32
}

// AddonRow 一条状态行（50 挂 / 51 清 / 52 参数），映射 WireBuilder.Addon / ClearAddon。
// Clear=false 时 Bout/Params 透传 Addon（Params 非空自动发 52）；Clear=true 走 ClearAddon（51）。
type AddonRow struct {
	Target int32
	Key    string // addon_id，必须存在于 fight_status 表（设计 §4.6）
	Bout   *int32 // 状态持续回合数（可空）
	Params []int32
	Clear  bool // true = 51 清除
}

// UnitType 参战单位类型（设计 §4.3）：skillHandler 按 op 的单位类型
// 路由技能目录与公式源；敌方 AI 与 skillHandler 共用同一张单位表。
type UnitType int32

const (
	UnitHero   UnitType = iota // 玩家角色（skills_data.json，7 位 id）
	UnitSummon                 // 灵兽（宠物技能目录，M5 接入）
	UnitFabao                  // 法宝（法宝技能目录，M5 接入；客户端发包前 op 已换成法宝 id）
	UnitEnemy                  // 敌方怪物
)

// TurnCtx.flags 的键值常量（设计 §3.2/§4.7③：控制标记统一定义在此，
// 避免 handler 间魔法串不一致；原约定"T4.1 接入时统一定义"，T3.4 起启用）。
const (
	// FlagDefending 防御中：本回合敌方伤害减半（enemyTurn 结算读取），回合收尾清除。
	FlagDefending = "defending"
	// FlagEscapeRequested 已发逃跑指令：收场结算读到即 FinishFight(sess,false)
	//（不记斩妖，设计 §3.2/§3.4）。
	FlagEscapeRequested = "escape_requested"
	// FlagNoAct 本回合被控（不可操作）：写入归 T4.6 控制效果；操作者队列
	// 生成 66 列表时过滤带此标记的单位（设计 §4.4"被控单位不在列表"）。
	FlagNoAct = "noact"
	// FlagTaunted 被嘲讽/仇恨中：enemyTurn 生成怪出手时强制目标改向 tauntBy
	// 记录的嘲讽者（睥睨天下/一夫当关/挑衅/一线斩/十字斩，M5）。
	FlagTaunted = "taunted"
	// FlagUntargetable 不可选中（封印/隐身/镜天/道生一）：resolveTargets 过滤
	// 该单位、enemyTurn 无法指定其为受击目标（M5）。
	FlagUntargetable = "untargetable"
)

// rageCapDefault 激怒值默认上限（基线 _rage_cap 31315，九方 gain 注记同源；
// 蓄势被动按公式覆盖——SetResourceCap）。
const rageCapDefault = int32(31315)

// LingerTick 挂账效果登记（设计 §4.7③）：施法时登记，引擎在回合收尾统一
// 结算（tick CastPlan 走同一 composer），回合数用尽自动 51 清除。
type LingerTick struct {
	Target  int32             // 目标 fighter_id
	Key     string            // fight_status addon_id（回合用尽后按它发 51）
	Formula string            // 伤害/回复公式（EvalExpr）；空串 = 纯状态登记（无跳伤/跳血，到期只清状态与 Flag）
	Rounds  int32             // 剩余回合数
	Scope   map[string]uint64 // 公式变量快照（登记时冻结——基线 _xk_set 在施放时冻结 dmg 的同款口径，跳伤不受中途 buff 干扰）
	Flag    string            // 到期要清的 Flags 键（如 FlagNoAct）；空 = 纯状态（到期只发 51）
	Heal    bool              // true = 每回合发回血行（hot：雨泽咒/露华引/泥偶术），false = 扣血（dot）
	// RestoreMP true = 每回合发回蓝行（镜天 desc「持续回复…法力」）；Formula 为
	// 回蓝公式（by_id formulas[1]=(iQiangshui+N)/4）。与 Heal 互斥（hp/mp 两条行）。
	RestoreMP bool
	// MPFormula 与 Heal 共存时的"同帧回蓝"公式（镜天：每回合 hp+mp 各一行）。
	// Heal=true 时用 MPFormula；纯回蓝用 RestoreMP+Formula。
	MPFormula string
	Growth    float64 // 每跳乘数递增（钻心蛊 2.0 翻倍/清谈 1.5）；<=1 无递增
	Mult      float64 // 当前跳乘数（内部递推：dmg=base*Mult; Mult*=Growth）
	Layers    int32   // 叠层数（毒箭/反噬 max_layers）：跳伤 = 公式值×层数
	Spread    bool    // 到期传染（风魂：回合归 0 时感染敌方随机一个单位）
	// Owner 施法者 fighter_id（星落 30% 转化口径 A 的治疗归属，设计块 D）。
	// 登记点 applyDotState 只冻结环境快照，本字段由 tickLingers 从
	// Scope["__caster"]（skillHandler 构建公式 scope 时写入）惰性回填——不依赖
	// 效果引擎改动，保持 LingerTick 字段的单一写者（回合引擎）。
	Owner int32
	// DealtTotal 本 DOT 已累计的实际跳伤合计（设计块 D 口径 A）：tickLingers
	// 每跳按实际扣减累加（不含施放瞬时首跳——那部分已由施放回合的 heal 段
	// 结算），到期最后一跳按 heal 段 ratio 再结算一次转化治疗。
	DealtTotal int64
	// InstantSettled instant 首跳已在施放回合结算（设计块 D 口径：总跳数 =
	// instant 1 跳 + 后续 turns-1 跳 = turns）。登记点 applyDotState 的新登记
	// 分支按 dot 声明的 instant 置位；tickLingers 首次 tick 见到它时**只递减
	// 回合/续期、不发跳伤行**（否则 instant dot 会比设计多跳 1 次：星落实测
	// 5 跳 vs 设计 4 跳），并把标记写回 false。restack 分支不结算 instant，
	// 因此不置位。
	InstantSettled bool
}

// activeState 单位身上的一个活动状态（M5 服务端权威模型）：dispel/purge/
// copy_state/refresh/伤害减免查询都要读它，不再只靠客户端 50 行。
type activeState struct {
	Key      string           // fight_status addon_id（同 AddonRow.Key）
	Turns    int32            // 剩余回合数（0 = 永久，如尸爆）
	Negative bool             // 负面状态（debuff/dot/control/taunt 记 true，purge 只清负面）
	Traits   []string         // 状态携带的原语标签（immune_control/untargetable/heal_bonus_pct/heal_down_pct/vulnerable_pct/...）
	Attrs    map[string]int32 // 状态挂的属性行（attr→value，debuff 降攻/破甲加攻镜像）
	Params   map[string]any   // 原始声明透传（reduce/absorb_cap_formula/transfer_to_caster 等伤害/治疗扣减读取）
	Layers   int32            // 层数（祭剑/破甲/毒箭等层数驱动状态）
}

// stateTraits 读取状态的原语标签集合（小数组线性查即可，状态数个位数）。
func (s *activeState) hasTrait(t string) bool {
	for _, x := range s.Traits {
		if x == t {
			return true
		}
	}
	return false
}

// shieldPool 吸收池（M5：同袍/蚩尤之力/长生散/苦行 cap）：shared=true 时多个
// 成员单位共享同一池（keyed by 状态 key）；击爆可选触发 on_break 钩子。
type shieldPool struct {
	Key          string            // fight_status addon_id（即状态 key）
	Members      map[int32]bool    // 参与成员（shared 池：范围内全部单位）
	Amount       int64             // 剩余吸收量
	PhysicalOnly bool              // true = 只吸收物理伤害（蚩尤之力）
	ReduceOnly   bool              // true = 减免型（苦行：减免量计入池耗）
	OnBreakRain  bool              // 击爆时成员获得雨泽咒（同袍 _why）
	formula      string            // 击爆雨泽咒的热式（同袍冻结快照）
	scope        map[string]uint64 // 击爆雨泽咒的求值快照
}

// UnitStateSource 单位实时状态源（设计 §4.2 属性源的最小接口）。
// handler 只经 TurnCtx 只读访问施法者属性与目标血量，不直接摸 BattleState；
// 实线实现由 BattleState 提供（StartFight 注入），测试注入桩。
type UnitStateSource interface {
	// Attr 查询单位战斗属性（如 iAttack），与 PlayerState.Attrs 同名；
	// 单位无此属性或无属性表返回 ok=false。
	Attr(fighterID int32, key string) (uint64, bool)
	// HPInfo 查询单位当前血量与血量上限；未登记单位返回 ok=false。
	HPInfo(fighterID int32) (hp, maxHP int32, ok bool)
	// MPInfo 查询单位当前法力与法力上限（skillHandler 扣蓝与 iMpPercent 行用，
	// T3.3）；未登记单位返回 ok=false。
	MPInfo(fighterID int32) (mp, maxMP int32, ok bool)
	// Attrs 查询单位整套战斗属性（skillHandler 公式求值用——EvalExpr 的变量
	// 名取自公式任意引用，须全量注入 scope，单键 Attr 不够，T3.3）。
	// §5.5：灵兽/法宝由 BattleState 按实例字段映射，公式键名与技能表一致。
	Attrs(fighterID int32) (map[string]uint64, bool)
	// SkillList 查询单位技能表（skillHandler 校验 skillID∈单位技能表用）：
	// 玩家=PlayerState.Skills（与 67 下发同一集合）；灵兽=实例 Skills 转 uint32；
	// 法宝=info_fabao_config 的 skill1..4（§5.5）。公式统一取 skills_data.json。
	SkillList(fighterID int32) ([]uint32, bool)
}

// unitPos 一格站位：62 添加战士下发的阵营与站位号（FighterAt 寻址用）。
type unitPos struct {
	force int32 // 1=我方 2=敌方（fightflow 62 下发口径，设计 §3.3）
	order int32 // 站位号，取值见 StartFight 敌方槽位表（此处不逐值列举，防双份数据漂移）
}

// TurnCtx 回合上下文：单位表 / 控制标记 / Linger 注册口。
// handler 只依赖 TurnCtx、只产出 CastPlan（设计 §4.2）。挂在 BattleState 上，
// 与战斗同生命周期，无跨协程共享（StartFight/325 处理在同一收包链路）。
// 回合号由 BattleState.Turn 持有（避免双字段分叉），T4.x 回合引擎需要时再引入。
type TurnCtx struct {
	units     map[int32]UnitType         // fighter_id -> 单位类型（62/64 登记时写入）
	positions map[int32]unitPos          // fighter_id -> 站位（62 添加战士时登记，FighterAt 寻址）
	flags     map[int32]map[string]bool  // fighter_id -> 控制标记集（如 "noact" 本回合不可操作）
	cds       map[int32]map[string]int32 // fighter_id -> skill_id -> 剩余回合冷却（战斗内 CD，T3.3）
	cdPending []cdNotice                 // 本回合待发 42 登记列表（SetCD 时记录，settleTurn 20 之后消费）
	src       UnitStateSource            // 实时状态源（StartFight 注入；未注入时属性/血量查询返回 ok=false）
	Lingers   []LingerTick               // dot/hot/控制注册口（回合尾由 tickLingers 消费）

	// —— M5 效果引擎基建 ——
	states   map[int32][]*activeState   // fighter_id -> 活动状态表（dispel/purge/减伤查询的服务端权威源）
	tauntBy  map[int32]int32            // 被嘲讽单位 -> 嘲讽者 fighter_id（enemyTurn 强制目标改向）
	shields  map[string]*shieldPool     // 状态 key -> 吸收池（shared 池跨成员共享）
	res      map[int32]map[string]int32 // fighter_id -> 资源名 -> 数值（rage/soul/skull，基线 skill_mechanics 同套）
	resCap   map[int32]map[string]int32 // fighter_id -> 资源名 -> 上限（蓄势被动改 rage 上限，默认 rageCapDefault）
	passives map[int32][]string         // fighter_id -> 已学被动组 id 列表（开战时登记，伤害/治疗/施法钩子查询）

	// —— M5.6 触发框架（fighttrigger.go）——
	triggers     map[int32][]TriggerDef // fighter_id -> 触发声明（开战登记，fireTriggers 按 on 过滤）
	enterFired   map[int32]bool         // enter 一次性语义（首回合触发后不再重复）
	TriggerDepth int32                  // 触发链深度（防互递归：trigger→cast_skill→trigger 限深 2）

	// —— 蓄力延时（招差术 142060）——
	// fighter_id -> 剩余延时回合数：>0 时 releasePendingCharges 跳过释放并保留
	// 蓄力计划，下一回合末再尝试（客户端保持 xuli 蓄力动画）。由 delay_charge
	// 原语写入、回合末释放阶段消费。
	chargeDelay map[int32]int32

	// —— 蓄力释放阶段（2026-12-02 修正：效果延迟到敌方行动之后执行）——
	// PendingChargeCmds 本回合待释放的蓄力指令：姿势阶段只缓存 cmd（不执行
	// 效果/扣蓝/CD），回合末 releasePendingCharges 重新 Resolve 执行完整效果
	// 并下发释放组——否则封印类蓄力技在敌方行动前就生效（凌梦真机实证：
	// 蓄力当回合敌方 4 个直接 FlagNoAct 不出手）。
	PendingChargeCmds []FightCmd
	// ReleasePhase true = 当前 Resolve 处于蓄力释放阶段：skillHandler 走完整
	// 效果路径并在组末追加 51,self,xuli 清姿势。
	ReleasePhase bool
}

// cdNotice 一条待发 42 技能CD 包的登记（T4.3）：SetCD 时记录本回合施放过的
// （施法者,技能），settleTurn 在 20 之后取走逐条下发（见 SetCD 注释）。
type cdNotice struct {
	uid   int32 // 线上 42 包的 uid = 战斗内 fighter id（非玩家账号 uid）
	skill string
}

// NewTurnCtx 创建空上下文。
func NewTurnCtx() *TurnCtx {
	return &TurnCtx{
		units:       map[int32]UnitType{},
		positions:   map[int32]unitPos{},
		flags:       map[int32]map[string]bool{},
		cds:         map[int32]map[string]int32{},
		states:      map[int32][]*activeState{},
		tauntBy:     map[int32]int32{},
		shields:     map[string]*shieldPool{},
		res:         map[int32]map[string]int32{},
		resCap:      map[int32]map[string]int32{},
		passives:    map[int32][]string{},
		triggers:    map[int32][]TriggerDef{},
		enterFired:  map[int32]bool{},
		chargeDelay: map[int32]int32{},
	}
}

// AddChargeDelay 累加目标的蓄力延时（招差术 142060：desc「使目标的施法蓄力延时+1」）。
func (c *TurnCtx) AddChargeDelay(fid int32, n int32) {
	if n <= 0 {
		return
	}
	if c.chargeDelay == nil {
		c.chargeDelay = map[int32]int32{}
	}
	c.chargeDelay[fid] += n
}

// AddPendingChargeCmd 缓存一条待释放的蓄力指令（姿势阶段调用，不执行效果）。
func (c *TurnCtx) AddPendingChargeCmd(cmd FightCmd) {
	c.PendingChargeCmds = append(c.PendingChargeCmds, cmd)
}

// TakePendingChargeCmds 取走并清空蓄力指令列表（回合末释放阶段消费一次）。
func (c *TurnCtx) TakePendingChargeCmds() []FightCmd {
	out := c.PendingChargeCmds
	c.PendingChargeCmds = nil
	return out
}

// ChargeDelayOf 查询目标剩余蓄力延时回合数。
func (c *TurnCtx) ChargeDelayOf(fid int32) int32 { return c.chargeDelay[fid] }

// ConsumeChargeDelay 消费 1 回合延时（releasePendingCharges 调用）；返回消费前的值。
func (c *TurnCtx) ConsumeChargeDelay(fid int32) int32 {
	d := c.chargeDelay[fid]
	if d > 0 {
		c.chargeDelay[fid] = d - 1
	}
	return d
}

// ClearChargeDelay 清除延时残留（无蓄力计划的目标，回合末释放阶段收尾调用）。
func (c *TurnCtx) ClearChargeDelay(fid int32) { delete(c.chargeDelay, fid) }

// Register 登记参战单位类型（64 添加法宝等无固定站位单位用；62 添加战士走 RegisterAt）。
func (c *TurnCtx) Register(fighterID int32, ut UnitType) {
	c.units[fighterID] = ut
}

// RegisterAt 登记参战单位类型与站位（62 添加战士时调用）。
// force：1=我方 2=敌方（与 62 下发的第 3 参一致）；order：62 下发的站位号。
func (c *TurnCtx) RegisterAt(fighterID int32, ut UnitType, force, order int32) {
	c.units[fighterID] = ut
	c.positions[fighterID] = unitPos{force: force, order: order}
}

// FighterAt 按（阵营, 站位）寻址 fighter_id（设计 §3.2/§4.3）。
// 客户端 325 的 force/order 是目标逻辑位：1=我方 2=敌方，order 为 62 下发的站位号。
// 找不到返回 ok=false——客户端不会发无效目标，发了属异常，由调用侧报错，
// 不静默改打别的目标。
func (c *TurnCtx) FighterAt(force, order int32) (fighterID int32, ok bool) {
	for id, p := range c.positions {
		if p.force == force && p.order == order {
			return id, true
		}
	}
	return 0, false
}

// SetSource 注入实时状态源（StartFight 开战时调用；测试可注入桩）。
func (c *TurnCtx) SetSource(src UnitStateSource) {
	c.src = src
}

// AttrOf 查询单位战斗属性（iAttack 等）；源未注入或单位无此属性返回 ok=false。
func (c *TurnCtx) AttrOf(fighterID int32, key string) (uint64, bool) {
	if c.src == nil {
		return 0, false
	}
	return c.src.Attr(fighterID, key)
}

// HPInfoOf 查询单位当前血量与上限（普攻的 15 iHpPercent 行按伤害后百分比计算）。
// 源未注入或单位未登记返回 ok=false。
func (c *TurnCtx) HPInfoOf(fighterID int32) (hp, maxHP int32, ok bool) {
	if c.src == nil {
		return 0, 0, false
	}
	return c.src.HPInfo(fighterID)
}

// MPInfoOf 查询单位当前法力与上限（skillHandler 扣蓝与 15 iMpPercent 行，T3.3）。
// 源未注入或单位未登记返回 ok=false。
func (c *TurnCtx) MPInfoOf(fighterID int32) (mp, maxMP int32, ok bool) {
	if c.src == nil {
		return 0, 0, false
	}
	return c.src.MPInfo(fighterID)
}

// AttrsOf 查询单位整套战斗属性（skillHandler 公式求值的 scope 来源，T3.3）。
// 源未注入或单位无属性表返回 ok=false。
func (c *TurnCtx) AttrsOf(fighterID int32) (map[string]uint64, bool) {
	if c.src == nil {
		return nil, false
	}
	return c.src.Attrs(fighterID)
}

// SkillsOf 查询单位技能表（skillHandler 校验 skillID∈玩家技能表，T3.3）。
// 源未注入或单位无技能表返回 ok=false。
func (c *TurnCtx) SkillsOf(fighterID int32) ([]uint32, bool) {
	if c.src == nil {
		return nil, false
	}
	return c.src.SkillList(fighterID)
}

// UnitOf 查询单位类型；未登记返回 ok=false。
func (c *TurnCtx) UnitOf(fighterID int32) (UnitType, bool) {
	ut, ok := c.units[fighterID]
	return ut, ok
}

// SummonIDs 返回已登记的灵兽（UnitSummon）fighter_id，升序排列保证
// 66 可操作列表生成稳定可复现（设计 §4.4，操作者队列用）。
func (c *TurnCtx) SummonIDs() []int32 {
	return c.unitIDsOf(UnitSummon)
}

// FabaoIDs 返回已登记的出战法宝（UnitFabao）fighter_id，升序排列。
// T7 C2：法宝必须进 66 列表，客户端才拿得到 op 发 325 走 fabao handler；
// id 是 fabaoFighterID 编码后的战斗 id（T7 C3），与 62/15/Ctx 同一空间。
func (c *TurnCtx) FabaoIDs() []int32 {
	return c.unitIDsOf(UnitFabao)
}

func (c *TurnCtx) unitIDsOf(ut UnitType) []int32 {
	ids := []int32{}
	for id, u := range c.units {
		if u == ut {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// SetFlag 给单位设置控制标记（如 FlagDefending 防御减伤）。
// flag 取值常量统一定义在本文件顶部，避免 handler 间魔法串不一致。
func (c *TurnCtx) SetFlag(fighterID int32, flag string) {
	if c.flags[fighterID] == nil {
		c.flags[fighterID] = map[string]bool{}
	}
	c.flags[fighterID][flag] = true
}

// HasFlag 查询单位是否带某控制标记。
func (c *TurnCtx) HasFlag(fighterID int32, flag string) bool {
	return c.flags[fighterID][flag]
}

// ClearFlag 清除单位的控制标记（51 清状态时同步调用）。
func (c *TurnCtx) ClearFlag(fighterID int32, flag string) {
	delete(c.flags[fighterID], flag)
}

// SetCD 登记技能施放后的冷却回合数（战斗内 CD，T3.3），并记录"本回合待发
// 42"通知（T4.3 消费）。42 包归属约定（设计 §4.5 + Python 基线 stub_login.py
// 同款）：42,uid,skill,cd 在 composer 之外、20 **之后**由回合引擎发——先 20
// 再发，避免客户端 cmd_bout_end(20) 把刚设的值又减 1。消费方式：settleTurn
// 在 20 后调 TickCDs 整表减 1（与客户端 cmd_bout_end(20) 自减同口径），随后
// 对取走的待发列表逐条发 42（值取递减后的 CDLeft，双端显示逐回合同步）。
// 组流失败由 undoSetCD 整体回滚（CD 登记与待发通知一并撤销）。
// rounds=0 表示无冷却，仍登记以保留"发 42,uid,skill,0"的完整信息。
func (c *TurnCtx) SetCD(fighterID int32, skillID string, rounds int32) {
	if c.cds[fighterID] == nil {
		c.cds[fighterID] = map[string]int32{}
	}
	c.cds[fighterID][skillID] = rounds
	// 记录本回合待发 42（同 (uid,skill) 去重：正常一回合一次施放，重复登记只留首条）
	for _, n := range c.cdPending {
		if n.uid == fighterID && n.skill == skillID {
			return
		}
	}
	c.cdPending = append(c.cdPending, cdNotice{uid: fighterID, skill: skillID})
}

// takeCDNotices 取走本回合待发 42 登记列表（取走即清空，settleTurn 消费一次）。
func (c *TurnCtx) takeCDNotices() []cdNotice {
	ns := c.cdPending
	c.cdPending = nil
	return ns
}

// undoSetCD 撤销一次 SetCD（评审 Important-2a 口径）：CastPlan 组流失败时由
// 结算侧调用——技能没施放成功就不留 CD：删 cds 表对应键（CDLeft 回到未登记
// 态，服务端不会在下回合静默拒绝一个客户端认为可用的技能）并移除待发 42
// 通知（客户端没看到的施法不洗 CD 显示），保证"客户端看到的流"与"服务端
// 状态"同进退。时机保证：调用点在 resolveOperatorCmd 循环内（20/TickCDs 之前），
// 与 TickCDs 无交错；且能走到 SetCD 的技能此前必无 >0 的 CD 条目（否则已被
// CD 闸拒绝），删键不会误伤历史条目。
func (c *TurnCtx) undoSetCD(uid int32, skill string) {
	delete(c.cds[uid], skill)
	out := c.cdPending[:0]
	for _, n := range c.cdPending {
		if n.uid == uid && n.skill == skill {
			continue
		}
		out = append(out, n)
	}
	c.cdPending = out
}

// CDLeft 查询技能剩余冷却回合数；未登记返回 (0,false)。
// skillHandler 的 CD 检查用：剩余 >0 即拒绝施放。
func (c *TurnCtx) CDLeft(fighterID int32, skillID string) (int32, bool) {
	left, ok := c.cds[fighterID][skillID]
	return left, ok
}

// AdjustCDByGroup 按 6 位组前缀调整单位已登记技能 CD（落星 143070：desc
// 「施放后后羿射日的技能冷却回合-1」）。CD 表键是 7 位技能 id，6 位组 id
// 精确匹配永远失效，必须按前缀遍历；匹配项登记 42 待发通知让客户端同步。
func (c *TurnCtx) AdjustCDByGroup(fighterID int32, group string, delta int32) {
	if c.cds[fighterID] == nil {
		return
	}
	for k, v := range c.cds[fighterID] {
		if len(k) <= len(group) || k[:len(group)] != group {
			continue
		}
		nv := v + delta
		if nv < 0 {
			nv = 0
		}
		c.cds[fighterID][k] = nv
		dup := false
		for _, n := range c.cdPending {
			if n.uid == fighterID && n.skill == k {
				dup = true
				break
			}
		}
		if !dup {
			c.cdPending = append(c.cdPending, cdNotice{uid: fighterID, skill: k})
		}
	}
}

// AddCDAll 调整单位全部已登记技能的 CD（cd_up 效果：玄之又玄 +2、
// 众妙之门 -999 重置、太上回阳施法者全技能 +1）；下限 0。
func (c *TurnCtx) AddCDAll(fighterID int32, delta int32) {
	for k, v := range c.cds[fighterID] {
		nv := v + delta
		if nv < 0 {
			nv = 0
		}
		c.cds[fighterID][k] = nv
	}
}

// TickCDs 回合收尾整表减 1（对齐客户端 cmd_bout_end(20) 的自减，fight.go 注释
// "客户端 cmd_bout_end(20) 会把所有技能 cd_bout 各减 1"）。回合引擎 T4.3 在
// 每回合唯一的 20 处调用；减到 0 的条目保留（CDLeft 语义：0 不拦施放）。
func (c *TurnCtx) TickCDs() {
	for _, m := range c.cds {
		for k, v := range m {
			if v > 0 {
				m[k] = v - 1
			}
		}
	}
}

// AddLinger 登记 dot（技能施放时调用）。同 (target,key) 已有登记则**原地替换**——
// 基线 _addon_list 每单位同名状态单条，重施法=刷新回合数；2026-12-02 修复：
// 旧实现 append 叠加，双 linger（如凌梦封印+六棱再封同目标）在旧者到期时
// RemoveState 把新封印状态连坐删除（录像 18-59-07 回合2：900003 封 4 回合
// 当回合即被 51 清=「提前解封」），且 keep-check 把 FlagNoAct 卡死（敌方永久
// 静止实证）。
func (c *TurnCtx) AddLinger(tick LingerTick) {
	for i := range c.Lingers {
		if c.Lingers[i].Target == tick.Target && c.Lingers[i].Key == tick.Key {
			c.Lingers[i] = tick
			return
		}
	}
	c.Lingers = append(c.Lingers, tick)
}

// RemoveLinger 移除 dot（回合数用尽发 51 清除时调用）。
func (c *TurnCtx) RemoveLinger(target int32, key string) {
	out := c.Lingers[:0]
	for _, t := range c.Lingers {
		if t.Target != target || t.Key != key {
			out = append(out, t)
		}
	}
	c.Lingers = out
}

// ---------- M5 效果引擎基建：状态表 / 资源 / 被动 ----------

// AddState 登记单位身上的活动状态（emitState 调用；同名状态已存在则刷新
// Turns 并合并 traits——"每次叠加都会刷新回合数"口径）。
func (c *TurnCtx) AddState(fid int32, s *activeState) {
	for _, cur := range c.states[fid] {
		if cur.Key == s.Key {
			cur.Turns = s.Turns
			for _, t := range s.Traits {
				if !cur.hasTrait(t) {
					cur.Traits = append(cur.Traits, t)
				}
			}
			for k, v := range s.Attrs {
				cur.Attrs[k] = v
			}
			if s.Params != nil {
				cur.Params = s.Params
			}
			return
		}
	}
	c.states[fid] = append(c.states[fid], s)
}

// StatesOf 单位的活动状态表（只读遍历用，勿改写切片内容）。
func (c *TurnCtx) StatesOf(fid int32) []*activeState {
	return c.states[fid]
}

// StateAttrMods 单位身上活动状态携带的属性增量（activeState.Attrs 同键累加；
// 风怒 141070 的 iQiangfeng +500/1000/1500/2000×层数走这条通道）。BattleState
// 的 Attr/Attrs 查询时叠加，让"buff 写属性"真正进入公式 scope（设计块 G 第 3
// 点；效果引擎 applyBuffDebuff 已把 attr/value 写进 activeState.Attrs，此前
// 无人消费 → 挂上风怒也不改变风寒伤害）。
func (c *TurnCtx) StateAttrMods(fid int32) map[string]int64 {
	sts := c.states[fid]
	if len(sts) == 0 {
		return nil
	}
	var mods map[string]int64
	for _, s := range sts {
		for k, v := range s.Attrs {
			if v == 0 {
				continue
			}
			if mods == nil {
				mods = map[string]int64{}
			}
			mods[k] += int64(v)
		}
	}
	return mods
}

// AddTriggers 追加单位触发声明。灵兽有 registerSummonTriggers（SkillLib ∪
// Skills 双集合），玩家技能表此前只有 registerPassivesAtStart 的被动组登记、
// 没有 trigger 收集 → 风怒 141070 的 cast 触发数据存在但无人消费（设计块 G
// 第 2 点）。玩家登记入口在 fighthandler.registerPlayerTriggers，本方法只做
// TurnCtx 侧落库。
func (c *TurnCtx) AddTriggers(fid int32, defs []TriggerDef) {
	if len(defs) == 0 {
		return
	}
	c.triggers[fid] = append(c.triggers[fid], defs...)
}

// FindState 查询单位是否带某状态；带则返回其指针。
func (c *TurnCtx) FindState(fid int32, key string) *activeState {
	for _, s := range c.states[fid] {
		if s.Key == key {
			return s
		}
	}
	return nil
}

// HasState 查询单位是否带某状态（cond target_has_state / bonus 判定用）。
func (c *TurnCtx) HasState(fid int32, key string) bool {
	return c.FindState(fid, key) != nil
}

// RecomputeFlags 按（剩余状态 × 原语）重算控制标记——**状态表权威口径**：
// 状态删除（到期/驱散/爆裂消耗）后调用，无存活同原语状态即清标记。
// 2026-12-02 修复标记泄漏：heal/buff 类 LingerTick.Flag 为空，到期只删状态
// 不清标记——镜天/雪衣（untargetable）到期后单位永久不可被选中（录像
// 18-59-07 回合 5 起敌方全员空过、战斗拖到 24 回合逃跑实证）。嘲讽不经
// traits 映射，由调用侧特判 ClearTaunt。
func (c *TurnCtx) RecomputeFlags(fid int32) {
	for _, flag := range []string{FlagNoAct, FlagUntargetable} {
		keep := false
		for _, s := range c.StatesOf(fid) {
			for _, f := range stateFlagsList(s.Traits) {
				if f == flag {
					keep = true
					break
				}
			}
			if keep {
				break
			}
		}
		if !keep {
			c.ClearFlag(fid, flag)
		}
	}
}

// RemoveState 移除单位身上的一个状态（dispel/purge/到期清除）：同步移除
// 同 (target,key) 的 Linger（dot 到期/驱散不残留跳伤）并返回是否移除过。
func (c *TurnCtx) RemoveState(fid int32, key string) bool {
	sts := c.states[fid]
	for i, s := range sts {
		if s.Key == key {
			c.states[fid] = append(sts[:i], sts[i+1:]...)
			c.RemoveLinger(fid, key)
			return true
		}
	}
	return false
}

// TauntBy 被嘲讽单位的强制目标（无登记返回 ok=false）。
func (c *TurnCtx) TauntBy(fid int32) (int32, bool) {
	t, ok := c.tauntBy[fid]
	return t, ok
}

// SetTaunt 登记嘲讽关系（嘲讽者→被嘲讽者）；到期/驱散由 ClearTaunt 清除。
func (c *TurnCtx) SetTaunt(taunter, target int32) {
	c.tauntBy[target] = taunter
}

// ClearTaunt 清除嘲讽关系（状态到期/驱散/目标死亡时）。
func (c *TurnCtx) ClearTaunt(target int32) {
	delete(c.tauntBy, target)
}

// ShieldPool 取吸收池（无则 nil）；shared 池按状态 key 共享。
func (c *TurnCtx) ShieldPool(key string) *shieldPool {
	return c.shields[key]
}

// ShieldPools 全部吸收池（死亡清场遍历用；勿增删键——用 Set/Remove）。
func (c *TurnCtx) ShieldPools() map[string]*shieldPool {
	return c.shields
}

// SetShieldPool 登记/刷新吸收池（施放 shield 技能时调用）。
func (c *TurnCtx) SetShieldPool(p *shieldPool) {
	c.shields[p.Key] = p
}

// RemoveShieldPool 移除吸收池（击爆/状态到期/驱散时）。
func (c *TurnCtx) RemoveShieldPool(key string) {
	delete(c.shields, key)
}

// ResourceOf 单位当前资源值（rage/soul/skull）；无登记返回 0。
func (c *TurnCtx) ResourceOf(fid int32, name string) int32 {
	return c.res[fid][name]
}

// ResourceCap 单位资源上限（rage 默认 rageCapDefault；蓄势被动覆盖）。
func (c *TurnCtx) ResourceCap(fid int32, name string) int32 {
	if v, ok := c.resCap[fid][name]; ok && v > 0 {
		return v
	}
	if name == "rage" {
		return rageCapDefault
	}
	return int32(1 << 30) // 其余资源无明确上限（skull 基线上限 9，登记时用 AddResource 的 cap 参数收口）
}

// SetResourceCap 覆盖资源上限（蓄势被动开战登记 rage 上限用）。
func (c *TurnCtx) SetResourceCap(fid int32, name string, cap int32) {
	if c.resCap[fid] == nil {
		c.resCap[fid] = map[string]int32{}
	}
	c.resCap[fid][name] = cap
}

// AddResource 加资源（钳上限），返回加完后的值。
func (c *TurnCtx) AddResource(fid int32, name string, n int32) int32 {
	if c.res[fid] == nil {
		c.res[fid] = map[string]int32{}
	}
	v := c.res[fid][name] + n
	if cap := c.ResourceCap(fid, name); v > cap {
		v = cap
	}
	if v < 0 {
		v = 0
	}
	c.res[fid][name] = v
	return v
}

// SpendResource 扣资源；不足时返回 false 且不动数值（gating 技能"不够不能放"）。
func (c *TurnCtx) SpendResource(fid int32, name string, n int32) bool {
	// 扣 0（spend-all 分支在单位没有该资源表时的常见入参）直接成功：不建表，
	// 更避免对 nil map 赋值 panic（万虫蛊 131080 spend-all 实测：玩家无 skull
	// 资源表 → c.res[fid]==nil → 0<0 为 false → 赋值 nil map 崩服务端）。
	if n <= 0 {
		return true
	}
	if c.res[fid][name] < n {
		return false
	}
	if c.res[fid] == nil {
		c.res[fid] = map[string]int32{}
	}
	c.res[fid][name] -= n
	return true
}

// SetPassives 登记单位已学被动组 id（开战时从技能表过滤；伤害/治疗/施法
// 钩子据此触发被动效果）。
func (c *TurnCtx) SetPassives(fid int32, groups []string) {
	c.passives[fid] = groups
}

// PassivesOf 单位已学被动组 id 列表（无登记返回 nil）。
func (c *TurnCtx) PassivesOf(fid int32) []string {
	return c.passives[fid]
}
