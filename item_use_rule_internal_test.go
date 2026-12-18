package fs2server

// item_use_rule_internal_test.go —— 右键物品规则覆盖度断言。
//
// 2026-12-08 用户实测（ID 100008）：背包里两个「30级精良装备」宝盒（ZH00591）
// 右键毫无反应。根因是规则表漏了 ZH00591~597 这整族精良装备宝盒 ——
// 383 只有命中规则才会执行效果，否则继续走副本节点判定，最终静默返回。

import (
	"fs2server/internal/assets"
	itembag "fs2server/internal/bag"
	"strings"
	"testing"
)

// TestItemUseRulesCoverAllEquipBoxes 扫客户端物品表里所有「宝盒图标」物品，
// 断言每一个都能命中规则。新增宝盒却忘了加规则时，这里会红。
//
// 图标覆盖：62374 精良装备宝盒 / 62375 珍稀装备宝盒 / 62377 精良套装宝盒 /
// 62378 珍稀套装宝盒（见 item_meta.go 的 equipBoxIconIDs）。
//
// 例外：DH 族（装备兑换宝盒，如 DH00102「精良武器宝盒」）走旧装备 608 宝鉴
// （TryEquipBoxSelect / LegacyBoxConfigByKey），不走 equip_box 规则，故在此排除，
// 另由 TestLegacyExchangeBoxesCovered 断言覆盖。
func TestItemUseRulesCoverAllEquipBoxes(t *testing.T) {
	boxes := itembag.EquipBoxCTypes()
	if len(boxes) == 0 {
		t.Fatal("未扫到任何宝盒类物品，断言失效")
	}
	miss := []string{}
	for _, cType := range boxes {
		if strings.HasPrefix(cType, "DH") || strings.HasPrefix(cType, "DT") {
			continue // 装备兑换宝盒：走旧装备 608 宝鉴，由 TestLegacyExchangeBoxesCovered 覆盖
		}
		if _, ok := RuleForItem(cType); !ok {
			miss = append(miss, cType)
		}
	}
	if len(miss) > 0 {
		t.Errorf("%d 个宝盒缺少右键规则，玩家点了会毫无反应：%v", len(miss), miss)
	}
}

// TestEquipBoxRuleParams 精良装备宝盒的品质/境界档必须与物品名里的等级段一致。
func TestEquipBoxRuleParams(t *testing.T) {
	cases := []struct {
		cType string
		name  string
		tier  int
	}{
		{"ZH00591", "30级精良装备", 2}, // 旋照 21-40
		{"ZH00592", "50级精良装备", 3}, // 筑基 41-60
		{"ZH00593", "70级精良装备", 4}, // 开光 61-90
		{"ZH00594", "80级精良装备", 4},
		{"ZH00595", "90级精良装备", 4},
		{"ZH00596", "100级精良装备", 5}, // 灵虚 91+
		{"ZH00597", "110级精良装备", 5},
	}
	for _, c := range cases {
		rule, ok := RuleForItem(c.cType)
		if !ok {
			t.Errorf("%s（%s）仍无规则", c.cType, c.name)
			continue
		}
		if rule.Effect != "equip_box" {
			t.Errorf("%s effect=%q，应为 equip_box", c.cType, rule.Effect)
			continue
		}
		if rule.Quality != "B" {
			t.Errorf("%s quality=%q，精良应为 B", c.cType, rule.Quality)
		}
		if rule.Tier != c.tier {
			t.Errorf("%s tier=%d，按等级段应为 %d", c.cType, rule.Tier, c.tier)
		}
	}
}

// TestRuleForItemUnknown 不存在的物品不应命中规则（避免误伤其他逻辑）。
func TestRuleForItemUnknown(t *testing.T) {
	if _, ok := RuleForItem("ZH99999"); ok {
		t.Error("未知物品不应命中规则")
	}
}

// TestEquipBoxPlaceParams 30级珍稀按部位宝箱必须带正确的 place_index。
// 部位口径与 NewEquipConfig.PlaceIndex 一致：1 武器 / 2 帽子 / 3 披风 / 4 面甲 / 5 衣服。
func TestEquipBoxPlaceParams(t *testing.T) {
	cases := []struct {
		cType string
		place int
	}{
		{"ZH00539", 1}, // 武器
		{"ZH00542", 2}, // 帽子
		{"ZH00543", 3}, // 披风
		{"ZH00540", 4}, // 面甲
		{"ZH00541", 5}, // 衣服
		{"ZH00598", 0}, // 珍稀装备宝箱：不限部位
	}
	for _, c := range cases {
		rule, ok := RuleForItem(c.cType)
		if !ok {
			t.Errorf("%s 仍无规则", c.cType)
			continue
		}
		if rule.Effect != "equip_box" || rule.Quality != "P" || rule.Tier != 2 {
			t.Errorf("%s 参数异常: effect=%q quality=%q tier=%d", c.cType, rule.Effect, rule.Quality, rule.Tier)
		}
		if rule.Place != c.place {
			t.Errorf("%s place=%d，应为 %d", c.cType, rule.Place, c.place)
		}
	}
}

// TestLegacyExchangeBoxesCovered 旧宝盒（DH/DT，info_equip_exchange_item）必须全部能被
// LegacyBoxConfigByKey 解析，否则 608 宝鉴打不开、383 右键静默无反应。
// 直接读原表枚举 key，而不是用 LegacyBoxKeys()——后者只返回「解析成功的 key」，
// 会漏掉正则/字段解析失败导致整体失效的那几条。
func TestLegacyExchangeBoxesCovered(t *testing.T) {
	raw, err := assets.EmbedAll.ReadFile("embed/info/info_equip_exchange_item.lua.dec")
	if err != nil {
		t.Fatalf("读 info_equip_exchange_item: %v", err)
	}
	keys := legacyBoxBlockRe.FindAllStringSubmatch(string(raw), -1)
	if len(keys) == 0 {
		t.Fatal("未扫到任何 DH/DT 宝盒，断言失效")
	}
	miss := []string{}
	for _, m := range keys {
		if _, ok := LegacyBoxConfigByKey(m[1]); !ok {
			miss = append(miss, m[1])
		}
	}
	if len(miss) > 0 {
		t.Errorf("%d 个旧宝盒解析失败（右键会无反应）：%v", len(miss), miss)
	}
}
