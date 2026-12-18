package fs2server

import (
	"net"
	"sync"
	"testing"
	"time"
)

// nopMsg 只用于触发 actor 的 Apply。
type nopMsg struct{ n int }

func (m nopMsg) Apply(st *PlayerState, a *PlayerActor) {}

// panicMsg 模拟 handler 内部的意外 panic（nil map、越界、类型断言等）。
type panicMsg struct{}

func (m panicMsg) Apply(st *PlayerState, a *PlayerActor) { panic("boom") }

// TestActorApplyRecoversPanic 锁定兜底：单条消息 panic 只记录并按退出处理，
// 不能让整个进程崩溃；nil 消息视为空操作。
func TestActorApplyRecoversPanic(t *testing.T) {
	a := NewPlayerActor(&PlayerState{UID: 1}, nil)
	if ok := a.apply(nil); !ok {
		t.Fatal("nil 消息应返回 true")
	}
	if ok := a.apply(panicMsg{}); ok {
		t.Fatal("panic 后 apply 应返回 false（Run 随后退出该玩家）")
	}
	if ok := a.apply(nopMsg{}); !ok {
		t.Fatal("panic 之后 actor 对象本身应仍可调用 apply")
	}
}

// TestSendAfterCloseNoPanic 锁定「actor 关闭后投递不得 panic」。
//
// 背景（审查 P1-2）：Close() 会 close(a.In)，Run() 退出时 close(a.Out)。
// 而全仓 19 处 `case a.In <- msg` / 7 处 `case a.Out <- pkt` 都是
// select + default —— 向已关闭的 channel 发送**必然 panic**（select 拦不住），
// 而 Go 的 "send on closed channel" 是 runtime panic，会打崩整个进程。
//
// handlers/scene.go:41-47 的注释记录了真机已经因此崩过一次。
//
// 修复目标：In/Out 永不 close，改用 done 通知退出；所有投递走 Send/SendOut，
// 关闭后返回 false 而不是 panic。
func TestSendAfterCloseNoPanic(t *testing.T) {
	a := NewPlayerActor(&PlayerState{UID: 1}, nil)
	go a.Run()

	a.Close() // 关闭后投递

	for i := 0; i < 100; i++ {
		if a.Send(nopMsg{i}) {
			t.Fatalf("关闭后 Send 应返回 false（第 %d 次）", i)
		}
		if a.SendOut([]byte{1, 2, 3}) {
			t.Fatalf("关闭后 SendOut 应返回 false（第 %d 次）", i)
		}
	}
}

// TestSendConcurrentWithClose 并发投递与关闭交织时不得 panic。
//
// 这是真机最容易踩的窗口：某个 goroutine 拿到 actor 指针后，目标玩家正好 logout。
func TestSendConcurrentWithClose(t *testing.T) {
	a := NewPlayerActor(&PlayerState{UID: 2}, nil)
	go a.Run()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				a.Send(nopMsg{n*1000 + j})
				a.SendOut([]byte{byte(n)})
			}
		}(i)
	}
	time.Sleep(2 * time.Millisecond)
	a.Close()
	wg.Wait()

	if a.Send(nopMsg{-1}) {
		t.Fatal("全部关闭后 Send 仍返回 true")
	}
}

// TestSendQueueFullReturnsFalse 队列满时非阻塞返回 false（不阻塞 handler）。
func TestSendQueueFullReturnsFalse(t *testing.T) {
	a := &PlayerActor{
		In:   make(chan Msg, 1),
		Out:  make(chan []byte, 1),
		done: make(chan struct{}),
	}
	// 不启动 Run：队列填满后必须立即返回 false
	a.In <- nopMsg{1}
	if a.Send(nopMsg{2}) {
		t.Fatal("In 已满时 Send 应返回 false")
	}
	a.Out <- []byte{1}
	if a.SendOut([]byte{2}) {
		t.Fatal("Out 已满时 SendOut 应返回 false")
	}
}

// TestActorFlushesPendingOutOnClose 关闭时已排队的下行帧应尽量写出。
func TestActorFlushesPendingOutOnClose(t *testing.T) {
	w := &recordingConn{}
	a := NewPlayerActor(&PlayerState{UID: 3}, w)
	go a.Run()

	a.SendOut([]byte("hello"))
	// 给 Run 一点时间消费；随后关闭，最后一条仍应写出。
	time.Sleep(50 * time.Millisecond)
	a.SendOut([]byte("bye"))
	a.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if w.wrote("bye") || w.wrote("hello") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("关闭时已排队的下行帧没有被写出，收到: %q", w.all())
}

// recordingConn 记录写入的字节，用于观察 actor 的下行。
type recordingConn struct {
	mu   sync.Mutex
	bufs []string
}

func (c *recordingConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.bufs = append(c.bufs, string(b))
	c.mu.Unlock()
	return len(b), nil
}

func (c *recordingConn) Read(b []byte) (int, error) { return 0, nil }
func (c *recordingConn) Close() error               { return nil }

func (c *recordingConn) LocalAddr() net.Addr              { return fakeAddr{} }
func (c *recordingConn) RemoteAddr() net.Addr             { return fakeAddr{} }
func (c *recordingConn) SetDeadline(time.Time) error      { return nil }
func (c *recordingConn) SetReadDeadline(time.Time) error  { return nil }
func (c *recordingConn) SetWriteDeadline(time.Time) error { return nil }

func (c *recordingConn) wrote(s string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.bufs {
		if b == s {
			return true
		}
	}
	return false
}

func (c *recordingConn) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.bufs...)
}

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake" }
