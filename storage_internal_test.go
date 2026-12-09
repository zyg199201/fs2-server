package fs2server

import (
	"sync"
	"testing"
)

// TestSavePlayerConcurrentSameUID 同一 uid 的存档必须可以被并发调用而不失败。
//
// 背景（审查 §3.9 附带项）：SavePlayer 用固定 ".tmp" 名（final + ".tmp"），
// 两条并发路径（logout 同步存档 + actor 内的 SaveMsg）会互相覆盖并互删 tmp：
//
//	A 写 tmp → B 覆盖 tmp → A rename 成功（内容是 B 的）→ B rename 失败（源已不在）
//
// Windows 上并发 Rename 到同一目标还会报 Access is denied。
// 修复前该测试会大量失败（实测 100/100）；修复后必须全部成功且最终存档可读。
func TestSavePlayerConcurrentSameUID(t *testing.T) {
	dir := t.TempDir()
	const n = 200
	st := &PlayerState{UID: 1, UMS: "concurrent", Name: "并发存档", Level: 60}

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- SavePlayer(dir, 1, st)
		}()
	}
	wg.Wait()
	close(errs)

	fails := 0
	var firstErr error
	for err := range errs {
		if err != nil {
			fails++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if fails > 0 {
		t.Fatalf("并发 %d 次保存同一 uid，失败 %d 次（首个错误: %v）", n, fails, firstErr)
	}
	if _, err := LoadPlayer(dir, 1); err != nil {
		t.Fatalf("并发保存后存档不可读: %v", err)
	}
}

// TestSavePlayerConcurrentDistinctUID 不同 uid 之间不应互相阻塞或串号。
func TestSavePlayerConcurrentDistinctUID(t *testing.T) {
	dir := t.TempDir()
	const n = 100

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		uid := uint32(100001 + i)
		wg.Add(1)
		go func(uid uint32) {
			defer wg.Done()
			st := &PlayerState{UID: uid, Name: "角色"}
			errs <- SavePlayer(dir, uid, st)
		}(uid)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("不同 uid 并发保存失败: %v", err)
		}
	}
	// 抽查：每份存档都应带自己的 uid，不能串。
	for i := 0; i < n; i++ {
		uid := uint32(100001 + i)
		st, err := LoadPlayer(dir, uid)
		if err != nil {
			t.Fatalf("读回 uid=%d 失败: %v", uid, err)
		}
		if st.UID != uid {
			t.Fatalf("uid=%d 的存档读回 UID=%d（串号）", uid, st.UID)
		}
	}
}
