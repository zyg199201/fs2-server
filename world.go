package fs2server

import "sync"

// World 是全局在线表。
//
// RWMutex 只保护注册表本身（键值对增删），不锁业务数据 —— 业务状态变更走 actor 的 In channel。
// 读多写少，因此用 RWMutex 而不是 Mutex。
//
// 注意：以 State.UID / State.Name 作为键，而不是 PlayerActor.UID 冗余字段，
// 这样 handler 构造 actor 时只需填 State 即可正确注册。
//
// 字段命名：brief 原本要求导出字段 `ByName map[string]*PlayerActor`，
// 但 Go 不允许 struct 字段与同名方法并存，因此 map 用非导出字段 `byName`，
// 外部访问统一走 `ByName(name)` / `AllOnline()` 方法。
type World struct {
	online map[uint32]*PlayerActor
	byName map[string]*PlayerActor
	mu     sync.RWMutex
}

func NewWorld() *World {
	return &World{
		online: map[uint32]*PlayerActor{},
		byName: map[string]*PlayerActor{},
	}
}

// Register 上线注册。
// 权威键是 State.UID / State.Name；不在此处写 PlayerActor.UID，避免注册表写锁内改动业务字段。
// PlayerActor.UID 由 handler 构造 actor 时显式赋值，World 不负责回填。
func (w *World) Register(a *PlayerActor) {
	if a == nil || a.State == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.online[a.State.UID] = a
	w.byName[a.State.Name] = a
}

// Unregister 下线清理。找不到 uid 时静默返回。
func (w *World) Unregister(uid uint32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if a, ok := w.online[uid]; ok {
		if a.State != nil {
			delete(w.byName, a.State.Name)
		}
		delete(w.online, uid)
	}
}

// ByUID 按 uid 查在线 actor，找不到返回 nil。
func (w *World) ByUID(uid uint32) *PlayerActor {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.online[uid]
}

// ByName 按角色名查在线 actor，找不到返回 nil。
func (w *World) ByName(name string) *PlayerActor {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.byName[name]
}

// AllOnline 返回在线 actor 快照，供频道广播/组队匹配等需要遍历的场景使用。
func (w *World) AllOnline() []*PlayerActor {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]*PlayerActor, 0, len(w.online))
	for _, a := range w.online {
		out = append(out, a)
	}
	return out
}