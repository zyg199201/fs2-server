package fs2server

// gm_search_query_internal_test.go —— 物品查询扩展能力（分类/品质/分页/多词/别名）。
//
// 这是 GM"物品找不到"的主要修复面：分类树按 cat 拉、品质筛选、10719 条分页、
// 以及"记不住物品名"时的多词与功能词别名。

import (
	itembag "fs2server/internal/bag"
	"strings"
	"testing"
)

// TestSearchItemsQueryFiltersByCatAndQuality 按分类与品质过滤，total 为过滤后总数。
func TestSearchItemsQueryFiltersByCatAndQuality(t *testing.T) {
	ensureItemMetaForTest(t)

	items, total := SearchItemsQuery(GmItemQuery{Cat: itembag.CatDrug, Limit: 100})
	if total == 0 || len(items) == 0 {
		t.Fatal("药品分类应有结果")
	}
	for _, it := range items {
		if it.Cat != itembag.CatDrug {
			t.Fatalf("%s cat=%q want drug", it.CType, it.Cat)
		}
	}

	_, totalQ1 := SearchItemsQuery(GmItemQuery{Cat: itembag.CatGem, Quality: "1", Limit: 1000})
	_, totalAll := SearchItemsQuery(GmItemQuery{Cat: itembag.CatGem, Limit: 1000})
	if totalAll == 0 || totalQ1 >= totalAll {
		t.Fatalf("品质筛选没生效：grow=1 有 %d 条，全部 %d 条", totalQ1, totalAll)
	}
}

// TestSearchItemsQueryMultiWordAND 多词按 AND：每个词都要命中。
func TestSearchItemsQueryMultiWordAND(t *testing.T) {
	ensureItemMetaForTest(t)
	items, _ := SearchItemsQuery(GmItemQuery{Q: "谷神 丸", Limit: 100})
	if len(items) == 0 {
		t.Fatal("多词 AND「谷神 丸」应命中谷神丸")
	}
	for _, it := range items {
		blob := strings.ToLower(it.CType + " " + it.Name + " " + it.Desc)
		if !strings.Contains(blob, "谷神") || !strings.Contains(blob, "丸") {
			t.Fatalf("%s 不满足 AND 条件: %+v", it.CType, it)
		}
	}
}

// TestSearchItemsQueryAliasHitsDrugs 功能词别名：搜「回血」落到药品类。
func TestSearchItemsQueryAliasHitsDrugs(t *testing.T) {
	ensureItemMetaForTest(t)
	items, total := SearchItemsQuery(GmItemQuery{Q: "回血", Limit: 100})
	if total == 0 || len(items) == 0 {
		t.Fatal("别名「回血」应命中药品")
	}
	for _, it := range items {
		if it.Cat != itembag.CatDrug {
			t.Fatalf("%s cat=%q want drug", it.CType, it.Cat)
		}
	}
}

// TestSearchItemsQueryUnknownCatReturnsEmpty 未知分类返回空，不 500、不倒全量。
func TestSearchItemsQueryUnknownCatReturnsEmpty(t *testing.T) {
	ensureItemMetaForTest(t)
	items, total := SearchItemsQuery(GmItemQuery{Cat: "no_such_cat", Limit: 100})
	if len(items) != 0 || total != 0 {
		t.Fatalf("items=%d total=%d", len(items), total)
	}
}

// TestSearchItemsQueryOffsetBeyondTotal 偏移越界返回空，但 total 仍正确。
func TestSearchItemsQueryOffsetBeyondTotal(t *testing.T) {
	ensureItemMetaForTest(t)
	items, total := SearchItemsQuery(GmItemQuery{Limit: 10, Offset: 999999})
	if len(items) != 0 {
		t.Fatalf("len=%d want 0", len(items))
	}
	if total != 10719 {
		t.Fatalf("total=%d want 10719", total)
	}
}

// TestCategoriesSumMatchesTotal 分类树各叶子合计 = 物品总数（不能漏类、不能重复计）。
func TestCategoriesSumMatchesTotal(t *testing.T) {
	ensureItemMetaForTest(t)
	sum := 0
	for _, c := range GmCategories() {
		sum += c.Count
	}
	if sum != 10719 {
		t.Fatalf("分类合计=%d want 10719", sum)
	}
}
