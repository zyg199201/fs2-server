package fs2server

import (
	"testing"
	"time"
)

// entergame_internal_test.go —— 进图全量下发的帧序守卫（M2）。

func TestEnterGameFrameOrder(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100001, UMS: "tester", Name: "测试号", Icon: 10001,
		Level: 60, JIngjie: 3, School: 1,
		HPMax: 12800, MPMax: 6400, ExpNext: 3700, Cash: 9999,
		SceneID: 1002, PosX: 483, PosY: 330,
		Skills: []uint32{1110103, 1110203},
		Attrs:  map[string]uint64{"iAttack": 307},
	}
	srv.sendEnterGame(sess, st)

	// 收齐所有帧（无超时则读通道直到空）
	got := []uint32{}
	for {
		select {
		case p := <-ch:
			got = append(got, payloadPID(p))
		case <-time.After(50 * time.Millisecond):
			goto done
		}
	}
done:
	// 期望序列（新号有技能，无宠物）：
	// 28/284/290/17/284/497/293/471/467/482/82/495/491/300/472
	want := []uint32{28, 284, 290, 17, 284, 497, 293, 471, 467, 482, 82, 495, 491, 300, 472}
	if len(got) != len(want) {
		t.Fatalf("进图帧数 %d，期望 %d；实得 %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 帧 pid=%d，期望 %d；全序列 %v", i+1, got[i], want[i], got)
		}
	}
}

func TestEnterGameNoGoto(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 1, Name: "n", Icon: 10001, SceneID: 1001, PosX: 100, PosY: 100}
	srv.sendEnterGame(sess, st)
	for i := 0; i < 15; i++ {
		select {
		case p := <-ch:
			if pid := payloadPID(p); pid == 29 {
				t.Fatal("进图不应推 goto(29)：会让角色漂移、名字消失")
			}
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}
