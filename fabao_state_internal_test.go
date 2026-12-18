package fs2server

import (
	fabaocfg "fs2server/internal/fabao"
	"testing"
)

// fabao_state_internal_test.go —— 法宝改档迁移守卫。

// 100008 型残缺默认件：只有 1 件未初始化法宝（id=1、无名称/境界/法阵槽）。
func TestRepairFabaoStateDefaultInstance(t *testing.T) {
	st := &PlayerState{UID: 100008, JIngjie: 3}
	st.FabaoList = []FabaoInstance{{
		FabaoID: 1,
		TypeID:  defaultFabaoTypeID,
		Pos:     0,
		Jingjie: 1, // NewFabaoInstance 的占位境界，不是真实境界
	}}

	if !RepairFabaoState(st) {
		t.Fatal("残缺默认件应产生变更")
	}
	if len(st.FabaoList) != 1 {
		t.Fatalf("只修这一件，数量=%d want=1", len(st.FabaoList))
	}
	f := st.FabaoList[0]
	if f.FabaoID != f.TypeID {
		t.Fatalf("FabaoID=%d want TypeID=%d", f.FabaoID, f.TypeID)
	}
	if f.Pos != 1 {
		t.Fatalf("Pos=%d want=1", f.Pos)
	}
	if cfg, ok := fabaocfg.FabaoConfigByTypeID(f.TypeID); !ok || f.Name != cfg.Name || f.Name == "" {
		t.Fatalf("Name=%q 未按配置补齐", f.Name)
	}
	if f.Jingjie != 3 {
		t.Fatalf("Jingjie=%d want=3", f.Jingjie)
	}
	if len(f.Fazhen) != 3 {
		t.Fatalf("法阵槽数=%d want=3", len(f.Fazhen))
	}
	for i, slot := range f.Fazhen {
		if slot.Index != int32(i+1) || slot.Props == nil {
			t.Fatalf("槽 %d 异常：%+v", i, slot)
		}
	}

	// 幂等：再次执行无变更。
	if RepairFabaoState(st) {
		t.Fatal("重复执行不应再变更")
	}
}

// 同 TypeID 去重 + 旧 id 重映射 + Pos 重排。
func TestRepairFabaoStateDedupAndRemap(t *testing.T) {
	st := &PlayerState{UID: 9001, JIngjie: 2}
	st.FabaoList = []FabaoInstance{
		{FabaoID: 1, TypeID: 101, Pos: 1},
		{FabaoID: 2, TypeID: 101, Pos: 2}, // 重复 TypeID，丢弃
		{FabaoID: 3, TypeID: 102, Pos: 3},
	}
	st.FightFabaoID = 3

	if !RepairFabaoState(st) {
		t.Fatal("去重/迁移应产生变更")
	}
	if len(st.FabaoList) != 2 {
		t.Fatalf("去重后数量=%d want=2", len(st.FabaoList))
	}
	for i, f := range st.FabaoList {
		if f.FabaoID != f.TypeID {
			t.Fatalf("第 %d 件 id=%d want=%d", i, f.FabaoID, f.TypeID)
		}
		if f.Pos != int32(i+1) {
			t.Fatalf("第 %d 件 Pos=%d want=%d", i, f.Pos, i+1)
		}
		if f.Jingjie != 2 {
			t.Fatalf("第 %d 件 Jingjie=%d want=2", i, f.Jingjie)
		}
	}
	if st.FightFabaoID != 102 {
		t.Fatalf("FightFabaoID=%d want=102（旧 id=3 映射）", st.FightFabaoID)
	}
	if RepairFabaoState(st) {
		t.Fatal("重复执行不应再变更")
	}
}

// 出战 id 指向已删除的重复项：回落到第一件。
func TestRepairFabaoStateFightFallback(t *testing.T) {
	st := &PlayerState{UID: 9002, JIngjie: 1}
	st.FabaoList = []FabaoInstance{
		{FabaoID: 1, TypeID: 101, Pos: 1},
		{FabaoID: 2, TypeID: 101, Pos: 2},
	}
	st.FightFabaoID = 2 // 指向被去重掉的第二件

	RepairFabaoState(st)
	if st.FightFabaoID != 101 {
		t.Fatalf("FightFabaoID=%d want=101（回落第一件）", st.FightFabaoID)
	}
}

// 玩家主动取消出战（0）不应被改成第一件。
func TestRepairFabaoStateKeepNoFight(t *testing.T) {
	st := &PlayerState{UID: 9003, JIngjie: 1}
	st.FabaoList = []FabaoInstance{{FabaoID: 1, TypeID: 101, Pos: 1}}
	st.FightFabaoID = 0

	RepairFabaoState(st)
	if st.FightFabaoID != 0 {
		t.Fatalf("FightFabaoID=%d want=0（尊重取消出战）", st.FightFabaoID)
	}
}

// 空列表与 TypeID==0 的无效项。
func TestRepairFabaoStateEmptyAndInvalid(t *testing.T) {
	st := &PlayerState{UID: 9004, JIngjie: 1, FabaoState: FabaoState{FightFabaoID: 7}}
	st.FabaoList = []FabaoInstance{{FabaoID: 9, TypeID: 0}, {FabaoID: 1, TypeID: 101}}
	if !RepairFabaoState(st) {
		t.Fatal("应产生变更")
	}
	if len(st.FabaoList) != 1 || st.FabaoList[0].FabaoID != 101 {
		t.Fatalf("无效项未剔除：%+v", st.FabaoList)
	}
	// 出战 id=7 映射不到，回落到第一件。
	if st.FightFabaoID != 101 {
		t.Fatalf("FightFabaoID=%d want=101", st.FightFabaoID)
	}

	st.FabaoList = nil
	st.FightFabaoID = 101
	if !RepairFabaoState(st) || st.FightFabaoID != 0 {
		t.Fatalf("空列表应清空出战 id：%d", st.FightFabaoID)
	}
}
