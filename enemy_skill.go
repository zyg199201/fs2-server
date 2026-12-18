package fs2server

// enemy_skill.go —— 无极玄关敌方职业技能（2026-12-06 设计 §7）。
//
// 人形敌人取六门派主动技能，怪物敌人取五系灵兽主动技能；按 damage/control/
// support 定位组合成 3 个（首领 4 个）技能。技能池与定位全部由 skills_data /
// summon_skill 数据推导，Go 侧不写死技能 id。

import (
	skillpkg "fs2server/internal/skill"
	"math"
	"math/rand"
	"sort"
)

// EnemySkill 一个敌方主动技能（设计 §4.2/§4.6.1）。
type EnemySkill struct {
	ID       string // skills_data by_id 可查的 id
	Name     string
	Category string // damage / control / support
	MPNeed   int32  // 施放耗蓝（SkillData.Need 求值）
	CD       int    // 冷却回合（0 → 内置 1）
	// Xuli 蓄力标记（skills_data xuli>0）：本回合只发姿势，下回合释放。
	Xuli int32
	// GrantsStates 该技能授予自身的状态（buff 效果 target=side:self）。
	GrantsStates []string
	// ConsumesStates 该技能消耗的状态（lianji_state / consume_state）。
	ConsumesStates []string
	// Heal 技能是否含治疗效果（AI 残血自愈/救友判定）。
	Heal bool
}

// enemySkillCategory 按 SkillData 的效果类别归入三大定位（设计 §7.3）。
func enemySkillCategory(data *skillpkg.SkillDataFile, dataID string) string {
	if data == nil {
		return ""
	}
	group := data.GroupOf(dataID)
	if group == nil {
		return ""
	}
	cats := make([]string, 0, len(group.Effects)+1)
	if group.Category != "" {
		cats = append(cats, group.Category)
	}
	cats = append(cats, group.Effects...)
	for _, c := range cats {
		switch c {
		case "damage", "damage_single", "damage_aoe", "dot":
			return "damage"
		case "control", "debuff":
			return "control"
		case "heal", "buff", "shield":
			return "support"
		}
	}
	return ""
}

// humanEnemySkillPool 人形技能池：门派技能过滤被动与不可施放项（无 effect_defs）。
func humanEnemySkillPool(data *skillpkg.SkillDataFile, schoolID int32, grade uint32) []string {
	if data == nil {
		return nil
	}
	out := []string{}
	for _, id := range SkillsForSchool(data, schoolID, grade) {
		info := data.ByID[id]
		if info == nil || info.Passive {
			continue
		}
		if len(data.EffectDefsOf(id)) == 0 {
			continue
		}
		out = append(out, id)
	}
	return out
}

// SummonRaceSkillIDs 怪物技能池：种族技能 ∪ 公共技能（设计 §7.2）。
// 低境界技能一并并入（1..jingjie），保证低段也有可选技能；base id 用 full
// 补成完整 id，缺 full 的跳过。
func SummonRaceSkillIDs(race string, jingjie uint32) []string {
	summonSkillOnce.Do(loadSummonSkills)
	class := summonRaceClass[race]
	if class == 0 || jingjie == 0 {
		return nil
	}
	data, _ := skillpkg.LoadSkillData()
	seen := map[string]bool{}
	out := []string{}
	add := func(base string) {
		if seen[base] {
			return
		}
		seen[base] = true
		full, ok := summonSkillData.full[base]
		if !ok {
			return // 设计：缺 full 的跳过
		}
		if data != nil {
			info, dataID := summonSkillDataLookup(data, full)
			if info == nil || info.Passive || len(data.EffectDefsOf(dataID)) == 0 {
				return
			}
			full = dataID
		}
		out = append(out, full)
	}
	for j := uint32(1); j <= jingjie; j++ {
		for _, base := range summonSkillData.race[class][j] {
			add(base)
		}
	}
	for j := uint32(1); j <= jingjie; j++ {
		for _, base := range summonSkillData.common[j] {
			add(base)
		}
	}
	return out
}

// newEnemySkill 把技能 id 转成可施放的 EnemySkill（MPNeed/CD/定位一并求值）。
// 不可查、纯被动、无结构化效果声明的技能返回 ok=false。
func newEnemySkill(data *skillpkg.SkillDataFile, id string, grade int32) (EnemySkill, bool) {
	if data == nil || id == "" {
		return EnemySkill{}, false
	}
	info := data.ByID[id]
	dataID := id
	if info == nil {
		info, dataID = summonSkillDataLookup(data, id)
	}
	if info == nil || info.Passive {
		return EnemySkill{}, false
	}
	if len(data.EffectDefsOf(dataID)) == 0 {
		return EnemySkill{}, false
	}
	category := enemySkillCategory(data, dataID)
	if category == "" {
		return EnemySkill{}, false
	}
	need := int32(0)
	if expr := data.CostExpr(dataID); expr != "" {
		scope := map[string]uint64{"iGrade": uint64(grade)}
		if v, err := evalSkillExpr(expr, scope); err == nil && v <= math.MaxInt32 {
			need = int32(v)
		}
	}
	cd := info.CD
	if cd <= 0 {
		cd = 1
	}
	sk := EnemySkill{ID: dataID, Name: info.Name, Category: category, MPNeed: need, CD: cd,
		Xuli: skillXuliOf(dataID)}
	// 从效果声明推导连招元数据（设计 §4.6.1，不写死技能 id）。
	group := data.GroupOf(dataID)
	groupSide := ""
	if group != nil {
		if gs := parseTargetSpec(group.Target); gs != nil {
			groupSide = gs.Side
		}
	}
	grants := map[string]bool{}
	consumes := map[string]bool{}
	for _, d := range data.EffectDefsOf(dataID) {
		switch d.Type {
		case "buff":
			if st, ok := effString(d.Params, "state"); ok && st != "" {
				side := groupSide
				if t := parseTargetSpec(mapOf(d.Params["target"])); t != nil && t.Side != "" {
					side = t.Side
				}
				if side == "self" {
					grants[st] = true
				}
			}
		case "heal":
			sk.Heal = true
		}
		if ls, ok := effString(d.Params, "lianji_state"); ok && ls != "" {
			consumes[ls] = true
		}
		if cs, ok := effString(d.Params, "consume_state"); ok && cs != "" {
			consumes[cs] = true
		}
	}
	for st := range grants {
		sk.GrantsStates = append(sk.GrantsStates, st)
	}
	for st := range consumes {
		sk.ConsumesStates = append(sk.ConsumesStates, st)
	}
	sort.Strings(sk.GrantsStates)
	sort.Strings(sk.ConsumesStates)
	return sk, true
}

// findComboPair 在技能池中找一对「A 授予状态 → B 消耗同一状态」的连招对
// （设计 §4.6.5）。同一技能既授予又消耗时跳过（按普通技能处理）。
func findComboPair(data *skillpkg.SkillDataFile, pool []string, grade int32) (string, string) {
	type entry struct {
		id      string
		grant   map[string]bool
		consume map[string]bool
	}
	ents := make([]entry, 0, len(pool))
	for _, id := range pool {
		sk, ok := newEnemySkill(data, id, grade)
		if !ok || len(sk.GrantsStates) == 0 {
			continue
		}
		g := make(map[string]bool, len(sk.GrantsStates))
		for _, st := range sk.GrantsStates {
			g[st] = true
		}
		c := make(map[string]bool, len(sk.ConsumesStates))
		for _, st := range sk.ConsumesStates {
			c[st] = true
		}
		ents = append(ents, entry{id: sk.ID, grant: g, consume: c})
	}
	for _, a := range ents {
		for _, b := range ents {
			if a.id == b.id {
				continue
			}
			for st := range a.grant {
				if b.consume[st] {
					return a.id, b.id
				}
			}
		}
	}
	return "", ""
}

// buildEnemySkills 按定位组合技能（设计 §7.4）：
//
//	damage  → 3 damage
//	control → 2 control + 1 damage
//	support → 1 support + 2 damage
//
// 分类不足时先用 damage 补，再用池内任意主动技能补；首领额外加 1 个未选中的
// 最高伤害技能（按 damage 池顺序取第一个未选中的）。
func buildEnemySkills(data *skillpkg.SkillDataFile, pool []string, role string, boss bool, rng *rand.Rand, grade int32) []EnemySkill {
	if data == nil || len(pool) == 0 {
		return nil
	}
	byCat := map[string][]string{"damage": {}, "control": {}, "support": {}}
	all := []string{}
	seen := map[string]bool{}
	for _, id := range pool {
		if seen[id] {
			continue
		}
		seen[id] = true
		cat := enemySkillCategory(data, id)
		if cat == "" {
			continue
		}
		byCat[cat] = append(byCat[cat], id)
		all = append(all, id)
	}
	// 按固定顺序洗牌（map range 顺序随机，会让固定种子失效）。
	for _, cat := range []string{"damage", "control", "support"} {
		ids := byCat[cat]
		rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	}
	rng.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })

	want := []string{"damage", "damage", "damage"}
	switch role {
	case "control":
		want = []string{"control", "control", "damage"}
	case "support":
		want = []string{"support", "damage", "damage"}
	}
	count := 3
	if boss {
		count = 4
	}
	picked := map[string]bool{}
	out := make([]EnemySkill, 0, count)
	add := func(id string) bool {
		if id == "" || picked[id] || len(out) >= count {
			return false
		}
		sk, ok := newEnemySkill(data, id, grade)
		if !ok {
			return false
		}
		picked[id] = true
		out = append(out, sk)
		return true
	}
	// 连招对优先（设计 §4.6.5）：授予 A 与消耗 B 同时在池中时强制成对入选，
	// 保证人形稳定拿到「祭剑 + 战击」，不会随机只抽到其中一个。
	if aID, bID := findComboPair(data, pool, grade); aID != "" && len(out)+2 <= count {
		add(aID)
		add(bID)
	}
	for _, cat := range want {
		for _, id := range byCat[cat] {
			if add(id) {
				break
			}
		}
	}
	// 补足：先用 damage，再用任意主动技能（设计 §7.4）。
	for _, id := range byCat["damage"] {
		if len(out) >= count {
			break
		}
		add(id)
	}
	for _, id := range all {
		if len(out) >= count {
			break
		}
		add(id)
	}
	// 首领第 4 个：池里未选中的最高伤害技能（按 damage 池顺序）。
	if boss && len(out) < count {
		for _, id := range byCat["damage"] {
			if add(id) {
				break
			}
		}
	}
	return out
}
