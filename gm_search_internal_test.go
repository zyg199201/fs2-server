package fs2server

import (
	"strings"
	"testing"
)

// ensureItemMetaForTest 安全触发物品表加载（不走会 log.Fatalf 的 MustLoadItemMeta）。
func ensureItemMetaForTest(t *testing.T) {
	t.Helper()
	itemMetaOnce.Do(loadItemMeta)
	if itemMetaErr != nil {
		t.Fatalf("物品表加载失败: %v", itemMetaErr)
	}
	if len(itemMetaByType) == 0 {
		t.Fatal("物品表为空")
	}
}

// TestSearchItemsByName 按名称关键字"宝盒"应命中装备宝盒族。
func TestSearchItemsByName(t *testing.T) {
	ensureItemMetaForTest(t)
	got := SearchItems("宝盒", 50)
	if len(got) == 0 {
		t.Fatal("按名称搜'宝盒'应命中装备宝盒族")
	}
	for _, it := range got {
		if !strings.Contains(it.Name, "宝盒") && !strings.Contains(it.Desc, "宝盒") {
			t.Fatalf("结果不含关键字: %+v", it)
		}
	}
}

// TestSearchItemsByCTypePrefix 按 cType 前缀"RW01"应命中。
func TestSearchItemsByCTypePrefix(t *testing.T) {
	ensureItemMetaForTest(t)
	got := SearchItems("RW01", 50)
	if len(got) == 0 {
		t.Fatal("按 cType 前缀 RW01 应命中")
	}
	for _, it := range got {
		if !strings.Contains(strings.ToLower(it.CType), "rw01") {
			t.Fatalf("结果 cType 不含 RW01: %+v", it)
		}
	}
}

// TestSearchItemsEmptyQ 空 q 返回 ≤limit 条，不报错、不为 nil。
func TestSearchItemsEmptyQ(t *testing.T) {
	ensureItemMetaForTest(t)
	got := SearchItems("", 10)
	if got == nil {
		t.Fatal("空 q 应返回非 nil 切片")
	}
	if len(got) > 10 {
		t.Fatalf("空 q 应截断到 limit=10，实得 %d", len(got))
	}
}

// TestSearchItemsLimit 截断到 limit。
func TestSearchItemsLimit(t *testing.T) {
	ensureItemMetaForTest(t)
	got := SearchItems("", 3)
	if len(got) > 3 {
		t.Fatalf("应截断到 3 条，实得 %d", len(got))
	}
}
