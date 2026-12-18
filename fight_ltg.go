package fs2server

import "time"

// fight_ltg.go —— 临潼关（sj_ltg）战场机制：魂能 / 复生 + 雷箭 / BOSS 逃跑。
//
// 口径来源：docs/superpowers/specs/2026-12-14-临潼关副本玩法重设计-design.md
// 与 2026-12-14 用户拍板（杀主即胜保留、魂能取舍保留、雷箭无限、双 BOSS 反制
// 保留、四灯不传送、补人数缩放）。全部 opt-in：编成里没配这些字段的副本
// （午门法场 / 东海 / 梦境朝歌）走同一函数时直接返回，零影响。
//
// 时点：回合末、与心防流失/吞噬同一处（applyShajieMechanics），这样血条变化
// 可以和既有机制共用一次 15 属性组流下发，客户端不用等下一次受伤才看到。

// ltgMechTick 是一次临潼关机制的产物。
type ltgMechTick struct {
	Hit bool
}

// applyLtgMechanics 结算临潼关的四条机制，并把血条行追加到 rows。
//   - 魂能：魂魄阵亡 +per_kill、每 per_turns 回合 +1，上限 max；BOSS 攻击按
//     层数加成（enemyAttrsFor 读取 fs.SoulEnergy）；
//   - 众魂宴：BOSS 气血跌到 feast_hp_ratio 时吞掉全部魂能回血（一次）；
//   - 复生 + 雷箭：配了 revive_turns 的单位死后 N 回合满血复活，每复活一次
//     雷震子射一箭（无限，用户已拍板）；
//   - 逃跑：配了 flee_at_hp 的 BOSS 气血跌破阈值即离场，另一只 BOSS 狂暴。
func (fs *BattleState) applyLtgMechanics(rows *[]PercentRow) ltgMechTick {
	out := ltgMechTick{}
	if fs == nil || rows == nil {
		return out
	}
	pushHP := func(e *FightEnemy) {
		if e == nil || e.MaxHP <= 0 {
			return
		}
		pct := int32(int64(e.HP) * 100 / int64(e.MaxHP))
		if pct < 0 {
			pct = 0
		}
		*rows = append(*rows,
			PercentRow{Target: e.ID, Prop: "iHp", Value: e.HP},
			PercentRow{Target: e.ID, Prop: "iHpPercent", Value: pct})
	}
	turn := fs.Turn.Load()

	// —— 魂能：先结算阵亡入账，再结算自然增长 ——
	if fs.SoulCfg == nil {
		for _, e := range fs.Enemies {
			if e != nil && e.Soul != nil {
				fs.SoulCfg = e.Soul
				if fs.SoulEnergy == 0 {
					fs.SoulEnergy = e.Soul.Start
					fs.SoulEnergyMax = fs.SoulEnergy
				}
				break
			}
		}
	}
	if cfg := fs.SoulCfg; cfg != nil {
		for _, e := range fs.Enemies {
			if e == nil || e.SoulOnDeath <= 0 || e.HP > 0 || e.SoulCredited {
				continue
			}
			e.SoulCredited = true
			per := cfg.PerKill
			if per <= 0 {
				per = 1
			}
			fs.SoulEnergy += e.SoulOnDeath * per
			out.Hit = true
		}
		if cfg.PerTurns > 0 && turn > 0 && turn%cfg.PerTurns == 0 {
			fs.SoulEnergy++
			out.Hit = true
		}
		if fs.SoulEnergy > cfg.Max {
			fs.SoulEnergy = cfg.Max
		}
		if fs.SoulEnergy > fs.SoulEnergyMax {
			fs.SoulEnergyMax = fs.SoulEnergy
		}
		// 众魂宴：跌到阈值时吞掉全部魂能回血，一场只吃一次。
		if !fs.SoulFeastDone && cfg.FeastHPRatio > 0 && fs.SoulEnergy > 0 {
			for _, e := range fs.Enemies {
				if e == nil || e.Soul == nil || e.HP <= 0 || e.MaxHP <= 0 {
					continue
				}
				if float64(e.HP) > float64(e.MaxHP)*cfg.FeastHPRatio {
					continue
				}
				heal := int32(float64(e.MaxHP) * cfg.FeastHealPerStack * float64(fs.SoulEnergy))
				e.HP += heal
				if e.HP > e.MaxHP {
					e.HP = e.MaxHP
				}
				pushHP(e)
				fs.SoulEnergy = 0
				fs.SoulFeastDone = true
				out.Hit = true
				break
			}
		}
	}

	// —— 复生 + 雷箭 ——
	now := time.Now().Unix()
	for _, e := range fs.Enemies {
		if e == nil || e.HP > 0 || e.ReviveTurns <= 0 || e.Fled {
			continue
		}
		if e.ReviveLeft == 0 {
			continue
		}
		if e.DeathTurn <= 0 || turn < e.DeathTurn+e.ReviveTurns {
			continue
		}
		e.HP = e.MaxHP
		e.DeathTurn = 0
		if e.ReviveLeft > 0 {
			e.ReviveLeft--
		}
		pushHP(e)
		out.Hit = true
		// 雷箭：射向存活 BOSS（没有 BOSS 就不射，不补刀玩家）。
		if fs.ArrowDamage > 0 {
			for _, boss := range fs.Enemies {
				if boss == nil || !boss.IsBoss || boss.HP <= 0 {
					continue
				}
				boss.HP -= fs.ArrowDamage
				if boss.HP <= 0 {
					boss.HP = 0
					if boss.DeathTurn == 0 {
						boss.DeathTurn = turn
					}
				}
				pushHP(boss)
				fs.ArrowTimes = append(fs.ArrowTimes, now)
				break
			}
		}
	}

	// —— BOSS 逃跑 ——
	for _, e := range fs.Enemies {
		if e == nil || e.HP <= 0 || e.FleeAtHPRatio <= 0 || e.Fled || e.MaxHP <= 0 {
			continue
		}
		if float64(e.HP) > float64(e.MaxHP)*e.FleeAtHPRatio {
			continue
		}
		// 「先杀雷开 → 殷破败不逃」：没有同伴时改为背水，只能击杀。
		if e.FleeOnlyIfPeerAlive && !fs.hasOtherAliveBoss(e) {
			continue
		}
		e.HP = 0
		e.Fled = true
		if e.DeathTurn == 0 {
			e.DeathTurn = turn
		}
		pushHP(e)
		fs.FledNames = append(fs.FledNames, e.Name)
		// 记录「逃跑瞬间另一只 BOSS 的气血%」：31024 的判定数据。
		for _, peer := range fs.Enemies {
			if peer == nil || peer == e || !peer.IsBoss || peer.HP <= 0 || peer.MaxHP <= 0 {
				continue
			}
			fs.FleePeerHPPct = int32(int64(peer.HP) * 100 / int64(peer.MaxHP))
			break
		}
		// 幸存 BOSS 狂暴：用既有 Enrage 通道，与 death_enrage 同口径叠加。
		fs.EnrageAtk += e.FleeBuffAtk
		fs.EnrageSpeed += e.FleeBuffSpeed
		out.Hit = true
	}
	return out
}

// hasOtherAliveBoss 判断除 e 之外是否还有存活 BOSS。
func (fs *BattleState) hasOtherAliveBoss(e *FightEnemy) bool {
	for _, o := range fs.Enemies {
		if o == nil || o == e || o.HP <= 0 {
			continue
		}
		if o.IsBoss {
			return true
		}
	}
	return false
}
