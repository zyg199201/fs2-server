package fs2server

import (
	"reflect"
	"testing"
)

// TestXK132LuHuaYinSortShape 露华引 132050 目标保真（规格 D3 + 引擎 E11）：
// desc「为己方3*3范围内的4个血量最低的单位持续回复气血」——sort 选择器声明
// shape:around 时必须先圈 3×3 再按 hp_percent 升序取 count，范围外血量再低
// 也不入选；无 shape 的 sort（水明决 132010）保持全阵营口径。
func TestXK132LuHuaYinSortShape(t *testing.T) {
	ctx := NewTurnCtx()
	// order → (row,col)，每行 5 列。中心 order2=(0,1)，3×3 覆盖
	// (0,0)(0,1)(0,2)(1,0)(1,1)(1,2) = order 1/2/3/6/7/8。
	// 100007 摆在 order4=(0,3)：全场血量最低但**范围外**，验证形状生效。
	ctx.SetSource(&stubUnitSource{hps: map[int32][2]int32{
		100001: {100, 1000}, // order1 范围内 10%
		100002: {900, 1000}, // order2 中心   90%
		100003: {200, 1000}, // order3 范围内 20%
		100004: {300, 1000}, // order6 范围内 30%
		100005: {400, 1000}, // order7 范围内 40%
		100006: {500, 1000}, // order8 范围内 50%
		100007: {50, 1000},  // order4 范围外  5%（全场最低，不得入选）
	}})
	for _, c := range []struct {
		id    int32
		order int32
	}{{100001, 1}, {100002, 2}, {100003, 3}, {100007, 4}, {100004, 6}, {100005, 7}, {100006, 8}} {
		ctx.RegisterAt(c.id, UnitHero, 1, c.order)
	}
	spec := &targetSpec{Side: "ally", Selector: "sort", Shape: "around", W: 3, H: 3,
		Count: 4, By: "hp_percent", Order: "asc"}
	got := resolveTargets(ctx, spec, 100002, 1, 2)
	want := []int32{100001, 100003, 100004, 100005}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("3x3 内血量最低 4 个=%v，期望 %v（100007 范围外不得入选，中心 100002 非最低不占席）", got, want)
	}

	// 对照：无 shape 的 sort 维持全阵营口径（100007 全场最低入选）。
	specPlain := &targetSpec{Side: "ally", Selector: "sort", Count: 4, By: "hp_percent", Order: "asc"}
	gotPlain := resolveTargets(ctx, specPlain, 100002, 1, 2)
	wantPlain := []int32{100007, 100001, 100003, 100004}
	if !reflect.DeepEqual(gotPlain, wantPlain) {
		t.Fatalf("无 shape sort=%v，期望全阵营 %v", gotPlain, wantPlain)
	}
}
