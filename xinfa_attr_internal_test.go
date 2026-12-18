package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// 心法属性接入（497 i_attribute）回归：
// 心法等级必须能通过 mergeXinfaAttrBonus 合并进属性列表，且只影响上限类属性。

func xinfaAttrValue(values [][2]int32, name string) (int32, bool) {
	id, ok := config.PropNameToID(name)
	if !ok {
		return 0, false
	}
	for _, kv := range values {
		if kv[0] == id {
			return kv[1], true
		}
	}
	return 0, false
}

func TestMergeXinfaAttrBonus(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}

	st := &PlayerState{Level: 100}
	// 乾坤 5 级 → iAttack +5；紫薇 3 级 → iHpMax/iMpMax +3。
	st.Xinfa.Levels = map[uint32]uint32{10001: 5, 10011: 3}

	out := mergeXinfaAttrBonus(nil, st)

	if got, ok := xinfaAttrValue(out, "iAttack"); !ok || got != 5 {
		t.Fatalf("iAttack = %d（存在=%v），期望 5", got, ok)
	}
	if got, ok := xinfaAttrValue(out, "iHpMax"); !ok || got != 3 {
		t.Fatalf("iHpMax = %d（存在=%v），期望 3", got, ok)
	}
	if got, ok := xinfaAttrValue(out, "iMpMax"); !ok || got != 3 {
		t.Fatalf("iMpMax = %d（存在=%v），期望 3", got, ok)
	}
	// 紫薇是气血「上限」，绝不能写进当前值 iHp。
	if _, ok := xinfaAttrValue(out, "iHp"); ok {
		t.Fatal("心法不应修改当前气血 iHp")
	}
}

func TestMergeXinfaAttrBonusAccumulates(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	attackID, ok := config.PropNameToID("iAttack")
	if !ok {
		t.Fatal("prop_rule 缺 iAttack")
	}
	// 已有 iAttack 20，心法 +5 → 25（累加而不是覆盖）。
	values := [][2]int32{{attackID, 20}}
	st := &PlayerState{Level: 100}
	st.Xinfa.Levels = map[uint32]uint32{10001: 5}

	out := mergeXinfaAttrBonus(values, st)
	if got, _ := xinfaAttrValue(out, "iAttack"); got != 25 {
		t.Fatalf("iAttack = %d，期望 25", got)
	}
}

func TestMergeXinfaAttrBonusEmpty(t *testing.T) {
	st := &PlayerState{Level: 100}
	values := [][2]int32{{1, 7}}
	if out := mergeXinfaAttrBonus(values, st); len(out) != 1 || out[0][1] != 7 {
		t.Fatalf("无心法时不应改动属性列表: %v", out)
	}
	if out := mergeXinfaAttrBonus(values, nil); len(out) != 1 {
		t.Fatalf("nil 状态不应 panic: %v", out)
	}
}

// TestXinfaAdvancedAttrBonus 进阶心法 10013-10020 必须产出属性加成。
//
// 缺陷：这 8 条原先在 XinfaAttrBonus 里没有 case（注释写"暂不外溢"），
// 导致学习器定/寸芒/破军/神佑/飞霜/乘风/残月/两仪后，人物面板的
// 物理暴击等级/暴击程度/破防/免疫、法术暴击/程度/穿透/抗性 全部不变化。
//
// 属性名依据客户端权威映射 panel/main/detail_prop_panel.lua.dec 的
// prop_mapping_rule1/2（面板实际读取的键）。
func TestXinfaAdvancedAttrBonus(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	cases := []struct {
		id   uint32
		name string
		prop string
	}{
		{10013, "器定", "iWuliBaojiji"},
		{10014, "寸芒", "iWuliBaojidu"},
		{10015, "破军", "iWuliPofang"},
		{10016, "神佑", "iWuliMianyi"},
		{10017, "飞霜", "iFashuBaoji"},
		{10018, "乘风", "iFashuBaojidu"},
		{10019, "残月", "iFashuChuantou"},
		{10020, "两仪", "iFashuKangxing"},
	}
	for _, c := range cases {
		def, ok := XinfaDefByID(c.id)
		if !ok {
			t.Fatalf("%s(%d) 未定义", c.name, c.id)
		}
		want := def.Coef1 * 3 // 假设 3 级
		st := &PlayerState{Level: 100}
		st.Xinfa.Levels = map[uint32]uint32{c.id: 3}
		out := mergeXinfaAttrBonus(nil, st)
		got, exists := xinfaAttrValue(out, c.prop)
		if !exists {
			t.Fatalf("%s(%d) 学习 3 级后未产出 %s（缺陷复现）", c.name, c.id, c.prop)
		}
		if int64(got) != want {
			t.Fatalf("%s(%d) 的 %s = %d，期望 %d", c.name, c.id, c.prop, got, want)
		}
	}
	// 同时确认属性名都能被 497 打包解析（否则仍会被静默丢弃）
	if _, ok := config.PropNameToID("iWuliBaojiji"); !ok {
		t.Fatal("iWuliBaojiji 不在 prop_rule")
	}
}
