package fs2server

import "testing"

func TestLegacyEquipConfigAndJingjie(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	cfg, ok := LegacyEquipConfigByKey("GE11101")
	if !ok {
		t.Fatal("GE11101 配置缺失")
	}
	if cfg.PlaceIndex != 1 || cfg.LevelLimit != 1 || cfg.EquipSetID != 11101 {
		t.Fatalf("GE11101 解析错误: %+v", cfg)
	}
	cases := []struct {
		level int32
		want  int32
	}{{1, 1}, {20, 1}, {21, 2}, {60, 3}, {61, 4}, {90, 4}, {91, 5}}
	for _, c := range cases {
		if got := LegacyJingjieByLevel(c.level); got != c.want {
			t.Fatalf("境界 level=%d got=%d want=%d", c.level, got, c.want)
		}
	}
	if got := LegacyGrowByQuality("P"); got != 3 {
		t.Fatalf("P 品质档=%d want 3", got)
	}
	if got := LegacyMaxStrengthen(2, 1); got != 2 {
		t.Fatalf("max strengthen=%d want 2", got)
	}
	if got := LegacyMaxStrengthen(4, 5); got != 0 {
		t.Fatalf("O 品质不应可强化, got=%d", got)
	}
	exp, ok := LegacyStrengthenExpendByKey("G", 1, 1, 1)
	if !ok {
		t.Fatal("G_1_1_1 强化消耗缺失")
	}
	if exp.Rate != 100 || exp.Lan != 3 {
		t.Fatalf("G_1_1_1=%+v", exp)
	}
}

func TestLegacyBoxConfigAndCandidates(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	box, ok := LegacyBoxConfigByKey("DH00101")
	if !ok {
		t.Fatal("DH00101 宝盒配置缺失")
	}
	if box.Grow != 1 || box.PlaceIndex != 1 || box.Quality != "GE" {
		t.Fatalf("DH00101 解析错误: %+v", box)
	}
	st := &PlayerState{
		School: 1,
		Level:  1,
		Items:  map[string]uint32{},
	}
	list := LegacyBoxCandidates(st, box)
	if len(list) == 0 {
		t.Fatal("DH00101 在 1 级时没有候选装备")
	}
	for _, key := range list {
		cfg, ok := LegacyEquipConfigByKey(key)
		if !ok {
			t.Fatalf("候选装备 %s 缺少配置", key)
		}
		if key[0] != 'G' || cfg.PlaceIndex != 1 {
			t.Fatalf("候选装备 %s 品质/部位不符", key)
		}
		if cfg.SchoolLimit != 0 && cfg.SchoolLimit != st.School {
			t.Fatalf("候选装备 %s 门派限制=%d", key, cfg.SchoolLimit)
		}
	}
}

func TestLegacyStrengthenMaterialByPrior(t *testing.T) {
	if err := LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	// GE11101 的 lan/lv 五行优先级都以 jin 最低，应落到 QC01201 / QC01101。
	if got, ok := LegacyStrengthenMaterial(1, 1, "GE11101", "lan"); !ok || got != "QC01201" {
		t.Fatalf("lan 材料=%q ok=%v want QC01201", got, ok)
	}
	if got, ok := LegacyStrengthenMaterial(1, 1, "GE11101", "lv"); !ok || got != "QC01101" {
		t.Fatalf("lv 材料=%q ok=%v want QC01101", got, ok)
	}
	// 不存在的门派/装备必须返回失败，避免猜材料。
	if _, ok := LegacyStrengthenMaterial(99, 1, "GE11101", "lan"); ok {
		t.Fatal("未知门派不应返回材料")
	}
	if _, ok := LegacyStrengthenMaterial(1, 1, "NO_SUCH", "lan"); ok {
		t.Fatal("未知装备不应返回材料")
	}
}
