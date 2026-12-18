package fs2server

// fighteffect_damage.go —— 伤害结算、护盾与保命（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
)

// ---------- 咽喉：伤害 ----------

// emitDamage 伤害咽喉（普攻/技能/AOE/dot 跳伤/爆炸/敌方反击共用）：
// 免疫 → 吸收池/减伤（含护持转移）→ 受击易伤 → 太上法身耗蓝 → 血行 + 血条。
// 返回实际落到血上的伤害（0 = 被免/吸完；供星落 ratio 回合统计）。
func (e *engine) emitDamage(target int32, amount int64, physical bool) int64 {
	if amount <= 0 {
		return 0
	}
	// 场景物件命中记账（冰冻岐山火堆）：先记账再走免疫/减伤——火堆不无敌，
	// 但即便将来给物件挂无敌，玩家「打了火堆」这件事也该算数。
	if e.ctx != nil {
		e.ctx.NoteObjectHit(target)
	}
	// ① 无敌（圣巫 buff）：全免
	if e.ctx.HasState(target, "无敌") {
		return 0
	}
	dmg := amount
	// 玄关机制减伤（设计 §9 OnBeforeDamage）：阵眼/同命锁链。只对敌方目标生效。
	dmg = e.mechIncomingDamage(target, dmg)
	// ①½ 暴击掷骰（设计 §6.5）：物理/法术分轨取攻击者暴击率，命中
	// ×(基础倍率 + 程度/100)；放大后进易伤/吸收（先放大后减免，口径注记）。
	crit := false
	if e.baojiRollWithBonus(e.env.Caster, physical, e.critBonus) {
		crit = true
		dmg = dmg * (e.critBaseDamagePct() + e.baojiDegreePct(e.env.Caster, physical)) / 100
		// ①¾ 抗暴击减伤（iKangWuliBaoji / iKangFashuBaoji）：客户端面板权威公式
		//   「被物理暴击时能够减免 X% 的伤害」，X% = value/10
		// 出处 panel/main/detail_prop_panel.lua.dec 的 iKangWuliBaoji 分支。
		// 只在**本次判定为暴击**时生效（非暴击不吃抗暴击），与文本一致。
		kangKey := "iKangWuliBaoji"
		if !physical {
			kangKey = "iKangFashuBaoji"
		}
		if kang, ok := e.ctx.AttrOf(target, kangKey); ok && kang > 0 {
			reduce := int64(kang) / 10
			if reduce > maxKangBaojiPct {
				reduce = maxKangBaojiPct
			}
			if reduce > 0 {
				dmg = dmg * (100 - reduce) / 100
				if dmg < 1 {
					dmg = 1
				}
			}
		}
	}
	// ② 受击易伤（吸血蛊 +20%）
	for _, s := range e.ctx.StatesOf(target) {
		if v, ok := stateParamFloat(s.Params, "vulnerable"); ok && v > 0 {
			dmg = dmg * (100 + int64(v)) / 100
		}
	}
	// ②½ 通用防御/抗性减伤（统一线性基准，2026-12-09 用户拍板）：
	// 玄关敌方 / 灵兽 / 玩家三套体系共用同一条公式 —— 玄关敌方防御数值已在
	// xuanguan_enemy_rules.json 按等效减伤重标定到新基准，玩家/灵兽用客户端
	// 原生面板值。公式：减伤% = 属性值×100/basis（0~20000 → 0~100%），封顶 75%
	// （damageReduction 配置段，缺失时启动报错）。双曲线旧口径
	// dmg×2000/(2000+def) 已废弃 —— 它只对敌方曲线（def≤1600）校准过，
	// 灵兽 def 2000~5000 会吃到 53~71% 减伤，严重失衡。
	if physical {
		if def, ok := e.ctx.AttrOf(target, "iDefence"); ok && def > 0 {
			if r := DamageReductionPct(def); r > 0 {
				dmg = dmg * (100 - r) / 100
			}
		}
	} else if kang, ok := e.ctx.AttrOf(target, "iFashuKangxing"); ok && kang > 0 {
		if r := DamageReductionPct(kang); r > 0 {
			dmg = dmg * (100 - r) / 100
		}
	}
	if dmg < 1 {
		dmg = 1
	}
	// ③ 吸收池（同袍/蚩尤之力/长生散：按池吸；苦行：减免计入池耗）
	// ②¾ 物理免疫 / 破防（iWuliMianyi / iWuliPofang）：客户端面板权威公式
	//   rate% = value^0.667 × 100 / (iGrade×1.5 + 20)
	// 出处 panel/main/detail_prop_panel.lua.dec：
	//   iWuliMianyi「受到物理伤害时，能够减免 X% 的物理伤害」
	//   iWuliPofang 「面对同等级敌人时，能够忽视对方 X% 的物理免疫」
	// iGrade 取**受击方**等级（两条描述都是相对承受方的能力口径）。
	//
	// 结算顺序：先取受击方免疫率，再按攻击者破防率折减，最后作用到伤害上。
	//   eff = 免疫率 × (1 - 破防率/100)
	// 破防只「忽视免疫」，不直接增伤——对方没有物理免疫时破防无收益，
	// 与面板文本「忽视对方的物理免疫」严格一致。
	if physical {
		mi, hasMI := e.ctx.AttrOf(target, "iWuliMianyi")
		if hasMI && mi > 0 {
			grade, _ := e.ctx.AttrOf(target, "iGrade")
			rate := pofangMianyiRate(mi, grade)
			// 攻击者破防：同样以受击方等级代入（面板口径「同等级敌人」）
			if po, ok := e.ctx.AttrOf(e.env.Caster, "iWuliPofang"); ok && po > 0 {
				pierce := pofangMianyiRate(po, grade)
				if pierce > 0 {
					rate = rate * (100 - pierce) / 100
				}
			}
			if rate > 0 {
				dmg = dmg * (100 - rate) / 100
				if dmg < 1 {
					dmg = 1
				}
			}
		}
	}
	// ②⅞ 全抗减伤（iQuankang）：对**物理与法术**同时生效的通用减免。
	// 客户端 data_prop_rule 只给了属性名（全抗），无独立公式；沿用同族
	// 减伤属性的换算 value^0.667 × 100 / (iGrade×1.5 + 20)
	// （iWuliMianyi / iFashuKangxing 同口径），保证三条减伤曲线量级一致。
	// 与物理免疫叠加时先后相乘，不会互相覆盖。
	if qk, ok := e.ctx.AttrOf(target, "iQuankang"); ok && qk > 0 {
		grade, _ := e.ctx.AttrOf(target, "iGrade")
		if rate := pofangMianyiRate(qk, grade); rate > 0 {
			dmg = dmg * (100 - rate) / 100
			if dmg < 1 {
				dmg = 1
			}
		}
	}
	dmg = e.absorbAndReduce(target, dmg, physical)
	if dmg <= 0 {
		return 0
	}
	// ④¼ 绝境（九黎 133090）：使会把目标血量打到 20% 以下的伤害**整次失效**
	// （desc「使一个会让你血量下降到20%的伤害失效」，基线 _dmg=0）。内置 CD 8/7/6。
	if e.tryJueJing(target, dmg) {
		return 0
	}
	// ④½ 神明（九黎 133110）：减免 25% 所受伤害（基线 _dmg=int(_dmg*0.75)）。
	// 顺序对齐基线：吸收/护持/苦行 → 绝境 → 神明（神明最后作用于剩余伤害）。
	dmg = e.shenMingDamage(target, dmg)
	if dmg <= 0 {
		return 0
	}
	// ④⅓ 日月逆行（玉虚 152010）：2 回合内受到的伤害转嫁给指定目标，
	// 累计不超过上限；转嫁后自身不再掉血（超出上限的部分仍由自己承担）。
	if dmg > 0 && e.redirectDepth < 2 {
		dmg = e.transferByRiyue(target, dmg, physical)
		if dmg <= 0 {
			return 0
		}
	}
	// ④ 太上法身（161070 熄灭：受击耗蓝不耗血）：「直到法力剩余 1/3」——
	// 法力仍 > 上限 1/3 时整段伤害转法力损耗；跌破 1/3 时状态立即失效并
	// 恢复正常扣血（旧实现法力打空后整段伤害消失且状态永不去除）。
	if e.ctx.HasState(target, "太上法身") {
		if mp, maxMP, ok := e.ctx.MPInfoOf(target); ok && maxMP > 0 && int64(mp)*3 > int64(maxMP) {
			lost := dmg
			if lost > int64(mp) {
				lost = int64(mp)
			}
			if lost > 0 {
				e.emitMP(target, -lost)
			}
			return lost
		}
		e.removeStateRows(target, "太上法身")
	}
	// ④½ 通用法力抵伤（545 化灵「受到攻击时 X% 几率用法力代替气血消耗，每 1 点
	// 法力替换 2 气血，法力最多损耗到上限 20%」）：状态携带 mp_shield_ratio /
	// mp_shield_floor_pct / __mp_shield_chance（挂状态时固化），数据驱动。
	if dmg > 0 {
		if cover := e.applyMPShield(target, dmg); cover > 0 {
			dmg -= cover
			if dmg <= 0 {
				return 0
			}
		}
	}
	// ⑤½ 保佑（状态致死保护，618/619 desc「能够抵御1次致死的伤害」）：通用
	// trait lethal_guard_once——致死伤害钳到剩 1 血并消耗该状态。
	dmg = e.clampByLethalGuard(target, dmg)
	// ⑤ 不屈（被动免死）：致死伤害钳到剩 1 血
	dmg = e.clampByBuqu(target, dmg)
	if dmg <= 0 {
		return 0
	}
	// ⑥ 血行 + 血条（组内已累计口径）
	e.env.DealtTotal += dmg
	delta := -int32(dmg)
	cur, pct, ok := e.hpAfter(target, delta)
	if !ok {
		return 0
	}
	e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: delta, Kind: "hp", Hit: true, Crit: crit})
	e.g.Percents = appendHPWire(e.g.Percents, target, cur, pct)
	// 击杀上下文（654/655 追杀「法术技能杀死单位后」）：pct=0 即本次伤害
	// 把目标打到 0，广播给 hit 触发的 cond=kill 消费；不屈/保佑已钳到 1 血
	// 时 pct>0，不算击杀，与客户端演绎一致。
	if pct == 0 {
		e.env.TriggerKilled = true
	}
	// ⑥¾ 狂血（九黎 133020）：被暴击时提高气血上限（=回复量）并回复气血。
	// 放在血行之后：先落本次伤害，再回血，行序与客户端演绎一致。
	if crit {
		e.applyKuangXue(target)
	}
	// ⑥½ 重劫账本（九黎 131110 被动）：目标带「重劫」状态时累计本次直接伤害，
	// 回合末由 settleChongjie 按冻结比例追加一次。放在血量行之后是为了只记
	// 实际造成的伤害（减伤/护盾/无敌之后），与 desc「受到的所有伤害」一致。
	if e.ctx.HasState(target, "重劫") {
		e.ctx.AddChongjieDmg(target, dmg)
	}
	// ⑥¾ 玉虚 153070 请君入梦：昏睡目标受到任意伤害立即醒来——移除状态与
	// 回合回血，之后不再昏睡/回血；本次伤害照常结算。
	e.wakeOnDamage(target)
	// ⑥⅘ 玉虚 151050 瞬息风雷：暴击后消耗持有者身上的暴击加成状态，并由
	// 被动持有者为自身+随机己方单位重新挂 5 回合加成。
	if crit {
		e.consumeCritBuff(e.env.Caster)
		e.triggerShunxi(e.env.Caster)
	}
	// ⑥⅚ 玉虚 152110 九转玄功：血量 ≤10% 触发 2 回合受击回血；线性回复
	// （10% 血时 M/2，0% 血时 M），2 回合累计不超过 M。
	e.handleJiuzhuan(target, pct)
	// ⑥⅙ 元清散（163040）：desc「此状态下的目标每次施放技能或者受击会回复
	// (强地+常数)*0.3 气血，受击回血效果每回合最多发动 3 次」——受击侧在此
	// 结算（施放侧在 castPlan 收尾）；公式与属性快照挂状态时冻结。
	if st := e.ctx.FindState(target, "元清散"); st != nil {
		if expr, ok := effString(st.Params, "on_hit_heal_formula"); ok && expr != "" {
			maxN := int32(3)
			if n, ok2 := effInt(st.Params, "on_hit_heal_max"); ok2 && n > 0 {
				maxN = n
			}
			if e.ctx.HitHealCount(target) < maxN {
				var scope map[string]uint64
				if sc, ok3 := st.Params["__scope"].(map[string]uint64); ok3 {
					scope = copyScope(sc)
				}
				if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
					e.emitHeal(target, int64(v), true)
					e.ctx.IncHitHealCount(target)
				}
			}
		}
	}
	// ⑥⅞ 迷惑（河洛 123070）：desc「目标每次受到非持续伤害该状态释放一次，
	// 每次释放都会给目标造成风伤害，最多释放3次」。emitDamage 只在非持续伤害
	// 路径调用（DOT tick 直接构行），此处逐次追加一条独立伤害行，不递归走
	// emitDamage（避免再触发减伤/被动导致连锁）。
	if st := e.ctx.FindState(target, "迷惑"); st != nil {
		if expr, ok := effString(st.Params, "on_hit_damage_formula"); ok && expr != "" {
			maxN := int32(3)
			if n, ok2 := effInt(st.Params, "max_triggers"); ok2 && n > 0 {
				maxN = n
			}
			if st.Triggers < maxN {
				var scope map[string]uint64
				if sc, ok3 := st.Params["__scope"].(map[string]uint64); ok3 {
					scope = copyScope(sc)
				}
				if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
					if hp, _, ok2 := e.ctx.HPInfoOf(target); ok2 && hp > 0 {
						d := int64(v)
						if d > int64(hp) {
							d = int64(hp)
						}
						if cur2, pct2, ok3 := e.hpAfter(target, -int32(d)); ok3 {
							e.g.Rows = append(e.g.Rows, EffectRow{Target: target, Value: -int32(d), Kind: "hp", Hit: true})
							e.g.Percents = appendHPWire(e.g.Percents, target, cur2, pct2)
							e.env.DealtTotal += d
							st.Triggers++
							if st.Triggers >= maxN {
								e.removeStateRows(target, "迷惑")
							}
						}
					}
				}
			}
		}
	}
	// 玄关机制受伤后（吸血/反击姿态）。
	e.mechAfterDamage(target, dmg, physical)
	// ⑦ 被动钩子（受击侧/攻击侧）
	e.passiveOnDamage(e.env.Caster, target, int32(dmg), physical, crit)
	return dmg
}

// applyMPShield 受击时法力抵伤（通用 545 化灵）。返回被法力抵消的伤害值。
// 状态参数：mp_shield_ratio（1 点法力抵多少气血）、mp_shield_floor_pct
// （法力保留下限%）、__mp_shield_chance（每次受击触发几率%，缺省恒触发）。
func (e *engine) applyMPShield(target int32, dmg int64) int64 {
	for _, st := range e.ctx.StatesOf(target) {
		ratioV, ok := effInt(st.Params, "mp_shield_ratio")
		if !ok || ratioV <= 0 {
			continue
		}
		if ch, ok := effFloat(st.Params, "__mp_shield_chance"); ok {
			if ch <= 0 || (ch < 100 && rand.Intn(100) >= int(ch)) {
				continue
			}
		}
		mp, maxMP, ok := e.ctx.MPInfoOf(target)
		if !ok || mp <= 0 {
			continue
		}
		floor := int64(0)
		if fp, ok := effFloat(st.Params, "mp_shield_floor_pct"); ok && fp > 0 && maxMP > 0 {
			floor = int64(maxMP) * int64(fp) / 100
		}
		usable := int64(mp) - floor
		if usable <= 0 {
			continue
		}
		needMP := (dmg + int64(ratioV) - 1) / int64(ratioV)
		if needMP > usable {
			needMP = usable
		}
		if needMP <= 0 {
			continue
		}
		e.emitMP(target, -needMP)
		cover := needMP * int64(ratioV)
		if cover > dmg {
			cover = dmg
		}
		return cover
	}
	return 0
}

// transferByRiyue 日月逆行伤害转嫁（玉虚 152010）。返回施法者实际承担的
// 剩余伤害：转移量 = min(本次伤害, 剩余上限)，扣减上限后通过一次独立伤害行
// 落到被转嫁目标；上限耗尽立即清状态。
func (e *engine) transferByRiyue(target int32, dmg int64, physical bool) int64 {
	// 转移账本挂在承伤者（施法者自己）的「日月逆行技能」上（riyuenixing_self）；
	// 被转嫁敌人身上的「日月逆行」只是客户端标记，无参数、不参与转移。
	const selfKey = "日月逆行技能"
	s := e.ctx.FindState(target, selfKey)
	if s == nil {
		return dmg
	}
	toF, okTo := stateParamFloat(s.Params, "__transfer_to")
	leftF, okLeft := stateParamFloat(s.Params, "__transfer_left")
	if !okTo || !okLeft || toF <= 0 || leftF <= 0 {
		return dmg
	}
	moved := dmg
	if moved > int64(leftF) {
		moved = int64(leftF)
	}
	if moved > 0 {
		e.redirectDepth++
		e.emitDamage(int32(toF), moved, physical)
		e.redirectDepth--
		s.Params["__transfer_left"] = leftF - float64(moved)
	}
	if float64(leftF)-float64(moved) <= 0 {
		e.removeStateRows(target, selfKey)
		e.ctx.RemoveLinger(target, selfKey)
		if to := int32(toF); to > 0 {
			e.removeStateRows(to, "日月逆行")
			e.ctx.RemoveLinger(to, "日月逆行")
		}
	}
	return dmg - moved
}

// wakeOnDamageStates 昏睡类状态键兜底：数据漏配 wake_on_damage 时仍能在受击后唤醒。
// info_fight_status 里「梦蝶」「请君入梦」的 desc 均为「此目标昏睡了」；「昏睡」
// 作为通用键一并覆盖。只作用于直接伤害（applyDamage 末尾），持续伤害不唤醒。
var wakeOnDamageStates = map[string]bool{"昏睡": true, "梦蝶": true, "请君入梦": true}

// wakeOnDamage 昏睡（请君入梦/梦蝶）受击唤醒：移除状态 + 回合回血 Linger + 控制标记。
func (e *engine) wakeOnDamage(target int32) {
	for _, s := range e.ctx.StatesOf(target) {
		if !stateParamBool(s.Params, "wake_on_damage") && !wakeOnDamageStates[s.Key] {
			continue
		}
		e.removeStateRows(target, s.Key)
		e.ctx.RemoveLinger(target, s.Key)
		return
	}
}

// consumeCritBuff 暴击后消耗「瞬息风雷」加成状态（desc：此状态在产生一个
// 暴击后消失）。
func (e *engine) consumeCritBuff(fid int32) {
	if e.ctx.HasState(fid, "瞬息风雷") {
		e.removeStateRows(fid, "瞬息风雷")
		e.ctx.RemoveLinger(fid, "瞬息风雷")
	}
}

// triggerShunxi 玉虚 151050 被动：造成暴击时，自己和一个随机己方单位获得
// 物理/法术暴击等级提高状态 5 回合。数值按被动技能等级 120/190/280/360。
func (e *engine) triggerShunxi(caster int32) {
	if caster == 0 || !e.hasPassive(caster, "151050") {
		return
	}
	lv := e.passiveLevel(caster, "151050")
	vals := []int64{120, 190, 280, 360}
	if lv < 1 || int(lv) > len(vals) {
		return
	}
	v := vals[lv-1]
	apply := func(fid int32) {
		if fid == 0 {
			return
		}
		e.applyState(fid, "瞬息风雷", 5, false, nil,
			map[string]int32{"iWuliBaoji": int32(v), "iFashuBaoji": int32(v)}, nil)
		e.ctx.AddLinger(LingerTick{Target: fid, Key: "瞬息风雷", Rounds: 5})
	}
	apply(caster)
	apply(e.randomAlly(caster))
}

// randomAlly 随机一个同阵营存活单位（不含自己）；找不到返回 0。
func (e *engine) randomAlly(caster int32) int32 {
	pos, ok := e.ctx.positions[caster]
	if !ok {
		return 0
	}
	var cands []int32
	for order := int32(1); order <= 15; order++ {
		fid, ok := e.ctx.FighterAt(pos.force, order)
		if !ok || fid == caster {
			continue
		}
		if hp, _, ok2 := e.ctx.HPInfoOf(fid); ok2 && hp > 0 {
			cands = append(cands, fid)
		}
	}
	if len(cands) == 0 {
		return 0
	}
	return cands[rand.Intn(len(cands))]
}

// handleJiuzhuan 玉虚 152110 九转玄功：
//   - 血量 ≤10%、未被控制、内置 CD 就绪 → 挂 2 回合「九转玄功」并进入 8 回合 CD；
//   - 状态存在时每次受击按当前血量百分比线性回血：
//     p=10% → M/2，p=0% → M；2 回合累计不超过 M。
func (e *engine) handleJiuzhuan(target int32, hpPct int32) {
	if target == 0 || !e.hasPassive(target, "152110") {
		return
	}
	if e.ctx.HasFlag(target, FlagNoAct) {
		return
	}
	if st := e.ctx.FindState(target, "九转玄功"); st != nil {
		capF, _ := stateParamFloat(st.Params, "__cap")
		leftF, _ := stateParamFloat(st.Params, "__left")
		if capF <= 0 || leftF <= 0 {
			return
		}
		p := float64(hpPct) / 100
		amount := capF / 2
		if p < 0.10 {
			amount += capF / 2 * (0.10 - p) / 0.10
		}
		if amount > leftF {
			amount = leftF
		}
		if amount >= 1 {
			e.emitHeal(target, int64(math.Round(amount)), false)
			st.Params["__left"] = leftF - math.Round(amount)
			if leftF-math.Round(amount) <= 0 {
				e.removeStateRows(target, "九转玄功")
				e.ctx.RemoveLinger(target, "九转玄功")
			}
		}
		return
	}
	if hpPct > 10 {
		return
	}
	if left, ok := e.ctx.CDLeft(target, "passive:152110"); ok && left > 0 {
		return
	}
	cap := e.knownSkillFormulaValue(target, "152110")
	if cap <= 0 {
		return
	}
	e.ctx.SetCD(target, "passive:152110", 8)
	e.applyState(target, "九转玄功", 2, false, nil, nil,
		map[string]any{"__cap": float64(cap), "__left": float64(cap)})
	e.ctx.AddLinger(LingerTick{Target: target, Key: "九转玄功", Rounds: 2})
}

// stateCaster 状态施加者（transfer_to_caster 专用）：受击时 engine.env.Caster 是
// **攻击者**，直接拿它回血会把转移治疗发给敌人（真机 2026-12-03 录像
// `4,900002,262`——护持转血回给了攻击的怪）。applyBuffDebuff 挂状态时把施放者
// 冻结进 state.Params["__caster"]，这里优先取它。
func (e *engine) stateCaster(s *activeState) int32 {
	if s != nil {
		if v, ok := stateParamFloat(s.Params, "__caster"); ok && v > 0 {
			return int32(v)
		}
	}
	return e.env.Caster
}

// absorbAndReduce 吸收池与减伤扣减（③）：护持减免转移施法者回血；苦行/护盾池
// 按序消耗，池空触发状态终结（51 + on_break_rain）。
func (e *engine) absorbAndReduce(target int32, dmg int64, physical bool) int64 {
	// 池来源两条：①目标自身状态对应的池（原口径）；②shared 池的成员资格
	// （同袍 132110：状态只挂中心给客户端画一个罩子，但 desc 是"吸收覆盖
	// 范围内所有伤害"，非中心成员挨打也要走同一个池）。按 key 去重，中心
	// 同时命中两条时只吸收一次。
	type poolRef struct {
		pool *shieldPool
		st   *activeState // 成员补入时为 nil（无自身状态，只走吸收池型）
	}
	seen := map[string]bool{}
	refs := make([]poolRef, 0, 2)
	for _, s := range e.ctx.StatesOf(target) {
		pool := e.ctx.ShieldPool(s.Key)
		if pool == nil || seen[s.Key] {
			continue
		}
		seen[s.Key] = true
		refs = append(refs, poolRef{pool: pool, st: s})
	}
	for key, pool := range e.ctx.ShieldPools() {
		if pool == nil || seen[key] || !pool.Members[target] {
			continue
		}
		seen[key] = true
		refs = append(refs, poolRef{pool: pool})
	}
	for _, ref := range refs {
		if dmg <= 0 {
			break
		}
		pool, s := ref.pool, ref.st
		if pool.PhysicalOnly && !physical {
			continue // 蚩尤之力：免物理不免魔法
		}
		if pool.ReduceOnly {
			if s == nil {
				continue // 减免型需要状态参数，成员补入不参与
			}
			// 苦行：减免百分比（角色/灵兽异率），减免量计入合计池
			pct, okPct := stateParamFloat(s.Params, "reduce")
			if ut, isUnit := e.ctx.UnitOf(target); isUnit && ut == UnitSummon {
				if v, ok2 := stateParamFloat(s.Params, "reduce_pet"); ok2 {
					pct, okPct = v, true
				}
			}
			if !okPct || pct <= 0 {
				continue
			}
			reduced := dmg * int64(pct) / 100
			if reduced > pool.Amount {
				reduced = pool.Amount
			}
			if reduced <= 0 {
				continue
			}
			pool.Amount -= reduced
			pool.Absorbed += reduced
			dmg -= reduced
			e.emitShieldTip(pool, reduced) // 76：罩子吸收飘字（苦行无格子自动跳过）
			if pool.Amount <= 0 {
				e.breakPool(pool)
			} else {
				e.emitPoolParam(pool) // 52：更新客户端「免疫伤害量剩余」
			}
			continue
		}
		if s != nil {
			// 护持型（reduce + transfer_to_caster，无池）：减免一半转施法者回血
			if rv, ok := stateParamFloat(s.Params, "reduce"); ok && rv > 0 {
				reduced := dmg * int64(rv) / 100
				if reduced > dmg {
					reduced = dmg
				}
				dmg -= reduced
				// transfer_to_caster：减免的一半转施加者回血。基线 stub_login.py:6136
				// 明文守卫——caster==target 时不能回血（否则自挂护持=减免后全额回自己，
				// 等效 100% 免伤），只保留减免本身。
				if stateParamBool(s.Params, "transfer_to_caster") && reduced > 0 {
					caster := e.stateCaster(s) // 施加者，不是当前攻击者
					if caster != target {
						e.emitHeal(caster, reduced, true)
					}
				}
				continue
			}
		}
		// 吸收池型（同袍/蚩尤/长生散）
		if pool.Amount > 0 {
			absorbed := dmg
			if absorbed > pool.Amount {
				absorbed = pool.Amount
			}
			pool.Amount -= absorbed
			pool.Absorbed += absorbed
			dmg -= absorbed
			e.emitShieldTip(pool, absorbed) // 76：罩子吸收飘字（打爆那一次也发，显示最后吃掉的那截）
			if pool.Amount <= 0 {
				e.breakPool(pool)
			} else {
				e.emitPoolParam(pool) // 52：更新客户端「免疫伤害量剩余」
			}
		}
	}
	// ⑥ 无池减伤型（护持 133070）：状态带 reduce 但**没有吸收池**
	// （无 absorb_cap_formula → 不建池 → 上面的 refs 收集为空），旧实现里
	// reduce/transfer 分支永不可达 → 减伤与转移回血双双失效（133 保真 N1 P0）。
	// 全仓 reduce 只出现在 133030（有池，走上面）与 133070（无池，走这里）。
	if dmg > 0 {
		for _, s := range e.ctx.StatesOf(target) {
			if e.ctx.ShieldPool(s.Key) != nil {
				continue // 有池状态已在上面的 refs 处理，避免双算
			}
			// 护主（771/772 desc「主人降低 X% 伤害，施术者将受到 Y% 伤害」）：
			// 通用代受原语——目标减免 share_to_caster_pct%，减免量作为伤害
			// 打给挂状态的施术者（不是回血，区别于 transfer_to_caster）。
			if share, ok := stateParamFloat(s.Params, "share_to_caster_pct"); ok && share > 0 {
				caster := e.stateCaster(s)
				if caster != 0 && caster != target {
					part := dmg * int64(share) / 100
					if part > dmg {
						part = dmg
					}
					if part > 0 {
						dmg -= part
						e.emitDamage(caster, part, physical) // 施术者承担（走咽喉：受击易伤/池/不屈照常）
					}
				}
			}
			// 固定值减伤（河洛 121020 水镜：desc「受到伤害时会减免固定值，最多
			// 5 次」）。数值按施加者属性冻结的 __scope 求值，触发次数记在状态上；
			// 达上限后清状态（消失回血量 desc 未给，当前不补血）。
			if expr, ok := s.Params["reduce_value_formula"].(string); ok && expr != "" {
				maxTrig := int32(0)
				if v, ok2 := s.Params["max_triggers"].(float64); ok2 {
					maxTrig = int32(v)
				}
				if maxTrig <= 0 || s.Triggers < maxTrig {
					scope, _ := s.Params["__scope"].(map[string]uint64)
					if v, err := evalSkillExpr(expr, copyScope(scope)); err == nil && v > 0 {
						reduced := int64(v)
						if reduced > dmg {
							reduced = dmg
						}
						dmg -= reduced
						s.Triggers++
						if maxTrig > 0 && s.Triggers >= maxTrig {
							e.removeStateRows(target, s.Key)
						}
					}
				}
				if dmg <= 0 {
					break
				}
				continue
			}
			rv, ok := stateParamFloat(s.Params, "reduce")
			if !ok || rv <= 0 {
				continue
			}
			reduced := dmg * int64(rv) / 100
			if reduced > dmg {
				reduced = dmg
			}
			dmg -= reduced
			// transfer_to_caster：减免的一半转施加者回血；自施放不回血（基线守卫）
			if stateParamBool(s.Params, "transfer_to_caster") && reduced > 0 {
				caster := e.stateCaster(s) // 施加者，不是当前攻击者
				if caster != target {
					e.emitHeal(caster, reduced, true)
				}
			}
			if dmg <= 0 {
				break
			}
		}
	}
	return dmg
}

// emitShieldTip 罩子吸收量飘字（76「同袍」蓝字）：只对**带格子坐标**的池发
// （88 挂过罩子的同袍），值 = 本次吸收量。位置用格子而不是单位，因为客户端
// do_skill_func.lua.dec:4570 按 force/order 取像素坐标；无格子的池（苦行按池
// 减免、蚩尤之力共享免物理）CellOrder=0，静默跳过。
func (e *engine) emitShieldTip(pool *shieldPool, absorbed int64) {
	if pool == nil || absorbed <= 0 || pool.CellOrder <= 0 {
		return
	}
	if pool.CellForce != 1 && pool.CellForce != 2 {
		return
	}
	e.g.Tips = append(e.g.Tips, TipRow{
		Force: pool.CellForce, Order: pool.CellOrder, Value: int32(absorbed),
	})
}

// emitPoolParam 池消耗后重发 52 状态属性：客户端 desc_ex 用 param_list 显示
// 「免疫伤害量剩余：%s」（苦行 kuxing / 同袍 tongpao 的表已配），让玩家看到
// 护盾/免伤总量还剩多少。只发给**挂状态的目标**（shared 池只挂中心），池未破。
func (e *engine) emitPoolParam(pool *shieldPool) {
	if pool == nil || pool.Amount < 0 {
		return
	}
	wire, ok := config.StatusWireKey(pool.Key)
	if !ok {
		return
	}
	for fid := range pool.Members {
		if e.ctx.FindState(fid, pool.Key) == nil {
			continue
		}
		e.g.Addons = append(e.g.Addons, AddonRow{Target: fid, Key: wire,
			Params: []int32{int32(pool.Amount)}})
		return
	}
}

// breakPool 吸收池终结：池内成员清状态（51）+ 移除池 + on_break_rain 雨泽咒
// （同袍 _why：盾被击爆时盾内所有单位获得雨泽咒 3 回合）。
func (e *engine) breakPool(pool *shieldPool) {
	for fid := range pool.Members {
		e.removeStateRows(fid, pool.Key)
	}
	// 玉虚 152040 金光神盾：盾消失（击爆/到期）时按已吸收量的 50% 给施法者回血。
	if pool.HealPctOnEnd > 0 && pool.Absorbed > 0 && pool.caster != 0 {
		e.emitHeal(pool.caster, pool.Absorbed*pool.HealPctOnEnd/100, true)
	}
	if pool.OnBreakRain {
		formula := e.yuzeFormulaFor(pool.caster)
		for fid := range pool.Members {
			if _, maxHP, ok := e.ctx.HPInfoOf(fid); !ok || maxHP <= 0 {
				continue
			}
			// 雨泽咒状态：每回合回血按施法者所学 132030 等级公式（用户拍板），
			// 持续 4 回合（权威 bout_last=4），获得时立即回 1 次（基线确认）。
			e.applyHotState(fid, "雨泽咒", 4, formula, pool.scope, true)
		}
	}
	e.ctx.RemoveShieldPool(pool.Key)
}

// yuzeFormulaFor 按单位所学雨泽咒（132030）实际等级取每回合回血公式。
// 用户拍板：同袍盾爆雨泽咒按「角色学习的雨泽实际等级」。未学/数据缺失时
// 回落到组级满级公式（兜底，正常不应走到）。
func (e *engine) yuzeFormulaFor(fid int32) string {
	if fid != 0 {
		if ids, ok := e.ctx.SkillsOf(fid); ok {
			data, err := skillpkg.LoadSkillData()
			if err == nil {
				for _, sid := range ids {
					s := fmt.Sprintf("%d", sid)
					if len(s) >= 6 && s[:6] == "132030" {
						if info := data.ByID[s]; info != nil && info.Formula != nil {
							return *info.Formula
						}
					}
				}
				if g := data.ByGroup["132030"]; g != nil && len(g.Formulas) > 0 {
					return g.Formulas[len(g.Formulas)-1]
				}
			}
		}
	}
	return ""
}

// clampByLethalGuard 状态致死保护（保佑 618/619 等）：本次伤害将把目标打到 0
// 时钳到剩 1 血，并消耗携带 lethal_guard_once trait 的状态。数据只声明 trait，
// 引擎不写状态名/技能 id 分支。
func (e *engine) clampByLethalGuard(target int32, dmg int64) int64 {
	hp, _, ok := e.ctx.HPInfoOf(target)
	if !ok {
		return dmg
	}
	pending := int64(hp) + int64(e.groupHPDelta(target))
	if pending <= 0 || pending-dmg > 0 {
		return dmg // 已经死了（前序伤害）或本次不至于致死
	}
	for _, st := range e.ctx.StatesOf(target) {
		for _, tr := range st.Traits {
			if tr == "lethal_guard_once" {
				e.removeStateRows(target, st.Key)
				return pending - 1
			}
		}
	}
	return dmg
}

// clampByBuqu 不屈免死（被动 113020 组）：本次伤害将把目标打到 0 时钳到剩 1，
// 并登记被动内置 CD（等级递减，下限 2）。
func (e *engine) clampByBuqu(target int32, dmg int64) int64 {
	hp, _, ok := e.ctx.HPInfoOf(target)
	if !ok {
		return dmg
	}
	pending := int64(hp) + int64(e.groupHPDelta(target))
	if pending <= 0 || pending > dmg {
		return dmg // 已经死了（前序伤害）或本次不至于致死
	}
	if pending-dmg > 0 {
		return dmg // 不会致死
	}
	if !e.hasPassive(target, "113020") {
		return dmg
	}
	if left, ok := e.ctx.CDLeft(target, "passive:113020"); ok && left > 0 {
		return dmg // 免死 CD 中
	}
	level := e.passiveLevel(target, "113020")
	cd := int32(6 - level)
	if cd < 2 {
		cd = 2
	}
	e.ctx.SetCD(target, "passive:113020", cd)
	return pending - 1 // 恰好剩 1 血
}
