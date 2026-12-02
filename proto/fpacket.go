package proto

import (
	"encoding/binary"
	"fmt"
	"io"
)

// FPacket 是 rpc.cfg 帧的一等载体：pid + payload 的可读写缓冲。
// 参考 fs2_emu/protocol.py。
type FPacket struct {
	buf []byte
	pos int
	pid uint32
}

func NewFPacket(pid uint32) *FPacket {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, pid)
	return &FPacket{buf: b, pos: 4, pid: pid}
}

func ParseFPacket(raw []byte) (*FPacket, error) {
	if len(raw) < 4 {
		return nil, fmt.Errorf("fpacket: too short (%d)", len(raw))
	}
	pid := binary.LittleEndian.Uint32(raw)
	out := make([]byte, len(raw))
	copy(out, raw)
	return &FPacket{buf: out, pos: 4, pid: pid}, nil
}

func (p *FPacket) PID() uint32 { return p.pid }
func (p *FPacket) Pos() int    { return p.pos }
func (p *FPacket) Len() int    { return len(p.buf) }

func (p *FPacket) PushInt32(v int32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(v))
	p.buf = append(p.buf, b[:]...)
}

func (p *FPacket) PushBuffer(b []byte) {
	var l [4]byte
	binary.LittleEndian.PutUint32(l[:], uint32(len(b)))
	p.buf = append(p.buf, l[:]...)
	p.buf = append(p.buf, b...)
}

func (p *FPacket) PushString(s string) { p.PushBuffer([]byte(s)) }

func (p *FPacket) Bytes() []byte { return p.buf }

func (p *FPacket) read4() (uint32, error) {
	if p.pos+4 > len(p.buf) {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint32(p.buf[p.pos:])
	p.pos += 4
	return v, nil
}

func (p *FPacket) ReadInt32() (int32, error) {
	u, err := p.read4()
	if err != nil {
		return 0, err
	}
	return int32(u), nil
}

func (p *FPacket) ReadBuffer() ([]byte, error) {
	l, err := p.read4()
	if err != nil {
		return nil, err
	}
	if int64(l) > int64(len(p.buf)-p.pos) {
		return nil, io.ErrUnexpectedEOF
	}
	out := make([]byte, l)
	copy(out, p.buf[p.pos:p.pos+int(l)])
	p.pos += int(l)
	return out, nil
}

func (p *FPacket) ReadString() (string, error) {
	b, err := p.ReadBuffer()
	if err != nil {
		return "", err
	}
	return string(b), nil
}
