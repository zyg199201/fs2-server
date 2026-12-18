package fs2server

// xinfa_config.go —— 心法系统（module/xinfa）的静态配置与数值公式。
//
// 数据来源（全部为客户端可见的确定性数据，不臆造随机结果）：
//   - 20 个心法的 id / skill_id / 所属分类 / 名称 / 加成属性名：
//     data\info\info_xinfa.lua.dec（10001..10020）
//   - 技能 id 1830101..1832001 在 info_skill_config.lua.dec 里 type="心法"、grade=45
//     → 心法单条等级上限取 45（该字段是配置表里唯一与等级相关的确定性数值）
//   - 「每点声望可兑换 10 点心法熟练度」「心法秘录 +100 熟练 / 高级心法秘录 +200 熟练」
//     「心法等级上限和人物境界有关」「每天可累计一本秘录使用次数」
//     均来自客户端 xinfa_main_panel.lua.dec 的说明文案（属权威口径）
//
// 标注「待真机调」的数值：服务端没有对应配置表，只能取面板默认或最小可用值，
// 接入真机后按运营口径调整，**不要**在这里引入随机。

// XinfaDef 是一个心法的静态定义。
//
// Tips1/Tips2 对应 info_xinfa.lua.dec 的 dyn_tips / dyn_tips_2（客户端只用于拼
// 提示文本）。Coef1/Coef2 是「每级效果值」，客户端展示的
// iEffectValue[n] = Coef[n] * level。
type XinfaDef struct {
	ID      uint32
	SkillID uint32
	Type    int32 // 1 攻击类 / 2 防御类 / 3 进阶类
	Name    string
	Tips1   string
	Tips2   string
	Coef1   int64
	Coef2   int64
}

const (
	// XinfaTypeAttack 攻击类（乾坤/烈火/地怒/风魂/水明/紫薇/凌波）。
	XinfaTypeAttack int32 = 1
	// XinfaTypeDefend 防御类（刚毅/赤焰/地灵/风雅/水调）。
	XinfaTypeDefend int32 = 2
	// XinfaTypeImprove 进阶类（器定/寸芒/破军/神佑/飞霜/乘风/残月/两仪）。
	XinfaTypeImprove int32 = 3

	// XinfaMaxLevel 单心法等级上限：取 info_skill_config.lua.dec 里 183xxxx 的
	// grade=45（20 条心法一致）。
	XinfaMaxLevel int32 = 45

	// XinfaExpPerLevelBase 升 1 级所需熟练度的基数：
	// need(level) = XinfaExpPerLevelBase * (level + 1)。
	// 客户端只显示服务端下发的 iNeedXinfa，没有配置来源，取整百的线性曲线（待真机调）。
	XinfaExpPerLevelBase uint32 = 100

	// XinfaShengWangPerExp 1 点声望兑换的熟练度（客户端说明：「每点声望可兑换
	// 10 点心法熟练度」）。
	XinfaShengWangPerExp uint32 = 10

	// XinfaMaxShengWang 声望上限。客户端说明「声望上限和 VIP 等级有关」，
	// 服务端没有 VIP 配置，取固定值（待真机调）。
	XinfaMaxShengWang uint32 = 10000

	// XinfaBookDailyLimit 每日心法秘录使用次数上限（客户端说明「每天可累计一本
	// 秘录使用次数」，具体次数无配置来源，待真机调）。
	XinfaBookDailyLimit int32 = 5

	// XinfaExpPerBook 心法秘录 ZH00390 每次 +100 熟练（客户端说明）。
	XinfaExpPerBook uint32 = 100
	// XinfaExpPerBookHigh 高级心法秘录 ZH00391 每次 +200 熟练（客户端说明）。
	XinfaExpPerBookHigh uint32 = 200

	// XinfaJingjieLevelStep 每个境界可解锁的心法等级：maxLevel = 境界 * 10，
	// 再与 XinfaMaxLevel 取小（客户端说明「心法等级上限和人物境界有关」，待真机调）。
	XinfaJingjieLevelStep int32 = 10

	// XinfaQingxinBase 清心丹（ZH00516/ZH00580）重置心法的基准需求量：
	// need = 心法总等级 / XinfaQingxinBase + 1（待真机调）。
	XinfaQingxinBase int32 = 10

	// 心法秘录物品 cType。
	XinfaItemBook     = "ZH00390"
	XinfaItemBookHigh = "ZH00391"
	// 清心丹 cType（重置心法）。
	XinfaItemQingxin     = "ZH00516"
	XinfaItemQingxinHigh = "ZH00580"

	// 声望产出（运营口径：每关给多少）。
	//	无极玄关每通关 1 层 → 10 点；
	//	杀劫副本（蚩尤重生 / 地宫挑战等）每通关 1 关 → 30 点。
	// 达到 XinfaMaxShengWang 后不再增加（客户端面板显示 上限/上限）。
	XinfaShengWangPerXuanguan uint32 = 10
	XinfaShengWangPerCopyStep uint32 = 30
)

// XinfaDefs 20 个心法的静态定义，顺序与 info_xinfa.lua.dec 一致。
//
// 效果系数 Coef1/Coef2 统一取 1（即「每级 +1 点」）：服务端没有任何效果数值
// 配置表，取最小可用值以保证面板与战斗属性口径自洽（待真机调）。
var XinfaDefs = []XinfaDef{
	{ID: 10001, SkillID: 1830101, Type: XinfaTypeAttack, Name: "乾坤", Tips1: "攻击", Coef1: 1},
	{ID: 10002, SkillID: 1830201, Type: XinfaTypeAttack, Name: "烈火", Tips1: "强火", Coef1: 1},
	{ID: 10003, SkillID: 1830301, Type: XinfaTypeAttack, Name: "地怒", Tips1: "强地", Coef1: 1},
	{ID: 10004, SkillID: 1830401, Type: XinfaTypeAttack, Name: "风魂", Tips1: "强风", Coef1: 1},
	{ID: 10005, SkillID: 1830501, Type: XinfaTypeAttack, Name: "水明", Tips1: "强水", Coef1: 1},
	{ID: 10006, SkillID: 1830601, Type: XinfaTypeDefend, Name: "刚毅", Tips1: "防御", Coef1: 1},
	{ID: 10007, SkillID: 1830701, Type: XinfaTypeDefend, Name: "赤焰", Tips1: "抗火", Coef1: 1},
	{ID: 10008, SkillID: 1830801, Type: XinfaTypeDefend, Name: "地灵", Tips1: "抗地", Coef1: 1},
	{ID: 10009, SkillID: 1830901, Type: XinfaTypeDefend, Name: "风雅", Tips1: "抗风", Coef1: 1},
	{ID: 10010, SkillID: 1831001, Type: XinfaTypeDefend, Name: "水调", Tips1: "抗水", Coef1: 1},
	{ID: 10011, SkillID: 1831101, Type: XinfaTypeAttack, Name: "紫薇", Tips1: "气血", Tips2: "法力", Coef1: 1, Coef2: 1},
	{ID: 10012, SkillID: 1831201, Type: XinfaTypeAttack, Name: "凌波", Tips1: "速度", Coef1: 1},
	{ID: 10013, SkillID: 1831301, Type: XinfaTypeImprove, Name: "器定", Tips1: "物理暴击等级", Coef1: 1},
	{ID: 10014, SkillID: 1831401, Type: XinfaTypeImprove, Name: "寸芒", Tips1: "物理暴击程度", Coef1: 1},
	{ID: 10015, SkillID: 1831501, Type: XinfaTypeImprove, Name: "破军", Tips1: "物理破防等级", Coef1: 1},
	{ID: 10016, SkillID: 1831601, Type: XinfaTypeImprove, Name: "神佑", Tips1: "物理免疫等级", Coef1: 1},
	{ID: 10017, SkillID: 1831701, Type: XinfaTypeImprove, Name: "飞霜", Tips1: "法术暴击等级", Coef1: 1},
	{ID: 10018, SkillID: 1831801, Type: XinfaTypeImprove, Name: "乘风", Tips1: "法术暴击程度", Coef1: 1},
	{ID: 10019, SkillID: 1831901, Type: XinfaTypeImprove, Name: "残月", Tips1: "法术穿透等级", Coef1: 1},
	{ID: 10020, SkillID: 1832001, Type: XinfaTypeImprove, Name: "两仪", Tips1: "法术抗性等级", Coef1: 1},
}

// xinfaDefIndex 是 ID → 定义的下标索引。
var xinfaDefIndex = func() map[uint32]int {
	m := make(map[uint32]int, len(XinfaDefs))
	for i := range XinfaDefs {
		m[XinfaDefs[i].ID] = i
	}
	return m
}()

// XinfaDefByID 按心法 id 取定义。
func XinfaDefByID(id uint32) (XinfaDef, bool) {
	idx, ok := xinfaDefIndex[id]
	if !ok {
		return XinfaDef{}, false
	}
	return XinfaDefs[idx], true
}

// XinfaMaxLevelForJingjie 返回某境界下心法可升到的等级上限。
//
// 境界按 1..5 计（与 equip_legacy 的 LegacyJingjieByLevel 同一口径），
// 每级境界解锁 XinfaJingjieLevelStep 级，并与 XinfaMaxLevel 取小。
func XinfaMaxLevelForJingjie(jingjie int32) int32 {
	if jingjie < 1 {
		jingjie = 1
	}
	lv := jingjie * XinfaJingjieLevelStep
	if lv > XinfaMaxLevel {
		lv = XinfaMaxLevel
	}
	return lv
}

// XinfaNeedExp 返回把某心法从 level 升到 level+1 所需的熟练度。
//
// 线性曲线：need(level) = XinfaExpPerLevelBase * (level + 1)。
// 等级超出上限时返回 0（表示已满级，不可再升）。
func XinfaNeedExp(level int32) uint32 {
	if level < 0 || level >= XinfaMaxLevel {
		return 0
	}
	return XinfaExpPerLevelBase * uint32(level+1)
}

// XinfaEffectValues 返回某心法在某等级下的效果值数组（长度固定为 2，
// 第二个属性不存在时为 0），对应 struct233 的 iEffectValue / iNextEffectValue。
func XinfaEffectValues(def XinfaDef, level int32) []int32 {
	if level < 0 {
		level = 0
	}
	v1 := int32(def.Coef1 * int64(level))
	var v2 int32
	if def.Coef2 != 0 {
		v2 = int32(def.Coef2 * int64(level))
	}
	return []int32{v1, v2}
}

// AddXinfaShengWang 给玩家加声望，超过上限时截断；返回实际增加量。
//
// 调用点：无极玄关通关（10 点/层）、杀劫副本通关（30 点/关）。
// 调用方负责在合适的时机落盘（xuanguan 走 persistXuanGuan，杀劫走 advanceStep
// 里的 persistState）。
func AddXinfaShengWang(st *PlayerState, n uint32) uint32 {
	if st == nil || n == 0 {
		return 0
	}
	st.normalizeXinfa()
	if st.Xinfa.ShengWang >= XinfaMaxShengWang {
		return 0
	}
	room := XinfaMaxShengWang - st.Xinfa.ShengWang
	add := n
	if add > room {
		add = room
	}
	st.Xinfa.ShengWang += add
	return add
}

// XinfaTotalLevel 返回玩家 20 个心法的等级总和（客户端「清心丹需求」与
// 「心法总等级」展示口径）。
func XinfaTotalLevel(levels map[uint32]uint32) int32 {
	var sum int32
	for _, lv := range levels {
		sum += int32(lv)
	}
	return sum
}

// XinfaQingxinNeed 返回重置心法所需的清心丹数量。
func XinfaQingxinNeed(levels map[uint32]uint32) int32 {
	return XinfaTotalLevel(levels)/XinfaQingxinBase + 1
}

// XinfaAttrBonus 返回心法提供的属性加成（属性名 → 数值）。
//
// 属性名与 prop_rule 的 iXxx 口径一致（见 entergame.go 的 497 打包表），
// 由 mergeXinfaAttrBonus 并入 i_attribute 列表。当前映射 12 条：
//
//	乾坤→iAttack  刚毅→iDefence  凌波→iSpeed
//	烈火→iQianghuo  地怒→iQiangdi  风魂→iQiangfeng  水明→iQiangshui
//	赤焰→iKanghuo  地灵→iKangdi    风雅→iKangfeng    水调→iKangshui
//	紫薇→iHpMax / iMpMax（上限，不是当前值）
//
// 进阶类 10013-10020（物理/法术暴击等级、程度、穿透、免疫、抗性）暂不外溢：
// 客户端提示词里「等级 / 程度 / 穿透 / 免疫」在 prop_rule 里是多套不同字段
// （iWuliBaojiLv / iWuliBaojidu / iWuliDuoshanji / iWuliMianyi …），无法从
// info_xinfa.lua.dec 的 dyn_tips 文本唯一确定，待真机调。
func XinfaAttrBonus(levels map[uint32]uint32) map[string]int64 {
	out := map[string]int64{}
	if len(levels) == 0 {
		return out
	}
	add := func(prop string, v int64) {
		if v != 0 {
			out[prop] += v
		}
	}
	for id, lv := range levels {
		if lv == 0 {
			continue
		}
		def, ok := XinfaDefByID(id)
		if !ok {
			continue
		}
		v1 := def.Coef1 * int64(lv)
		v2 := def.Coef2 * int64(lv)
		// 属性名必须在 embed/data/data_prop_rule.lua.dec 的 map_id2name 里存在，
		// 否则 497 打包时会被静默丢弃（config.PropNameToID 返回 ok=false）。
		switch def.ID {
		case 10001:
			add("iAttack", v1)
		case 10002:
			add("iQianghuo", v1)
		case 10003:
			add("iQiangdi", v1)
		case 10004:
			add("iQiangfeng", v1)
		case 10005:
			add("iQiangshui", v1)
		case 10006:
			add("iDefence", v1)
		case 10007:
			add("iKanghuo", v1)
		case 10008:
			add("iKangdi", v1)
		case 10009:
			add("iKangfeng", v1)
		case 10010:
			add("iKangshui", v1)
		case 10011:
			// 紫薇是「气血/法力上限」，不能写 iHp/iMp（那是当前值，会凭空回血）。
			add("iHpMax", v1)
			add("iMpMax", v2)
		case 10012:
			add("iSpeed", v1)
		// 进阶类 10013-10020：属性名取自客户端权威映射表
		// panel/main/detail_prop_panel.lua.dec 的 prop_mapping_rule1/2
		// （面板实际读取的键，不是 iXxxLv/Du 那套重复命名），
		// 提示文本与 info_xinfa.lua.dec 的 dyn_tips 逐条对齐：
		//   器定=物理暴击等级 寸芒=物理暴击程度 破军=物理破防等级
		//   神佑=物理免疫等级 飞霜=法术暴击等级 乘风=法术暴击程度
		//   残月=法术穿透等级 两仪=法术抗性等级
		case 10013:
			add("iWuliBaojiji", v1)
		case 10014:
			add("iWuliBaojidu", v1)
		case 10015:
			add("iWuliPofang", v1)
		case 10016:
			add("iWuliMianyi", v1)
		case 10017:
			add("iFashuBaoji", v1)
		case 10018:
			add("iFashuBaojidu", v1)
		case 10019:
			add("iFashuChuantou", v1)
		case 10020:
			add("iFashuKangxing", v1)
		}
	}
	return out
}

// XinfaSkillList 返回所有已学习心法对应的技能 id（等级 > 0 才进列表），
// 供 497/技能面板回放使用。返回顺序与 XinfaDefs 一致，保证客户端展示稳定。
func XinfaSkillList(levels map[uint32]uint32) []uint32 {
	out := make([]uint32, 0, len(XinfaDefs))
	for i := range XinfaDefs {
		def := XinfaDefs[i]
		if levels[def.ID] > 0 {
			out = append(out, def.SkillID)
		}
	}
	return out
}
