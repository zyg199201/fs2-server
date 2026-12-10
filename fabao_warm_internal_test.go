package fs2server

// fabao_warm_internal_test.go —— 法宝温养炉（2026-12-09）。
// 覆盖：经验升级、温养开始/停止、每小时结算、灵气不足自动停止。

import (
	"testing"
	"time"
)

func newWarmTestState(t *testing.T) *PlayerState {
	t.Helper()
	st := newHomeTestState()
	st.Home.Lingqi = 100
	f := NewFabaoInstance(101)
	f.FabaoID, f.TypeID, f.Pos = 101, 101, 1
	f.Grade, f.Exp = 1, 0
	st.FabaoList = []FabaoInstance{f}
	st.Home.Buildings = append(st.Home.Buildings, HomeBuilding{ID: 1, Type: "B051", ZoneID: 1, State: 0})
	return st
}

func TestFabaoNeedExp(t *testing.T) {
	if got := FabaoNeedExp(1); got != 100 {
		t.Fatalf("1 级升级经验=%d want 100", got)
	}
	if got := FabaoNeedExp(25); got != 2500 {
		t.Fatalf("25 级升级经验=%d want 2500", got)
	}
}

func TestFabaoAddExpLevelUp(t *testing.T) {
	f := NewFabaoInstance(101)
	f.Grade, f.Exp = 1, 0
	// 1→2 需 100，2→3 需 200，3→4 需 300；共 600，加 500 停在 3 级余 200。
	FabaoAddExp(&f, 500)
	if f.Grade != 3 || f.Exp != 200 {
		t.Fatalf("加经验后 grade=%d exp=%d，want 3/200", f.Grade, f.Exp)
	}
}

func TestHomeFabaoWarmStartStop(t *testing.T) {
	st := newWarmTestState(t)
	now := time.Now().Unix()

	if msg := st.HomeStartFabaoWarm(1, 101, now); msg != "" {
		t.Fatalf("开始温养失败: %s", msg)
	}
	task := st.HomeFabaoWarmTask(1)
	if task == nil {
		t.Fatal("未生成温养任务")
	}
	if task.Kind != HomeTaskFabao || task.TargetID != 101 || task.Research != "F101" {
		t.Fatalf("温养任务字段错: %+v", task)
	}
	if task.FinishAt != now+3600 {
		t.Fatalf("温养周期 finish=%d want %d", task.FinishAt, now+3600)
	}

	// 建筑不存在
	if msg := st.HomeStartFabaoWarm(99, 101, now); msg == "" {
		t.Fatal("不存在的建筑应失败")
	}
	// 法宝不存在
	if msg := st.HomeStartFabaoWarm(1, 999, now); msg == "" {
		t.Fatal("不存在的法宝应失败")
	}

	if !st.HomeStopFabaoWarm(1) {
		t.Fatal("停止温养失败")
	}
	if st.HomeFabaoWarmTask(1) != nil {
		t.Fatal("停止后仍有温养任务")
	}
}

func TestHomeFabaoWarmSettle(t *testing.T) {
	st := newWarmTestState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartFabaoWarm(1, 101, now); msg != "" {
		t.Fatalf("开始温养失败: %s", msg)
	}
	task := st.HomeFabaoWarmTask(1)
	task.FinishAt = now - 1

	changes := st.SettleHome(now)
	if st.Home.Lingqi != 90 {
		t.Fatalf("结算后灵气=%d want 90", st.Home.Lingqi)
	}
	if len(st.FabaoList) != 1 || st.FabaoList[0].Grade != 3 || st.FabaoList[0].Exp != 200 {
		t.Fatalf("法宝经验未按 500 经验结算: %+v", st.FabaoList)
	}
	if st.HomeFabaoWarmTask(1) == nil {
		t.Fatal("结算后温养任务应续期")
	}
	found := false
	for _, c := range changes {
		if c.Kind == "fabao_exp" && c.BuildingID == 1 && c.TargetID == 101 {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 fabao_exp 变更: %+v", changes)
	}
}

func TestHomeFabaoWarmStopWhenNoLingqi(t *testing.T) {
	st := newWarmTestState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartFabaoWarm(1, 101, now); msg != "" {
		t.Fatalf("开始温养失败: %s", msg)
	}
	// 开始后灵气被其它玩法消耗到不足一小时，结算时应停止温养且不加经验。
	st.Home.Lingqi = 5
	st.HomeFabaoWarmTask(1).FinishAt = now - 1
	st.SettleHome(now)
	if st.HomeFabaoWarmTask(1) != nil {
		t.Fatal("灵气不足时应停止温养")
	}
	if st.FabaoList[0].Exp != 0 {
		t.Fatalf("灵气不足不应加经验: %d", st.FabaoList[0].Exp)
	}
}

// ---- 法宝灌注 1189（§13）红测 ----
// 口径：复用温养炉 B051-B054 的 hour_exp/hour_lingqi，一次性扣灵气 + 加经验。

func TestHomeFabaoInfuse(t *testing.T) {
	st := newWarmTestState(t) // B051: hour_exp=500, hour_lingqi=10；灵气 100
	msg := st.HomeFabaoInfuse(1, 101)
	if msg != "" {
		t.Fatalf("灌注失败: %s", msg)
	}
	if st.Home.Lingqi != 90 {
		t.Fatalf("灌注后灵气=%d want 90", st.Home.Lingqi)
	}
	if st.FabaoList[0].Grade != 3 || st.FabaoList[0].Exp != 200 {
		// 500 exp：1→2 需 100、2→3 需 200，余 200 不足 3→4 的 300。
		t.Fatalf("灌注后 grade=%d exp=%d want 3/200", st.FabaoList[0].Grade, st.FabaoList[0].Exp)
	}
	// 灌注是一次性操作，不应创建温养任务。
	if st.HomeFabaoWarmTask(1) != nil {
		t.Fatal("灌注不应创建温养任务")
	}
}

func TestHomeFabaoInfuseReject(t *testing.T) {
	cfgs := []struct {
		name      string
		prepare   func(st *PlayerState)
		building  uint32
		fabao     uint32
		wantTip   string
	}{
		{
			name:     "建筑不存在",
			building: 999, fabao: 101, wantTip: "温养炉不存在",
		},
		{
			name: "建筑不是温养炉",
			prepare: func(st *PlayerState) {
				st.Home.Buildings[0].Type = "B001"
			},
			building: 1, fabao: 101, wantTip: "该建筑不是法宝温养炉",
		},
		{
			name:     "法宝不存在",
			building: 1, fabao: 999, wantTip: "法宝不存在",
		},
		{
			name: "灵气不足",
			prepare: func(st *PlayerState) {
				st.Home.Lingqi = 5
			},
			building: 1, fabao: 101, wantTip: "灵气不足",
		},
		{
			name: "已满级",
			prepare: func(st *PlayerState) {
				st.FabaoList[0].Grade = FabaoMaxGrade()
			},
			building: 1, fabao: 101, wantTip: "法宝已达到最高等级",
		},
	}
	for _, tc := range cfgs {
		t.Run(tc.name, func(t *testing.T) {
			st := newWarmTestState(t)
			if tc.prepare != nil {
				tc.prepare(st)
			}
			beforeLingqi, beforeExp := st.Home.Lingqi, st.FabaoList[0].Exp
			if msg := st.HomeFabaoInfuse(tc.building, tc.fabao); msg != tc.wantTip {
				t.Fatalf("拒绝提示=%q want %q", msg, tc.wantTip)
			}
			// 任何拒绝路径都不得扣灵气或改经验。
			if st.Home.Lingqi != beforeLingqi || st.FabaoList[0].Exp != beforeExp {
				t.Fatalf("拒绝路径改动了状态: lingqi=%d(exp=%d) exp=%d(before=%d)",
					st.Home.Lingqi, beforeLingqi, st.FabaoList[0].Exp, beforeExp)
			}
		})
	}
}
