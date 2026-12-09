package fs2server

import (
	"encoding/binary"
	"fmt"
	"strconv"
)

// sync_depart.go —— 「切换职业（装备组）」联动切系的公共件。
//
// 背景：主界面头像下的切换职业按钮只发 1658（装备组），服务端旧实现仅换装备，
// 技能列表/战斗面板/快捷栏都不变。1658 在 handlers 包，拿不到 Server 与
// sendSkillList497（未导出），这里提供可复用的导出能力。

// departGroupIndexOfName 系名 → 真实系号（11/12/13），口径与客户端
// logic_const.lua 的 DEPART_TO_GROUP_INDEX 一致。
//
// 注意：**不能**用 DEPART_ORDER（系在列表中的显示顺序）。西昆仑（门派 4）两套
// 映射相反：DEPART_LIST 里是 雷翼/霜骨/重明，但真实系号是 重明=11、霜骨=12、
// 雷翼=13。误用 DEPART_ORDER 会让切到雷翼时实际选中重明系——主界面头像下的
// 切系按钮高亮与实际装备组/技能系不一致。
var departGroupIndexOfName = map[string]int32{
	"致命": 11, "执言": 12, "问强": 13,
	"定远": 11, "无忧": 12, "风乱": 13,
	"巫毒": 11, "圣巫": 12, "木正": 13,
	"雷翼": 13, "霜骨": 12, "重明": 11,
	"风火": 11, "仁佑": 12, "天命": 13,
	"逍遥": 11, "混仪": 12, "太上": 13,
}

// DepartForEquipGroup 由门派与内置装备组索引（0-based）求真实系号 11/12/13。
// 装备组 501/502/503 与客户端 DEPART_LIST[school] 一一对应；系号再经
// DEPART_TO_GROUP_INDEX 换算（部分门派与列表顺序不同，如门派 4）。
func DepartForEquipGroup(school int32, idx int) (int32, bool) {
	rules := EquipRulesTable()
	if rules == nil {
		return 0, false
	}
	list := rules.Departments[strconv.Itoa(int(school))]
	if idx < 0 || idx >= len(list) {
		return 0, false
	}
	groupIndex, ok := departGroupIndexOfName[list[idx]]
	if !ok || groupIndex < 11 || groupIndex > 13 {
		return 0, false
	}
	return groupIndex, true
}

// CastableSkillIDs 导出 castableSkillIDs：按当前 st.Depart 过滤后的可放技能。
func CastableSkillIDs(st *PlayerState) []uint32 {
	return castableSkillIDs(st)
}

// BuildGroupCurrentPacket 构造 614 rpc_client_group_current：[u32 pid][i32 depart]。
// 注意 635 是 C2S 的 pidGroupCurrent，回包固定 614（与 login.go 635 分支同口径）。
func BuildGroupCurrentPacket(depart int32) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf[0:4], 614)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(depart))
	return buf
}

// BuildSkillListPackets 生成切系后要补发的 497 技能列表 + 293 快捷技能原始字节。
// 与 Server.sendSkillList497 的组装口径一致（前 6 格进快捷栏）。
func BuildSkillListPackets(sids []uint32) [][]byte {
	data, err := LoadSkillData()
	if err != nil {
		return nil
	}
	entries := make([]SkillEntry, 0, len(sids))
	for _, sid := range sids {
		sidStr := fmt.Sprintf("%07d", sid)
		info := data.ByID[sidStr]
		lv := int32(1)
		if info != nil {
			lv = int32(info.Req)
			if lv < 1 {
				lv = 1
			}
		}
		desc := ""
		if info != nil {
			desc = info.Name
		}
		entries = append(entries, SkillEntry{ID: sidStr, Level: lv, Desc: desc})
	}
	if len(entries) == 0 {
		return nil
	}
	ids := make([]string, 0, 6)
	for i, e := range entries {
		if i >= 6 {
			break
		}
		ids = append(ids, e.ID)
	}
	return [][]byte{BuildSkillList(entries), BuildShortcutAddSkill(ids)}
}
