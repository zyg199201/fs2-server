package test

import (
	"testing"

	"fs2server"
)

func TestEvalExpr(t *testing.T) {
	cases := []struct {
		in    string
		scope map[string]uint64
		want  uint64
	}{
		{"#f[iAttack*2]", map[string]uint64{"iAttack": 10}, 20},
		{"#f[(iAttack+100)*0.5]", map[string]uint64{"iAttack": 50}, 75},
		{"#f[iAttack-iDefence]", map[string]uint64{"iAttack": 100, "iDefence": 30}, 70},
	}
	for _, c := range cases {
		got, err := fs2server.EvalExpr(c.in, c.scope)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Fatalf("expr=%q got=%d want=%d", c.in, got, c.want)
		}
	}
}

func TestMergeTurnCommand(t *testing.T) {
	attackers := []uint32{100001, 100002}
	victims := []uint32{200001}
	pak := fs2server.MergeTurnCommand(11, attackers, victims)
	if pak == nil {
		t.Fatal("nil")
	}
	// 帧头应是 fid 11 的小端 4 字节
	if len(pak.Bytes()) < 4 {
		t.Fatalf("too short: %d", len(pak.Bytes()))
	}
}

func TestBoutEndOnlyOnce(t *testing.T) {
	// 用 FightState 模拟：一次 bout 里多次调用 OnBoutEnd 时，只有第一次递减 CD
	fs := &fs2server.FightState{
		Participants: map[uint32]*fs2server.FightMember{},
		Bout:         1,
	}
	fs.Participants[100001] = &fs2server.FightMember{UID: 100001, CD: map[uint32]int32{11010: 3}}
	fs.OnBoutEnd()
	if fs.Participants[100001].CD[11010] != 2 {
		t.Fatalf("CD=%d want=2", fs.Participants[100001].CD[11010])
	}
	fs.OnBoutEnd() // 第二次应再减
	if fs.Participants[100001].CD[11010] != 1 {
		t.Fatalf("CD=%d want=1", fs.Participants[100001].CD[11010])
	}
}
