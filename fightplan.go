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
	// KeepBody 死亡后尸体必须留在战场的单位（我方英雄/灵兽）：compose 只发 50,die，
	// 不发 82 死亡离场。客户端 do_skill.lua.dec 的 die 倒地 on_finish 条件是
	// `die and not quit`——同组带 82 就不 add_die_addon 立碑，还额外跑
	// action_quit_fight 把实体摘出战场，于是复活技再也选不到尸体（12-14 真机）。
	// 由 markDies（有 BattleState，能按 ownerOfFID 判阵营）统一登记。
	KeepBody map[int32]bool
	Tick     bool // tick 壳计划（T4.6 dot/控制回合结算）：castPlan 走 ComposeTick——壳无 11/12/13（基线 _xk_tick 同款），Force/Order/CasterID 不上线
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
	Hits        []int32      // 3 受击；派生字段（W3）：由 Rows(hit=true)/Dies 派生，不可独立成组
	Rows        []EffectRow  // 4 加血/5 加法（负=伤害）
	Percents    []PercentRow // 15 属性（iHpPercent/iMpPercent/…）
	Addons      []AddonRow   // 50/51/52（addon_id 必须在 fight_status 表）
	Tips        []TipRow     // 76 同袍蓝字浮字（罩子吸收量）
	Shapes      []ShapeRow   // 80 变身（战斗内换外形，杀劫副本「刽子手」用）
	AddFighters []FighterRow // 40 即时添加战士（死亡分裂入场，杀劫副本「大宝」用）
	Dies        []int32      // 50,die + 82（同组三条件由 composer 校验，W2）
	Quits       []int32      // 82 死亡离场
	Escapes     []int32      // 83 逃跑
}

// FighterRow 一条 40「即时添加战士」行。客户端消费点：
// fight_protocol.lua.dec「即时添加战士」→ cur_action.add_fighter_list
// → 战斗单位中途入场（大宝死亡分裂出小宝）。含中文名，整条组流须以 UTF-8 下发。
type FighterRow struct {
	FighterID int32
	Name      string
	Force     int32 // 2=敌方（62 添加战士同口径）
	Order     int32 // 站位号（=速度排序键，enemyAttrs 口径）
	ShapeID   int32
	NameColor string // 可空
}

// TipRow 一条 76「同袍」浮字行（罩子吸收量）：客户端按 force/order 取格子像素
// 坐标再飘字（fight_protocol.lua.dec:482 → do_skill_func.lua.dec:4570），所以位置是
// **格子**而不是单位 id。Kind 留空时客户端拼成「加法」→ 蓝字、不带 "+" 前缀。
type TipRow struct {
	Force int32 // 1=我方 2=敌方（客户端 pos_rule 只认这两个）
	Order int32 // 格子站位号
	Value int32 // 本次吸收量
	Kind  string
}

// ShapeRow 一条 80 变身行，映射 WireBuilder.ChangeShape(target, res_id)。
// 客户端消费点：fight_protocol.lua.dec「变身」→ cur_action.change_shape_list
// → do_skill.lua.dec:701 target.set_resid(res_id)。
type ShapeRow struct {
	Target int32
	ResID  int32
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
	UnitHero      UnitType = iota // 玩家角色（skills_data.json，7 位 id）
	UnitSummon                    // 灵兽（宠物技能目录，M5 接入）
	UnitFabao                     // 法宝（法宝技能目录，M5 接入；客户端发包前 op 已换成法宝 id）
	UnitEnemy                     // 敌方怪物
	UnitProtected                 // 保护单位（杀劫副本「殿下」）：玩家单体不可选中、敌方 AI 不以其为目标、不出手；只有玩家范围技按格子波及；死亡判负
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
	Formula string            // 伤害/回复公式（skillpkg.EvalExpr）；空串 = 纯状态登记（无跳伤/跳血，到期只清状态与 Flag）
	Rounds  int32             // 剩余回合数
	Scope   map[string]uint64 // 公式变量快照（登记时冻结——基线 _xk_set 在施放时冻结 dmg 的同款口径，跳伤不受中途 buff 干扰）
	Flag    string            // 到期要清的 Flags 键（如 FlagNoAct）；空 = 纯状态（到期只发 51）
	Heal    bool              // true = 每回合发回血行（hot：雨泽咒/露华引/泥偶术），false = 扣血（dot）
	// HealPctMax > 0：每回合按目标血量上限的该比例回血（玉虚 153070 请君入梦
	// 「每回合回复目标血量的 10%」——不需要公式/施法者快照，取值 0.1）。
	HealPctMax float64
	// RestoreMP true = 每回合发回蓝行（镜天 desc「持续回复…法力」）；Formula 为
	// 回蓝公式（by_id formulas[1]=(iQiangshui+N)/4）。与 Heal 互斥（hp/mp 两条行）。
	RestoreMP bool
	// MPFormula 与 Heal 共存时的"同帧回蓝"公式（镜天：每回合 hp+mp 各一行）。
	// Heal=true 时用 MPFormula；纯回蓝用 RestoreMP+Formula。
	MPFormula string
	Growth    float64 // 每跳乘数递增（钻心蛊 2.0 翻倍/清谈 1.5）；<=1 无递增
	Mult      float64 // 当前跳乘数（内部递推：dmg=base*Mult; Mult*=Growth）
	// MaxMult 递增乘数上限 = Growth^(层数上限-1)（层数上限默认取最大持续回合数，
	// 数据 max_layers 优先）。<=0 表示不封顶（老登记/无 growth）。补发续期
	// 只能刷新回合，不得让乘数突破这个上限——否则「每回合递增」会无限翻倍。
	MaxMult float64
	Layers  int32 // 叠层数（毒箭/反噬 max_layers）：跳伤 = 公式值×层数
	Spread  bool  // 到期传染（风魂：回合归 0 时感染敌方随机一个单位）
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
	// LayerUp 每回合 +1 层（破甲 111040 desc「该状态每回合增加1层，最多增加
	// 到5层」）：tickLingers 递增 activeState.Layers（max_layers 封顶）并按
	// 破甲口径重算 iAttack 加成 + 发 15/52 行。Rounds 用 99 表示长期驻留。
	LayerUp bool
	// LayerCap 每回合 +1 层的层数上限（钻心蛊：层数即"递增档"，上限取 desc 的
	// 最大持续回合数 turns，=6）。0 表示沿用破甲口径（max_layers 或默认 5）。
	// 只在 LayerUp 为真时有意义：tickLingers 每回合把 activeState.Layers 与本
	// 结构 Layers 同步递增并封顶，跳伤 = 基值 × 层数（不再乘递增乘数）。
	LayerCap int32
	// EchoLowestAlly 回响治疗（河洛 121040 溯源 desc「如果第二次回血成功则己方
	// 除该单位之外血量百分比最少的单位回复相同气血」）：tick 本跳有效回血 > 0
	// 时，同帧对己方（同 force）除目标外血%最低的活体补一条等量治疗行。
	EchoLowestAlly bool
}

// delayedRevive 延迟复活登记（玄火针 163050 desc「若他在玄火针状态下死亡则会在
// 下回合开始时复活并回复…气血」）：死亡当刻只登记，回合末 tick 阶段统一结算
// 并下发（与 DOT 同帧，客户端看到的是「下回合开始」的边界）。
type delayedRevive struct {
	Fid      int32
	Def      Effect
	Scope    map[string]uint64
	SkillID  string
	CmdForce int32
	CmdOrder int32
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
	// Triggers 状态已触发次数（水镜 121020「最多 5 次」/迷惑 123070「最多 3 次」）。
	// 由伤害咽喉在每次生效时 +1，达到声明上限后状态自动清除。
	Triggers int32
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
	Absorbed     int64             // 已累计吸收量（玉虚 152040：盾消失时按此 50% 回血）
	HealPctOnEnd int64             // 盾终结（击爆/到期）时按已吸收量回血百分比（152040=50）
	PhysicalOnly bool              // true = 只吸收物理伤害（蚩尤之力）
	ReduceOnly   bool              // true = 减免型（苦行：减免量计入池耗）
	OnBreakRain  bool              // 击爆时成员获得雨泽咒（同袍 _why）
	formula      string            // 击爆雨泽咒的热式（同袍冻结快照）
	scope        map[string]uint64 // 击爆雨泽咒的求值快照
	caster       int32             // 施法者（同袍）：盾爆雨泽咒按施法者所学雨泽咒等级取公式（用户拍板）
	// CellForce/CellOrder 罩子所在格子（88 挂的固定格）：76「同袍」吸收飘字要用格子
	// 坐标定位（客户端 get_pixel_pos_by_logic_pos）。无格子的池（苦行/蚩尤之力）为 0，
	// 不飘字。由 spawnGridEffect 写入。
	CellForce int32
	CellOrder int32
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
	// Attrs 查询单位整套战斗属性（skillHandler 公式求值用——skillpkg.EvalExpr 的变量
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
	// Mech 无极玄关机制运行时（设计 §7）：只对 FightModeXuanGuan 战斗非空，
	// 供效果引擎在伤害/治疗咽喉处读取（阵眼减伤/禁疗/吸血/反击）。
	Mech *xuanGuanMechRuntime

	// —— M5 效果引擎基建 ——
	states   map[int32][]*activeState   // fighter_id -> 活动状态表（dispel/purge/减伤查询的服务端权威源）
	shapes   map[int32]fightShape       // fighter_id -> 变身登记（80 变身，见 fight_shape.go）
	tauntBy  map[int32]int32            // 被嘲讽单位 -> 嘲讽者 fighter_id（enemyTurn 强制目标改向）
	shields  map[string]*shieldPool     // 状态 key -> 吸收池（shared 池跨成员共享）
	res      map[int32]map[string]int32 // fighter_id -> 资源名 -> 数值（rage/soul/skull，基线 skill_mechanics 同套）
	resCap   map[int32]map[string]int32 // fighter_id -> 资源名 -> 上限（蓄势被动改 rage 上限，默认 rageCapDefault）
	passives map[int32][]string         // fighter_id -> 已学被动组 id 列表（开战时登记，伤害/治疗/施法钩子查询）

	// —— M5.6 触发框架（fighttrigger.go）——
	triggers     map[int32][]TriggerDef // fighter_id -> 触发声明（开战登记，fireTriggers 按 on 过滤）
	enterFired   map[int32]bool         // enter 一次性语义（首回合触发后不再重复）
	TriggerDepth int32                  // 触发链深度（防互递归：trigger→cast_skill→trigger 限深 2）
	// triggerCount every_n「第 N 次触发」计数（key=来源|事件|持有者；灵兽潜踪
	// 360「触发后的第 2 次未暴击法术伤害会再次触发」）。
	triggerCount map[string]int32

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

	// —— 九黎 131 巫毒系（掠骨 131060 / 重劫 131110 / 尸爆 131100）——
	// turnDeaths 本回合死亡事件账本：castPlan 在 runOnDeath 前登记，回合末
	// awardSkulls 统一入账。放回合末而非死亡当刻，是因为骷髅是跨动作资源、
	// 同回合不可能再消费（一回合一次动作），统一发包可避免与 on_death 递归
	// 抢包序。
	turnDeaths []deathEvent
	// chongjieDmg 重劫状态目标在本回合累计的直接伤害（emitDamage 咽喉写入）；
	// chongjiePct 挂载时冻结的结算比例（20/25/30%），与状态是否已到期无关。
	chongjieDmg map[int32]int64
	chongjiePct map[int32]int32
	// hitHeal 元清散（163040）受击回血本回合已发动次数（desc「受击回血效果
	// 每回合最多发动 3 次」）：回合末由 ResetHitHealCounts 清零。
	hitHeal map[int32]int32
	// summonGrade 灵兽等级（StartFight 登记；宠物技能 per-level 结算按等级
	// 选 base+level 配置）。
	summonGrade map[int32]int32
	// objects 场景物件单位（object=true 的敌方，冰冻岐山火堆）的 fighter_id 集合。
	// objects 为空时 NoteObjectHit 恒不置位，普通战斗零开销。
	objects map[int32]bool
	// ObjectHit 本回合是否有伤害落到场景物件上（settleTurn 消费后清）：
	// 只在伤害咽喉置位，不在命中处结算，保证每回合最多解封一次。
	ObjectHit bool
	// blockRevive 尸爆「无法复活」标记：死亡清场会移除尸爆状态，复活技
	// （泥偶术/回魂咒）在清场之后才查，故标记必须独立于状态表存活。
	blockRevive map[int32]bool
	// skullDirty 骷髅数发生变化（获得/消耗）：castPlan 收尾时按该标记发 75。
	skullDirty bool
	// skullShownBy 上次按持有者（holder fighter_id）下发过的骷髅数：多玩家/多
	// 持有者下每人各自记账，互不覆盖（S2-E S2-36）。force 重发时忽略。
	skullShownBy map[int32]int32
	// —— 九黎 132 圣巫系（化魄 132080）——
	// soulDirty 灵魂数发生变化（获得/消耗）：castPlan 收尾时按该标记发 74。
	soulDirty bool
	// soulShownBy 上次按持有者下发过的灵魂数（回合末强制重发时忽略）。
	soulShownBy map[int32]int32
	// healAcc 化魄治疗累计账本（施法者 -> 有效治疗量，满 10000 发 1 灵魂）。
	// 与 chongjieDmg 同款：独立于状态表，回合末 settleHealAcc 一次结算。
	healAcc map[int32]int64
	// lucky —— 玉虚 153090 幸运：听天由命/徐缓无常未命中的目标 -> 剩余记录回合。
	// 纯服务端账本（无客户端图标），回合末 TickLucky 递减，153100 否极泰来消费。
	lucky map[int32]int32
}

// deathEvent 一条死亡事件（掠骨 131060 结算用）：死者 + 致死归属。
// killer 来自 CastPlan.CasterID（一个计划只有一个施法者），skill 为其技能 id；
// dot 跳伤打死时 killer 是 tick 包占位，不代表真实施法者（只影响「本系技能
// 击杀额外 +1」的额外奖励，基础 +1 不受影响）。
type deathEvent struct {
	fid    int32
	killer int32
	skill  string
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
		chongjieDmg: map[int32]int64{},
		chongjiePct: map[int32]int32{},
		blockRevive: map[int32]bool{},
		healAcc:     map[int32]int64{},
		lucky:       map[int32]int32{},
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

// RecordLucky 记录一个幸运目标（玉虚 153090：未命中目标记录 5 回合）。
func (c *TurnCtx) RecordLucky(fid int32, rounds int32) {
	if fid == 0 || rounds <= 0 {
		return
	}
	if c.lucky == nil {
		c.lucky = map[int32]int32{}
	}
	c.lucky[fid] = rounds
}

// LuckyTargets 当前全部幸运记录目标（按 fighter_id 升序，供 153100 结算）。
func (c *TurnCtx) LuckyTargets() []int32 {
	if len(c.lucky) == 0 {
		return nil
	}
	out := make([]int32, 0, len(c.lucky))
	for id, rounds := range c.lucky {
		if rounds > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// TickLucky 回合末递减幸运记录（5 回合到期后移除）。
func (c *TurnCtx) TickLucky() {
	for id, rounds := range c.lucky {
		if rounds <= 1 {
			delete(c.lucky, id)
			continue
		}
		c.lucky[id] = rounds - 1
	}
}

// NoteDeath 登记一条死亡事件（castPlan 判死后、runOnDeath 递归前调用）。
func (c *TurnCtx) NoteDeath(fid, killer int32, skill string) {
	c.turnDeaths = append(c.turnDeaths, deathEvent{fid: fid, killer: killer, skill: skill})
}

// TakeDeaths 取走并清空本回合死亡事件（awardSkulls 一次消费）。
func (c *TurnCtx) TakeDeaths() []deathEvent {
	out := c.turnDeaths
	c.turnDeaths = nil
	return out
}

// HoldersOfPassive 返回已学某被动组（6 位前缀）的全部单位，按 id 升序保证
// 发包顺序稳定（测试可复现）。
func (c *TurnCtx) HoldersOfPassive(group string) []int32 {
	var out []int32
	for fid, list := range c.passives {
		for _, sid := range list {
			if len(sid) >= 6 && sid[:6] == group {
				out = append(out, fid)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// AddChongjieDmg 累计目标在重劫状态下受到的直接伤害（emitDamage 咽喉调用）。
func (c *TurnCtx) AddChongjieDmg(fid int32, dmg int64) {
	if dmg <= 0 {
		return
	}
	if c.chongjieDmg == nil {
		c.chongjieDmg = map[int32]int64{}
	}
	c.chongjieDmg[fid] += dmg
}

// SetChongjiePct 冻结某目标的重劫结算比例（挂载时按被动等级写入）。
func (c *TurnCtx) SetChongjiePct(fid int32, pct int32) {
	if c.chongjiePct == nil {
		c.chongjiePct = map[int32]int32{}
	}
	c.chongjiePct[fid] = pct
}

// ChongjieAcc 取目标的重劫账本与结算比例（无账本返回 ok=false）。
func (c *TurnCtx) ChongjieAcc(fid int32) (int64, int32, bool) {
	acc, ok := c.chongjieDmg[fid]
	if !ok || acc <= 0 {
		return 0, 0, false
	}
	return acc, c.chongjiePct[fid], true
}

// ChongjieTargets 本回合有待结算重劫账本的单位（id 升序，发包稳定）。
func (c *TurnCtx) ChongjieTargets() []int32 {
	var out []int32
	for fid, acc := range c.chongjieDmg {
		if acc > 0 {
			out = append(out, fid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ClearChongjie 清空目标重劫账本与比例（结算后调用，防重复追加）。
func (c *TurnCtx) ClearChongjie(fid int32) {
	delete(c.chongjieDmg, fid)
	delete(c.chongjiePct, fid)
}

// MarkBlockRevive 标记单位不可复活（尸爆 131100：死亡清场移除状态前打标）。
func (c *TurnCtx) MarkBlockRevive(fid int32) {
	if c.blockRevive == nil {
		c.blockRevive = map[int32]bool{}
	}
	c.blockRevive[fid] = true
}

// BlockRevive 单位是否被尸爆锁定不可复活。
func (c *TurnCtx) BlockRevive(fid int32) bool { return c.blockRevive[fid] }

// MarkSkullDirty 标记本回合骷髅数已变化（实时包发出后调用，供回合末补发）。
func (c *TurnCtx) MarkSkullDirty() { c.skullDirty = true }

// TakeSkullDirty 取走并清除脏标记（回合末补发一次后清零）。
func (c *TurnCtx) TakeSkullDirty() bool {
	d := c.skullDirty
	c.skullDirty = false
	return d
}

// SkullShownBy 某持有者上次下发的骷髅数；SetSkullShownBy 记录本次下发值。
// 按 holder fighter_id 记账（S2-36）：多玩家同时持掠骨时各自独立比较/更新。
func (c *TurnCtx) SkullShownBy(holder int32) int32 { return c.skullShownBy[holder] }

func (c *TurnCtx) SetSkullShownBy(holder, n int32) {
	if c.skullShownBy == nil {
		c.skullShownBy = map[int32]int32{}
	}
	c.skullShownBy[holder] = n
}

// MarkSoulDirty 标记本回合灵魂数已变化（获得/消耗）：仿 MarkSkullDirty。
func (c *TurnCtx) MarkSoulDirty() { c.soulDirty = true }

// TakeSoulDirty 取走并清除灵魂脏标记（回合末补发一次后清零）。
func (c *TurnCtx) TakeSoulDirty() bool {
	d := c.soulDirty
	c.soulDirty = false
	return d
}

// SoulShownBy 某持有者上次下发的灵魂数；SetSoulShownBy 记录本次下发值。
func (c *TurnCtx) SoulShownBy(holder int32) int32 { return c.soulShownBy[holder] }

func (c *TurnCtx) SetSoulShownBy(holder, n int32) {
	if c.soulShownBy == nil {
		c.soulShownBy = map[int32]int32{}
	}
	c.soulShownBy[holder] = n
}

// AddHealAcc 累计施法者的有效治疗量（化魄 132080：满 10000 +1 灵魂）。
func (c *TurnCtx) AddHealAcc(fid int32, amount int64) {
	if amount <= 0 {
		return
	}
	if c.healAcc == nil {
		c.healAcc = map[int32]int64{}
	}
	c.healAcc[fid] += amount
}

// TakeHealAcc 取走某施法者的治疗累计账本（回合末 settleHealAcc 调用，取走即清零）。
func (c *TurnCtx) TakeHealAcc(fid int32) int64 {
	acc := c.healAcc[fid]
	delete(c.healAcc, fid)
	return acc
}

// HealAccHolders 当前有治疗累计账本的单位（排序稳定，回合末结算用）。
func (c *TurnCtx) HealAccHolders() []int32 {
	ids := make([]int32, 0, len(c.healAcc))
	for fid, acc := range c.healAcc {
		if acc > 0 {
			ids = append(ids, fid)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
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

// PositionOf 查询单位的阵营与站位号（敌方施法把 AI 选中目标设为技能中心用；
// 未登记返回 ok=false）。
func (c *TurnCtx) PositionOf(fighterID int32) (force, order int32, ok bool) {
	p, ok := c.positions[fighterID]
	if !ok {
		return 0, 0, false
	}
	return p.force, p.order, true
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

// IsEnemyUnit 判断单位是否登记为敌方（玄关减伤只对这类单位生效）。
func (c *TurnCtx) IsEnemyUnit(fighterID int32) bool {
	return c.units[fighterID] == UnitEnemy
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
	if c.states == nil {
		c.states = map[int32][]*activeState{}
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

// StateLayers 单位某状态的叠加层数（无状态返回 0）。冲盈叠层驱动
// 玄牝之门连击段数（desc「连击次数为冲盈叠加层数/2」）与下一个技能增伤
// （desc「+15%*叠加次数」）。
func (c *TurnCtx) StateLayers(fid int32, key string) int32 {
	if s := c.FindState(fid, key); s != nil {
		return s.Layers
	}
	return 0
}

// CountTrigger every_n 计数原语：key 计数 +1 并返回累计值（触发框架「第 N 次
// 满足条件才触发」用；数据 trigger 声明 every_n）。
func (c *TurnCtx) CountTrigger(key string) int32 {
	if c.triggerCount == nil {
		c.triggerCount = map[string]int32{}
	}
	c.triggerCount[key]++
	return c.triggerCount[key]
}

// SetSummonGrade 登记灵兽等级（StartFight 调用；宠物技能 per-level 归一用）。
func (c *TurnCtx) SetSummonGrade(fid, grade int32) {
	if c.summonGrade == nil {
		c.summonGrade = map[int32]int32{}
	}
	c.summonGrade[fid] = grade
}

// SummonGrade 灵兽等级（未登记返回 0）。
func (c *TurnCtx) SummonGrade(fid int32) int32 { return c.summonGrade[fid] }

// HitHealCount 元清散（163040）受击回血本回合已发动次数。
func (c *TurnCtx) HitHealCount(fid int32) int32 { return c.hitHeal[fid] }

// IncHitHealCount 受击回血发动一次，返回本回合累计次数。
func (c *TurnCtx) IncHitHealCount(fid int32) int32 {
	if c.hitHeal == nil {
		c.hitHeal = map[int32]int32{}
	}
	c.hitHeal[fid]++
	return c.hitHeal[fid]
}

// ResetHitHealCounts 回合末清零受击回血计数（desc 每回合最多 3 次）。
func (c *TurnCtx) ResetHitHealCounts() { c.hitHeal = map[int32]int32{} }

// RegisterObject 登记场景物件单位（冰冻岐山火堆）：命中它能触发解封。
// 惰性建表，零值 TurnCtx 也可安全调用。
func (c *TurnCtx) RegisterObject(fid int32) {
	if c == nil || fid == 0 {
		return
	}
	if c.objects == nil {
		c.objects = map[int32]bool{}
	}
	c.objects[fid] = true
}

// IsObject 判断单位是否为场景物件（未登记返回 false）。
func (c *TurnCtx) IsObject(fid int32) bool {
	return c != nil && c.objects[fid]
}

// NoteObjectHit 伤害命中咽喉调用：命中的是场景物件就记下本回合有命中。
// 只置位不结算——真正的解封在 settleTurn 里统一做，避免同一回合被多段
// 伤害反复触发（每个火堆每回合只该解一次）。
func (c *TurnCtx) NoteObjectHit(fid int32) {
	if c == nil || !c.objects[fid] {
		return
	}
	c.ObjectHit = true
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

// AddXurui 蓄锐入账（八景宫 161020 被动「每消耗 2 点法力则获得 5 点蓄锐值，
// 最高为你的强水值」）：入参为本次消耗的法力量，上限由 SetResourceCap 登记
// （=强水 iQiangshui）；未登记时走 ResourceCap 默认上限（不因缺属性键恒 0）。
// 返回入账后的值（调用侧据此发 50/52 显示行）。
func (c *TurnCtx) AddXurui(fid int32, mpSpent int64) int32 {
	if mpSpent <= 0 {
		return c.ResourceOf(fid, "蓄锐")
	}
	return c.AddResource(fid, "蓄锐", int32(mpSpent*5/2))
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
