package fs2server

import (
	equipcfg "fs2server/internal/equip"
	"testing"
)

// equip_item_internal_test.go —— 旧版装备 key 索引（info_equip_item.lua.dec）的守卫测试。
//
// 装备宝盒按「品质+类型+门派+境界」前缀组池，前缀口径一旦和表里的 key 错位，
// 开盒会静默开出空池或错误门派的装备。这里直接锁前缀与真实条目。

func TestEquipItemKeysByPrefix(t *testing.T) {
	keys := equipcfg.EquipItemKeysByPrefix("BE12")
	if len(keys) == 0 {
		t.Fatalf("BE12 候选池为空")
	}
	for i, k := range keys {
		if len(k) != 7 || k[:4] != "BE12" {
			t.Fatalf("key=%q 不满足 BE12 前缀", k)
		}
		if i > 0 && keys[i-1] >= k {
			t.Fatalf("候选池未按字典序排序: %q >= %q", keys[i-1], k)
		}
	}
	if got := equipcfg.EquipItemKeysByPrefix("ZZ99"); len(got) != 0 {
		t.Fatalf("不存在的 ZZ99 应返回空，实际 %v", got)
	}
}

func TestEquipItemName(t *testing.T) {
	if got := equipcfg.EquipItemName("BE12101"); got != "彼岸" {
		t.Fatalf("BE12101 名称=%q，期望 彼岸", got)
	}
	if got := equipcfg.EquipItemName("NOPE"); got != "" {
		t.Fatalf("未知 key 名称应为空，实际 %q", got)
	}
}

func TestNewEquipItemKeysByPrefix(t *testing.T) {
	keys := equipcfg.NewEquipItemKeysByPrefix("BEA2")
	if len(keys) == 0 {
		t.Fatalf("BEA2 新装备候选池为空")
	}
	for i, k := range keys {
		if len(k) != 7 || k[:4] != "BEA2" {
			t.Fatalf("key=%q 不满足 BEA2 前缀", k)
		}
		if i > 0 && keys[i-1] >= k {
			t.Fatalf("候选池未按字典序排序: %q >= %q", keys[i-1], k)
		}
	}
	if got := equipcfg.NewEquipItemKeysByPrefix("GEA1"); len(got) == 0 {
		t.Fatalf("GEA1 缘生候选池为空")
	}
	if got := equipcfg.NewEquipItemName("BEA2101"); got != "定魂锤" {
		t.Fatalf("BEA2101 名称=%q，期望 定魂锤", got)
	}
}
