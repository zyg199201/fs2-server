package test

import (
	"testing"
	"time"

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

func TestActorApplySerial(t *testing.T) {
	a := &fs2server.PlayerActor{
		State: &fs2server.PlayerState{UID: 1, Name: "x", HP: 100, HPMax: 1000},
		In:    make(chan fs2server.Msg, 100),
		Out:   make(chan []byte, 10),
	}
	go a.Run()

	for i := 0; i < 100; i++ {
		a.In <- addHPMsg{Amount: 10}
	}
	time.Sleep(100 * time.Millisecond)
	// 100 * 10 = 1000，达到 HPMax
	if a.State.HP != 1000 {
		t.Fatalf("HP=%d want=1000", a.State.HP)
	}
}

func TestWorldRegister(t *testing.T) {
	w := fs2server.NewWorld()
	a1 := &fs2server.PlayerActor{State: &fs2server.PlayerState{UID: 1, Name: "a"}}
	a2 := &fs2server.PlayerActor{State: &fs2server.PlayerState{UID: 2, Name: "b"}}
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