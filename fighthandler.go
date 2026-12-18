package fs2server

// fighthandler.go —— 指令适配层：ActionHandler 接口与注册表（设计 §4.2，Task 3.1）。
//
// 每条 325 指令一个 handler，实现统一接口，只依赖 TurnCtx、只产出 CastPlan；
// composer（T2.2）负责把 CastPlan 机械映射成命令流。新增指令 = 新增一个 handler，
// 不碰引擎。本文件只建接口与注册表，HandleFightCmd 的接线属 T4.2 回合引擎，
// 现有 325 流程保持不动。

import (
	"fmt"
	skillpkg "fs2server/internal/skill"
	"log"
	"math"
	"sort"
	"strings"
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
func tauntOverride(ctx *TurnCtx, cmd FightCmd, info *skillpkg.SkillData) FightCmd {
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

// clientPlainAttackSkillID 客户端"直接点敌方"发来的技能 id。
// 依据：fight_const.lua.dec:29 `SKILL_ATTACK = "1000000"`；
// fight_select_mgr.lua.dec:1682-1693（未选技能时点敌方，把 cmd 置 skill、
// skill 置 SKILL_ATTACK）→ 1748-1750 → 1547 `server_fight_cmd(...)`。
// 也就是说这条操作在 wire 上是 cmd="skill" + skill_id="1000000"，
// **不是** cmd="attack"（只有「攻击」按钮/自动战斗才发 attack）。
const clientPlainAttackSkillID = "1000000"

// resolveClickAttack 把"点敌方 = 普通攻击"解析成普攻流（与 cmd="attack" 同口径）：
// 目标按 cmd.Force/Order 寻址，解析与 cmd="attack" 完全共用 attackHandler
// （嘲讽改向、祭剑连击、减伤/无敌/易死全部同一条咽喉）。
// 口径（用户 2026-12-14 拍板）：点队友也要真打到队友身上，不做阵营过滤；
// 只有点到"操作者自己"时不算攻击（置防御、零计划），避免误触自残。
// 历史缺陷：1000000 不在玩家技能表，旧 resolveSkill 按"表外 id → 防御兜底"处理，
// 于是"点敌人"等于待机一回合，玩家体感就是点了没反应。
func resolveClickAttack(ctx *TurnCtx, cmd FightCmd, ut UnitType) ([]CastPlan, error) {
	switch ut {
	case UnitHero, UnitSummon:
	default:
		return nil, fmt.Errorf("fight: 点选普攻的施法者 %d 单位类型 %d 不支持普攻", cmd.OpID, int32(ut))
	}
	target, ok := ctx.FighterAt(cmd.Force, cmd.Order)
	if !ok {
		return nil, fmt.Errorf("fight: 点选普攻目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
	}
	if target == cmd.OpID {
		ctx.SetFlag(cmd.OpID, FlagDefending)
		log.Printf("fight: %d 点选自己，不算攻击，按防御处理", cmd.OpID)
		return nil, nil
	}
	return attackHandler{}.Resolve(ctx, cmd)
}

// skillHandler 技能（fabao 复用同 handler，设计 §4.2/§4.3/§5.5）：按施法者 op
// 的单位类型路由技能表来源——hero 用 PlayerState.Skills；灵兽用实例 Skills；
// 法宝用 info_fabao_config 的 skill1..4。三者公式统一走 skills_data.json 同一张
// 表（按 Kind 区分），按单位类型强制 Kind 匹配；enemy 无技能目录，error 拒绝。
// hero 流程（设计 §3.2）：
//   - skillID∈玩家技能表（UnitStateSource.SkillList），否则按 defense 处理
//     （置 FlagDefending、零 CastPlan——客户端发的表外 id 视为放弃操作改防御）；
//   - CD 检查：TurnCtx.CDLeft 剩余 >0 拒绝（error，由消费侧决定兜底口径）；
//   - 扣蓝：Need 公式（"mp:#f[...]"）skillpkg.EvalExpr 求值，蓝量不足拒绝；扣蓝产出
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
	// 直接点敌方 = 普攻（见 clientPlainAttackSkillID）：必须先于"技能表校验"
	// 分流，否则 1000000 被判表外按防御兜底，点敌人等于待机。
	if cmd.SkillID == clientPlainAttackSkillID {
		return resolveClickAttack(ctx, cmd, ut)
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
func skillIsPhysical(data *skillpkg.SkillDataFile, dataID string) bool {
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
func legacyStateDefs(info *skillpkg.SkillData) []skillpkg.EffectDef {
	var defs []skillpkg.EffectDef
	if strings.Contains(info.Desc, "必定产生一粒火种") {
		defs = append(defs, skillpkg.EffectDef{Type: "debuff", Params: map[string]any{
			"state": "huozhong", // 火种（fight_status 有映射 → 发 50 行）
			"turns": 4,          // 火种 desc：「持续4回合」
		}})
	}
	return defs
}
