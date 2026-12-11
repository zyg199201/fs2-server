package fs2server

import "strings"

// item_cat.go —— 物品的功能分类、品质中文名与"右键能不能用"的判定。
//
// 分类不能只靠 cType 前缀：补全后的 16 张表前缀各不相同（YP 药品 / LH 礼包 /
// ND 内丹 / BF 修行增益 / FX 飞行器 / TS 图饰 / TZ 升级材料 / DH 兑换 / MS 灵材），
// 而 info_other_item 一张表里混着 ZH 宝物与普通杂物。所以分类 = 来源表 + 前缀。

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

// ItemQualityName 把 go 的品质档（grow）翻译成 GM 界面用的中文名。
// 客户端 GROW_TO_STR 原文是 绿/蓝/紫/橙，玩家口头叫法偏 精良/稀有，两边对齐。
func ItemQualityName(grow int32) string {
	switch grow {
	case 1:
		return "精良"
	case 2:
		return "稀有"
	case 3:
		return "紫色"
	case 4:
		return "橙色"
	default:
		return "无"
	}
}

// ItemUsable 判定该物品"右键使用"在服务端有没有落地：true = 有规则可执行。
// 不可用时返回中文说明，供 GM 界面提示，避免发出去玩家点了没反应才发现。
//
// 注意：药品（YP）的战斗内用药是另一条路径（战斗指令），不受此判定限制，
// 所以说明里要区分开，不能笼统说"不能用"。
func ItemUsable(cType string) (bool, string) {
	if cType == "" {
		return false, "空 cType"
	}
	if _, ok := RuleForItem(cType); ok {
		return true, "右键可用"
	}
	if _, known := ItemMetaOf(cType); !known {
		return false, "未知物品，服务端无配置"
	}
	if strings.HasPrefix(cType, "YP") {
		return false, "非战斗使用无规则（战斗内用药走战斗指令）"
	}
	return false, "非战斗使用无规则"
}

// itemCatFor 按「来源表 + cType 前缀」归入功能分类。
// src.cat 为 "other" 的表（info_other_item）按前缀细分：ZH=宝物，其余=普通。
func itemCatFor(src itemMetaSource, cType string) string {
	if src.cat == "other" {
		if strings.HasPrefix(cType, "ZH") {
			return CatTreasure
		}
		return CatNormal
	}
	return src.cat
}
