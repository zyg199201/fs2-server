package test

import (
	"testing"

	"fs2server/internal/protocol"
)

func TestFPacketInt32(t *testing.T) {
	p := proto.NewFPacket(0xABCD1234)
	p.PushInt32(-1)
	p.PushInt32(-1 << 31) // 有符号最小值

	raw := p.Bytes()
	q, err := proto.ParseFPacket(raw)
	if err != nil {
		t.Fatal(err)
	}
	if q.PID() != 0xABCD1234 {
		t.Fatalf("pid got=%x", q.PID())
	}
	v1, _ := q.ReadInt32()
	v2, _ := q.ReadInt32()
	if v1 != -1 || v2 != (-1<<31) {
		t.Fatalf("ints got=%d %d", v1, v2)
	}
}

func TestFPacketString(t *testing.T) {
	p := proto.NewFPacket(0x01020304)
	p.PushString("封神")

	raw := p.Bytes()
	q, _ := proto.ParseFPacket(raw)
	s, err := q.ReadString()
	if err != nil {
		t.Fatal(err)
	}
	if s != "封神" {
		t.Fatalf("got=%q", s)
	}
}

func TestFPacketBuffer(t *testing.T) {
	p := proto.NewFPacket(0)
	p.PushBuffer([]byte{0, 1, 2, 255, 254})

	raw := p.Bytes()
	q, _ := proto.ParseFPacket(raw)
	b, err := q.ReadBuffer()
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 5 || b[3] != 255 || b[4] != 254 {
		t.Fatalf("got=%v", b)
	}
}

func TestFPacketEmptyString(t *testing.T) {
	p := proto.NewFPacket(0)
	p.PushString("")
	raw := p.Bytes()
	q, _ := proto.ParseFPacket(raw)
	s, _ := q.ReadString()
	if s != "" {
		t.Fatalf("empty got=%q", s)
	}
}

func TestFPacketEmptyBuffer(t *testing.T) {
	p := proto.NewFPacket(0)
	p.PushBuffer(nil)
	raw := p.Bytes()
	q, _ := proto.ParseFPacket(raw)
	b, _ := q.ReadBuffer()
	if len(b) != 0 {
		t.Fatalf("empty buf got=%v", b)
	}
}

func TestFPacketTruncated(t *testing.T) {
	raw := []byte{0x01, 0x02, 0x03, 0x04, 0x05} // 5 字节，读 string 应失败
	q, err := proto.ParseFPacket(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ReadString(); err == nil {
		t.Fatal("expected error on truncated read, got nil")
	}
}
