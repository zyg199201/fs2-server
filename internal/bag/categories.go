package bag

import "strings"

// 物品分类键（前端分类树与筛选参数用它，改动会破坏前端，见测试钉住）。
const (
	CatEquip    = "equip"    // 装备（旧版/新版）
	CatNormal   = "normal"   // 普通物品（材料 CL / 其它 QC）
	CatTreasure = "treasure" // 宝物（ZH 前缀，info_other_item）
	CatGem      = "gem"      // 宝石矿石
	CatTask     = "task"     // 任务物品
	CatDrug     = "drug"     // 药品
	CatGift     = "gift"     // 礼包
	CatNeidan   = "neidan"   // 内丹
	CatBuff     = "buff"     // 修行增益道具
	CatFly      = "fly"      // 飞行器
	CatTattoo   = "tattoo"   // 图饰
	CatUpgrade  = "upgrade"  // 装备升级材料
	CatExchange = "exchange" // 装备兑换材料
	CatMaterial = "material" // 灵材
)

// itemCatFor 按「来源表 + cType 前缀」归入功能分类。
// src.cat 为 "other" 的表（info_other_item）按前缀细分：ZH=宝物，其余=普通。
func itemCatFor(src ItemMetaSource, cType string) string {
	if src.cat == "other" {
		if strings.HasPrefix(cType, "ZH") {
			return CatTreasure
		}
		return CatNormal
	}
	return src.cat
}
