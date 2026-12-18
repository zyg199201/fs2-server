package fs2server

import (
	"fs2server/internal/config"
	equipcfg "fs2server/internal/equip"
	"testing"
)

func TestEquipStrengthenMax(t *testing.T) {
	cases := map[int32]int32{1: 10, 10: 15, 30: 30, 50: 50, 0: 0}
	for in, want := range cases {
		if got := EquipStrengthenMax(in); got != want {
			t.Fatalf("max(%d)=%d want %d", in, got, want)
		}
	}
}

func TestEquipStrengthenAttrs(t *testing.T) {
	cfg, ok := equipcfg.NewEquipConfigByKey("GEA1101")
	if !ok {
		t.Fatal("缺少 GEA1101 配置")
	}
	pairs := EquipStrengthenAttrs(cfg, 5)
	if len(pairs) != 1 {
		t.Fatalf("强化属性条数=%d want 1: %v", len(pairs), pairs)
	}
	wantID, _ := config.PropNameToID("iAttack")
	if pairs[0].Key != wantID || pairs[0].Val != 198 {
		t.Fatalf("强化属性=%+v want key=%d val=198", pairs[0], wantID)
	}
	if got := EquipStrengthenAttrs(cfg, 10); len(got) != 1 || got[0].Val != 396 {
		t.Fatalf("满级强化属性=%v want 396", got)
	}
}

func TestEquipStrengthenCost(t *testing.T) {
	cfg, ok := equipcfg.NewEquipConfigByKey("PEA2101")
	if !ok {
		t.Fatal("缺少 PEA2101 配置")
	}
	need, ok := EquipStrengthenCost(cfg, 1, 2)
	if !ok {
		t.Fatal("PEA2101 第 2 级强化消耗缺行")
	}
	if need["ZH00029"] < 1 {
		t.Fatalf("强化必须消耗相生石: %v", need)
	}
}

func TestEquipStrengthenCostSchool5(t *testing.T) {
	cfg, ok := equipcfg.NewEquipConfigByKey("BEE2402")
	if !ok {
		t.Fatal("缺少 BEE2402 配置")
	}
	need, ok := EquipStrengthenCost(cfg, 5, 1)
	if !ok {
		t.Fatal("BEE2402 第 1 级强化消耗缺行")
	}
	if len(need) != 1 || need["ZH00029"] != 1 {
		t.Fatalf("新版强化只应消耗 1 个相生石（need=%v）", need)
	}
}

// TestEquipStrengthenCostNewEquipFullRange 回归：新版装备强化上限 10/15 级，
// 不能拿旧版 info_strengthen_expend（最多 5 级）做等级合法性校验。
// 草莽枪 GEE1113 = G 品质 / 境界 1 / 位 1，旧表只有 G_1_1_1，
// 旧实现从第 2 次强化起就返回 ok=false，客户端弹「强化配置缺失」。
func TestEquipStrengthenCostNewEquipFullRange(t *testing.T) {
	cases := []struct {
		key  string
		want int32
	}{
		{"GEE1113", 15}, // level_limit=10 → 15
		{"PEA2101", 30}, // level_limit=30 → 30
	}
	for _, c := range cases {
		cfg, ok := equipcfg.NewEquipConfigByKey(c.key)
		if !ok {
			t.Fatalf("缺少 %s 配置", c.key)
		}
		if max := EquipStrengthenMax(cfg.LevelLimit); max != c.want {
			t.Fatalf("%s 强化上限=%d want %d", c.key, max, c.want)
		}
		for next := int32(1); next <= c.want; next++ {
			need, ok := EquipStrengthenCost(cfg, 5, next)
			if !ok {
				t.Fatalf("%s 第 %d 级强化消耗缺行（上限 %d）", c.key, next, c.want)
			}
			if need["ZH00029"] != 1 || len(need) != 1 {
				t.Fatalf("%s 第 %d 级消耗=%v want ZH00029×1", c.key, next, need)
			}
		}
		if _, ok := EquipStrengthenCost(cfg, 5, c.want+1); ok {
			t.Fatalf("%s 超出上限 %d 仍返回 ok", c.key, c.want)
		}
	}
}

func TestEquipOrangeAttrs(t *testing.T) {
	// PEA4101 在 info_suipian 表内，碎片总量 13；镶满 13 碎片时回退比例 0.3 → 30。
	cfg := &equipcfg.NewEquipConfig{
		Key:        "PEA4101",
		PropExK1:   "攻击",
		PropExV1:   100,
		PropExK2:   "0",
		PropExV2:   0,
		LevelLimit: 30,
	}
	pairs := EquipOrangeAttrs(cfg, 13)
	if len(pairs) != 1 || pairs[0].Val != 30 {
		t.Fatalf("回退镶金属性=%v want 30", pairs)
	}
	cfg.PropExK2 = "防御"
	cfg.PropExV2 = 200
	pairs = EquipOrangeAttrs(cfg, 13)
	wantID, _ := config.PropNameToID("iDefence")
	if len(pairs) != 1 || pairs[0].Key != wantID || pairs[0].Val != 200 {
		t.Fatalf("满级镶金属性=%v want key=%d val=200", pairs, wantID)
	}
}

func TestEquipGemHolesAndAttr(t *testing.T) {
	cases := map[string]int32{"GEA1101": 0, "BEE2402": 1, "PEA2101": 2, "OEA1101": 2}
	for key, want := range cases {
		cfg, ok := equipcfg.NewEquipConfigByKey(key)
		if !ok {
			continue
		}
		if got := EquipGemHoles(cfg); got != want {
			t.Fatalf("holes(%s)=%d want %d", key, got, want)
		}
	}
	prop, val, ok := EquipGemAttr("BS11010")
	if !ok || prop != "iAttack" || val != 20 {
		t.Fatalf("宝石属性=%s/%d/%v want iAttack/20/true", prop, val, ok)
	}
	if _, _, ok := EquipGemAttr("BS01010"); ok {
		t.Fatal("矿石不应有可镶嵌属性")
	}
	if _, _, ok := EquipGemAttr("BS17010"); !ok {
		t.Fatal("多彩宝石前缀 BS17 应已配置")
	}
}

func TestEquipUpgradePlan(t *testing.T) {
	cfg, ok := equipcfg.NewEquipConfigByKey("PEA2101")
	if !ok {
		t.Fatal("缺少 PEA2101 配置")
	}
	plan, reason := EquipUpgradePlanFor(cfg)
	if reason != "" {
		t.Fatalf("升阶推导失败: %s", reason)
	}
	if plan.TargetType != "PEA3101" || plan.NextLevel != 50 {
		t.Fatalf("升阶目标=%+v want PEA3101/50", plan)
	}
	if len(plan.Blueprints) == 0 {
		t.Fatal("升阶图纸为空")
	}
	low, ok := equipcfg.NewEquipConfigByKey("GEA1101")
	if !ok {
		t.Fatal("缺少 GEA1101 配置")
	}
	if _, reason := EquipUpgradePlanFor(low); reason != "upgradeNoTarget" {
		t.Fatalf("低品质升阶提示=%q want upgradeNoTarget", reason)
	}
}

func TestEquipOrangeFragmentTotal(t *testing.T) {
	if total, ok := EquipOrangeFragmentTotal("PEA4101"); !ok || total != 13 {
		t.Fatalf("碎片总需求=%d/%v want 13/true", total, ok)
	}
}
