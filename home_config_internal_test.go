package fs2server

// home_config_internal_test.go —— 家园配置解析守卫。

import "testing"

func TestHomeConfigParsed(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatalf("加载家园配置失败: %v", err)
	}
	rules := HomeRule()
	if rules == nil {
		t.Fatal("规则表为空")
	}
	if rules.ZoneConfigID != 5025 || rules.PlantGrowSec != 28800 {
		t.Fatalf("规则项异常: zone=%d plant=%d", rules.ZoneConfigID, rules.PlantGrowSec)
	}

	b001, ok := HomeConstruct("B001")
	if !ok {
		t.Fatal("缺少建筑 B001")
	}
	if b001.Lingqi != 1 || b001.Bticks != 90 || b001.Level != 1 || b001.Grade != 1 || b001.Yaofu != 1 {
		t.Fatalf("B001 解析异常: %+v", b001)
	}
	b011, ok := HomeConstruct("B011")
	if !ok || b011.Lingqi != 10 || b011.Bticks != 259200 || b011.Level != 14 {
		t.Fatalf("B011 解析异常: %+v", b011)
	}

	s001, ok := HomeResearch("S001")
	if !ok {
		t.Fatal("缺少科技 S001")
	}
	if s001.DependBuilding != "B011" || s001.Bticks != 259200 || s001.Lqcnt != 10 || s001.DependLevel != 15 {
		t.Fatalf("S001 解析异常: %+v", s001)
	}

	l011, ok := HomeLingcai("L011")
	if !ok {
		t.Fatal("缺少灵材 L011")
	}
	if l011.Research != "S301" || l011.Lingqi != 8 || l011.Yaofu != 1 || l011.Level != 2 {
		t.Fatalf("L011 解析异常: %+v", l011)
	}
	if item, count, ok := HomeHarvestItem("L011"); !ok || item != "ZH00103" || count != 84 {
		t.Fatalf("L011 收获=%q x%d ok=%v，期望 ZH00103 x84", item, count, ok)
	}
	if item, count, ok := HomeHarvestItem("L044"); !ok || item != "ZH00373" || count != 18 {
		t.Fatalf("L044 收获=%q x%d ok=%v，期望 ZH00373 x18", item, count, ok)
	}

	if got := HomeServantYForHouse("B001"); got != "Y001" {
		t.Fatalf("B001 繁衍条目=%q want Y001", got)
	}
	if got := HomeLayicon("B011"); got != "5001_1_1" {
		t.Fatalf("B011 造型 id=%q want 5001_1_1", got)
	}
	if got := HomeLayicon("L011"); got != "5101_1" {
		t.Fatalf("L011 造型 id=%q want 5101_1", got)
	}
	if got := HomeServantYForHouse("B011"); got != "" {
		t.Fatalf("B011 不应有繁衍条目，实得 %q", got)
	}
	if !HomeIsResearchHost("B011") {
		t.Fatal("B011 应为研究载体建筑")
	}
	if HomeGradeMax() <= 0 {
		t.Fatal("家园等级表为空")
	}
	if _, ok := HomeGradeAt(1); !ok {
		t.Fatal("缺少家园等级 1")
	}
}
