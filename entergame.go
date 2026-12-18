package fs2server

import (
	"encoding/binary"
	"encoding/json"
	"fs2server/internal/config"
	"log"
)

// entergame.go —— 进图全量下发的帧构造器（Python stub_login.py 逐字节移植）。
// 这些帧不走 proto.PackCall（C++ 直处理帧），与 login.go 的风格一致。

// 属性 key 编号（Python stub_login.py:226 PROP_KEY）。
const (
	propCName    = 1
	propCTitle   = 2
	propIGrade   = 4
	propIJingjie = 5
	propIExp     = 6
	propICash    = 7
	propIHp      = 8
	propIMp      = 9
	propIExpNext = 10
	// 23/24 = data_prop_rule.lua.dec map_id2name 的 iFashuChuantou/iFashuKangxing
	// （法术穿透等级/法术抗性等级），天命系控制命中率公式引用前者。
	propIFashuChuantou = 23
	propIFashuKangxing = 24
	propIHpMax         = 25
	propIMpMax         = 26
	propIAttack        = 27
	propISpeed         = 28
	propIDefence       = 29
	propIMingzhong     = 30
	propIQiangdi       = 32
	propIQiangshui     = 33
	propIQiangfeng     = 34
	propIQianghuo      = 35
	propIKangdi        = 36
	propIKangshui      = 37
	propIKangfeng      = 38
	propIKanghuo       = 39
	propISchool        = 46
	// iYuanBao / cFaction 在 data_prop_rule.map_id2name 中位于 nil 占位之后：
	// 49、50 是 nil，iYuanBao=51；ivYuanBao=55，cFaction=57。
	propIYuanBao = 51
	propCFaction = 57
)

// u32LE / i32LE 的小端编码（i32LE 已在 login.go 定义，这里补 u32）。
func u32LE(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// BuildSkillList 构造 pid=497：[i32 count] + 每技 [str id][i32 lv][str desc]。
func BuildSkillList(skills []SkillEntry) []byte {
	p := u32LE(497)
	p = append(p, i32LE(int32(len(skills)))...)
	for _, s := range skills {
		p = append(p, strLE(s.ID)...)
		p = append(p, i32LE(s.Level)...)
		p = append(p, strLE(s.Desc)...)
	}
	return p
}

// SkillEntry 是 497 技能列表里的一项。
type SkillEntry struct {
	ID    string
	Level int32
	Desc  string
}

// BuildShortcutAddSkill 构造 pid=293：[u32 count] + 每技 [str id]。
func BuildShortcutAddSkill(ids []string) []byte {
	p := u32LE(293)
	p = append(p, u32LE(uint32(len(ids)))...)
	for _, id := range ids {
		p = append(p, strLE(id)...)
	}
	return p
}

// BuildShortcutAddItem 构造 pid=292（rpc_client_shortcut_add_item）：
// [u32 count] + 每项 [str type]。
// 与 293 同构（rpc.cfg:1785 / 1788 的 arg_type 都是 [i32] + [str] 数组）。
// 客户端 game/panel/main/skill_panel.lua 的 add_shortcut("item", ...) 会把它
// 挂到**非战斗页**（page_normal），且自带去重（同一物品类型已在栏里就跳过）。
//
// 【重要】快捷栏点击时走 find_least_item_id_by_type，**物品必须已在背包**，
// 否则客户端弹「物品数量不足!」且 383 根本不发。
// 所以投放顺序必须是「先 365 进背包，再 292 挂快捷栏」，不能只发 292。
func BuildShortcutAddItem(types []string) []byte {
	p := u32LE(292)
	p = append(p, u32LE(uint32(len(types)))...)
	for _, t := range types {
		p = append(p, strLE(t)...)
	}
	return p
}

// ShortcutEntry 是 620 快捷栏的一项（rpc.cfg shortcut_t{index, link}）。
type ShortcutEntry struct {
	Index int32  `json:"index"`
	Link  string `json:"link"`
}

// ShortcutData 是 PlayerState.Shortcuts 的 JSON 结构：fight=战斗栏，normal=普通栏。
// by_depart 按「职业系 3 位前缀」各存一份战斗栏摆法（151/152/153…）：
// 三个系的技能完全不同，切系后各用各的，不能把上一系的格子留在 F1..F9。
type ShortcutData struct {
	Fight    []ShortcutEntry            `json:"fight"`
	Normal   []ShortcutEntry            `json:"normal"`
	ByDepart map[string][]ShortcutEntry `json:"by_depart,omitempty"`
}

// ParseShortcuts 解析快捷栏存档；空串或非法 JSON 返回空结构（不报错）。
func ParseShortcuts(raw string) ShortcutData {
	var d ShortcutData
	if raw == "" {
		return d
	}
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return ShortcutData{}
	}
	return d
}

// BuildShortcut 构造 pid=620：[i32 index][u32 count] + 每项 [i32 index][str link]。
// index=0 为普通栏（客户端 import(list, true)），非 0 为战斗栏（import(list)，
// 战斗页用 1）——见 net/equip.lua.dec rpc_client_shortcut；切页/填充入口见
// shortcut_fill.go。
func BuildShortcut(index int32, items []ShortcutEntry) []byte {
	p := u32LE(620)
	p = append(p, i32LE(index)...)
	p = append(p, u32LE(uint32(len(items)))...)
	for _, it := range items {
		p = append(p, i32LE(it.Index)...)
		p = append(p, strLE(it.Link)...)
	}
	return p
}

// BuildMissionInfo 构造 pid=471：[str type][str id][str name][u32 descCount]
// + 每 desc [i32 state][str desc] + [str background]。
func BuildMissionInfo(id, name, mtype, background string, descs [][2]interface{}) []byte {
	p := u32LE(471)
	p = append(p, strLE(mtype)...)
	p = append(p, strLE(id)...)
	p = append(p, strLE(name)...)
	p = append(p, u32LE(uint32(len(descs)))...)
	for _, d := range descs {
		state, _ := d[0].(int)
		desc, _ := d[1].(string)
		p = append(p, i32LE(int32(state))...)
		p = append(p, strLE(desc)...)
	}
	p = append(p, strLE(background)...)
	return p
}

// BuildAddMission 构造 pid=467：[str id][i32 timeLeft]。
func BuildAddMission(id string, timeLeft int32) []byte {
	p := u32LE(467)
	p = append(p, strLE(id)...)
	p = append(p, i32LE(timeLeft)...)
	return p
}

// TrackTarget 是 482 追踪栏里的一个目标标记。
type TrackTarget struct {
	SceneID int32
	X, Y    int32
	Name    string
}

// BuildTrackDesc 构造 pid=482：[str id][i32 state][str desc][u32 cnt]
// + 每 str + [u32 targetCnt] + 每 [i32 scene][i32 x][i32 y][str name]。
func BuildTrackDesc(id string, state int32, desc string, lines []string, targets []TrackTarget) []byte {
	p := u32LE(482)
	p = append(p, strLE(id)...)
	p = append(p, i32LE(state)...)
	p = append(p, strLE(desc)...)
	p = append(p, u32LE(uint32(len(lines)))...)
	for _, line := range lines {
		p = append(p, strLE(line)...)
	}
	p = append(p, u32LE(uint32(len(targets)))...)
	for _, t := range targets {
		p = append(p, i32LE(t.SceneID)...)
		p = append(p, i32LE(t.X)...)
		p = append(p, i32LE(t.Y)...)
		p = append(p, strLE(t.Name)...)
	}
	return p
}

// BuildMissionLoginFinish 构造 pid=472（无参数）。
func BuildMissionLoginFinish() []byte { return u32LE(472) }

// BuildFinishMission 构造 pid=470：[str id]。
func BuildFinishMission(id string) []byte {
	return append(u32LE(470), strLE(id)...)
}

// BuildDelMission 构造 pid=469：[str id][i32 flag]。
func BuildDelMission(id string, flag int32) []byte {
	p := u32LE(469)
	p = append(p, strLE(id)...)
	return append(p, i32LE(flag)...)
}

// BuildPlayerInfo 构造 pid=82：msg_player_prop_s 共 5 字段。
// Python stub_login.py:1464：
//
//	[i32 uid][i32 version][str title][str name][i32 title_color]
//
// 坑：早期只发 [uid][name]，C++ 解析时把 name 的长度当 version，
// 字段错位越界 → 客户端"网络协议错误"崩溃（真机进图踩过）。
func BuildPlayerInfo(uid int32, name string) []byte {
	return BuildPlayerInfoFull(uid, 0, "", name, 0)
}

// BuildPlayerInfoFull 是 82 的完整构造（NPC 推送要带 title）。
func BuildPlayerInfoFull(uid, version int32, title, name string, titleColor int32) []byte {
	p := u32LE(82)
	p = append(p, i32LE(uid)...)
	p = append(p, i32LE(version)...)
	p = append(p, strLE(title)...)
	p = append(p, strLE(name)...)
	return append(p, i32LE(titleColor)...)
}

// BuildIAttribute 构造 pid=495：[u32 count] + 每 [i32 key][i32 value]。
func BuildIAttribute(values [][2]int32) []byte {
	p := u32LE(495)
	p = append(p, u32LE(uint32(len(values)))...)
	for _, v := range values {
		p = append(p, i32LE(v[0])...)
		p = append(p, i32LE(v[1])...)
	}
	return p
}

// BuildCAttribute 构造 pid=491：[u32 count] + 每 [i32 key][str value]。
func BuildCAttribute(values [][2]interface{}) []byte {
	p := u32LE(491)
	p = append(p, u32LE(uint32(len(values)))...)
	for _, v := range values {
		k, _ := v[0].(int)
		s, _ := v[1].(string)
		p = append(p, i32LE(int32(k))...)
		p = append(p, strLE(s)...)
	}
	return p
}

// CharAttributes 从 PlayerState 构造 i_attribute 列表（对齐 Python char_attrs）。
func CharAttributes(st *PlayerState) [][2]int32 {
	lv := int32(st.Level)
	if lv == 0 {
		lv = 1
	}
	qx := func(v uint64) int32 {
		if v > 0 {
			return int32(v)
		}
		return lv * 2 // 数据库为 0 时取 等级*2，与战斗同源
	}
	val := func(v uint64, def int32) int32 {
		if v == 0 {
			return def
		}
		return int32(v)
	}
	values := [][2]int32{
		{propIExp, int32(st.Exp)},
		{propICash, int32(st.Cash)},
		{propIExpNext, int32(st.ExpNext)},
		{propIFashuChuantou, int32(st.Attrs["iFashuChuantou"])},
		{propIFashuKangxing, int32(st.Attrs["iFashuKangxing"])},
		{propIGrade, lv},
		{propIJingjie, int32(st.JIngjie)},
		{propIHp, int32(st.HP)},
		{propIHpMax, int32(st.HPMax)},
		{propIMp, int32(st.MP)},
		{propIMpMax, int32(st.MPMax)},
		{propIAttack, int32(st.Attrs["iAttack"])},
		{propIDefence, int32(st.Attrs["iDefence"])},
		{propISpeed, val(st.Attrs["iSpeed"], 10)},
		{propIMingzhong, val(st.Attrs["iMingzhong"], 10)},
		{propISchool, st.School},
		{propIQiangdi, qx(st.Attrs["iQiangdi"])},
		{propIQiangshui, qx(st.Attrs["iQiangshui"])},
		{propIQiangfeng, qx(st.Attrs["iQiangfeng"])},
		{propIQianghuo, qx(st.Attrs["iQianghuo"])},
		{propIKangdi, int32(st.Attrs["iKangdi"])},
		{propIKangshui, int32(st.Attrs["iKangshui"])},
		{propIKangfeng, int32(st.Attrs["iKangfeng"])},
		{propIKanghuo, int32(st.Attrs["iKanghuo"])},
	}
	// 暴击体系（物理/法术暴击等级、暴击程度）：基础值来自 EnsureCombatBaseCrit，
	// 装备加成随后由 mergeEquipAttrBonus 叠加。属性 id 统一由 prop_rule 解析。
	for _, name := range combatCritPropNames {
		id, ok := config.PropNameToID(name)
		if !ok {
			continue
		}
		values = append(values, [2]int32{id, int32(st.Attrs[name])})
	}
	values = mergeEquipAttrBonus(values, st)
	values = mergeXinfaAttrBonus(values, st)
	// 实力（iAbility，data_prop_rule 第 58 位）：按人物权重对**最终属性**加权求和。
	// 必须放在装备/心法加成合并之后——客户端面板的能力说明指明实力含装备收集强化、
	// 心法等级等，这些均已折算进属性，故对属性加权天然含它们。
	// key 由 prop_rule 解析，Go 不写死编号；配置不可用时跳过（不阻断登录）。
	if id, ok := config.PropNameToID("iAbility"); ok {
		if cfg := LoadAbilityConfig(); cfg != nil {
			values = append(values, [2]int32{id, HeroAbility(cfg, values)})
		}
	}
	return values
}

// mergeEquipAttrBonus 把装备加成合并进 i_attribute 列表：
// 已有属性 id 累加，未出现的属性 id 追加。属性 id 一律通过 prop_rule 解析，
// Go 侧不新增属性常量。
func mergeEquipAttrBonus(values [][2]int32, st *PlayerState) [][2]int32 {
	return mergeAttrBonus(values, EquipAttrBonus(st))
}

// mergeXinfaAttrBonus 把心法加成合并进 i_attribute 列表（口径同装备加成）。
//
// 心法等级只影响「上限类」属性（iHpMax / iMpMax / iAttack / iDefence / iSpeed /
// 五行强弱与抗性），不会凭空改变当前 HP/MP。
func mergeXinfaAttrBonus(values [][2]int32, st *PlayerState) [][2]int32 {
	if st == nil || len(st.Xinfa.Levels) == 0 {
		return values
	}
	return mergeAttrBonus(values, XinfaAttrBonus(st.Xinfa.Levels))
}

// mergeAttrBonus 是装备/心法共用的属性合并实现：
// 已有属性 id 累加，未出现的属性 id 追加。
func mergeAttrBonus(values [][2]int32, bonus map[string]int64) [][2]int32 {
	if len(bonus) == 0 {
		return values
	}
	index := make(map[int32]int, len(values))
	for i, kv := range values {
		index[kv[0]] = i
	}
	for name, val := range bonus {
		id, ok := config.PropNameToID(name)
		if !ok {
			// 静默丢弃是历史行为，但会让「配置写了属性、游戏里完全没反应」
			// 无从排查（如旧套装奖励里的未注册键）。至少留痕。
			log.Printf("attr: 未知属性名 %q 被丢弃（未在 prop_rule 注册）", name)
			continue
		}
		if val == 0 {
			continue
		}
		if i, ok := index[id]; ok {
			values[i][1] += int32(val)
			continue
		}
		values = append(values, [2]int32{id, int32(val)})
		index[id] = len(values) - 1
	}
	return values
}
