package fs2server

// home_summon_internal_test.go —— 灵兽训练室（2026-12-09）。
// 覆盖：开始/停止、经验与亲密度每小时结算、灵气不足自动停止。

import (
	summonpkg "fs2server/internal/summon"
	"testing"
	"time"
)

func newSummonTrainState(t *testing.T) *PlayerState {
	t.Helper()
	summonpkg.MustLoadSummonExpTable()
	st := newHomeTestState()
	st.Home.Lingqi = 100
	s := NewSummonInstance(201, 101)
	st.Summons = []SummonInstance{s}
	st.Home.Buildings = append(st.Home.Buildings, HomeBuilding{ID: 9, Type: "B071", ZoneID: 2, State: 0})
	return st
}

func TestHomeSummonTrainStartStop(t *testing.T) {
	st := newSummonTrainState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartSummonTrain(9, 201, SummonAwardExp, now); msg != "" {
		t.Fatalf("开始训练失败: %s", msg)
	}
	task := st.HomeSummonTrainTask(9)
	if task == nil || task.Kind != HomeTaskSummon || task.TargetID != 201 || task.AwardType != SummonAwardExp {
		t.Fatalf("训练任务字段错: %+v", task)
	}
	if task.FinishAt != now+3600 {
		t.Fatalf("训练周期 finish=%d want %d", task.FinishAt, now+3600)
	}
	if msg := st.HomeStartSummonTrain(9, 999, SummonAwardExp, now); msg == "" {
		t.Fatal("不存在的灵兽应失败")
	}
	if msg := st.HomeStartSummonTrain(99, 201, SummonAwardExp, now); msg == "" {
		t.Fatal("不存在的建筑应失败")
	}
	if !st.HomeStopSummonTrain(9) {
		t.Fatal("停止训练失败")
	}
	if st.HomeSummonTrainTask(9) != nil {
		t.Fatal("停止后仍有训练任务")
	}
}

func TestHomeSummonTrainSettleExp(t *testing.T) {
	st := newSummonTrainState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartSummonTrain(9, 201, SummonAwardExp, now); msg != "" {
		t.Fatalf("开始训练失败: %s", msg)
	}
	st.HomeSummonTrainTask(9).FinishAt = now - 1
	before := st.Summons[0]

	changes := st.SettleHome(now)
	if st.Home.Lingqi != 90 {
		t.Fatalf("结算后灵气=%d want 90", st.Home.Lingqi)
	}
	if st.Summons[0].Grade == before.Grade && st.Summons[0].Exp == before.Exp {
		t.Fatalf("灵兽经验未增加: before=%+v after=%+v", before, st.Summons[0])
	}
	if st.HomeSummonTrainTask(9) == nil {
		t.Fatal("结算后训练任务应续期")
	}
	found := false
	for _, c := range changes {
		if c.Kind == "summon_exp" && c.BuildingID == 9 && c.TargetID == 201 {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少 summon_exp 变更: %+v", changes)
	}
}

func TestHomeSummonTrainSettleQinmi(t *testing.T) {
	st := newSummonTrainState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartSummonTrain(9, 201, SummonAwardQinmi, now); msg != "" {
		t.Fatalf("开始训练失败: %s", msg)
	}
	st.HomeSummonTrainTask(9).FinishAt = now - 1
	changes := st.SettleHome(now)
	if st.Summons[0].Qinmi != 5 {
		t.Fatalf("亲密度=%d want 5", st.Summons[0].Qinmi)
	}
	ok := false
	for _, c := range changes {
		if c.Kind == "summon_qinmi" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("缺少 summon_qinmi 变更: %+v", changes)
	}
}

func TestHomeSummonTrainStopWhenNoLingqi(t *testing.T) {
	st := newSummonTrainState(t)
	now := time.Now().Unix()
	if msg := st.HomeStartSummonTrain(9, 201, SummonAwardExp, now); msg != "" {
		t.Fatalf("开始训练失败: %s", msg)
	}
	st.Home.Lingqi = 5
	st.HomeSummonTrainTask(9).FinishAt = now - 1
	st.SettleHome(now)
	if st.HomeSummonTrainTask(9) != nil {
		t.Fatal("灵气不足时应停止训练")
	}
}
