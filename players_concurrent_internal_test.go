package fs2server

import (
	"fs2server/internal/config"
	"sync"
	"testing"
)

// TestPlayersMapConcurrentAccess 锁定 Server.Players 的并发安全。
//
// 背景（审查 P1-1）：Server.Players 是普通 map，写入点持 s.mu，而读取点
// （login 的 UIDsForUMS / PlayerOf、nextUID、488 跟随、玄关排行）一把锁都不拿。
// Go 运行时对 concurrent map read and map write 是 fatal error（recover 无效），
// 一旦触发整进程退出。
//
// 本测试让「建号写表」与「登录读表」并发跑，修复前必然 fatal（测试进程直接挂），
// 修复后必须稳定通过。
func TestPlayersMapConcurrentAccess(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})

	const rounds = 3000
	var wg sync.WaitGroup

	// 写：模拟不同玩家同时建号登记
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			uid := uint32(200000 + i)
			s.SetPlayer(uid, &PlayerState{UID: uid, UMS: "writer", Name: "角色"})
		}
	}()

	// 读 1：模拟 UIDsForUMS 全表遍历（每次登录都会走）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			_ = s.Login().UIDsForUMS("writer")
		}
	}()

	// 读 2：模拟 64/80/488 的单键查询
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			_ = s.PlayerOf(uint32(200000 + i))
		}
	}()

	wg.Wait()

	if got := s.PlayerOf(200000); got == nil {
		t.Fatal("写入的玩家读不回来")
	}
}

// TestNextUIDUnderLock 建号分配的 uid 不能重复。
func TestNextUIDUnderLock(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})

	const n = 200
	var wg sync.WaitGroup
	uids := make(chan uint32, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			uids <- s.allocUID()
		}()
	}
	wg.Wait()
	close(uids)

	seen := map[uint32]bool{}
	for uid := range uids {
		if seen[uid] {
			t.Fatalf("uid=%d 被重复分配", uid)
		}
		seen[uid] = true
	}
}
