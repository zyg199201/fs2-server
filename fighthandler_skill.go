package fs2server

// fighthandler_skill.go —— 技能解析与目标选择（由 fighthandler.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"log"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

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
	// 例外：客户端"直接点敌方"发的 1000000 已在 skillHandler.Resolve 入口分流成
	// 普攻（clientPlainAttackSkillID），走不到这里。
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

	data, err := skillpkg.LoadSkillData()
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
			defs = []skillpkg.EffectDef{{Type: "damage", Params: map[string]any{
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
	defs, err = skillpkg.ResolveEffectFormulas(defs, formulas)
	if err != nil {
		return nil, fmt.Errorf("fight: 技能 %s 公式索引解析失败: %w", cmd.SkillID, err)
	}
	// 嘲讽强制改向（设计 §4.4）：仅敌对单体/范围/排序技能改成嘲讽者，
	// 友方/自身与全体技能保持原目标。
	cmd = tauntOverride(ctx, cmd, info)
	// 单体目标严格校验（老口径保留：客户端不会发无效目标，发了就是异常；
	// 群体/范围/排序选择器由解析器自兜底，不在此拦）。
	//
	// ★ 目标声明可能在**效果级 target**（例：灵兽明鉴 6381–6385 顶层 target=null、
	// scope=TARGET_SIDE_ENEMY，但 3 段效果的 target 都是 area/fanwei1）。旧判断
	// 只看 scopeTargetSpec(info)（顶层/组级）得到 nil → 落进单体严格校验 →
	// 点空位时 FighterAt 找不到单位直接报「目标寻址失败」整条指令被丢。
	// 必须把效果级声明纳入判断：只要存在非单体（area/all/sort/random）效果，
	// 就不做点选位必须站人的强校验；全部为 self 也不需要点选位。
	if skillNeedsSingleTargetValidation(info, defs) {
		tID, ok := ctx.FighterAt(cmd.Force, cmd.Order)
		if !ok {
			return nil, fmt.Errorf("fight: skill 目标寻址失败 force=%d order=%d", cmd.Force, cmd.Order)
		}
		if hp, _, ok := ctx.HPInfoOf(tID); !ok || hp <= 0 {
			// 目标在指令构造后被其他行动打死（蓄力延后释放最常见）：敌对单体
			// 技能自动改打当前存活的敌人，避免整条指令静默作废（「选了技能没放出来」）。
			if spec := scopeTargetSpec(info); spec == nil || spec.Side == "enemy" {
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

	// 公式 scope = 施法者整套属性 + iGrade。
	//
	// iGrade 权威源 = 施法者自身属性表里的 iGrade（客户端 tips 用 owner_prop.iGrade
	// 求 need/公式，parse_func_str 的 `#k(iGrade)` 就是它）：
	//   - 人物：iGrade = 人物等级（存档 Attrs.iGrade，登录 238 同步的 grade）；
	//   - 灵兽：iGrade = 灵兽等级（summonAttrs 里 iGrade 已是等级）；
	//   - 法宝：iGrade = 法宝等级（fabaoAttrs 自带）。
	// 仅属性表缺键时才退回数据条目 grade / id 末两位。旧实现对人物/法宝强制覆盖
	// 成数据条目 grade，导致面板「凝血箭 mp:1530（60×5×5.1）」而服务端按 grade=114
	// 判需 2907、实有 2836 被拒「放不出来」（录像 100008-2026-12-16-17-26-46）。
	attrs, ok := ctx.AttrsOf(cmd.OpID)
	if !ok {
		return nil, fmt.Errorf("fight: skill 施法者 %d 无属性表（公式求值需要）", cmd.OpID)
	}
	scope := make(map[string]uint64, len(attrs)+3)
	for k, v := range attrs {
		scope[k] = v
	}
	if _, ok := scope["iGrade"]; !ok {
		if wantKind == "pet" {
			scope["iGrade"] = uint64(ctx.SummonGrade(cmd.OpID))
		} else {
			grade := uint64(info.Grade)
			if grade == 0 {
				grade = gradeFromID(cmd.SkillID)
			}
			scope["iGrade"] = grade
		}
	}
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
	if strings.HasPrefix(cmd.SkillID, "161080") {
		log.Printf("fight: 道生一施放 op=%d skill=%s 隐身=%v 不可选中=%v 道生一=%v 冲盈=%v",
			cmd.OpID, cmd.SkillID, ctx.HasState(cmd.OpID, "隐身"),
			ctx.HasFlag(cmd.OpID, FlagUntargetable), ctx.HasState(cmd.OpID, "道生一"),
			ctx.HasState(cmd.OpID, "冲盈"))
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
		// 15 iMp 绝对值：客户端战斗属性面板（fight_prop_wnd 读 iMp 显示「法力:x/y」）
		// 与技能栏 lack_of_mp 置灰监听的都是 iMp_change，只发百分比会让法力数字
		// 永远停在开局值、蓝不够也不灰。与 iMpPercent 成对下发。
		g.Percents = append(g.Percents,
			PercentRow{Target: cmd.OpID, Prop: "iMp", Value: mpAfter},
			PercentRow{Target: cmd.OpID, Prop: "iMpPercent", Value: mpPct},
		)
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
func applyChongjieOnCast(ctx *TurnCtx, g *ActionGroup, caster int32, skillID string, data *skillpkg.SkillDataFile) {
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
// 再补上 #f[...] 包壳交给 skillpkg.EvalExpr。两步缺一不可：
//   - 导出表里 formula 存的是 #f[...] 内层表达式（无壳），skillpkg.EvalExpr 需要壳；
//   - 引擎 tokenize 不识别 '#'，直接喂 "#k(...)" 会把 '#' 当空词 panic
//     （T3.3 探针实证），必须先替换——引擎属范围外不动，在本层替换。
func evalSkillExpr(expr string, scope map[string]uint64) (uint64, error) {
	sub := kVarRe.ReplaceAllStringFunc(expr, func(m string) string {
		name := kVarRe.FindStringSubmatch(m)[1]
		return strconv.FormatUint(scope[name], 10)
	})
	return skillpkg.EvalExpr("#f["+sub+"]", scope)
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
	data, err := skillpkg.LoadSkillData()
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
		resolved, err := skillpkg.ResolveEffectFormulas(defs, info.Formulas)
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
	data, err := skillpkg.LoadSkillData()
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
	if wire, ok := config.StatusWireKey("蓄锐"); ok {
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

// skillNeedsSingleTargetValidation 是否需要「点选位必须站着合格单位」的
// 单体严格校验。组级/顶层 target 优先；顶层缺省时（如灵兽明鉴 target=null、
// 只有效果级 target）必须看效果级声明，不能把 AOE 误当单体拒绝空位点选。
func skillNeedsSingleTargetValidation(info *skillpkg.SkillData, defs []Effect) bool {
	if spec := scopeTargetSpec(info); spec != nil {
		if spec.Side == "self" {
			return false
		}
		return spec.Selector == "" || spec.Selector == "single"
	}
	sawExplicit, sawNonSelfSingle := false, false
	for _, d := range defs {
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil {
			continue
		}
		sawExplicit = true
		if spec.Side == "self" {
			continue
		}
		if spec.Selector != "" && spec.Selector != "single" {
			// 任一效果是 area/all/sort/random：空位/尸体格由 resolveTargets 按坐标解析。
			return false
		}
		sawNonSelfSingle = true
	}
	if sawExplicit && !sawNonSelfSingle {
		return false // 全部效果都是 self
	}
	return true // 显式单体，或完全无声明走旧口径「敌方点选单体」
}

// skillTargetsEnemy 技能是否**声明了敌对目标**（2026-12-09，打空判定用）。
//
// 判据：任一效果自带 target 且 side=="enemy"，或组级目标声明 side=="enemy"。
// 敌对施法（敌方 AI 施法）时技能表的 side 是绝对阵营，仍然成立 ——
// 玩家的技能表 side=enemy 指的是"敌对方"，对玩家而言就是敌方。
func skillTargetsEnemy(defs []Effect, info *skillpkg.SkillData) bool {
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
