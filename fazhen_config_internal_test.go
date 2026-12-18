package fs2server

import (
	zhenfacfg "fs2server/internal/zhenfa"
	"testing"
)

// fazhen_config_internal_test.go —— 法阵配置解析守卫。
// 数值取自 info_fazhen_config.lua.dec / info_fazhen_prop.lua.dec 的真实内容。

func TestFazhenConfigList(t *testing.T) {
	n := 0
	for i := int32(1); ; i++ {
		if _, ok := zhenfacfg.FazhenConfigAt(i); !ok {
			break
		}
		n++
	}
	if n != 10 {
		t.Fatalf("法阵配置数量=%d want=10", n)
	}
	if _, ok := zhenfacfg.FazhenConfigAt(0); ok {
		t.Fatal("idx=0 应越界")
	}
	if _, ok := zhenfacfg.FazhenConfigAt(11); ok {
		t.Fatal("idx=11 应越界")
	}
}

func TestFazhenConfigFirstEntry(t *testing.T) {
	cfg, ok := zhenfacfg.FazhenConfigAt(1)
	if !ok {
		t.Fatal("缺少第 1 条法阵配置")
	}
	if cfg.Jingjie != 2 {
		t.Fatalf("jingjie=%d want=2", cfg.Jingjie)
	}
	if cfg.Cost != 10 || cfg.LockCash1 != 30 || cfg.LockCash2 != 80 {
		t.Fatalf("消耗字段异常: %+v", cfg)
	}
	if cfg.ItemType != "ZH00149" {
		t.Fatalf("item_type=%q want=ZH00149", cfg.ItemType)
	}
	if len(cfg.Stuff1) != 1 || cfg.Stuff1[0].Item != "ZH00103" || cfg.Stuff1[0].Count != 50 {
		t.Fatalf("stuff1=%+v", cfg.Stuff1)
	}
	if len(cfg.Stuff3) != 3 {
		t.Fatalf("stuff3 项数=%d want=3：%+v", len(cfg.Stuff3), cfg.Stuff3)
	}
	if len(cfg.Stuff3_1) != 3 || len(cfg.Stuff3_2) != 3 {
		t.Fatalf("锁定祭炼配置项数异常: %+v / %+v", cfg.Stuff3_1, cfg.Stuff3_2)
	}
}

func TestParseItemCounts(t *testing.T) {
	got := zhenfacfg.ParseItemCounts(` "ZH00103":50, "ZH00297":15, "ZH00296":15,`)
	if len(got) != 3 {
		t.Fatalf("解析项数=%d want=3：%+v", len(got), got)
	}
	want := []zhenfacfg.ItemCount{{"ZH00103", 50}, {"ZH00297", 15}, {"ZH00296", 15}}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 项=%+v want=%+v", i, got[i], want[i])
		}
	}
	if zhenfacfg.ParseItemCounts("") != nil && len(zhenfacfg.ParseItemCounts("")) != 0 {
		t.Fatal("空串应解析为空")
	}
}

func TestFazhenStuffForJingjie(t *testing.T) {
	got := zhenfacfg.FazhenStuffForJingjie(2)
	if len(got) != 3 || got[0].Item != "ZH00103" {
		t.Fatalf("境界 2 的祭炼材料异常：%+v", got)
	}
	if zhenfacfg.FazhenStuffForJingjie(99) != nil {
		t.Fatal("未知境界应返回 nil")
	}
}

func TestFazhenActivityLoot(t *testing.T) {
	got := zhenfacfg.FazhenActivityLoot(2)
	if len(got) != 3 {
		t.Fatalf("境界 2 活动掉落项数=%d want=3：%+v", len(got), got)
	}
	if got[0].Item != "ZH00103" || got[0].Count != 2 {
		t.Fatalf("主材料=%+v want={ZH00103 2}", got[0])
	}
	for _, it := range got[1:] {
		if it.Count != 1 {
			t.Fatalf("副材料数量=%d want=1：%+v", it.Count, it)
		}
	}
	if zhenfacfg.FazhenActivityLoot(99) != nil {
		t.Fatal("未知境界应返回 nil")
	}
}

func TestFazhenPropRange(t *testing.T) {
	r := zhenfacfg.FazhenPropRange(2)
	if r == nil {
		t.Fatal("缺少境界 2 的属性范围")
	}
	if r["iAttack"] != 1200 || r["iDefence"] != 600 || r["iSpeed"] != 240 {
		t.Fatalf("境界 2 属性基准异常：%+v", r)
	}
	// 返回副本：外部修改不污染缓存。
	r["iAttack"] = 1
	if again := zhenfacfg.FazhenPropRange(2); again["iAttack"] != 1200 {
		t.Fatalf("属性范围缓存被污染：%d", again["iAttack"])
	}
	if zhenfacfg.FazhenPropRange(99) != nil {
		t.Fatal("未知境界应返回 nil")
	}
}
