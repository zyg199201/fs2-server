package fs2server

import (
	"encoding/binary"
)

// entergame.go —— 进图全量下发的帧构造器（Python stub_login.py 逐字节移植）。
// 这些帧不走 proto.PackCall（C++ 直处理帧），与 login.go 的风格一致。

// 属性 key 编号（Python stub_login.py:226 PROP_KEY）。
const (
	propCName      = 1
	propCTitle     = 2
	propIGrade     = 4
	propIJingjie   = 5
	propIExp       = 6
	propICash      = 7
	propIHp        = 8
	propIMp        = 9
	propIExpNext   = 10
	propIHpMax     = 25
	propIMpMax     = 26
	propIAttack    = 27
	propISpeed     = 28
	propIDefence   = 29
	propIMingzhong = 30
	propIQiangdi   = 32
	propIQiangshui = 33
	propIQiangfeng = 34
	propIQianghuo  = 35
	propIKangdi    = 36
	propIKangshui  = 37
	propIKangfeng  = 38
	propIKanghuo   = 39
	propISchool    = 46
	propIYuanBao   = 49
	propCFaction   = 55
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
	return [][2]int32{
		{propIExp, int32(st.Exp)},
		{propICash, int32(st.Cash)},
		{propIExpNext, int32(st.ExpNext)},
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
}
