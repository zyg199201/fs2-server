package equip

// equip2_collect.go —— 装备收集的「按门派」视图。
//
// 新版套装（100001/100002/100003）同一 setid 下，12 个部位各有 3 个门派版本
// （例如 school 5：GEE11xx=风火、GEE14xx=仁佑、GEE17xx=天命）。玩家可以混穿
// 多个门派的版本，因此客户端「装备包裹」面板需要按门派分别统计收集进度。
//
// 634（rpc_server_equipset_data）只按 setid 传参，为了在不改 rpc.cfg 的前提下
// 区分门派，这里约定一组「虚拟 setid」：
//
//	虚拟 setid = 900000000 + 真实 setid*100 + 门派下标（1..18）
//
// 门派下标有 18 个，必须按 100 进位，否则 100001/天命 会和 100002/无忧 撞号。
// 真实 setid 最大 6 位（< 1000000），虚拟 setid 最小 9 亿，不会冲突；int32 上限
// 约 21 亿，真实 setid*100 也远小于上限。客户端 equip_set_info.lua 用同一张
// 门派表生成虚拟 id，两边必须保持一致。

// CollectDepartments 是客户端 LOGIC_CONST.DEPART_LIST 的扁平顺序，
// 虚拟 setid 的门派下标即此表中的位置（从 1 开始）。
var CollectDepartments = []string{
	"致命", "执言", "问强",
	"定远", "无忧", "风乱",
	"巫毒", "圣巫", "木正",
	"雷翼", "霜骨", "重明",
	"风火", "仁佑", "天命",
	"逍遥", "混仪", "太上",
}

// CollectLevels 是收集面板的等级档顺序，与客户端 equip_set_panel.lua
// 的 EQUIP_COLLECT_LEVELS 必须逐项一致（新版装备只有这 9 个 level_limit）。
var CollectLevels = []int32{1, 10, 30, 50, 70, 80, 90, 100, 110}

const (
	CollectSetIDBase      int32 = 900000000
	CollectLevelSetIDBase int32 = 700000000
)

// CollectDeptIndex 返回门派在 CollectDepartments 中的下标（1 起）；未知返回 0。
func CollectDeptIndex(dept string) int32 {
	for i, name := range CollectDepartments {
		if name == dept {
			return int32(i + 1)
		}
	}
	return 0
}

// CollectLevelIndex 返回等级档下标（1 起）；不是整档返回 0。
func CollectLevelIndex(level int32) int32 {
	for i, lv := range CollectLevels {
		if lv == level {
			return int32(i + 1)
		}
	}
	return 0
}

// CollectSetID 把（真实 setid, 门派）编码成虚拟 setid。
// 门派为空或未知时原样返回真实 setid，调用方仍可用真实 setid 查询。
func CollectSetID(setID int32, dept string) int32 {
	if setID <= 0 {
		return setID
	}
	idx := CollectDeptIndex(dept)
	if idx == 0 {
		return setID
	}
	return CollectSetIDBase + setID*100 + idx
}

// CollectLevelSetID 把（真实 setid, 门派, 等级档）编码成虚拟 setid。
// 版面按「系别 + 等级档」各一组 12 格，编码必须带上等级档，否则
// 30 级和 110 级的收集会挤在同一格里（2026-12-13 用户报）。
//
//	虚拟 setid = 700000000 + 真实 setid*1000 + 门派下标*10 + 等级档下标
//
// 上限 700000000 + 100003*1000 + 18*10 + 9 = 800003189 < 900000000，与旧编码不重叠。
func CollectLevelSetID(setID int32, dept string, level int32) int32 {
	if setID <= 0 {
		return setID
	}
	didx := CollectDeptIndex(dept)
	lidx := CollectLevelIndex(level)
	if didx == 0 || lidx == 0 {
		return setID
	}
	return CollectLevelSetIDBase + setID*1000 + didx*10 + lidx
}

// ParseCollectSetID 解析虚拟 setid。
// virtual=false 表示传入的就是真实 setid；levelIndex=0 表示旧版「只按门派」编码。
func ParseCollectSetID(id int32) (setID int32, dept string, levelIndex int32, virtual bool) {
	if id >= CollectSetIDBase {
		off := id - CollectSetIDBase
		idx := off % 100
		setID = off / 100
		if idx < 1 || int(idx) > len(CollectDepartments) || setID <= 0 {
			return id, "", 0, false
		}
		return setID, CollectDepartments[idx-1], 0, true
	}
	if id >= CollectLevelSetIDBase {
		off := id - CollectLevelSetIDBase
		lidx := off % 10
		off /= 10
		didx := off % 100
		setID = off / 100
		if lidx < 1 || int(lidx) > len(CollectLevels) || didx < 1 || int(didx) > len(CollectDepartments) || setID <= 0 {
			return id, "", 0, false
		}
		return setID, CollectDepartments[didx-1], lidx, true
	}
	return id, "", 0, false
}

// EquipCollectedLevelKey 把（真实 setid, 等级档下标）合成 EquipCollectedByLevel 的 key。
func EquipCollectedLevelKey(setID int32, levelIndex int32) int32 {
	return setID*100 + levelIndex
}
