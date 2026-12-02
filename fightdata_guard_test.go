package fs2server

import "testing"

// TestFabaoPerLevelFormulas 数据守卫（#66/#67）：kind=fabao 且有 effect_defs 的
// 条目，defs 中引用的公式表达式必须属于该条目自身的 Formulas per-level 权威表
// （1 级 +340 / 2~4 级 +2182 实证）——防管道回归「统一 base 一口价公式」。
// 例外：desc 本无 #f 公式段的近似口径条目（181060 水镜 / 181080 夺魄 /
// 181110 风驰 / 181120 不可侵犯 / 181090 乾坤清定），其近似公式不走 per-level 表。
func TestFabaoPerLevelFormulas(t *testing.T) {
	data, err := LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	approx := map[string]bool{
		"181060": true, "181080": true, "181110": true,
		"181120": true, "181090": true,
	}
	n := 0
	for sid, info := range data.ByID {
		if info.Kind != "fabao" || len(info.EffectDefs) == 0 {
			continue
		}
		if approx[sid[:len(sid)-1]] {
			continue
		}
		n++
		own := map[string]bool{}
		for _, f := range info.Formulas {
			own[f] = true
		}
		for _, d := range info.EffectDefs {
			for _, key := range []string{"formula", "value_formula"} {
				expr, _ := d.Params[key].(string)
				if expr != "" && !own[expr] {
					t.Errorf("fabao 技 %s defs 公式 %q 不在自身 per-level 表 %v（管道回退了 base 一口价？）",
						sid, expr, info.Formulas)
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("未找到带 effect_defs 的 fabao 条目——数据挂载丢失")
	}
}

// TestFabaoShentongDebuff 数据守卫（#66）：1810101 神通降魔 desc「降低其速度300」
// —— defs 必须含 debuff 段（iSpeed 300），防 catalog 漏段回归。
func TestFabaoShentongDebuff(t *testing.T) {
	data, err := LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	info := data.ByID["1810101"]
	if info == nil {
		t.Fatal("by_id 缺 1810101")
	}
	for _, d := range info.EffectDefs {
		if d.Type != "debuff" {
			continue
		}
		if attr, _ := d.Params["attr"].(string); attr != "iSpeed" {
			t.Fatalf("1810101 debuff attr=%v，want iSpeed", attr)
		}
		if v, _ := d.Params["value"].(float64); v != 300 {
			t.Fatalf("1810101 debuff value=%v，want 300", v)
		}
		return
	}
	t.Fatal("1810101 defs 缺 debuff 降速段（#66 回归）")
}

// TestFabaoSkillIDsTypeRange 数据守卫（#73）：fabaoSkillIDs 覆盖 info_fabao_config
// 全部 TypeID（实测 101..110）——旧范围 101..109 漏 110 招妖幡（skill1..4=
// 1811001..1811004 万妖降服，战斗技能表永不返回 → 技能失效）。
func TestFabaoSkillIDsTypeRange(t *testing.T) {
	for _, tc := range []struct {
		typeID uint32
		want   []uint32
	}{
		{101, []uint32{1810101, 1810102, 1810103, 1810104}},
		{104, []uint32{1810401, 1810402, 1810403, 1810404}},
		{110, []uint32{1811001, 1811002, 1811003, 1811004}},
		{111, nil},
		{100, nil},
	} {
		got := fabaoSkillIDs(tc.typeID)
		if len(got) != len(tc.want) {
			t.Fatalf("fabaoSkillIDs(%d) = %v，want %v", tc.typeID, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("fabaoSkillIDs(%d)[%d] = %d，want %d", tc.typeID, i, got[i], tc.want[i])
			}
		}
	}
	// 110 招妖幡技能在 skills_data.json 有结构化声明（万妖降服 buff）
	data, err := LoadSkillData()
	if err != nil {
		t.Fatalf("技能表加载失败: %v", err)
	}
	if defs := data.EffectDefsOf("1811001"); len(defs) == 0 {
		t.Fatal("1811001 缺 effect_defs——110 号法宝技能无法执行")
	}
}
