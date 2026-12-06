package fs2server

// summon_payload.go —— S2C 406 rpc_client_summon_info 的上线值构造。
//
// 字段映射只读复制自 handlers/summon.go 的 summonStructMap / summonSkillMap /
// summonInfoValues（:267 / :252 / :311），不能 import handlers —— handlers 反向
// import fs2server；若主包再 import handlers 就是循环依赖（server.go Handler 接口
// 处已有同款说明）。打包本身复用 proto.PackCall，见 login.go:sendEnterGame。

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

// buildSummonStructMap 按 rpc.cfg:282-316 的 summon_t（struct63）34 字段顺序供值。
// 打包顺序由 cfg.Structs 的字段顺序保证；这里用 map 按字段名取值，缺字段落零值。
func buildSummonStructMap(s *SummonInstance) map[string]interface{} {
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
	return map[string]interface{}{
		"summid":      int32(s.SummonID),
		"typeid":      int32(s.TypeID),
		"pos":         s.Pos,
		"lockinfo":    int32(s.LockInfo),
		"name":        s.Name,
		"grade":       int32(s.Grade),
		"life":        int32(s.Life),
		"grow":        int32(grow),
		"exp":         int32(s.Exp),
		"hp":          int32(s.HP),
		"maxhp":       int32(s.MaxHP),
		"mp":          int32(s.MP),
		"maxmp":       int32(s.MaxMP),
		"att":         int32(s.Att),
		"spe":         int32(s.Spe),
		"def":         int32(s.Def),
		"qiangdi":     int32(s.QiangDi),
		"qiangshui":   int32(s.QiangShui),
		"qianghuo":    int32(s.QiangHuo),
		"qiangfeng":   int32(s.QiangFeng),
		"kangdi":      int32(s.KangDi),
		"kangshui":    int32(s.KangShui),
		"kanghuo":     int32(s.KangHuo),
		"kangfeng":    int32(s.KangFeng),
		"tattooId":    int32(s.TattooID),
		"tattooTO":    int32(s.TattooTO),
		"jingjie":     int32(s.Jingjie),
		"fightpoint":  int32(s.FightPoint),
		"phy_baoji":   int32(s.PhyBaoji),
		"magic_baoji": int32(s.MagicBaoji),
		"resid":       int32(s.Resid),
		"qinmi":       int32(s.Qinmi),
		"old_type_id": int32(s.OldTypeID),
		"rarity":      int32(s.Rarity),
	}
}

// buildSummonSkillMap 打包 struct66 summon_skill_t。
// SkillLib 发服务端原始技能 id，不追加客户端显示的等级后缀 "1"。
func buildSummonSkillMap(s *SummonInstance) map[string]interface{} {
	if s == nil {
		return map[string]interface{}{
			"Skills": []interface{}{}, "SkillLib": []interface{}{}, "TalentSkills": []interface{}{},
		}
	}
	return map[string]interface{}{
		"Skills":       summonStringsToIfaces(s.Skills),
		"SkillLib":     summonStringsToIfaces(s.SkillLib),
		"TalentSkills": summonStringsToIfaces(s.TalentSkills),
	}
}

// BuildSummonInfoValues 是 S2C 406 的 3 个上线值（arg_count=4 → 3 个值）：
// struct63 summon_t + struct66 summon_skill_t + int32 effect_list。
// effect_list 没有服务端配置表，先发空数组（客户端按空列表处理）。
func BuildSummonInfoValues(s *SummonInstance) []interface{} {
	return []interface{}{buildSummonStructMap(s), buildSummonSkillMap(s), []interface{}{}}
}
