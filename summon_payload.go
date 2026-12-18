package fs2server

// summon_payload.go —— S2C 406 rpc_client_summon_info 的上线值构造。
//
// **本文件是 406 struct 的唯一权威实现**：handlers/summon.go 的 summonStructMap
// 已改为直接转调 BuildSummonStructMap。早先两份逐字重复（34 字段）——改一份忘
// 另一份就会出现「激活后有效、重登就没了」这类症状（登录补发走本文件、handler
// reply 走 handlers 版）。不能 import handlers（循环依赖），所以实现放在本包。
//
// 打包本身复用 proto.PackCall，见 login.go:sendEnterGame。

import "math"

// summonStringsToIfaces 把 []string 转成 []interface{}：proto.packBasetype 的
// array:-1 只认 []interface{} / []int32 来取长度前缀，直接传 []string 会被
// 当成一个元素（handlers/summon.go:240 同款口径）。
func summonStringsToIfaces(in []string) []interface{} {
	out := make([]interface{}, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// summonPanelClamp 把 base+增量 钁到 int32 正值域（公式可能算出大数或负数）。
func summonPanelClamp(base uint32, delta int64) int32 {
	v := int64(base) + delta
	if v < 0 {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

// BuildSummonStructMapWith 按 rpc.cfg:283-316 的 summon_t（struct63）34 字段顺序供值。
// 打包顺序由 cfg.Structs 的字段顺序保证；这里用 map 按字段名取值，缺字段落零值。
//
// 属性字段叠加**已激活技能 + 内丹**的增量：技能增量来自 SummonPanelAttrs，
// 内丹增量来自 NeidanBonus（需要 PlayerState 才能查到 owner 的内丹）。
// 增量只影响下发值，**不改存档字段**（写回会双算）。
//
// hp/mp 当前值不叠加：上限涨了但当前血量不动（激活技能/内丹不回血）。
// fightpoint（实力）实时计算：基础属性 + 两份增量，与面板属性同源。
func BuildSummonStructMapWith(st *PlayerState, s *SummonInstance) map[string]interface{} {
	if s == nil {
		s = &SummonInstance{}
	}
	// 成长档必须是客户端 GROW_TO_COLOR 的合法下标（1..4），否则取到 nil，
	// 灵兽面板初始化时 set_text_color 报错导致面板打不开（2026-12-06
	// uid=100003 的 grow=100 实证）。越界统一兜底为 1。
	grow := s.Grow
	if grow < 1 || grow > SummonGrowMax {
		grow = 1
	}
	// 已激活技能与内丹的属性增量（nil = 无增量 → 回落裸值）。
	mods := SummonPanelAttrs(s)
	bonus := NeidanBonus(st, s.SummonID, mods)
	merged := mods
	if len(bonus) > 0 {
		merged = make(map[string]int64, len(mods)+len(bonus))
		for k, v := range mods {
			merged[k] = v
		}
		for k, v := range bonus {
			merged[k] += v
		}
	}
	add := func(attr string, base uint32) int32 {
		if merged == nil {
			return summonPanelClamp(base, 0)
		}
		return summonPanelClamp(base, merged[attr])
	}
	return map[string]interface{}{
		"summid":    int32(s.SummonID),
		"typeid":    int32(s.TypeID),
		"pos":       s.Pos,
		"lockinfo":  int32(s.LockInfo),
		"name":      s.Name,
		"grade":     int32(s.Grade),
		"life":      int32(s.Life),
		"grow":      int32(grow),
		"exp":       int32(s.Exp),
		"hp":        int32(s.HP), // 当前值不叠加（激活不回血）
		"maxhp":     add("iHpMax", s.MaxHP),
		"mp":        int32(s.MP), // 同上
		"maxmp":     add("iMpMax", s.MaxMP),
		"att":       add("iAttack", s.Att),
		"spe":       add("iSpeed", s.Spe),
		"def":       add("iDefence", s.Def),
		"qiangdi":   add("iQiangdi", s.QiangDi),
		"qiangshui": add("iQiangshui", s.QiangShui),
		"qianghuo":  add("iQianghuo", s.QiangHuo),
		"qiangfeng": add("iQiangfeng", s.QiangFeng),
		"kangdi":    add("iKangdi", s.KangDi),
		"kangshui":  add("iKangshui", s.KangShui),
		"kanghuo":   add("iKanghuo", s.KangHuo),
		"kangfeng":  add("iKangfeng", s.KangFeng),
		// 暴击**等级**（客户端自行用 get_baoji_odds 换算率，不叠加）
		// 必须叠加 stat_mod + 内丹增量，否则面板看不到内丹给的暴击等级。
		// 物理轨同时叠权威键 iWuliBaojiji 与旧键 iWuliBaoji：战斗侧 critLevel
		// （fightcrit.go）对两键**求和**，灵兽 stat_mod 数据里仍有 12 处写旧键，
		// 面板只读权威键会让旧键给的暴击等级「战斗生效、面板看不到」。
		"phy_baoji":   int32(s.PhyBaoji) + int32(merged["iWuliBaojiji"]) + int32(merged["iWuliBaoji"]),
		"magic_baoji": int32(s.MagicBaoji) + int32(merged["iFashuBaoji"]),
		"tattooId":    int32(s.TattooID),
		"tattooTO":    int32(s.TattooTO),
		"jingjie":     int32(s.Jingjie),
		"fightpoint":  summonFightPoint(s, merged),
		"resid":       int32(s.Resid),
		"qinmi":       int32(s.Qinmi),
		"old_type_id": int32(s.OldTypeID),
		"rarity":      int32(s.Rarity),
	}
}

// BuildSummonStructMap 保留原签名（无 PlayerState 的调用方/测试），等价于不算内丹。
func BuildSummonStructMap(s *SummonInstance) map[string]interface{} {
	return BuildSummonStructMapWith(nil, s)
}

// buildSummonSkillMap 打包 struct66 summon_skill_t。
// 三个数组形态**不能统一**（net/summon.lua:116 只对 SkillLib 拼 "1"）：
// SkillLib 发 base、Skills/TalentSkills 发完整 id。详见 summon_skill.go 头注释。
func buildSummonSkillMap(s *SummonInstance) map[string]interface{} {
	if s == nil {
		return map[string]interface{}{
			"Skills": []interface{}{}, "SkillLib": []interface{}{}, "TalentSkills": []interface{}{},
		}
	}
	return map[string]interface{}{
		"Skills":       summonStringsToIfaces(s.Skills),
		"SkillLib":     summonStringsToIfaces(s.SkillLib),
		"TalentSkills": summonStringsToIfaces(summonTalentsForPayload(s)),
	}
}

// summonTalentsForPayload 返回下发给客户端的专精栏（struct66 TalentSkills）。
//
// 客户端把 tRaceSkillList（= 本字段）只用在**两格**上：
//
//	uitemplate2/summon/灵兽.lua  control62「天生技能」 / control63「技能奖励」
//	panel2/summon/summon_main_panel.lua:1461-1516 update_race_skill
//
// 语义就是两项：
//
//	① 天生技能 = 出生技（SUMMON_CONST.BIRTH_SKILL 族：仙灵 611 / 精怪 312 / 魂 461 /
//	   魔 164 / 异物 761，神兽版 950/920/930/940/960）
//	② 技能奖励 = 类型技能（SUMMON_CONST.TYPE_TO_SKILL：攻 43 / 法 44 / 血 45 / 敏 46；
//	   神兽 info_supper_summon 的 type_skill_base_id 910-913）——info_skill_config 里
//	   这批条的 type 文案就是「技能收集奖励，被动技能」，按技能库条目数发档
//	   （summon_collect.go）。
//
// 客户端在列表不足 2 项时会自己补一个 locked 的 `achieve_id.."1"`（攻型即 431
// 锋芒毕露）当「还没到第一档」的占位，所以奖励技没到手时这里不发它是正确的。
//
// 历史口径（2026-12-06 ~ 2026-12-16）把**整个按境界取档的技能列表**塞进这里
// （如花 41 项），客户端只取前两格 → 第二格显示成第一个非出生技（精怪 3143
// 隐身），玩家看到的就是「技能奖励是个普通主动技能」。2026-12-16 用户反馈后
// 改成按语义重建：**不信任存档内容**，老档（41 项）也直接纠正，无需迁移。
func summonTalentsForPayload(s *SummonInstance) []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, 2)
	out = append(out, SummonBirthSkills(s)...)
	out = append(out, SummonCollectRewardSkills(s)...)
	return out
}

// BuildSummonInfoValues 是 S2C 406 的 3 个上线值（arg_count=4 → 3 个值）：
// struct63 summon_t + struct66 summon_skill_t + int32 effect_list。
// effect_list 没有服务端配置表，先发空数组（客户端按空列表处理）。
func BuildSummonInfoValuesWith(st *PlayerState, s *SummonInstance) []interface{} {
	return []interface{}{BuildSummonStructMapWith(st, s), buildSummonSkillMap(s), []interface{}{}}
}

// BuildSummonInfoValues 保留原签名（无 PlayerState 的调用方/测试）。
func BuildSummonInfoValues(s *SummonInstance) []interface{} {
	return BuildSummonInfoValuesWith(nil, s)
}
