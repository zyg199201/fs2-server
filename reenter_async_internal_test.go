package fs2server

import (
	"sync/atomic"
	"testing"
	"time"
)

// reenter_async_internal_test.go —— 切场景的"自投递"路径。
//
// 背景（真机 2026-12-13）：杀劫退本与 356 归队都在 handler 里发起传送，而 handler
// 就运行在目标玩家自己的 actor goroutine 内。同步版 ReenterSceneForWithAfterTimeout
// 是「向 sess.actor.In <- msg」带 2s 超时的阻塞投递——自己给自己投递永远投不进去，
// 必然超时，只下发一个 28 兜底，**服务端 State/场景没跟着走**。于是退本后队伍
// 面板停在旧队长/暂离，356 归队则每次都被判"传送失败"回 337，只有重登才恢复。
//
// 修复：ReenterSceneForAsync 用 PlayerActor.Send 非阻塞投递，允许在 actor
// goroutine 内调用。本文件锁住"投递成功 + actor 真的切了场景 + after 在切完之后
// 才跑"这条契约。

func TestReenterSceneForAsyncSwitchesSceneAndRunsAfter(t *testing.T) {
	s, _ := newTeamSyncServer(t)
	st := newSyncActorState(8200, 1001, 3, 3)
	sess := newTestSessionWithConn(s, 1, newFlagConn())
	s.Login().spawnActor(sess, st)

	var afterScene atomic.Int32
	var afterUIDScene atomic.Int32
	ok := s.Login().ReenterSceneForAsync(8200, 1002, 300, 300, func() {
		// after 必须在 actor goroutine 内、权威坐标写完并重建实体之后执行：
		// 此刻 st.SceneID 已经是目标场景，否则"归队在 after 里切状态"的语义不成立。
		afterScene.Store(st.SceneID)
		if a := s.World.ByUID(8200); a != nil && a.State != nil {
			afterUIDScene.Store(a.State.SceneID)
		}
	})
	if !ok {
		t.Fatal("ReenterSceneForAsync 应投递成功（session/actor 均在）")
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if afterScene.Load() == 1002 && afterUIDScene.Load() == 1002 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after 未在目标场景内执行：afterScene=%d actorScene=%d",
		afterScene.Load(), afterUIDScene.Load())
}

func TestReenterSceneForAsyncWithoutSession(t *testing.T) {
	s, _ := newTeamSyncServer(t)
	var ran atomic.Bool
	if s.Login().ReenterSceneForAsync(999999, 1002, 1, 1, func() { ran.Store(true) }) {
		t.Fatal("会话/actor 不存在时应返回 false")
	}
	time.Sleep(50 * time.Millisecond)
	if ran.Load() {
		t.Fatal("投递失败时 after 不应执行")
	}
}
