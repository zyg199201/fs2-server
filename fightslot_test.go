package fs2server

import "testing"

// TestFightSlotTableUnique 校验站位槽位表（S2-39）：
//   - slot0 必须与单人旧口径 {8,3,4} 完全一致（逐字节等价前提）；
//   - hero / summon order 全表不重复且 ≤10（同 force 62 站位不叠格）；
//   - fabao order 全表不重复；
//   - validateSlots 自检通过、表长与最大队伍人数一致。
func TestFightSlotTableUnique(t *testing.T) {
	if err := validateSlots(); err != nil {
		t.Fatalf("validateSlots 应通过，实得 %v", err)
	}
	if len(fightSlotTable) != TeamMaxSize {
		t.Fatalf("fightSlotTable 长度 %d，应为 TeamMaxSize=%d", len(fightSlotTable), TeamMaxSize)
	}
	if got := fightSlotTable[0]; got != [3]int32{fightSelfOrder, fightSummonOrder, fightFabaoOrder} {
		t.Fatalf("slot0=%v，必须等于单人旧口径 {%d,%d,%d}",
			got, fightSelfOrder, fightSummonOrder, fightFabaoOrder)
	}

	heroes := map[int32]bool{}
	summons := map[int32]bool{}
	fabaos := map[int32]bool{}
	for i, slot := range fightSlotTable {
		hero, summon, fabao := slot[0], slot[1], slot[2]
		if hero < 1 || hero > 10 {
			t.Errorf("slot%d hero order=%d 越界（要求 1..10）", i, hero)
		}
		if summon < 1 || summon > 10 {
			t.Errorf("slot%d summon order=%d 越界（要求 1..10）", i, summon)
		}
		if hero == summon {
			t.Errorf("slot%d hero/summon order 同为 %d", i, hero)
		}
		if fabao <= 0 {
			t.Errorf("slot%d fabao order=%d 非法", i, fabao)
		}
		if heroes[hero] {
			t.Errorf("hero order=%d 重复（slot%d）", hero, i)
		}
		if summons[summon] {
			t.Errorf("summon order=%d 重复（slot%d）", summon, i)
		}
		if fabaos[fabao] {
			t.Errorf("fabao order=%d 重复（slot%d）", fabao, i)
		}
		heroes[hero] = true
		summons[summon] = true
		fabaos[fabao] = true
	}
	for h := range heroes {
		if summons[h] {
			t.Errorf("hero order=%d 与 summon order 重叠（同 force 62 站位冲突）", h)
		}
	}
}

// TestFightSlotForIndexFallback 越界下标退回 slot0（单人等价兜底）。
func TestFightSlotForIndexFallback(t *testing.T) {
	if got := fightSlotForIndex(-1); got != fightSlotTable[0] {
		t.Fatalf("fightSlotForIndex(-1)=%v，应退回 slot0=%v", got, fightSlotTable[0])
	}
	if got := fightSlotForIndex(len(fightSlotTable)); got != fightSlotTable[0] {
		t.Fatalf("fightSlotForIndex(%d)=%v，应退回 slot0=%v", len(fightSlotTable), got, fightSlotTable[0])
	}
}
