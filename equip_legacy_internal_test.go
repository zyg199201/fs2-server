package fs2server

import (
	equipcfg "fs2server/internal/equip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"testing"
)

func TestLegacyEquipConfigAndJingjie(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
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
	// 橙装（O，grow=4）本轮起可强化：上限 min(min(境界,3)+3, 5)。
	if got := LegacyMaxStrengthen(4, 5); got != 5 {
		t.Fatalf("O 品质强化上限=%d want 5", got)
	}
	if got := LegacyMaxStrengthen(4, 1); got != 4 {
		t.Fatalf("O 品质低境界上限=%d want 4", got)
	}
	expO, okO := LegacyStrengthenExpendByKey("O", 5, 1, 5)
	if !okO || expO.Rate != 40 || expO.Lan <= 0 {
		t.Fatalf("O_5_1_5 强化消耗缺失: %+v ok=%v", expO, okO)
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
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	box, ok := LegacyBoxConfigByKey("DH00101")
	if !ok {
		t.Fatal("DH00101 宝盒配置缺失")
	}
	if box.Grow != 1 || box.PlaceIndex != 1 || box.Quality != "GE" {
		t.Fatalf("DH00101 解析错误: %+v", box)
	}
	st := &PlayerState{
		School:   1,
		Level:    1,
		BagState: BagState{Items: map[string]uint32{}},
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

// TestLegacyBoxSetCandidates 套装兑换宝盒（DT）按「品质+套装」精确命中；
// 该部位没有套装装备时回退同品质非套装（E），保证每个宝盒都能开出东西。
func TestLegacyBoxSetCandidates(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	st := &PlayerState{School: 1, Level: 1, BagState: BagState{Items: map[string]uint32{}}}
	cases := []struct {
		key  string
		pref string
	}{
		{"DT00102", "BE"}, // 精良套装武器：无 BT 武器 → 回退 BE
		{"DT00202", "BT"}, // 精良套装帽子：有 BT → 精确命中
		{"DT00103", "PE"}, // 珍稀套装武器：无 PT 武器 → 回退 PE
		{"DT00503", "PT"}, // 珍稀套装衣服：有 PT → 精确命中
	}
	for _, c := range cases {
		box, ok := LegacyBoxConfigByKey(c.key)
		if !ok {
			t.Fatalf("%s 宝盒配置缺失", c.key)
		}
		list := LegacyBoxCandidates(st, box)
		if len(list) == 0 {
			t.Fatalf("%s 没有候选装备", c.key)
		}
		for _, key := range list {
			if len(key) < 2 || key[:2] != c.pref {
				t.Fatalf("%s 候选 %s 不是 %s*", c.key, key, c.pref)
			}
		}
	}
}

// TestAllLegacyBoxesAlwaysHaveCandidates 穷举每个旧宝盒（DH+DT）× 6 个门派 × 10 个等级，
// 候选装备都不能为空——空候选会让 608 界面点了没反应 / 白扣钱。
// 同时校验候选的部位与宝盒 iLocate 一致，避免「开错部位」。
// 只测 1..6 门派：info_school 只有 6 个门派，s7 表是「通用」套装（73101 蛮荒篇等），不对应可玩门派。
func TestAllLegacyBoxesAlwaysHaveCandidates(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	keys := LegacyBoxKeys()
	if len(keys) == 0 {
		t.Fatal("未扫到任何 DH/DT 宝盒")
	}
	// 5 个等级各代表一个境界段（1-20 / 21-40 / 41-60 / 61-90 / 91+），
	// 候选只随境界档变化，没必要跑满 10 档。
	levels := []uint32{1, 21, 41, 61, 91}
	empty, wrongPlace := []string{}, []string{}
	for _, key := range keys {
		box, ok := LegacyBoxConfigByKey(key)
		if !ok {
			t.Fatalf("%s 宝盒配置缺失", key)
		}
		for school := int32(1); school <= 6; school++ {
			for _, lv := range levels {
				st := &PlayerState{School: school, Level: lv, BagState: BagState{Items: map[string]uint32{}}}
				list := LegacyBoxCandidates(st, box)
				if len(list) == 0 {
					empty = append(empty, key+"@s"+strconv.Itoa(int(school))+"L"+strconv.Itoa(int(lv)))
					continue
				}
				for _, ek := range list {
					cfg, ok := LegacyEquipConfigByKey(ek)
					if !ok || cfg.PlaceIndex != box.PlaceIndex {
						wrongPlace = append(wrongPlace, key+"→"+ek)
					}
				}
			}
		}
	}
	if len(empty) > 0 {
		t.Errorf("%d 组「宝盒×门派×等级」开不出任何装备（前 10）：%v", len(empty), empty[:min(10, len(empty))])
	}
	if len(wrongPlace) > 0 {
		t.Errorf("%d 个候选部位与宝盒不符（前 10）：%v", len(wrongPlace), wrongPlace[:min(10, len(wrongPlace))])
	}
}

// TestPooledSetBoxesAreRealSetBoxes 守住「发放池里的套装宝盒必须真能开出套装件」：
// 套装（T）只覆盖服装组，武器/披风/面甲/挂件/项链/戒指/护腕 这些部位没有套装件，
// 若把这类 DT 宝盒放进兑换票/跑商/挂像/祈福商店，玩家就会花套装价买到普通货。
func TestPooledSetBoxesAreRealSetBoxes(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	files := []string{
		"internal/assets/embed/info/info_guaxiang_reward.lua.dec",
		"internal/assets/embed/info/info_item_exchange_ticket.lua.dec",
		"internal/assets/embed/info/info_paoshang_reward_item_filter.lua.dec",
		"internal/assets/embed/info/info_qifu_shop.lua.dec",
	}
	keyRe := regexp.MustCompile(`DT\d{5}`)
	pooled := map[string]string{} // key -> 首个引用它的文件
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 %s: %v", f, err)
		}
		for _, k := range keyRe.FindAllString(string(raw), -1) {
			if _, seen := pooled[k]; !seen {
				pooled[k] = f
			}
		}
	}
	if len(pooled) == 0 {
		t.Fatal("四个发放池里没扫到任何 DT 宝盒，正则可能失效")
	}
	keys := make([]string, 0, len(pooled))
	for k := range pooled {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fallback := []string{}
	for _, key := range keys {
		box, ok := LegacyBoxConfigByKey(key)
		if !ok {
			t.Errorf("%s（%s）不是有效宝盒配置", key, pooled[key])
			continue
		}
		// 玩家可能处于任意境界，取三个代表档位；只要有一档靠回退才出得货就算违规。
		for _, lv := range []uint32{21, 61, 91} {
			st := &PlayerState{School: 1, Level: lv, BagState: BagState{Items: map[string]uint32{}}}
			list := LegacyBoxCandidates(st, box)
			if len(list) == 0 {
				fallback = append(fallback, key+"@L"+strconv.Itoa(int(lv))+" 空")
				continue
			}
			if LegacyBoxFallback(box, list[0]) {
				fallback = append(fallback, key+"@L"+strconv.Itoa(int(lv))+"→"+list[0])
			}
		}
	}
	if len(fallback) > 0 {
		t.Errorf("%d 处发放池套装宝盒只能回退普通装备（前 10）：%v", len(fallback), fallback[:min(10, len(fallback))])
	}
}

func TestLegacyStrengthenMaterialByPrior(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	// GE11101 的 lan/lv 五行优先级都以 jin 最低，应落到 QC01201 / QC01101。
	if got, ok := LegacyStrengthenMaterial(1, 1, "GE11101", "lan"); !ok || got != "QC01201" {
		t.Fatalf("lan 材料=%q ok=%v want QC01201", got, ok)
	}
	if got, ok := LegacyStrengthenMaterial(1, 1, "GE11101", "lv"); !ok || got != "QC01101" {
		t.Fatalf("lv 材料=%q ok=%v want QC01101", got, ok)
	}
	// 客户端强化材料槽按 EQUIP_STUFF_LIST[境界] 固定取材料，门派/装备 key 不参与选择；
	// 因此未知门派/未知装备不应导致猜材料，但同一品质/境界仍返回固定 jin 材料。
	for _, school := range []int32{1, 99} {
		if got, ok := LegacyStrengthenMaterial(school, 1, "NO_SUCH", "lan"); !ok || got != "QC01201" {
			t.Fatalf("school=%d 固定材料=%q ok=%v want QC01201", school, got, ok)
		}
	}
	// 非法品质/非法境界必须返回失败。
	if _, ok := LegacyStrengthenMaterial(1, 1, "GE11101", "bogus"); ok {
		t.Fatal("未知品质不应返回材料")
	}
	if _, ok := LegacyStrengthenMaterial(1, 0, "GE11101", "lan"); ok {
		t.Fatal("境界 0 不应返回材料")
	}
	if _, ok := LegacyStrengthenMaterial(1, 99, "GE11101", "lan"); ok {
		t.Fatal("越界境界不应返回材料")
	}
}
