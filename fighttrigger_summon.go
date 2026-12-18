package fs2server

// fighttrigger_summon.go —— 召唤援军与面板属性（由 fighttrigger.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	fightpkg "fs2server/internal/fight"
	skillpkg "fs2server/internal/skill"
	"log"
	"math/rand"
	"strconv"

	"fs2server/internal/fightbuilder"
)

// SummonPanelDelta 取单个属性的面板增量（钁到 int32 正值域），无增量返回 0。
//
// 供 402 summon_element_t 这类「无基础值、纯靠技能加成」的字段使用
// （破防/免疫/穿透/抗性以及暴击程度）；mods 为 SummonPanelAttrs 的返回值。
func SummonPanelDelta(mods map[string]int64, attr string) int32 {
	if mods == nil {
		return 0
	}
	return summonPanelClamp(0, mods[attr])
}

// ---------- 特化钩子（#62，设计 §6.6/§6.9） ----------
// 四条数据表达不了的触发技在 Go 实现（管道侧不为这些组挂 trigger defs，
// why_impl 注记声明）：重生 495（几率递减+复活）、显圣 6365（清状态+随机
// 联动威慑/保佑）、下凡 6111（监听入场技获得瞩目）、同仇敌忾 375/385
// （替补真实上场）。

// summonHasGroup 持有者是否拥有某组灵兽被动（pet 短 id 精确匹配或 6 位
// 前缀——hasPassive 只认 6 位前缀，pet id 常短于 6 位）。
func (fs *BattleState) summonHasGroup(fid int32, groups ...string) bool {
	for _, sid := range fs.Ctx.PassivesOf(fid) {
		for _, g := range groups {
			if sid == g || (len(sid) >= 6 && sid[:6] == g) {
				return true
			}
		}
	}
	return false
}

// summonJingjieDenom 几率分母 1/(境界-5+1)，境界 <6 时按 1（不放大）。
func summonJingjieDenom(ctx *TurnCtx, fid int32) int64 {
	jj, ok := ctx.AttrOf(fid, "iJingjie")
	if !ok {
		return 1
	}
	den := int64(jj) - 5 + 1
	if den < 1 {
		den = 1
	}
	return den
}

// summonDeathHook 特化 death 钩子的权威参数（几率基数/递减幅度/衰减资源键/
// 效果声明）——全部从 skills_data.json 的 hook 段读取，Go 侧不含技能数值分支。
// 分母 1/(境界-5+1) 是所有 death 钩子共用的通用机制，由 summonJingjieDenom 承担。
func summonDeathHook(id string) (base, decay int64, resource string, defs []Effect, ok bool) {
	data, err := skillpkg.LoadSkillData()
	if err != nil || data.ByID[id] == nil || data.ByID[id].Hook == nil {
		return 0, 0, "", nil, false
	}
	h := data.ByID[id].Hook
	b, _ := h["chance_base"].(float64)
	d, _ := h["decay"].(float64)
	resource, _ = h["decay_resource"].(string)
	if raw, yes := h["effects"].([]any); yes {
		defs = effectsFromJSON(raw)
	}
	return int64(b), int64(d), resource, defs, true
}

// summonChongsheng 重生（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*数据基数 回复数据声明的气血法力；每次成功后几率按数据递减
// （495 desc 只说"下次降低"，幅度未给 → hook.decay_authority=legacy 沿用旧口径）。
// 成功返回 true（走数据 effects 的 revive 效果行，不再静态构建）。
func summonChongsheng(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) bool {
	if !fs.summonHasGroup(fid, "495") {
		return false
	}
	base, decay, res, defs, ok := summonDeathHook("495")
	if !ok || len(defs) == 0 {
		return false
	}
	chance := base / summonJingjieDenom(fs.Ctx, fid)
	chance -= int64(fs.Ctx.ResourceOf(fid, res))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return false
	}
	// 克隆 env：revive 无自带目标，Fixed 指向尸体自身（不能落「敌方点选」兆底），
	// NoTrigger 抑制复活回血重入触发
	env = &EffectEnv{Caster: fid, SkillID: "495", Scope: env.Scope, CmdForce: env.CmdForce,
		CmdOrder: env.CmdOrder, GroupSpec: &targetSpec{FixedSet: true, Fixed: fid}, NoTrigger: true}
	if err := runEffectDefs(fs.Ctx, g, defs, env); err != nil {
		log.Printf("fight: 重生复活失败 fid=%d: %v", fid, err)
		return false
	}
	fs.Ctx.AddResource(fid, res, int32(decay))
	return true
}

// summonReinforcement 同仇敌忾（death 钩子，runOnDeath 调用）：几率
// 1/(境界-5+1)*60（高级 385=100）召唤灵兽列表中排序靠前的未上场存活灵兽
// 真实上场；每次成功后几率 -20（会话内，AddResource 累计）。
// 上场三件套：62（UTF-8，中文名）+ 7/1/15…/2/8 初始血条 + 66 整表重发。
// 客户端对战斗中途 62 无基线先例，真机不渲染时降级路径见设计 §6.9-7。
func (svc *FightService) summonReinforcement(sess *session, tables *fightpkg.FightTables, fid int32) {
	fs := sess.getBattle()
	// 替补从"死去的那只灵兽的主人"的灵兽列表里选（S2-37）：旧实现固定取队长，
	// 非队长玩家的灵兽死亡时会从队长列表里拉一只替上来。归属反查优先 OpOwner，
	// 未登记（英雄/敌方死亡等过渡路径）才退回队长。
	ownerUID, ok := fs.ownerOfFID(fid)
	if !ok {
		ownerUID = fs.primaryUID()
	}
	owner := fs.playerOfUID(ownerUID)
	if owner == nil || owner.St == nil {
		return
	}
	id := "375"
	if fs.summonHasGroup(fid, "385") {
		id = "385"
	}
	base, decay, res, _, ok := summonDeathHook(id)
	if !ok {
		return
	}
	chance := base/summonJingjieDenom(fs.Ctx, fid) - int64(fs.Ctx.ResourceOf(fid, res))
	if chance <= 0 || rand.Intn(100) >= int(chance) {
		return
	}
	st := owner.St
	for i := range st.Summons {
		su := &st.Summons[i]
		if uint32(fid) == su.SummonID || su.HP <= 0 {
			continue // 排除当前出战与阵亡候选
		}
		if _, already := fs.Ctx.UnitOf(int32(su.SummonID)); already {
			continue
		}
		// 登记口径统一到 registerSummonUnit（开战 / 玩家召唤 / 本条路径共用）。
		// 站位用 freeSummonOrder：按槽位表宠列（3/2/4/1/5）找第一个空位，
		// 不再一律"最大 order+1"（旧口径会把替补排到后排，且战死宠物摘位后
		// 仍不回收格子）。
		order := freeSummonOrder(fs.Ctx)
		registerSummonUnit(fs, owner, su, order)
		// 62 添加战士（UTF-8，与 StartFight 同款；名字空回退 TypeID）
		name := su.Name
		if name == "" {
			name = strconv.FormatUint(uint64(su.TypeID), 10)
		}
		svc.broadcastBattle(fs, buildFightMsgString(fmt.Sprintf("62,%d,%s,1,%d,%d,",
			su.SummonID, name, order, su.Resid), true))
		// 15 初始气血（包在 7…8 动作列表内，15 只在列表内生效）。
		// 上限走 HPInfo/MPInfo（单一真值源），与伤害帧同口径。
		subFID := int32(su.SummonID)
		hp, hpMax, okHP := fs.HPInfo(subFID)
		mp, mpMax, _ := fs.MPInfo(subFID)
		pct := int32(100)
		if okHP && hpMax > 0 {
			pct = battlePct(hp, hpMax)
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		mpPct := int32(100)
		if mpMax > 0 {
			mpPct = battlePct(mp, mpMax)
		}
		if mpPct < 0 {
			mpPct = 0
		}
		if mpPct > 100 {
			mpPct = 100
		}
		init := []fightbuilder.Cmd{{7, "1110101"}, {1},
			{15, subFID, "iHpMax", hpMax},
			{15, subFID, "iHp", hp},
			{15, subFID, "iHpPercent", pct},
			{15, subFID, "iMpMax", mpMax},
			{15, subFID, "iMp", mp},
			{15, subFID, "iMpPercent", mpPct},
			{2}, {8}}
		svc.broadcastBattle(fs, BuildFightMsg(init, false))
		// 66 可操作列表整表重发（turnOperators 含新登记单位；按玩家个性化下发）。
		// 这里保持「全员各发一次本机列表」：新增单位是战场公共事件（62/15 已
		// 全员广播），且 localOperators 已按 owner 过滤——owner 收到含替补的
		// 列表，其他玩家收到的列表不变（幂等重发）。只发给 owner 会让其他玩家
		// 的客户端状态与已广播的 62 不一致，故不做单发裁剪。
		for _, playerUID := range fs.playerUIDs() {
			svc.sendBattleTo(fs, playerUID,
				buildFightMsgString(BuildFightOperatorCmd(fs.localOperators(playerUID)), false))
		}
		// 67/70 面板：替补是**战斗中途**上场，开战那一批 67/70 覆盖不到它。
		// 漏发时这只灵兽在客户端有 6 就绪、有 66 可操作，却没有任何技能/操作按钮
		// （只能靠玩家放弃操作），表现为「同仇敌忾拉上来的宠不会动」。
		// 67 技能列与开战同口径（filterSummonSkillIDs：剔纯被动 + 纯触发技）。
		svc.sendBattleTo(fs, owner.UID,
			buildFightMsgString(fmt.Sprintf("67,%d,%s", su.SummonID, summonSkillIDList(su)), false))
		svc.sendBattleTo(fs, owner.UID,
			buildFightMsgString(fmt.Sprintf("70,%d,attack,skill,defense,hold", su.SummonID), false))
		log.Printf("fight: 同仇敌忾替补上场 fid=%d 替补=%d order=%d", fid, su.SummonID, order)
		fs.Ctx.AddResource(fid, res, int32(decay))
		return
	}
}

// summonXiansheng 显圣（round 钩子，fireScheduledTriggers 调用）：每回合几率
// 50*0.5^(境界-5) 清除自身所有状态，并随机触发一个自身持有的威慑（6165/6175）
// 或保佑（6185/6195）技能的入场效果（被选中技不再掷自身几率——desc「随机触发
// 一个」，注记声明）。
func summonXiansheng(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) bool {
	if !fs.summonHasGroup(fid, "6365") {
		return false
	}
	scope := map[string]uint64{}
	for _, k := range []string{"iJingjie", "iAttack", "iQiangdi", "iQianghuo", "iQiangfeng", "iQiangshui"} {
		if v, ok := fs.Ctx.AttrOf(fid, k); ok {
			scope[k] = v
		}
	}
	ch, err := evalSkillExpr("50*0.5^(#k(iJingjie)-5)", scope)
	if err != nil || ch <= 0 || rand.Intn(100) >= int(ch) {
		return false
	}
	// 清自身所有状态（purge self 语义）
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	_ = e.applyPurge(Effect{Params: map[string]any{"target": map[string]any{"side": "self", "selector": "single"}, "all": true}})
	// 随机联动
	held := []string{}
	for _, sid := range fs.Ctx.PassivesOf(fid) {
		if sid == "6165" || sid == "6175" || sid == "6185" || sid == "6195" {
			held = append(held, sid)
		}
	}
	if len(held) == 0 {
		return true
	}
	pick := held[rand.Intn(len(held))]
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return true
	}
	if info := data.ByID[pick]; info != nil {
		for _, def := range info.EffectDefs {
			if def.Type == "trigger" {
				if on, _ := def.Params["on"].(string); on == "enter" {
					if raw, ok := def.Params["effects"].([]any); ok {
						_ = runEffectDefs(fs.Ctx, g, effectsFromJSON(raw), e.env)
					}
				}
			}
		}
	}
	return true
}

// summonXiafanBuff 下凡（enter 监听）：持有者任一入场技实际触发后获得瞩目
// （攻击/强法提升 20%——强法按四系强 X 各 +20% 近似，注记声明）。6111 与
// 9501 的被动段同口径。
func summonXiafanBuff(fs *BattleState, fid int32, g *ActionGroup, env *EffectEnv) {
	if !fs.summonHasGroup(fid, "6111") && !fs.summonHasGroup(fid, "9501") {
		return
	}
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	p := map[string]any{"state": "瞩目", "turns": float64(3)}
	e.applyBuffDebuff(Effect{Params: p}, false)
	// +20% 攻击与四系强法（非上限属性保持增量行口径，客户端按属性差显示）
	for _, key := range []string{"iAttack", "iQiangdi", "iQianghuo", "iQiangfeng", "iQiangshui"} {
		if v, ok := fs.Ctx.AttrOf(fid, key); ok {
			delta := int64(float64(v) * 0.2)
			if delta != 0 {
				e.g.Percents = append(e.g.Percents, PercentRow{Target: fid, Prop: key, Value: int32(delta)})
			}
		}
	}
}
