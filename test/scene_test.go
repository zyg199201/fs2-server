package test

import (
	"testing"

	"fs2server"
)

func TestSceneEnterBroadcast(t *testing.T) {
	w := fs2server.NewWorld()
	sc := &fs2server.Scene{ID: 1001, Members: map[uint32]*fs2server.SceneMember{}, World: w}

	a1 := &fs2server.PlayerActor{
		UID: 100001, State: &fs2server.PlayerState{UID: 100001, Name: "a"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10),
	}
	a2 := &fs2server.PlayerActor{
		UID: 100002, State: &fs2server.PlayerState{UID: 100002, Name: "b"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10),
	}
	w.Register(a1)
	w.Register(a2)

	sc.Enter(a1, 100, 100)
	sc.Enter(a2, 105, 105)

	if len(sc.Members) != 2 {
		t.Fatalf("members=%d want=2", len(sc.Members))
	}
	sc.OnMove(100001, 110, 100)
	// 视野过滤：200 米内
	// ... 具体断言依赖 broadcast 实现，此处仅冒烟
}

func TestSceneLeaveBroadcast(t *testing.T) {
	w := fs2server.NewWorld()
	sc := &fs2server.Scene{ID: 1001, Members: map[uint32]*fs2server.SceneMember{}, World: w}
	a1 := &fs2server.PlayerActor{
		UID: 100001, State: &fs2server.PlayerState{UID: 100001, Name: "a"},
		In: make(chan fs2server.Msg, 10), Out: make(chan []byte, 10),
	}
	w.Register(a1)
	sc.Enter(a1, 100, 100)
	sc.Leave(100001)
	if len(sc.Members) != 0 {
		t.Fatalf("after leave members=%d", len(sc.Members))
	}
}

// TestSceneVisionFilter 直接单测视野过滤公式本身（与 broadcast 占位解耦）：
// 200 米内可见、恰 200 米（含边界）可见、201 米不可见、nil 成员不可见。
// 该测试是本任务的重点之一——P1 验收门槛就压在"200 米内推送"这条公式上，
// 占位实现不封包，但公式必须现在就有断言覆盖，否则 Task 14 接 handler 时无法回归。
func TestSceneVisionFilter(t *testing.T) {
	near := &fs2server.SceneMember{UID: 1, Name: "near", X: 0, Y: 0}
	edge := &fs2server.SceneMember{UID: 2, Name: "edge", X: 200, Y: 0}
	far := &fs2server.SceneMember{UID: 3, Name: "far", X: 201, Y: 0}

	if !fs2server.VisibleIn(near, 0, 0) {
		t.Fatal("near should be visible")
	}
	if !fs2server.VisibleIn(edge, 0, 0) {
		t.Fatal("edge (exactly 200) should be visible")
	}
	if fs2server.VisibleIn(far, 0, 0) {
		t.Fatal("far should not be visible")
	}
	if fs2server.VisibleIn(nil, 0, 0) {
		t.Fatal("nil member should not be visible")
	}
}
