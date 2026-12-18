package fs2server

// fighthandler_trigger.go —— 清场判定与触发器注册（由 fighthandler.go 拆分，仅文件组织调整，语义不变）。

import (
	"encoding/json"
	"fs2server/internal/assets"
	skillpkg "fs2server/internal/skill"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// skillWouldWipeOut 本次施法是否会**打空**（2026-12-09，前置探测）。
//
// 场景：敌方单位已被前一个操作者（如灵兽）全部击杀，本回合后出手的角色再放
// 范围技 —— 敌对目标一个都解析不到，但服务端仍会发一条 13 施法包，落点指向
// 客户端点选的那个**早已消失的敌方格位**，客户端表现就是「角色把技能释放到
// 了空白处」。
//
// 判据（三条同时成立才算打空）：
//
//	① 技能**声明了敌对目标**（有伤害效果，或组级目标 side=enemy）；
//	② 敌对目标**一个都解析不到**（探测 resolveTargets 的结果）；
//	③ 该技能**不产生己方侧效果**（否则是「打空敌人但治疗/增益队友成功」，
//	   仍是一次有效施法，照常发包）。
//
// ★ 本函数**纯探测、不改任何状态**（不改 ctx、不改组行）：必须赶在
// breakActionStates（隐身破除会改 ctx）与效果流之前判定 —— 否则打空时
// 服务端状态已变、客户端却没收到对应的 51/50 行，双端分叉。
//
// 为什么不在组流层（planTargets/ComposeCast 的 0 目标闸）判：「一个敌人都没
// 打中」与「治疗满血队友」（效果被 clamp 成 0、不产行）在那一层同样表现为
// 「没有效果行」，无法区分 —— 早期版本按行数判，误伤了「治疗满血队友」，
// 客户端连施法动画都没有。故改在目标解析层判定。
//
// 基线口径一致：Python 基线 build_fight_aoe_turn 首行 `if not targets:
// return None` —— 0 命中直接不发包。
func skillWouldWipeOut(ctx *TurnCtx, defs []Effect, info *skillpkg.SkillData, cmd FightCmd, env *EffectEnv) bool {
	if !skillTargetsEnemy(defs, info) {
		return false
	}
	// 探测敌对侧目标解析结果。逐个效果用自己的 target 声明探测（side=enemy
	// 的那些），任一效果能解析到敌对目标就不算打空。
	groupSpec := scopeTargetSpec(info)
	for _, d := range defs {
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil {
			spec = groupSpec
		}
		if spec == nil {
			// 效果与组级都无 target 声明 → 引擎口径是「敌方点选单体」兜底
			// （engine.targetsOf → resolveTargets 的 spec==nil 分支）。探测必须
			// 与之一致，否则无声明的 legacy 技（如 1510201 火种，target=null）
			// 会被误判成打空。
			spec = &targetSpec{Side: "enemy", Selector: "single"}
		}
		if spec.Side != "enemy" {
			continue
		}
		// 敌方施法视角翻转（与 engine.targetsOf 同口径）
		probeSpec := spec
		if env != nil && env.EnemyCast {
			probeSpec = flipTargetSpec(probeSpec)
		}
		if probeSpec == nil {
			continue
		}
		targets := resolveTargets(ctx, probeSpec, cmd.OpID, cmd.Force, cmd.Order)
		// resolveTargets 已按 spec.Side=="enemy" 完成寻址，返回的即敌对侧
		// 目标 —— 不再叠加 IsEnemyUnit 过滤（那会与引擎口径分叉：单位类型
		// 登记为非敌方的目标，引擎照样会打，探测却会判成打空）。
		if len(targets) > 0 {
			return false // 能打到敌对目标 → 不是打空
		}
	}
	// 敌对目标一个都解析不到。还要确认该技能**不会**产生己方侧效果 ——
	// 有己方效果段（治疗/增益队友）时，本次施法依然有效，不能拦。
	if skillHasAllyEffect(defs, groupSpec) {
		return false
	}
	return true
}

// skillHasAllyEffect 技能是否可能产生**己方侧**效果（打空判定的第三条）。
//
// 判据：存在一个效果，其 target 声明 side 是 ally/self（或不限定阵营）。
// 不限定阵营的（如 target 缺省 → 回退组级 enemy 声明）按敌对处理，不算己方。
//
// ★ 排除「从属于伤害的己方段」（2026-12-09）：河洛 121070 泣血的 heal 段声明
// count_from_damage_targets —— desc「回复目标的数量等于伤害的目标数量」，
// 治疗数**派生自**伤害数。伤害目标为 0 时该段必然也回复 0 个（applyHeal 里
// count 被覆盖成 LastDamageTargets），它不是独立的己方效果。若不排除，
// 泣血会被判成「有己方效果」→ 打空时不拦截 → 又发出一条落点指向空格的包。
func skillHasAllyEffect(defs []Effect, groupSpec *targetSpec) bool {
	for _, d := range defs {
		// 从属治疗段：治疗数随伤害数 → 不算独立己方效果。
		if effBool(d.Params, "count_from_damage_targets") {
			continue
		}
		spec := parseTargetSpec(mapOf(d.Params["target"]))
		if spec == nil {
			spec = groupSpec
		}
		if spec == nil {
			// 无声明 → 引擎口径是敌方点选单体（不是己方效果）。
			continue
		}
		switch spec.Side {
		case "ally", "self":
			return true
		}
	}
	return false
}

// petSkillDataID 灵兽技能取档（保真口径，2026-12-16 用户拍板）。
//
// 原则：**面板/客户端战斗技能栏看到的技能，就是灵兽实际持有的那一档**（Skills
// 数组里的完整 id，末尾位即技能等级）。客户端 tips 的「技能消耗」、伤害预览、
// 以及「蓝不够变灰」判定（panel2/skill/skill_tips_wnd.lua:127 把 `#k(iGrade)` 代入
// 灵兽自身属性；fight/ui/fight_skill_wnd.lua:109-128 的 lack_of_mp）全部按这条 id
// 算，所以服务端战斗数值也只能取这条，否则面板与实际必然两张皮。
//
// 已废止的旧口径（2026-12-04 引入）：按**灵兽等级** clamp 1..5 取 base+等级。
// 真机 2026-12-16（刺灵 等级 70 / 境界 4 / Skills=["6381",…]）实证后果：
//
//	明鉴 面板「mp:280 / 伤害3188」（6381 × 灵兽等级 70），实扣 102、实打 6007
//	（6385 × 档位 5）——耗蓝少 1.7 倍、伤害多 1.9 倍，而且客户端图标按 280 变灰，
//	与服务端扣蓝判定不同步。
//
// raw 不在库里（族内缺档 / 形态不符）时才退回旧兜底链：同族按灵兽等级取档，
// 再往下找最接近档，最后原样返回——只作为数据缺口的兼容，不参与正常战斗。
func petSkillDataID(ctx *TurnCtx, fid int32, raw string) string {
	if len(raw) < 2 {
		return raw
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return raw
	}
	// ① 保真：灵兽实际持有的那一档就是权威取值，不做任何按等级/境界的换档。
	if info := data.ByID[raw]; info != nil && info.Kind == "pet" {
		return raw
	}
	// ② 兜底（仅数据缺口）：同族按灵兽等级取档，越界 clamp，缺档往下找。
	lv := ctx.SummonGrade(fid)
	if lv < 1 {
		return raw
	}
	base := raw[:len(raw)-1]
	// 满级上限按该技能在 by_id 里的实际最高等级取（910/911/912/913 系是
	// 6 级封顶，写死 5 会让满级灵兽错配到 5 级数值）。
	maxLv := int32(5)
	for id := range data.ByID {
		if len(id) != len(raw) || !strings.HasPrefix(id, base) {
			continue
		}
		if n, e := strconv.Atoi(id[len(base):]); e == nil && int32(n) > maxLv {
			maxLv = int32(n)
		}
	}
	if lv > maxLv {
		lv = maxLv
	}
	cand := base + strconv.Itoa(int(lv))
	if data.ByID[cand] != nil {
		return cand
	}
	// 该档没有条目（数据缺口）时，只在**同族**内往下找最接近的一档。
	// 以前直接 return raw：raw 是面板形态 id，会落进 summonSkillDataLookup 的
	// 前缀归一，2 字 id（"11"/"21"/"31"/"41"/"51"）会命中别的族（"115" 地载等），
	// 造成 A 族技能套 B 族数值。同族往下找不会跨族，最差退回 raw。
	for l := lv - 1; l >= 1; l-- {
		if c := base + strconv.Itoa(int(l)); data.ByID[c] != nil {
			return c
		}
	}
	log.Printf("petSkillDataID: 灵兽技能 %s 缺 %s 档数据（同族 1..%d 档都没有），按原 id %s 处理", base, cand, maxLv, raw)
	return raw
}

// summonSkillDataLookup 灵兽/法宝技能 id 归一查表（体感修复 #68，触发框架 §6.3 复用）。
// 几种 id 形态天然错位，不归一查不到：
//   - 406 下发是**分工**的（net/summon.lua:116 只对 SkillLib 拼 "1"）：
//     SkillLib = base（"618"）、Skills/TalentSkills = 完整 id（"6183"，末尾是真实等级位）。
//     被动登记走 SkillLib ∪ Skills，两种形态都会喂到这里，所以本函数必须
//     **同时**认完整 id 与 base（2026-12-08 我曾误判成"三数组统一完整 id"，
//     又把 base 分支当成历史兼容——它其实是 SkillLib 的正经形态）；
//   - 面板 item 的 skill_id 是客户端自己拼的 base..jingjie，与下发值同档时才等价；
//   - by_id 的 pet key 只保留**最高等级**一条（"6455"/"6185"）；
//   - fabao 是 7 位带等级尾位（"1810401"），原样即命中。
//
// 旧实现只在长度>4 时去尾位：pet 4 位 id（"6451"）不满足、base（"645"）也不在表，
// 恒返回 nil → 灵兽技能施放报"不在 skills_data.json"（真机 2026-12-03 09:39
// op=10000501 实证），纯被动也因此从不进 Passive 分支而混进 Skills。
// 归一顺序：原样 → 去尾位 base → pet 族内按 base 前缀找唯一同族条目。
// 族内两种输入方向都要覆盖：raw 是面板形态 id（"6451"，末尾可能是假想等级位）要以
// raw[:len-1] 为 base 找同长条目；raw 是**旧存档尚未迁移的 base**（"618"）要以
// raw 为 base 找长一位的条目（"6185"）——新存档发完整 id 后原样即命中，
// 但战斗登记读的是实例字段，得容忍迁移前写下的历史数据。
// 返回 (配置, 归一后的 data id)：EffectDefsOf/GroupOf/CostExpr 这类按 id 取配置的
// 调用点必须用第二值——短 id 在 GroupOf 里会回退 by_id 自身，仍会落空。
func summonSkillDataLookup(data *skillpkg.SkillDataFile, raw string) (*skillpkg.SkillData, string) {
	if data == nil || raw == "" {
		return nil, ""
	}
	if info := data.ByID[raw]; info != nil {
		return info, raw
	}
	if len(raw) < 2 {
		return nil, ""
	}
	base := raw[:len(raw)-1]
	// 族内归一以**配置族表**为准，不能直接查 ByID[raw[:len-1]]：
	// base 空间不是前缀无关的（"638" 的 base 是 "63"，而 "63" 可能是别的族
	// 的真实 id），先查会把这个族的 base 输入认成另一条数据（实锤：
	// summonSkillDataLookup("638") 曾返回 "63"）。两个候选都要求「是配置里的
	// 族」，再取该族最高档 —— 与 per-level 数据补齐前「同族多条取最大」一致。
	if cfg := LoadSummonSkillConfig(); cfg != nil {
		for _, cand := range []string{raw, raw[:len(raw)-1]} {
			lvs := cfg.levels[cand]
			if len(lvs) == 0 {
				continue
			}
			id := lvs[maxLevel(lvs)]
			if info := data.ByID[id]; info != nil && info.Kind == "pet" {
				return info, id
			}
		}
	}
	for _, c := range []struct {
		prefix string
		length int
	}{
		{raw, len(raw) + 1}, // raw 即 base："618" → "6185"
		{base, len(raw)},    // raw = base+等级位："6451" → "6455"
	} {
		hit, hitID := (*skillpkg.SkillData)(nil), ""
		for id, info := range data.ByID {
			// 只做 pet 族内归一：跨类型借技由 Kind 闸负责，不在这里放宽
			if info.Kind != "pet" || len(id) != c.length || !strings.HasPrefix(id, c.prefix) {
				continue
			}
			if hitID != "" {
				// per-level 数据补齐后同族必然多条：base 输入按最高等级归一，
				// 保持旧口径（精确等级查找由 petSkillDataID 负责）。
				if id > hitID {
					hit, hitID = info, id
				}
				continue
			}
			hit, hitID = info, id
		}
		if hit != nil {
			return hit, hitID
		}
	}
	return nil, ""
}

// summonPassiveGroup 灵兽被动组 id：hero 组是 6 位前缀；pet base 短于 6 位时
// 全串即组（等级演化由 SkillLib 内多条同前缀 id 覆盖）。
func summonPassiveGroup(sid string) string {
	if len(sid) >= 6 {
		return sid[:6]
	}
	return sid
}

// registerSummonPassives 开战登记灵兽被动技能组（体感修复 #68）：与玩家
// registerPassivesAtStart 同口径（同组取最高级），技能源 = SkillLib ∪ Skills
// 双集合（被动技大多只在技能库，wield 槽未必有）。旧实现只登记玩家 UID，
// 灵兽被动钩子（反震/化灵等）永不触发。
func registerSummonPassives(ctx *TurnCtx, fid int32, skillRaw []string) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		log.Printf("fight: 灵兽被动登记跳过（技能表加载失败）: %v", err)
		return
	}
	seen := map[string]bool{}
	best := map[string]string{}
	for _, raw := range skillRaw {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		info, _ := summonSkillDataLookup(data, raw)
		if info == nil || !info.Passive {
			continue
		}
		g := summonPassiveGroup(raw)
		if info.Grade > 0 {
			// 同组多等级：Grade 字段缺省时按原样保留（pet base 无等级尾位）
			if cur, ok := best[g]; ok {
				if curInfo := data.ByID[cur]; curInfo != nil && curInfo.Grade >= info.Grade {
					continue
				}
			}
		} else if _, ok := best[g]; ok {
			continue
		}
		best[g] = raw
	}
	list := make([]string, 0, len(best))
	for _, sid := range best {
		list = append(list, sid)
	}
	sort.Strings(list)
	ctx.SetPassives(fid, list)
}

// ---------- 蓄力（xuli）判定与数据读取（设计块 B） ----------
//
// skills_data.json 的 xuli 字段是客户端 info_skill_config 权威表的蓄力标记：
// xuli 非 0 = 蓄力技能（本回合所有人动作完成后才释放，蓄力期间挂 xuli 状态
// 特效）。该字段由数据侧追加在 by_id（逐级，49 条）与 by_group（组级，8 条）
// 两处；Go 加载层的 SkillData 未保留它，这里用轻量结构解析一次并缓存——不新增
// 结构体字段、不触碰 skills_data.go（文件所有权在数据侧）。

var (
	skillXuliOnce    sync.Once
	skillXuliByID    map[string]int32   // 7 位技能 id → xuli
	skillXuliByGr    map[string]int32   // 6 位组 id → xuli
	skillXuliImmByID map[string]float64 // 7 位技能 id → 随机蓄力「立即出手」概率
	skillXuliImmByGr map[string]float64 // 6 位组 id → 随机蓄力「立即出手」概率
)

// loadSkillXuli 解析 embed/data/skills_data.json 的 xuli 字段（一次性）。
// 读取/解析失败时退化为空表（蓄力机制关闭、回退改造前行为，不阻断施法）。
func loadSkillXuli() {
	raw, err := assets.EmbedAll.ReadFile("embed/data/skills_data.json")
	if err != nil {
		log.Printf("fight: 蓄力字段 xuli 读取失败（按无蓄力处理）: %v", err)
		return
	}
	type xuliEntry struct {
		Xuli                *int32   `json:"xuli"`
		XuliRandomImmediate *float64 `json:"xuli_random_immediate"`
	}
	var doc struct {
		ByID    map[string]xuliEntry `json:"by_id"`
		ByGroup map[string]xuliEntry `json:"by_group"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		log.Printf("fight: 蓄力字段 xuli 解析失败（按无蓄力处理）: %v", err)
		return
	}
	byID := make(map[string]int32, len(doc.ByID))
	byGr := make(map[string]int32, len(doc.ByGroup))
	immByID := map[string]float64{}
	immByGr := map[string]float64{}
	for k, v := range doc.ByID {
		if v.Xuli != nil && *v.Xuli > 0 {
			byID[k] = *v.Xuli
			if v.XuliRandomImmediate != nil && *v.XuliRandomImmediate > 0 {
				immByID[k] = *v.XuliRandomImmediate
			}
		}
	}
	for k, v := range doc.ByGroup {
		if v.Xuli != nil && *v.Xuli > 0 {
			byGr[k] = *v.Xuli
			if v.XuliRandomImmediate != nil && *v.XuliRandomImmediate > 0 {
				immByGr[k] = *v.XuliRandomImmediate
			}
		}
	}
	skillXuliByID, skillXuliByGr = byID, byGr
	skillXuliImmByID, skillXuliImmByGr = immByID, immByGr
}

// skillXuliOf 技能 id 的蓄力标记（by_id 逐级优先，by_group 6 位组级兜底；
// 无标记返回 0）。纯指令（hold/defense/skill/xuli/空）恒 0——对齐基线
// _is_charge_skill_id 的"纯指令不是技能 id"口径。
func skillXuliOf(skillID string) int32 {
	switch skillID {
	case "", "hold", "defense", "skill", "xuli":
		return 0
	}
	skillXuliOnce.Do(loadSkillXuli)
	if v, ok := skillXuliByID[skillID]; ok {
		return v
	}
	if len(skillID) >= 6 {
		if v, ok := skillXuliByGr[skillID[:6]]; ok {
			return v
		}
	}
	return 0
}

// skillXuliImmediateChance 随机蓄力的「立即出手」概率（0 = 非随机蓄力）。
// 153060 徐缓无常：蓄力 1~2 回合，1 回合（概率 50%）当前回合直接出手，
// 2 回合下回合出手。
func skillXuliImmediateChance(skillID string) float64 {
	switch skillID {
	case "", "hold", "defense", "skill", "xuli":
		return 0
	}
	skillXuliOnce.Do(loadSkillXuli)
	if v, ok := skillXuliImmByID[skillID]; ok {
		return v
	}
	if len(skillID) >= 6 {
		if v, ok := skillXuliImmByGr[skillID[:6]]; ok {
			return v
		}
	}
	return 0
}

// skillIsChargeSkill 该技能是否蓄力技（xuli>0）。判定唯一入口：handler 产姿势/
// 释放计划、settleTurn 排序与缓存分发都调它，避免两处口径漂移。
func skillIsChargeSkill(skillID string) bool {
	return skillXuliOf(skillID) > 0
}

// isChargeCmd 该条 325 指令是否蓄力技施放（settleTurn 排序用）：只有 skill
// 指令带技能 id；其余指令（hold/attack/defense/…）恒非蓄力。
func isChargeCmd(cmd FightCmd) bool {
	return cmd.Action == "skill" && skillIsChargeSkill(cmd.SkillID)
}

// chargePoseBout 蓄力状态 bout：固定 999（客户端约定的「永久」）。客户端
// cmd_bout_end(20) 会把 addon_bout != 999 的状态 -1、减到 0 自动 clear
// （fighter.lua.dec:181-188）——本回合内任何一条 20 都会让 xuli 闪一下就没，
// 999 让它只认释放组的 51,self,xuli（基线 _send_charge_pose 同款）。
const chargePoseBout = int32(999)

// chargeStateKey 蓄力状态键（fight_status 表内 addon_id "xuli" = 蓄力）。
const chargeStateKey = "xuli"

// chargePosePlan 蓄力姿势组：7,skill / 1 / 50,self,xuli,999 / 2 / 8（无 13、
// 无 12）。姿势必须在本回合开始时（施放阶段）就发——压到回合末释放时再发的话
// 特效一闪就没，玩家看到的是"蓄力没蓄成"（基线 _send_charge_pose 注释口径）。
func chargePosePlan(cmd FightCmd) CastPlan {
	bout := chargePoseBout
	return CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		NoCast:   true,
		Groups: []ActionGroup{{
			Addons: []AddonRow{{Target: cmd.OpID, Key: chargeStateKey, Bout: &bout}},
		}},
	}
}

// chargeReleasePlan 蓄力释放计划：正常施法组（13 + 效果行）+ 组末
// 51,self,xuli 清蓄力状态（设计块 B 第 2/5 点）。Target 的 Addons 在 composer
// 里排在 2 之前、13/12 之后——与基线 b.clear_addon(s.uid,"xuli") 后 Build 同款：
// 蓄力特效与状态文字在同一帧消失。
func chargeReleasePlan(cmd FightCmd, g ActionGroup) CastPlan {
	g.Addons = append(g.Addons, AddonRow{Target: cmd.OpID, Key: chargeStateKey, Clear: true})
	return CastPlan{
		CasterID: cmd.OpID,
		SkillID:  cmd.SkillID,
		Force:    cmd.Force,
		Order:    cmd.Order,
		Release:  true,
		Groups:   []ActionGroup{g},
	}
}

// registerPlayerTriggers 开战登记玩家技能表里的触发声明（设计块 G 第 2 点）。
// 与 registerSummonTriggers 同口径，数据源是玩家 st.Skills（含被动技——风怒
// 1410701-04 是 passive）；收集/去重（按 6 位组前缀取最高级，防同一 trigger
// 被 4 个等级各登记一次 → 一次西风烈叠 4 层）收敛在
// fighttrigger.collectPlayerTriggers（effect-target 写范围），本函数只做
// LoadSkillData + AddTriggers。此前玩家路径只有 registerPassivesAtStart 的
// 被动组登记，cast 事件无人消费。
func registerPlayerTriggers(ctx *TurnCtx, fid int32, skills []uint32) {
	if len(skills) == 0 {
		return
	}
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		log.Printf("fight: 玩家触发登记跳过（技能表加载失败）: %v", err)
		return
	}
	ctx.AddTriggers(fid, collectPlayerTriggers(data, skills))
}
