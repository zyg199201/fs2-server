package fs2server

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

// LingerTick dot 持续伤害登记（设计 §4.7③）：施法时登记，
// 引擎在回合头统一跳伤（tick CastPlan 走同一 composer），回合数用尽自动 51 清除。
// 跳伤结算逻辑属 T4.6，本文件只做存取。
type LingerTick struct {
	Target  int32  // 目标 fighter_id
	Key     string // fight_status addon_id（回合用尽后按它发 51）
	Formula string // 伤害公式（EvalExpr，scope 由结算侧注入）
	Rounds  int32  // 剩余回合数
}

// TurnCtx 回合上下文：单位表 / 控制标记 / Linger 注册口。
// handler 只依赖 TurnCtx、只产出 CastPlan（设计 §4.2）。挂在 BattleState 上，
// 与战斗同生命周期，无跨协程共享（StartFight/325 处理在同一收包链路）。
// 回合号由 BattleState.Turn 持有（避免双字段分叉），T4.x 回合引擎需要时再引入。
type TurnCtx struct {
	units   map[int32]UnitType        // fighter_id -> 单位类型（62/64 登记时写入）
	flags   map[int32]map[string]bool // fighter_id -> 控制标记集（如 "noact" 本回合不可操作）
	Lingers []LingerTick              // dot 注册口（回合头由 T4.6 消费）
}

// NewTurnCtx 创建空上下文。
func NewTurnCtx() *TurnCtx {
	return &TurnCtx{
		units: map[int32]UnitType{},
		flags: map[int32]map[string]bool{},
	}
}

// Register 登记参战单位类型（62 添加战士 / 64 添加法宝时调用）。
func (c *TurnCtx) Register(fighterID int32, ut UnitType) {
	c.units[fighterID] = ut
}

// UnitOf 查询单位类型；未登记返回 ok=false。
func (c *TurnCtx) UnitOf(fighterID int32) (UnitType, bool) {
	ut, ok := c.units[fighterID]
	return ut, ok
}

// SetFlag 给单位设置控制标记（如 "noact"：下一回合 66 可操作列表生成时排除它）。
// flag 取值常量在 T4.1 接入时统一定义，避免 handler 间魔法串不一致。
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
