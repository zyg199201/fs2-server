package fs2server

// item_use_rule_internal_test.go —— 右键物品规则覆盖度断言。
//
// 2026-12-08 用户实测（ID 100008）：背包里两个「30级精良装备」宝盒（ZH00591）
// 右键毫无反应。根因是规则表漏了 ZH00591~597 这整族精良装备宝盒 ——
// 383 只有命中规则才会执行效果，否则继续走副本节点判定，最终静默返回。

import (
	"strings"
	"testing"
)

// TestItemUseRulesCoverAllEquipBoxes 扫客户端物品表里所有「宝盒图标」物品，
// 断言每一个都能命中规则。新增宝盒却忘了加规则时，这里会红。
//
// 例外：DH 族（装备兑换宝盒，如 DH00102「精良武器宝盒」）按**部位**开盒
// （cColor/iLocate 决定部位，12 个部位各一条），而 equip_box 效果只支持
// quality/tier/class 三个参数、不支持部位，套上去会开错部位或开不出。
// 2026-12-11 补全物品表后这 12 条进入索引，故在此显式排除，等 equip_box
// 支持部位参数时再纳入覆盖要求（届时删掉这个 continue 即可）。
func TestItemUseRulesCoverAllEquipBoxes(t *testing.T) {
	boxes := EquipBoxCTypes()
	if len(boxes) == 0 {
		t.Fatal("未扫到任何宝盒类物品（图标 62374），断言失效")
	}
	miss := []string{}
	for _, cType := range boxes {
		if strings.HasPrefix(cType, "DH") {
			continue // 装备兑换宝盒：按部位开，equip_box 暂不支持部位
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
		{"ZH00591", "30级精良装备", 2},  // 旋照 21-40
		{"ZH00592", "50级精良装备", 3},  // 筑基 41-60
		{"ZH00593", "70级精良装备", 4},  // 开光 61-90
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
