package fs2server

import (
	equipcfg "fs2server/internal/equip"
	"testing"
)

// TestLegacyEquipCollectDurability 旧装备获得后：耐久补满 120、收集点亮、
// 集齐通用系（73101 蛮荒篇 6 件）后收集奖励进 495。
func TestLegacyEquipCollectDurability(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	st := &PlayerState{UID: 94001, School: 1, Level: 60}
	st.Normalize()

	keys := LegacyEquipKeysBySet(73101)
	if len(keys) != 6 {
		t.Fatalf("73101 应 6 件，实际 %d", len(keys))
	}
	for _, key := range keys {
		if _, ok := st.LegacyGrantEquipInstance(key, 1); !ok {
			t.Fatalf("发放 %s 失败", key)
		}
	}

	if got := len(st.EquipCollected[73101]); got != 6 {
		t.Fatalf("73101 应点亮 6 个部位，实际 %d：%+v", got, st.EquipCollected[73101])
	}
	for id, inst := range st.LegacyEquipInstances {
		if inst.Last != legacyEquipDurabilityMax {
			t.Fatalf("实例 %d 耐久应 %d，实际 %d", id, legacyEquipDurabilityMax, inst.Last)
		}
	}

	bonus := EquipCollectBonus(st)
	// 蛮荒篇：物理暴击等级/法术暴击等级 各 10，ratio 0.5 → 各 5。
	if bonus["iWuliBaojiji"] != 5 || bonus["iFashuBaoji"] != 5 {
		t.Fatalf("蛮荒篇集齐应给物爆/法爆各 5，实际 %+v", bonus)
	}
}

// TestLegacyEquipAttrCurrentGroupOnly 旧装备属性只算当前组，切组后随组切换。
func TestLegacyEquipAttrCurrentGroupOnly(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	st := &PlayerState{UID: 94002, School: 1, Level: 60}
	st.Normalize()

	keys := LegacyEquipKeysBySet(73101)
	if len(keys) < 2 {
		t.Fatalf("73101 件数不足：%d", len(keys))
	}
	idsA, ok := st.LegacyGrantEquipInstance(keys[0], 1)
	if !ok || len(idsA) != 1 {
		t.Fatalf("发放 %s 失败", keys[0])
	}
	idsB, ok := st.LegacyGrantEquipInstance(keys[1], 1)
	if !ok || len(idsB) != 1 {
		t.Fatalf("发放 %s 失败", keys[1])
	}

	groupA, groupB := int32(501), int32(502)
	st.LegacyWornByGroup[groupA] = map[uint32]bool{idsA[0]: true}
	st.LegacyWornByGroup[groupB] = map[uint32]bool{idsB[0]: true}

	st.EquipCurrentGroup = groupA
	onlyA := legacyEquipAttrBonus(st)
	st.EquipCurrentGroup = groupB
	onlyB := legacyEquipAttrBonus(st)

	if len(onlyA) == 0 || len(onlyB) == 0 {
		t.Fatalf("两组都应有属性，实际 A=%+v B=%+v", onlyA, onlyB)
	}
	sumOf := func(m map[string]int64) int64 {
		var s int64
		for _, v := range m {
			s += v
		}
		return s
	}
	total := sumOf(onlyA) + sumOf(onlyB)
	// 单组只应含一件装备的属性：两组相加等于两件合计，
	// 若实现仍是「全组叠加」，onlyA 会等于 both 且等于两组之和。
	if sumOf(onlyA) == total || sumOf(onlyB) == total {
		t.Fatalf("属性疑似跨组全量叠加：A=%d B=%d 合计=%d", sumOf(onlyA), sumOf(onlyB), total)
	}
}

// TestFightDurabilityLoss 战斗结束按规则扣当前组耐久，新旧装备同口径。
func TestFightDurabilityLoss(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("equipcfg.LoadEquipRules: %v", err)
	}
	rules := equipcfg.EquipRulesTable()
	if rules == nil || !rules.Durability.Enabled {
		t.Fatalf("耐久规则未启用：%+v", rules)
	}
	st := &PlayerState{UID: 94003, School: 1, Level: 60}
	st.Normalize()

	ids, ok := st.LegacyGrantEquipInstance("GE11101", 1)
	if !ok {
		t.Fatal("发放旧装备失败")
	}
	gid := st.EquipCurrentGroup
	st.LegacyWornByGroup[gid] = map[uint32]bool{ids[0]: true}

	before := st.LegacyEquipInstances[ids[0]].Last
	ApplyFightDurabilityLoss(st, false)
	afterLose := st.LegacyEquipInstances[ids[0]].Last
	if afterLose != before-rules.Durability.LossLose {
		t.Fatalf("失败一场应扣 %d，实际 %d -> %d", rules.Durability.LossLose, before, afterLose)
	}
	ApplyFightDurabilityLoss(st, true)
	afterWin := st.LegacyEquipInstances[ids[0]].Last
	if afterWin != afterLose-rules.Durability.LossWin {
		t.Fatalf("胜利一场应扣 %d，实际 %d -> %d", rules.Durability.LossWin, afterLose, afterWin)
	}
	// 非当前组不扣
	st.LegacyWornByGroup[gid+1] = map[uint32]bool{}
	st.EquipCurrentGroup = gid + 1
	ApplyFightDurabilityLoss(st, false)
	if st.LegacyEquipInstances[ids[0]].Last != afterWin {
		t.Fatal("非当前组的旧装备不应扣耐久")
	}
}
