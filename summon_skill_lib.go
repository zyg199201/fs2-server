package fs2server

// summon_skill_lib.go —— 技能库裁剪与天赋（由 summon_skill.go 拆分，仅文件组织调整，语义不变）。

import (
	skillpkg "fs2server/internal/skill"
	summonpkg "fs2server/internal/summon"
	"log"
	"sort"
	"strconv"
)

// trimSummonSkillLibToJingjie 把点亮列表裁剪到「解锁境界 ≤ 携带境界（图鉴境界）」，
// 并清掉因此失效的已激活技能栏位。
//
// 背景（用户口径 2026-12-13）：
//   - 点亮池的上限是**兽笼预览上显示的携带境界**（= 图鉴境界），而兽笼开出的
//     灵兽恒定为 1 级/境界 1。旧实现按 s.Jingjie（当前境界）裁剪，于是开笼掷出的
//     高境界点亮会在玩家下次登录被整批删掉，已装配栏位一并清空 —— 预览与实物
//     对不上，玩家实打实掉技能。
//   - 早期按全境界池点亮的脏数据仍要清：那批数据的解锁境界高于**图鉴境界**，
//     页签会凭空多出灵虚页。用 max(当前境界, 图鉴境界) 作上限，两头都覆盖。
//
// 幂等：裁干净后再次调用直接返回 false。查不到境界的条目保留（宁可不改，
// 也不要把合法 base 当脏值删掉）。
func trimSummonSkillLibToJingjie(s *SummonInstance) bool {
	if s == nil || len(s.SkillLib) == 0 {
		return false
	}
	limit := s.Jingjie
	if carry := summonpkg.SummonProp(s.TypeID).Jingjie; carry > limit {
		limit = carry
	}
	if limit < 1 {
		limit = 1
	}
	kept := make([]string, 0, len(s.SkillLib))
	cfg := LoadSummonSkillConfig()
	for _, base := range s.SkillLib {
		// 天生技族（jingjie=0）不能留在 SkillLib：客户端会拿 0 去索引境界框
		// （只有 1..5）得到 nil，check_frame 抛错中断整块面板（2026-12-14）。
		if cfg != nil && cfg.zeroAllow[base] {
			continue
		}
		if jj, ok := SummonSkillJingjie(base); ok && jj > limit {
			continue
		}
		kept = append(kept, base)
	}
	if len(kept) == len(s.SkillLib) {
		return false
	}
	if len(kept) == 0 {
		// 极端脏数据：整份点亮都在境界之外。按新规则重掷一次，避免 SkillLib
		// 变空后 ApplySummonGrowth 走"首次构造"分支把全套技能补满。
		_, kept, _ = SummonSkillSetRandom(s.TypeID, limit)
		if len(kept) == 0 {
			return false
		}
	}
	s.SkillLib = kept
	keep := make(map[string]bool, len(kept))
	for _, b := range kept {
		keep[b] = true
	}
	for i, v := range s.Skills {
		if v != "" && !keep[baseOfSkillID(v)] {
			s.Skills[i] = ""
		}
	}
	for len(s.Skills) > 0 && s.Skills[len(s.Skills)-1] == "" {
		s.Skills = s.Skills[:len(s.Skills)-1]
	}
	// 已激活栏被裁空时，从保留的点亮里按已解锁孔位补上主动技能。
	if len(s.Skills) == 0 {
		s.Skills = SummonSkillActivateOnOpen(s.SkillLib, s.Grow, s.Jingjie)
	}
	return true
}

// summonSkillClassOf 返回该 typeID 的种族 class（1..5，0=未知）。
//
// 普通灵兽直接查 info_summon_prop 的 race；神兽若拿不到 race（旧块解析漏最后一条），
// 用它神兽天生技族的 class 兜底：950=仙灵1 / 920=精怪2 / 940=魂3 / 930=魔4 / 960=异物5，
// 这样神兽与同族普通灵兽共用专精池与收集奖励门槛。
func summonSkillClassOf(typeID uint32) uint32 {
	cfg := LoadSummonSkillConfig()
	prop := summonpkg.SummonProp(typeID)
	cls := summonRaceClass[prop.Race]
	if cfg != nil && cfg.RaceClass != nil {
		if v, ok := cfg.RaceClass[prop.Race]; ok {
			cls = v
		}
	}
	if cls == 0 && cfg != nil {
		for _, b := range cfg.signatureBases(typeID) {
			if c := cfg.baseClass[b]; c != 0 {
				cls = c
				break
			}
		}
	}
	return cls
}

// summonSkillCollect 收集境界 ≤ jingjie 的全部主动技能（active 不截断，由调用方
// 决定激活数）与技能库（lib/talents）。
func summonSkillCollect(typeID, jingjie uint32) (active, lib, talents []string, maxActive int) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		log.Printf("summon_skill: 配置不可用，返回空技能库: %v", summonSkillErr)
		return nil, nil, nil, 0
	}
	prop := summonpkg.SummonProp(typeID)
	if jingjie == 0 {
		jingjie = prop.Jingjie
	}
	if jingjie == 0 {
		jingjie = 1
	}
	seen := map[string]bool{}
	data, _ := skillpkg.LoadSkillData()
	maxActive = cfg.Policy.MaxActiveSkills

	take := func(base string) {
		// **天生技族（客户端 jingjie=0）一律不走境界桶**（2026-12-14 真机回归）：
		//  1) 它们进 SkillLib 会让客户端 _listener_lib 用 0 索引境界框（只有 1..5）
		//     得到 nil → check_frame 抛 `attempt to index local 'frame'`，整个
		//     set_target 中断，面板孔位全「未开启」（fslog-0.txt:677）；
		//  2) 其中 611/312/461/164/761 就挂在同族 race[cls][0] 桶里，如果在这里
		//     放行，神兽会同时拿到基础版与神兽版（应替代而非叠加）。
		// 天生技只由下面的 signatureBases 按 typeid 定向下发（takeSig）。
		if cfg.zeroAllow[base] {
			return
		}
		if seen[base] {
			return
		}
		seen[base] = true
		full := cfg.levelFor(base, jingjie)
		if full == "" {
			return // 配置里该族没有可用档：宁可不发，也不发一个客户端解析不了的值
		}
		// SkillLib 发 **base**：客户端 net/summon.lua:116 收到后会给每一项
		// 追加 "1"，面板再 string.sub(id,1,-2) 砍位还原 base 去查境界表。
		// 发完整 id 会被拼成 "61831"、砍位得 "6183"、查表失败 → 孔位全部
		// 「未开启」（2026-12-08 我误改后引发的回归，已回退）。
		lib = append(lib, base)
		if data != nil {
			if s, _ := summonSkillDataLookup(data, full); s != nil && s.Passive {
				// 纯被动只进技能库/专精栏，不进"可使用"列表。
				// 2026-12-16：**不再写 TalentSkills** —— 客户端 tRaceSkillList 只有
				// 「天生技能」「技能奖励」两格（见 summonTalentsForPayload 注释），
				// 塞整库会让第二格显示成一个普通被动/主动技能。
				return
			}
		}
		active = append(active, full)
		talents = append(talents, full)
	}

	// takeSig 只给「天生技」用：进专精栏（tRaceSkillList），不进 SkillLib，
	// 也不参与 5 个孔位的竞争（战斗/面板由 SummonEffectiveSkills 常驻追加）。
	// 专精栏（TalentSkills）最终只有两项：出生技 + 技能收集奖励技，见下方收口。
	takeSig := func(base string) {
		if seen[base] {
			return
		}
		seen[base] = true
		full := cfg.levelFor(base, jingjie)
		if full == "" {
			return
		}
		talents = append(talents, full)
	}

	cls := summonSkillClassOf(typeID)
	// 取档顺序：先 1..境界，最后才是 jingjie=0 的「天生技」。
	// 反过来的话（重构前是全关，开关打开后若 j=0 排前面），境界低时 5 个孔位
	// 会被天生技/技能书占满，境界档技能反而挤不进去。
	order := make([]uint32, 0, jingjie+1)
	for j := uint32(1); j <= jingjie; j++ {
		order = append(order, j)
	}
	if cfg.Policy.IncludeZeroJingjie || len(cfg.zeroAllow) > 0 {
		order = append(order, 0)
	}
	if cls != 0 {
		for _, j := range order {
			for _, b := range cfg.race[cls][j] {
				take(b)
			}
		}
	}
	for _, j := range order {
		for _, b := range cfg.common[j] {
			take(b)
		}
	}
	// 出生技能（普通灵兽的基础版 / 神兽的神兽版）定向下发：
	// 神兽版不挂 race 桶，所以必须在这里按 typeid 显式补进专精栏。
	//
	// **天生技不占技能孔位（用户口径 2026-12-14）**：出生技照客户端设计是独立
	// 「种族技能」栏（tRaceSkillList / supper_summon_panel 的 race_skill_base_id
	// 固定格），常驻生效、不参与 5 个已激活孔位的竞争。所以这里只补 talents
	// （takeSig），不进 SkillLib（客户端 jingjie=0 会让面板崩，见 take 的注释），
	// 再把可能已随境界桶混进 active 的出生技剔掉；战斗端由 SummonEffectiveSkills
	// 无条件追加回来（见 summon_switch.go registerSummonUnit）。
	sigBases := cfg.signatureBases(typeID)
	if len(sigBases) > 0 {
		for _, b := range sigBases {
			takeSig(b)
		}
		if len(active) > 0 {
			sig := make(map[string]bool, len(sigBases))
			for _, b := range sigBases {
				sig[b] = true
			}
			kept := active[:0]
			for _, f := range active {
				if sig[baseOfSkillID(f)] {
					continue
				}
				kept = append(kept, f)
			}
			active = kept
		}
	}
	// 专精栏收口（2026-12-16 用户反馈「技能奖励怎么会是技能」）：客户端把
	// tRaceSkillList 只画两格 —— control62「天生技能」= BIRTH_SKILL 族，
	// control63「技能奖励」= TYPE_TO_SKILL 族（攻 43 / 法 44 / 血 45 / 敏 46，
	// 神兽 910-913，类型文案就是「技能收集奖励，被动技能」）。
	// 以前这里把整库按境界取档的 full id 全塞进去（如花 41 项），第二格于是
	// 显示成列表里第一个非出生技（精怪 3143 隐身）。按语义收口成两项。
	talents = []string{}
	for _, b := range cfg.signatureBases(typeID) {
		if full := cfg.levelFor(b, jingjie); full != "" {
			talents = append(talents, full)
		}
	}
	// 收集奖励档：按技能库（lib）条目数发档，和 SummonCollectRewardSkills 同口径。
	if fam := summonCollectFamilyOf(typeID); fam != "" {
		if tier := summonCollectTier(len(lib), summonSkillClassOf(typeID)); tier > 0 {
			id := fam + strconv.Itoa(tier)
			if data != nil && data.ByID[id] != nil {
				talents = append(talents, id)
			}
		}
	}
	return active, lib, talents, maxActive
}

// SummonSkillFullID 返回某 base 的**默认档**完整 id（该族最小档）。
// 用于 boss 敌方技能与"没有境界上下文"的归一场景。
//
// **注意反方向不成立**：传入已经是完整 id（"391"）时查不到（key 是 base），
// 调用方必须先认完整 id、再当 base 查映射，否则会把正确数据判成脏值。
func SummonSkillFullID(base string) (string, bool) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return "", false
	}
	full, ok := cfg.full[base]
	return full, ok
}

// SummonSkillFullIDAt 按**灵兽境界**取档（policy 生效），与 SummonSkillSet 同口径。
// 迁移旧存档、465 激活归一这类"知道这只宠几境"的场景必须用它，
// 否则会把老档的 base 一律转成最小档，面板等级显示得比客户端预览低。
func SummonSkillFullIDAt(base string, jingjie uint32) (string, bool) {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return "", false
	}
	full := cfg.levelFor(base, jingjie)
	if full == "" {
		return "", false
	}
	return full, true
}

// SummonSkillBasesForTest 暴露已收录的 base 列表（排序后），供等价性断言使用。
func SummonSkillBasesForTest() []string {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return nil
	}
	out := make([]string, 0, len(cfg.levels))
	for b := range cfg.levels {
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}

// SummonSkillBucketBasesForTest 暴露「通用点亮池」可见的 base（common + race 桶）。
// 神兽出生技虽然进索引（要按 typeid 取档），但不挂桶，故不在这个集合里。
func SummonSkillBucketBasesForTest() []string {
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(cfg.levels))
	add := func(b string) {
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	for _, list := range cfg.common {
		for _, b := range list {
			add(b)
		}
	}
	for _, m := range cfg.race {
		for _, list := range m {
			for _, b := range list {
				add(b)
			}
		}
	}
	sort.Strings(out)
	return out
}

// ReissueSummonSkills 按当前配置与「标准下发口径」整套重发三张技能表（v3 迁移）：
//
//	Skills       = SummonSkillSet 的 active 列表（完整 id，主动 ≤ max_active_skills）
//	SkillLib     = base 列表（客户端 net/summon.lua 会给每项拼 "1"）
//	TalentSkills = active + 被动（完整 id）
//
// 为什么整套重发而不是只修错族条目（用户 2026-12-14 指令「现有账号内所有宠物按照标准
// 重新下发技能」）：旧版本还叠加了其它历史偏差——魂/魔错族、天生技缺档、5 孔位被 jj0
// 抢位、出生技顺序错乱。逐条打补丁会把脏状态拼回原样，直接用当下的标准口径重算最干净。
//
// 代价：玩家通过融合/领悟额外得到的、不在标准套装里的技能会被清掉；但 SummonSkillSet
// 只收「境界 ≤ 该宠境界」的配置族谱，本来就不含融合产物，这是本次接受的取舍。
//
// 幂等：SkillVer 已是当前版本直接返回 false。
func ReissueSummonSkills(s *SummonInstance) bool {
	if s == nil || s.SkillVer >= summonSkillVerCurrent {
		return false
	}
	actives, lib, talents := SummonSkillSet(s.TypeID, s.Jingjie)
	s.Skills, s.SkillLib, s.TalentSkills = actives, lib, talents
	s.SkillVer = summonSkillVerCurrent
	log.Printf("summon: 按标准重发技能(ver=%d) summon_id=%d typeid=%d jj=%d 库(base)=%d 专精=%d 已激活=%d",
		summonSkillVerCurrent, s.SummonID, s.TypeID, s.Jingjie, len(lib), len(talents), len(actives))
	return true
}

// SummonBirthSkills 返回该灵兽按 typeid/境界应得的「天生技」完整 id：
// 普通灵兽取同族基础版（6111 下凡 / 3121 直取要害 / 4611 梦魇 / 1641 血魔之躯 /
// 7611 傀儡），5 只神兽取神兽版（9501 天神下凡 / 9201 地涌金莲 / 9301 天魔附体 /
// 9401 灵魂颤抖 / 9601 生死劫）。
//
// 天生技**不占技能孔位**（用户口径 2026-12-14）：它不在 Skills 里，而是由战斗与
// 面板在生效源上无条件并入（见 SummonEffectiveSkills）。境界没填时按图鉴境界回退。
func SummonBirthSkills(s *SummonInstance) []string {
	if s == nil || s.TypeID == 0 {
		return nil
	}
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return nil
	}
	jj := s.Jingjie
	if jj == 0 {
		jj = summonpkg.SummonProp(s.TypeID).Jingjie
	}
	if jj == 0 {
		jj = 1
	}
	bases := cfg.signatureBases(s.TypeID)
	if len(bases) == 0 {
		return nil
	}
	out := make([]string, 0, len(bases))
	for _, b := range bases {
		if full := cfg.levelFor(b, jj); full != "" {
			out = append(out, full)
		}
	}
	return out
}

// SummonIsBirthSkill 判断 base 是否属于该 typeID 的天生技族（基础版或神兽版）。
// 天生技常驻生效、不占孔位，所以「花元宝激活」对它们是纯浪费：465 入口据此拒付。
func SummonIsBirthSkill(typeID uint32, base string) bool {
	if typeID == 0 || base == "" {
		return false
	}
	cfg := LoadSummonSkillConfig()
	if cfg == nil {
		return false
	}
	for _, b := range cfg.signatureBases(typeID) {
		if b == base {
			return true
		}
	}
	return false
}

// SummonEffectiveSkills 是**战斗与面板共用的唯一生效源**：已激活技能 + 天生技 + 收集奖励。
//
// 天生技不占孔位但常驻生效，所以必须在这两处同时并入——只改战斗不改面板会回到
// 「面板加了、战斗没加」（或反过来）的错位，那是 2026-12-08 踩过的坑。
// 收集奖励（class=99 的 43/44/45/46、910-913）同理：按技能库条目数自动发档、
// 不占孔位、不需要领悟（见 summon_collect.go）。
// 返回新切片，不修改实例；同 id 去重，避免神兽出生技在 Skills 里残留时重复登记
// 触发/stats（重复登记会让被动加两次）。
func SummonEffectiveSkills(s *SummonInstance) []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.Skills)+3)
	seen := map[string]bool{}
	for _, id := range s.Skills {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range SummonBirthSkills(s) {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range SummonCollectRewardSkills(s) {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// baseOfSkillID 复刻客户端 string.sub(skill_id, 1, -2)：去掉末尾等级档还原 base。
// 长度不足 2 时返回空串（客户端同样会得到空串，查表必然失败）。
func baseOfSkillID(id string) string {
	if len(id) < 2 {
		return ""
	}
	return id[:len(id)-1]
}

// SummonSkillLibAndTalents 返回技能库（base 列表）与专精栏（完整 id）。
// 迁移与测试用它避开 Skills 那一层。
func SummonSkillLibAndTalents(typeID, jingjie uint32) (lib, talents []string) {
	_, lib, talents = SummonSkillSet(typeID, jingjie)
	return lib, talents
}

// ApplySummonGrowth 已迁移到 summon_growth.go（P1：属性改由实例资质驱动）。
