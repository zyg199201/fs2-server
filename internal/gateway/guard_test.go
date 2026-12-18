package gateway

import (
	"testing"
	"time"
)

func TestAllowSeqDedupAndTTL(t *testing.T) {
	g := NewGuard(time.Minute, 0)
	now := time.Unix(1000, 0)
	g.now = func() time.Time { return now }
	if !g.AllowSeq(7, "bag.sell", 1) {
		t.Fatal("first seq should pass")
	}
	if g.AllowSeq(7, "bag.sell", 1) {
		t.Fatal("duplicate seq should be rejected")
	}
	if !g.AllowSeq(8, "bag.sell", 1) {
		t.Fatal("different uid same seq should pass")
	}
	if !g.AllowSeq(7, "bag.split", 1) {
		t.Fatal("different op same seq should pass")
	}
	now = now.Add(61 * time.Second)
	if !g.AllowSeq(7, "bag.sell", 1) {
		t.Fatal("expired seq should pass again")
	}
}

func TestAllowDebounce(t *testing.T) {
	g := NewGuard(time.Minute, 500*time.Millisecond)
	now := time.Unix(2000, 0)
	g.now = func() time.Time { return now }
	if !g.AllowDebounce(1, "stall.buy") {
		t.Fatal("first request should pass")
	}
	if g.AllowDebounce(1, "stall.buy") {
		t.Fatal("rapid duplicate should be rejected")
	}
	if !g.AllowDebounce(2, "stall.buy") {
		t.Fatal("different player should pass")
	}
	if !g.AllowDebounce(1, "stall.on") {
		t.Fatal("different op should pass")
	}
	now = now.Add(501 * time.Millisecond)
	if !g.AllowDebounce(1, "stall.buy") {
		t.Fatal("after window should pass")
	}
}
