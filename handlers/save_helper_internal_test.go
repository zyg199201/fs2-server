package handlers

import (
	"testing"
	"time"

	"fs2server"
)

// TestSaveAfterPersistsViaActor 走真实 actor.Run：SaveAfter 投递的 SaveMsg
// 用 a.PlayersDir 回退落盘；带 Done 的后续消息作为 FIFO 栅栏确认落盘完成。
func TestSaveAfterPersistsViaActor(t *testing.T) {
	dir := t.TempDir()
	st := &fs2server.PlayerState{UID: 4123, Name: "save-after"}
	a := &fs2server.PlayerActor{
		UID:        st.UID,
		State:      st,
		PlayersDir: dir,
		In:         make(chan fs2server.Msg, 4),
		Out:        make(chan []byte, 4),
	}
	go a.Run()
	t.Cleanup(func() {
		a.Close()
		// P1-2 之后 Out 永不 close，`for range a.Out` 会永久阻塞；改等 Run 退出。
		a.Wait()
	})

	SaveAfter(a)

	done := make(chan struct{})
	select {
	case a.In <- fs2server.SaveMsg{UID: st.UID, Done: done}:
	case <-time.After(2 * time.Second):
		t.Fatal("投递栅栏 SaveMsg 超时")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("等待存档落盘超时")
	}

	got, err := fs2server.LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatalf("读回存档: %v", err)
	}
	if got.UID != st.UID || got.Name != st.Name {
		t.Fatalf("存档内容不符: uid=%d name=%q", got.UID, got.Name)
	}
}

func TestSaveMsgDirFallback(t *testing.T) {
	st := &fs2server.PlayerState{UID: 4124, Name: "fallback"}
	dir := t.TempDir()
	a := &fs2server.PlayerActor{UID: st.UID, PlayersDir: dir}

	// Dir 留空 -> 回退到 a.PlayersDir
	(fs2server.SaveMsg{UID: st.UID}).Apply(st, a)
	got, err := fs2server.LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatalf("回退目录读回存档: %v", err)
	}
	if got.UID != st.UID || got.Name != st.Name {
		t.Fatalf("回退目录存档内容不符: uid=%d name=%q", got.UID, got.Name)
	}

	// Dir 显式给定时优先于 a.PlayersDir，且 a 为 nil 也可用
	other := t.TempDir()
	(fs2server.SaveMsg{Dir: other, UID: st.UID}).Apply(st, a)
	if _, err := fs2server.LoadPlayer(other, st.UID); err != nil {
		t.Fatalf("显式目录读回存档失败: %v", err)
	}
	nilDir := t.TempDir()
	(fs2server.SaveMsg{Dir: nilDir, UID: st.UID}).Apply(st, nil)
	if _, err := fs2server.LoadPlayer(nilDir, st.UID); err != nil {
		t.Fatalf("a 为 nil 时显式目录读回存档失败: %v", err)
	}
}

func TestSaveAfterNonBlockingAndNil(t *testing.T) {
	SaveAfter(nil) // nil actor 不应 panic

	// In 无消费者时也立即返回
	a := &fs2server.PlayerActor{UID: 99}
	done := make(chan struct{})
	go func() {
		SaveAfter(a)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SaveAfter 在 In 无消费者时阻塞")
	}

	// In 已满时丢弃通知，不阻塞
	a.In = make(chan fs2server.Msg, 1)
	a.In <- fs2server.SaveMsg{}
	done = make(chan struct{})
	go func() {
		SaveAfter(a)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SaveAfter 在 In 已满时阻塞")
	}
	if len(a.In) != 1 {
		t.Fatalf("In 已满时应丢弃通知，实际 len=%d", len(a.In))
	}
}
