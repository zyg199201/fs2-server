package fs2server

import "testing"

// fightcrit_test.go 暴击换算与基础属性补齐的边界测试。

func TestBaojiRate(t *testing.T) {
	cases := []struct {
		lv   uint64
		want int64
	}{
		{0, 0},        // 无等级无暴击
		{79, 5},       // 基础暴击 5%（基础等级由配置 baseRatePct 反推）
		{1, 0},        // 1*100/1501=0
		{1500, 50},    // 1500*100/3000=50
		{3000, 66},    // 3000*100/4500=66
		{1 << 20, 75}, // 巨额等级钳到上限
	}
	for _, c := range cases {
		if got := BaojiRate(c.lv); got != c.want {
			t.Fatalf("BaojiRate(%d)=%d want %d", c.lv, got, c.want)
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

// 基础暴击属性补齐：等级/程度键全部建出，基础率 5%，且幂等。
func TestEnsureCombatBaseCrit(t *testing.T) {
	st := &PlayerState{Attrs: map[string]uint64{"iAttack": 307}}
	if !EnsureCombatBaseCrit(st) {
		t.Fatal("首次补齐应返回 changed=true")
	}
	for _, key := range []string{"iWuliBaojiji", "iFashuBaoji", "iWuliBaoji", "iWuliBaojidu", "iFashuBaojidu"} {
		if _, ok := st.Attrs[key]; !ok {
			t.Fatalf("补齐后缺少属性键 %s", key)
		}
	}
	if got := BaojiRate(st.Attrs["iWuliBaojiji"]); got != 5 {
		t.Fatalf("物理基础暴击率应为 5%%，实得 %d%%", got)
	}
	if got := BaojiRate(st.Attrs["iFashuBaoji"]); got != 5 {
		t.Fatalf("法术基础暴击率应为 5%%，实得 %d%%", got)
	}
	if EnsureCombatBaseCrit(st) {
		t.Fatal("第二次补齐应为幂等（changed=false）")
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
