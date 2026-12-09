package fs2server

// fighthandler.go —— 指令适配层：ActionHandler 接口与注册表（设计 §4.2，Task 3.1）。
//
// 每条 325 指令一个 handler，实现统一接口，只依赖 TurnCtx、只产出 CastPlan；
// composer（T2.2）负责把 CastPlan 机械映射成命令流。新增指令 = 新增一个 handler，
// 不碰引擎。本文件只建接口与注册表，HandleFightCmd 的接线属 T4.2 回合引擎，
// 现有 325 流程保持不动。

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ActionHandler 一条战斗指令的适配器（设计 §4.2）。
// 返回空 []CastPlan 且无 error 表示"本回合无施法流"，
// 消费方（T4.2 回合引擎）据此跳过施法、回合照常推进。
type ActionHandler interface {
	Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error)
}

// attackSkillID 普攻的 13 放法动画 id：client_skill 表内存在的战击动画 id
// （设计 §3.2，已验证），客户端据此播冲刺/挥砍特效。
const attackSkillID = "1110101"

// breakActionStates 行动解除状态（break_on_action trait）通用出口：摘除 51 行
// 并对持有者发射 break 事件。技能路径与普攻路径共用——灵兽奇袭 315/316 desc
// 「解除隐身状态回合的攻击提升暴击」中"攻击"含普攻，旧实现只在 resolveSkill
// 分支发 break，普攻路径隐身解除后不增伤。
func breakActionStates(ctx *TurnCtx, g *ActionGroup, env *EffectEnv, fid int32, skillID string) {
	var keys []string
	for _, s := range ctx.StatesOf(fid) {
		for _, tr := range s.Traits {
			if tr == "break_on_action" {
				keys = append(keys, s.Key)
				break
			}
		}
	}
	e := &engine{ctx: ctx, g: g, env: env}
	for _, k := range keys {
		e.removeStateRows(fid, k)
	}
	if len(keys) > 0 {
		e.fireTriggers("break", fid, TriggerMeta{Skill: skillID})
	}
}

// tauntRetarget 若施法者被嘲讽且嘲讽者合法，把指令目标改成嘲讽者（设计 §4.4）。
// 嘲讽者已死亡/不可选中/未登记站位时忽略改向；全体技能由调用方提前跳过。
func tauntRetarget(ctx *TurnCtx, cmd FightCmd) FightCmd {
	by, ok := ctx.TauntBy(cmd.OpID)
	if !ok || by == 0 || by == cmd.OpID {
		return cmd
	}
	if hp, _, ok2 := ctx.HPInfoOf(by); !ok2 || hp <= 0 {
		return cmd
	}
	if ctx.HasFlag(by, FlagUntargetable) {
		return cmd
	}
	force, order, ok2 := ctx.PositionOf(by)
	if !ok2 {
		return cmd
	}
	if cmd.Force == force && cmd.Order == order {
		return cmd
	}
	oldForce, oldOrder := cmd.Force, cmd.Order
	cmd.Force, cmd.Order = force, order
	log.Printf("fight: 单位 %d 因嘲讽改打 %d（%d,%d → %d,%d）",
		cmd.OpID, by, oldForce, oldOrder, force, order)
	return cmd
}

// tauntOverride 有害技能是否因嘲讽强制改向（设计 §4.4）：仅敌对单体/范围/排序
// 生效；友方/自身技能与全体技能不改。info 为该技能实际数据条目。
func tauntOverride(ctx *TurnCtx, cmd FightCmd, info *SkillData) FightCmd {
	if info == nil {
		return cmd
	}
	spec := scopeTargetSpec(info)
	side, sel := "enemy", "single"
	if spec != nil {
		if spec.Side != "" {
			side = spec.Side
		}
		if spec.Selector != "" {
			sel = spec.Selector
		}
	}
	if side != "enemy" || sel == "all" {
		return cmd
	}
	return tauntRetarget(ctx, cmd)
}

// retargetLivingEnemy 敌对单体技能原目标已死亡时，改打当前存活敌人：优先保持
// 嘲讽者，否则按站位号升序取第一个存活敌方单位（确定性）。返回是否找到目标。
func retargetLivingEnemy(ctx *TurnCtx, cmd *FightCmd) bool {
	if ctx == nil || cmd == nil {
		return false
	}
	// 嘲讽未解除时继续指向嘲讽者。
	if taunt, ok := ctx.TauntBy(cmd.OpID); ok && taunt != 0 {
		if hp, _, hok := ctx.HPInfoOf(taunt); hok && hp > 0 {
			if f, o, pok := ctx.PositionOf(taunt); pok {
				cmd.Force, cmd.Order = f, o
				return true
			}
		}
	}
	type cand struct{ force, order int32 }
	var cands []cand
	for _, id := range ctx.unitIDsOf(UnitEnemy) {
		hp, _, ok := ctx.HPInfoOf(id)
		if !ok || hp <= 0 {
			continue
		}
		f, o, ok := ctx.PositionOf(id)
		if !ok {
			continue
		}
		cands = append(cands, cand{f, o})
	}
	if len(cands) == 0 {
		return false
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].order < cands[j].order })
	cmd.Force, cmd.Order = cands[0].force, cands[0].order
	return true
}

// attackHandler 普攻（设计 §3.2）：单动作组，伤害 = Attrs["iAttack"] 固定值
// （手册不规定普攻公式，属服务端自由度；不加浮动，固定值先跑通，浮动属调参）。
// M5 起伤害经 emitDamage 咽喉产出（无敌/吸收池/减伤/易伤/不屈全收口），
// 并消费祭剑连击层数（战击 lianji_state：追加一段等额攻击，层尽移除状态）。
// 目标 = cmd.Force/Order 经 FighterAt 换算 fighter_id；寻址失败、缺属性、
// 缺血量信息一律 error（客户端不会发无效目标，发了就是异常，不静默改打
// 别的目标）。
type attackHandler struct{}

func (attackHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	// 硬控（封印/昏睡/落魄 cannot_act）：66 可操作列表已把被控单位过滤掉，
	// 客户端正常不会发包；这里兜住残留指令/自动战斗，避免被控单位仍能普攻。
	if ctx.HasFlag(cmd.OpID, FlagNoAct) {
		log.Printf("fight: 攻击者 %d 处于无法行动状态，本次攻击无效", cmd.OpID)
		return nil, nil
	}
	// 残废（玉虚 153050）：desc「无法使用攻击或物理系技能」——普攻在此闸，
	// 物理系主动技能在 resolveSkill 闸。
	if ctx.HasState(cmd.OpID, "残废") {
		log.Printf("fight: 攻击者 %d 处于残废状态，本次攻击无法进行", cmd.OpID)
		return nil, nil
	}
	// 嘲讽强制改向（设计 §4.4）：普攻属有害行动，目标强制改成嘲讽者。
	cmd = tauntRetarget(ctx, cmd)
	target, ok := ctx.FighterAt(cmd.Force, cmd.Order)
	if !ok {
		return nil, fmt.Errorf("fight: attack 目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
	}
	atk, ok := ctx.AttrOf(cmd.OpID, "iAttack")
	if !ok {
		return nil, fmt.Errorf("fight: attack 施法者 %d 无 iAttack 属性（状态源未注入或属性缺失）", cmd.OpID)
	}
	if atk > math.MaxInt32 {
		return nil, fmt.Errorf("fight: attack 施法者 %d iAttack=%d 超出 int32", cmd.OpID, atk)
	}
	dmg := int32(atk)
	hp, maxHP, ok := ctx.HPInfoOf(target)
	if !ok || maxHP <= 0 {
		return nil, fmt.Errorf("fight: attack 目标 %d 无血量信息", target)
	}
	if hp <= 0 {
		return nil, fmt.Errorf("fight: attack 目标 %d 已死亡，不可选中", target)
	}
	// M5：伤害走 emitDamage 咽喉（无敌/池/减伤/不屈/被动钩子统一收口）
	g := &ActionGroup{}
	env := &EffectEnv{Caster: cmd.OpID, SkillID: attackSkillID, CmdForce: cmd.Force, CmdOrder: cmd.Order}
	e := &engine{ctx: ctx, g: g, env: env}
	// 隐身被普攻解除 → 315/316 奇袭 break 增伤在本次攻击前上状态
	breakActionStates(ctx, g, env, cmd.OpID, attackSkillID)
	e.emitDamage(target, int64(dmg), true)
	// 祭剑连击（战击 _why：权威存储 lianji，层数驱动追加攻击）
	if s := ctx.FindState(cmd.OpID, "祭剑"); s != nil && s.Layers > 0 {
		e.emitDamage(target, int64(dmg), true)
		s.Layers--
		if s.Layers <= 0 {
			e.removeStateRows(cmd.OpID, "祭剑")
		}
	}
	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  attackSkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Groups:   []ActionGroup{*g},
	}
	return []CastPlan{plan}, nil
}

// holdHandler 客户端「蓄力」操作项（fight_protocol.lua.dec:50
// `69,hold,蓄力,xuli,指令,,`）：该操作项自带的 skill 键固定是 xuli 而非具体
// 技能 id，服务端据此无法确定要释放哪个蓄力技。真正的蓄力施放入口是
// **skill 指令**（玩家点技能面板发 325，skill=具体技能 id），由 resolveSkill
// 判定 xuli>0 后产出姿势组 + 回合末释放组（设计块 B 第 1 条）。
// 本 handler 因此只表达「本回合不行动」，与 auto（自动/待机）语义区分开——
// 旧实现复用同一 handler 把 hold 当待机，正是"hold 被当成待机"的缺口本身。
type holdHandler struct{}

func (holdHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: %s 指令：蓄力操作项（skill=%q，无具体技能 id），本回合无 CastPlan",
		cmd.Action, cmd.SkillID)
	return nil, nil
}

// autoHandler 待机（auto）：玩家放弃本回合操作，不产出任何施法流。hold 已
// 与它拆分（见 holdHandler）——「待机」语义只保留给 auto/defense。
type autoHandler struct{}

func (autoHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: %s 指令：待机，本回合无 CastPlan", cmd.Action)
	return nil, nil
}

// itemHandler 使用物品（TODO M5：接入背包/药品消耗后改为真实产出）。
type itemHandler struct{}

func (itemHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: item 指令暂未接入，本回合空过")
	return nil, nil
}

// summonHandler 灵兽出手（设计 §5.5）：施法者必须是已登记的 UnitSummon。
// 无 SkillID 走普攻——按实例 Att 映射的 iAttack 复用 attackHandler 同口径
// （含 3 受击/4 伤害/15 血条，composer 白名单 1110101 可出 7..8 流）；
// SkillID 非空走技能路径（SummonInstance.Skills 校验 + skills_data.json 公式）。
// 不支持的技能仍由效果闸 error 拒绝，不静默空过。
type summonHandler struct{}

func (summonHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ut, ok := ctx.UnitOf(cmd.OpID)
	if !ok || ut != UnitSummon {
		return nil, fmt.Errorf("fight: summon 施法者 %d 不是已登记灵兽单位（type=%v,ok=%v）", cmd.OpID, ut, ok)
	}
	if cmd.SkillID != "" {
		return resolveUnitSkill(ctx, cmd, UnitSummon)
	}
	return attackHandler{}.Resolve(ctx, cmd)
}

// catchHandler 捕捉灵兽（TODO M5：灵兽体系接入后实现）。
type catchHandler struct{}

func (catchHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	log.Printf("fight: catch 指令未接入（TODO M5：捕捉灵兽），本回合空过")
	return nil, nil
}

// escapeSkillID 逃跑的 13 放法键：内置键（fight_protocol.lua.dec:49 客户端 escape
// 操作项自带 skill 键 escape，与 hold→xuli 同构）；client_skill 表无逃跑技，
// 客户端对表外 id 静默跳过特效（action_effect.lua.dec:87），逃跑演出由 83 驱动。
const escapeSkillID = "escape"

// defenseHandler 防御（设计 §3.2）：无动作组，只在 TurnCtx 给施法者置本回合
// 免伤标志，敌方结算（enemyTurn）读到后把伤害减半；标志回合收尾清除
// （现接线在 HandleFightCmd 尾部与回合推进同点，T4.2 回合引擎接管后同口径）。
type defenseHandler struct{}

func (defenseHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ctx.SetFlag(cmd.OpID, FlagDefending)
	return nil, nil
}

// escapeHandler 逃跑（设计 §3.2）：动作组内 83,uid（客户端有逃跑演出：目标转身
// 跑出场外+公告，见手册 §9.3），13 用内置键 escapeSkillID；同时在 TurnCtx 置
// FlagEscapeRequested 收场标记。handler 只产出 CastPlan（设计 §4.2）——
// FinishFight 收场（回血蓝/回场景/不记斩妖）不在 handler 里调：现接线是
// HandleFightCmd 在敌方反击前读标记调 FinishFight(sess,false)，T4.2 回合引擎
// 接入注册表后由结算统一消费。
type escapeHandler struct{}

func (escapeHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ctx.SetFlag(cmd.OpID, FlagEscapeRequested)
	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  escapeSkillID,
		// 逃跑不带目标（客户端发包 0,0），13 落点用自施法口径（同 enemyTurn 打玩家）
		Force: 1,
		Order: fightSelfOrder,
		Groups: []ActionGroup{{
			Escapes: []int32{cmd.OpID},
		}},
	}
	return []CastPlan{plan}, nil
}

// skillMaxDamage 伤害上限（calcDamage 同款封顶，防异常配置打出天文数字）。
const skillMaxDamage = uint64(1000000)

// skillHandler 技能（fabao 复用同 handler，设计 §4.2/§4.3/§5.5）：按施法者 op
// 的单位类型路由技能表来源——hero 用 PlayerState.Skills；灵兽用实例 Skills；
// 法宝用 info_fabao_config 的 skill1..4。三者公式统一走 skills_data.json 同一张
// 表（按 Kind 区分），按单位类型强制 Kind 匹配；enemy 无技能目录，error 拒绝。
// hero 流程（设计 §3.2）：
//   - skillID∈玩家技能表（UnitStateSource.SkillList），否则按 defense 处理
//     （置 FlagDefending、零 CastPlan——客户端发的表外 id 视为放弃操作改防御）；
//   - CD 检查：TurnCtx.CDLeft 剩余 >0 拒绝（error，由消费侧决定兜底口径）；
//   - 扣蓝：Need 公式（"mp:#f[...]"）EvalExpr 求值，蓝量不足拒绝；扣蓝产出
//     组内 5 加法负值行（施法者、不进 3 受击，与 WireBuilder.Mana 同口径）
//   - 15 iMpPercent 行（扣减后百分比）；
//   - 伤害：Formula 公式求值（#k(X) 先替换成属性值——引擎 tokenize 不识别
//     '#'，直接喂 "#k(...)" 会 panic，探针已证实；Python eval_expr 同款先替换），
//     目标负 4 行（hit=true 进 3 受击）+ 15 iHpPercent 行，与 attackHandler
//     同构（int64 防回绕、0 下限钳制）；死亡结算（Dies/82）归 T4.2 回合引擎；
//   - 命中后 42,uid,skill,cd 包归回合引擎（T4.3，设计 §4.5）：handler 在
//     TurnCtx.SetCD 登记 CD 值（含 0，保留完整信息）并记录待发通知，settleTurn
//     在 20 后 TickCDs 并逐条发 42（见 SetCD 注释）。
//
// 支持范围（本任务口径"单体单公式技"）：formula 有值、formula2 为空、aoe==0、
// 非被动。其余（区间技 formula2、群体 aoe>0、治疗/增益类无公式、被动技）一律
// error 拒绝——M4/M5 效果闸（设计 §4.7）接入前发出去必漏效果。
type skillHandler struct{}

func (skillHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	ut, ok := ctx.UnitOf(cmd.OpID)
	if !ok {
		return nil, fmt.Errorf("fight: skill 施法者 %d 未登记单位类型", cmd.OpID)
	}
	switch ut {
	case UnitHero:
		return resolveHeroSkill(ctx, cmd)
	case UnitSummon, UnitFabao:
		return resolveUnitSkill(ctx, cmd, ut)
	default:
		return nil, fmt.Errorf("fight: skill 施法者 %d 单位类型 %d 的技能目录未接入（敌方无技能表）",
			cmd.OpID, int32(ut))
	}
}

// resolveHeroSkill hero 技能（M5 终态）：skills_data.json 组级 effect_defs
// 驱动的效果引擎全量流。支持多效果/群体/区间/无公式全部技能——语义以
// merge_effectdefs.py 合并的审核表（_why + 基线行号）为权威：
//   - skillID∈玩家技能表（UnitStateSource.SkillList），否则按 defense 处理
//     （置 FlagDefending、零 CastPlan——客户端发的表外 id 视为放弃操作改防御）；
//   - 被动技收到施放请求：与表外同口径按 defense 兜底（客户端不会对被动发包，
//     发了即异常输入，不再 error 中断回合）；
//   - CD 检查：TurnCtx.CDLeft 剩余 >0 拒绝（error，由消费侧决定兜底口径）；
//   - 扣蓝：Need 公式求值，蓝量不足拒绝；扣蓝行进组内（5 加法负值行 +
//     15 iMpPercent）；
//   - 效果流：runEffectDefs 消费组级 effect_defs（目标解析/伤害咽喉/状态登记
//     全在引擎内）；全空计划（如 revive 无尸体）仍发施法动画壳；
//   - 风生被动（123050）：施法后 20% 几率回蓝（公式随级）；
//   - CD 登记：命中后 42,uid,skill,cd 归回合引擎（SetCD→settleTurn 20 后发）。
//
// unitHasTrait 单位是否持有指定状态 trait（no_physical_skill 等通用标记）：
// 数据驱动判定的公共查询，避免按状态名/技能 id 写静态分支。
func unitHasTrait(ctx *TurnCtx, fid int32, trait string) bool {
	for _, s := range ctx.StatesOf(fid) {
		for _, t := range s.Traits {
			if t == trait {
				return true
			}
		}
	}
	return false
}

// resolveHeroSkill 英雄技能入口（wantKind="" 不校验 Kind）。
func resolveHeroSkill(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
	return resolveSkill(ctx, cmd, "")
}

// resolveUnitSkill 灵兽/法宝技能（设计 §5.5）：技能表用 UnitStateSource.SkillList
// 按单位实例取（灵兽 Skills / 法宝 skill1..4），但公式仍从 skills_data.json 的
// 同一张表按 id 取，不新建技能目录；wantKind 强制表中 Kind 匹配（pet/fabao），
// 防止跨单位类型借技能。其余流程（效果闸/CD/扣蓝/伤害/15 行）与 hero 同构。
func resolveUnitSkill(ctx *TurnCtx, cmd FightCmd, ut UnitType) ([]CastPlan, error) {
	kind := "pet"
	if ut == UnitFabao {
		kind = "fabao"
	}
	return resolveSkill(ctx, cmd, kind)
}

// skillIsPhysical 主动技能是否物理系（残废/失魂禁技判定，玉虚 153050/153080）。
// 判定优先级：
//  1. 效果声明含 damage：element=物理 → 物理；element=魔法/火/水/风… → 法术；
//     element 缺省时看公式是否用 iAttack（普攻面板）判定；
//  2. 无效果声明（legacy 回退流）：desc 公式含 iAttack 或 desc 明写「物理」→ 物理；
//  3. 其余（纯 buff/control/治疗）按法术技能处理（失魂可禁、残废不禁）。
func skillIsPhysical(data *SkillDataFile, dataID string) bool {
	if data != nil {
		for _, d := range data.EffectDefsOf(dataID) {
			switch d.Type {
			case "damage":
				if el, _ := effString(d.Params, "element"); el != "" {
					return el == "物理"
				}
				if f, _ := effString(d.Params, "formula"); strings.Contains(f, "iAttack") {
					return true
				}
				return false
			case "seed_burst":
				// 火葬为火系（法术）技能，直接按法术处理。
				return false
			}
		}
		if info := data.ByID[dataID]; info != nil {
			if info.Formula != nil && strings.Contains(*info.Formula, "iAttack") {
				return true
			}
			if strings.Contains(info.Desc, "物理") {
				return true
			}
		}
	}
	return false
}

// legacyStateDefs legacy 回退流的 desc 状态补齐：只对回退合成的技能生效
// （审核 effect_defs 存在时不会走到这），desc 关键词 → 状态效果声明。目标
// 不带 target 参数 → targetsOf 落回 env.GroupSpec/nil 默认点选单体，与
// damage 同一目标。状态名取客户端权威表 info_fight_status 的键。
func legacyStateDefs(info *SkillData) []EffectDef {
	var defs []EffectDef
	if strings.Contains(info.Desc, "必定产生一粒火种") {
		defs = append(defs, EffectDef{Type: "debuff", Params: map[string]any{
			"state": "huozhong", // 火种（fight_status 有映射 → 发 50 行）
			"turns": 4,          // 火种 desc：「持续4回合」
		}})
	}
	return defs
}

// resolveSkill 是 hero/summon/fabao 共用的公式流；wantKind="" 表示 hero（不校验
// Kind，保持既有行为），非空则要求 skills_data.json 的 Kind 与之相等。
func resolveSkill(ctx *TurnCtx, cmd FightCmd, wantKind string) ([]CastPlan, error) {
	// 硬控（封印/昏睡/落魄 cannot_act）兜底：被控单位不得施放任何技能
	// （66 可操作列表已过滤，这里拦残留指令/自动战斗）。放在包级入口，
	// hero/灵兽/法宝各路径共用同一闸。
	if ctx.HasFlag(cmd.OpID, FlagNoAct) {
		log.Printf("fight: 施法者 %d 处于无法行动状态，技能 %s 无法施放", cmd.OpID, cmd.SkillID)
		return nil, nil
	}
	// skillID∈玩家技能表，否则按 defense 处理（设计 §3.2）：
	// 置免伤标志、零 CastPlan 无 error，回合照常推进。
	skills, ok := ctx.SkillsOf(cmd.OpID)
	if !ok {
		return nil, fmt.Errorf("fight: skill 施法者 %d 无技能表（状态源未注入）", cmd.OpID)
	}
	sid, err := strconv.ParseUint(cmd.SkillID, 10, 64)
	if err != nil {
		sid = 0 // 非数字 id 直接判表外
	}
	inTable := false
	for _, s := range skills {
		if uint64(s) == sid {
			inTable = true
			break
		}
	}
	if !inTable {
		ctx.SetFlag(cmd.OpID, FlagDefending)
		return nil, nil
	}

	// 遗忘（玉虚 153110 忘忧如我）：该状态下目标的每个法术有 forget_pct（70%）
	// 几率被遗忘——本次施法不释放、不扣蓝、不登记 CD（与"未施放"同口径）。
	if st := ctx.FindState(cmd.OpID, "遗忘"); st != nil {
		pct := 70.0
		if v, ok := stateParamFloat(st.Params, "forget_pct"); ok && v > 0 {
			pct = v
		}
		if rand.Float64()*100 < pct {
			log.Printf("fight: 施法者 %d 处于遗忘状态，技能 %s 被遗忘（本次不释放）", cmd.OpID, cmd.SkillID)
			return nil, nil
		}
	}

	// CD 检查：剩余 >0 拒绝施放（错误信息带剩余回合数，供消费侧提示）
	if left, ok := ctx.CDLeft(cmd.OpID, cmd.SkillID); ok && left > 0 {
		return nil, fmt.Errorf("fight: 技能 %s 冷却中（剩 %d 回合）", cmd.SkillID, left)
	}

	data, err := LoadSkillData()
	if err != nil {
		return nil, fmt.Errorf("fight: 技能 %s 公式表加载失败: %w", cmd.SkillID, err)
	}
	// 灵兽面板 id 与数据 id 形态错位（"6451" vs by_id 的 "6455"），先归一：
	// dataID 供后面所有按 id 取配置的调用点（EffectDefs/GroupOf/CostExpr）使用；
	// plan.SkillID 仍用客户端原 id（13 动画与 client_skill 白名单按它走）。
	// 宠物技能 per-level（2026-12-04 用户要求）：面板 id=base+等级位，真实配置
	// 按灵兽等级取 base+level（clamp 1..5；无该级条目回退）。
	lookupID := cmd.SkillID
	if wantKind == "pet" {
		lookupID = petSkillDataID(ctx, cmd.OpID, lookupID)
	}
	info, dataID := data.ByID[lookupID], lookupID
	if info == nil && wantKind != "" { // 仅单位技能走归一：hero 保持严格查表
		info, dataID = summonSkillDataLookup(data, lookupID)
	}
	if info == nil {
		return nil, fmt.Errorf("fight: 技能 %s 在单位技能表但不在 skills_data.json", cmd.SkillID)
	}
	// 按 Kind 路由（设计 §5.5）：灵兽只能施放 kind=pet、法宝只能施放
	// kind=fabao 的技能；公式仍取同一张表，不按单位类型另建公式目录。
	if wantKind != "" && info.Kind != wantKind {
		return nil, fmt.Errorf("fight: 技能 %s kind=%q 与施法者要求的 %q 不符（拒绝跨单位类型借技）",
			cmd.SkillID, info.Kind, wantKind)
	}
	// 被动技：不可主动施放——与表外同口径按 defense 兜底（M5 语义修正：
	// 原 error 会中断整回合结算；客户端正常不会对被动发包，发了即异常输入）
	if info.Passive {
		ctx.SetFlag(cmd.OpID, FlagDefending)
		return nil, nil
	}
	// 禁技类状态全部按 traits 判定（数据驱动，不写状态名分支）：
	//   no_physical_skill：无法使用物理系技能（残废/破胆）
	//   no_magic_skill   ：无法使用法术系技能（失魂）
	// 被禁的施法按"未施放"处理（不扣蓝/不登记 CD）。
	if skillIsPhysical(data, dataID) && unitHasTrait(ctx, cmd.OpID, "no_physical_skill") {
		log.Printf("fight: 施法者 %d 处于禁物理状态，物理技能 %s 无法施放", cmd.OpID, cmd.SkillID)
		return nil, nil
	}
	if !skillIsPhysical(data, dataID) && unitHasTrait(ctx, cmd.OpID, "no_magic_skill") {
		log.Printf("fight: 施法者 %d 处于失魂状态，法术技能 %s 无法施放", cmd.OpID, cmd.SkillID)
		return nil, nil
	}
	// skip_next_skill（重置 614/615 desc「施放的下一个技能将会失效」）：本次
	// 施法取消并清除携带该 trait 的状态（服务端即时摘除，51 由回合末 Linger
	// 到期统一补发）。按"未施放"口径——不扣蓝、不登记 CD。
	if unitHasTrait(ctx, cmd.OpID, "skip_next_skill") {
		for _, st := range ctx.StatesOf(cmd.OpID) {
			for _, tr := range st.Traits {
				if tr == "skip_next_skill" {
					ctx.RemoveState(cmd.OpID, st.Key)
					break
				}
			}
		}
		log.Printf("fight: 施法者 %d 被重置，技能 %s 失效", cmd.OpID, cmd.SkillID)
		return nil, nil
	}
	// 蓄力技姿势阶段（数据 xuli>0 且非释放阶段）：本回合所有人动作完成后才
	// 释放——此时只发姿势组（7/1/50,self,xuli,999/2/8，无 13/12），**不执行
	// 效果、不扣蓝、不登记 CD、不登记状态**，指令缓存到回合末
	// releasePendingCharges 重新 Resolve 执行完整效果。
	// 旧实现姿势阶段就 runEffectDefs（状态立即登记）→ 封印类蓄力技（凌梦
	// 142080）在敌方行动前生效，蓄力当回合敌方 4 个直接 FlagNoAct 不出手
	//（2026-12-02 真机录像实证：敌方 6 个只 2 个出手）。
	if skillIsChargeSkill(cmd.SkillID) && !ctx.ReleasePhase && !ctx.HasState(cmd.OpID, "悬命") {
		// 随机蓄力（玉虚 153060 徐缓无常）：技能声明 xuli_random_immediate 时
		// 先掷骰——命中 = 蓄力 1 回合，跳过姿势当前回合直接走完整效果流；
		// 未中 = 蓄力 2 回合，照常发姿势并延时 1 回合（下一回合末释放）。
		imm := skillXuliImmediateChance(cmd.SkillID)
		if imm <= 0 || rand.Float64() >= imm {
			ctx.AddPendingChargeCmd(cmd)
			if imm > 0 {
				ctx.AddChargeDelay(cmd.OpID, 1)
			}
			return []CastPlan{chargePosePlan(cmd)}, nil
		}
	}
	// 效果声明：审核组才有 effect_defs；无声明时分两路——
	//   - 有 desc 公式（含 53 组 legacy 老树技）：走单体伤害回退流（老口径）；
	//   - 无公式纯 legacy：按 defense 兜底；非 legacy 无声明属数据缺失，报错暴露。
	defs := data.EffectDefsOf(dataID)
	if len(defs) == 0 {
		if info.Formula != nil && *info.Formula != "" {
			defs = []EffectDef{{Type: "damage", Params: map[string]any{
				"formula": *info.Formula, "element": "魔法", "legacy_fallback": true,
			}}}
			// desc 状态补齐（真机修复回归：电光石火「必定产生一粒火种」挂
			// 不上——15 系 legacy 技无审核 effect_defs，回退只合成 damage 单
			// 条，desc 里明确声明的状态效果全部丢失。状态名以客户端权威表
			// info_fight_status 为准：huozhong；持续回合以火种 desc「持续4回合」）
			defs = append(defs, legacyStateDefs(info)...)
		} else if info.Legacy {
			ctx.SetFlag(cmd.OpID, FlagDefending)
			return nil, nil
		} else {
			return nil, fmt.Errorf("fight: 技能 %s 无效果声明（数据缺失，禁止静默空过）", cmd.SkillID)
		}
	}
	// 公式索引 → per-level 表达式（by_id[id].formulas 随级变化；组级常量会
	// 污染低等级技能，M5.1 导出只保留索引、此处逐级解析）
	formulas := info.Formulas
	if len(formulas) == 0 {
		if grp := data.GroupOf(dataID); grp != nil {
			formulas = grp.Formulas
		}
	}
	defs, err = resolveEffectFormulas(defs, formulas)
	if err != nil {
		return nil, fmt.Errorf("fight: 技能 %s 公式索引解析失败: %w", cmd.SkillID, err)
	}
	// 嘲讽强制改向（设计 §4.4）：仅敌对单体/范围/排序技能改成嘲讽者，
	// 友方/自身与全体技能保持原目标。
	cmd = tauntOverride(ctx, cmd, info)
	// 单体目标严格校验（老口径保留：客户端不会发无效目标，发了就是异常；
	// 群体/范围/排序选择器由解析器自兜底，不在此拦）。spec 用 scopeTargetSpec
	//（scope=fanweiN 兜底）——「对敌方范围目标」类技能无审核 target 时按
	// area 走，不能落进单体严格校验把正常 AOE 点选拒掉。
	if spec := scopeTargetSpec(info); spec == nil || spec.Selector == "" || spec.Selector == "single" {
		if spec == nil || spec.Side != "self" {
			tID, ok := ctx.FighterAt(cmd.Force, cmd.Order)
			if !ok {
				return nil, fmt.Errorf("fight: skill 目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
			}
			if hp, _, ok := ctx.HPInfoOf(tID); !ok || hp <= 0 {
				// 目标在指令构造后被其他行动打死（蓄力延后释放最常见）：敌对单体
				// 技能自动改打当前存活的敌人，避免整条指令静默作废（「选了技能没放出来」）。
				if spec == nil || spec.Side == "enemy" {
					if retargetLivingEnemy(ctx, &cmd) {
						if nid, nok := ctx.FighterAt(cmd.Force, cmd.Order); nok {
							if nhp, _, hok := ctx.HPInfoOf(nid); hok && nhp > 0 {
								tID, hp = nid, nhp
							}
						}
					}
				}
				if hp <= 0 {
					return nil, fmt.Errorf("fight: skill 目标 %d 已死亡，不可选中", tID)
				}
			}
		}
	}

	// 公式 scope：施法者整套属性 + iGrade 技能等级注入（calcDamage 同款口径：
	// info.Grade 优先，缺省取技能 id 末两位）
	attrs, ok := ctx.AttrsOf(cmd.OpID)
	if !ok {
		return nil, fmt.Errorf("fight: skill 施法者 %d 无属性表（公式求值需要）", cmd.OpID)
	}
	scope := make(map[string]uint64, len(attrs)+3)
	for k, v := range attrs {
		scope[k] = v
	}
	grade := uint64(info.Grade)
	if grade == 0 {
		grade = gradeFromID(cmd.SkillID)
	}
	scope["iGrade"] = grade
	// 施法者/技能归属冻结进公式 scope（下划线前缀键不与技能公式变量冲突）：
	// ① 蓄力释放计划在回合末才构造时仍能取到施法者与技能 id；
	// ② dot 的冻结快照（applyDotState copyScope）由此携带归属，tickLingers
	//    到期时按 heal 段 ratio 结算转化治疗（星落口径 A，设计块 D），并让
	//    LingerTick.Owner 不必依赖效果引擎改动即可回填。
	scope["__caster"] = uint64(cmd.OpID)
	if sid != 0 {
		scope["__skillid"] = sid
	}

	// 扣蓝：Need 公式（"mp:#f[...]"）求值；need="0" 或非 mp 前缀时 CostExpr
	// 为空串即无消耗（Python skill_cost 同口径）
	cost := int32(0)
	if costExpr := data.CostExpr(dataID); costExpr != "" {
		c64, err := evalSkillExpr(costExpr, scope)
		if err != nil {
			return nil, fmt.Errorf("fight: 技能 %s 耗蓝公式求值失败: %w", cmd.SkillID, err)
		}
		if c64 > math.MaxInt32 {
			return nil, fmt.Errorf("fight: 技能 %s 耗蓝 %d 超出 int32", cmd.SkillID, c64)
		}
		cost = int32(c64)
	}
	// 耗蓝放大/反噬（风噬等）：按状态结算参数驱动——任何状态声明
	// mp_cost_up（耗蓝提高%）/reflect_pct（按本次消耗反噬气血%）即生效，
	// 不写技能/状态名分支。中了风噬的单位施法时耗蓝放大，扣蓝后反噬。
	fengshiReflect := int32(0)
	for _, s := range ctx.StatesOf(cmd.OpID) {
		if v, ok := effInt(s.Params, "mp_cost_up"); ok && v > 0 && cost > 0 {
			cost = int32(int64(cost) * (100 + int64(v)) / 100)
		}
		if v, ok := effInt(s.Params, "reflect_pct"); ok && v > 0 {
			fengshiReflect = v
		}
	}
	// 零耗蓝技能不查法力源：法宝实例没有 MP 字段（MPInfo 返回 0/0），
	// 若仍强制查源会把所有零耗蓝法宝技误判为"无法力信息"。
	var mp, maxMP int32
	if cost > 0 {
		var ok bool
		mp, maxMP, ok = ctx.MPInfoOf(cmd.OpID)
		if !ok || maxMP <= 0 {
			return nil, fmt.Errorf("fight: skill 施法者 %d 无法力信息", cmd.OpID)
		}
		if mp < cost {
			return nil, fmt.Errorf("fight: skill 施法者 %d 蓝量不足（需 %d 实有 %d）", cmd.OpID, cost, mp)
		}
	}

	// 效果流：组级 effect_defs → 行产出 + 引擎登记（目标解析/咽喉收口）
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster:    cmd.OpID,
		SkillID:   cmd.SkillID,
		Scope:     scope,
		CmdForce:  cmd.Force,
		CmdOrder:  cmd.Order,
		GroupSpec: scopeTargetSpec(info),
	}
	// 冲盈（161030）：「当你使用碎镜,无为技能时，叠加一层…使你的下一个技能
	// 伤害增加15%*叠加次数」。语义修正（真机 2026-12-03 21:34）：**碎镜/无为
	// 自身只叠层、不消费**——否则放一次碎镜先吃掉旧层再叠 1 层，层数永远回到
	// 1，玩家永远看不到叠加；其他伤害技能才吃「+15%*层数」并清层。
	chongyingSource := false
	if len(cmd.SkillID) >= 6 {
		switch cmd.SkillID[:6] {
		case "161040", "161090": // 碎镜 / 无为
			chongyingSource = true
		}
	}
	if skillHasDamageDef(defs) && !chongyingSource {
		if st := ctx.FindState(cmd.OpID, "冲盈"); st != nil && st.Layers > 0 {
			env.NextSkillDmgPct = 15 * int64(st.Layers)
		}
	}
	// 组级前置闸（六棱飞霜 142030：desc「使被封印的目标爆裂」——点选目标
	// 未封印时整条效果流跳过：基线 stub_login.py:3434 无伤害包+照常进 CD
	// 的白放口径；扣蓝/CD/施法动画壳照常）
	skipEffects := false
	if req, _ := info.Target["require_center_state"].(string); req != "" {
		tid, ok := ctx.FighterAt(cmd.Force, cmd.Order)
		skipEffects = !ok || !ctx.HasState(tid, req)
	}
	// 组级整体重复（见血封喉+连弩：desc「有连弩状态则额外释放2~4次」，
	// 基线 stub_login.py:3716-3730 连击 N 次 = N 段伤害+毒箭叠 N 层+删连弩
	// ——单条 repeat_from_state 原语覆盖不了 dot 叠层同步，须整条效果流
	// 重复 N 次；次数一次掷定、连弩一次消费）。
	effectRuns := int32(1)
	if ras, ok := info.Target["repeat_all_from_state"].(map[string]interface{}); ok && !skipEffects {
		if st, _ := ras["state"].(string); st != "" && ctx.HasState(cmd.OpID, st) {
			mn, mx := int32(2), int32(2)
			if v, ok := ras["min"].(float64); ok {
				mn = int32(v)
			}
			if v, ok := ras["max"].(float64); ok {
				mx = int32(v)
			}
			if mx < mn {
				mx = mn
			}
			effectRuns += mn + int32(rand.Intn(int(mx-mn+1)))
			(&engine{ctx: ctx, g: g, env: env}).removeStateRows(cmd.OpID, st)
		}
	}
	// break_on_action（隐身「任何行动将解除此状态」）：通用 trait——施法/攻击
	// 动作发起时先解除自身带此标记的状态（发 51），再执行本次技能效果。
	// 放在效果流之前：隐身技本身先破旧隐再挂新隐，不会自我抵消。
	//
	// ★ 打空探测必须在此**之前**（2026-12-09）：breakActionStates 会把状态
	// 从 ctx 里摘掉（removeStateRows 改服务端状态），若施法随后被判打空、
	// 不发包，客户端就还留着那个状态图标 —— 双端分叉。故先探测再动手。
	if !skipEffects && skillWouldWipeOut(ctx, defs, info, cmd, env) {
		log.Printf("fight: 技能 %s 施法者 %d 打空（无合法敌对目标），本次不发施法包",
			cmd.SkillID, cmd.OpID)
		return nil, nil
	}
	breakActionStates(ctx, g, env, cmd.OpID, cmd.SkillID)
	if !skipEffects {
		for i := int32(0); i < effectRuns; i++ {
			if err := runEffectDefs(ctx, g, defs, env); err != nil {
				return nil, fmt.Errorf("fight: 技能 %s 效果结算失败: %w", cmd.SkillID, err)
			}
		}
	}
	// 冲盈消费：本技能已吃 +15%*层数 增伤，附伤只生效一次 → 清层发 51。
	if env.NextSkillDmgPct > 0 {
		(&engine{ctx: ctx, g: g, env: env}).removeStateRows(cmd.OpID, "冲盈")
	}
	// 风生被动（123050）：使用技能时 20% 几率回蓝（公式随级）
	if hasPassiveGroup(ctx, cmd.OpID, "123050") && rand.Intn(100) < 20 {
		e := &engine{ctx: ctx, g: g, env: env}
		if p := highestPassiveSkill(ctx, cmd.OpID, "123050"); p != "" {
			if pi := data.ByID[p]; pi != nil && pi.Formula != nil {
				if v, err := evalSkillExpr(*pi.Formula, scope); err == nil && v > 0 {
					e.emitMP(cmd.OpID, int64(v))
				}
			}
		}
	}
	// 清明（河洛 121060）：desc「处于该状态下使用法术不消耗法力，该状态在施法
	// 或攻击后消失」——施法入口拦截本次耗蓝，并在本次施法后清状态（51）。
	if cost > 0 && ctx.HasState(cmd.OpID, "清明") {
		cost = 0
		(&engine{ctx: ctx, g: g, env: env}).removeStateRows(cmd.OpID, "清明")
	}
	// 扣蓝行（5 加法负值行，施法者、不进 3 受击，WireBuilder.Mana 同口径）
	// + 15 iMpPercent 行（扣减后百分比）
	if cost > 0 {
		mpAfter := mp - cost
		mpPct := battlePct(mpAfter, maxMP)
		g.Rows = append(g.Rows, EffectRow{Target: cmd.OpID, Value: -cost, Kind: "mp"})
		g.Percents = append(g.Percents, PercentRow{Target: cmd.OpID, Prop: "iMpPercent", Value: mpPct})
		// 蓄锐（161020 被动「每消耗 2 点法力则获得 5 点蓄锐值」）：施法耗蓝
		// 本身也计入账本。玩家只有学了 161020 才入账。
		if hasPassiveGroup(ctx, cmd.OpID, "161020") {
			emitXuruiRow(g, cmd.OpID, ctx.AddXurui(cmd.OpID, int64(cost)))
		}
		// 风噬反噬：反馈等于本次消耗魔法 X% 的气血伤害，由中了风噬的施法者承受。
		if fengshiReflect > 0 {
			if rd := int32(int64(cost) * int64(fengshiReflect) / 100); rd > 0 {
				(&engine{ctx: ctx, g: g, env: env}).emitDamage(cmd.OpID, int64(rd), false)
			}
		}
	}

	// CD 登记：命中后 42,uid,skill,cd 归回合引擎（T4.3，见 SetCD 注释）
	ctx.SetCD(cmd.OpID, cmd.SkillID, int32(info.CD))

	// 蓄力技释放阶段（ReleasePhase=true，由 releasePendingCharges 在敌方行动
	// 之后发起）：完整效果已在上面执行（状态/扣蓝/CD 此时才生效），组末追加
	// 51,self,xuli 清蓄力姿势（与基线 b.clear_addon(uid,"xuli") 同款；无 51
	// 客户端蓄力角标会永久挂）。
	if ctx.ReleasePhase && skillIsChargeSkill(cmd.SkillID) {
		g.Addons = append(g.Addons, AddonRow{Target: cmd.OpID, Key: chargeStateKey, Clear: true})
	}

	// 重劫被动（九黎 131110）：施放引毒术/猎命/尸爆/钻心蛊/腐毒命中后 33%
	// 使目标进入重劫 1 回合。必须在效果流之后（伤害先结算），并把本次技能
	// 对目标的伤害补记入账——desc 的口径是「本回合结束再受这些伤害的
	// 20/25/30%」，若不等本次伤害入账，首回合结算永远是 0。
	// 位置必须在 plan 构造**之前**：plan.Groups 是 *g 的值拷贝，之后再加
	// Addon 不会进包（2026-12-03 真机：追加伤害 162 发了、50 重劫状态图标
	// 没发，根因即此）。
	applyChongjieOnCast(ctx, g, cmd.OpID, cmd.SkillID, data)
	// 玄关机制·模仿：记录玩家本次有害技能，下回合由模仿者尝试复制（设计 §8.2）。
	ctx.Mech.notePlayerHarmfulSkill(cmd.SkillID)
	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Groups:   []ActionGroup{*g},
	}
	return []CastPlan{plan}, nil
}

// chongjieSkills 重劫被动的作用技能组（desc 明确列举 5 个，非全 131 系）。
var chongjieSkills = map[string]bool{
	"131020": true, // 引毒术
	"131040": true, // 钻心蛊
	"131070": true, // 猎命
	"131100": true, // 尸爆
	"131120": true, // 腐毒
}

// applyChongjieOnCast 重劫被动触发（九黎 131110）：施法者已学该被动且技能在
// 作用集合内时，对每个被本次技能打掉血的目标独立掷 33%，命中则挂「重劫」
// 1 回合并冻结结算比例（20/25/30%，取被动最高级 formula）。
func applyChongjieOnCast(ctx *TurnCtx, g *ActionGroup, caster int32, skillID string, data *SkillDataFile) {
	if len(skillID) < 6 || !chongjieSkills[skillID[:6]] {
		return
	}
	if !hasPassiveGroup(ctx, caster, "131110") {
		return
	}
	pct := int32(30)
	if sid := highestPassiveSkill(ctx, caster, "131110"); sid != "" {
		if info := data.ByID[sid]; info != nil && info.Formula != nil {
			if v, err := strconv.ParseUint(*info.Formula, 10, 32); err == nil && v > 0 {
				pct = int32(v)
			}
		}
	}
	seen := map[int32]bool{}
	for _, r := range g.Rows {
		if r.Kind != "hp" || r.Value >= 0 || seen[r.Target] {
			continue
		}
		seen[r.Target] = true
		if rand.Intn(100) >= 33 {
			continue
		}
		e := &engine{ctx: ctx, g: g}
		e.applyState(r.Target, "重劫", 1, true, nil, nil, nil)
		ctx.SetChongjiePct(r.Target, pct)
		ctx.AddChongjieDmg(r.Target, int64(-r.Value))
		// 1 回合到期清行（tickLingers 消费）：unmapped 也会清状态表
		ctx.AddLinger(LingerTick{Target: r.Target, Key: "重劫", Rounds: 1})
	}
}

// hasPassiveGroup 单位是否已学某被动组（engine 外的轻量判定，resolveHeroSkill 用）。
func hasPassiveGroup(ctx *TurnCtx, fid int32, group string) bool {
	for _, sid := range ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			return true
		}
	}
	return false
}

// highestPassiveSkill 某被动组的最高级技能 id（无则空串）。
func highestPassiveSkill(ctx *TurnCtx, fid int32, group string) string {
	best, bestLv := "", uint64(0)
	for _, sid := range ctx.PassivesOf(fid) {
		if len(sid) >= 6 && sid[:6] == group {
			if g := gradeFromID(sid); g > bestLv {
				bestLv, best = g, sid
			}
		}
	}
	return best
}

// gradeFromID 技能 id 末两位即技能等级（Python _with_grade 口径，calcDamage 同款：
// "1110103" → 3）。非数字末两位返回 0（scope 缺 iGrade 按变量缺省 0 求值）。
func gradeFromID(skillID string) uint64 {
	if len(skillID) < 2 {
		return 0
	}
	g, err := strconv.ParseUint(skillID[len(skillID)-2:], 10, 64)
	if err != nil {
		return 0
	}
	return g
}

// kVarRe 匹配公式里的 #k(X) 变量引用（Python eval_expr 的 re.sub 同款）。
var kVarRe = regexp.MustCompile(`#k\((\w+)\)`)

// evalSkillExpr 求值技能公式（Python skill_formula.eval_expr 口径，T3.3）：
// 先把 #k(X) 替换成 scope 属性值（缺省 0，对齐 Python _attr 的 attrs.get(name,0)），
// 再补上 #f[...] 包壳交给 EvalExpr。两步缺一不可：
//   - 导出表里 formula 存的是 #f[...] 内层表达式（无壳），EvalExpr 需要壳；
//   - 引擎 tokenize 不识别 '#'，直接喂 "#k(...)" 会把 '#' 当空词 panic
//     （T3.3 探针实证），必须先替换——引擎属范围外不动，在本层替换。
func evalSkillExpr(expr string, scope map[string]uint64) (uint64, error) {
	sub := kVarRe.ReplaceAllStringFunc(expr, func(m string) string {
		name := kVarRe.FindStringSubmatch(m)[1]
		return strconv.FormatUint(scope[name], 10)
	})
	return EvalExpr("#f["+sub+"]", scope)
}

// actionHandlers 指令注册表：键集合必须与 fightCmdWhitelist 十值一致
// （由 TestActionHandlersCoverWhitelist 守护）。fabao 复用 skillHandler
// （设计 §4.2/§4.3/§5.5：客户端发包前已把 op 换成法宝 fighter_id，handler 内按
// UnitOf(op) 路由；灵兽 summon 指令无 SkillID 走普攻、有 SkillID 走技能路径）。
var actionHandlers = map[string]ActionHandler{
	"attack":  attackHandler{},
	"skill":   skillHandler{},
	"defense": defenseHandler{},
	"escape":  escapeHandler{},
	"hold":    holdHandler{},
	"auto":    autoHandler{},
	"item":    itemHandler{},
	"summon":  summonHandler{},
	"fabao":   skillHandler{},
	"catch":   catchHandler{},
}

// applyAutoStartSkills 开战应用「服务端自动生效技」：CD=0 且无耗蓝
// （castableSkillIDs 的「不可放」同判据），但效果必须常驻生效——如镇国府
// 113120 热血沸腾「气血上限提升33%」、113130 求诊「获得仰生状态」。
// 判定完全由数据字段（CD/Need/effect_defs）驱动，不限门派、不写技能 id 分支；
// trigger 声明由开战触发登记负责，这里跳过避免重复。
func applyAutoStartSkills(fs *BattleState, st *PlayerState, skills []uint32) {
	if fs == nil || fs.Ctx == nil || st == nil {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if len(sid) < 2 {
			continue
		}
		info := data.ByID[sid]
		if info == nil {
			continue
		}
		need := strings.TrimSpace(info.Need)
		if info.CD != 0 || (need != "" && need != "0") {
			continue
		}
		defs := data.EffectDefsOf(sid)
		if len(defs) == 0 {
			continue
		}
		skip := false
		for _, d := range defs {
			if d.Type == "trigger" {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		resolved, err := resolveEffectFormulas(defs, info.Formulas)
		if err != nil {
			log.Printf("fight: 自动生效技 %s 公式解析失败: %v", sid, err)
			continue
		}
		scope := make(map[string]uint64, len(st.Attrs)+1)
		for k, v := range st.Attrs {
			scope[k] = v
		}
		if info.Grade > 0 {
			scope["iGrade"] = uint64(info.Grade)
		}
		env := &EffectEnv{
			Caster: int32(st.UID), SkillID: sid, Scope: scope,
			CmdForce: 1, CmdOrder: fightSelfOrder, GroupSpec: scopeTargetSpec(info),
		}
		g := &ActionGroup{}
		if err := runEffectDefs(fs.Ctx, g, resolved, env); err != nil {
			log.Printf("fight: 自动生效技 %s 执行失败: %v", sid, err)
		}
	}
}

// registerPassivesAtStart 开战登记玩家被动技能组（M5 触发钩子用）与蓄势 rage
// 上限：从玩家技能表过滤被动组（同组取最高级），公式随级（蓄势上限
// (iQianghuo+X)*8.3，X=111/340/982/2182/3273 逐级）。
func registerPassivesAtStart(ctx *TurnCtx, fid int32, skills []uint32, attrs map[string]uint64) {
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 被动登记跳过（技能表加载失败）: %v", err)
		return
	}
	best := map[string]string{}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		info := data.ByID[sid]
		if info == nil || !info.Passive || len(sid) < 6 {
			continue
		}
		g := sid[:6]
		if cur, ok := best[g]; !ok || gradeFromID(sid) > gradeFromID(cur) {
			best[g] = sid
		}
	}
	list := make([]string, 0, len(best))
	for _, sid := range best {
		list = append(list, sid)
	}
	sort.Strings(list)
	ctx.SetPassives(fid, list)
	// 蓄势（113040）rage 上限：按已学最高级公式求值
	if sid := best["113040"]; sid != "" {
		if info := data.ByID[sid]; info != nil && info.Formula != nil {
			scope := make(map[string]uint64, len(attrs)+1)
			for k, v := range attrs {
				scope[k] = v
			}
			scope["iGrade"] = gradeFromID(sid)
			if v, err := evalSkillExpr(*info.Formula, scope); err == nil && v > 0 && v <= math.MaxInt32 {
				ctx.SetResourceCap(fid, "rage", int32(v))
			}
		}
	}
	// 掠骨（131060）骷髅上限：客户端 desc 逐级 8/9/10，数据把上限写在各级
	// formula（纯整数，不参与战斗公式求值）。不登记时 ResourceCap 默认
	// 1<<30，万虫蛊/尸爆会无上限堆骷髅，且万虫蛊倍率归一化也会被拉偏。
	if sid := best["131060"]; sid != "" {
		if info := data.ByID[sid]; info != nil && info.Formula != nil {
			if v, err := strconv.ParseUint(*info.Formula, 10, 32); err == nil && v > 0 {
				ctx.SetResourceCap(fid, "skull", int32(v))
			}
		}
	}
	// 化魄（132080）灵魂上限：冻结口径 cap=10（基线 skill_mechanics.py:34
	// soul cap=10；132080 数据无 formula 可读）。不登记时 soul 走
	// ResourceCap 的 1<<30 回落，会无限堆灵魂。
	if best["132080"] != "" {
		ctx.SetResourceCap(fid, "soul", 10)
	}
	// 蓄锐（161020）上限 = 强水 iQiangshui（八景宫 desc「蓄锐值最高为你的
	// 强水值」）。旧存档可能没有 iQiangshui 键（与 141 iQiangfeng 同型坑）：
	// 缺键时不登记上限，蓄锐按资源默认上限累积，避免「缺属性键 → cap=0 →
	// 蓄锐恒 0」的静默失效。
	if best["161020"] != "" {
		if v, ok := attrs["iQiangshui"]; ok && v > 0 && v <= math.MaxInt32 {
			ctx.SetResourceCap(fid, "蓄锐", int32(v))
		}
	}
}

// emitXuruiRow 蓄锐值显示行（客户端 xurui 状态 desc_ex「当前蓄锐值：%s」）：
// 50 行带 Params 时 fightbuilder 自动跟 52 行（与 dot 层数同款）。xurui 是
// 常驻状态（无回合数），Bout 不设——客户端不会自减过期。
func emitXuruiRow(g *ActionGroup, fid int32, v int32) {
	if g == nil {
		return
	}
	if wire, ok := statusWireKey("蓄锐"); ok {
		// 50 挂常驻状态（无回合，客户端不过期）+ 52 当前值（desc_ex「当前蓄锐值」）。
		// W5 守卫：**同一动作组内重复挂同一状态会重置 bout、状态清不掉**，
		// composer 直接拒整条计划（真机 2026-12-03 21:17 实证：1610702 熄灭/
		// 1610602 玄牝之门各 2 次施放全被拒，客户端"没动作"）。同组只挂一次 50，
		// 52 值就地更新；跨动作组（不同施法/敌方攻击）正常重复挂。
		var row52 *AddonRow
		has50 := false
		for i := range g.Addons {
			a := &g.Addons[i]
			if a.Target != fid || a.Key != wire || a.Clear {
				continue
			}
			if a.Params == nil {
				has50 = true
			} else {
				row52 = a
			}
		}
		if row52 != nil {
			row52.Params = []int32{v}
		} else {
			g.Addons = append(g.Addons, AddonRow{Target: fid, Key: wire, Params: []int32{v}})
		}
		if !has50 {
			g.Addons = append(g.Addons, AddonRow{Target: fid, Key: wire})
		}
	}
}

// skillHasDamageDef 技能效果声明是否含 damage 段（冲盈增伤只作用于伤害技能；
// 治疗/辅助技能不消费冲盈）。
func skillHasDamageDef(defs []Effect) bool {
	for _, d := range defs {
		if d.Type == "damage" {
			return true
		}
	}
	return false
}

// skillTargetsEnemy 技能是否**声明了敌对目标**（2026-12-09，打空判定用）。
//
// 判据：任一效果自带 target 且 side=="enemy"，或组级目标声明 side=="enemy"。
// 敌对施法（敌方 AI 施法）时技能表的 side 是绝对阵营，仍然成立 ——
// 玩家的技能表 side=enemy 指的是"敌对方"，对玩家而言就是敌方。
func skillTargetsEnemy(defs []Effect, info *SkillData) bool {
	for _, d := range defs {
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec != nil && spec.Side == "enemy" {
			return true
		}
	}
	// 组级声明（效果无自带 target 时回退 GroupSpec）
	if spec := scopeTargetSpec(info); spec != nil && spec.Side == "enemy" {
		return true
	}
	// 无任何声明的 legacy 回退流：damage 效果默认打敌方（引擎口径「敌方点选
	// 单体」兜底），也算声明了敌对目标。
	if skillHasDamageDef(defs) {
		return true
	}
	return false
}

// skillWouldWipeOut 本次施法是否会**打空**（2026-12-09，前置探测）。
//
// 场景：敌方单位已被前一个操作者（如灵兽）全部击杀，本回合后出手的角色再放
// 范围技 —— 敌对目标一个都解析不到，但服务端仍会发一条 13 施法包，落点指向
// 客户端点选的那个**早已消失的敌方格位**，客户端表现就是「角色把技能释放到
// 了空白处」。
//
// 判据（三条同时成立才算打空）：
//   ① 技能**声明了敌对目标**（有伤害效果，或组级目标 side=enemy）；
//   ② 敌对目标**一个都解析不到**（探测 resolveTargets 的结果）；
//   ③ 该技能**不产生己方侧效果**（否则是「打空敌人但治疗/增益队友成功」，
//      仍是一次有效施法，照常发包）。
//
// ★ 本函数**纯探测、不改任何状态**（不改 ctx、不改组行）：必须赶在
// breakActionStates（隐身破除会改 ctx）与效果流之前判定 —— 否则打空时
// 服务端状态已变、客户端却没收到对应的 51/50 行，双端分叉。
//
// 为什么不在组流层（planTargets/ComposeCast 的 0 目标闸）判：「一个敌人都没
// 打中」与「治疗满血队友」（效果被 clamp 成 0、不产行）在那一层同样表现为
// 「没有效果行」，无法区分 —— 早期版本按行数判，误伤了「治疗满血队友」，
// 客户端连施法动画都没有。故改在目标解析层判定。
//
// 基线口径一致：Python 基线 build_fight_aoe_turn 首行 `if not targets:
// return None` —— 0 命中直接不发包。
func skillWouldWipeOut(ctx *TurnCtx, defs []Effect, info *SkillData, cmd FightCmd, env *EffectEnv) bool {
	if !skillTargetsEnemy(defs, info) {
		return false
	}
	// 探测敌对侧目标解析结果。逐个效果用自己的 target 声明探测（side=enemy
	// 的那些），任一效果能解析到敌对目标就不算打空。
	groupSpec := scopeTargetSpec(info)
	for _, d := range defs {
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil {
			spec = groupSpec
		}
		if spec == nil {
			// 效果与组级都无 target 声明 → 引擎口径是「敌方点选单体」兜底
			// （engine.targetsOf → resolveTargets 的 spec==nil 分支）。探测必须
			// 与之一致，否则无声明的 legacy 技（如 1510201 火种，target=null）
			// 会被误判成打空。
			spec = &targetSpec{Side: "enemy", Selector: "single"}
		}
		if spec.Side != "enemy" {
			continue
		}
		// 敌方施法视角翻转（与 engine.targetsOf 同口径）
		probeSpec := spec
		if env != nil && env.EnemyCast {
			probeSpec = flipTargetSpec(probeSpec)
		}
		if probeSpec == nil {
			continue
		}
		targets := resolveTargets(ctx, probeSpec, cmd.OpID, cmd.Force, cmd.Order)
		// resolveTargets 已按 spec.Side=="enemy" 完成寻址，返回的即敌对侧
		// 目标 —— 不再叠加 IsEnemyUnit 过滤（那会与引擎口径分叉：单位类型
		// 登记为非敌方的目标，引擎照样会打，探测却会判成打空）。
		if len(targets) > 0 {
			return false // 能打到敌对目标 → 不是打空
		}
	}
	// 敌对目标一个都解析不到。还要确认该技能**不会**产生己方侧效果 ——
	// 有己方效果段（治疗/增益队友）时，本次施法依然有效，不能拦。
	if skillHasAllyEffect(defs, groupSpec) {
		return false
	}
	return true
}

// skillHasAllyEffect 技能是否可能产生**己方侧**效果（打空判定的第三条）。
//
// 判据：存在一个效果，其 target 声明 side 是 ally/self（或不限定阵营）。
// 不限定阵营的（如 target 缺省 → 回退组级 enemy 声明）按敌对处理，不算己方。
//
// ★ 排除「从属于伤害的己方段」（2026-12-09）：河洛 121070 泣血的 heal 段声明
// count_from_damage_targets —— desc「回复目标的数量等于伤害的目标数量」，
// 治疗数**派生自**伤害数。伤害目标为 0 时该段必然也回复 0 个（applyHeal 里
// count 被覆盖成 LastDamageTargets），它不是独立的己方效果。若不排除，
// 泣血会被判成「有己方效果」→ 打空时不拦截 → 又发出一条落点指向空格的包。
func skillHasAllyEffect(defs []Effect, groupSpec *targetSpec) bool {
	for _, d := range defs {
		// 从属治疗段：治疗数随伤害数 → 不算独立己方效果。
		if effBool(d.Params, "count_from_damage_targets") {
			continue
		}
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil {
			spec = groupSpec
		}
		if spec == nil {
			// 无声明 → 引擎口径是敌方点选单体（不是己方效果）。
			continue
		}
		switch spec.Side {
		case "ally", "self":
			return true
		}
	}
	return false
}

// petSkillDataID 灵兽技能 per-level 归一（2026-12-04）：客户端面板 id 为
// base+等级位（通常是 ...1），真实数值配置按灵兽等级取 base+level（等级
// clamp 1..5，与客户端表各级 desc 对应；无该级条目回退原 id，兼容旧数据）。
// 纯通用机制，不含任何技能 id 静态分支。
func petSkillDataID(ctx *TurnCtx, fid int32, raw string) string {
	if len(raw) < 2 {
		return raw
	}
	lv := ctx.SummonGrade(fid)
	if lv < 1 {
		return raw
	}
	data, err := LoadSkillData()
	if err != nil {
		return raw
	}
	base := raw[:len(raw)-1]
	// 满级上限按该技能在 by_id 里的实际最高等级取（910/911/912/913 系是
	// 6 级封顶，写死 5 会让满级灵兽错配到 5 级数值）。
	maxLv := int32(5)
	for id := range data.ByID {
		if len(id) != len(raw) || !strings.HasPrefix(id, base) {
			continue
		}
		if n, e := strconv.Atoi(id[len(base):]); e == nil && int32(n) > maxLv {
			maxLv = int32(n)
		}
	}
	if lv > maxLv {
		lv = maxLv
	}
	cand := base + strconv.Itoa(int(lv))
	if data.ByID[cand] == nil {
		return raw
	}
	return cand
}

// summonSkillDataLookup 灵兽/法宝技能 id 归一查表（体感修复 #68，触发框架 §6.3 复用）。
// 几种 id 形态天然错位，不归一查不到：
//   - 406 下发是**分工**的（net/summon.lua:116 只对 SkillLib 拼 "1"）：
//     SkillLib = base（"618"）、Skills/TalentSkills = 完整 id（"6183"，末尾是真实等级位）。
//     被动登记走 SkillLib ∪ Skills，两种形态都会喂到这里，所以本函数必须
//     **同时**认完整 id 与 base（2026-12-08 我曾误判成"三数组统一完整 id"，
//     又把 base 分支当成历史兼容——它其实是 SkillLib 的正经形态）；
//   - 面板 item 的 skill_id 是客户端自己拼的 base..jingjie，与下发值同档时才等价；
//   - by_id 的 pet key 只保留**最高等级**一条（"6455"/"6185"）；
//   - fabao 是 7 位带等级尾位（"1810401"），原样即命中。
//
// 旧实现只在长度>4 时去尾位：pet 4 位 id（"6451"）不满足、base（"645"）也不在表，
// 恒返回 nil → 灵兽技能施放报"不在 skills_data.json"（真机 2026-12-03 09:39
// op=10000501 实证），纯被动也因此从不进 Passive 分支而混进 Skills。
// 归一顺序：原样 → 去尾位 base → pet 族内按 base 前缀找唯一同族条目。
// 族内两种输入方向都要覆盖：raw 是面板形态 id（"6451"，末尾可能是假想等级位）要以
// raw[:len-1] 为 base 找同长条目；raw 是**旧存档尚未迁移的 base**（"618"）要以
// raw 为 base 找长一位的条目（"6185"）——新存档发完整 id 后原样即命中，
// 但战斗登记读的是实例字段，得容忍迁移前写下的历史数据。
// 返回 (配置, 归一后的 data id)：EffectDefsOf/GroupOf/CostExpr 这类按 id 取配置的
// 调用点必须用第二值——短 id 在 GroupOf 里会回退 by_id 自身，仍会落空。
func summonSkillDataLookup(data *SkillDataFile, raw string) (*SkillData, string) {
	if data == nil || raw == "" {
		return nil, ""
	}
	if info := data.ByID[raw]; info != nil {
		return info, raw
	}
	if len(raw) < 2 {
		return nil, ""
	}
	base := raw[:len(raw)-1]
	if info := data.ByID[base]; info != nil {
		return info, base
	}
	for _, c := range []struct {
		prefix string
		length int
	}{
		{raw, len(raw) + 1}, // raw 即 base："618" → "6185"
		{base, len(raw)},    // raw = base+等级位："6451" → "6455"
	} {
		hit, hitID := (*SkillData)(nil), ""
		for id, info := range data.ByID {
			// 只做 pet 族内归一：跨类型借技由 Kind 闸负责，不在这里放宽
			if info.Kind != "pet" || len(id) != c.length || !strings.HasPrefix(id, c.prefix) {
				continue
			}
			if hitID != "" {
				// per-level 数据补齐后同族必然多条：base 输入按最高等级归一，
				// 保持旧口径（精确等级查找由 petSkillDataID 负责）。
				if id > hitID {
					hit, hitID = info, id
				}
				continue
			}
			hit, hitID = info, id
		}
		if hit != nil {
			return hit, hitID
		}
	}
	return nil, ""
}

// summonPassiveGroup 灵兽被动组 id：hero 组是 6 位前缀；pet base 短于 6 位时
// 全串即组（等级演化由 SkillLib 内多条同前缀 id 覆盖）。
func summonPassiveGroup(sid string) string {
	if len(sid) >= 6 {
		return sid[:6]
	}
	return sid
}

// registerSummonPassives 开战登记灵兽被动技能组（体感修复 #68）：与玩家
// registerPassivesAtStart 同口径（同组取最高级），技能源 = SkillLib ∪ Skills
// 双集合（被动技大多只在技能库，wield 槽未必有）。旧实现只登记玩家 UID，
// 灵兽被动钩子（反震/化灵等）永不触发。
func registerSummonPassives(ctx *TurnCtx, fid int32, skillRaw []string) {
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 灵兽被动登记跳过（技能表加载失败）: %v", err)
		return
	}
	seen := map[string]bool{}
	best := map[string]string{}
	for _, raw := range skillRaw {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		info, _ := summonSkillDataLookup(data, raw)
		if info == nil || !info.Passive {
			continue
		}
		g := summonPassiveGroup(raw)
		if info.Grade > 0 {
			// 同组多等级：Grade 字段缺省时按原样保留（pet base 无等级尾位）
			if cur, ok := best[g]; ok {
				if curInfo := data.ByID[cur]; curInfo != nil && curInfo.Grade >= info.Grade {
					continue
				}
			}
		} else if _, ok := best[g]; ok {
			continue
		}
		best[g] = raw
	}
	list := make([]string, 0, len(best))
	for _, sid := range best {
		list = append(list, sid)
	}
	sort.Strings(list)
	ctx.SetPassives(fid, list)
}

// ---------- 蓄力（xuli）判定与数据读取（设计块 B） ----------
//
// skills_data.json 的 xuli 字段是客户端 info_skill_config 权威表的蓄力标记：
// xuli 非 0 = 蓄力技能（本回合所有人动作完成后才释放，蓄力期间挂 xuli 状态
// 特效）。该字段由数据侧追加在 by_id（逐级，49 条）与 by_group（组级，8 条）
// 两处；Go 加载层的 SkillData 未保留它，这里用轻量结构解析一次并缓存——不新增
// 结构体字段、不触碰 skills_data.go（文件所有权在数据侧）。

var (
	skillXuliOnce    sync.Once
	skillXuliByID    map[string]int32   // 7 位技能 id → xuli
	skillXuliByGr    map[string]int32   // 6 位组 id → xuli
	skillXuliImmByID map[string]float64 // 7 位技能 id → 随机蓄力「立即出手」概率
	skillXuliImmByGr map[string]float64 // 6 位组 id → 随机蓄力「立即出手」概率
)

// loadSkillXuli 解析 embed/data/skills_data.json 的 xuli 字段（一次性）。
// 读取/解析失败时退化为空表（蓄力机制关闭、回退改造前行为，不阻断施法）。
func loadSkillXuli() {
	raw, err := embedAll.ReadFile("embed/data/skills_data.json")
	if err != nil {
		log.Printf("fight: 蓄力字段 xuli 读取失败（按无蓄力处理）: %v", err)
		return
	}
	type xuliEntry struct {
		Xuli                *int32   `json:"xuli"`
		XuliRandomImmediate *float64 `json:"xuli_random_immediate"`
	}
	var doc struct {
		ByID    map[string]xuliEntry `json:"by_id"`
		ByGroup map[string]xuliEntry `json:"by_group"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		log.Printf("fight: 蓄力字段 xuli 解析失败（按无蓄力处理）: %v", err)
		return
	}
	byID := make(map[string]int32, len(doc.ByID))
	byGr := make(map[string]int32, len(doc.ByGroup))
	immByID := map[string]float64{}
	immByGr := map[string]float64{}
	for k, v := range doc.ByID {
		if v.Xuli != nil && *v.Xuli > 0 {
			byID[k] = *v.Xuli
			if v.XuliRandomImmediate != nil && *v.XuliRandomImmediate > 0 {
				immByID[k] = *v.XuliRandomImmediate
			}
		}
	}
	for k, v := range doc.ByGroup {
		if v.Xuli != nil && *v.Xuli > 0 {
			byGr[k] = *v.Xuli
			if v.XuliRandomImmediate != nil && *v.XuliRandomImmediate > 0 {
				immByGr[k] = *v.XuliRandomImmediate
			}
		}
	}
	skillXuliByID, skillXuliByGr = byID, byGr
	skillXuliImmByID, skillXuliImmByGr = immByID, immByGr
}

// skillXuliOf 技能 id 的蓄力标记（by_id 逐级优先，by_group 6 位组级兜底；
// 无标记返回 0）。纯指令（hold/defense/skill/xuli/空）恒 0——对齐基线
// _is_charge_skill_id 的"纯指令不是技能 id"口径。
func skillXuliOf(skillID string) int32 {
	switch skillID {
	case "", "hold", "defense", "skill", "xuli":
		return 0
	}
	skillXuliOnce.Do(loadSkillXuli)
	if v, ok := skillXuliByID[skillID]; ok {
		return v
	}
	if len(skillID) >= 6 {
		if v, ok := skillXuliByGr[skillID[:6]]; ok {
			return v
		}
	}
	return 0
}

// skillXuliImmediateChance 随机蓄力的「立即出手」概率（0 = 非随机蓄力）。
// 153060 徐缓无常：蓄力 1~2 回合，1 回合（概率 50%）当前回合直接出手，
// 2 回合下回合出手。
func skillXuliImmediateChance(skillID string) float64 {
	switch skillID {
	case "", "hold", "defense", "skill", "xuli":
		return 0
	}
	skillXuliOnce.Do(loadSkillXuli)
	if v, ok := skillXuliImmByID[skillID]; ok {
		return v
	}
	if len(skillID) >= 6 {
		if v, ok := skillXuliImmByGr[skillID[:6]]; ok {
			return v
		}
	}
	return 0
}

// skillIsChargeSkill 该技能是否蓄力技（xuli>0）。判定唯一入口：handler 产姿势/
// 释放计划、settleTurn 排序与缓存分发都调它，避免两处口径漂移。
func skillIsChargeSkill(skillID string) bool {
	return skillXuliOf(skillID) > 0
}

// isChargeCmd 该条 325 指令是否蓄力技施放（settleTurn 排序用）：只有 skill
// 指令带技能 id；其余指令（hold/attack/defense/…）恒非蓄力。
func isChargeCmd(cmd FightCmd) bool {
	return cmd.Action == "skill" && skillIsChargeSkill(cmd.SkillID)
}

// chargePoseBout 蓄力状态 bout：固定 999（客户端约定的「永久」）。客户端
// cmd_bout_end(20) 会把 addon_bout != 999 的状态 -1、减到 0 自动 clear
// （fighter.lua.dec:181-188）——本回合内任何一条 20 都会让 xuli 闪一下就没，
// 999 让它只认释放组的 51,self,xuli（基线 _send_charge_pose 同款）。
const chargePoseBout = int32(999)

// chargeStateKey 蓄力状态键（fight_status 表内 addon_id "xuli" = 蓄力）。
const chargeStateKey = "xuli"

// chargePosePlan 蓄力姿势组：7,skill / 1 / 50,self,xuli,999 / 2 / 8（无 13、
// 无 12）。姿势必须在本回合开始时（施放阶段）就发——压到回合末释放时再发的话
// 特效一闪就没，玩家看到的是"蓄力没蓄成"（基线 _send_charge_pose 注释口径）。
func chargePosePlan(cmd FightCmd) CastPlan {
	bout := chargePoseBout
	return CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		NoCast:   true,
		Groups: []ActionGroup{{
			Addons: []AddonRow{{Target: cmd.OpID, Key: chargeStateKey, Bout: &bout}},
		}},
	}
}

// chargeReleasePlan 蓄力释放计划：正常施法组（13 + 效果行）+ 组末
// 51,self,xuli 清蓄力状态（设计块 B 第 2/5 点）。Target 的 Addons 在 composer
// 里排在 2 之前、13/12 之后——与基线 b.clear_addon(s.uid,"xuli") 后 Build 同款：
// 蓄力特效与状态文字在同一帧消失。
func chargeReleasePlan(cmd FightCmd, g ActionGroup) CastPlan {
	g.Addons = append(g.Addons, AddonRow{Target: cmd.OpID, Key: chargeStateKey, Clear: true})
	return CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Release:  true,
		Groups:   []ActionGroup{g},
	}
}

// registerPlayerTriggers 开战登记玩家技能表里的触发声明（设计块 G 第 2 点）。
// 与 registerSummonTriggers 同口径，数据源是玩家 st.Skills（含被动技——风怒
// 1410701-04 是 passive）；收集/去重（按 6 位组前缀取最高级，防同一 trigger
// 被 4 个等级各登记一次 → 一次西风烈叠 4 层）收敛在
// fighttrigger.collectPlayerTriggers（effect-target 写范围），本函数只做
// LoadSkillData + AddTriggers。此前玩家路径只有 registerPassivesAtStart 的
// 被动组登记，cast 事件无人消费。
func registerPlayerTriggers(ctx *TurnCtx, fid int32, skills []uint32) {
	if len(skills) == 0 {
		return
	}
	data, err := LoadSkillData()
	if err != nil {
		log.Printf("fight: 玩家触发登记跳过（技能表加载失败）: %v", err)
		return
	}
	ctx.AddTriggers(fid, collectPlayerTriggers(data, skills))
}
