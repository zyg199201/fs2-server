package test

import (
	"sync"
	"testing"

	"fs2server"
)

type addHPMsg struct{ Amount uint32 }

func (m addHPMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st.HP < st.HPMax {
		st.HP += m.Amount
		if st.HP > st.HPMax {
			st.HP = st.HPMax
		}
	}
}

// peekMsg 在 actor goroutine 内读 State.HP 并把值送回调用方的 channel，
// 避免测试主 goroutine 直读共享字段触发 -race。
type peekMsg struct{ result chan uint32 }

func (m peekMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	m.result <- st.HP
}

func TestActorApplySerial(t *testing.T) {
	a := &fs2server.PlayerActor{
		State: &fs2server.PlayerState{UID: 1, Name: "x", HP: 100, HPMax: 1000},
		In:    make(chan fs2server.Msg, 100),
		Out:   make(chan []byte, 10),
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.Run()
	}()

	for i := 0; i < 100; i++ {
		a.In <- addHPMsg{Amount: 10}
	}

	peek := make(chan uint32, 1)
	a.In <- peekMsg{result: peek}
	// 100 * 10 = 1000，达到 HPMax；peek 一定排在 100 条之后
	hp := <-peek
	if hp != 1000 {
		t.Fatalf("HP=%d want=1000", hp)
	}

	a.Close()
	wg.Wait()
}

func TestActorExitPath(t *testing.T) {
	a := &fs2server.PlayerActor{
		State: &fs2server.PlayerState{UID: 9, Name: "exit", HP: 1, HPMax: 10},
		In:    make(chan fs2server.Msg, 4),
		Out:   make(chan []byte, 4),
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.Run()
	}()

	a.Close()
	wg.Wait()

	// P1-2 之后 Out **永不 close**（外部发送方仍可能在投递，close 会 panic），
	// 退出信号走 done。这里用非阻塞读确认没有残留帧，而不是 `<-a.Out`（会永久阻塞）。
	select {
	case b := <-a.Out:
		t.Fatalf("Run 退出后不应再有下行帧，收到 %d 字节", len(b))
	default:
	}
}

func TestWorldRegister(t *testing.T) {
	w := fs2server.NewWorld()
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "a"}}
	a2 := &fs2server.PlayerActor{UID: 2, State: &fs2server.PlayerState{UID: 2, Name: "b"}}
	w.Register(a1)
	w.Register(a2)

	if got := w.ByUID(1); got != a1 {
		t.Fatal("byUID")
	}
	if got := w.ByName("b"); got != a2 {
		t.Fatal("byName")
	}
	w.Unregister(1)
	if got := w.ByName("a"); got != nil {
		t.Fatal("unregister failed")
	}
}
