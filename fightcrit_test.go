package fs2server

import "testing"

// fightcrit_test.go 暴击换算与基础属性补齐的边界测试。

func TestBaojiRate(t *testing.T) {
	cases := []struct {
		lv, grade uint64
		want      int64
	}{
		{0, 90, 0},        // 无等级无暴击
		{1, 90, 0},        // 1^(2/3)*100/155=0
		{79, 90, 11},      // 旧基础等级 79 在 90 级按客户端公式约 11%
		{245, 90, 25},     // 灵兽自带 245 → 面板 25%
		{690, 90, 50},     // 高级奇袭 +690 → 50%
		{935, 90, 61},     // 245+690=935 → 61%
		{245, 60, 35},     // 同等级换算：60 级 245 → 35%
		{1 << 20, 90, 75}, // 巨额等级钳到规则上限
	}
	for _, c := range cases {
		if got := BaojiRate(c.lv, c.grade); got != c.want {
			t.Fatalf("BaojiRate(%d,%d)=%d want %d", c.lv, c.grade, got, c.want)
		}
	}
}

// 物理暴击等级同时读取客户端权威键 iWuliBaojiji 与旧键 iWuliBaoji，
// 两处来源（基础/装备 + 旧技能 stat_mod）相加，不能漏读旧键。
func TestCritLevelCombinesKeys(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.SetSource(&stubUnitSource{
		attrs: map[int32]map[string]uint64{
			1: {"iWuliBaojiji": 100, "iWuliBaoji": 50, "iFashuBaoji": 30},
		},
	})
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 1}}
	if got := e.critLevel(1, true); got != 150 {
		t.Fatalf("物理暴击等级应为 100+50=150，实得 %d", got)
	}
	if got := e.critLevel(1, false); got != 30 {
		t.Fatalf("法术暴击等级应为 30，实得 %d", got)
	}
}

// 基础暴击属性补齐：等级/程度键全部建出，且幂等。
func TestEnsureCombatBaseCrit(t *testing.T) {
	st := &PlayerState{Attrs: map[string]uint64{"iAttack": 307, "iGrade": 90}}
	if !EnsureCombatBaseCrit(st) {
		t.Fatal("首次补齐应返回 changed=true")
	}
	for _, key := range []string{"iWuliBaojiji", "iFashuBaoji", "iWuliBaoji", "iWuliBaojidu", "iFashuBaojidu"} {
		if _, ok := st.Attrs[key]; !ok {
			t.Fatalf("补齐后缺少属性键 %s", key)
		}
	}
	if got := BaojiRate(st.Attrs["iWuliBaojiji"], 90); got != 5 {
		t.Fatalf("物理基础暴击等级 %d 在 90 级按客户端公式应为 5%%，实得 %d%%", st.Attrs["iWuliBaojiji"], got)
	}
	if got := BaojiRate(st.Attrs["iFashuBaoji"], 90); got != 5 {
		t.Fatalf("法术基础暴击等级 %d 在 90 级按客户端公式应为 5%%，实得 %d%%", st.Attrs["iFashuBaoji"], got)
	}
	if EnsureCombatBaseCrit(st) {
		t.Fatal("第二次补齐应为幂等（changed=false）")
	}

	// 旧档 79（线性公式误算）按当前等级迁移：15 级应为 4，面板 5%，不是 43%。
	old := &PlayerState{Level: 15, Attrs: map[string]uint64{"iWuliBaojiji": 79, "iFashuBaoji": 79}}
	if !EnsureCombatBaseCrit(old) {
		t.Fatal("旧档 79 应迁移为当前等级基础等级")
	}
	if got := old.Attrs["iWuliBaojiji"]; got != 4 {
		t.Fatalf("15 级物理基础暴击等级应为 4，实得 %d", got)
	}
	if got := BaojiRate(old.Attrs["iWuliBaojiji"], 15); got != 5 {
		t.Fatalf("15 级物理基础暴击率应为 5%%，实得 %d%%", got)
	}
	if got := BaojiRate(old.Attrs["iFashuBaoji"], 15); got != 5 {
		t.Fatalf("15 级法术基础暴击率应为 5%%，实得 %d%%", got)
	}
	// 已有装备加成的更高值不能动。
	geared := &PlayerState{Level: 15, Attrs: map[string]uint64{"iWuliBaojiji": 120, "iFashuBaoji": 79}}
	EnsureCombatBaseCrit(geared)
	if got := geared.Attrs["iWuliBaojiji"]; got != 120 {
		t.Fatalf("装备加成暴击等级 120 被迁移覆盖为 %d", got)
	}
}

// 暴击行带中文「暴击」标记，组流必须整条 UTF-8 下发，否则客户端看不到暴击样式。
func TestPlanNeedsUTF8ForCrit(t *testing.T) {
	critPlan := &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{
		{Target: 1, Value: -100, Kind: "hp", Crit: true, Hit: true},
	}}}}
	if !planNeedsUTF8(critPlan) {
		t.Fatal("含暴击标记的计划必须走 UTF-8")
	}
	normalPlan := &CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{
		{Target: 1, Value: -100, Kind: "hp", Hit: true},
	}}}}
	if planNeedsUTF8(normalPlan) {
		t.Fatal("无暴击/无添加战士的计划不应强制 UTF-8")
	}
}
