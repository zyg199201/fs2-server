package fs2server

// fighteffect_buff.go —— 增益/减益/控制/嘲讽/净化与消耗（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
	"strings"
)

// applyBuffDebuff buff/debuff 效果（§参数：state/turns/attr/value/value_formula/
// target/hit_chance/layers_random/max_layers/vulnerable/on_death/heal_from_value/
// instant/hp_max_percent/heal_on_apply/reduce/reduce_pet/absorb_cap_formula/
// shared_cap/transfer_to_caster/traits）。
func (e *engine) applyBuffDebuff(def Effect, negative bool) error {
	p := def.Params
	// transfer_to_caster（护持 133070）：把**施放者**冻结进状态参数——受击时
	// engine.env.Caster 是攻击者，转移回血必须回到施加者（真机 12-03 实证
	// 回血发给了攻击的怪 900002）。data 副本每次施法新解析，写入不落盘。
	if _, ok := p["transfer_to_caster"]; ok && p["__caster"] == nil {
		p["__caster"] = float64(e.env.Caster)
	}
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("缺 state")
	}
	// 如梦令（121100）：desc「当施法者的妙手回春技能产生效果时该状态的施法者
	// 获得相同的气血」——联动触发在 121010 的 heal 段，需要冻结上状态的人。
	// 护主（771/772）同理：代受伤害要落到挂状态的宠物身上，不能是当前攻击者。
	if (key == "如梦令" || effBool(p, "__freeze_caster")) && p["__caster"] == nil {
		p["__caster"] = float64(e.env.Caster)
	}
	turns, _ := effInt(p, "turns") // 缺省 = 永久（0）
	// turns_by_grade（护持 133070 等）：desc 回合数随技能等级变化（客户端 bout_last
	// 2/3/4），组级固定 turns 会压成同一值。数组下标 = 技能等级-1，越界首/末钳制
	// （与 value_by_grade 同款惯用法）。
	if arr, ok := p["turns_by_grade"].([]any); ok && len(arr) > 0 {
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if f, ok2 := arr[idx].(float64); ok2 && f >= 0 {
			turns = int32(f)
		}
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// cond_state 闸（木强则折 162040：迟缓只给已中「木强则折」的目标——与
	// desc「使目标进入木强则折和迟缓状态」同一次判定，避免两个 debuff 各自
	// 掷命中骰导致目标集合不一致；真机 2026-12-03 21:50 实证 4 vs 5）。
	if conds, ok := p["cond_state"]; ok {
		filtered := make([]int32, 0, len(targets))
		for _, t := range targets {
			if e.condStatePass(t, conds) {
				filtered = append(filtered, t)
			}
		}
		targets = filtered
		if len(targets) == 0 {
			return nil
		}
	}
	// turns_up（招差术 142060：desc「使目标的施法蓄力延时+1」——只对**已有**
	// 该状态的目标回合+up 并续 50 行，无状态者不挂新状态；基线蓄力延时是
	// 独立语义，不走挂 buff 通道）
	if up, ok := effInt(p, "turns_up"); ok && up > 0 {
		for _, target := range targets {
			s := e.ctx.FindState(target, key)
			if s == nil {
				continue
			}
			s.Turns += int32(up)
			for i := range e.ctx.Lingers {
				lt := &e.ctx.Lingers[i]
				if lt.Target == target && lt.Key == key {
					lt.Rounds = s.Turns
				}
			}
			if wire, ok := config.StatusWireKey(key); ok {
				bt := s.Turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
			}
		}
		return nil
	}
	// 层数：layers_random 随机；stack_on_recast 叠加（风怒：每次触发 +1 层，
	// max_layers 封顶）。注意不能把 max_layers 直接当"重复施放必叠层"的通用
	// 语义——破甲 111040 的 max_layers=5 是"每回合 +1 层"的另一机制，审核
	// 注记明确"先挂状态不叠加"，通用叠层会改变其数值口径，故叠层必须显式声明。
	layers := int32(1)
	if lr, ok := p["layers_random"].([]any); ok && len(lr) == 2 {
		loF, _ := lr[0].(float64)
		hiF, _ := lr[1].(float64)
		layers = int32(loF) + int32(rand.Intn(int(hiF)-int(loF)+1))
	}
	// layers_random_by_grade（祭剑 111030：连击 +1/+1~2/+1~2/+1~3/+1~3 随级；
	// 组级固定 [1,2] 会把 1 级抬成 1~2、满级压成 1~2）。数组下标 = 等级-1。
	if arr, ok := p["layers_random_by_grade"].([]any); ok && len(arr) > 0 {
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if pair, ok2 := arr[idx].([]any); ok2 && len(pair) == 2 {
			loF, _ := pair[0].(float64)
			hiF, _ := pair[1].(float64)
			if hiF < loF {
				hiF = loF
			}
			layers = int32(loF) + int32(rand.Intn(int(hiF)-int(loF)+1))
		}
	}
	stackOnRecast := effBool(p, "stack_on_recast")
	maxLayers, hasMaxLayers := effInt(p, "max_layers")
	// 属性值：value_formula / value / value_by_grade
	attrValue := int64(0)
	if expr, ok := effString(p, "value_formula"); ok {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		attrValue = v
	} else if v, ok := effFloat(p, "value"); ok {
		attrValue = int64(v)
	} else if arr, ok := p["value_by_grade"].([]any); ok && len(arr) > 0 {
		// value_by_grade（风怒 141070 等按技能等级给单层增量的 buff）：数组下标 =
		// 技能等级-1。触发技的 env.SkillID 是持有者已学的最高等级被动 id
		// （collectPlayerTriggers 按组取最高级），gradeFromID 即等级尾位；越界
		// 按首/末元素钳制（低等级学 1 级、满级 4 级）。
		idx := int(gradeFromID(e.env.SkillID)) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(arr) {
			idx = len(arr) - 1
		}
		if f, ok := arr[idx].(float64); ok {
			attrValue = int64(f)
		}
	}
	// attr_negative（挑衅 133080）：desc「降低目标攻击力」——skill_engine 不支持
	// 前导负号（见 skill_engine.go 头注释），数据用正公式 + 本标记表达降值。
	// 只对显式声明 attr_negative 的效果生效，不改变其他 buff/debuff 口径。
	if effBool(p, "attr_negative") && attrValue > 0 {
		attrValue = -attrValue
	}
	// heal_down_pct_formula（醉生 173 desc「受治疗效果降低 0.5^(境界-5)*50%」）：
	// 按施法时属性快照求值为整数百分比，冻结进 heal_down_pct 供 emitHeal 消费
	// （后者只读数字，不改通用治疗咽喉）。
	if expr, ok := effString(p, "heal_down_pct_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return fmt.Errorf("heal_down_pct_formula 求值失败: %w", err)
		}
		p["heal_down_pct"] = float64(v)
	}
	// 吸收 cap（苦行）：shared 池登记
	var poolFormula string
	if expr, ok := effString(p, "absorb_cap_formula"); ok {
		poolFormula = expr
	}
	traits := []string{}
	if tr, ok := p["traits"].([]any); ok {
		for _, x := range tr {
			if s, ok := x.(string); ok {
				traits = append(traits, s)
			}
		}
	}
	if v, ok := effFloat(p, "vulnerable"); ok && v > 0 {
		traits = append(traits, "vulnerable_pct")
	}
	for _, target := range targets {
		// 状态互斥闸（明鉴 block_stealth vs 隐身 stealth）：整目标跳过，避免
		// 被拒状态仍登记 Linger/52 行造成客户端幽灵图标（applyState 兜底只拦
		// 状态表与 50 行，此处拦住后续所有副作用）。
		if e.blockedByState(target, traits) {
			continue
		}
		// 逐目标命中（hit_chance_formula 依赖目标抗性，必须逐目标求值；静态
		// hit_chance 无声明时恒真）——旧实现在整批层面掷一次，群体 debuff
		// 要么全中要么全不中。未命中按 153090 幸运记录。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		// 本次层数：stack_on_recast 时按已有状态 +1（max_layers 封顶，无则不限）；
		// 其余 buff 维持单次声明层数（旧口径不变）。
		curLayers := layers
		if stackOnRecast {
			if cur := e.ctx.FindState(target, key); cur != nil && cur.Layers > 0 {
				curLayers = cur.Layers + 1
				if hasMaxLayers && maxLayers > 0 && curLayers > maxLayers {
					curLayers = maxLayers
				}
			}
		}
		attrs := map[string]int32{}
		// attr（字符串或数组——灵公显圣 5 属性同值）
		switch av := p["attr"].(type) {
		case string:
			attrs[av] = int32(attrValue * int64(curLayers))
		case []any:
			for _, x := range av {
				if s, ok := x.(string); ok {
					attrs[s] = int32(attrValue * int64(curLayers))
				}
			}
		}
		// pct（通用百分比属性修正：水牢 3415/3425 desc「速度下降20%/40%」，
		// 瞩目 6111「攻击、强法均提升20%」= attr 数组）——按目标当前该属性值
		// 取百分比增量，负值即降低。只在显式声明 pct 时生效。**累加**到 value/
		// value_formula 之上（异物 773 护盾「防御提升771点外加当前防御25%」
		// 需要固定值 + 百分比同时生效）。
		if pv, ok := effFloat(p, "pct"); ok {
			switch av := p["attr"].(type) {
			case string:
				if cur, ok3 := e.ctx.AttrOf(target, av); ok3 {
					attrs[av] += int32(math.Round(float64(cur) * pv / 100))
				}
			case []any:
				for _, x := range av {
					if s, ok2 := x.(string); ok2 {
						if cur, ok3 := e.ctx.AttrOf(target, s); ok3 {
							attrs[s] += int32(math.Round(float64(cur) * pv / 100))
						}
					}
				}
			}
		}
		// 破甲型：无 value 且**无 value_formula** 时按 iAttack*5%×层数（破甲 111040
		// _why 权威口径）；有 value_formula 的效果（挑衅 133080）必须用公式值，
		// 否则本兜底会把已算好的降攻覆盖成正的 atk*5%（133 保真 P0）。
		_, hasValue := effFloat(p, "value")
		_, hasFormula := effString(p, "value_formula")
		if !hasValue && !hasFormula {
			if attr, ok := effString(p, "attr"); ok && attr == "iAttack" {
				if atk, ok2 := e.ctx.AttrOf(target, "iAttack"); ok2 {
					baseAtk := int64(atk)
					// 已有破甲状态时沿用首次记录的基础攻击力，避免把上一层的
					// 加成当成基础值造成指数放大。
					if cur := e.ctx.FindState(target, key); cur != nil {
						if b, ok3 := effInt(cur.Params, "__base_atk"); ok3 && b > 0 {
							baseAtk = int64(b)
						}
					}
					attrs[attr] = int32(math.Round(float64(baseAtk) * 0.05 * float64(curLayers)))
					p["__base_atk"] = float64(baseAtk)
				}
			}
		}
		// hp_max_percent（热血沸腾/一夫当关/宿敌）：上限提升量 + 可选施放即回血
		pctv, hasPct := effFloat(p, "hp_max_percent")
		// hp_max_percent_by_grade（一夫当关 133060）：desc 20/22/24/26 随级，
		// 组级固定值会压成同一百分比（低等级按 26% 超发、高等级少发）。
		if arr, ok := p["hp_max_percent_by_grade"].([]any); ok && len(arr) > 0 {
			idx := int(gradeFromID(e.env.SkillID)) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(arr) {
				idx = len(arr) - 1
			}
			if f, ok2 := arr[idx].(float64); ok2 {
				pctv, hasPct = f, true
			}
		}
		var healOnApply int64
		if hasPct && pctv > 0 {
			_, maxHP, ok2 := e.ctx.HPInfoOf(target)
			if !ok2 || maxHP <= 0 {
				return fmt.Errorf("hp_max_percent 无血量上限")
			}
			// 重施滚动防护：HPInfo 的 maxHP 已叠加本状态 iHpMax 增量（E-F），
			// 直接用会按"提升后的上限"再算一次、越施越大；减去增量回到基础上限。
			baseMax := maxHP
			if d := e.ctx.StateAttrMods(target)["iHpMax"]; d > 0 {
				baseMax = maxHP - int32(d)
			}
			add := int64(baseMax) * int64(pctv) / 100
			attrs["iHpMax"] = int32(add)
			if effBool(p, "heal_on_apply") {
				healOnApply = add
			}
		}
		e.applyState(target, key, turns, negative, traits, attrs, p)
		// 80 变身：状态名命中变身表时，同组追加一条「变身」命令并登记，
		// 供回合到期 / 战斗结束时还原（fight_shape.go）。
		// 客户端 set_resid 完全依赖这里下发的 res_id，缺这一步技能形象不变。
		e.applyShapeChange(target, key)
		// heal_on_apply 必须在 applyState 之后：上限增量先进状态，emitHeal 的
		// hpPercentAfter 才按新上限算（否则满血目标被旧上限钳成 0 回血）。
		if healOnApply > 0 {
			e.emitHeal(target, healOnApply, true)
		}
		// 层数记录（祭剑 layers_random / 风怒 stack_on_recast / 破甲）
		if st := e.ctx.FindState(target, key); st != nil {
			st.Layers = curLayers
			// 按级结算参数固化（通用，数据驱动）：凡声明 *_by_grade 数组的参数，
			// 挂状态时把当级标量写进 Params（如 mp_cost_up/reflect_pct），后续
			// 引擎只读标量，不需要知道技能/状态名。
			// drain 归还（refund_drain_pct：逆境等「状态消失归还所扣法力X%」）：
			// drain 段按目标记录吞噬量，这里按声明比例写入该目标专属参数副本
			//（多目标共享同一 params map 会串值，必须复制）。
			var np map[string]any
			ensure := func() map[string]any {
				if np == nil {
					np = make(map[string]any, len(p)+4)
					for k, v := range p {
						np[k] = v
					}
				}
				return np
			}
			for k, v := range p {
				if !strings.HasSuffix(k, "_by_grade") {
					continue
				}
				arr, ok := v.([]any)
				if !ok || len(arr) == 0 {
					continue
				}
				idx := int(gradeFromID(e.env.SkillID)) - 1
				if idx < 0 {
					idx = 0
				}
				if idx >= len(arr) {
					idx = len(arr) - 1
				}
				ensure()[strings.TrimSuffix(k, "_by_grade")] = arr[idx]
			}
			if pct, ok := effFloat(p, "refund_drain_pct"); ok && pct > 0 && e.env.DrainByTarget != nil {
				if d := e.env.DrainByTarget[target]; d > 0 {
					ensure()["refund_mp"] = float64(d) * pct / 100
				}
			}
			// mp_shield_chance_formula（通用 545 化灵「受击时 X% 几率法力抵伤」）：
			// 挂状态时按持有者属性快照求值固化，emitDamage 的 applyMPShield 每次
			// 受击只读 __mp_shield_chance，不重复求值公式。
			if expr, ok := effString(p, "mp_shield_chance_formula"); ok && expr != "" {
				if v, err := evalSkillExpr(expr, e.env.Scope); err == nil {
					ensure()["__mp_shield_chance"] = float64(v)
				}
			}
			if np != nil {
				st.Params = np
			}
			// 层数变化必须发 52（客户端 desc_ex「冲盈叠加层数：%s」/风怒层数）。
			// 注意：**不能把 52 参数合并进 50 状态行**——builder 对带 Params 的
			// AddonRow 只发 52 不发 50，合并会吞掉首挂状态行（真机 2026-12-03
			// 21:05 实证：冲盈/隐身/太上法身只有 52 无 50，客户端图标不显示）。
			// 只在数据声明了层数语义（stack_on_recast / max_layers）时发独立
			// 52 行；普通 buff（雪衣隐身/镜天/xuli）保持单条 50。
			if curLayers > 0 && (stackOnRecast || hasMaxLayers) {
				if wire, ok := config.StatusWireKey(key); ok {
					e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Params: []int32{curLayers}})
				}
			}
		}
		// 15 属性行已由 applyState 统一下发（含权威上限/百分比）。
		// hot（heal_from_value：雨泽咒/露华引/泥偶术/镜天）。镜天 buff 声明
		// 无 formula 键——组级 Formulas[0] 就是回血公式（desc「持续回复#f0
		// 气血」，#f1 是 restore_mp 的 /4 口径，走独立 restore_mp 效果）；
		// 求值冻结进 Scope["__base"]，tick 优先消费。
		if effBool(p, "heal_from_value") {
			expr, _ := effString(p, "formula")
			if expr == "" {
				if data, err := skillpkg.LoadSkillData(); err == nil {
					// 公式表优先 by_id[skill] per-level 权威表（desc 公式随级变化：
					// 镜天 1420701 +340 … 1420704 +3273）——组级 Formulas 是满级
					// 口径，会污染低级（与 cast_skill 公式解析同口径，2026-12-02
					// 镜天说明/生效一致性校正）
					if s := data.ByID[e.env.SkillID]; s != nil && len(s.Formulas) > 0 {
						expr = s.Formulas[0]
					} else if gd := data.GroupOf(e.env.SkillID); gd != nil && len(gd.Formulas) > 0 {
						expr = gd.Formulas[0]
					}
				}
			}
			scope := copyScope(e.env.Scope)
			if v, err := evalSkillExpr(expr, scope); err == nil && v > 0 {
				scope["__base"] = uint64(v)
			}
			// 持续回蓝与持续回血共用同一条 Linger：AddLinger 对同 Target+Key
			// 原地替换——各登一条会互相覆盖（镜天"只回蓝不回血"即此因）。
			// restore_mp_from_value 时把 MP 公式放进 MPFormula，tick 同帧发 hp+mp 两行。
			mexpr := ""
			if effBool(p, "restore_mp_from_value") {
				mexpr, _ = effString(p, "mp_formula")
				if mexpr == "" {
					if data, err := skillpkg.LoadSkillData(); err == nil {
						if s := data.ByID[e.env.SkillID]; s != nil && len(s.Formulas) > 1 {
							mexpr = s.Formulas[1]
						} else if gd := data.GroupOf(e.env.SkillID); gd != nil && len(gd.Formulas) > 1 {
							mexpr = gd.Formulas[1]
						}
					}
				}
			}
			e.ctx.AddLinger(LingerTick{Target: target, Key: key, Formula: expr,
				Rounds: turns, Scope: scope, Heal: true, MPFormula: mexpr,
				EchoLowestAlly: effBool(p, "echo_lowest_ally")})
			if effBool(p, "instant") && expr != "" {
				if v, err := evalSkillExpr(expr, e.env.Scope); err == nil && v > 0 {
					// 即时治疗（露华引等）属于主动治疗：满血不显示治疗量
					// （用户口径 2026-12-03）。
					e.emitHeal(target, int64(v), true)
				}
			}
		}
		// 苦行 shared cap 池
		if poolFormula != "" {
			v, err := evalSkillExpr(poolFormula, e.env.Scope)
			if err != nil {
				return fmt.Errorf("absorb_cap_formula 求值失败: %w", err)
			}
			pool := e.ctx.ShieldPool(key)
			if pool == nil {
				pool = &shieldPool{Key: key, Members: map[int32]bool{}, ReduceOnly: true}
				e.ctx.SetShieldPool(pool)
			}
			pool.Members[target] = true
			// 苦行 132/133 desc「免伤总量达到 X 后消失」是**单池**：多目标（自己+灵兽）
			// 或重复施放只覆盖不累加，否则总量按目标数翻倍（133 保真 E-E）。
			pool.Amount = int64(v)
		}
		// 定时 buff 统一登记到期 linger（heal_from_value 路径上面已自带）：
		// 旧实现普通 buff（雪衣 隐身 / 固脉 / 金仙阵等 attr、纯状态类）只
		// applyState 不登记 linger——tickLingers 永远扫不到，状态**永不到期**
		//（隐身/封印 turns=2 实际永久，2026-12-02 录像取证修复）。turns=0
		// 仍视为永久不登记；到期标记清理走 RecomputeFlags（状态表权威）。
		// 破甲（111040）：每回合 +1 层由 tickLingers 的 LayerUp 驱动；状态本身
		// 可永久（turns=0），但必须登记 Linger 才会进回合末推进。
		layerUp, _ := effInt(p, "layer_up_per_turn")
		if (turns > 0 || layerUp > 0) && !effBool(p, "heal_from_value") {
			lt := LingerTick{Target: target, Key: key, Rounds: turns}
			// 除秽（629/630）每回合概率驱散：value_formula 按施法时属性快照
			// 冻结进 Scope（与 dot 的 __base 同口径，境界变化不追溯）。
			for _, t := range traits {
				if t == "dispel_per_turn" {
					lt.Scope = copyScope(e.env.Scope)
					break
				}
			}
			if layerUp > 0 {
				lt.LayerUp = true
				if lt.Rounds <= 0 {
					lt.Rounds = 99
				}
			}
			// 玉虚 151020 火种：无论由留种钩子还是 151030/151040 的 debuff 段
			// 挂上，都必须带自燃公式，否则状态可见但不跳伤（真机 2026-12-03
			// 曾实证此缺陷）。当前每回合自燃 + 直线 ≥3 额外自燃分别由
			// tickLingers 与 fightturn.appendFireLineBurns 承载。
			if key == "火种" {
				if f := e.fireSeedFormula(e.env.Caster); f != "" {
					lt.Formula = f
					lt.Scope = copyScope(e.env.Scope)
				}
			}
			e.ctx.AddLinger(lt)
		}
		// on_death 携带（尸爆/玄火针）：登记时冻结施法者属性快照到 __scope，
		// 死亡触发时公式按施法者属性求值（尸爆伤害来自施法者而非尸体）
		if _, hasOD := p["on_death"]; hasOD && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		// 元清散（163040）的施法/受击回血公式同样在挂状态时冻结施法者属性快照
		// （受击时 engine.env.Caster 是攻击者，不能按攻击者属性回血）。
		if _, hasCH := p["on_cast_heal_formula"]; hasCH && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		if _, hasHH := p["on_hit_heal_formula"]; hasHH && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		// 水镜（121020）固定值减伤 / 迷惑（123070）受击反伤的公式同样按施加者
		// 属性求值（受击时 env.Caster 是攻击者），挂状态时冻结快照。
		if _, hasRV := p["reduce_value_formula"]; hasRV && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
		if _, hasOH := p["on_hit_damage_formula"]; hasOH && p["__scope"] == nil {
			p["__scope"] = copyScope(e.env.Scope)
		}
	}
	return nil
}

// applyControl control 效果（§参数：state/turns/hit_chance/cond/target）：
// 50 行 + FlagNoAct + 到期 Linger；immune_control 状态免疫。
func (e *engine) applyControl(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("control 缺 state")
	}
	turns, ok := effInt(p, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("control 缺 turns 或非正数")
	}
	targets := e.targetsOf(def)
	for _, target := range targets {
		if !e.condPass(target, p["cond"]) {
			continue
		}
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		// 免控（众妙之门 trait immune_control）
		if e.hasTrait(target, "immune_control") {
			continue
		}
		// 控制恒带 cannot_act（无法行动）+ 配置 traits（冰封术/凌梦/六棱均声明
		// untargetable——desc「无法行动，但是也不会被攻击到」，2026-12-02 修复
		// 硬编码丢失配置口径）。
		traits := []string{"cannot_act"}
		if tr, ok := p["traits"].([]any); ok {
			for _, x := range tr {
				if s, ok2 := x.(string); ok2 && s != "cannot_act" {
					traits = append(traits, s)
				}
			}
		}
		e.applyState(target, key, turns, true, traits, nil, p)
		lt := LingerTick{Target: target, Key: key, Rounds: turns, Flag: FlagNoAct}
		// 每回合按血量上限比例回血（玉虚 153070 请君入梦：10%）。
		if hpm, ok := effFloat(p, "heal_pct_max"); ok && hpm > 0 {
			lt.HealPctMax = hpm
		}
		e.ctx.AddLinger(lt)
	}
	return nil
}

// tauntStateKeys 已知的嘲讽类状态键：嘲讽本身 + 玉虚宫三个具名指向状态
// （info_fight_status：金刚指/怒雷指/神目 的 desc 均为「有害法术必须指向此
// 状态的施放者」）。recomputeFlags 按集合判定，避免具名状态被误清标记。
var tauntStateKeys = []string{"嘲讽", "金刚指", "怒雷指", "神目", "仇恨"}

// applyTaunt 嘲讽/仇恨（睥睨天下/一夫当关/一线斩/十字斩/挑衅/金刚指/怒雷指/
// 神目）：状态 + FlagTaunted + tauntBy 强制目标改向（enemyTurn 消费）。
//
// 默认状态键「嘲讽」；数据可声明 state 覆盖（玉虚宫 152050/152080/152090 用
// 客户端 info_fight_status 的三个具名状态，法天象地/显圣真身按该键刷新）。
// 同时支持 attr/value_formula/attr_negative（金刚指降攻击、怒雷指降强四属性），
// 与 buff/debuff 同口径写入状态属性并发 15 行——避免同键再挂一条 debuff
// 触发客户端 W5「同组重复挂同一状态」。
func (e *engine) applyTaunt(def Effect) error {
	p := def.Params
	turns, ok := effInt(p, "turns")
	if !ok || turns <= 0 {
		return fmt.Errorf("taunt 缺 turns 或非正数")
	}
	key, _ := effString(p, "state")
	if key == "" {
		key = "嘲讽"
	}
	// 属性降值（可选）：value_formula 优先，其次 value；attr_negative 表达降值。
	attrValue := int64(0)
	if expr, ok := effString(p, "value_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		attrValue = v
	} else if v, ok := effFloat(p, "value"); ok {
		attrValue = int64(v)
	}
	if effBool(p, "attr_negative") && attrValue > 0 {
		attrValue = -attrValue
	}
	attrs := map[string]int32{}
	if attrValue != 0 {
		switch av := p["attr"].(type) {
		case string:
			attrs[av] = int32(attrValue)
		case []any:
			for _, x := range av {
				if s, ok := x.(string); ok {
					attrs[s] = int32(attrValue)
				}
			}
		}
	}
	var traits []string
	if tr, ok := p["traits"].([]any); ok {
		for _, x := range tr {
			if s, ok := x.(string); ok && s != "cannot_act" {
				traits = append(traits, s)
			}
		}
	}
	targets := e.targetsOf(def)
	for _, target := range targets {
		// hit_chance_formula（乱眼 3615 等几率嘲讽）：通用逐目标命中闸。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		e.applyState(target, key, turns, true, traits, attrs, p)
		e.ctx.SetTaunt(e.env.Caster, target)
		e.ctx.SetFlag(target, FlagTaunted)
		for k, v := range attrs {
			e.g.Percents = append(e.g.Percents, PercentRow{Target: target, Prop: k, Value: v})
		}
		e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns, Flag: FlagTaunted})
	}
	return nil
}

// applyPurge purge 效果（§参数：count/only_trait/target）：
// 清负面状态；only_trait=cannot_act 只清控制（冰释不误伤毒箭类 dot）。
func (e *engine) applyPurge(def Effect) error {
	p := def.Params
	count := int32(-1)
	if v, ok := effInt(p, "count"); ok {
		count = v
	}
	onlyTrait, _ := effString(p, "only_trait")
	total := int32(0)
	for _, target := range e.targetsOf(def) {
		// hit_chance_formula（灵兽隐身 314x「有X%几率脱离控制」）：与 dispel 同款
		// 通用逐目标命中闸，未命中不解控制但仍保留隐身本身。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		removed := int32(0)
		for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
			if count >= 0 && removed >= count {
				break
			}
			if !s.Negative {
				continue
			}
			if onlyTrait != "" && !s.hasTrait(onlyTrait) {
				continue
			}
			if e.removeStateRows(target, s.Key) {
				removed++
			}
		}
		total += removed
	}
	e.env.LastRemoved = total
	return nil
}

// applyRemoveState 定点清除指定状态（河洛 123030 无妄：desc「将己方目标从中邪
// 状态中释放出来」——只解中邪，不能像 purge 那样把其它负面一并清掉）。
// applyHPCost 施法自损（魔族 171/172 毁劫「消耗气血上限35%/50%」、174/175/189/190
// 「消耗气血上限30%」）：对施法者直接扣血，不走减伤/护盾。数据声明 pct 或 formula。
// free_cost_next（血影/业火「下一次沸血/焚魄不消耗血量」）：携带该 trait 的状态
// 使本次自损归零并被消耗——纯 trait 驱动，不认技能 id。
func (e *engine) applyHPCost(def Effect) error {
	for _, st := range e.ctx.StatesOf(e.env.Caster) {
		for _, tr := range st.Traits {
			if tr == "free_cost_next" {
				e.removeStateRows(e.env.Caster, st.Key)
				return nil
			}
		}
	}
	hp, maxHP, ok := e.ctx.HPInfoOf(e.env.Caster)
	if !ok || maxHP <= 0 || hp <= 0 {
		return nil
	}
	var cost int64
	if fm, ok2 := effString(def.Params, "formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		cost = v
	} else if pct, ok2 := effFloat(def.Params, "pct"); ok2 && pct > 0 {
		cost = int64(maxHP) * int64(pct) / 100
	}
	if cost <= 0 {
		return nil
	}
	if cost > int64(hp) {
		cost = int64(hp)
	}
	delta := -int32(cost)
	cur, pct, ok3 := e.hpAfter(e.env.Caster, delta)
	e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: delta, Kind: "hp", Hit: true})
	if ok3 {
		e.g.Percents = appendHPWire(e.g.Percents, e.env.Caster, cur, pct)
	}
	if pct == 0 {
		e.env.SelfDying = true
	}
	return nil
}

// applyMPToHP 法力转气血（魔族 192 幻血 desc「将当前法力1:1转化成气血，最多
// 转化 X 的法力」）：消耗 min(当前法力, max_formula) 并等量回血。通用原语。
func (e *engine) applyMPToHP(def Effect) error {
	mp, _, ok := e.ctx.MPInfoOf(e.env.Caster)
	if !ok || mp <= 0 {
		return nil
	}
	take := int64(mp)
	if fm, ok2 := effString(def.Params, "max_formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		if v < take {
			take = v
		}
	}
	if take <= 0 {
		return nil
	}
	e.emitMP(e.env.Caster, -take)
	if cur, pct, ok3 := e.hpAfter(e.env.Caster, int32(take)); ok3 {
		e.g.Rows = append(e.g.Rows, EffectRow{Target: e.env.Caster, Value: int32(take), Kind: "hp", Hit: true})
		e.g.Percents = appendHPWire(e.g.Percents, e.env.Caster, cur, pct)
	}
	return nil
}

// applyMPCost 施法自损法力（魂族 475 易灵「消耗自身法力上限20%」）：通用原语，
// 数据声明 pct 或 formula；按当前法力封顶，不致死。
func (e *engine) applyMPCost(def Effect) error {
	mp, maxMP, ok := e.ctx.MPInfoOf(e.env.Caster)
	if !ok || mp <= 0 {
		return nil
	}
	var cost int64
	if fm, ok2 := effString(def.Params, "formula"); ok2 && fm != "" {
		v, err := e.evalFormula(fm)
		if err != nil {
			return err
		}
		cost = v
	} else if pct, ok2 := effFloat(def.Params, "pct"); ok2 && pct > 0 && maxMP > 0 {
		cost = int64(maxMP) * int64(pct) / 100
	}
	if cost <= 0 {
		return nil
	}
	if cost > int64(mp) {
		cost = int64(mp)
	}
	e.emitMP(e.env.Caster, -cost)
	return nil
}

// applyMPHealPctOfDamage 按本计划已造成伤害的比例为施法者回蓝（魂族 468/472
// 「回复所造成伤害50%/30%的法力」）。通用原语，消费 env.DealtTotal。
func (e *engine) applyMPHealPctOfDamage(def Effect) error {
	pct, ok := effFloat(def.Params, "pct")
	if !ok || pct <= 0 || e.env.DealtTotal <= 0 {
		return nil
	}
	v := int64(float64(e.env.DealtTotal) * pct / 100)
	if v <= 0 {
		return nil
	}
	for _, t := range e.targetsOf(def) {
		e.emitMP(t, v)
	}
	return nil
}

// applyClearStates 清除目标全部状态（显圣 6365 desc「清除自身所有状态」）：
// 通用原语——目标声明决定范围，引擎不认技能 id/状态名。
func (e *engine) applyClearStates(def Effect) error {
	for _, t := range e.targetsOf(def) {
		keys := make([]string, 0, 8)
		for _, st := range e.ctx.StatesOf(t) {
			keys = append(keys, st.Key)
		}
		for _, k := range keys {
			e.removeStateRows(t, k)
		}
	}
	return nil
}

// applyCallRandomOwned 从施法者已学技能里随机挑一个声明组并执行其效果（显圣
// 6365 desc「随机触发一个自身有的威慑或保佑技能」）。groups 按前缀匹配；
// trigger 外壳只取 effects（随机触发不再掷自身几率）。纯数据驱动，无技能分支。
func (e *engine) applyCallRandomOwned(def Effect) error {
	var groups []string
	switch gv := def.Params["groups"].(type) {
	case string:
		groups = []string{gv}
	case []any:
		for _, x := range gv {
			if s, ok := x.(string); ok && s != "" {
				groups = append(groups, s)
			}
		}
	}
	if len(groups) == 0 {
		return nil
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return nil
	}
	pool := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, sid := range e.ctx.PassivesOf(e.env.Caster) {
		matched := false
		for _, g := range groups {
			if sid == g || strings.HasPrefix(sid, g) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		info, resolved := summonSkillDataLookup(data, sid)
		if info == nil || resolved == "" || seen[resolved] {
			continue
		}
		seen[resolved] = true
		pool = append(pool, resolved)
	}
	if len(pool) == 0 {
		return nil
	}
	pick := pool[rand.Intn(len(pool))]
	var exec []Effect
	for _, d := range data.EffectDefsOf(pick) {
		if d.Type == "trigger" {
			if td := parseTriggerDef(d, pick); td != nil {
				exec = append(exec, td.Effect...)
			}
			continue
		}
		exec = append(exec, d)
	}
	if len(exec) == 0 {
		return nil
	}
	env := *e.env
	env.SkillID = pick
	return runEffectDefs(e.ctx, e.g, exec, &env)
}
