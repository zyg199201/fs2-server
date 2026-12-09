package test

import (
	"encoding/binary"
	"testing"
	"time"

	"fs2server"
)

// TestJoinSceneEnterBroadcast 是 S0-8 单向可见 bug 的直接回归守卫：
// 两个 actor 经 **World.JoinScene**（生产登录路径，不是手工 RegisterScene）
// 进入同一场景后，先入者的 Out 必须收到后入者的 290/17/82 三帧。
//
// 该用例专门覆盖"懒创建场景后 Scene.World 必须指向 World，否则广播静默丢弃"
// 这一类回归（曾导致先登录者看不到后登录者）。
func TestJoinSceneEnterBroadcast(t *testing.T) {
	w := fs2server.NewWorld()
	a := actorOf(1, "a")
	b := actorOf(2, "b")
	w.Register(a)
	w.Register(b)

	w.JoinScene(1001, a, 100, 100)
	w.JoinScene(1001, b, 105, 105) // b 进场应向 a 广播

	want := []uint32{290, 17, 82}
	for i, pid := range want {
		select {
		case f := <-a.Out:
			if len(f) < 4 {
				t.Fatalf("第 %d 帧长度 %d < 4", i, len(f))
			}
			if got := binary.LittleEndian.Uint32(f[:4]); got != pid {
				t.Fatalf("第 %d 帧 pid=%d，期望 %d", i, got, pid)
			}
		case <-time.After(time.Second):
			t.Fatalf("超时：先入者 a 未收到第 %d 帧(pid=%d)。"+
				"懒创建场景时 Scene.World 未指向 World 会导致广播全部丢弃", i, pid)
		}
	}

	// 反向：后入者 b 不应收到自己进场的广播（excludeUID 语义）。
	select {
	case f := <-b.Out:
		t.Fatalf("b 不应收到自己进场的帧，实收 pid=%d", binary.LittleEndian.Uint32(f[:4]))
	default:
	}
}

// TestJoinSceneSceneHasWorld 直接钉住懒创建场景的 World 回填：
// JoinScene 创建的 Scene 必须能通过 SceneOfID 取到且 World != nil。
func TestJoinSceneSceneHasWorld(t *testing.T) {
	w := fs2server.NewWorld()
	a := actorOf(1, "a")
	w.Register(a)
	w.JoinScene(2002, a, 10, 10)
	sc := w.SceneOfID(2002)
	if sc == nil {
		t.Fatal("JoinScene 未创建/注册场景")
	}
	if sc.World != w {
		t.Fatal("懒创建场景的 World 未指向 World（广播会被 sendToActor 丢弃）")
	}
}
