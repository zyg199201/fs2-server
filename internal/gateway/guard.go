// Package gateway 提供服务端请求守卫：请求序号去重与玩家维度短时防抖。
//
// 该包不依赖业务类型，可在任意服务层复用；调用方负责按域传入稳定的 op 名称。
package gateway

import (
	"fmt"
	"sync"
	"time"
)

// Guard 保存短时请求序号与防抖时间戳。零值不可用，请用 NewGuard 构造。
type Guard struct {
	mu       sync.Mutex
	ttl      time.Duration
	debounce time.Duration
	seq      map[string]time.Time
	last     map[string]time.Time
	now      func() time.Time
}

// NewGuard 创建守卫。ttl 为序号去重窗口；debounce 为无序号高风险操作的玩家防抖窗口。
func NewGuard(ttl, debounce time.Duration) *Guard {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	if debounce < 0 {
		debounce = 0
	}
	return &Guard{
		ttl:      ttl,
		debounce: debounce,
		seq:      make(map[string]time.Time),
		last:     make(map[string]time.Time),
		now:      time.Now,
	}
}

func seqKey(uid uint32, op string, seq uint64) string {
	return fmt.Sprintf("%d|%s|%d", uid, op, seq)
}

func debounceKey(uid uint32, op string) string {
	return fmt.Sprintf("%d|%s", uid, op)
}

// AllowSeq 在 (uid, op, seq) 第一次出现且仍在 TTL 窗口内时返回 true；
// 重复序号返回 false。seq 为 0 由调用方决定是否传入，本函数按普通值处理。
func (g *Guard) AllowSeq(uid uint32, op string, seq uint64) bool {
	if g == nil {
		return true
	}
	now := g.now()
	key := seqKey(uid, op, seq)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupLocked(now)
	if _, ok := g.seq[key]; ok {
		return false
	}
	g.seq[key] = now
	return true
}

// AllowDebounce 在玩家维度同一操作超过 debounce 窗口后才放行，用于无请求序号的高风险操作防重。
func (g *Guard) AllowDebounce(uid uint32, op string) bool {
	if g == nil || g.debounce == 0 {
		return true
	}
	now := g.now()
	key := debounceKey(uid, op)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupLocked(now)
	if t, ok := g.last[key]; ok && now.Sub(t) < g.debounce {
		return false
	}
	g.last[key] = now
	return true
}

// Cleanup 清理已过期的序号与防抖记录。
func (g *Guard) Cleanup() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanupLocked(g.now())
}

func (g *Guard) cleanupLocked(now time.Time) {
	for k, t := range g.seq {
		if now.Sub(t) >= g.ttl {
			delete(g.seq, k)
		}
	}
	for k, t := range g.last {
		if g.debounce == 0 || now.Sub(t) >= g.debounce {
			delete(g.last, k)
		}
	}
}
