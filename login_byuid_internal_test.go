package fs2server

import (
	"fs2server/internal/config"
	"net"
	"sync"
	"testing"
	"time"
)

// login_byuid_internal_test.go —— S1-2 / S1-3（uid -> 连接注册表接线）单测。
//
// 为什么在根包：spawnActor 要的 `*session` 与 lookupSession/registerSession
// 都是非导出标识符，`package test` 够不到；这里用真实 spawnActor + logout
// 走一遍往返，比手搓 register/unregister 更贴近真机（能一并覆盖 logoutOnce
// 里的守卫与 sess.battle 清理）。

// discardConn 是最小 net.Conn：写丢弃、读立即 EOF、deadline 全 no-op。
// spawnActor 里 `go a.Run()` 会把 actor.Out 的帧写到 a.Conn，用它可以吸收，
// 避免 nil Conn 在 goroutine 里 panic。
type discardConn struct{}

func (discardConn) Read([]byte) (int, error)         { return 0, net.ErrClosed }
func (discardConn) Write(b []byte) (int, error)      { return len(b), nil }
func (discardConn) Close() error                     { return nil }
func (discardConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (discardConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (discardConn) SetDeadline(time.Time) error      { return nil }
func (discardConn) SetReadDeadline(time.Time) error  { return nil }
func (discardConn) SetWriteDeadline(time.Time) error { return nil }

func newTestSession(s *Server, cid int) *session {
	return &session{
		s:    s,
		cid:  cid,
		wire: &wireConn{inner: discardConn{}, mu: new(sync.Mutex)},
	}
}

// flagConn 在 discardConn 基础上记录 Close 是否被调用（顶号断言用）。
type flagConn struct {
	mu     sync.Mutex
	closed bool
}

func newFlagConn() *flagConn { return &flagConn{} }

func (c *flagConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *flagConn) Read([]byte) (int, error)    { return 0, net.ErrClosed }
func (c *flagConn) Write(b []byte) (int, error) { return len(b), nil }
func (c *flagConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}
func (c *flagConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *flagConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *flagConn) SetDeadline(time.Time) error      { return nil }
func (c *flagConn) SetReadDeadline(time.Time) error  { return nil }
func (c *flagConn) SetWriteDeadline(time.Time) error { return nil }

// newTestSessionWithConn 与 newTestSession 相同，但由调用方提供 conn
// （spawnActor 的顶号路径会 Close old.conn，断言需要真实的 conn 字段）。
func newTestSessionWithConn(s *Server, cid int, conn net.Conn) *session {
	return &session{
		s:    s,
		cid:  cid,
		conn: conn,
		wire: &wireConn{inner: conn, mu: new(sync.Mutex)},
	}
}

// TestSpawnActorRegistersByUID 登录/登出往返：spawnActor 后能按 uid 找到连接，
// logout 后查不到；且 logout 清掉 sess.battle（掉线退战的钩子）。
func TestSpawnActorRegistersByUID(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 5001, Name: "byuid"}
	sess := newTestSession(s, 1)
	s.Login().spawnActor(sess, st)

	if got := s.lookupSession(5001); got != sess {
		t.Fatalf("spawnActor 后 lookupSession(5001)=%p want=%p", got, sess)
	}
	if got := s.lookupSession(5002); got != nil {
		t.Fatalf("别的 uid 不应命中，实得 %p", got)
	}

	sess.battle = &BattleState{Active: true} // 模拟掉线时正在战斗
	s.Login().logout(sess)
	if got := s.lookupSession(5001); got != nil {
		t.Fatalf("logout 后仍能查到连接 %p", got)
	}
	if sess.battle != nil {
		t.Fatal("logout 未清 sess.battle（S4-7 的掉线退战钩子失效）")
	}
}

// TestLogoutOldSessionKeepsNew 同 uid 重登录：新连接覆盖 byUID 后，旧连接迟到的
// logout 不得把新连接从表里删掉（否则之后所有按 uid 的广播都投不出去）。
func TestLogoutOldSessionKeepsNew(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 6001, Name: "relogin"}
	old := newTestSession(s, 1)
	s.Login().spawnActor(old, st)

	// 重登录：新连接覆盖（spawnActor 会把 World 里的 actor 换成新的）
	fresh := newTestSession(s, 2)
	s.Login().spawnActor(fresh, st)
	if got := s.lookupSession(6001); got != fresh {
		t.Fatalf("重登录后 lookupSession=%p want=%p", got, fresh)
	}

	// 旧连接的 logout 迟到：必须保留新连接
	s.Login().logout(old)
	if got := s.lookupSession(6001); got != fresh {
		t.Fatalf("旧连接 logout 把新连接删了：lookupSession=%p want=%p", got, fresh)
	}

	// 新连接正常登出后才注销
	s.Login().logout(fresh)
	if got := s.lookupSession(6001); got != nil {
		t.Fatalf("新连接 logout 后仍残留 %p", got)
	}
}

// TestSpawnActorKicksOldSession 顶号（S1-4）：同 uid 重登录必须
// ①关闭旧连接（旧客户端不能继续活着）②登记表指向新连接；
// 且旧连接迟到的 logout 不得把新 actor 从 World/场景/byUID 里踢出去
// （uid 键相同，LeaveScene/Unregister 不设属主守卫就会误伤新登录者）。
func TestSpawnActorKicksOldSession(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 7001, Name: "kick"}
	oldConn := newFlagConn()
	old := newTestSessionWithConn(s, 1, oldConn)
	s.Login().spawnActor(old, st)

	// 重登录：应顶掉旧连接
	fresh := newTestSessionWithConn(s, 2, newFlagConn())
	s.Login().spawnActor(fresh, st)

	if !oldConn.isClosed() {
		t.Fatal("顶号未关闭旧连接")
	}
	if got := s.lookupSession(7001); got != fresh {
		t.Fatalf("顶号后 lookupSession=%p want=%p（新连接）", got, fresh)
	}

	// 旧连接迟到的 logout：不得动新连接的 World/场景/byUID
	s.Login().logout(old)
	if got := s.lookupSession(7001); got != fresh {
		t.Fatalf("旧连接 logout 把新连接从表里删了：%p", got)
	}
	if got := s.World.ByUID(7001); got == nil || got != fresh.actor {
		t.Fatalf("旧连接 logout 把新 actor 从 World 踢掉了：%p", got)
	}
	sc := s.World.SceneOf(7001)
	if sc == nil || sc.Members[7001] == nil {
		t.Fatal("旧连接 logout 把新 actor 踢出场景成员表")
	}

	// 新连接正常登出：全清
	s.Login().logout(fresh)
	if got := s.lookupSession(7001); got != nil {
		t.Fatalf("新连接 logout 后仍残留 %p", got)
	}
	if got := s.World.ByUID(7001); got != nil {
		t.Fatalf("新连接 logout 后 World 仍在线：%p", got)
	}
	if got := s.World.SceneOf(7001); got != nil {
		t.Fatalf("新连接 logout 后场景索引仍指向 1001/1002：%p", got)
	}
}
