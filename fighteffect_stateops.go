package fs2server

// fighteffect_stateops.go —— 状态移除/复制等操作（由 fighteffect.go 拆分，仅文件组织调整，语义不变）。

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"math/rand"
	"sort"
	"strconv"
)

func (e *engine) applyRemoveState(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok || key == "" {
		return fmt.Errorf("remove_state 缺 state")
	}
	for _, target := range e.targetsOf(def) {
		e.removeStateRows(target, key)
	}
	return nil
}

// applyDispel dispel 效果（§参数：states/count）：
// states 具名精确解（清虚 9 状态）；count=-1 吞全部正面状态（引毒术/春冰咒）。
func (e *engine) applyDispel(def Effect) error {
	p := def.Params
	named, hasNamed := p["states"].([]any)
	count := int32(0)
	if v, ok := effInt(p, "count"); ok {
		count = v
	}
	for _, target := range e.targetsOf(def) {
		// hit_chance_formula（隐身 3145「有X%几率脱离控制」）：通用逐目标命中闸。
		if !e.hitChanceFor(target, p) {
			e.recordLuckyMiss(target)
			continue
		}
		removed := int32(0)
		if hasNamed {
			for _, x := range named {
				if s, ok := x.(string); ok {
					if e.removeStateRows(target, s) {
						removed++
					}
				}
			}
		} else {
			// count<0 吞全部正面；count>0 清除最多 count 个正面（异物 788/789
			// 借花献佛「最多1/2个增益」、794/795 嫁祸「最多1/2个负面」按
			// purge 走负向，本分支覆盖正向）。旧实现只处理 count<0，count=3
			// 的声明完全无效。
			for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
				if s.Negative {
					continue
				}
				if count >= 0 && removed >= count {
					break
				}
				if e.removeStateRows(target, s.Key) {
					removed++
				}
			}
		}
		e.env.LastRemoved += removed
	}
	return nil
}

// applySpend spend 效果（§参数：resource/amount/once/spend_all）：
// 资源消耗；amount<=100 视为硬门槛（不足拒绝——尸爆 2 骷髅/圣巫 2 灵魂/
// 清源咒 1 灵魂的官方置灰口径），>=900 视为"全部消耗"（万虫蛊/回魂咒）。
func (e *engine) applySpend(def Effect) error {
	p := def.Params
	res, ok := effString(p, "resource")
	if !ok {
		return fmt.Errorf("spend 缺 resource")
	}
	amount, hasAmount := effInt(p, "amount")
	// 骷髅/灵魂是客户端可见的资源数（命令 75/74）：消耗后必须回写，否则图标
	// 停在消耗前的数量（万虫蛊「消耗所有骷髅」、圣巫「消耗 2 灵魂」同理）。
	// 数量走 74/75（castPlan 收尾统一发），这里只打脏标记，严禁走 50/52。
	syncResourceRows := func() {
		switch res {
		case "skull":
			e.ctx.MarkSkullDirty()
		case "soul":
			e.ctx.MarkSoulDirty()
		case "蓄锐":
			// 蓄锐是客户端可见的 50/52 状态值（玄牝之门清零后必须发 52=0）。
			if e.env != nil {
				emitXuruiRow(e.g, e.env.Caster, e.ctx.ResourceOf(e.env.Caster, "蓄锐"))
			}
		}
	}
	if effBool(p, "spend_all") {
		e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
		syncResourceRows()
		return nil
	}
	if !hasAmount {
		return fmt.Errorf("spend 缺 amount")
	}
	if amount <= 100 {
		if e.ctx.ResourceOf(e.env.Caster, res) < amount {
			return fmt.Errorf("资源 %s 不足（需 %d 实有 %d）", res, amount, e.ctx.ResourceOf(e.env.Caster, res))
		}
		e.ctx.SpendResource(e.env.Caster, res, amount)
		syncResourceRows()
		return nil
	}
	// spend-all 形态（amount=999）
	e.ctx.SpendResource(e.env.Caster, res, e.ctx.ResourceOf(e.env.Caster, res))
	syncResourceRows()
	return nil
}

// applyRestoreMP restore_mp 效果（§参数：formula）：公式回蓝。
func (e *engine) applyRestoreMP(def Effect) error {
	expr, ok := effString(def.Params, "formula")
	if !ok {
		return fmt.Errorf("restore_mp 缺 formula")
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return err
	}
	total := int64(0)
	for _, target := range e.targetsOf(def) {
		if !e.condPass(target, def.Params["cond"]) {
			continue
		}
		total += e.emitMP(target, v)
	}
	// 上善（161100）：「总回复量计入蓄锐统计中」——施法者学了 161020 时，
	// 本次实际回复总量入账（与 161020「消耗法力」口径的差异见待拍板清单）。
	if total > 0 && e.env != nil && e.env.Caster != 0 && e.hasPassive(e.env.Caster, "161020") {
		emitXuruiRow(e.g, e.env.Caster, e.ctx.AddXurui(e.env.Caster, total))
	}
	return nil
}

// applyRevive revive 效果（§参数：formula）：复活死亡己方玩家单位：
// 51,die 清死亡 + 公式回血 + 血条（基线 send_results 口径）。
func (e *engine) applyRevive(def Effect) error {
	expr, ok := effString(def.Params, "formula")
	if !ok {
		return fmt.Errorf("revive 缺 formula")
	}
	v, err := e.evalFormula(expr)
	if err != nil {
		return err
	}
	for _, target := range e.targetsOf(def) {
		hp, _, ok := e.ctx.HPInfoOf(target)
		if !ok || hp > 0 {
			continue // 只对尸体生效（泥偶术 _why：只复活玩家）
		}
		// 尸爆 131100：desc「尸爆状态下无法复活」。状态在死亡清场时已被移除，
		// 故查独立标记（cleanupDead 打标），而不是查状态表。
		if e.ctx.BlockRevive(target) {
			continue
		}
		e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: "die", Clear: true})
		healed := e.emitHeal(target, v, true)
		// 化魄（132080）条件①：用本系技能复活一个单位 → +1 灵魂。
		// 只在尸体真的被拉回（emitHeal 有实际治疗）时入账，尸爆禁复活/无效目标
		// 不发。复用 awardSkulls 的"入账 + 脏标记"模式，命令 74 由 castPlan 收尾发。
		if healed > 0 && e.hasPassive(e.env.Caster, "132080") {
			e.ctx.AddResource(e.env.Caster, "soul", 1)
			e.ctx.MarkSoulDirty()
		}
	}
	return nil
}

// applyShield shield 效果（§参数：state/absorb_formula|formula/turns/shared/
// physical_only/on_break_rain）：吸收池 + 状态（到期 Linger 清池）。
func (e *engine) applyShield(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok {
		return fmt.Errorf("shield 缺 state")
	}
	turns, _ := effInt(p, "turns")
	expr, ok := effString(p, "absorb_formula")
	if !ok {
		expr, ok = effString(p, "formula")
	}
	var v int64
	if pct, ok2 := effFloat(p, "absorb_pct_of_damage"); ok2 && pct > 0 {
		// absorb_pct_of_damage（异物 801/802 反馈/百川归海「为主人增加一个
		// 吸收造成伤害 50% 的护盾」）：吸收池 = 本计划已造成伤害 × pct%。
		v = e.env.DealtTotal * int64(pct) / 100
	} else {
		if !ok {
			return fmt.Errorf("shield 缺 absorb_formula/formula")
		}
		vv, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		v = vv
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	healPct, _ := effFloat(p, "heal_pct_on_end")
	pool := &shieldPool{
		Key:          key,
		Members:      map[int32]bool{},
		Amount:       int64(v),
		HealPctOnEnd: int64(healPct),
		PhysicalOnly: effBool(p, "physical_only"),
		OnBreakRain:  effBool(p, "on_break_rain"),
		formula:      expr,
		scope:        copyScope(e.env.Scope),
		caster:       e.env.Caster,
	}
	e.ctx.SetShieldPool(pool)
	for i, target := range targets {
		pool.Members[target] = true
		// shared 共享罩子只给中心（首个目标）挂状态发 50 行——每个成员都
		// 挂的话客户端按各自 effect_list 画多个重叠罩子（基线 effects.py
		// "★ 共享罩子只画一个"，members 仍记全部——盾破雨泽咒要用）。
		if effBool(p, "shared") && i > 0 {
			continue
		}
		e.applyState(target, key, turns, false, nil, nil, p)
		// 52 状态属性：客户端用 param_list 填充 desc_ex 占位符（蚩尤之力
		// desc_ex「星图效果：免伤上限增加%s」；只发 50 时 %s 为空，用户看不到
		// 吸收上限）。参数 = 本次吸收上限（desc 语义为"上限"，不随消耗变化）。
		if wire, ok := config.StatusWireKey(key); ok && v > 0 {
			e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire,
				Params: []int32{int32(v)}})
		}
		// applyState 只发 50 行、不登记 Linger；不补这条，护盾会一直留在
		// 吸收池里（turns 到期永不清池），且 desc「3 回合到期」无法表达。
		// Formula 为空 → tickLingers 只把它当纯状态到期，不跳伤/跳血；
		// 到期分支按 key 找到 shieldPool 调 expirePool（不触发 on_break_rain）。
		if turns > 0 {
			e.ctx.AddLinger(LingerTick{Target: target, Key: key, Rounds: turns})
		}
	}
	return nil
}

// applyGain gain 效果（§参数：resource/amount/amount_from_value/gain_rage_full）：
// 资源获取（rage/soul/skull）。
func (e *engine) applyGain(def Effect) error {
	p := def.Params
	res, ok := effString(p, "resource")
	if !ok {
		return fmt.Errorf("gain 缺 resource")
	}
	// 灵魂数走命令 74（castPlan 收尾统一发）：入账后打脏标记，严禁走 50/52。
	syncGain := func(n int32) {
		if res == "soul" && n > 0 {
			e.ctx.MarkSoulDirty()
		}
	}
	if effBool(p, "gain_rage_full") {
		e.ctx.AddResource(e.env.Caster, res, e.ctx.ResourceCap(e.env.Caster, res))
		syncGain(e.ctx.ResourceCap(e.env.Caster, res))
		return nil
	}
	if effBool(p, "amount_from_value") {
		e.ctx.AddResource(e.env.Caster, res, int32(e.env.LastValue))
		syncGain(int32(e.env.LastValue))
		return nil
	}
	// amount_formula（九方 113100：desc「自己获得 #f[(iQianghuo+3273)*2.5] 激怒值」
	// ——taunt 不产生 LastValue，amount_from_value 会恒取 0；显式公式取值）。
	if expr, ok := effString(p, "amount_formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return err
		}
		e.ctx.AddResource(e.env.Caster, res, int32(v))
		syncGain(int32(v))
		return nil
	}
	amount, ok := effInt(p, "amount")
	if !ok {
		return fmt.Errorf("gain 缺 amount/amount_from_value/gain_rage_full")
	}
	e.ctx.AddResource(e.env.Caster, res, amount)
	syncGain(amount)
	return nil
}

// applyInterrupt interrupt 效果（玄之又玄/惊神式基线口径，skill_engine/
// effects.py interrupt）：移除目标身上 break_on=interrupt 的状态（蓄力，
// 正在蓄的力白费）+ add>0 时目标全部已登记 CD +add（desc「所有主动法术
// 冷却回合数+2」）。原 M5 草案把 add>0 当作"蓄力延时"是错的——蓄力延时
// 是招差术（14206）的独立状态语义，不在 interrupt 效果内。
func (e *engine) applyInterrupt(def Effect) error {
	add, _ := effInt(def.Params, "add")
	targets := e.targetsOf(def)
	for _, target := range targets {
		if s := e.ctx.FindState(target, "蓄力"); s != nil {
			e.removeStateRows(target, s.Key)
		}
		if add > 0 {
			e.ctx.AddCDAll(target, add)
		}
	}
	return nil
}

// applyCDUp cd_up 效果（§参数：add/scope/all）：
// scope=caster/target 的全部已登记技能 CD 增减（玄之又玄 +2 / 众妙之门 -999
// 重置 / 太上回阳 施法者全技能 +1）。
func (e *engine) applyCDUp(def Effect) error {
	p := def.Params
	add, ok := effInt(p, "add")
	if !ok {
		return fmt.Errorf("cd_up 缺 add")
	}
	// 单技能口径（落星：desc「施放后后羿射日的技能冷却回合-1」）：skill 键
	// 存在 → 对目标该技能 CD 增减（负数缩短，下限 0），不动全表。
	if skill, ok := effString(p, "skill"); ok && skill != "" {
		ids := []int32{e.env.Caster}
		if sc, _ := effString(p, "scope"); sc == "target" {
			ids = e.targetsOf(def)
		}
		for _, fid := range ids {
			// 6 位 = 组前缀（落星 143070 cd_up.skill="143080" 对后羿射日各等级）：
			// CD 表键是 7 位技能 id，精确 SetCD 永远不命中（旧实现 100% 失效）。
			if len(skill) == 6 {
				e.ctx.AdjustCDByGroup(fid, skill, int32(add))
				continue
			}
			cur, _ := e.ctx.CDLeft(fid, skill)
			next := cur + int32(add)
			if next < 0 {
				next = 0
			}
			e.ctx.SetCD(fid, skill, next)
		}
		return nil
	}
	scope, _ := effString(p, "scope")
	ids := []int32{e.env.Caster}
	if scope == "target" {
		ids = e.targetsOf(def)
	}
	for _, fid := range ids {
		if add < 0 {
			// 负值 = 重置（众妙之门 162080「重置目标单位所有技能的冷却回合数」）：
			// AddCDAll 静默改 CD 表、不发 42 通知 → 客户端显示不刷新（真机
			// 2026-12-03 21:50 实证：众妙之门施放后没有任何 42 行）。改为按
			// 技能表逐主动技能 SetCD(0)，SetCD 会登记 42 待发通知。
			e.resetActiveCDs(fid)
			continue
		}
		e.ctx.AddCDAll(fid, add)
		// AddCDAll 只改「已登记 CD 键」：目标从未施放过的主动法术不会 +add
		// （desc「所有主动法术冷却回合数+2」不满足）。按单位技能表补齐未登记
		// 的主动技能 CD（玄之又玄 162050）。
		if add > 0 {
			e.ensureActiveCDsRegistered(fid, add)
		}
	}
	return nil
}

// resetActiveCDs 重置单位技能表里全部主动技能 CD 为 0（众妙之门 162080），
// 逐个 SetCD 以登记 42 待发通知——只改 CD 表不发 42，客户端 CD 显示不会变。
func (e *engine) resetActiveCDs(fid int32) {
	if e.ctx.src == nil {
		return
	}
	skills, ok := e.ctx.src.SkillList(fid)
	if !ok {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return
	}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if len(sid) < 6 {
			continue
		}
		info := data.ByID[sid]
		if info == nil || info.Passive {
			continue
		}
		e.ctx.SetCD(fid, sid, 0)
	}
}

// ensureActiveCDsRegistered 给单位技能表里**尚未登记 CD** 的主动技能补登记
// 初始 CD（=delta），让 AddCDAll 的「所有主动法术 +N」语义成立（玄之又玄
// 162050 desc「使他的所有主动法术冷却回合数+2」；旧实现只改已登记键）。
func (e *engine) ensureActiveCDsRegistered(fid int32, delta int32) {
	if e.ctx.src == nil {
		return
	}
	skills, ok := e.ctx.src.SkillList(fid)
	if !ok {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return
	}
	for _, s := range skills {
		sid := strconv.FormatUint(uint64(s), 10)
		if len(sid) < 6 {
			continue
		}
		info := data.ByID[sid]
		if info == nil || info.Passive {
			continue
		}
		if _, has := e.ctx.CDLeft(fid, sid); has {
			continue
		}
		e.ctx.SetCD(fid, sid, delta)
	}
}

// applyCDSetGroup cd_set_group 效果（圣巫 132090/132100 CD 联动）：
// 按 6 位组前缀从技能目录取出全部 7 位技能 id，给目标逐个 SetCD(rounds)。
// 复用 SetCD→cdNotice→sendPendingCDs 链路，命令 42 自动同步给客户端。
// 数据声明：{"type":"cd_set_group","skill":"132090","scope":"allies",
//
//	"exclude_caster":true,"rounds":8}
func (e *engine) applyCDSetGroup(def Effect) error {
	p := def.Params
	skill, ok := effString(p, "skill")
	if !ok || len(skill) < 6 {
		return fmt.Errorf("cd_set_group 缺 skill/6 位组前缀")
	}
	rounds, hasRounds := effInt(p, "rounds")
	if !hasRounds || rounds <= 0 {
		return fmt.Errorf("cd_set_group 缺 rounds 或非正数")
	}
	group := skill[:6]
	// 目标集合：scope=allies 用本方全体（exclude_caster 再由 targetSpec 过滤），
	// scope=caster/self 仅施法者，缺省回落到效果级/组级 target 声明。
	var ids []int32
	switch scope, _ := effString(p, "scope"); scope {
	case "allies", "ally":
		// 本方所有单位（含尸体）：回魂咒 desc「本方所有人」须覆盖同一效果流内
		// 刚被 revive 的单位——其血量行尚未 applyPlan 落库，resolveTargets 的
		// alive 过滤会把它当尸体排除，导致 CD 联动漏掉被复活者（132100 实测）。
		// 尸体上 CD 无害（死亡单位不施法），且「所有人」字面含尸体。
		for id, u := range e.ctx.positions {
			if u.force != 1 {
				continue
			}
			if effBool(p, "exclude_caster") && id == e.env.Caster {
				continue
			}
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	case "caster", "self":
		ids = []int32{e.env.Caster}
	default:
		ids = e.targetsOf(def)
	}
	if len(ids) == 0 {
		return nil
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return fmt.Errorf("cd_set_group 读技能表: %w", err)
	}
	// CD 表键是完整 7 位技能 id：按组前缀收集各级，逐个写入（未施放过的
	// 队友 cds 表无该键，AdjustCDByGroup 改不到，必须 SetCD 新建）。
	sids := make([]string, 0, 4)
	for id := range data.ByID {
		if len(id) >= 7 && id[:6] == group {
			sids = append(sids, id)
		}
	}
	sort.Strings(sids)
	if len(sids) == 0 {
		return fmt.Errorf("cd_set_group 组 %s 无技能 id", group)
	}
	for _, fid := range ids {
		for _, sid := range sids {
			e.ctx.SetCD(fid, sid, int32(rounds))
		}
	}
	return nil
}

// refreshLingerRounds 同步刷新同 (target,key) 的全部 Linger 剩余回合。
// 状态表 Turns 与 50 行 bout 刷新不代表 Linger 寿命刷新——tickLingers 只认
// Rounds；清源咒（132040）刷新雨泽咒/露华引、传染刷新源（131090）都走这里。
func (e *engine) refreshLingerRounds(target int32, key string, turns int32) {
	for i := range e.ctx.Lingers {
		lt := &e.ctx.Lingers[i]
		if lt.Target == target && lt.Key == key {
			lt.Rounds = turns
		}
	}
}

// applyRefresh refresh 效果（§参数：states/turns/layers_up）：
// 重置指定状态回合数（清源咒刷新雨泽咒/露华引为满回合）；layers_up 供
// 挽歌（三层 dot 层数 +1）。
func (e *engine) applyRefresh(def Effect) error {
	p := def.Params
	states, _ := p["states"].([]any)
	turns, hasTurns := effInt(p, "turns")
	layersUp, _ := effInt(p, "layers_up")
	for _, target := range e.targetsOf(def) {
		for _, x := range states {
			key, ok := x.(string)
			if !ok {
				continue
			}
			if s := e.ctx.FindState(target, key); s != nil {
				if hasTurns && turns > 0 {
					s.Turns = turns
					// 50 行 bout 与服务端状态表刷新后，Linger 的实际寿命必须
					// 同步重置——否则客户端显示 4 回合、HOT 却按旧 Rounds
					// 提前停跳（清源咒 132040 刷新雨泽咒/露华引）。
					e.refreshLingerRounds(target, key, turns)
					if wire, ok := config.StatusWireKey(key); ok {
						bt := turns
						// 同一动作组内已挂过该状态（挽歌 141080：dot(风魂) 段先发
						// 50 行，紧随其后的 refresh(风魂) 再发一条）时**合并**为
						// 一次挂状态、只更新 Bout——否则 composer 的 W5「同组重复
						// 挂同一状态会重置 bout、状态清不掉」直接拒整条计划，
						// 挽歌释放组（含 13 与 51,xuli）全部丢失。
						merged := false
						for i := range e.g.Addons {
							a := &e.g.Addons[i]
							if a.Target == target && a.Key == wire && !a.Clear {
								a.Bout = &bt
								merged = true
								break
							}
						}
						if !merged {
							e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Bout: &bt})
						}
					}
				}
				if layersUp > 0 {
					maxLayers, hasMaxLayers := effInt(p, "max_layers")
					var newLayers int32
					for i := range e.ctx.Lingers {
						lt := &e.ctx.Lingers[i]
						if lt.Target == target && lt.Key == key {
							lt.Layers += layersUp
							if hasMaxLayers && maxLayers > 0 && lt.Layers > maxLayers {
								lt.Layers = maxLayers
							}
							newLayers = lt.Layers
						}
					}
					// 52 状态属性行：客户端 desc_ex 的「风寒叠加层数：%s」靠它显示；
					// 不发的话服务端层数涨了、客户端层数永远停在 1（真机反馈
					// "挽歌不叠加风寒/星落层数"）。合并进已挂的 50 行（builder 的
					// Addon 在 Params 非空时自动跟一条 52），避免同组重复 50 触发 W5。
					if newLayers > 0 {
						if wire, ok := config.StatusWireKey(key); ok {
							params := []int32{newLayers}
							merged := false
							for i := range e.g.Addons {
								a := &e.g.Addons[i]
								if a.Target == target && a.Key == wire && !a.Clear {
									a.Params = params
									merged = true
									break
								}
							}
							if !merged {
								e.g.Addons = append(e.g.Addons, AddonRow{Target: target, Key: wire, Params: params})
							}
							if st := e.ctx.FindState(target, key); st != nil {
								st.Layers = newLayers
							}
						}
					}
				}
			}
		}
	}
	return nil
}

// applyDelayCharge 蓄力延时（招差术 142060：desc「使目标的施法蓄力延时+1」）：
// 给目标累加 ChargeDelay；目标正在蓄力时，releasePendingCharges 会跳过释放并
// 把计划保留到下一回合末（客户端保持 xuli 蓄力动画）。同时挂「迟缓」状态
// （客户端 chihuan，info_fight_status 的 desc 原文即"此目标施法蓄力延时+1"），
// 让玩家在状态栏看到延时生效。
func (e *engine) applyDelayCharge(def Effect) error {
	p := def.Params
	add, _ := effInt(p, "add")
	if add <= 0 {
		add = 1
	}
	state, _ := effString(p, "state")
	turns, _ := effInt(p, "turns")
	if turns <= 0 {
		turns = 1
	}
	if !e.hitChance(p) {
		return nil
	}
	for _, target := range e.targetsOf(def) {
		e.ctx.AddChargeDelay(target, add)
		if state != "" {
			e.applyState(target, state, turns, true, nil, nil, p)
			e.ctx.AddLinger(LingerTick{Target: target, Key: state, Rounds: turns})
		}
	}
	return nil
}

// applyReveal reveal 效果：移除敌方目标的 untargetable 状态（昭明散显形）。
func (e *engine) applyReveal(def Effect) error {
	// states（可选）：只解除声明状态名的「不可选中」状态（昭明散 163090
	//「使对方范围内所有目标隐身单位现身」——只解「隐身」，封印（seal）虽也带
	// untargetable 但不能被昭明散解除）；未声明则保持旧口径（清全部 untargetable）。
	only := map[string]bool{}
	if arr, ok := def.Params["states"].([]any); ok {
		for _, x := range arr {
			if s, ok2 := x.(string); ok2 && s != "" {
				only[s] = true
			}
		}
	}
	for _, target := range e.targetsOf(def) {
		for _, s := range append([]*activeState{}, e.ctx.StatesOf(target)...) {
			if !s.hasTrait("untargetable") {
				continue
			}
			if len(only) > 0 && !only[s.Key] {
				continue
			}
			e.removeStateRows(target, s.Key)
		}
	}
	return nil
}

// applyCopyState copy_state 效果（传染 131090）：把源目标（点选目标 =
// targets[0]）身上的持续伤害状态复制给范围内其它目标，并刷新回合数。
//
// 数据声明：
//
//	{"type":"copy_state","states":["蝎子蛊","钻心蛊"],"refresh_source":true}
//
// states 用**状态集合**而不是单一 "state"：desc 的「巫毒持续伤害效果」是类别，
// 131 系里真实存在并发跳伤的状态只有蝎子蛊/钻心蛊；旧数据写 "巫毒" 在
// statusmap 里没有对应状态键，等于整条效果空转（131090 零生效根因）。
// refresh_source=true 时源目标自身也刷回原始回合（desc「同时刷新这些状态的
// 持续回合数」包含源）。
// applyTransferState 把目标单位身上的某个状态**转移**到施法者自己（通用原语）。
//
// 与 applyCopyState（复制保留源）不同：转移后源状态必须消失（removeStateRows
// 发 51 清除行），目标拿到整份 Linger/属性/参数快照但**不触发 instant 首跳**。
//
// 完全数据驱动：转移哪个状态（state）、触发几率（formula）全部来自 effect_defs，
// 本原语不含任何技能 id / 状态名静态分支。典型数据：魂族 4845 召梦
// （by_id["4845"].effect_defs: type=transfer_state, state=梦魇,
//
//	formula=100*0.5^(iJingjie-5)）。概率用施法者 scope 求值，与 desc 一致。
func (e *engine) applyTransferState(def Effect) error {
	p := def.Params
	key, ok := effString(p, "state")
	if !ok || key == "" {
		return fmt.Errorf("transfer_state 缺 state（数据须声明要转移的状态名）")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	// 触发几率：desc 的 formula（如 100*0.5^(iJingjie-5)）；缺省必中，
	// 保持数据未写 formula 时按确定转移（不猜测概率）。
	chance := 100.0
	if expr, ok := effString(p, "formula"); ok && expr != "" {
		v, err := e.evalFormula(expr)
		if err != nil {
			return fmt.Errorf("transfer_state 几率公式求值失败: %w", err)
		}
		chance = float64(v)
	}
	for _, target := range targets {
		if target == e.env.Caster {
			continue
		}
		st := e.ctx.FindState(target, key)
		if st == nil {
			continue // 目标无该状态：转移无从发生（desc「目标身上的梦魇」）
		}
		if chance < 100 && rand.Float64()*100 >= chance {
			continue
		}
		// 快照 Linger（按值，避免 AddLinger 扩容导致指针悬空），回合数取状态
		// 原始 Turns（与 applyCopyState 同口径），搬到施法者。
		var snap LingerTick
		found := false
		for i := range e.ctx.Lingers {
			if e.ctx.Lingers[i].Target == target && e.ctx.Lingers[i].Key == key {
				snap = e.ctx.Lingers[i]
				found = true
				break
			}
		}
		turns := st.Turns
		if found && snap.Rounds > 0 {
			if turns <= 0 {
				turns = snap.Rounds
			}
		}
		e.copyLingerTo(e.env.Caster, key, snap, turns)
		// 源状态移除（含 51 清除行），完成「转移」语义。
		e.removeStateRows(target, key)
	}
	return nil
}

func (e *engine) applyCopyState(def Effect) error {
	p := def.Params
	var keys []string
	if arr, ok := p["states"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				keys = append(keys, s)
			}
		}
	}
	if len(keys) == 0 { // 单 state 兼容旧声明
		if s, ok := effString(p, "state"); ok && s != "" {
			keys = []string{s}
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("copy_state 缺 state/states")
	}
	targets := e.targetsOf(def)
	if len(targets) == 0 {
		return nil
	}
	src := targets[0]
	refreshSrc := effBool(p, "refresh_source")
	// refresh_states：一并刷新、但**不传播**的巫毒系状态（吸血蛊等非持续
	// 伤害状态）。desc 只写"巫毒持续伤害效果"，用户口径：传染应同时把范围
	// 内已有的吸血蛊回合刷回原始值（2026-12-03 真机反馈"没有刷新吸血蛊"）。
	var refreshOnly []string
	if arr, ok := p["refresh_states"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				refreshOnly = append(refreshOnly, s)
			}
		}
	}
	for _, key := range refreshOnly {
		for _, t := range targets {
			st := e.ctx.FindState(t, key)
			if st == nil || st.Turns <= 0 {
				continue
			}
			for i := range e.ctx.Lingers {
				if e.ctx.Lingers[i].Target == t && e.ctx.Lingers[i].Key == key {
					e.ctx.Lingers[i].Rounds = st.Turns
					break
				}
			}
			if wire, ok := config.StatusWireKey(key); ok {
				bt := st.Turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: t, Key: wire, Bout: &bt})
			}
		}
	}
	for _, key := range keys {
		// 源快照按值拷贝：下面 applyDotState 会 AddLinger（可能扩容 Linger 切片），
		// 持有切片元素指针会悬空。
		var snap LingerTick
		found := false
		for i := range e.ctx.Lingers {
			if e.ctx.Lingers[i].Target == src && e.ctx.Lingers[i].Key == key {
				snap = e.ctx.Lingers[i]
				found = true
				break
			}
		}
		if !found {
			continue
		}
		// 状态表 Turns 是登记时的原始回合（tick 只递减 Linger.Rounds），用它
		// 覆盖回合数才是 desc 说的「刷新」，而不是把快过期的剩余值复制出去。
		turns := snap.Rounds
		if st := e.ctx.FindState(src, key); st != nil && st.Turns > 0 {
			turns = st.Turns
		}
		if refreshSrc {
			snap.Rounds = turns
			for i := range e.ctx.Lingers {
				if e.ctx.Lingers[i].Target == src && e.ctx.Lingers[i].Key == key {
					e.ctx.Lingers[i].Rounds = turns
					break
				}
			}
			if wire, ok := config.StatusWireKey(key); ok {
				bt := turns
				e.g.Addons = append(e.g.Addons, AddonRow{Target: src, Key: wire, Bout: &bt})
			}
		}
		for _, t := range targets {
			if t == src {
				continue
			}
			e.copyLingerTo(t, key, snap, turns)
		}
	}
	return nil
}
