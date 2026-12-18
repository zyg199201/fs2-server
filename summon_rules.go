package fs2server

// summon_rules.go —— 灵兽栏上限与兽笼道具技能（融合 454 / 查询 456 共用）。
//
// 客户端口径：
//   - 灵兽栏上限来自 S2C 424 rpc_client_summon_take_maxsize(max_size)，
//     面板只做 `当前/上限` 展示（panel2/summon/summon_main_panel.lua.dec）。
//   - 兽笼融合面板把「兽笼道具实例 id」传给 454/456，期望服务端提供该兽笼
//     实例的技能列表（net/item.lua.dec rpc_client_summon_shoulong_skills）。

import (
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"math/rand"
	"sort"
)

// SummonMaxCount 灵兽栏上限 = max(3, 3 × 境界)。
func SummonMaxCount(st *PlayerState) int32 {
	if st == nil {
		return 3
	}
	n := int32(st.JIngjie) * 3
	if n < 3 {
		n = 3
	}
	return n
}

// CanAddSummon 是否还能携带灵兽（按 Pos > 0 计数，仓库态不计）。
func CanAddSummon(st *PlayerState) bool {
	if st == nil {
		return false
	}
	var carried int32
	for i := range st.Summons {
		if st.Summons[i].Pos > 0 {
			carried++
		}
	}
	return carried < SummonMaxCount(st)
}

// shoulongSkillCandidates 按兽笼配置生成技能候选（base id）。
// 只取少量匹配图鉴的灵兽技能池，避免遍历整张表导致的启动期开销。
func shoulongSkillCandidates(cType string) []string {
	cfg, ok := summonpkg.ShoulongItem(cType)
	if !ok {
		return nil
	}
	types := summonpkg.SummonNormalTypeIDs(cfg.Race, cfg.Jingjie, 0)
	if len(types) == 0 {
		types = summonpkg.SummonNormalTypeIDs("", 0, 0)
	}
	if len(types) == 0 {
		return nil
	}
	// 随机取至多 4 只匹配灵兽，合并其可点亮技能；兽笼未开宠，没有唯一 typeID。
	perm := rand.Perm(len(types))
	n := len(perm)
	if n > 4 {
		n = 4
	}
	seen := map[string]bool{}
	var out []string
	for i := 0; i < n; i++ {
		_, lib, _ := SummonSkillSetRandom(types[perm[i]], cfg.Jingjie)
		for _, id := range lib {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// ShoulongSkillList 兽笼道具实例的技能列表：首次访问惰性生成 1~3 个并落库，
// 之后同一实例稳定返回同一列表（客户端 456 会缓存到 item.skill_list）。
func ShoulongSkillList(st *PlayerState, instID uint32, cType string) []string {
	if st == nil || instID == 0 {
		return nil
	}
	if st.ShoulongSkills == nil {
		st.ShoulongSkills = map[uint32][]string{}
	}
	if list, ok := st.ShoulongSkills[instID]; ok {
		return list
	}
	pool := shoulongSkillCandidates(cType)
	if len(pool) == 0 {
		return nil
	}
	n := rand.Intn(3) + 1 // 1~3 个（客户端配置无权威数量，待真机调）
	if n > len(pool) {
		n = len(pool)
	}
	perm := rand.Perm(len(pool))
	list := make([]string, 0, n)
	for i := 0; i < n; i++ {
		list = append(list, pool[perm[i]])
	}
	sort.Strings(list)
	st.ShoulongSkills[instID] = list
	return list
}

// ShoulongRoll 一个兽笼实例绑定的「将开出的灵兽」。
// 预览（455→421）与开笼（466）共用，保证预览即所得；开笼后清理。
type ShoulongRoll struct {
	TypeID       uint32
	Grow         uint32
	SkillCap     uint32
	Skills       []string
	SkillLib     []string
	TalentSkills []string
}

// SummonSkillActivateOnOpen 把开宠点亮的技能装进该灵兽**已解锁**的技能孔位。
//
// 兽笼/蛋开出的灵兽固定 1 级（境界 1），孔位能否使用取决于境界与品质档
// （summonSkillSlotJingjie / summonSkillSlotGrow，与客户端 pos_to_jingjie 同表）：
//   - 普通（grow 1）：孔 1 → 1 个；
//   - 稀有（grow 2）：孔 1、2 → 2 个；
//   - 珍品/神品（grow ≥3）：孔 1、2、4 → 3 个。
//
// 依次取点亮列表里的**主动**技能（纯被动不占孔位，口径同 summonSkillCollect），
// 按灵兽境界取档转成完整 id 填入对应孔位；超出孔位的点亮技能保持"只点亮"，
// 玩家升境界/品质后自行拖入。返回切片与 Skills 同形（下标 = 孔位-1），
// 未解锁/无技能的孔位是空串，尾部空串裁掉。
func SummonSkillActivateOnOpen(lib []string, grow, jingjie uint32) []string {
	if len(lib) == 0 {
		return nil
	}
	if grow < 1 {
		grow = 1
	}
	if jingjie < 1 {
		jingjie = 1
	}
	tmp := &SummonInstance{Grow: grow, Jingjie: jingjie}
	skills := make([]string, SummonSkillSlotCount)
	data, _ := skillpkg.LoadSkillData()
	next := 0
	for slot := 1; slot <= SummonSkillSlotCount; slot++ {
		if !SummonSkillSlotUnlocked(tmp, slot) {
			continue
		}
		for next < len(lib) {
			base := lib[next]
			next++
			full, ok := SummonSkillFullIDAt(base, jingjie)
			if !ok {
				continue
			}
			if data != nil {
				if s, _ := summonSkillDataLookup(data, full); s != nil && s.Passive {
					continue // 纯被动只进技能库/专精栏，不占孔位
				}
			}
			skills[slot-1] = full
			break
		}
	}
	for len(skills) > 0 && skills[len(skills)-1] == "" {
		skills = skills[:len(skills)-1]
	}
	return skills
}

// ShoulongPet 取/生成兽笼实例绑定的灵兽：首次访问随机一只并落库，
// 之后同一实例稳定返回（客户端反复预览看到的是同一只）。
// shoulongTypePool 返回「境界 = 兽笼境界」的候选灵兽，按品质→种族逐级放宽。
//
// 数据现状（2026-12-13 统计 116 只灵兽）：缘生境界里 异物/魂/魔 各族只有 1 只，
// 且品质档与笼子对不上，所以「境界 + 种族 + 品质」严格匹配会开天窗，
// 必须允许第二级（境界 + 种族，品质不限）。种族也匹配不到才退到全族。
func shoulongTypePool(sc summonpkg.ShoulongCfg) []uint32 {
	if sc.Jingjie == 0 {
		return nil // 老笼子没解析出境界，交回原口径（不限境界）
	}
	tries := []struct {
		race   string
		rarity uint32
	}{
		{sc.Race, sc.Rarity},
		{sc.Race, 0},
		{"", 0},
	}
	for _, t := range tries {
		if ids := summonpkg.SummonNormalTypeIDs(t.race, sc.Jingjie, t.rarity); len(ids) > 0 {
			return ids
		}
	}
	return nil
}

func ShoulongPet(st *PlayerState, instID uint32, cType string) (ShoulongRoll, bool) {
	if st == nil || instID == 0 {
		return ShoulongRoll{}, false
	}
	if st.ShoulongPets == nil {
		st.ShoulongPets = map[uint32]ShoulongRoll{}
	}
	if roll, ok := st.ShoulongPets[instID]; ok && roll.TypeID != 0 {
		return roll, true
	}
	sc, ok := summonpkg.ShoulongItem(cType)
	if !ok {
		return ShoulongRoll{}, false
	}
	// 用户口径 2026-12-13（修正）：兽笼文案写的是「收服了一只缘生境界的异物宝宝」，
	// 所以开出的灵兽境界必须就是兽笼境界，不能跨境界随机。
	// 之前境界传 0（不限），缘生笼能开出灵虚宝宝，携带境界跟着变成 5，
	// 结果缘生/开光角色点预览都被判「境界不足」，文案也对不上。
	ids := shoulongTypePool(sc)
	if len(ids) == 0 {
		ids = summonpkg.SummonNormalTypeIDs(sc.Race, 0, sc.Rarity)
	}
	if len(ids) == 0 {
		ids = summonpkg.SummonNormalTypeIDs(sc.Race, 0, 0)
	}
	if len(ids) == 0 {
		ids = summonpkg.SummonNormalTypeIDs("", 0, 0)
	}
	if len(ids) == 0 {
		return ShoulongRoll{}, false
	}
	typeID := ids[rand.Intn(len(ids))]
	skillCap := summonpkg.SummonProp(typeID).Jingjie
	if skillCap == 0 {
		skillCap = sc.Jingjie
	}
	if skillCap == 0 {
		skillCap = 1
	}
	roll := ShoulongRoll{TypeID: typeID, Grow: sc.Grow, SkillCap: skillCap}
	if roll.Grow < 1 || roll.Grow > SummonGrowMax {
		roll.Grow = 1
	}
	roll.Skills, roll.SkillLib, roll.TalentSkills = SummonSkillSetRandom(typeID, skillCap)
	// 开出来即可用（用户口径 2026-12-13）：按已解锁孔位把点亮技能装进技能孔。
	roll.Skills = SummonSkillActivateOnOpen(roll.SkillLib, roll.Grow, 1)
	st.ShoulongPets[instID] = roll
	return roll, true
}

// SummonFuseChance 单个技能被领悟的几率（百分比）：技能境界 1 起 50%，
// 每高一阶 -10%（境界 5 为 10%），最低 10%。境界未知按 1 阶处理。
func SummonFuseChance(base string) int {
	j, ok := SummonSkillJingjie(base)
	if !ok || j == 0 {
		j = 1
	}
	c := 60 - int(j)*10
	if c < 10 {
		c = 10
	}
	if c > 50 {
		c = 50
	}
	return c
}

// SummonFuseChanceAdv 高级融合（高级融合石）下的单技能几率：普通几率 +10%，上限 90%。
func SummonFuseChanceAdv(base string) int {
	c := SummonFuseChance(base) + 10
	if c > 90 {
		c = 90
	}
	return c
}

// SummonFuseRoll 对候选技能逐个独立掷骰（用户口径：可能领悟 0 个）。
// adv=true（高级融合石）时每个技能几率 +10%，且保底领悟至少 1 个未学会技能。
func SummonFuseRoll(candidates []string, adv bool) []string {
	if len(candidates) == 0 {
		return nil
	}
	out := make([]string, 0, len(candidates))
	for _, base := range candidates {
		chance := SummonFuseChance(base)
		if adv {
			chance = SummonFuseChanceAdv(base)
		}
		if rand.Intn(100) < chance {
			out = append(out, base)
		}
	}
	if adv && len(out) == 0 {
		out = append(out, candidates[rand.Intn(len(candidates))])
	}
	return out
}
