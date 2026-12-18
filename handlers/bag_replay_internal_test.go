package handlers

// bag_replay_internal_test.go —— 登录背包回放顺序与稳定性守卫。

import (
	"encoding/binary"
	"testing"

	"fs2server"
)

func drainBagPIDs(a *fs2server.PlayerActor) []uint32 {
	pids := make([]uint32, 0, len(a.Out))
	for len(a.Out) > 0 {
		raw := <-a.Out
		if len(raw) < 4 {
			continue
		}
		pids = append(pids, binary.LittleEndian.Uint32(raw))
	}
	return pids
}

func countBagPID(pids []uint32, pid uint32) int {
	n := 0
	for _, id := range pids {
		if id == pid {
			n++
		}
	}
	return n
}

// TestBagReplayOrder 374 在 365 之前，365 数量与状态一致；重复回放栏位不变。
func TestBagReplayOrder(t *testing.T) {
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID: 94002,
		BagState: fs2server.BagState{
			Items:      map[string]uint32{"CL01017": 5, "CL01018": 3},
			ItemInst:   map[string]uint32{"CL01017": 10, "CL01018": 11},
			NextItemID: 11,
			GemItems:   map[uint32]string{5: "BS01010"},
			GemSlots:   map[uint32]int32{},
		},
		EquipState: fs2server.EquipState{
			EquipInstances: map[uint32]fs2server.EquipInst{
				7: {ID: 7, Type: "GEA1101", Bag: 1, Pos: 4},
			},
			EquipGroups: map[int32]map[uint32]bool{},
		},
	}
	st.NormalizeBag()

	a := &fs2server.PlayerActor{UID: st.UID, State: st, Out: make(chan []byte, 64)}
	ReplayBag(a, cfg)
	ReplayEquipInstances(a, cfg)

	pids := drainBagPIDs(a)
	if len(pids) == 0 || pids[0] != 374 {
		t.Fatalf("首包应为 374，实得 %v", pids)
	}
	// 2 个普通堆 + 1 颗宝石 + 1 件装备 = 4 条 365。
	if got := countBagPID(pids, 365); got != 4 {
		t.Fatalf("365 数量=%d want=4: %v", got, pids)
	}
	for i, pid := range pids {
		if pid == 374 && i != 0 {
			t.Fatalf("374 必须只发一次且在最前: %v", pids)
		}
	}

	// 记录栏位后重复回放：不得改动栏位，也不重复 374。
	slots := map[uint32]int32{}
	for _, stack := range st.BagStacks {
		slots[stack.InstID] = stack.Slot
	}
	gemSlot := st.GemSlots[5]
	ReplayBag(a, cfg)
	ReplayEquipInstances(a, cfg)
	pids2 := drainBagPIDs(a)
	if countBagPID(pids2, 374) != 1 {
		t.Fatalf("重复回放 374 次数=%d", countBagPID(pids2, 374))
	}
	if countBagPID(pids2, 365) != 4 {
		t.Fatalf("重复回放 365 数量=%d want=4", countBagPID(pids2, 365))
	}
	for _, stack := range st.BagStacks {
		if slots[stack.InstID] != stack.Slot {
			t.Fatalf("重复回放栏位变化: %d %d → %d", stack.InstID, slots[stack.InstID], stack.Slot)
		}
	}
	if st.GemSlots[5] != gemSlot {
		t.Fatalf("重复回放宝石栏位变化: %d → %d", gemSlot, st.GemSlots[5])
	}
}
