package fs2server

// item_cat_internal_test.go —— 物品分类 / 品质名 / 可用性断言。
//
// 分类树的键是稳定标识（前端按它拉数据），改动会破坏前端筛选，故用测试钉住。
// 可用性标记用于 GM 界面提示"发进去点右键没反应"，不拦截发放。

import (
	itembag "fs2server/internal/bag"
	"strings"
	"testing"
)

// TestItemQualityName 品质档 → 中文名；越界回落「无」。
func TestItemQualityName(t *testing.T) {
	cases := map[int32]string{
		0: "无", 1: "精良", 2: "稀有", 3: "紫色", 4: "橙色",
		9: "无", -1: "无",
	}
	for grow, want := range cases {
		if got := ItemQualityName(grow); got != want {
			t.Fatalf("grow=%d got=%q want %q", grow, got, want)
		}
	}
}

// TestItemCatMapping 各类物品的功能分类。other_item 表内按 ZH 前缀细分宝物。
func TestItemCatMapping(t *testing.T) {
	itembag.MustLoadItemMeta()
	cases := map[string]string{
		"YP01003": "drug",     // 药品
		"LH00001": "gift",     // 礼包
		"ND01001": "neidan",   // 内丹
		"BF00001": "buff",     // 修行增益
		"FX00001": "fly",      // 飞行器
		"TS03001": "tattoo",   // 图饰
		"TZ05001": "upgrade",  // 装备升级材料
		"MS00155": "material", // 灵材
		"GE11101": "equip",    // 旧版装备
		"BS01010": "gem",      // 宝石
		"RW01001": "task",     // 任务物品
		"ZH00594": "treasure", // 宝物（other_item 里的 ZH 前缀）
		"CL01017": "normal",   // 普通物品
	}
	for cType, want := range cases {
		m, ok := itembag.ItemMetaMap()[cType]
		if !ok {
			t.Fatalf("缺条目 %s", cType)
		}
		if m.Cat != want {
			t.Fatalf("%s cat=%q want %q", cType, m.Cat, want)
		}
	}
}

// TestItemSourceRecorded 记录来源表，物品浏览页要显示。
func TestItemSourceRecorded(t *testing.T) {
	itembag.MustLoadItemMeta()
	if m := itembag.ItemMetaMap()["YP01003"]; m.Source != "embed/info/info_drug_item.lua.dec" {
		t.Fatalf("source=%q", m.Source)
	}
}

// TestItemUsableDrugHasNoRightClickRule 药品当前没有右键规则，必须是 false + 中文说明。
func TestItemUsableDrugHasNoRightClickRule(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("YP01003")
	if ok {
		t.Fatal("药品 YP01003 当前无 use rule，usable 应为 false")
	}
	if note == "" {
		t.Fatal("必须给中文说明")
	}
}

// TestItemUsableEquipBoxIsTrue 有规则的宝盒 usable=true。
func TestItemUsableEquipBoxIsTrue(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("ZH00594")
	if !ok {
		t.Fatalf("ZH00594 有规则，应 true，note=%q", note)
	}
}

// TestItemUsableEggIsTrue 灵兽蛋右键会打开 412 面板。
func TestItemUsableEggIsTrue(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("ZH00436")
	if !ok {
		t.Fatalf("灵兽蛋应 true，note=%q", note)
	}
}

// TestItemUsableConfiguredGiftIsTrue 已配置内容的礼包右键会发奖励。
func TestItemUsableConfiguredGiftIsTrue(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("LH00025")
	if !ok {
		t.Fatalf("LH00025 已配置内容，应 true，note=%q", note)
	}
	if len(itembag.GiftRewardsFor("LH00025")) == 0 {
		t.Fatal("LH00025 应有奖励配置")
	}
}

// TestItemUsableUnconfiguredGiftFalse 未配置内容的礼包必须明确标不可用。
func TestItemUsableUnconfiguredGiftFalse(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("LH00001")
	if ok {
		t.Fatal("LH00001 未配置内容，usable 应为 false")
	}
	if note == "" || !strings.Contains(note, "礼包内容未配置") {
		t.Fatalf("note=%q", note)
	}
}

// TestItemUsableEquipmentIsTrue 装备右键穿戴，不能被误判成不可用。
func TestItemUsableEquipmentIsTrue(t *testing.T) {
	itembag.MustLoadItemMeta()
	for _, cType := range []string{"GED1117", "BE44406"} {
		ok, note := ItemUsable(cType)
		if !ok {
			t.Fatalf("%s 装备应 true，note=%q", cType, note)
		}
	}
}

// TestItemUsableUnknownItem 未知 cType 不 panic，返回 false + 说明。
func TestItemUsableUnknownItem(t *testing.T) {
	itembag.MustLoadItemMeta()
	ok, note := ItemUsable("ZZ99999")
	if ok || note == "" {
		t.Fatalf("未知物品 ok=%v note=%q", ok, note)
	}
}
