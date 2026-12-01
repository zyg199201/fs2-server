package fs2server

import "testing"

// 老档零值 Normalize：默认灵兽 + 默认法宝，并给出战位一个有效实例。
func TestNormalizeOldStateDefaults(t *testing.T) {
	st := &PlayerState{}
	st.Normalize()

	if len(st.Summons) != 1 {
		t.Fatalf("默认灵兽数量=%d want=1", len(st.Summons))
	}
	got := st.Summons[0]
	if got.SummonID != 1 || got.TypeID != defaultSummonTypeID {
		t.Errorf("默认灵兽 id/typeid=(%d,%d) want=(1,%d)", got.SummonID, got.TypeID, defaultSummonTypeID)
	}
	if !hasSummon(st.Summons, st.FightSummonID) || st.FightSummonID == 0 {
		t.Errorf("FightSummonID=%d 未指向有效灵兽", st.FightSummonID)
	}
	if len(st.FabaoList) != 1 {
		t.Fatalf("默认法宝数量=%d want=1", len(st.FabaoList))
	}
	fa := st.FabaoList[0]
	if fa.FabaoID != 1 || fa.TypeID != defaultFabaoTypeID {
		t.Errorf("默认法宝 id/typeid=(%d,%d) want=(1,%d)", fa.FabaoID, fa.TypeID, defaultFabaoTypeID)
	}
	if !hasFabao(st.FabaoList, st.FightFabaoID) || st.FightFabaoID == 0 {
		t.Errorf("FightFabaoID=%d 未指向有效法宝", st.FightFabaoID)
	}

	// Normalize 在登录/建号/任务里会被重复调用，默认数据不能重复生成。
	st.Normalize()
	if len(st.Summons) != 1 || len(st.FabaoList) != 1 {
		t.Errorf("重复 Normalize 后实例数异常: summons=%d fabaos=%d", len(st.Summons), len(st.FabaoList))
	}
}

// 边界坐标 (0,0) 且 SceneID 非 0 时不能被坐标兜底逻辑重置。
func TestNormalizeKeepsBoundaryPosition(t *testing.T) {
	st := &PlayerState{SceneID: 1001, PosX: 0, PosY: 0}
	st.Normalize()
	if st.SceneID != 1001 || st.PosX != 0 || st.PosY != 0 {
		t.Fatalf("边界坐标被重置: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}

	// SceneID==0 仍然是"旧档缺字段"，整组兜底行为保持不变。
	old := &PlayerState{}
	old.Normalize()
	if old.SceneID != 1001 || old.PosX != 100 || old.PosY != 100 {
		t.Fatalf("旧档坐标兜底失败: scene=%d pos=(%d,%d)", old.SceneID, old.PosX, old.PosY)
	}
}

// 旧档 Pets 只读迁移：parsePets 的 typeid 变成 SummonInstance，id 从 1 递增。
func TestNormalizeMigratesPets(t *testing.T) {
	st := &PlayerState{
		Pets: []map[string]interface{}{
			{"typeid": float64(11011)}, // parsePets 的 JSON 数字形状
			{"typeid": 11012},          // 手工构造 map 的整型形状
		},
	}
	st.Normalize()

	if len(st.Summons) != 2 {
		t.Fatalf("Pets 迁移后灵兽数=%d want=2", len(st.Summons))
	}
	for i, want := range []uint32{11011, 11012} {
		if got := st.Summons[i].TypeID; got != want {
			t.Errorf("Summons[%d].TypeID=%d want=%d", i, got, want)
		}
		if got := st.Summons[i].SummonID; got != uint32(i+1) {
			t.Errorf("Summons[%d].SummonID=%d want=%d", i, got, i+1)
		}
	}
	if st.FightSummonID != 1 {
		t.Errorf("迁移后默认出战灵兽=%d want=1", st.FightSummonID)
	}
	// Pets 是只读兼容层，迁移不得改动它。
	if len(st.Pets) != 2 {
		t.Errorf("Pets 被改动: %v", st.Pets)
	}
}

// 出战 id 指向不存在的实例时清零；已存在的实例和玩家主动取消出战保持原样。
func TestNormalizeClearsDanglingFightIDs(t *testing.T) {
	st := &PlayerState{
		Summons:       []SummonInstance{{SummonID: 7, TypeID: 11011}},
		FabaoList:     []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}},
		FightSummonID: 99,
		FightFabaoID:  98,
	}
	st.Normalize()
	if st.FightSummonID != 0 || st.FightFabaoID != 0 {
		t.Errorf("悬空出战 id 未清零: summon=%d fabao=%d", st.FightSummonID, st.FightFabaoID)
	}
	if len(st.Summons) != 1 || len(st.FabaoList) != 1 {
		t.Fatalf("已有实例被覆盖: summons=%d fabaos=%d", len(st.Summons), len(st.FabaoList))
	}

	valid := &PlayerState{
		Summons:       []SummonInstance{{SummonID: 7, TypeID: 11011}},
		FabaoList:     []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}},
		FightSummonID: 7,
		FightFabaoID:  8,
	}
	valid.Normalize()
	if valid.FightSummonID != 7 || valid.FightFabaoID != 8 {
		t.Errorf("有效出战 id 被改动: summon=%d fabao=%d", valid.FightSummonID, valid.FightFabaoID)
	}

	cancelled := &PlayerState{
		Summons:   []SummonInstance{{SummonID: 7, TypeID: 11011}},
		FabaoList: []FabaoInstance{{FabaoID: 8, TypeID: defaultFabaoTypeID}},
	}
	cancelled.Normalize()
	if cancelled.FightSummonID != 0 || cancelled.FightFabaoID != 0 {
		t.Errorf("主动取消出战被重置: summon=%d fabao=%d", cancelled.FightSummonID, cancelled.FightFabaoID)
	}
}
