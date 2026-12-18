package fs2server

import (
	"encoding/binary"
	"net"
	"testing"

	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
)

// login_internal_test.go —— 心跳 1040→1039 与账号落盘的白盒单测（M1）。

// captureSession 建一条 net.Pipe，把服务端下行帧收集在 channel 里，
// 供 handleLogin 的白盒测试断言回包 pid。
func captureSession(t *testing.T, srv *Server) (*session, <-chan []byte) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	sess := &session{s: srv, cid: 1, conn: a}
	sess.wire = &wireConn{inner: a, mu: srv.sendLock()}
	// 512 帧缓冲：进图全量下发 + 每宠一条 406 + 每件法宝 6 条（1098/1099/1096/
	// 1097×3）会远超 64（旧容量下写入端与读取端互等导致 net.Pipe 死锁）。
	ch := make(chan []byte, 512)
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := b.Read(buf)
			if n > 0 {
				// net.Pipe 可能把相邻的多次 Write 合并成一次 Read；必须把
				// buf 里的所有 chunk 逐个解出来，否则第二个帧（例如 469）会被
				// 静默丢掉，测试出现"发了但收不到"的假失败。
				rest := buf[:n]
				for len(rest) > 0 {
					plain, used, derr := proto.DecodeChunkErr(rest)
					if derr != nil || used <= 0 {
						break
					}
					ch <- append([]byte(nil), plain...)
					rest = rest[used:]
				}
			}
			if err != nil {
				// 测试 cleanup 关闭管道是正常路径；不能在这里 t.Errorf，
				// 否则测试已结束后 goroutine 调 Fail 会 panic。
				return
			}
		}
	}()
	return sess, ch
}

func payloadPID(p []byte) uint32 {
	if len(p) < 4 {
		return 0
	}
	return binary.LittleEndian.Uint32(p[:4])
}

func TestPingReturn(t *testing.T) {
	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)

	// [pid=1040][i32 time][i32 fps]
	p := append(le32t(1040), le32t(123)...)
	p = append(p, le32t(60)...)
	if !srv.Login().handleLogin(sess, 1040, p) {
		t.Fatal("1040 应归登录链路处理")
	}
	got := <-ch
	if pid := payloadPID(got); pid != 1039 {
		t.Fatalf("1040 回包 pid=%d，期望 1039", pid)
	}
	if len(got) < 8 || binary.LittleEndian.Uint32(got[4:8]) != 123 {
		t.Fatalf("1039 未原样回显 time: %x", got)
	}

	// 316 timeframe 是单向心跳：handleLogin 不处理，且绝不回 297。
	if srv.Login().handleLogin(sess, 316, le32t(316)) {
		t.Fatal("316 不应由登录链路处理")
	}
}

func TestAccountsPersist(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})

	// 用 fast_register(pid=71) 注册：payload = [pid=71][str ums][str pwd]...
	p := append(le32t(71), le32t(5)...)
	p = append(p, []byte("alice")...)
	p = append(p, le32t(6)...)
	p = append(p, []byte("123456")...)
	if !srv.Login().handleLogin(sessForRegister(t, srv), 71, p) {
		t.Fatal("71 应由登录链路处理")
	}
	if _, ok := srv.Accounts["alice"]; !ok {
		t.Fatal("注册后 Accounts 应含 alice")
	}

	// 新建 Server 重新加载，账号仍在。
	srv2 := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	if err := srv2.LoadAccounts(); err != nil {
		t.Fatalf("LoadAccounts: %v", err)
	}
	if _, ok := srv2.Accounts["alice"]; !ok {
		t.Fatal("重启后 alice 丢失")
	}
}

func sessForRegister(t *testing.T, srv *Server) *session {
	t.Helper()
	return &session{s: srv, cid: 2}
}
