package fs2server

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

const collectSetIDBase int32 = 900000000

// CollectDeptIndex 返回门派在 CollectDepartments 中的下标（1 起）；未知返回 0。
func CollectDeptIndex(dept string) int32 {
	for i, name := range CollectDepartments {
		if name == dept {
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
	return collectSetIDBase + setID*100 + idx
}

// ParseCollectSetID 解析虚拟 setid：virtual=false 表示传入的就是真实 setid。
func ParseCollectSetID(id int32) (setID int32, dept string, virtual bool) {
	if id < collectSetIDBase {
		return id, "", false
	}
	off := id - collectSetIDBase
	idx := off % 100
	setID = off / 100
	if idx < 1 || int(idx) > len(CollectDepartments) || setID <= 0 {
		return id, "", false
	}
	return setID, CollectDepartments[idx-1], true
}
