package fs2server

import "testing"

func TestFixStaleShajieScene_StaleSaveGoesHome(t *testing.T) {
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	st := &PlayerState{UID: 100003, Name: "缪英纵", SceneState: SceneState{SceneID: 2202, PosX: 101, PosY: 78}}
	saved := 0
	if !FixStaleShajieScene(st, data, func(*PlayerState) error { saved++; return nil }) {
		t.Fatal("午门法场旧档应被送回 ExitPos")
	}
	if st.SceneID != 1002 || st.PosX != 135 || st.PosY != 252 {
		t.Fatalf("ExitPos 不符: scene=%d pos=%d,%d", st.SceneID, st.PosX, st.PosY)
	}
	if saved != 1 {
		t.Fatalf("应落盘一次，实得 %d", saved)
	}
}

func TestFixStaleShajieScene_SkipNormalAndNonCopy(t *testing.T) {
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	// 有副本身份（哪怕难度为空）交由 Restore/Post 流程处理，不能送回城。
	inCopy := &PlayerState{UID: 1, SceneState: SceneState{SceneID: 2202, PosX: 28, PosY: 159}, ShajieState: ShajieState{ShajieCopyName: "午门法场", ShajieStep: 1, ShajieDifficulty: "普通"}}
	if FixStaleShajieScene(inCopy, data, nil) {
		t.Fatal("正常副本玩家不应被 stale 修复送回城")
	}
	if inCopy.SceneID != 2202 {
		t.Fatalf("正常副本玩家坐标被改动: %d", inCopy.SceneID)
	}
	// 主城存档不动。
	home := &PlayerState{UID: 2, SceneState: SceneState{SceneID: 1002, PosX: 151, PosY: 80}}
	if FixStaleShajieScene(home, data, nil) {
		t.Fatal("非副本地图不应触发 stale 修复")
	}
	if home.SceneID != 1002 || home.PosX != 151 {
		t.Fatalf("主城存档被改动: scene=%d pos=%d,%d", home.SceneID, home.PosX, home.PosY)
	}
}

func TestFixStaleShajieScene_SaveFailureStillFixesMemory(t *testing.T) {
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本主表: %v", err)
	}
	st := &PlayerState{UID: 3, SceneState: SceneState{SceneID: 2304, PosX: 78, PosY: 251}}
	if !FixStaleShajieScene(st, data, func(*PlayerState) error { return errDummy }) {
		t.Fatal("落盘失败不应回滚内存修正")
	}
	if st.SceneID != 1002 || st.PosX != 101 || st.PosY != 252 {
		t.Fatalf("冰冻岐山 ExitPos 不符: scene=%d pos=%d,%d", st.SceneID, st.PosX, st.PosY)
	}
}

var errDummy = dummyErr{}

type dummyErr struct{}

func (dummyErr) Error() string { return "dummy save error" }
