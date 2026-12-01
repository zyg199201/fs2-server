package fs2server

// fighthandler.go —— 指令适配层：ActionHandler 接口与注册表（设计 §4.2，Task 3.1）。
//
// 每条 325 指令一个 handler，实现统一接口，只依赖 TurnCtx、只产出 CastPlan；
// composer（T2.2）负责把 CastPlan 机械映射成命令流。新增指令 = 新增一个 handler，
// 不碰引擎。本文件只建接口与注册表，HandleFightCmd 的接线属 T4.2 回合引擎，
// 现有 325 流程保持不动。

import (
	"fmt"
	"log"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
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

// attackHandler 普攻（设计 §3.2）：单动作组，伤害 = Attrs["iAttack"] 固定值
// （手册不规定普攻公式，属服务端自由度；不加浮动，固定值先跑通，浮动属调参）。
// M5 起伤害经 emitDamage 咽喉产出（无敌/吸收池/减伤/易伤/不屈全收口），
// 并消费祭剑连击层数（战击 lianji_state：追加一段等额攻击，层尽移除状态）。
// 目标 = cmd.Force/Order 经 FighterAt 换算 fighter_id；寻址失败、缺属性、
// 缺血量信息一律 error（客户端不会发无效目标，发了就是异常，不静默改打
// 别的目标）。
type attackHandler struct{}

func (attackHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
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

// holdHandler 待机（hold/auto 共用）：玩家放弃本回合操作，不产出任何施法流。
type holdHandler struct{}

func (holdHandler) Resolve(ctx *TurnCtx, cmd FightCmd) ([]CastPlan, error) {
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

// resolveSkill 是 hero/summon/fabao 共用的公式流；wantKind="" 表示 hero（不校验
// Kind，保持既有行为），非空则要求 skills_data.json 的 Kind 与之相等。
func resolveSkill(ctx *TurnCtx, cmd FightCmd, wantKind string) ([]CastPlan, error) {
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

	// CD 检查：剩余 >0 拒绝施放（错误信息带剩余回合数，供消费侧提示）
	if left, ok := ctx.CDLeft(cmd.OpID, cmd.SkillID); ok && left > 0 {
		return nil, fmt.Errorf("fight: 技能 %s 冷却中（剩 %d 回合）", cmd.SkillID, left)
	}

	data, err := LoadSkillData()
	if err != nil {
		return nil, fmt.Errorf("fight: 技能 %s 公式表加载失败: %w", cmd.SkillID, err)
	}
	info := data.ByID[cmd.SkillID]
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
	// 效果声明：审核组才有 effect_defs；无声明时分两路——
	//   - 有 desc 公式（含 53 组 legacy 老树技）：走单体伤害回退流（老口径）；
	//   - 无公式纯 legacy：按 defense 兜底；非 legacy 无声明属数据缺失，报错暴露。
	defs := data.EffectDefsOf(cmd.SkillID)
	if len(defs) == 0 {
		if info.Formula != nil && *info.Formula != "" {
			defs = []EffectDef{{Type: "damage", Params: map[string]any{
				"formula": *info.Formula, "element": "魔法", "legacy_fallback": true,
			}}}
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
		if grp := data.GroupOf(cmd.SkillID); grp != nil {
			formulas = grp.Formulas
		}
	}
	defs, err = resolveEffectFormulas(defs, formulas)
	if err != nil {
		return nil, fmt.Errorf("fight: 技能 %s 公式索引解析失败: %w", cmd.SkillID, err)
	}
	// 单体目标严格校验（老口径保留：客户端不会发无效目标，发了就是异常；
	// 群体/范围/排序选择器由解析器自兜底，不在此拦）
	if spec := parseTargetSpec(info.Target); spec == nil || spec.Selector == "" || spec.Selector == "single" {
		if spec == nil || spec.Side != "self" {
			tID, ok := ctx.FighterAt(cmd.Force, cmd.Order)
			if !ok {
				return nil, fmt.Errorf("fight: skill 目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
			}
			if hp, _, ok := ctx.HPInfoOf(tID); !ok || hp <= 0 {
				return nil, fmt.Errorf("fight: skill 目标 %d 已死亡，不可选中", tID)
			}
		}
	}

	// 公式 scope：施法者整套属性 + iGrade 技能等级注入（calcDamage 同款口径：
	// info.Grade 优先，缺省取技能 id 末两位）
	attrs, ok := ctx.AttrsOf(cmd.OpID)
	if !ok {
		return nil, fmt.Errorf("fight: skill 施法者 %d 无属性表（公式求值需要）", cmd.OpID)
	}
	scope := make(map[string]uint64, len(attrs)+1)
	for k, v := range attrs {
		scope[k] = v
	}
	grade := uint64(info.Grade)
	if grade == 0 {
		grade = gradeFromID(cmd.SkillID)
	}
	scope["iGrade"] = grade

	// 扣蓝：Need 公式（"mp:#f[...]"）求值；need="0" 或非 mp 前缀时 CostExpr
	// 为空串即无消耗（Python skill_cost 同口径）
	cost := int32(0)
	if costExpr := data.CostExpr(cmd.SkillID); costExpr != "" {
		c64, err := evalSkillExpr(costExpr, scope)
		if err != nil {
			return nil, fmt.Errorf("fight: 技能 %s 耗蓝公式求值失败: %w", cmd.SkillID, err)
		}
		if c64 > math.MaxInt32 {
			return nil, fmt.Errorf("fight: 技能 %s 耗蓝 %d 超出 int32", cmd.SkillID, c64)
		}
		cost = int32(c64)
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
		GroupSpec: parseTargetSpec(info.Target),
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
	if !skipEffects {
		for i := int32(0); i < effectRuns; i++ {
			if err := runEffectDefs(ctx, g, defs, env); err != nil {
				return nil, fmt.Errorf("fight: 技能 %s 效果结算失败: %w", cmd.SkillID, err)
			}
		}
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
	// 扣蓝行（5 加法负值行，施法者、不进 3 受击，WireBuilder.Mana 同口径）
	// + 15 iMpPercent 行（扣减后百分比）
	if cost > 0 {
		mpAfter := mp - cost
		mpPct := int32(int64(mpAfter) * 100 / int64(maxMP))
		g.Rows = append(g.Rows, EffectRow{Target: cmd.OpID, Value: -cost, Kind: "mp"})
		g.Percents = append(g.Percents, PercentRow{Target: cmd.OpID, Prop: "iMpPercent", Value: mpPct})
	}

	// CD 登记：命中后 42,uid,skill,cd 归回合引擎（T4.3，见 SetCD 注释）
	ctx.SetCD(cmd.OpID, cmd.SkillID, int32(info.CD))

	plan := CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Groups:   []ActionGroup{*g},
	}
	return []CastPlan{plan}, nil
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
	"auto":    holdHandler{},
	"item":    itemHandler{},
	"summon":  summonHandler{},
	"fabao":   skillHandler{},
	"catch":   catchHandler{},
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
}

// summonSkillDataLookup 灵兽技能 id 归一查表（体感修复 #68，触发框架 §6.3 复用）：
// SkillLib/Skills 存服务端原始 id，而 by_id 的 key 有两种形态——pet 是 base
// 本身（2~4 位，'9601'/'275'），fabao 带等级尾位（7 位，'1810101'）。依次尝试
// 原样 / 去尾位（长度>4 时）查表，返回首个命中。
func summonSkillDataLookup(data *SkillDataFile, raw string) *SkillData {
	if raw == "" {
		return nil
	}
	if info := data.ByID[raw]; info != nil {
		return info
	}
	if len(raw) > 4 {
		return data.ByID[raw[:len(raw)-1]]
	}
	return nil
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
		info := summonSkillDataLookup(data, raw)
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
