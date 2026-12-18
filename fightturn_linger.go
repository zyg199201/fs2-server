package fs2server

// fightturn_linger.go —— 持续伤害/烈焰种子/天雷护盾（由 fightturn.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"log"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"fs2server/internal/config"
)

func (svc *FightService) tickLingers(sess *session, tables *fightpkg.FightTables) *CastPlan {
	fs := sess.getBattle()
	// 玄火针 163050：先把到期的延迟复活结掉（即使本回合没有 Linger 也要执行）
	svc.flushDelayedRevives(sess, tables)
	if len(fs.Ctx.Lingers) == 0 {
		return nil
	}
	// 快照递减 + 跳伤/跳血求值（不写 ctx——写回以 tick 包成功下发为前提，同进退）
	type tickItem struct {
		lt     LingerTick
		rounds int32 // 递减后的剩余回合
		val    int32 // 本跳伤害（负意图）/治疗值
		pct    int32
		hasVal bool
		heal   bool // hot 回血
		mp     bool // hot 回蓝（镜天持续回法力，纯回蓝模式）
		mpVal  int32
		mpPct  int32
		mpAbs  int32 // 回蓝后的法力绝对值（15 iMp）
		hasMp  bool  // 与 heal 同帧的回蓝行（MPFormula）
	}
	items := make([]tickItem, 0, len(fs.Ctx.Lingers))
	convertItems := make([]tickItem, 0, len(fs.Ctx.Lingers)) // 本跳需按 heal ratio 转化的 dot
	echoItems := make([]tickItem, 0, len(fs.Ctx.Lingers))    // 回响治疗（121040 第三段）
	// 本跳各目标的累计增量（正=回血/回蓝，负=掉血/掉蓝）。同一目标的多条 DOT/HOT
	// 必须按 Linger 顺序累计后再算 iHpPercent/iMpPercent，否则每条都按「tick 前
	// 血量」独立计算，最后一条百分比与 applyPlan 落库后的真值不一致（H-4）。
	hpAcc := map[int32]int32{}
	mpAcc := map[int32]int32{}
	for _, lt := range fs.Ctx.Lingers {
		// 施法者归属回填（设计块 D）：登记点 applyDotState 只冻结环境快照，
		// 施法者/技能 id 由 skillHandler 写进公式 scope 的 __caster/__skillid；
		// 这里首次 tick 回填到 LingerTick（回合引擎是这些字段的唯一写者，
		// 不依赖效果引擎改动）。
		if lt.Owner == 0 {
			if cid := lt.Scope["__caster"]; cid != 0 {
				lt.Owner = int32(cid)
			}
		}
		it := tickItem{lt: lt, rounds: lt.Rounds - 1}
		if lt.Formula != "" || lt.HealPctMax > 0 {
			if lt.RestoreMP {
				// 持续回蓝（镜天 desc「持续回复 (q+3273)/4 法力」）：5 行 + 15 iMpPercent
				if mp, maxMP, ok := fs.Ctx.MPInfoOf(lt.Target); ok && maxMP > 0 {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						cur := int64(mp) + int64(mpAcc[lt.Target])
						if cur < 0 {
							cur = 0
						}
						remain := cur + int64(v)
						if remain > int64(maxMP) {
							remain = int64(maxMP)
						}
						if eff := remain - cur; eff > 0 {
							it.val = int32(eff)
							mpAcc[lt.Target] += int32(eff)
							it.mpAbs = int32(remain)
							it.pct = battlePct(int32(remain), maxMP)
							it.hasVal = true
							it.mp = true
						}
					}
				}
			} else if lt.HealPctMax > 0 {
				// 按目标血量上限比例回血（玉虚 153070 请君入梦：每回合 10% 上限）。
				if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp >= 0 && maxHP > 0 {
					v := uint64(math.Round(float64(maxHP) * lt.HealPctMax))
					cur := int64(hp) + int64(hpAcc[lt.Target])
					if cur < 0 {
						cur = 0
					}
					remain := cur + int64(v)
					if remain > int64(maxHP) {
						remain = int64(maxHP)
					}
					effective := remain - cur
					if effective > 0 {
						it.val = int32(effective)
						hpAcc[lt.Target] += int32(effective)
						it.pct = battlePct(int32(remain), maxHP)
						it.hasVal = true
						it.heal = true
					}
				}
			} else if lt.Heal {
				if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp >= 0 {
					v, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err == nil && v > 0 {
						// 圣巫（132090）施法侧输出加成：HOT 也吃"所有治疗效果
						// +50%"——按 LingerTick.Owner 查施法者状态，与 emitHeal
						// 同参数 out_heal_bonus_pct（禁止 traits 写法）。
						if lt.Owner != 0 {
							for _, st := range fs.Ctx.StatesOf(lt.Owner) {
								if bonus, ok2 := stateParamFloat(st.Params, "out_heal_bonus_pct"); ok2 && bonus > 0 {
									v = uint64(int64(v) * (100 + int64(bonus)) / 100)
								}
							}
						}
						cur := int64(hp) + int64(hpAcc[lt.Target])
						if cur < 0 {
							cur = 0
						}
						remain := cur + int64(v)
						if remain > int64(maxHP) {
							remain = int64(maxHP)
						}
						// 有效回血量（满血 → 0）：用户口径 2026-12-03——满血时 HOT
						// 不再显示治疗量（雨泽咒/露华引每回合不再对满血目标弹数字），
						// 状态续期 50 行不受影响。
						effective := remain - cur
						if effective > 0 {
							it.val = int32(effective)
							hpAcc[lt.Target] += int32(effective)
							it.pct = battlePct(int32(remain), maxHP)
							it.hasVal = true
							it.heal = true
							// 化魄（132080）条件②：HOT 也算有效治疗，按 Owner
							// 累计实际回血量（满血不累计），回合末 settleHealAcc 结算。
							if lt.Owner != 0 {
								for _, sid := range fs.Ctx.PassivesOf(lt.Owner) {
									if len(sid) >= 6 && sid[:6] == "132080" {
										fs.Ctx.AddHealAcc(lt.Owner, effective)
										break
									}
								}
							}
							// 河洛 121040 溯源第三段（desc「如果第二次回血成功则己方
							// 除该单位之外血量百分比最少的单位回复相同气血」）：本跳
							// 确有有效回血才触发，同帧补一条等量治疗行。
							if lt.EchoLowestAlly {
								if tid, ev, epct, okE := echoLowestAllyTarget(fs, lt.Target, int32(effective)); okE {
									hpAcc[tid] += ev
									echoItems = append(echoItems, tickItem{
										lt:     LingerTick{Target: tid, Key: lt.Key, Heal: true},
										rounds: 1, val: ev, pct: epct, hasVal: true, heal: true,
									})
								}
							}
						}
						// 同帧回蓝（镜天 142070：heal_from_value + restore_mp_from_value
						// 共用同一条 Linger）——hp 行后紧跟 mp 行。
						if lt.MPFormula != "" {
							if mp, maxMP, ok2 := fs.Ctx.MPInfoOf(lt.Target); ok2 && maxMP > 0 {
								if mv, err2 := evalSkillExpr(lt.MPFormula, lt.Scope); err2 == nil && mv > 0 {
									cur := int64(mp) + int64(mpAcc[lt.Target])
									if cur < 0 {
										cur = 0
									}
									rm := cur + int64(mv)
									if rm > int64(maxMP) {
										rm = int64(maxMP)
									}
									if eff := rm - cur; eff > 0 {
										it.mpVal = int32(eff)
										mpAcc[lt.Target] += int32(eff)
										it.mpAbs = int32(rm)
										it.mpPct = battlePct(int32(rm), maxMP)
										it.hasMp = true
									}
								}
							}
						}
					}
				}
			} else if hp, maxHP, ok := fs.Ctx.HPInfoOf(lt.Target); ok && hp > 0 && !fs.Ctx.HasState(lt.Target, "无敌") &&
				(lt.Key != "火种" || fireSeedHolderAlive(fs)) {
				// 圣巫无敌（132090）：desc"无敌"全免，DOT 每回合跳伤也拦。
				// 无敌时整段跳过（本跳伤害记 0、不进 convertItems），Rounds 仍由
				// 外层统一递减；不复用 emitDamage，避免暴击/重劫账本重复累计。
				v := int64(0)
				if base, ok := lt.Scope["__base"]; ok && base > 0 {
					v = int64(base)
				} else {
					x, err := evalSkillExpr(lt.Formula, lt.Scope)
					if err != nil {
						log.Printf("fight: tick 公式求值失败 target=%d state=%s: %v", lt.Target, lt.Key, err)
					}
					v = int64(x)
				}
				if v > 0 {
					if lt.Layers > 1 {
						v *= int64(lt.Layers)
					}
					if lt.Mult > 1 {
						v = int64(math.Round(float64(v) * lt.Mult))
					}
					if v > int64(skillMaxDamage) {
						v = int64(skillMaxDamage)
					}
					dmg := int32(v)
					hpAcc[lt.Target] -= dmg
					remain := int64(hp) + int64(hpAcc[lt.Target])
					if remain < 0 {
						remain = 0
					}
					it.val = dmg
					it.pct = battlePct(int32(remain), maxHP)
					it.hasVal = true
					// 实际跳伤累计（设计块 D 口径 A）：本跳伤害立即按 heal 段
					// ratio 结算转化治疗（不再等到期一次结——用户实测口径：
					// 每次回合末的持续伤害都应即时回复己方 30%）。
					it.lt.DealtTotal += int64(dmg)
					convertItems = append(convertItems, it)
				}
			}
		}
		// F 块取证日志（设计块 F 第 5 步，定位 327→654 翻倍 / 提前传染）：
		// 打印本跳全部输入输出——__base 冻结值、层数、递增乘数、剩余回合、
		// 本次跳伤。默认开启供 Lead 重编译复跑定位；定位完成后置 false 保留开关。
		if fightTickDebug {
			log.Printf("fight: [tickdbg] key=%s target=%d layers=%d mult=%.2f rounds=%d->%d base=%d dealt=%d heal=%v spread=%v instant=%v val=%d hasVal=%v",
				it.lt.Key, it.lt.Target, it.lt.Layers, it.lt.Mult,
				it.lt.Rounds, it.rounds, it.lt.Scope["__base"],
				it.lt.DealtTotal, it.lt.Heal, it.lt.Spread, lt.InstantSettled, it.val, it.hasVal)
		}
		items = append(items, it)
	}
	// 回响治疗行并入本跳（121040 第三段：同一帧内与主治疗一起下发）
	items = append(items, echoItems...)
	// 到期键集合（同键多项一起到期/共存续期——同键叠层属 M5，此处按键归并）	// 到期键集合（同键多项一起到期/共存续期——同键叠层属 M5，此处按键归并）
	type lingerKey struct {
		t int32
		k string
	}
	expired := map[lingerKey]bool{}
	for _, it := range items {
		if it.rounds <= 0 {
			expired[lingerKey{it.lt.Target, it.lt.Key}] = true
		}
	}
	if fightTickDebug && len(expired) > 0 {
		keys := make([]string, 0, len(expired))
		for k := range expired {
			keys = append(keys, fmt.Sprintf("%d/%s", k.t, k.k))
		}
		sort.Strings(keys)
		log.Printf("fight: [tickdbg] expired=%v", keys)
	}
	plan := CastPlan{CasterID: fs.Ctx.Lingers[0].Target, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{}}, Tick: true} // CasterID 仅过日志/占位，不上线（ComposeTick 不消费：无 11/12/13）
	g := &plan.Groups[0]
	for _, it := range items { // 跳伤/跳血行：4 行 + 15 血条（hit=true 进 3 受击）
		if it.hasVal {
			v := -it.val
			if it.heal || it.mp {
				v = it.val
			}
			kind, prop := "hp", "iHpPercent"
			if it.mp {
				kind, prop = "mp", "iMpPercent"
			}
			g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: v, Kind: kind, Hit: true})
			if it.mp { // 回蓝先发绝对值，再发百分比（成对）
				g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iMp", Value: it.mpAbs})
			}
			g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: prop, Value: it.pct})
			// 与 heal 同帧的回蓝行（镜天：每回合 hp 行 + mp 行各一条）
			if it.hasMp {
				g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: it.mpVal, Kind: "mp", Hit: true})
				g.Percents = append(g.Percents,
					PercentRow{Target: it.lt.Target, Prop: "iMp", Value: it.mpAbs},
					PercentRow{Target: it.lt.Target, Prop: "iMpPercent", Value: it.mpPct},
				)
			}
		}
	}
	// 破甲层数推进（111040 desc「每回合增加1层，最多5层」）：每回合 +1 层，
	// max_layers 封顶；攻击力加成 = 基础攻击*5%*层数，重发 15 与 52，否则
	// 客户端只有首层数值、层数不涨。
	for _, it := range items {
		if !it.lt.LayerUp || expired[lingerKey{it.lt.Target, it.lt.Key}] {
			continue
		}
		st := fs.Ctx.FindState(it.lt.Target, it.lt.Key)
		if st == nil {
			continue
		}
		maxL := int32(5)
		// dot 的每回合 +1 层（钻心蛊）：上限由登记时写入 LayerCap（= 最大持续
		// 回合数），层数同时回填到 Linger——跳伤 = 基值 × 层数，本回合用的是
		// 涨层之前的旧值，所以第 1 跳 1 倍、第 2 跳 2 倍……第 6 跳 6 倍。
		if it.lt.LayerCap > 0 {
			maxL = it.lt.LayerCap
		} else if v, ok := effInt(st.Params, "max_layers"); ok && v > 0 {
			maxL = v
		}
		if st.Layers < maxL {
			st.Layers++
		}
		if base, ok := effInt(st.Params, "__base_atk"); ok && base > 0 {
			v := int32(math.Round(float64(base) * 0.05 * float64(st.Layers)))
			if st.Attrs == nil {
				st.Attrs = map[string]int32{}
			}
			st.Attrs["iAttack"] = v
			g.Percents = append(g.Percents, PercentRow{Target: it.lt.Target, Prop: "iAttack", Value: v})
		}
		if wire, ok := config.StatusWireKey(it.lt.Key); ok {
			g.Addons = append(g.Addons, AddonRow{Target: it.lt.Target, Key: wire, Params: []int32{st.Layers}})
		}
	}
	// 每跳转化治疗（星落 30% 口径）：本回合末每一次持续伤害都即时按 heal 段
	// ratio 回复己方血量最少单位（用户实测口径："回合末也要回复己方血量"）；
	// 施放回合的即时首跳已由施放时 heal 段结算，两处相加即「直接+持续伤害
	// 的 30%」。治疗目标按 heal 段声明解析（count:1，血量百分比最低的 1 个）。
	for _, it := range convertItems {
		if amount := svc.dotConvertHeal(fs, g, it.lt, int64(it.val)); amount > 0 && fightTickDebug {
			log.Printf("fight: [tickdbg] 本跳转化 key=%s target=%d dmg=%d heal=%d",
				it.lt.Key, it.lt.Target, it.val, amount)
		}
	}
	type renewal struct {
		t, rounds int32
		k         string
	}
	var renewals []renewal
	seen := map[lingerKey]int{}
	for _, it := range items { // 存活项续期 50（同键多项取最大剩余回合）
		if it.lt.LayerUp { // 破甲常驻：不按回合续期（避免客户端显示 99 回合）
			continue
		}
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] {
			continue
		}
		if i, ok := seen[k]; ok {
			if it.rounds > renewals[i].rounds {
				renewals[i].rounds = it.rounds
			}
			continue
		}
		seen[k] = len(renewals)
		renewals = append(renewals, renewal{t: it.lt.Target, k: it.lt.Key, rounds: it.rounds})
	}
	cleared := map[lingerKey]bool{}
	for _, it := range items { // 到期项 51 清除行（同键去重；无映射跳行）
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] && !cleared[k] {
			cleared[k] = true
			// 逆境归还（112030/112040 desc「逆境状态消失时，归还所扣除法力值的
			// 一半」）：drain 时把吞噬量的一半写进结算参数，到期与 51 同帧回蓝。
			if st := fs.Ctx.FindState(it.lt.Target, it.lt.Key); st != nil {
				if rf, ok := effInt(st.Params, "refund_mp"); ok && rf > 0 {
					if cur, mx, ok2 := fs.Ctx.MPInfoOf(it.lt.Target); ok2 && mx > 0 {
						add := int32(rf)
						if cur+add > mx {
							add = mx - cur
						}
						if add > 0 {
							pct := battlePct(cur+add, mx)
							g.Rows = append(g.Rows, EffectRow{Target: it.lt.Target, Value: add, Kind: "mp", Hit: true})
							g.Percents = append(g.Percents,
								PercentRow{Target: it.lt.Target, Prop: "iMp", Value: cur + add},
								PercentRow{Target: it.lt.Target, Prop: "iMpPercent", Value: pct},
							)
						}
					}
				}
			}
			if wire, ok := config.StatusWireKey(it.lt.Key); ok {
				g.Addons = append(g.Addons, AddonRow{Target: it.lt.Target, Key: wire, Clear: true})
			}
		}
	}
	// 到期传染（风魂 Spread）：给随机另一只活怪重新登记同名 dot（3 回合）
	spreadRows := []LingerTick{}
	for _, it := range items {
		if expired[lingerKey{it.lt.Target, it.lt.Key}] && it.lt.Spread && it.lt.Formula != "" {
			if fid := svc.randomAliveEnemy(fs, it.lt.Target); fid != 0 {
				// F 块取证日志（设计块 F 第 5 步）：传染登记点——"源还剩 4 回合
				// 就传染"的提前传染只能从这里或 expired 集合的判定差异产生。
				if fightTickDebug {
					log.Printf("fight: [tickdbg] spread key=%s from=%d(rounds=%d) to=%d rounds=3 dealt=%d",
						it.lt.Key, it.lt.Target, it.lt.Rounds, fid, it.lt.DealtTotal)
				}
				if wire, ok := config.StatusWireKey(it.lt.Key); ok {
					bt := int32(3)
					g.Addons = append(g.Addons, AddonRow{Target: fid, Key: wire, Bout: &bt})
				}
				scope := copyScope(it.lt.Scope)
				spreadRows = append(spreadRows, LingerTick{Target: fid, Key: it.lt.Key,
					Formula: it.lt.Formula, Rounds: 3, Scope: scope, Heal: it.lt.Heal,
					Owner: it.lt.Owner})
			}
		}
	}
	for _, r := range renewals { // 存活项续期 50（无映射跳行）
		if wire, ok := config.StatusWireKey(r.k); ok {
			bt := r.rounds
			g.Addons = append(g.Addons, AddonRow{Target: r.t, Key: wire, Bout: &bt})
		}
	}
	// 玉虚 151020 直线额外自燃：横/纵/斜任一直线上有 ≥3 个火种目标时，
	// 该直线上的所有存活目标再受一次同公式火伤（追加进本 tick 计划）。
	svc.appendFireLineBurns(fs, g)
	// 除秽每回合驱散：51 行随本 tick 计划下发，状态表写回在 castPlan 成功后
	dispelDone := svc.planPerTurnDispel(fs, g)
	if !svc.castPlan(sess, &plan, tables) {
		return nil // 组流失败：登记项原样保留，下回合重试
	}
	// 写回：移除到期项（状态表/控制标记/嘲讽同步清）、存活项递减后的剩余回合、
	// growth 递增后的乘数；登记传染项。
	kept := make([]LingerTick, 0, len(items)+len(spreadRows))
	for _, it := range items {
		k := lingerKey{it.lt.Target, it.lt.Key}
		if expired[k] {
			fs.Ctx.RemoveState(it.lt.Target, it.lt.Key)
			// 护盾（同袍 132110）自然到期撤池：状态只挂中心，池成员仍记全部；
			// 到期只撤池、不发雨泽咒（与"被打爆"的 breakPool 区分）。
			if pool := fs.Ctx.ShieldPool(it.lt.Key); pool != nil {
				expirePool(fs, pool, g)
			}
			if it.lt.Flag == FlagTaunted {
				// 嘲讽不经 traits 映射，到期显式清关系与标记
				fs.Ctx.ClearFlag(it.lt.Target, FlagTaunted)
				fs.Ctx.ClearTaunt(it.lt.Target)
			}
			// 状态表权威重算控制标记（2026-12-02）：修两类录像实证缺陷——
			// ① heal/buff 类 linger Flag 为空，镜天/雪衣 untargetable 到期不清
			//  （玩家永久不可被选中 → 敌方全员空过，18-59-07 回合 5-23 实证）；
			// ② 同键多 linger 叠加时旧者到期误清存活项标记。
			// RecomputeFlags 按（剩余状态 × 原语）重算，同标记的其它状态仍存活
			// 则保留标记（T4.6 遗留 TODO 收口的最终口径）。
			fs.Ctx.RecomputeFlags(it.lt.Target)
			continue
		}
		nk := it.lt
		nk.Rounds = it.rounds
		// 每回合 +1 层（钻心蛊）：层数写回 Linger，下一跳的伤害才按新层数结算
		// （本跳用的是涨层前的值，所以第 1 跳 1 倍、第 2 跳 2 倍……）。
		if nk.LayerUp && nk.LayerCap > 0 && nk.Layers < nk.LayerCap {
			nk.Layers++
		}
		if nk.Growth > 1 {
			if nk.Mult <= 1 {
				nk.Mult = nk.Growth
			} else {
				nk.Mult *= nk.Growth
			}
			// 递增档位封顶（用户口径 2026-12-15「最多叠加6层」）：乘数不得超过
			// Growth^(层数上限-1)，否则补发续期会让伤害无限翻倍。
			if nk.MaxMult > 0 && nk.Mult > nk.MaxMult {
				nk.Mult = nk.MaxMult
			}
		}
		kept = append(kept, nk)
	}
	kept = append(kept, spreadRows...)
	fs.Ctx.Lingers = kept
	// 除秽驱散真正落状态表（必须在 items 写回之后，否则被快照复活）
	for _, d := range dispelDone {
		fs.Ctx.RemoveState(d.target, d.key)
		fs.Ctx.RecomputeFlags(d.target)
	}
	// 80 变身还原：本回合到期的状态里如果有"变身来源"，把外形改回原样。
	// 客户端 set_resid 只改外观、不会自己恢复，所以还原也必须服务端下发。
	// 与状态到期同一个 tick 包里发，避免出现"状态没了但人还是变的"一帧。
	if len(expired) > 0 {
		e := &engine{ctx: fs.Ctx, g: g}
		for k := range expired {
			e.restoreShape(k.t)
		}
	}
	return &plan
}

// fightTickDebug 回合尾 DOT 跳伤取证日志开关（设计块 F 第 5 步）：打印每个
// Linger 的 key/target/layers/mult/rounds/__base、到期集合与传染登记点，用于
// 定位实战 "327→654 翻倍" 与 "风魂提前传染"。取证已完成（根因=挽歌叠层/层数
// 显示，见 22:43 真机验证），置 false 关闭；保留开关供后续复核。
var fightTickDebug = false

// fireSeedHolderAlive 场上是否有存活的 151020「火种」持有者。151020 desc：
// 「当你在场且非死亡状态，有火种的目标每回合会受到自燃伤害」——持有者阵亡
// 时火种不再跳伤（状态照常到期）。
func fireSeedHolderAlive(fs *BattleState) bool {
	for id := range fs.Ctx.positions {
		if hp, _, ok := fs.Ctx.HPInfoOf(id); ok && hp <= 0 {
			continue
		}
		ids, ok := fs.Ctx.SkillsOf(id)
		if !ok {
			continue
		}
		for _, sid := range ids {
			s := strconv.FormatUint(uint64(sid), 10)
			if len(s) >= 6 && s[:6] == "151020" {
				return true
			}
		}
	}
	return false
}

// appendFireLineBurns 玉虚 151020 直线额外自燃：按阵营内同为 5 列的网格
// （order → row/col），统计横向（同一行）、纵向（同一列）、两条斜线（r-c、
// r+c 相同）上的火种目标数；任一直线 ≥3 个火种目标时，该直线上的**所有
// 存活目标**追加一次同公式火伤（取该线上首个火种 Linger 的冻结公式/快照）。
// 行直接追加进本回合 tick 计划，走与 dot 跳伤相同的血行 + 15 血条口径。
func (svc *FightService) appendFireLineBurns(fs *BattleState, g *ActionGroup) {
	if g == nil || !fireSeedHolderAlive(fs) {
		return
	}
	type seedUnit struct {
		target  int32
		force   int32
		r, c    int
		formula string
		scope   map[string]uint64
	}
	seeds := []seedUnit{}
	for _, lt := range fs.Ctx.Lingers {
		if lt.Key != "火种" || lt.Formula == "" {
			continue
		}
		hp, _, ok := fs.Ctx.HPInfoOf(lt.Target)
		if !ok || hp <= 0 {
			continue
		}
		pos, ok := fs.Ctx.positions[lt.Target]
		if !ok {
			continue
		}
		r, c := fightRowCol(pos.order)
		seeds = append(seeds, seedUnit{target: lt.Target, force: pos.force, r: r, c: c,
			formula: lt.Formula, scope: lt.Scope})
	}
	if len(seeds) == 0 {
		return
	}
	// line key = "force/kind/value"（kind: r 横 / c 纵 / d 主斜 r-c / a 副斜 r+c）
	lines := map[string][]seedUnit{}
	for _, sd := range seeds {
		pre := strconv.FormatInt(int64(sd.force), 10) + "/"
		lines[pre+"r/"+strconv.Itoa(sd.r)] = append(lines[pre+"r/"+strconv.Itoa(sd.r)], sd)
		lines[pre+"c/"+strconv.Itoa(sd.c)] = append(lines[pre+"c/"+strconv.Itoa(sd.c)], sd)
		lines[pre+"d/"+strconv.Itoa(sd.r-sd.c)] = append(lines[pre+"d/"+strconv.Itoa(sd.r-sd.c)], sd)
		lines[pre+"a/"+strconv.Itoa(sd.r+sd.c)] = append(lines[pre+"a/"+strconv.Itoa(sd.r+sd.c)], sd)
	}
	// 已累计扣减（含本次 tick 已产出的 dot 行），保证 15 血条按累计后血量算。
	acc := map[int32]int32{}
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Value < 0 {
			acc[r.Target] += -r.Value
		}
	}
	for key, list := range lines {
		uniq := map[int32]bool{}
		for _, sd := range list {
			uniq[sd.target] = true
		}
		if len(uniq) < 3 {
			continue
		}
		var force int32
		var kind string
		var lineVal int
		parts := strings.Split(key, "/")
		if len(parts) != 3 {
			continue
		}
		fv, errF := strconv.Atoi(parts[0])
		lv, errL := strconv.Atoi(parts[2])
		if errF != nil || errL != nil {
			continue
		}
		force, kind, lineVal = int32(fv), parts[1], lv
		proto := list[0]
		v64, err := evalSkillExpr(proto.formula, proto.scope)
		if err != nil || v64 == 0 {
			continue
		}
		if v64 > skillMaxDamage {
			v64 = skillMaxDamage
		}
		for id, pos := range fs.Ctx.positions {
			if pos.force != force {
				continue
			}
			hp, maxHP, ok := fs.Ctx.HPInfoOf(id)
			if !ok || hp <= 0 || maxHP <= 0 || fs.Ctx.HasState(id, "无敌") {
				continue
			}
			r, c := fightRowCol(pos.order)
			on := false
			switch kind {
			case "r":
				on = r == lineVal
			case "c":
				on = c == lineVal
			case "d":
				on = r-c == lineVal
			case "a":
				on = r+c == lineVal
			}
			if !on {
				continue
			}
			acc[id] += int32(v64)
			remain := hp - acc[id]
			if remain < 0 {
				remain = 0
			}
			g.Rows = append(g.Rows, EffectRow{Target: id, Value: -int32(v64), Kind: "hp", Hit: true})
			g.Percents = appendHPWire(g.Percents, id, int32(remain), battlePct(int32(remain), maxHP))
		}
	}
}

// tickVxTianleiShield 玉虚 152070 天雷噬法：每 4 回合获得一个金光神盾，被控制
// （FlagNoAct）时不发动；吸收量按**角色实际学习的 152040 金光神盾等级公式**
// 计算（未学回落该组最高档）。盾持续 3 回合（desc 未写，与同袍 132110 同口径）。
func (svc *FightService) tickVxTianleiShield(sess *session, tables *fightpkg.FightTables) {
	fs := sess.getBattle()
	if fs.Turn.Load()%4 != 0 {
		return
	}
	holders := fs.Ctx.HoldersOfPassive("152070")
	if len(holders) == 0 {
		return
	}
	plan := CastPlan{CasterID: holders[0], SkillID: tickShellSkillID,
		Groups: []ActionGroup{{}}, Tick: true}
	g := &plan.Groups[0]
	applied := false
	for _, fid := range holders {
		if fs.Ctx.HasFlag(fid, FlagNoAct) {
			continue
		}
		if hp, _, ok := fs.Ctx.HPInfoOf(fid); ok && hp <= 0 {
			continue
		}
		attrs, ok := fs.Ctx.AttrsOf(fid)
		if !ok {
			continue
		}
		eng := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{
			Caster: fid, SkillID: "152070", Scope: copyScope(attrs)}}
		expr, ok := eng.knownSkillFormulaExpr(fid, "152040")
		if !ok {
			log.Printf("fight: [天雷噬法] fid=%d 无可用 152040 公式，跳过本次给盾", fid)
			continue
		}
		def := Effect{Type: "shield", Params: map[string]any{
			"state":           "金光神盾",
			"absorb_formula":  expr,
			"turns":           float64(3),
			"heal_pct_on_end": float64(50),
			"target":          map[string]any{"side": "self"},
		}}
		if err := eng.applyShield(def); err != nil {
			log.Printf("fight: [天雷噬法] fid=%d 给盾失败: %v", fid, err)
			continue
		}
		applied = true
	}
	if !applied {
		return
	}
	if svc.castPlan(sess, &plan, tables) {
		return
	}
	// 组流失败：撤回已写入的状态/池/Linger（与 tick 同进退）。
	for _, fid := range holders {
		fs.Ctx.RemoveState(fid, "金光神盾")
	}
	fs.Ctx.RemoveShieldPool("金光神盾")
	kept := fs.Ctx.Lingers[:0]
	for _, lt := range fs.Ctx.Lingers {
		if lt.Key == "金光神盾" {
			continue
		}
		kept = append(kept, lt)
	}
	fs.Ctx.Lingers = kept
}

// dotConvertHeal DOT 到期转化治疗（星落 30% 口径 A，设计块 D）：
// 该 DOT 到期最后一跳时，按**施放技能 heal 段的 ratio** 对 tick 累计跳伤
// （lt.DealtTotal）结算一次转化治疗，追加 4 正行 + 15 iHpPercent 到 tick 组 g。
// 治疗目标按 heal 段目标声明解析（数据 count:1 = 血量百分比最低的 1 个己方），
// 出任何一环缺失（无施法者/无技能/无 ratio/无目标）都返回 0 不产行。
// 返回实际治疗量（0=无转化）。
func (svc *FightService) dotConvertHeal(fs *BattleState, g *ActionGroup, lt LingerTick, dmg int64) int64 {
	if dmg <= 0 || lt.Owner == 0 || lt.Scope == nil {
		return 0
	}
	sid := lt.Scope["__skillid"]
	if sid == 0 {
		return 0
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return 0
	}
	skillID := strconv.FormatUint(sid, 10)
	var ratio float64
	var spec *targetSpec
	found := false
	for _, def := range data.EffectDefsOf(skillID) {
		if def.Type != "heal" {
			continue
		}
		r, ok := effFloat(def.Params, "ratio")
		if !ok || r <= 0 {
			continue
		}
		ratio = r
		if m, ok := def.Params["target"].(map[string]any); ok {
			spec = parseTargetSpec(m)
		}
		found = true
		break
	}
	if !found {
		return 0
	}
	amount := int64(math.Round(float64(dmg) * ratio))
	if amount <= 0 {
		return 0
	}
	targets := resolveTargets(fs.Ctx, spec, lt.Owner, 0, 0)
	if len(targets) == 0 {
		return 0
	}
	// 单目标结算（heal 段 count:1 口径）：数据缺 count 时也只治排序首位，
	// 不放大成"每个己方各发全额"（实测 392→两个单位各 392 的缺陷口径）。
	e := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{Caster: lt.Owner, SkillID: skillID}}
	// 转化治疗不是「主动治疗技能」：满血时也保留行（用户口径 2026-12-03 只约束
	// 主动治疗不弹数字），落库由 applyPlan 上限钳制防溢出。
	return e.emitHeal(targets[0], amount, false)
}

// randomAliveEnemy 随机一只与 exclude 不同的活怪（风魂传染用）；保护单位不入选。
func (svc *FightService) randomAliveEnemy(fs *BattleState, exclude int32) int32 {
	cands := []int32{}
	for _, e := range fs.Enemies {
		if e.ID != exclude && e.HP > 0 && !e.Protected {
			cands = append(cands, e.ID)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}
