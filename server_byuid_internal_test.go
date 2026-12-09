package fs2server

import (
	"sync"
	"testing"
)

// server_byuid_internal_test.go —— S1-1（Server.byUID 表）白盒单测。
//
// 为什么在根包而不是 test/server_test.go：`session`、`lookupSession` /
// `registerSession` / `unregisterSession` 全是非导出标识符，`package test`
// （外部测试包）根本引用不到，只能放在根包的白盒测试里（同
// server_hello_internal_test.go 的既有做法）。

func TestServerByUID(t *testing.T) {
	s := NewServer(nil)
	if s.byUID == nil {
		t.Fatal("NewServer 未初始化 byUID，registerSession 会写 nil map panic")
	}
	if got := s.lookupSession(1001); got != nil {
		t.Fatalf("未登记时 lookupSession 应为 nil，实得 %p", got)
	}

	a := &session{cid: 1}
	s.registerSession(1001, a)
	if got := s.lookupSession(1001); got != a {
		t.Fatalf("lookupSession(1001)=%p want=%p", got, a)
	}
	if got := s.lookupSession(1002); got != nil {
		t.Fatalf("别的 uid 不应命中，实得 %p", got)
	}

	// 同 uid 重登录：后登记的连接覆盖旧的（新连接才是可下行的那条）
	b := &session{cid: 2}
	s.registerSession(1001, b)
	if got := s.lookupSession(1001); got != b {
		t.Fatalf("重登录后 lookupSession=%p want=%p", got, b)
	}

	// 非法入参不写表
	s.registerSession(0, a)
	if got := s.lookupSession(0); got != nil {
		t.Fatalf("uid=0 不应登记，实得 %p", got)
	}
	s.registerSession(1002, nil)
	if got := s.lookupSession(1002); got != nil {
		t.Fatalf("nil session 不应登记，实得 %p", got)
	}

	// 注销后查不到；重复注销不 panic
	s.unregisterSession(1001, b)
	if got := s.lookupSession(1001); got != nil {
		t.Fatalf("注销后仍能查到 %p", got)
	}
	s.unregisterSession(1001, b)

	// 并发读写：本机无 C 工具链跑不了 -race，这条只保证常规调度下
	// map 的读写都被 byUIDMu 收口（不加锁会 concurrent map read and map write 崩）
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		uid := uint32(2000 + i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			sess := &session{}
			s.registerSession(uid, sess)
			s.lookupSession(uid)
			s.unregisterSession(uid, sess)
		}()
		go func() {
			defer wg.Done()
			s.lookupSession(uid)
		}()
	}
	wg.Wait()
}
