package fightbuilder

import (
	"strings"
	"testing"
)

// fightbuilder/builder_test.go —— W1-W7 规则守卫（移植 Python test_wire_builder.py 的核心断言）。

func cmdIDs(cmds []cmd) []int {
	out := []int{}
	for _, c := range cmds {
		out = append(out, c[0].(int))
	}
	return out
}

func hasCmd(cmds []cmd, head int) bool {
	for _, c := range cmds {
		if c[0] == head {
			return true
		}
	}
	return false
}

func TestBuildBasic(t *testing.T) {
	b := NewWireBuilder(100001, "1110103")
	if err := b.Cast([]int32{900001}, 2, 13); err != nil {
		t.Fatal(err)
	}
	b.Damage(900001, -1289, "hp", false, true)
	pct := int32(74)
	b.Percent(900001, hpProp, pct)
	cmds, err := b.Build(true)
	if err != nil {
		t.Fatal(err)
	}
	ids := cmdIDs(cmds)
	// 7,11,12, 1,13,3,4,15,2, 8,20
	want := []int{7, 11, 12, 1, 13, 3, 4, 15, 2, 8, 20}
	if len(ids) != len(want) {
		t.Fatalf("命令数 %d 期望 %d: %v", len(ids), len(want), ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("第 %d 条 cmd=%d 期望 %d: %v", i, ids[i], want[i], ids)
		}
	}
}

func TestW1CastRequired(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Damage(900001, -100, "hp", false, true)
	if _, err := b.Build(true); err == nil || !strings.Contains(err.Error(), "cast") {
		t.Fatalf("缺 cast() 应报错，实得 %v", err)
	}
}

func TestW2DieNeedsNegativeDamage(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Cast([]int32{900001}, 2, 13)
	if err := b.Die(900001); err == nil {
		t.Fatal("die() 前没有负伤害应报错")
	}
}

func TestW3DamageAddsHit(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Cast([]int32{900001}, 2, 13)
	b.Damage(900001, -100, "hp", false, true)
	cmds, _ := b.Build(false)
	found := false
	for _, c := range cmds {
		if c[0] == 3 {
			for _, v := range c[1:] {
				if v == int32(900001) {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("damage 的目标应自动进 3 受击列表")
	}
}

func TestW4HealNeedsPercent(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Cast([]int32{900001}, 2, 13)
	b.Heal(100001, 500, nil) // 没配百分比
	if _, err := b.Build(false); err == nil || !strings.Contains(err.Error(), "iHpPercent") {
		t.Fatalf("heal 缺百分比应报错，实得 %v", err)
	}
	pct := int32(80)
	b2 := NewWireBuilder(1, "1110103")
	b2.Cast([]int32{900001}, 2, 13)
	b2.Heal(100001, 500, &pct)
	if _, err := b2.Build(false); err != nil {
		t.Fatalf("heal 配百分比应通过: %v", err)
	}
}

func TestW5DuplicateAddon(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Cast([]int32{900001}, 2, 13)
	if err := b.Addon(900001, "pojia", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Addon(900001, "pojia", nil, nil); err == nil {
		t.Fatal("同组重复挂同一状态应报错")
	}
	b.BeginGroup() // 新组后可以再挂
	if err := b.Addon(900001, "pojia", nil, nil); err != nil {
		t.Fatalf("新组再挂应通过: %v", err)
	}
}

func TestW6BoutEndOnce(t *testing.T) {
	b := NewWireBuilder(1, "1110103")
	b.Cast([]int32{900001}, 2, 13)
	b.Damage(900001, -100, "hp", false, true)
	cmds, _ := b.Build(true)
	if !hasCmd(cmds, 20) {
		t.Fatal("boutEnd=true 应有 20")
	}
	b2 := NewWireBuilder(1, "1110103")
	b2.Cast([]int32{900001}, 2, 13)
	cmds2, _ := b2.Build(false)
	if hasCmd(cmds2, 20) {
		t.Fatal("boutEnd=false 不应有 20")
	}
}

func TestCheckSeq(t *testing.T) {
	good := []cmd{{7, "1110103"}, {11, int32(1)}, {12, int32(2), int32(13)},
		{1}, {13, int32(1), "1110103", int32(2), int32(13)}, {2}, {8}, {20}}
	if err := CheckSeq(good); err != nil {
		t.Fatalf("合法序列应通过: %v", err)
	}
	bad := []cmd{{1}, {15, int32(1), "x", int32(2)}, {2}} // 15 在动作列表内其实合法
	if err := CheckSeq(bad); err != nil {
		t.Fatalf("15 在 1..2 内应通过: %v", err)
	}
	bad2 := []cmd{{15, int32(1), "x", int32(2)}} // 15 在列表外
	if err := CheckSeq(bad2); err == nil {
		t.Fatal("15 在动作列表外应报错")
	}
	bad3 := []cmd{{20}, {20}}
	if err := CheckSeq(bad3); err == nil {
		t.Fatal("20 出现两次应报错")
	}
}
