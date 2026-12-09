package handlers

import (
	"testing"
)

// TestShopBuySuccess 购买成功：扣钱、入包、发 365/495。
func TestShopBuySuccess(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 1000

	h := shopBuyHandler{cfg: cfg}
	h.Handle(a, []interface{}{int32(5019), "YP01003", int32(2), int32(5019)})

	if a.State.Cash != 800 {
		t.Fatalf("cash=%d want 800", a.State.Cash)
	}
	if got := a.State.Items["YP01003"]; got != 2 {
		t.Fatalf("YP01003 x%d want 2", got)
	}
	pids := drainPIDs(a)
	if !hasPID(pids, 365) || !hasPID(pids, 495) {
		t.Fatalf("购买回包缺 365/495: %v", pids)
	}
}

// TestShopBuyNotEnoughCash 金钱不足不扣钱、不发物品。
func TestShopBuyNotEnoughCash(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 100

	h := shopBuyHandler{cfg: cfg}
	h.Handle(a, []interface{}{int32(5019), "YP01003", int32(2), int32(5019)})

	if a.State.Cash != 100 {
		t.Fatalf("cash=%d want 100", a.State.Cash)
	}
	if got := a.State.Items["YP01003"]; got != 0 {
		t.Fatalf("不应入包，实际 x%d", got)
	}
}

// TestShopBuyUnknownGood 未知商品不扣钱。
func TestShopBuyUnknownGood(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	a.State.Cash = 1000

	h := shopBuyHandler{cfg: cfg}
	h.Handle(a, []interface{}{int32(5019), "NOT_EXIST", int32(1), int32(5019)})

	if a.State.Cash != 1000 {
		t.Fatalf("cash=%d want 1000", a.State.Cash)
	}
}
