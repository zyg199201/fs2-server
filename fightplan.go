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
)

// LingerTick 挂账效果登记（设计 §4.7③）：施法时登记，引擎在回合收尾统一
// 结算（tick CastPlan 走同一 composer），回合数用尽自动 51 清除。
// 结算逻辑属 T4.6（fightturn.go tickLingers），本文件只做存取。
type LingerTick struct {
	Target  int32             // 目标 fighter_id
	Key     string            // fight_status addon_id（回合用尽后按它发 51）
	Formula string            // 伤害公式（EvalExpr）；空串 = 纯控制登记（无跳伤，到期只清状态与 Flag）
	Rounds  int32             // 剩余回合数
	Scope   map[string]uint64 // 公式变量快照（登记时冻结——基线 _xk_set 在施放时冻结 dmg 的同款口径，跳伤不受中途 buff 干扰）
	Flag    string            // 控制项到期要清的 Flags 键（如 FlagNoAct）；空 = dot（到期只发 51）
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
	Lingers   []LingerTick               // dot 注册口（回合头由 T4.6 消费）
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
		units:     map[int32]UnitType{},
		positions: map[int32]unitPos{},
		flags:     map[int32]map[string]bool{},
		cds:       map[int32]map[string]int32{},
	}
}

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

// AddLinger 登记 dot（技能施放时调用）。
func (c *TurnCtx) AddLinger(tick LingerTick) {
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
