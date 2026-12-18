package fs2server

// fightturn_hooks.go —— 死亡与状态触发钩子（由 fightturn.go 拆分，仅文件组织调整，语义不变）。

import (
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"log"
	"math/rand"
	"sort"
)

// applyDeathEnrage 把阵亡单位的 death_enrage 加成永久记到本场（存活主怪吃，
// 见 enemyAttrsFor）。同队多只累积；非 BOSS 单位不受影响，避免小怪互加。
func (svc *FightService) applyDeathEnrage(fs *BattleState, died []int32) {
	if fs == nil || len(died) == 0 {
		return
	}
	fs.TurnMu.Lock()
	defer fs.TurnMu.Unlock()
	for _, id := range died {
		e := fs.enemyByID(id)
		if e == nil || e.DeathEnrageStat == "" || e.DeathEnrageValue <= 0 {
			continue
		}
		switch e.DeathEnrageStat {
		case "atk":
			fs.EnrageAtk += e.DeathEnrageValue
		case "def":
			fs.EnrageDef += e.DeathEnrageValue
		case "speed":
			fs.EnrageSpeed += e.DeathEnrageValue
		}
	}
}

// clampUnit 把一次增量落到 [0, max] 区间（max<=0 只钳下限）。
func clampUnit(cur, delta, max int32) int32 {
	n := int64(cur) + int64(delta)
	if n < 0 {
		n = 0
	}
	if max > 0 && n > int64(max) {
		n = int64(max)
	}
	return int32(n)
}

// applyPlan 把 CastPlan 的数值行落库到 BattleState：目标为玩家写
// FightPlayer.HP/MP，为灵兽写回 SummonInstance.HP/MP（T7 M1：灵兽真掉血，
// 与 HPInfo/S2C 406 的实例 HP 一致），否则查 Enemies 写对应字段。
// 法宝无血蓝字段，不落库（固定 1/1）。血/蓝钳 0 下限兜底状态非负（计划行
// 数值与 15 百分比的一致性由 handler/markDies 保证，这里只管状态）。
func applyPlan(fs *BattleState, plan *CastPlan) {
	for _, g := range plan.Groups {
		for _, r := range g.Rows {
			if p := fs.playerOfFID(r.Target); p != nil {
				switch r.Kind {
				case "hp":
					mx, _ := fs.unitMaxHP(p.HeroFID)
					p.HP = clampUnit(p.HP, r.Value, mx)
				case "mp":
					mx, _ := fs.unitMaxMP(p.HeroFID)
					p.MP = clampUnit(p.MP, r.Value, mx)
				}
				continue
			}
			if s := fs.summonByID(r.Target); s != nil {
				switch r.Kind {
				case "hp":
					mx, _ := fs.unitMaxHP(r.Target)
					s.HP = uint32(clampUnit(int32(s.HP), r.Value, mx))
				case "mp":
					mx, _ := fs.unitMaxMP(r.Target)
					s.MP = uint32(clampUnit(int32(s.MP), r.Value, mx))
				}
				continue
			}
			for _, e := range fs.Enemies {
				if e.ID != r.Target {
					continue
				}
				switch r.Kind {
				case "hp":
					alive := e.HP > 0
					e.HP = clampUnit(e.HP, r.Value, e.MaxHP)
					// 记录死亡回合（31030「两个小宝同一回合内死亡」的判定数据）：
					// 只记首次死亡，复活后再死沿用首次回合号。
					if alive && e.HP <= 0 && e.DeathTurn == 0 {
						e.DeathTurn = fs.Turn.Load()
					}
				case "mp":
					e.MP = clampUnit(e.MP, r.Value, e.MaxMP)
				}
			}
		}
	}
}

// enemyPickTarget 敌方出手目标选择（设计事实：战斗中法宝不可被攻击——
// 法宝永不进候选；候选 = 玩家 + 存活灵兽）：
// 嘲讽改向 > 存活候选随机（封印/隐身过滤），无候选返回 0（怪空过）。
func (svc *FightService) enemyPickTarget(fs *BattleState, enemyID int32) int32 {
	if by, ok := fs.Ctx.TauntBy(enemyID); ok {
		// 嘲讽者必须存活且可选，否则回落候选池
		if hp, _, ok2 := fs.Ctx.HPInfoOf(by); ok2 && hp > 0 && !fs.Ctx.HasFlag(by, FlagUntargetable) {
			return by
		}
	}
	// 候选池：全部存活英雄（S2-30，多玩家化）+ 全部存活灵兽；法宝永不入选。
	// aliveHeroes 已按 HP>0 过滤，这里再按 FlagUntargetable（封印/隐身）过滤；
	// 灵兽仍遍历 Ctx.SummonIDs（全部灵兽），逐个过滤 hp<=0 / FlagUntargetable。
	cands := []int32{}
	for _, fid := range fs.aliveHeroes() {
		if fs.Ctx.HasFlag(fid, FlagUntargetable) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp > 0 {
			cands = append(cands, fid)
		}
	}
	for _, sid := range fs.Ctx.SummonIDs() {
		if hp, _, ok := fs.Ctx.HPInfoOf(sid); ok && hp > 0 && !fs.Ctx.HasFlag(sid, FlagUntargetable) {
			cands = append(cands, sid)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}

// buildEnemySpellPlan 法系敌人施放法术（用户 2026-12-03：普通遇敌 5 个敌人、
// 其中 2 个会释放法术）。与玩家施法共用同一效果引擎与 composer 唯一出口：
// 13 放法动画 + 技能表 effect_defs 效果，目标固定为本次 AI 选中的玩家单位。
// skill 是本次选中的技能（玄关职业组或旧的单技能），零值（ID 空）返回 nil。
func (svc *FightService) buildEnemySpellPlan(fs *BattleState, e *FightEnemy, target int32, skill EnemySkill) *CastPlan {
	if e == nil || skill.ID == "" {
		return nil
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return nil
	}
	info := data.ByID[skill.ID]
	if info == nil {
		return nil
	}
	defs := data.EffectDefsOf(skill.ID)
	if len(defs) == 0 {
		return nil
	}
	resolved, err := skillpkg.ResolveEffectFormulas(defs, info.Formulas)
	if err != nil {
		log.Printf("fight: 敌方法术公式解析失败 enemy=%d skill=%s: %v", e.ID, skill.ID, err)
		return nil
	}
	// 敌方面板化公式作用域（设计 §4.5）：普攻与技能共用同一套面板口径，
	// 状态/机制加成（狂暴、复仇、嘲讽降攻等）同时作用于普攻与技能。
	scope := enemySkillScope(fs, e)
	// 组目标（设计 §4.2）：统一走 enemySkillGroupSpec —— 组审核 target、scope
	// 范围、效果声明阵营（治疗/增益）依次回退，最后才是敌方点选单体。side 交给
	// targetsOf 按 EnemyCast 视角翻转。
	groupSpec := enemySkillGroupSpec(data, info, skill.ID)
	// 中心 = AI 选中的单位（敌对=玩家、友方=友军）；CmdForce/CmdOrder 与 13
	// 放法落点保持一致（设计 §4.2）。目标未登记站位时沿用旧口径玩家位。
	centerForce, centerOrder := int32(1), fightSelfOrder
	if f, o, ok := fs.Ctx.PositionOf(target); ok {
		centerForce, centerOrder = f, o
	}
	g := &ActionGroup{}
	env := &EffectEnv{
		Caster: e.ID, SkillID: skill.ID, Scope: scope,
		CmdForce: centerForce, CmdOrder: centerOrder,
		GroupSpec: groupSpec, EnemyCast: true,
	}
	if err := runEffectDefs(fs.Ctx, g, resolved, env); err != nil {
		log.Printf("fight: 敌方法术结算失败 enemy=%d skill=%s: %v", e.ID, skill.ID, err)
		return nil
	}
	if len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0 {
		return nil
	}
	return &CastPlan{CasterID: e.ID, SkillID: skill.ID, Force: centerForce, Order: centerOrder,
		Groups: []ActionGroup{*g}}
}

// maybeTransform 战斗内变身（杀劫副本「刽子手」，2026-12-05 用户拍板）：
// 单位气血首次降到 MaxHP*TransformHPRatio 及以下时，在它本次出手的动作组里
// 追加一条 80「变身」换外形，并置 Transformed=true（成就 31031「刽子手在不变身
// 情况下死亡」的判定数据）。只换表现，不改数值。
// 触发条件在**出手时**判定：被控制/被残废跳过出手的回合不会变身。
func (fs *BattleState) maybeTransform(e *FightEnemy, plan *CastPlan) {
	if fs == nil || e == nil || plan == nil || len(plan.Groups) == 0 {
		return
	}
	if e.TransformResID <= 0 || e.Transformed || e.MaxHP <= 0 {
		return
	}
	if float64(e.HP) > float64(e.MaxHP)*e.TransformHPRatio {
		return
	}
	e.Transformed = true
	plan.Groups[0].Shapes = append(plan.Groups[0].Shapes, ShapeRow{Target: e.ID, ResID: e.TransformResID})
	log.Printf("fight: 敌方单位 %d(%s) 变身 res_id=%d（气血 %d/%d）", e.ID, e.Name, e.TransformResID, e.HP, e.MaxHP)
}

// enemyTurn 敌方行动（T4.2 重写 + M5 扩展）：每只活怪独立一条 7…8 消息
// （casterID=怪 eid 各异——修复"敌方只有一人动作"根因）。走 composer 唯一出口
// （设计 §4.5）：敌方 AI 出手本质也是一次施法计划。M5 语义：
//   - 目标改向：怪被嘲讽（FlagTaunted）时强制打 tauntBy 记录的嘲讽者；
//   - 目标池 = 玩家 + 存活灵兽随机（法宝按设计不可被攻击，永不入选；
//     封印/隐身过滤），无候选则怪空过；
//   - 伤害经 emitDamage 咽喉（无敌/同袍/蚩尤之力/苦行/护持/吸血蛊/太上法身/
//     不屈全收口）；防御减半保留。
//
// 英雄被打死：该怪组内由 markDies 补 50,die+82（负伤害/3 受击/血条 0 同组已
// 满足，设计 §3.3），全部参战英雄倒下后余怪不再出手，失败收场判定归 settleTurn。
// 返回实际下发的 CastPlan（测试 oracle 回环用，生产忽略）。
func (svc *FightService) enemyTurn(sess *session, tables *fightpkg.FightTables) []*CastPlan {
	fs := sess.getBattle()
	sent := []*CastPlan{}
	for _, e := range fs.Enemies {
		if e.HP <= 0 {
			continue
		}
		// 保护单位（殿下）不出手：敌方 AI 也不以其为目标（设计方案 §9 A6）。
		if e.Protected {
			continue
		}
		// 器魂（support_only）只挂增益、绝不出手：存活即通过 aura 强化 BOSS，自身
		// 不施放技能也不普攻。原版东海三器魂是柱子——它们若会打人，玩家「先拆还是
		// 先打本体」的判断就失效了。仍可被玩家攻击（拆器魂正是设计里的核心博弈）。
		if e.SupportOnly {
			continue
		}
		// 封印控制（①修复：冰封术/凌梦冰冻的敌人仍可行动）：applyControl 给
		// 被封印目标置 FlagNoAct（cannot_act，Linger 到期由 tickLingers 清），
		// 操作者侧 turnOperators 已按它过滤，敌方行动此前漏查——被 seal 的怪
		// 照常出手。本回合无法行动 = 整条跳过（不出手、不空挥）。
		if fs.Ctx.HasFlag(e.ID, FlagNoAct) {
			continue
		}
		// 假死（设计 §9.3）：假死期间单位 HP=1「无法行动」，只等玩家补刀或回合末
		// 50% 复活。此前重建出 1 点气血的实体后没拦行动，假死怪照常出手，与设计
		// 不符，也把「补刀窗口」变成了白送伤害。
		if m := fs.Ctx.Mech; m != nil && m.has("feign") && e.ID == m.feignID && m.feignPending > 0 {
			continue
		}
		// 残废（玉虚 153050 神机莫测 / 153040 听天由命 / 153100 否极泰来）：
		// desc「无法使用攻击或物理系技能」。玄关职业敌人（有 Skills）进选择器
		// 剔除物理技能，不整条跳过；旧法系敌人（e.SkillID != ""）释放的是法术，
		// 不受残废限制；旧物理敌人整条跳过。
		if len(e.Skills) == 0 && e.SkillID == "" && fs.Ctx.HasState(e.ID, "残废") {
			continue
		}
		// 蓄力释放（设计 §4.6.2）：上回合已发姿势，本回合未被控制（上面的
		// FlagNoAct 已跳过）且 MP 足够时释放完整效果。扣蓝/CD 在释放时结算，
		// 组末追加 51,self,xuli 清姿势；MP 不足/无目标/组流失败则取消蓄力回落。
		if e.ChargingSkill != "" {
			released := false
			if sk := fs.enemySkillByID(e, e.ChargingSkill); sk != nil && e.MP >= sk.MPNeed {
				if target, ok := svc.XuanGuan().enemySkillTarget(fs, e, *sk); ok {
					if plan := svc.buildEnemySpellPlan(fs, e, target, *sk); plan != nil {
						plan.Groups[0].Addons = append(plan.Groups[0].Addons,
							AddonRow{Target: e.ID, Key: chargeStateKey, Clear: true})
						plan.Release = true
						fs.maybeTransform(e, plan)
						if svc.castPlan(sess, plan, tables) {
							sent = append(sent, plan)
							if sk.MPNeed > 0 {
								e.MP -= sk.MPNeed
								if e.MP < 0 {
									e.MP = 0
								}
							}
							fs.setEnemySkillCD(e.ID, sk.ID, sk.CD)
							e.ChargingSkill = ""
							released = true
							if fs.allHeroesDead() {
								break
							}
							continue
						}
					}
				}
			}
			if !released {
				e.ChargingSkill = "" // 释放条件不满足：取消蓄力，本回合改用普攻
			}
		}
		// 模仿（设计 §8.2 mimic）：复制玩家上回合用过的有害技能。
		if m := fs.Ctx.Mech; m != nil && m.has("mimic") {
			if plan := svc.XuanGuan().mimicCastPlan(fs, e); plan != nil {
				fs.maybeTransform(e, plan)
				if svc.castPlan(sess, plan, tables) {
					sent = append(sent, plan)
					m.mimicCD = int(m.param("mimic", "cd", 2))
					m.mimicReady = ""
					if fs.allHeroesDead() {
						break
					}
					continue
				}
			}
		}
		// 玄关职业敌人：先选技能，再按技能组目标选目标（设计 §4.3）——敌对技能
		// 打玩家/灵兽（嘲讽优先），友方技能选残血友军，self/全体不需要玩家目标。
		// 无可用技能或施放失败回落普攻。
		if len(e.Skills) > 0 {
			sk := svc.XuanGuan().chooseEnemySkill(fs, e)
			if sk != nil {
				if target, ok := svc.XuanGuan().enemySkillTarget(fs, e, *sk); ok {
					// 蓄力起手（设计 §4.6.2）：本回合只发姿势组，不执行效果、
					// 不扣蓝、不登记 CD，记录到 ChargingSkill 等下一回合释放。
					if sk.Xuli > 0 {
						f, o := int32(1), fightSelfOrder
						if pf, po, ok2 := fs.Ctx.PositionOf(target); ok2 {
							f, o = pf, po
						}
						pose := chargePosePlan(FightCmd{OpID: e.ID, SkillID: sk.ID, Force: f, Order: o})
						if svc.castPlan(sess, &pose, tables) {
							sent = append(sent, &pose)
							e.ChargingSkill = sk.ID
							continue
						}
					}
					if plan := svc.buildEnemySpellPlan(fs, e, target, *sk); plan != nil {
						fs.maybeTransform(e, plan)
						if svc.castPlan(sess, plan, tables) {
							sent = append(sent, plan)
							if sk.MPNeed > 0 {
								e.MP -= sk.MPNeed
								if e.MP < 0 {
									e.MP = 0
								}
							}
							fs.setEnemySkillCD(e.ID, sk.ID, sk.CD)
							if fs.allHeroesDead() {
								break
							}
							continue
						}
					}
				}
			}
			// 技能不可用/施放失败：落到下面的普攻路径。
		} else if e.SkillID != "" {
			// 旧法系敌人（用户 2026-12-03：普通遇敌 2 个会释放法术）：13 放法 +
			// 技能表 effect_defs 效果，与玩家施法共用 composer/效果引擎（可触发
			// 木强则折→迟缓、清谈停止、反噬叠层等法术响应钩子）。
			target := svc.enemyPickTarget(fs, e.ID)
			if target == 0 {
				continue
			}
			if plan := svc.buildEnemySpellPlan(fs, e, target, EnemySkill{ID: e.SkillID}); plan != nil {
				fs.maybeTransform(e, plan)
				if svc.castPlan(sess, plan, tables) {
					sent = append(sent, plan)
				}
			}
			continue
		}
		target := svc.enemyPickTarget(fs, e.ID)
		if target == 0 {
			continue // 玩家被封印且灵兽不可选：怪空过
		}
		// 敌方攻击力叠加状态减益（金刚指 152050/怒雷指 152080 等 taunt 的
		// iAttack 降值写在 activeState.Attrs，旧实现直接用常量 fightEnemyATK，
		// 导致「降攻」只显示在状态行、实战伤害不变——用户 2026-12-03 实证）。
		atk := int64(fightEnemyATK)
		if e.Attack > 0 {
			atk = int64(e.Attack) // 玄关敌人属性快照；零值回退旧常量
		}
		if mods := fs.Ctx.StateAttrMods(e.ID); mods != nil {
			atk += mods["iAttack"]
		}
		if atk < 0 {
			atk = 0
		}
		dmg := int64(float64(atk) * (enemyDmgMin + (enemyDmgMax-enemyDmgMin)*rand.Float64()))
		// 防御免伤按「本怪实际打到的目标」判定（S2-31）：A 防御只减 A 承受的伤害，
		// 不因队长/他人处于防御而连带减别人。法系分支在上面已另行处理。
		if fs.Ctx.HasFlag(target, FlagDefending) {
			dmg /= 2
		}
		// M5：伤害走咽喉（含护持转移/吸收池/不屈免死）
		g := &ActionGroup{}
		env := &EffectEnv{Caster: e.ID, SkillID: enemyAttackSkillID}
		eng := &engine{ctx: fs.Ctx, g: g, env: env}
		eng.emitDamage(target, dmg, true)
		if len(g.Rows) == 0 {
			// 全免（蚩尤之力/同袍盾吸完/无敌）：**仍要出手**。
			// 旧实现此处直接 continue，真机表现为「施放蚩尤之力后对面集体不攻击」
			// （2026-12-03 用户反馈，录像 12-50-09 回合 4/5 敌方无动作组实证）。
			// 全吸收时伤害为 0、不产 4 行，但客户端播敌方出手（7/8/11/12/13）
			// 需要非空动作组：补一条血条百分比（值不变，吸收表现由状态图标承担）。
			if hp, maxHP, ok := fs.Ctx.HPInfoOf(target); ok && maxHP > 0 {
				g.Percents = appendHPWire(g.Percents, target, hp, battlePct(hp, maxHP))
			}
			if len(g.Percents) == 0 {
				continue // 无可寻址血量（异常防御）
			}
		}
		plan := CastPlan{
			CasterID: e.ID,
			SkillID:  enemyAttackSkillID,
			Force:    1,
			Order:    fightSelfOrder,
			Groups:   []ActionGroup{*g},
		}
		fs.maybeTransform(e, &plan)
		if svc.castPlan(sess, &plan, tables) {
			sent = append(sent, &plan)
		}
		if fs.allHeroesDead() {
			break // 全部参战英雄都已倒下，失败收场，余怪不再出手
		}
	}
	return sent
}

// fightFids 战斗内全部单位 id（稳定排序；回合钩子遍历用）。
func fightFids(ctx *TurnCtx) []int32 {
	ids := make([]int32, 0, len(ctx.positions))
	for id := range ctx.positions {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

type roundStackTrigger struct {
	fid    int32
	ps     map[string]any
	force  int32
	order  int32
	rounds int32
}

// collectRoundStateStacks 回合末状态自叠快照（必须在 tickLingers 前调用，
// 保留「本回合仍存活、本回合末到期」的状态触发机会）。
func collectRoundStateStacks(fs *BattleState) []roundStackTrigger {
	if fs == nil || fs.Finishing || fs.Ctx == nil {
		return nil
	}
	var out []roundStackTrigger
	for _, fid := range fightFids(fs.Ctx) {
		for _, st := range fs.Ctx.StatesOf(fid) {
			ps := mapOf(st.Params["per_round_stack"])
			if ps == nil {
				continue
			}
			state, _ := effString(ps, "state")
			if state == "" {
				continue
			}
			force, order := int32(1), fightSelfOrder
			if p, ok := fs.Ctx.positions[fid]; ok {
				force, order = p.force, p.order
			}
			out = append(out, roundStackTrigger{fid: fid, ps: ps, force: force, order: order,
				rounds: st.Turns})
		}
	}
	return out
}

// settleRoundStateStacks 回合末状态自叠独立入口（测试与旧调用方兼容）：
// 先收集再过回合末结算，口径与 settleTurn 一致。
func (svc *FightService) settleRoundStateStacks(sess *session, tables *fightpkg.FightTables) {
	fs := sess.getBattle()
	pending := collectRoundStateStacks(fs)
	svc.applyRoundStateStacks(sess, tables, pending)
}

// applyRoundStateStacks 落地 per_round_stack 自叠：每回合给持有者叠目标
// 状态（stack_on_recast + max_layers 封顶 + turns 刷新）。独立 tick 壳计划
// 下发（无 11/12/13，与 dot 结算同帧形态）。
// 数据契约：state.Params["per_round_stack"] = {state, add, max, turns}。
func (svc *FightService) applyRoundStateStacks(sess *session, tables *fightpkg.FightTables, pending []roundStackTrigger) {
	fs := sess.getBattle()
	if fs == nil || fs.Finishing || fs.Ctx == nil || len(pending) == 0 {
		return
	}
	g := &ActionGroup{}
	firstFid := int32(0)
	for _, trig := range pending {
		fid := trig.fid
		ps := trig.ps
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
			continue
		}
		state, _ := effString(ps, "state")
		if state == "" {
			continue
		}
		add, _ := effInt(ps, "add")
		if add <= 0 {
			add = 1
		}
		turns, _ := effInt(ps, "turns")
		if turns <= 0 {
			turns = 1
		}
		force, order := trig.force, trig.order
		env := &EffectEnv{Caster: fid, SkillID: "161080", Scope: map[string]uint64{},
			CmdForce: force, CmdOrder: order,
			GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
		for i := int32(0); i < add; i++ {
			params := map[string]any{
				"state": state, "turns": float64(turns), "stack_on_recast": true,
				"target": map[string]any{"side": "self", "selector": "single"},
			}
			maxL, hasMax := effInt(ps, "max_layers")
			if !hasMax {
				maxL, hasMax = effInt(ps, "max")
			}
			if hasMax && maxL > 0 {
				params["max_layers"] = float64(maxL)
			}
			if err := runEffectDefs(fs.Ctx, g, []Effect{{Type: "buff", Params: params}}, env); err != nil {
				log.Printf("fight: 每回合状态叠层失败 fid=%d state=%s: %v", fid, state, err)
				break
			}
		}
		if firstFid == 0 {
			firstFid = fid
		}
	}
	if firstFid == 0 || (len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0) {
		return
	}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[firstFid]; ok {
		force, order = p.force, p.order
	}
	plan := CastPlan{CasterID: firstFid, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	svc.castPlan(sess, &plan, tables)
}

// fireStateCastHooks 状态持有者施法钩子（八景宫 162010 反噬「反噬状态下的
// 目标每次施放技能都会叠加一层」/ 162040 木强则折「每次使用法术增加一层迟缓
// 并刷新」）：cast 触发只对「施法者已学被动」生效，挂在敌方身上的状态覆盖
// 不到，故在 castPlan 发射后按状态 Params.on_cast_stack 给持有者自身叠层。
// 数据契约：state.Params["on_cast_stack"] = {state, add, turns, max_layers,
// kind:dot|buff, element, spell_only}。
func (svc *FightService) fireStateCastHooks(sess *session, tables *fightpkg.FightTables, caster int32, skillID string) {
	fs := sess.getBattle()
	if fs == nil || fs.Finishing || fs.Ctx == nil || fs.Ctx.TriggerDepth > 2 {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return
	}
	physical := skillIsPhysical(data, skillID)
	g := &ActionGroup{}
	force, order := int32(1), fightSelfOrder
	if p, ok := fs.Ctx.positions[caster]; ok {
		force, order = p.force, p.order
	}
	anyHit := false
	for _, st := range fs.Ctx.StatesOf(caster) {
		ps := mapOf(st.Params["on_cast_stack"])
		if ps == nil {
			continue
		}
		if effBool(ps, "spell_only") && physical {
			continue // 「每次使用法术」：物理技能不触发
		}
		state, _ := effString(ps, "state")
		if state == "" {
			continue
		}
		kind, _ := effString(ps, "kind")
		if kind != "dot" {
			kind = "buff"
		}
		add, _ := effInt(ps, "add")
		if add <= 0 {
			add = 1
		}
		turns, _ := effInt(ps, "turns")
		if turns <= 0 {
			turns = 1
		}
		for i := int32(0); i < add; i++ {
			params := map[string]any{
				"state": state, "turns": float64(turns),
				"target": map[string]any{"side": "self", "selector": "single"},
			}
			if kind == "buff" {
				params["stack_on_recast"] = true
			}
			if maxL, _ := effInt(ps, "max_layers"); maxL > 0 {
				params["max_layers"] = float64(maxL)
			}
			if el, _ := effString(ps, "element"); el != "" {
				params["element"] = el
			}
			env := &EffectEnv{Caster: caster, SkillID: skillID, Scope: map[string]uint64{},
				CmdForce: force, CmdOrder: order,
				GroupSpec: &targetSpec{FixedSet: true, Fixed: caster}, NoTrigger: true}
			if err := runEffectDefs(fs.Ctx, g, []Effect{{Type: kind, Params: params}}, env); err != nil {
				log.Printf("fight: 状态施法叠层失败 caster=%d state=%s: %v", caster, state, err)
				break
			}
		}
		// 迟缓：「使目标施法延时增加，增加数为迟缓叠加层数」——与招差术
		// delay_charge 同源（releasePendingCharges 消费延时计数）。
		if state == "迟缓" {
			fs.Ctx.AddChargeDelay(caster, add)
		}
		anyHit = true
	}
	if !anyHit || (len(g.Rows) == 0 && len(g.Addons) == 0 && len(g.Percents) == 0) {
		return
	}
	plan := CastPlan{CasterID: caster, SkillID: tickShellSkillID, Force: force, Order: order,
		Groups: []ActionGroup{*g}, Tick: true}
	svc.castPlan(sess, &plan, tables)
}
