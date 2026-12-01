package fs2server

import "testing"

// fightcrit_test.go 暴击换算边界（设计 §6.5，口径发明注记见 fightcrit.go 头注释）。

func TestBaojiRate(t *testing.T) {
	cases := []struct {
		lv   uint64
		want int64
	}{
		{0, 0},              // 无等级无暴击
		{79, 5},             // 对齐基线 402 桩常数 5%
		{1, 0},              // 1*100/1501=0
		{1500, 50},          // 1500*100/3000=50
		{3000, 66},          // 3000*100/4500=66
		{1 << 20, 75},       // 巨额等级钳到上限
	}
	for _, c := range cases {
		if got := BaojiRate(c.lv); got != c.want {
			t.Fatalf("BaojiRate(%d)=%d want %d", c.lv, got, c.want)
		}
	}
}
