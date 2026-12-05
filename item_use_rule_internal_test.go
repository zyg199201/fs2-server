package fs2server

import "testing"

// item_use_rule_internal_test.go —— 规则表与装备宝盒参数的一致性守卫。
//
// 参数写错（品质/境界/套装类型）不会报错，只会静默开出错误装备，
// 所以这里逐条对照 spec §1.3 的 15 个宝盒。

type equipBoxExpect struct {
	cType   string
	quality string
	tier    int
	class   string
}

var equipBoxExpects = []equipBoxExpect{
	{"ZH00136", "B", 1, "E"},
	{"ZH00137", "B", 2, "E"},
	{"ZH00148", "P", 2, "E"},
	{"ZH00138", "B", 3, "E"},
	{"ZH00139", "B", 3, "T"},
	{"ZH00140", "P", 3, "E"},
	{"ZH00141", "P", 3, "T"},
	{"ZH00142", "B", 4, "E"},
	{"ZH00143", "B", 4, "T"},
	{"ZH00144", "P", 4, "E"},
	{"ZH00145", "P", 4, "T"},
	{"ZH00393", "B", 5, "E"},
	{"ZH00394", "B", 5, "T"},
	{"ZH00395", "P", 5, "E"},
	{"ZH00396", "P", 5, "T"},
}

func TestRuleForAllEquipBoxes(t *testing.T) {
	for _, want := range equipBoxExpects {
		r, ok := RuleForItem(want.cType)
		if !ok {
			t.Fatalf("%s 未命中规则", want.cType)
		}
		if r.Effect != "equip_box" {
			t.Fatalf("%s effect=%q，期望 equip_box", want.cType, r.Effect)
		}
		if r.Confirm {
			t.Fatalf("%s 不应需要二次确认", want.cType)
		}
		if r.Quality != want.quality || r.Tier != want.tier || r.Class != want.class {
			t.Fatalf("%s 参数=%s/%d/%s，期望 %s/%d/%s",
				want.cType, r.Quality, r.Tier, r.Class, want.quality, want.tier, want.class)
		}
		if r.DisplayName == "" {
			t.Fatalf("%s 缺少 displayName", want.cType)
		}
	}
}

func TestRuleShoulong(t *testing.T) {
	r, ok := RuleForItem("LS01021")
	if !ok {
		t.Fatalf("LS01021 未命中兽笼规则")
	}
	if r.Effect != "shoulong" || !r.Confirm {
		t.Fatalf("兽笼规则 effect=%q confirm=%v，期望 shoulong/true", r.Effect, r.Confirm)
	}
}

func TestRuleUnknown(t *testing.T) {
	if _, ok := RuleForItem("NOT_EXIST"); ok {
		t.Fatalf("未知物品不应命中规则")
	}
}
