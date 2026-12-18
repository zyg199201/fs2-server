package fs2server

// fightturn_spawn.go —— 分裂/孵蛋/篝火净化/阶段生成（由 fightturn.go 拆分，仅文件组织调整，语义不变）。

import (
	fightpkg "fs2server/internal/fight"
	"log"
	"math"
	"time"
)

// spawnSplits 处理死亡分裂（杀劫副本「大宝→小宝→小小宝」，官方 2011-05 玩法
// 口径 + 用户 2026-12-05 补充爆炸机制）：本次死亡的单位带 SplitInto 时——
// ① 爆炸：对全体参战玩家各扣 MaxHP*SplitBoomRatio（原服 10%，治疗职业必须有，
//
//	否则连环爆炸会全灭——这正是原服副本需要治疗的设计意图）；
//
// ② 分裂单位经 40「即时添加战士」入场（客户端 cur_action.add_fighter_list）。
//
// 独立一条 tick 壳计划下发（无施法动作；含中文名，castPlan 按 UTF-8 选择下发，
// 见 castPlan 内 planNeedsUTF8）。爆炸打死的玩家由 markDies 自动追加死亡行。
// 分裂单位不再二次分裂（spec 不带 SplitInto）。tables 沿用外层 castPlan 的
// 战斗资源表（composer 白名单校验需要，传 nil 会被拒）。
func (svc *FightService) spawnSplits(sess *session, tables *fightpkg.FightTables, died []int32) {
	fs := sess.getBattle()
	if fs == nil || sess == nil || len(died) == 0 {
		return
	}
	rows := []FighterRow{}
	boomGroup := ActionGroup{}
	newEnemies := []*FightEnemy{}
	caster := int32(0)
	// 未解无敌解除（玲珑塔「遁龙桩锁着木吒」）：桩倒下的这一刻，以它为解除条件的
	// 单位立刻摘掉「无敌」。必须放在下面的 early-continue 之前——桩本身不分裂、
	// 不爆炸时也不能漏掉解封，否则木吒永远打不动。
	for _, fid := range died {
		dead := fs.enemyByID(fid)
		if dead == nil {
			continue
		}
		for _, other := range fs.Enemies {
			if other == nil || other.HP <= 0 || other.InvincibleWhile == "" {
				continue
			}
			if other.InvincibleWhile != dead.Name {
				continue
			}
			fs.Ctx.RemoveState(other.ID, "无敌")
			other.InvincibleWhile = ""
		}
	}
	for _, fid := range died {
		en := fs.enemyByID(fid)
		if en == nil {
			continue
		}
		// 死亡刷怪（玲珑塔「桩碎刷宝剑」）：先刷怪，再走爆炸/分裂。刷出来的单位是
		// 完整编成（攻击/防御/技能一次带全），不是只有血量的分裂碎片。
		if len(en.LinkSpawn) > 0 {
			for _, spec := range en.LinkSpawn {
				id := fs.nextSplitID()
				mp := spec.HP / 2
				rows = append(rows, FighterRow{
					FighterID: id, Name: spec.Name, Force: 2, Order: spec.Order, ShapeID: spec.Shape,
				})
				ne := &FightEnemy{
					ID: id, Name: spec.Name, Shape: spec.Shape, HP: spec.HP, MaxHP: spec.HP,
					MP: mp, MaxMP: mp, Order: spec.Order, SkillID: spec.Skill,
					Attack: spec.Atk, Defence: spec.Def, SpeedOverride: spec.Speed,
					Grade: spec.Grade, Bubble: spec.Bubble, DeathBubble: spec.DeathBubble,
				}
				if len(spec.Skills) > 0 {
					applyEnemySkills(ne, spec.Skills, false, len(fs.Enemies)+len(newEnemies))
				}
				newEnemies = append(newEnemies, ne)
				if caster == 0 {
					caster = id
				}
			}
			en.LinkSpawn = nil
		}
		// 只爆炸不分裂（小小宝）也要走一遍：SplitInto 为空但 SplitBoomRatio>0。
		if len(en.SplitInto) == 0 && en.SplitBoomRatio <= 0 {
			continue
		}
		if en.SplitBoomRatio > 0 {
			// 全体型 AOE 伤害：每个我方单位（英雄 + 出战灵兽）各扣自身最大气血的
			// SplitBoomRatio。必须走 emitDamage 咽喉——同袍/蚩尤之力/长生散的吸收池
			// 才能抵挡（用户口径：当成全体 AOE 伤害），iHpPercent 也会自动补齐，
			// 客户端血条按真实比例下降。旧实现直接写 EffectRow：漏掉灵兽、绕过护盾，
			// 且没有 iHpPercent，真机只掉了 1%（2026-12-05）。
			eng := &engine{ctx: fs.Ctx, g: &boomGroup, env: &EffectEnv{}}
			for _, pfid := range fs.Participants {
				p := fs.playerOfFID(pfid)
				if p == nil {
					continue
				}
				targets := make([]int32, 0, 1+len(p.SummonFIDs))
				targets = append(targets, p.HeroFID)
				targets = append(targets, p.SummonFIDs...)
				for _, t := range targets {
					hp, maxHP, ok := fs.Ctx.HPInfoOf(t)
					if !ok || hp <= 0 || maxHP <= 0 {
						continue
					}
					dmg := int64(math.Round(float64(maxHP) * en.SplitBoomRatio))
					if dmg <= 0 {
						continue
					}
					eng.emitDamage(t, dmg, false)
				}
			}
		}
		for _, spec := range en.SplitInto {
			id := fs.nextSplitID()
			mp := spec.HP / 2
			rows = append(rows, FighterRow{
				FighterID: id, Name: spec.Name, Force: 2, Order: spec.Order, ShapeID: spec.Shape,
			})
			// 分裂单位继承自身的爆炸/再分裂配置（小宝死 → 2 小小宝，且爆炸 10%）。
			newEnemies = append(newEnemies, &FightEnemy{
				ID: id, Name: spec.Name, Shape: spec.Shape, HP: spec.HP, MaxHP: spec.HP,
				MP: mp, MaxMP: mp, Order: spec.Order, SkillID: spec.SkillID,
				SplitBoomRatio: spec.SplitBoomRatio, SplitInto: spec.Split,
			})
			if caster == 0 {
				caster = id
			}
		}
		// 旧单位的分裂配置清掉：分裂只在死亡瞬间发生一次。
		en.SplitInto, en.SplitBoomRatio = nil, 0
	}
	if len(rows) == 0 && len(boomGroup.Rows) == 0 {
		return
	}
	// 先落库再下发：客户端收到 40 时服务端状态已就绪（目标解析/受击/AI 全通）。
	for _, ne := range newEnemies {
		fs.Enemies = append(fs.Enemies, ne)
		fs.Ctx.RegisterAt(ne.ID, UnitEnemy, 2, ne.Order)
	}
	// 血条/蓝条：40「即时添加战士」只建单位不设属性，客户端 fighter 的 iHpMax
	// 为空 → 头顶不显示血条（真机 2026-12-05）。builder 的 15 属性帧排在 40 之前，
	// 所以放到第二个动作组：客户端先建出单位，再刷 iHpMax/iHp/iHpPercent。
	attrs := make([]PercentRow, 0, len(newEnemies)*6)
	for _, ne := range newEnemies {
		attrs = append(attrs,
			PercentRow{Target: ne.ID, Prop: "iHpMax", Value: ne.MaxHP},
			PercentRow{Target: ne.ID, Prop: "iHp", Value: ne.HP},
			PercentRow{Target: ne.ID, Prop: "iHpPercent", Value: 100},
			PercentRow{Target: ne.ID, Prop: "iMpMax", Value: ne.MaxMP},
			PercentRow{Target: ne.ID, Prop: "iMp", Value: ne.MP},
			PercentRow{Target: ne.ID, Prop: "iMpPercent", Value: 100},
		)
	}
	groups := []ActionGroup{{Rows: boomGroup.Rows, Percents: boomGroup.Percents, AddFighters: rows}}
	if len(attrs) > 0 {
		groups = append(groups, ActionGroup{Percents: attrs})
	}
	plan := &CastPlan{Tick: true, CasterID: caster, SkillID: tickShellSkillID,
		Groups: groups}
	if svc.castPlan(sess, plan, tables) {
		names := ""
		for _, ne := range newEnemies {
			if names != "" {
				names += ","
			}
			names += ne.Name
		}
		log.Printf("fight: 分裂入场 %s（爆炸伤害 %d 行）", names, len(boomGroup.Rows))
	}
}

// shouldBonfirePurge 判断本回合该不该结算火堆解封，并把「本回合已消费」记下来。
//
// 判定分两层：① 本回合得有伤害落到 object 上（ObjectHit 由伤害咽喉置位）；
// ② 同一回合只能解一次（BonfireTurn 存上次生效的回合号）。两层都过才置
// BonfireTurn——所以「第一刀解封、第二刀不再回血」是结构上保证的，不靠调用方记得。
func (fs *BattleState) shouldBonfirePurge() bool {
	if fs == nil || fs.Ctx == nil || !fs.Ctx.ObjectHit {
		return false
	}
	fs.Ctx.ObjectHit = false
	turn := fs.Turn.Load()
	if fs.BonfireTurn == turn {
		return false
	}
	fs.BonfireTurn = turn
	return true
}

// hatchEggs 定时孵化（冰冻岐山蛛卵）。
//
//	① 触发：回合号是 hatch_turns 的整数倍（第 3/6/9… 回合末），且该卵还没孵过
//	   ——Hatched 按卵记回合号，同一只卵只生一次；
//	② 产出：按 hatch_units 逐只发 40「即时添加战士」入场，顺序即数据顺序；
//	③ 上限：hatch_limit >0 时按产出单位名统计场上存活数，满额就跳过这只卵
//	   （不死心眼地把屏铺满——玩家会看不清该打谁）；
//	④ 退场：卵自己发 83「逃跑」并从战斗里摘掉，否则它永远是「必须击杀」，
//	   战斗收不掉。
func (svc *FightService) hatchEggs(sess *session, tables *fightpkg.FightTables) {
	if sess == nil {
		return
	}
	fs := sess.getBattle()
	if fs == nil || fs.Ctx == nil || len(fs.Enemies) == 0 {
		return
	}
	turn := fs.Turn.Load()
	if turn <= 0 {
		return
	}
	rows := []FighterRow{}
	attrs := []PercentRow{}
	escaped := []int32{}
	newEnemies := []*FightEnemy{}
	bubbles := []bubbleItem{}
	caster := int32(0)
	for _, egg := range fs.Enemies {
		if egg == nil || egg.HP <= 0 || egg.HatchTurns <= 0 || len(egg.HatchUnits) == 0 {
			continue
		}
		if turn%egg.HatchTurns != 0 {
			continue
		}
		if fs.Hatched == nil {
			fs.Hatched = map[int32]int32{}
		}
		if _, done := fs.Hatched[egg.ID]; done {
			continue
		}
		// 产出上限：按第一个产出单位的名字统计（同一只卵的产出是同名小怪）。
		room := len(egg.HatchUnits)
		if egg.HatchLimit > 0 {
			name := egg.HatchUnits[0].Name
			alive := 0
			for _, e := range fs.Enemies {
				if e != nil && e.HP > 0 && e.Name == name {
					alive++
				}
			}
			for _, e := range newEnemies {
				if e.Name == name {
					alive++
				}
			}
			room = int(egg.HatchLimit) - alive
		}
		if room <= 0 {
			// 场上已经满额：这一轮不生，但也不算「孵过」——下一轮还有机会。
			continue
		}
		if room > len(egg.HatchUnits) {
			room = len(egg.HatchUnits)
		}
		fs.Hatched[egg.ID] = turn
		for _, spec := range egg.HatchUnits[:room] {
			id := fs.nextSplitID()
			mp := spec.HP / 2
			rows = append(rows, FighterRow{
				FighterID: id, Name: spec.Name, Force: 2, Order: spec.Order, ShapeID: spec.Shape,
			})
			newEnemies = append(newEnemies, &FightEnemy{
				ID: id, Name: spec.Name, Shape: spec.Shape, HP: spec.HP, MaxHP: spec.HP,
				MP: mp, MaxMP: mp, Order: spec.Order, SkillID: spec.Skill,
			})
			if caster == 0 {
				caster = id
			}
		}
		// 卵退场：83 逃跑 + 从必须击杀里摘掉。
		egg.HP = 0
		egg.HatchTurns = 0
		escaped = append(escaped, egg.ID)
		if egg.HatchBubble != "" {
			bubbles = append(bubbles, bubbleItem{ID: egg.ID, Text: egg.HatchBubble})
		}
		log.Printf("fight: 蛛卵孵化 turn=%d egg=%d 产出=%d", turn, egg.ID, room)
	}
	if len(rows) == 0 {
		return
	}
	// 先落库再下发：客户端收到 40 时服务端状态已就绪（与 spawnSplits 同口径）。
	for _, ne := range newEnemies {
		fs.Enemies = append(fs.Enemies, ne)
		fs.Ctx.RegisterAt(ne.ID, UnitEnemy, 2, ne.Order)
	}
	for _, ne := range newEnemies {
		attrs = append(attrs,
			PercentRow{Target: ne.ID, Prop: "iHpMax", Value: ne.MaxHP},
			PercentRow{Target: ne.ID, Prop: "iHp", Value: ne.HP},
			PercentRow{Target: ne.ID, Prop: "iHpPercent", Value: 100},
			PercentRow{Target: ne.ID, Prop: "iMpMax", Value: ne.MaxMP},
			PercentRow{Target: ne.ID, Prop: "iMp", Value: ne.MP},
			PercentRow{Target: ne.ID, Prop: "iMpPercent", Value: 100},
		)
	}
	if caster == 0 {
		caster = newEnemies[0].ID
	}
	plan := &CastPlan{Tick: true, CasterID: caster, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{AddFighters: rows, Escapes: escaped}, {Percents: attrs}}}
	svc.castPlan(sess, plan, tables)
	if len(bubbles) > 0 {
		svc.sendBubbles(fs, bubbles)
	}
}

// applyBonfirePurge 攻击火堆的解封结算（冰冻岐山营前火堆）：
//
//	① 清掉全队（英雄 + 出战灵兽）身上的 cannot_act 类状态——冰封术把玩家封成
//	   「不能动也不能被选中」，只清状态不重算 flags 会让人永久卡在不可操作；
//	② 按火堆自身 max_hp 的 purge_heal_ratio（默认 6%）全队回血，走 emitHeal
//	   咽喉，护盾/减疗照常生效；
//	③ 火堆自己喊一句（389），让玩家看到「打火堆」这个动作有反馈。
//
// 只由 settleTurn 在「本回合确实打到火堆」时调用，每回合至多一次。
func (svc *FightService) applyBonfirePurge(sess *session, fs *BattleState, tables *fightpkg.FightTables) {
	if fs == nil || fs.Ctx == nil || len(fs.Participants) == 0 {
		return
	}
	var fire *FightEnemy
	for _, e := range fs.Enemies {
		if e != nil && e.Object && e.PurgeOnHit && e.HP > 0 {
			fire = e
			break
		}
	}
	if fire == nil {
		return
	}
	ratio := fire.PurgeHealRatio
	if ratio <= 0 {
		ratio = 0.06
	}
	heal := int64(math.Round(float64(fire.MaxHP) * ratio))
	group := ActionGroup{}
	eng := &engine{ctx: fs.Ctx, g: &group, env: &EffectEnv{}}
	unsealed := 0
	for _, fid := range fs.Participants {
		targets := []int32{fid}
		if p := fs.playerOfFID(fid); p != nil {
			targets = append(targets, p.SummonFIDs...)
		}
		for _, t := range targets {
			// ① 清封印：只清带 cannot_act trait 的负面状态，毒箭类 dot 不动
			// （与 applyPurge only_trait="cannot_act" 同口径）。
			for _, st := range append([]*activeState{}, fs.Ctx.StatesOf(t)...) {
				if !st.Negative || !st.hasTrait("cannot_act") {
					continue
				}
				if fs.Ctx.RemoveState(t, st.Key) {
					unsealed++
				}
			}
			// 状态删完必须按「剩余状态 × 原语」重算标记，否则 FlagNoAct 残留，
			// 玩家这一回合仍然出不了手（冰封卡死的真凶）。
			fs.Ctx.RecomputeFlags(t)
			// ② 回血：满血跳过（emitHeal 会自己钳上限，这里省一帧空行）。
			if hp, maxHP, ok := fs.Ctx.HPInfoOf(t); ok && maxHP > 0 && hp > 0 && hp < maxHP && heal > 0 {
				eng.emitHeal(t, heal, false)
			}
		}
	}
	if len(group.Rows) > 0 {
		plan := &CastPlan{Tick: true, CasterID: fire.ID, SkillID: tickShellSkillID,
			Groups: []ActionGroup{group}}
		svc.castPlan(sess, plan, tables)
	}
	if fire.PurgeBubble != "" {
		svc.sendBubbles(fs, []bubbleItem{{ID: fire.ID, Text: fire.PurgeBubble}})
	}
	log.Printf("fight: 攻击火堆解封 turn=%d 清除封印 %d 处，回血 %d", fs.Turn.Load(), unsealed, heal)
}

// spawnPhases 按 BOSS 血量阈值推进战斗阶段：补入新单位、套用变身、启用哪吒助战。
// 数据来自 FightPhaseSpec（已由 shajie_bridge 按难度解析好单位模板）。
// 只在阶段未触发且主怪仍存活时执行；客户端用 40 即时添加战士 + 15 属性帧展示。
func (svc *FightService) spawnPhases(sess *session, tables *fightpkg.FightTables) {
	if sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	if fs == nil || !fs.Active || len(fs.Phases) == 0 {
		return
	}
	boss := (*FightEnemy)(nil)
	for _, e := range fs.Enemies {
		if e != nil && e.IsBoss && e.HP > 0 {
			boss = e
			break
		}
	}
	if boss == nil {
		return
	}
	for i, ph := range fs.Phases {
		if i < len(fs.PhaseDone) && fs.PhaseDone[i] {
			continue
		}
		if ph.HPRatio <= 0 || float64(boss.HP) > float64(boss.MaxHP)*ph.HPRatio {
			continue
		}
		if i < len(fs.PhaseDone) {
			fs.PhaseDone[i] = true
		}
		if ph.TransformResID > 0 {
			boss.TransformResID = ph.TransformResID
			boss.TransformHPRatio = ph.TransformHPRatio
		}
		// 阶段切技能组：敖丙 P2 换横扫+无为、P3 换凌梦。放在 spawn 之前，新单位
		// 入场时 BOSS 已经是新打法，玩家看到的是「同一回合内画风突变」。
		if len(ph.Skills) > 0 {
			applyEnemySkills(boss, ph.Skills, true, int(i))
		}
		if ph.AllyDamage > 0 {
			fs.AllyDamage = ph.AllyDamage
		}
		rows := make([]FighterRow, 0, len(ph.Units))
		spawned := make([]int32, 0, len(ph.Units))
		attrs := make([]PercentRow, 0, len(ph.Units)*6)
		for _, tmpl := range ph.Units {
			if tmpl == nil {
				continue
			}
			id := fs.nextSplitID()
			ne := *tmpl
			ne.ID = id
			mp := ne.HP / 2
			ne.MaxHP = ne.HP
			ne.MP, ne.MaxMP = mp, mp
			fs.Enemies = append(fs.Enemies, &ne)
			spawned = append(spawned, id)
			fs.Ctx.RegisterAt(id, UnitEnemy, 2, ne.Order)
			rows = append(rows, FighterRow{
				FighterID: id, Name: ne.Name, Force: 2, Order: ne.Order, ShapeID: ne.Shape,
			})
			attrs = append(attrs,
				PercentRow{Target: id, Prop: "iHpMax", Value: ne.MaxHP},
				PercentRow{Target: id, Prop: "iHp", Value: ne.HP},
				PercentRow{Target: id, Prop: "iHpPercent", Value: 100},
				PercentRow{Target: id, Prop: "iMpMax", Value: ne.MaxMP},
				PercentRow{Target: id, Prop: "iMp", Value: ne.MP},
				PercentRow{Target: id, Prop: "iMpPercent", Value: 100},
			)
		}
		if len(rows) == 0 {
			// 纯变身/纯助战阶段（敖丙 40%「三太子本相——现！」没有新单位入场）：
			// 没有 40 包可发，但台词必须喊——否则玩家只看到外形突变、没有任何解释。
			svc.firePhaseBubble(fs, i, ph)
			continue
		}
		groups := []ActionGroup{{AddFighters: rows}}
		if len(attrs) > 0 {
			groups = append(groups, ActionGroup{Percents: attrs})
		}
		plan := &CastPlan{Tick: true, CasterID: boss.ID, SkillID: tickShellSkillID, Groups: groups}
		svc.castPlan(sess, plan, tables)
		// 增援登场喊话（设计 §13.2）：青龙/绿龙/白龙各自揭一句（「毒染碧波，碰者
		// 皆腐！」）。放在 castPlan 之后，实体已经进场，台词才落得上头。
		svc.fireSpawnBubbles(fs, spawned)
		// 阶段喊话（设计 §13.2）：BOSS 本人在头顶揭一句（「龙鳞已开！刀来——三将
		// 出阵！」「三太子本相——现！」）。放在 castPlan 之后，保证增援先落地，
		// 玩家看到新单位的同时听到解释，而不是「莫名其妙多出几个人」。
		svc.firePhaseBubble(fs, i, ph)
		log.Printf("fight: 阶段 %d 触发（BOSS HP=%d/%d），补入 %d 个单位", i+1, boss.HP, boss.MaxHP, len(rows))
	}
}

// settleTurn 回合结算（T4.2 内核，设计 §3.3/§4.5）：//
//
//	① 入口再查 Finishing：超时定时器与收场的竞态窗口收口（T4.1 遗留①，
//	   窗口良性——见 armTurnFightTimer 回调注释），已收场直接退出；
//	② 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4，与 defenseHandler
//	   同语义：置 FlagDefending，enemyTurn 读到后伤害减半）；
//	③ 操作者侧：按 66 列表顺序，每条缓存指令走 handler 注册表 Resolve →
//	   castPlan（composer 组流发包 + 落库），一条 CastPlan 一条 7…8；
//	④ 敌方全灭 → 胜利收场；逃跑标记按人处理（S2-33）→ 逃跑者移出战斗，剩余
//	   继续，全员逃走才失败收场（保留 T4.1 检查位置：enemyTurn 之前，规格评审
//	   已判定优于指示）；
//	⑤ 敌方行动（enemyTurn）→ 玩家死亡 → 失败收场；
//	⑥ 防御标志收尾清除 → 17（等待指令结束，关 16,60 窗口）→ 20（整回合唯一
//	   一次，T4.1 遗留④决策：20 由 settleTurn 统一发送，composer 各条 7…8 均
//	   不带，Build/CheckSeq 失败不再造成 20 缺失）→ CD 表递减 + 42 技能CD 包
//	   （42 在 20 之后，设计 §4.5；Python 基线同款，否则客户端 cmd_bout_end
//	   会把刚设的值又减 1）→ 18/19/16 → 下一回合队列。
func (svc *FightService) settleTurn(fs *BattleState, sess *session, ops []int32, cmds map[int32]FightCmd) {
	if fs == nil || fs.Finishing {
		return // 收场竞态收口（T4.1 遗留①）：取走队列后战斗可能已收场
	}
	// S2-26 补口（真机 2026-12-05 12:26 崩服实证）：fs 由 maybeSettleTurn 直接传入，
	// 不再从 sess.battle 反取——定时器路径在「校验通过后战斗被并发收场」的竞态窗口里
	// 会拿到 sess.battle=nil 的会话，旧代码在入口解引用即崩。
	// 会话若已离场（sess.battle != fs），换仍在本场的会话；没有则跳过结算。
	if sess == nil || sess.getBattle() != fs {
		if next := fs.anySession(); next != nil && next.getBattle() == fs {
			sess = next
		} else {
			log.Printf("fight: turn=%d 结算会话已离场，跳过本回合", fs.Turn.Load())
			return
		}
	}
	// 超时兜底：未交指令的操作者按 defense 处理（设计 §4.4）
	for _, op := range ops {
		if _, got := cmds[op]; !got {
			fs.Ctx.SetFlag(op, FlagDefending)
			log.Printf("fight: 操作者 %d 超时未指令，按 defense 兜底", op)
		}
	}
	// 战斗客户端资源表：composer 白名单校验用（SkillID∈client_skill、
	// AddonID∈fight_status）。加载失败置 nil——castPlan 会逐条拒绝组流并
	// 记日志（回合照常推进，不死锁）；embed 内置表正常环境不会走到。
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		log.Printf("fight: 战斗资源表加载失败，本回合施法流将被跳过: %v", err)
		tables = nil
	}
	// 触发框架（#59）：回合开始的调度型触发——round 每回合、enter 首回合
	// 一次性（入场技保佑/瞩目先于本回合出手生效）。无登记单位时空转。
	svc.fireScheduledTriggers(sess, tables)
	// 操作者侧执行顺序（设计块 B 规则 3）：非蓄力单位速度降序 → 蓄力单位速度
	// 降序；同速保 66 列表原序（稳定排序）。蓄力单位的指令在正常阶段只发姿势组
	// 并把释放计划压进 PendingCharges，真正出手在敌方行动之后（见
	// releasePendingCharges）。
	normalOps, chargeOps := fs.settleTurnOrder(ops, cmds)
	// 收场守卫（2026-12-09）：每个操作者出手前查 fs.Finishing —— 前一个
	// 操作者的 castPlan 可能已把敌方清空并触发 maybeFinishOnWipe→FinishFight
	// （置 Finishing=true）。此时后出手的操作者**不应再出手**：既不该发战斗包
	// （客户端已在播收场帧，再插一条施法动画就是「技能打到空白处」），
	// 也不该再扣蓝/登记 CD（战斗已结束）。
	//
	// 旧实现缺这道闸，靠 FinishFight 里 `fp.St = nil`（fightflow.go 的生命
	// 周期收口）**意外**挡住英雄路径 —— 那是副作用不是战斗语义闸门：
	// 灵兽/法宝路径不依赖 p.St，仍会漏出去。参照 releasePendingCharges
	// 的同款守卫（fightturn.go 内 `if fs.Finishing { return true }`）。
	for _, op := range normalOps {
		if fs.Finishing {
			log.Printf("fight: turn=%d 战斗已收场，跳过后续操作者 %d 的出手", fs.Turn.Load(), op)
			break
		}
		if cmd, got := cmds[op]; got {
			svc.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	for _, op := range chargeOps {
		if fs.Finishing {
			log.Printf("fight: turn=%d 战斗已收场，跳过后续蓄力操作者 %d 的出手", fs.Turn.Load(), op)
			break
		}
		if cmd, got := cmds[op]; got {
			svc.resolveOperatorCmd(sess, cmd, tables)
		}
	}
	// 法宝自动施放（自动释放型法宝，8 个）：玩家/灵兽动作出完之后、敌方行动
	// 之前，保证加盾/回血在敌方出手前生效；法宝不在 66，无等待窗口。
	//
	// 收场守卫（2026-12-09）：战斗已收场时不再自动施放法宝 —— 客户端正在
	// 播收场帧，此时插一条法宝施法包同样是「收场后还在打」。
	if !fs.Finishing {
		svc.Fabao().fabaoAutoCast(sess, tables)
	}
	// 攻击火堆解封（冰冻岐山）：本回合有伤害落到 object 火堆上 → 清全队封印
	// 并按火堆气血比例回血。同一回合只解一次（BonfireTurn 记账），否则多段伤害
	// 会把「6% 回血」叠成一条血河。
	if fs.shouldBonfirePurge() {
		svc.applyBonfirePurge(sess, fs, tables)
	}
	// 蛛卵定时孵化（冰冻岐山）：第 3/6/9… 回合末孵出小蜘蛛，卵自身退场。
	// 放在火堆之后、胜负检查之前——孵出来的蜘蛛必须在本次 checkVictory 里被看到。
	if fs.Ctx != nil && !fs.Finishing {
		svc.hatchEggs(sess, tables)
	}
	// 保护单位死亡 → 判负收场（设计方案 §9 A6；玩家范围技波及殿下时才会发生）
	if fs.protectedDead() {
		svc.FinishFight(fs, sess, false)
		return
	}
	// 敌方全灭检查：服输型主怪（白眼娘/监斩官）不要求击杀——其余敌方全灭后
	// 它 83 逃跑，战斗判胜（官方 2011-05 玩法口径）；无服输型时退化为传统
	// 全灭判胜（保护单位不计入：玩家单体不可选中它们）。
	if svc.checkVictory(sess, fs, tables) {
		return
	}
	// 战斗已收场（上面的操作者出手已触发即时收场）→ 剩余回合流程不再执行。
	// 继续往下走会发 17/20/42/tick 等回合收尾包，客户端在收场帧之后又收到
	// 一整套回合结束序列（表现：战斗结束后又闪一次回合条）。
	if fs.Finishing {
		log.Printf("fight: turn=%d 战斗已收场，跳过回合收尾流程", fs.Turn.Load())
		return
	}
	// 智取守卫（杀劫副本 M003，官方 2011-05 玩法口径 + 2026-12-05 用户拍板）：
	// 全队操作者**主动防御**（超时兜底的被动 defense 不算）连续 AllDefendWin
	// 个回合 → 守卫放行，战斗判胜。任何非全防回合清零计数。
	if fs.AllDefendWin > 0 {
		if allOpsDefended(ops, cmds) {
			fs.AllDefendTurns++
			if fs.AllDefendTurns >= fs.AllDefendWin {
				log.Printf("fight: 全队连续 %d 回合主动防御，守卫放行（智取）", fs.AllDefendTurns)
				svc.FinishFight(fs, sess, true)
				return
			}
		} else {
			fs.AllDefendTurns = 0
		}
	}
	// 逃跑处理（S2-33 按人）：把置了 FlagEscapeRequested 的参战者逐个移出战斗，
	// 其余继续；只剩逃兵/全员逃走才失败收场（真正的回城/存档在 S4-6）。
	if svc.settleEscape(fs, sess) {
		return
	}
	// 队长本人逃跑时 settleEscape→exitPlayerFromFight→leaveFightTo 会清空
	// sess.battle（本回合结算会话正是队长，见 maybeSettleTurn 的 anySession）。
	// 后续 enemyTurn/castPlan/tickLingers 全都解引用 sess.battle，必须换成
	// 仍在本场的会话；否则 nil 解引用崩服（真机 2026-12-04 17:36 实证）。
	if sess == nil || sess.getBattle() != fs {
		if next := fs.anySession(); next != nil && next.getBattle() == fs {
			sess = next
		} else {
			log.Printf("fight: turn=%d 逃跑后无有效结算会话，跳过本回合剩余流程", fs.Turn.Load())
			return
		}
	}
	// 敌方行动：每只活怪独立一条 7…8（设计 §3.3）
	svc.enemyTurn(sess, tables)
	// 玩家死亡 / 保护单位死亡 → 失败收场（50,die+82 已由 markDies 追加进致死怪的组内）
	if fs.allHeroesDead() || fs.protectedDead() {
		svc.FinishFight(fs, sess, false)
		return
	}
	// 蓄力释放（用户 2026-12-03 拍板：保持「蓄力当回合末释放」口径）：
	// 本回合全部动作（含敌方反击）播完后，按蓄力单位速度降序依次打出；
	// 时序在 17/20 之前。
	if svc.releasePendingCharges(sess, tables) {
		return // 释放导致收场（敌方全灭/玩家被尸爆打死），FinishFight 已处理
	}
	// 防御免伤标志回合收尾清除（设计 §3.2"回合收尾清除"，与回合推进同点）：
	// 本回合列表内全员清（含超时兜底置上的）
	for _, op := range ops {
		fs.Ctx.ClearFlag(op, FlagDefending)
	}
	// 17 等待指令结束：关 16,60 等待窗口（客户端 cmd_wait_cmd_end 置我方
	// ready=true），设计 §3.3 收尾序列首位、20 之前
	svc.broadcastBattle(fs, buildFightMsgString("17", false))
	// 同生共死复活（用户口径：回合结束后复活、原位）。
	//
	// 位置：17 之后、20 之前。原先放在 20 之后，真机复现「待机那一回合看不到
	// 敌方实体」——20 是回合桶边界（客户端 bout_end + normal_cmd_end），紧随其
	// 后的 7…8 会被整条归入**下一回合**的演绎队列；而下一回合的 66/6/18/19/16
	// 先到，玩家进入待机态时复活帧还没播到，实体自然看不见。
	// 放在 20 之前，复活与死亡同属本回合，播完即进待机，实体已就位。
	svc.XuanGuan().flushTwinRevives(sess, tables)
	// 20 只在整回合全部动作（含敌方反击）之后发一次（设计 §4.5；哨兵保证
	// 同回合至多一条，见 sendBoutEndOnce）
	svc.sendBoutEndOnce(sess, fs)
	// CD 表递减 + 42 技能CD 包（设计 §4.5：42 在 20 之后；Python 基线同款，
	// 先 20 再发避免客户端 cmd_bout_end(20) 把刚设的值又减 1。42 值取递减后
	// 的 CDLeft，与服务端 CDLeft、客户端显示逐回合同步）
	fs.Ctx.TickCDs()
	// 玄关敌方技能冷却每回合递减（设计 §7.5：回合末全体 −1，最低 0）。
	fs.tickEnemyCDs()
	svc.sendPendingCDs(sess)
	// 节奏缓冲①（对齐基线 _fight_round_tail sleep(0.9)，42 之后 _xk_tick 之前）：
	// 给客户端执行队列时间消化本回合动作与 normal_cmd_end 的回合 +1——客户端
	// 18,N 由协议层立即硬设而 +1 在队列尾部，无缓冲时 18,N 先到、+1 后执行，
	// 显示恒偏 +1（"第一回合直接跳到第三回合"根因，见 BattleState.TickGapDelay）。
	gapTick := fs.TickGapDelay
	if gapTick <= 0 {
		gapTick = fightTickGapDefault
	}
	time.Sleep(gapTick)
	// 八景宫 161080 道生一：「道生一状态下每回合获得一层冲盈」——回合末按
	// 状态参数 per_round_stack 自叠。**快照必须在 tickLingers 之前收集**：
	// 道生一只剩最后一回合时，tickLingers 会把到期状态先移除，之后再遍历
	// 状态表就看不到它，导致「持续2回合」只叠到 1 层、冲盈永远不累计
	// （2026-12-16 真机 1610803 复现）。先收集、tick 后再落地，新叠的冲盈
	// 也不会在同一回合末被 tick 扣掉 1 回合。
	roundStackTriggers := collectRoundStateStacks(fs)
	// dot/控制回合结算（T4.6，设计 §4.7③；基线 stub_login._fight_round_tail
	// 末尾 _xk_tick 同款时序：20/42 之后、下一回合 18 之前）——跳伤、到期 51、
	// 控制解除都在这一步
	svc.tickLingers(sess, tables)
	// 元清散（163040）受击回血计数每回合清零（desc「每回合最多发动 3 次」）。
	fs.Ctx.ResetHitHealCounts()
	svc.applyRoundStateStacks(sess, tables, roundStackTriggers)
	// 八景宫 161010 清净：回合末条件回蓝（round_end + when_state）。
	svc.fireRoundEndTriggers(sess, tables)
	// 无极玄关机制回合末（设计 §9 OnRoundEnd）：狂暴/自爆/燃法/CD 诅咒/处决/嘲讽。
	svc.XuanGuan().xuanGuanRoundEnd(sess, tables)
	// 玉虚 152070 天雷噬法：每 4 回合给金光神盾（独立 tick 壳，Linger 队列为空
	// 时也必须执行，故放在 tickLingers 之外）。
	svc.tickVxTianleiShield(sess, tables)
	// 玉虚 153090 幸运记录回合递减（5 回合后移除）。
	fs.Ctx.TickLucky()
	// 格子特效倒计时（同袍罩子）：3 回合到期或池已被击爆 → 89 删除。
	svc.syncGridEffects(sess, true)
	// 九黎 131 巫毒系回合末结算：重劫 131110 追加本回合累计伤害。
	// 掠骨 131060 已改为死亡当刻实时入账（见 castPlan），这里不再统一结算，
	// 否则同一批死亡会被 TakeDeaths 重复消费一次（空跑）或延迟发包。
	svc.settleChongjie(sess, tables)
	// 化魄 132080 回合末结算：本回合累计有效治疗每满 10000 点 +1 灵魂。
	svc.settleHealAcc(sess, tables)
	// 掠骨补发：实时包之后客户端可能因宠物离场演绎丢掉刷新，回合末按当前
	// 资源值再发一次（无变化则跳过）。
	svc.refreshSkulls(sess, tables)
	// 血量档喊话（设计 §13）：BOSS 跌破 70%/40% 的台词。判"当前比例"不判"本回合
	// 跨档"，暴跌一次跨两档会连着补喊，玩家不会漏掉中间那句。
	svc.tickBubbles(fs)
	// 战斗内任务追踪面板（649）：主怪血量台阶 / 器魂在位数变化时才推。
	svc.refreshBattlePanel(fs)
	// 化魄补发：与骷髅同款，回合末按当前灵魂数强制重发一次（无变化跳过），
	// 防客户端清帧后 74 图标消失不再回来。
	svc.refreshSouls(sess, tables)
	// 杀劫专属回合末机制（梦境朝歌）：心防流失 / BOSS 吞噬己方单位。
	// 放在全灭检查之前 —— 心防掉到 0 必须被下面那条「保护单位死亡 = 判负」接住，
	// 否则玩家会看到血条清零却还在继续打。
	svc.settleShajieMechanics(fs, sess, tables)
	// tick 可能致死/全灭 → 补收场判定（基线 _xk_tick 末尾全灭补查同款：
	// 全灭检查在 tick 之前已跑过，毒伤打死最后一只/玩家必须在这里收口，
	// 否则"敌人都死完了还卡在战斗里"）
	if fs.allHeroesDead() || fs.protectedDead() {
		svc.FinishFight(fs, sess, false) // 毒伤打死玩家 / 保护单位 = 失败收场
		return
	}
	if svc.checkVictory(sess, fs, tables) {
		return // 毒伤打死最后一只（含服输型收场）= 胜利收场
	}
	// 下一回合推进：等客户端 324（draw_done）再发 66/18/19/16/6（2026-12-02
	// 跳回合终修）。客户端契约：演绎队列执行到桶尾 normal_cmd_end 时先发 324
	// 再 prepare_next_turn(+1)——此时发 18,N 硬设与 +1 结果一致（幂等覆盖），
	// 任何动画长度下都不跳号。固定 sleep（基线 0.9+0.4s 配方）只是近似，长
	// 动画回合仍跳（20:36 版本实测）；324 丢失由 DrawDoneWait 超时兜底。
	// 324 已先到（客户端队列短于 TickGap）时同步推进，否则挂定时器等。
	//
	// armedFor 护栏（2026-12-02 20:56 录像 T3→T4→T5 背靠背双推进实证）：
	// beginNextTurn 必须校验 fs.Turn 仍等于挂起时的回合号才 Turn++——同一
	// closedTurn 的多次触发（324/超时/竞态重复）只有第一次生效，"一次结算
	// 推进两回合、跳过整个 T4 的 17/20 结算"被构造性排除。
	armedFor := fs.Turn.Load()
	fs.TurnMu.Lock()
	active := len(fs.activeParticipantUIDs())
	if fs.DrawDoneEarlyBy == nil {
		fs.DrawDoneEarlyBy = map[uint32]bool{}
	}
	// 全员都在结算前发过 324（单人恒成立）：结算后内联推进；未全员早到时把
	// 已到的 uid 结转为下一回合门控的"已完成"集合，继续等剩余玩家（S2-27）。
	allEarly := active == 0 || len(fs.DrawDoneEarlyBy) >= active
	if allEarly {
		fs.DrawDoneEarlyBy = map[uint32]bool{}
		fs.DrawDoneBy = map[uint32]bool{}
		fs.NextTurnPending = false
	} else {
		fs.DrawDoneBy = fs.DrawDoneEarlyBy
		fs.DrawDoneEarlyBy = map[uint32]bool{}
		fs.NextTurnPending = true
	}
	fs.PendingFor = armedFor
	pendingFor := armedFor
	fs.TurnMu.Unlock()
	if allEarly {
		log.Printf("fight: uid=%d turn=%d 全员 324 先到，同步推进", sess.actor.State.UID, armedFor)
		svc.beginNextTurn(sess, fs, armedFor)
		return
	}
	wait := fs.DrawDoneWait
	if wait <= 0 {
		wait = fightDrawDoneWaitDefault
	}
	fs.TurnMu.Lock()
	// 挂新定时器前先停旧的：上一回合的兜底定时器若残留，30s 后触发时会把
	// **下一回合**的 NextTurnPending 误当成自己的（全局 bool），清掉挂起标志
	// 后用旧 armedFor 推进被护栏拒绝 → 该回合既没推进也没重挂定时器 = 卡死。
	if fs.NextTurnTimer != nil {
		fs.NextTurnTimer.Stop()
	}
	fs.NextTurnTimer = time.AfterFunc(wait, func() {
		svc.beginNextTurnIfPending(sess, fs, pendingFor)
	})
	fs.TurnMu.Unlock()
}

// beginNextTurnIfPending 定时器触发入口：pending 仍挂着（324 未抢先）才推进，
// take-once 与 HandleDrawDone 互斥。
func (svc *FightService) beginNextTurnIfPending(sess *session, fs *BattleState, armedFor int32) {
	fs.TurnMu.Lock()
	// 必须是"当前挂起的那个回合"的定时器才消费：旧定时器（未停干净/竞态）
	// 的 armedFor 与新 PendingFor 不同，直接作废，不清新回合的挂起标志。
	pending := fs.NextTurnPending && fs.PendingFor == armedFor
	if pending {
		fs.NextTurnPending = false
		// 超时兜底推进后，仍未交 324 的玩家，其紧邻到达的 324 属于刚被超时
		// 跳过的回合（迟到信号），不是新回合的演绎完成——按 uid 丢弃一次
		// （S2-28：只丢该 uid，不影响其他玩家），避免下一回合结算误判跳回合。
		if fs.IgnoreDrawDoneFor == nil {
			fs.IgnoreDrawDoneFor = map[uint32]bool{}
		}
		for _, uid := range fs.activeParticipantUIDs() {
			if !fs.DrawDoneBy[uid] {
				fs.IgnoreDrawDoneFor[uid] = true
			}
		}
		fs.DrawDoneBy = map[uint32]bool{}
	}
	fs.TurnMu.Unlock()
	if pending {
		log.Printf("fight: uid=%d turn=%d 超时未收到 324，兜底推进", sess.actor.State.UID, armedFor)
		svc.beginNextTurn(sess, fs, armedFor)
	}
}
