package fs2server

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// server_hello_internal_test.go —— doHello 尾随字节的白盒单测（审核 P1-7）。
//
// 端到端版在 test/server_test.go 的 TestHelloAndVerifyCoalesced；这里直接把
// "两块 hello + 明文 verify(60) 帧"拼进 sess.buf 喂 doHello，断言缓冲**恰好
// 剩下 verify 帧**——旧实现 `sess.buf = sess.buf[:0]` 会把它清空丢弃。

// le32t 小端 uint32 编码（白盒测试内自带，避免与 test 包互相依赖）。
func le32t(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func TestDoHelloKeepsTrailingBytes(t *testing.T) {
	// verify(60)：[pid=60][str ums][str pwd][i32 ums_type]，与
	// test/server_test.go 的 dialHandshake 同一布局（外层 [4:len] 是上行帧前缀）。
	payload := append(le32t(60), le32t(3)...)
	payload = append(payload, []byte("abc")...)
	payload = append(payload, le32t(3)...)
	payload = append(payload, []byte("pwd")...)
	payload = append(payload, le32t(1)...)
	verifyFrame := append(le32t(uint32(len(payload))), payload...)

	buf := append([]byte(nil), append(le32t(128), make([]byte, 128)...)...)
	buf = append(buf, append(le32t(8), make([]byte, 8)...)...)
	buf = append(buf, verifyFrame...)

	srv := NewServer(nil)
	sess := &session{s: srv, cid: 1, buf: buf}

	if !srv.doHello(sess) {
		t.Fatal("doHello 两块收齐后应返回 true")
	}
	if sess.stage != stageWaitVerify {
		t.Fatalf("stage = %s，期望 wait_verify", sess.stage)
	}
	if sess.deadline.IsZero() {
		t.Fatal("deadline 未设置，wait_verify 宽限不会推进")
	}
	if !bytes.Equal(sess.buf, verifyFrame) {
		t.Fatalf("doHello 消费两块后 buf=%d 字节 %x，期望完整保留 %d 字节的 verify 帧",
			len(sess.buf), sess.buf, len(verifyFrame))
	}
}
