package fs2server

// xuanguan_mechanics_combat.go —— 轮次结算/伤害/复活等机制（由 xuanguan_mechanics.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	"log"
	"math/rand"
	"sort"
)

// mechAfterDamage 受伤后机制（设计 §9 OnAfterDamage）：吸血、反击姿态。
func (e *engine) mechAfterDamage(target int32, dmg int64, physical bool) {
	m := e.ctx.Mech
	if m == nil || dmg <= 0 || m.reacting {
		return
	}
	// 吸血：敌方造成直接伤害时按比例回血。
	if m.has("lifesteal") && e.ctx.IsEnemyUnit(e.env.Caster) && !e.ctx.IsEnemyUnit(target) {
		heal := dmg * m.param("lifesteal", "pct", 20) / 100
		if heal > 0 {
			e.emitHeal(e.env.Caster, heal, false)
		}
	}
	// 反击姿态：处于姿态的敌人被玩家/灵兽直接伤害时反弹。
	if m.has("counter") && m.counterOn && e.ctx.IsEnemyUnit(target) &&
		!e.ctx.IsEnemyUnit(e.env.Caster) && e.enemyAlive(target) {
		reflect := dmg * m.param("counter", "reflect_pct", 25) / 100
		if _, maxHP, ok := e.ctx.HPInfoOf(e.env.Caster); ok && maxHP > 0 {
			cap := int64(maxHP) * m.param("counter", "cap_pct", 25) / 100
			if cap > 0 && reflect > cap {
				reflect = cap
			}
		}
		if reflect > 0 {
			if cur, pct, ok := e.hpAfter(e.env.Caster, -int32(reflect)); ok {
				e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: -int32(reflect), Kind: "hp", Hit: true})
				e.g.Percents = appendHPWire(e.g.Percents, e.env.Caster, cur, pct)
				e.env.DealtTotal += reflect
			}
		}
	}
	// 护甲层数：每次直接伤害破 1 层（设计 §8.2 armor）。
	if m.has("armor") && m.armorID != 0 && target == m.armorID && m.armorLayers > 0 {
		m.armorLayers--
		m.armorJustBroke = true
	}
}

// mechHealAmount 治疗量机制修正（设计 §9 OnHeal）：禁疗图腾让玩家/灵兽受到
// 的治疗减半，图腾死亡即解除。
func (e *engine) mechHealAmount(target int32, heal int64) int64 {
	m := e.ctx.Mech
	if m == nil || heal <= 0 {
		return heal
	}
	if m.has("heal_block") && m.healBlockID != 0 && !e.ctx.IsEnemyUnit(target) && e.enemyAlive(m.healBlockID) {
		red := m.param("heal_block", "reduce_pct", 50)
		heal = heal * (100 - red) / 100
	}
	return heal
}

// ---------- 行动结算 / 回合末钩子（Server 侧） ----------

// xuanGuanAfterPlan 每次 CastPlan 死亡结算后（设计 §9 OnActionResolved）：
// 复仇亡语、尸爆链、同命锁链。机制自身施法通过 reacting 防递归。
func (svc *XuanGuanService) xuanGuanAfterPlan(sess *session, tables *fightpkg.FightTables, plan *CastPlan) {
	if sess == nil || plan == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || m.reacting {
		return
	}
	died := planDiedIDs(plan)
	enemyDeaths := make([]int32, 0, len(died))
	for _, id := range died {
		if e := fs.enemyByID(id); e != nil && e.HP <= 0 {
			enemyDeaths = append(enemyDeaths, id)
		}
	}
	if len(enemyDeaths) == 0 {
		return
	}
	// 复仇亡语：剩余敌人加攻/加速，最多 2 层。
	if m.has("revenge") && m.revengeStacks < int32(m.param("revenge", "max_stacks", 2)) {
		m.revengeStacks++
		atkPct := m.param("revenge", "atk_pct", 30)
		spdPct := m.param("revenge", "speed_pct", 20)
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			attrs := map[string]int32{
				"iAttack": xgPctBonus(e.Attack, atkPct),
				// 速度加成基数取 iSpeed（enemyAttrs 的口径：站位号或 SpeedOverride）
				"iSpeed": xgPctBonus(xgUnitSpeed(fs.Ctx, e), spdPct),
			}
			fs.Ctx.AddState(e.ID, &activeState{
				Key:   fmt.Sprintf("玄关复仇%d", m.revengeStacks),
				Attrs: attrs,
			})
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关复仇"})
		}
		m.bubbleFor(svc.Server, fs, "revenge")
	}
	// 同命锁链：其余敌人回复 25% 气血并获得 2 回合 15% 减伤。
	if m.has("death_link") {
		healPct := m.param("death_link", "heal_pct", 25)
		turns := int32(m.param("death_link", "turns", 2))
		rows := make([]EffectRow, 0, len(fs.Enemies))
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			gain := int32(int64(e.MaxHP) * healPct / 100)
			if gain > 0 {
				rows = append(rows, EffectRow{Target: e.ID, Value: gain, Kind: "hp"})
			}
			m.deathLinkDR[e.ID] = turns
		}
		if len(rows) > 0 {
			svc.mechCastRows(fs, sess, tables, m, enemyDeaths[0], rows, nil, nil)
		}
		m.bubbleFor(svc.Server, fs, "death_link")
	}
	// 尸爆链：每具尸体按玩家最大气血比例爆炸，同行动每多一具 +10%。
	if m.has("corpse_blast") {
		basePct := m.param("corpse_blast", "hp_pct", 12)
		extraPct := m.param("corpse_blast", "extra_pct", 10)
		rows := make([]EffectRow, 0, len(fs.Players))
		pct := basePct + extraPct*int64(len(enemyDeaths)-1)
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 {
				continue
			}
			maxHP, ok := fs.unitMaxHP(p.HeroFID)
			if !ok || maxHP <= 0 {
				continue
			}
			dmg := int32(int64(maxHP) * pct / 100)
			if dmg > 0 {
				rows = append(rows, EffectRow{Target: p.HeroFID, Value: -dmg, Kind: "hp", Hit: true})
			}
		}
		if len(rows) > 0 {
			svc.mechCastRows(fs, sess, tables, m, enemyDeaths[0], rows, nil, nil)
		}
		m.bubbleFor(svc.Server, fs, "corpse_blast")
	}
	// —— 第二批：同生共死 / 护主复活 / 假死 ——
	// 同生共死（设计 §8.2 twin）：同一次行动只死 1 只 → 行动结束满血复活；
	// 同一次行动两只全死才永久死亡（最多复活 max_revives 次）。
	if m.has("twin") && len(m.twinIDs) >= 2 {
		deadN := 0
		for _, id := range m.twinIDs {
			if enemyDiedIn(id, enemyDeaths) {
				deadN++
			}
		}
		if deadN == 1 {
			for _, id := range m.twinIDs {
				if !enemyDiedIn(id, enemyDeaths) {
					continue
				}
				// 假死与本机制叠加在同一只怪身上时，复活权归 feign：它会把该
				// 单位重建为 1 点气血等补刀，若再登记 twinPending，回合末的满血
				// 重建会把假死状态盖掉（1 血变满血、补刀窗口消失）。
				if m.has("feign") && id == m.feignID {
					continue
				}
				if m.twinRevives == nil {
					m.twinRevives = map[int32]int{}
				}
				if m.twinRevives[id] >= int(m.param("twin", "max_revives", 2)) {
					break
				}
				e := fs.enemyByID(id)
				if e == nil {
					break
				}
				gain := int32(int64(e.MaxHP) * m.param("twin", "revive_percent", 100) / 100)
				if gain < 1 {
					gain = 1
				}
				m.twinRevives[id]++
				// 只登记，不立刻下发：客户端执行 82 时已 del_fighter 删掉实体，
				// 此刻发 4 加血会打在不存在的对象上被静默丢弃（真机实证：
				// 服务端血量恢复但客户端实体消失）。改由回合末 flushTwinRevives
				// 用 40 重建实体 + 15 刷血条。
				if m.twinPending == nil {
					m.twinPending = map[int32]int32{}
				}
				m.twinPending[id] = gain
				log.Printf("xuanguan_mech: twin 登记待复活 id=%d hp=%d revives=%d",
					id, gain, m.twinRevives[id])
				m.bubbleFor(svc.Server, fs, "twin")
				break
			}
		}
	}
	// 护主复活（设计 §8.2 guardian）：命匣存活时 Boss 死亡 → 下回合末满血复活。
	if m.has("guardian") && m.guardianBossID != 0 {
		guardAlive := m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID)
		if enemyDiedIn(m.guardianBossID, enemyDeaths) {
			if guardAlive && m.guardianRevives < int(m.param("guardian", "max_revives", 2)) &&
				m.guardianPending == 0 {
				m.guardianPending = fs.Turn.Load() + 1
				m.bubbleFor(svc.Server, fs, "guardian")
			}
		}
		if m.guardianPending > 0 && !guardAlive {
			m.guardianPending = 0 // 命匣已破：取消待复活
		}
	}
	// 假死（设计 §8.2 feign）：首次死亡进入假死 1 回合，期间再受伤永久死亡；
	// 未被补刀则回合末按 revive_pct 复活（只触发一次）。
	if m.has("feign") && m.feignID != 0 && !m.feignUsed && enemyDiedIn(m.feignID, enemyDeaths) {
		m.feignUsed = true
		m.feignPending = fs.Turn.Load() + int32(m.param("feign", "turns", 1))
		// 以 1 点气血维持「假死可补刀」状态；回合末未死再复活。
		// 必须重建实体：82 已经把 fighter 从客户端删掉，单发加血打不到对象。
		if !svc.xgRebuildEnemy(sess, tables, m.feignID, 1) {
			log.Printf("xuanguan_mech: 假死重建失败 id=%d，按永久死亡处理", m.feignID)
		}
		m.bubbleFor(svc.Server, fs, "feign")
	}
}

// enemyDiedIn 本次行动死亡列表是否包含某单位。
func enemyDiedIn(id int32, died []int32) bool {
	for _, d := range died {
		if d == id {
			return true
		}
	}
	return false
}

// enemyAliveID 敌方单位是否存活（含站位登记校验）。
func enemyAliveID(fs *BattleState, id int32) bool {
	if fs == nil || fs.Ctx == nil {
		return false
	}
	hp, _, ok := fs.Ctx.HPInfoOf(id)
	return ok && hp > 0
}

// twinPartner 同生共死中另一只存活链接怪（全死时回落任意活怪，仅作施法者）。
func (m *xuanGuanMechRuntime) twinPartner(fs *BattleState, dead int32) int32 {
	for _, id := range m.twinIDs {
		if id != dead && enemyAliveID(fs, id) {
			return id
		}
	}
	return m.manaBurnCaster(fs)
}

// xuanGuanRoundEnd 回合末机制（设计 §9 OnRoundEnd）：狂暴、自爆、法力燃烧、
// CD 诅咒、处决、护卫嘲讽、反击姿态与减伤倒计时。
func (svc *XuanGuanService) xuanGuanRoundEnd(sess *session, tables *fightpkg.FightTables) {
	if sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || fs.Finishing {
		return
	}
	turn := fs.Turn.Load()
	// 反击姿态：偶数回合激活（每 2 回合 1 回合）。
	if m.has("counter") {
		m.counterOn = (turn+1)%2 == 0
	}
	// 同命锁链减伤倒计时。
	for id, n := range m.deathLinkDR {
		if n <= 1 {
			delete(m.deathLinkDR, id)
		} else {
			m.deathLinkDR[id] = n - 1
		}
	}
	// 狂暴计时：第 N 回合起永久增攻/增速（只触发一次）。
	if m.has("enrage") && !m.enraged && turn >= int32(m.param("enrage", "turn", 8)) {
		m.enraged = true
		atkPct := m.param("enrage", "atk_pct", 80)
		spdPct := m.param("enrage", "speed_pct", 30)
		for _, e := range fs.Enemies {
			if e == nil || e.HP <= 0 {
				continue
			}
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关狂暴", Attrs: map[string]int32{
				"iAttack": xgPctBonus(e.Attack, atkPct),
				"iSpeed":  xgPctBonus(xgUnitSpeed(fs.Ctx, e), spdPct),
			}})
		}
		m.bubbleFor(svc.Server, fs, "enrage")
	}
	// 倒计时自爆：被控时引信暂停；归零对全队造成大额伤害并自毁。
	if m.has("bomb") && m.bombID != 0 {
		if b := fs.enemyByID(m.bombID); b != nil && b.HP > 0 {
			if !fs.Ctx.HasFlag(b.ID, FlagNoAct) {
				m.bombFuse--
			}
			if m.bombFuse <= 0 {
				rows := make([]EffectRow, 0, len(fs.Players))
				hpPct := m.param("bomb", "hp_pct", 30)
				for _, uid := range fs.sortedPlayerUIDs() {
					p := fs.Players[uid]
					if p == nil || p.HP <= 0 {
						continue
					}
					maxHP, _ := fs.unitMaxHP(p.HeroFID)
					dmg := int32(int64(maxHP) * hpPct / 100)
					if dmg > 0 {
						rows = append(rows, EffectRow{Target: p.HeroFID, Value: -dmg, Kind: "hp", Hit: true})
					}
				}
				m.bubbleFor(svc.Server, fs, "bomb")
				// 组流 W2：die 目标必须在同组带负伤害行——补一条自毁伤害。
				selfDmg := int32(-b.MaxHP)
				if selfDmg >= 0 {
					selfDmg = -999999
				}
				rows = append(rows, EffectRow{Target: b.ID, Value: selfDmg, Kind: "hp", Hit: true})
				svc.mechCastRows(fs, sess, tables, m, b.ID, rows, nil, []int32{b.ID})
				m.bombID = 0
			}
		}
	}
	// 法力燃烧：每回合烧 15% 最大法力；见底时敌方回血 10% 最大气血。
	if m.has("mana_burn") {
		mpPct := m.param("mana_burn", "mp_pct", 15)
		healPct := m.param("mana_burn", "heal_pct", 10)
		rows := make([]EffectRow, 0, 4)
		drained := false
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 {
				continue
			}
			mp, maxMP, ok := fs.Ctx.MPInfoOf(p.HeroFID)
			if !ok || maxMP <= 0 || mp <= 0 {
				continue
			}
			loss := int32(int64(maxMP) * mpPct / 100)
			if loss > mp {
				loss = mp
			}
			if loss > 0 {
				rows = append(rows, EffectRow{Target: p.HeroFID, Value: -loss, Kind: "mp"})
			}
			if mp-loss <= 0 {
				drained = true
			}
		}
		if drained {
			for _, e := range fs.Enemies {
				if e == nil || e.HP <= 0 || e.MaxHP <= 0 {
					continue
				}
				gain := int32(int64(e.MaxHP) * healPct / 100)
				if gain > 0 {
					rows = append(rows, EffectRow{Target: e.ID, Value: gain, Kind: "hp"})
				}
			}
		}
		if len(rows) > 0 {
			svc.mechCastRows(fs, sess, tables, m, m.manaBurnCaster(fs), rows, nil, nil)
		}
	}
	// 技能冷却诅咒：每 3 回合随机延长 2 个玩家技能 CD +1。
	if m.has("cd_curse") && turn%int32(m.param("cd_curse", "every", 3)) == 0 {
		add := int32(m.param("cd_curse", "add", 1))
		nSkills := int(m.param("cd_curse", "skills", 2))
		rng := rand.New(rand.NewSource(int64(turn)*31 + 17))
		changed := false
		for _, uid := range fs.sortedPlayerUIDs() {
			p := fs.Players[uid]
			if p == nil || p.HP <= 0 || p.St == nil || len(p.St.Skills) == 0 {
				continue
			}
			skills := append([]uint32(nil), p.St.Skills...)
			rng.Shuffle(len(skills), func(i, j int) { skills[i], skills[j] = skills[j], skills[i] })
			for i := 0; i < nSkills && i < len(skills); i++ {
				sid := fmt.Sprintf("%d", skills[i])
				left, _ := fs.Ctx.CDLeft(p.HeroFID, sid)
				fs.Ctx.SetCD(p.HeroFID, sid, left+add)
				changed = true
			}
		}
		if changed {
			m.bubbleFor(svc.Server, fs, "cd_curse")
		}
	}
	// 处决标记：每 3 回合标记 2 名玩家 2 回合，到期时低血受巨额伤害。
	if m.has("execute") {
		threshold := int64(m.param("execute", "hp_threshold", 40))
		dmgPct := m.param("execute", "damage_pct", 50)
		turns := int32(m.param("execute", "turns", 2))
		rows := make([]EffectRow, 0, 2)
		for fid, n := range m.executeMarks {
			if n <= 1 {
				delete(m.executeMarks, fid)
				hp, maxHP, ok := fs.Ctx.HPInfoOf(fid)
				if !ok || maxHP <= 0 || hp <= 0 {
					continue
				}
				if int64(hp)*100 < int64(maxHP)*threshold {
					dmg := int32(int64(maxHP) * dmgPct / 100)
					if dmg > 0 {
						rows = append(rows, EffectRow{Target: fid, Value: -dmg, Kind: "hp", Hit: true})
					}
				}
			} else {
				m.executeMarks[fid] = n - 1
			}
		}
		if turn%int32(m.param("execute", "every", 3)) == 0 {
			limit := int(m.param("execute", "targets", 2))
			for _, uid := range fs.sortedPlayerUIDs() {
				if limit <= 0 {
					break
				}
				p := fs.Players[uid]
				if p == nil || p.HP <= 0 {
					continue
				}
				m.executeMarks[p.HeroFID] = turns
				fs.Ctx.AddState(p.HeroFID, &activeState{Key: "玄关处决", Turns: turns})
				limit--
			}
			m.bubbleFor(svc.Server, fs, "execute")
		}
		if len(rows) > 0 {
			svc.mechCastRows(fs, sess, tables, m, m.manaBurnCaster(fs), rows, nil, nil)
		}
	}
	// 护卫嘲讽：每 3 回合刷新一次，持续 2 回合。
	if m.has("taunt_guard") {
		for fid, n := range m.tauntRounds {
			if n <= 1 {
				delete(m.tauntRounds, fid)
				fs.Ctx.ClearTaunt(fid)
				fs.Ctx.ClearFlag(fid, FlagTaunted)
			} else {
				m.tauntRounds[fid] = n - 1
			}
		}
		if turn%int32(m.param("taunt_guard", "every", 3)) == 1 {
			svc.mechApplyGuardTaunt(fs, m)
		}
	}
	// —— 第二批回合末：护主复活 / 假死复活 / 护甲喊话 / 模仿冷却 ——
	if m.has("guardian") && m.guardianBossID != 0 {
		boss := fs.enemyByID(m.guardianBossID)
		guardAlive := m.guardianGuardID != 0 && enemyAliveID(fs, m.guardianGuardID)
		revivedNow := false
		if m.guardianPending > 0 && turn >= m.guardianPending {
			if boss != nil && boss.HP <= 0 && guardAlive &&
				m.guardianRevives < int(m.param("guardian", "max_revives", 2)) {
				m.guardianRevives++
				gain := int32(int64(boss.MaxHP) * m.param("guardian", "revive_percent", 100) / 100)
				if gain < 1 {
					gain = 1
				}
				// 命匣把 Boss 复活：必须重建实体（Boss 的 82 已删掉 fighter）。
				if svc.xgRebuildEnemy(sess, tables, boss.ID, gain) {
					m.bubbleFor(svc.Server, fs, "guardian")
					revivedNow = true
				} else {
					log.Printf("xuanguan_mech: 护主复活重建失败 boss=%d，按永久死亡处理", boss.ID)
				}
			}
			m.guardianPending = 0
		}
		if boss != nil && boss.HP > 0 && guardAlive && !revivedNow {
			heal := int32(int64(boss.MaxHP) * m.param("guardian", "heal_pct", 5) / 100)
			if room := boss.MaxHP - boss.HP; heal > room {
				heal = room
			}
			if heal > 0 {
				svc.mechCastRows(fs, sess, tables, m, m.guardianGuardID,
					[]EffectRow{{Target: boss.ID, Value: heal, Kind: "hp"}}, nil, nil)
			}
		}
	}
	if m.has("feign") && m.feignID != 0 && m.feignPending > 0 && turn >= m.feignPending {
		m.feignPending = 0
		if e := fs.enemyByID(m.feignID); e != nil && e.HP > 0 {
			need := int32(int64(e.MaxHP) * m.param("feign", "revive_pct", 50) / 100)
			gain := need - e.HP
			if gain > 0 {
				svc.mechCastRows(fs, sess, tables, m, m.feignID,
					[]EffectRow{{Target: e.ID, Value: gain, Kind: "hp"}}, nil, nil)
			}
			m.bubbleFor(svc.Server, fs, "feign")
		}
	}
	if m.has("armor") && m.armorJustBroke {
		m.armorJustBroke = false
		m.bubbleFor(svc.Server, fs, "armor")
	}
	if m.has("mimic") {
		if m.mimicCD > 0 {
			m.mimicCD--
		}
		if m.mimicQueued != "" {
			m.mimicReady = m.mimicQueued
			m.mimicQueued = ""
		}
	}
	// 召唤献祭（设计 §8.3 summon）：回合末献祭存活召唤物（回血+加攻），
	// 再按 every 回合召 1 只（上限 max 只）。
	if m.has("summon") && m.summonID != 0 {
		if summoner := fs.enemyByID(m.summonID); summoner != nil && summoner.HP > 0 {
			alive := make([]int32, 0, len(m.summonedIDs))
			for _, id := range m.summonedIDs {
				if enemyAliveID(fs, id) {
					alive = append(alive, id)
				}
			}
			if len(alive) > 0 {
				rows := make([]EffectRow, 0, len(alive)+1)
				for _, id := range alive {
					if mo := fs.enemyByID(id); mo != nil && mo.HP > 0 {
						rows = append(rows, EffectRow{Target: id, Value: -mo.HP, Kind: "hp", Hit: true})
					}
				}
				heal := int32(int64(summoner.MaxHP)*m.param("summon", "heal_pct", 10)/100) * int32(len(alive))
				if room := summoner.MaxHP - summoner.HP; heal > room {
					heal = room
				}
				if heal > 0 {
					rows = append(rows, EffectRow{Target: summoner.ID, Value: heal, Kind: "hp"})
				}
				if len(rows) > 0 {
					svc.mechCastRows(fs, sess, tables, m, summoner.ID, rows, nil, alive)
				}
				if m.summonBuffs < int(m.param("summon", "max", 2)) {
					atkPct := m.param("summon", "atk_pct", 20)
					m.summonBuffs++
					fs.Ctx.AddState(summoner.ID, &activeState{
						Key:   fmt.Sprintf("玄关献祭%d", m.summonBuffs),
						Attrs: map[string]int32{"iAttack": int32(int64(summoner.Attack) * atkPct / 100)},
					})
				}
				m.summonedIDs = nil
				m.bubbleFor(svc.Server, fs, "summon")
			}
			every := int32(m.param("summon", "every", 2))
			maxN := int(m.param("summon", "max", 2))
			if every > 0 && turn%every == 0 && len(m.summonedIDs) < maxN {
				if id := svc.mechSummonMinion(fs, sess, tables, m, summoner); id != 0 {
					m.summonedIDs = append(m.summonedIDs, id)
				}
			}
		}
	}
	// 阶段变身（设计 §8.3 transform）：Boss 血量首次降到阈值以下进入二阶段。
	if m.has("transform") && m.transformBossID != 0 && !m.transformDone {
		if e := fs.enemyByID(m.transformBossID); e != nil && e.HP > 0 && e.MaxHP > 0 &&
			int64(e.HP)*100 <= int64(e.MaxHP)*m.param("transform", "hp_pct", 50) {
			m.transformDone = true
			spdPct := m.param("transform", "speed_pct", 30)
			fs.Ctx.AddState(e.ID, &activeState{Key: "玄关变身", Attrs: map[string]int32{
				"iSpeed": xgPctBonus(xgUnitSpeed(fs.Ctx, e), spdPct),
			}})
			e.Name = "变身·" + e.Name
			m.transformSkill(fs, e)
			m.bubbleFor(svc.Server, fs, "transform")
		}
	}
}

// manaBurnCaster 选择一个存活敌人作为机制伤害的施法者（无则 0）。
func (m *xuanGuanMechRuntime) manaBurnCaster(fs *BattleState) int32 {
	for _, e := range fs.Enemies {
		if e != nil && e.HP > 0 {
			return e.ID
		}
	}
	return 0
}

// mechApplyGuardTaunt 护卫嘲讽全部存活玩家（写 TauntBy + FlagTaunted）。
func (svc *XuanGuanService) mechApplyGuardTaunt(fs *BattleState, m *xuanGuanMechRuntime) {
	if m == nil || m.guardID == 0 {
		return
	}
	g := fs.enemyByID(m.guardID)
	if g == nil || g.HP <= 0 {
		return
	}
	turns := int32(m.param("taunt_guard", "turns", 2))
	for _, uid := range fs.sortedPlayerUIDs() {
		p := fs.Players[uid]
		if p == nil || p.HP <= 0 {
			continue
		}
		fs.Ctx.SetTaunt(g.ID, p.HeroFID)
		fs.Ctx.SetFlag(p.HeroFID, FlagTaunted)
		m.tauntRounds[p.HeroFID] = turns
	}
	m.bubbleFor(svc.Server, fs, "taunt_guard")
}

// bubbleFor 触发时喊话（来源单位头顶）。
func (m *xuanGuanMechRuntime) bubbleFor(s *Server, fs *BattleState, id string) {
	if m == nil || !m.has(id) {
		return
	}
	for _, d := range m.defs {
		if d.ID == id && d.TriggerBubble != "" {
			src := m.sourceOf(id)
			if src == 0 {
				src = m.manaBurnCaster(fs)
			}
			if src != 0 {
				s.Shajie().SendBattleSayAll(fs, src, d.TriggerBubble, 2)
			}
			return
		}
	}
}

// mechCastRows 以机制来源单位发一条数值计划（伤害/治疗/回蓝），自动补 15
// 百分比行。机制自身施法标记 reacting，防止 afterPlan 递归。
func (svc *XuanGuanService) mechCastRows(fs *BattleState, sess *session, tables *fightpkg.FightTables,
	m *xuanGuanMechRuntime, caster int32, rows []EffectRow, addons []AddonRow, dies []int32) {
	if fs == nil || sess == nil || len(rows) == 0 && len(addons) == 0 && len(dies) == 0 {
		return
	}
	if caster == 0 {
		caster = m.manaBurnCaster(fs)
	}
	if caster == 0 {
		return
	}
	force, order := int32(1), fightSelfOrder
	if f, o, ok := fs.Ctx.PositionOf(caster); ok {
		force, order = f, o
	}
	g := &ActionGroup{Rows: rows, Addons: addons, Dies: dies}
	// 15 属性行：按每个目标本组 hp/mp 行的合计值推算落库后的百分比。
	// mp 行同样要产 iMpPercent——否则玄关「法力燃烧」扣了蓝，头顶蓝条纹丝不动。
	hps := map[int32]int32{}
	mps := map[int32]int32{}
	for _, r := range rows {
		switch r.Kind {
		case "hp":
			hps[r.Target] += r.Value
		case "mp":
			mps[r.Target] += r.Value
		}
	}
	for t, d := range hps {
		hp, maxHP, ok := fs.Ctx.HPInfoOf(t)
		if !ok || maxHP <= 0 {
			continue
		}
		pctSum := int64(hp) + int64(d)
		if pctSum < 0 {
			pctSum = 0
		}
		if pctSum > int64(maxHP) {
			pctSum = int64(maxHP)
		}
		pct := battlePct(int32(pctSum), maxHP)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		g.Percents = appendHPWire(g.Percents, t, int32(pctSum), pct)
	}
	for t, d := range mps {
		mp, maxMP, ok := fs.Ctx.MPInfoOf(t)
		if !ok || maxMP <= 0 {
			continue
		}
		pctSum := int64(mp) + int64(d)
		if pctSum < 0 {
			pctSum = 0
		}
		if pctSum > int64(maxMP) {
			pctSum = int64(maxMP)
		}
		pct := battlePct(int32(pctSum), maxMP)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		g.Percents = append(g.Percents,
			PercentRow{Target: t, Prop: "iMp", Value: int32(pctSum)},
			PercentRow{Target: t, Prop: "iMpPercent", Value: pct},
		)
	}
	plan := &CastPlan{CasterID: caster, SkillID: enemyAttackSkillID,
		Force: force, Order: order, Groups: []ActionGroup{*g}}
	m.reacting = true
	defer func() { m.reacting = false }()
	svc.Fight().castPlan(sess, plan, tables)
}

// flushTwinRevives 回合末执行同生共死复活（用户口径：回合结束后复活、原位）。
//
// 必须用 40「即时添加战士」重建实体，不能只发 4 加血：
// 客户端 action_quit_fight.main_process 执行 82 时会 del_fighter(target_id)，
// 把 fighter 从 _fighter_list 与场景中彻底删除（action_quit_fight.lua.dec:47）。
// 之后再对同一个 id 发「4 加血」，客户端查不到 fighter，静默丢弃——表现为
// 「服务端认为活着，客户端已魂飞魄散」（真机实证）。
//
// 40 会重建 scene_obj 与 prop_mgr（血量归零），所以 15 必须放在**下一个动作组**
// 刷血条：builder 组内铺序固定 15 先于 40，同组会让血条帧先到而被丢弃。
func (svc *XuanGuanService) flushTwinRevives(sess *session, tables *fightpkg.FightTables) {
	if svc.Server == nil || sess == nil || sess.getBattle() == nil {
		return
	}
	fs := sess.getBattle()
	m := fs.Ctx.Mech
	if m == nil || len(m.twinPending) == 0 {
		return
	}
	// 按 fighter_id 升序，保证多只同时复活时帧序可复现。
	ids := make([]int32, 0, len(m.twinPending))
	for id := range m.twinPending {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		e := fs.enemyByID(id)
		if e == nil {
			continue
		}
		// 原位复活：取该敌开战时登记的 force/order（Ctx 站位表）。
		force, order := int32(2), e.Order
		if f, o, ok := fs.Ctx.PositionOf(id); ok {
			force, order = f, o
		}
		name := e.Name
		if name == "" {
			name = fmt.Sprintf("%d", id)
		}
		// 服务端状态先落地（后续 62/15 与客户端实体保持一致）。
		// HP/MP 都要恢复：下面 15 行按满值下发 iMp/iMpPercent，若只回 HP，
		// 会出现「客户端满蓝、服务端仍是死亡前法力」的双端分叉（H-5）。
		e.HP = e.MaxHP
		e.MP = e.MaxMP
		e.DeathTurn = 0
		pct := int32(100)
		if e.MaxHP > 0 {
			// 权威血量已置满（上一行 e.HP = e.MaxHP），百分比必须按它算；
			// 旧代码用 twinPending 的 gain，revive_percent≠100 时会与 iHp 打架。
			pct = battlePct(e.HP, e.MaxHP)
		}
		// 先补 62 添加战士：这是客户端**正式的单位登记入口**（独立 add_fighter
		// 命令，cmd_add_fighter 会 finish 自己推进队列）。只发 40 时实体挂在
		// cur_action.add_fighter_list 上，属于「动作组内临时附加」，与 62 的
		// 登记路径不同——真机表现为复活帧收到但实体不可见。
		svc.Fight().broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("62,%d,%s,%d,%d,%d,",
			id, name, force, order, e.Shape), true))
		plan := &CastPlan{
			Tick:     true,
			CasterID: id,
			SkillID:  tickShellSkillID,
			Force:    force,
			Order:    order,
			Groups: []ActionGroup{
				{AddFighters: []FighterRow{{
					FighterID: id, Name: name, Force: force, Order: order, ShapeID: e.Shape,
				}}},
				{Percents: []PercentRow{
					{Target: id, Prop: "iHpMax", Value: e.MaxHP},
					{Target: id, Prop: "iHp", Value: e.MaxHP},
					{Target: id, Prop: "iHpPercent", Value: pct},
					{Target: id, Prop: "iMpMax", Value: e.MaxMP},
					{Target: id, Prop: "iMp", Value: e.MaxMP},
					{Target: id, Prop: "iMpPercent", Value: 100},
				}},
			},
		}
		if !svc.Fight().castPlan(sess, plan, tables) {
			// 组流失败：血量回滚，避免服务端"活着"而客户端没有实体。
			e.HP = 0
			log.Printf("xuanguan_mech: twin 复活帧下发失败 id=%d，回滚", id)
			continue
		}
		log.Printf("xuanguan_mech: twin 原位复活 id=%d hp=%d/%d force=%d order=%d",
			id, e.HP, e.MaxHP, force, order)
	}
	m.twinPending = map[int32]int32{}
}
