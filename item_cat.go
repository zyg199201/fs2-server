package fs2server

import (
	itembag "fs2server/internal/bag"
)

// item_cat.go —— 物品的功能分类、品质中文名与"右键能不能用"的判定。
//
// 分类不能只靠 cType 前缀：补全后的 16 张表前缀各不相同（YP 药品 / LH 礼包 /
// ND 内丹 / BF 修行增益 / FX 飞行器 / TS 图饰 / TZ 升级材料 / DH 兑换 / MS 灵材），
// 而 info_other_item 一张表里混着 ZH 宝物与普通杂物。所以分类 = 来源表 + 前缀。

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

// ItemUsable 判定该物品在服务端有没有“可用”落地，并给出中文说明。
// true 表示右键有明确反馈（发奖励、开面板或穿戴）；false 表示右键没有反应，
// 但说明里会区分“战斗内用”“装备界面镶嵌”“任务流程用”等非右键路径，
// 避免把有用途的材料误判成坏物品。
func ItemUsable(cType string) (bool, string) {
	if cType == "" {
		return false, "空 cType"
	}
	if _, ok := RuleForItem(cType); ok {
		return true, "右键可用"
	}
	meta, known := itembag.ItemMetaOf(cType)
	if !known {
		return false, "未知物品，服务端无配置"
	}
	// 装备：右键穿戴（新版/旧版都由客户端发起，服务端有 608/609/610 链路）。
	if meta.Kind == itembag.ItemKindEquip || meta.Kind == itembag.ItemKindOldEquip {
		return true, "右键穿戴"
	}
	// 旧版装备宝盒：383 下发 608 打开装备宝鉴。
	if _, ok := LegacyBoxConfigByKey(cType); ok {
		return true, "右键打开装备宝鉴"
	}
	// 灵兽蛋：383 下发 412 打开单蛋面板，438 孵化。
	if _, ok := EggItem(cType); ok {
		return true, "右键打开灵兽蛋面板"
	}
	// 已配置内容的礼包：383 发奖励并扣礼包。
	if len(itembag.GiftRewardsFor(cType)) > 0 {
		return true, "右键打开礼包"
	}
	switch meta.Cat {
	case itembag.CatGift:
		return false, "礼包内容未配置，服务端右键不会打开"
	case itembag.CatDrug:
		return false, "非战斗使用无规则（战斗内用药走战斗指令）"
	case itembag.CatGem:
		return false, "右键无规则（装备界面镶嵌/合成）"
	case itembag.CatTask:
		return false, "右键无规则（任务流程内使用）"
	case itembag.CatFly:
		return false, "右键无规则（飞行面板使用）"
	case itembag.CatNeidan:
		return false, "右键无规则（内丹面板使用）"
	case itembag.CatBuff:
		return false, "右键无规则（修行/战斗面板使用）"
	case itembag.CatTattoo:
		return false, "右键无规则（图饰面板使用）"
	case itembag.CatUpgrade, itembag.CatExchange, itembag.CatMaterial:
		return false, "右键无规则（材料/合成使用）"
	default:
		return false, "非战斗使用无规则"
	}
}
