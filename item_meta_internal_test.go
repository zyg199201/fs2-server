package fs2server

// item_meta_internal_test.go —— 物品表加载完整度断言。
//
// 2026-12-11：GM 后台"物品不全"的根因是只加载 7 张表、且块尾正则要求逗号导致
// 每张表最后一条被漏掉。这里钉住三件事：16 张表全都进索引、表尾条目不再漏、
// 新表的条目都取到了名字（没名字的条目在 GM 界面上是空白行）。

import (
	itembag "fs2server/internal/bag"
	"testing"
)

// TestItemMetaLoads16Tables 16 张表的条目总数（含每张表最后一条）。
func TestItemMetaLoads16Tables(t *testing.T) {
	itembag.MustLoadItemMeta()
	if n := len(itembag.ItemMetaMap()); n != 10719 {
		t.Fatalf("物品总数=%d want 10719", n)
	}
}

// TestItemMetaLastBlockOfEachTable 每张表最后一条（块尾无逗号）也要加载。
func TestItemMetaLastBlockOfEachTable(t *testing.T) {
	itembag.MustLoadItemMeta()
	for _, cType := range []string{"YP02022", "LH00682", "FX00033"} {
		if _, ok := itembag.ItemMetaMap()[cType]; !ok {
			t.Fatalf("缺表尾条目 %s（块尾正则没放宽）", cType)
		}
	}
}

// TestItemMetaNewTablesHaveNames 新补的表每个抽样条目都要有名字。
func TestItemMetaNewTablesHaveNames(t *testing.T) {
	itembag.MustLoadItemMeta()
	cases := map[string]string{
		"YP01003": "谷神丸",       // 药品
		"LH00001": "首充礼包",      // 礼包
		"ND01001": "气吞山河",      // 内丹
		"BF00001": "苦修·执锐一级",   // 修行增益
		"FX00001": "御风纸鸢",      // 飞行器
		"TS03001": "一级祝福图饰",    // 图饰
		"TZ05001": "50级武器制作图纸", // 装备升级材料
		"MS00155": "百叶桃",       // 灵材
	}
	for cType, wantName := range cases {
		m, ok := itembag.ItemMetaMap()[cType]
		if !ok {
			t.Fatalf("缺条目 %s", cType)
		}
		if m.Name != wantName {
			t.Fatalf("%s name=%q want %q", cType, m.Name, wantName)
		}
	}
}
