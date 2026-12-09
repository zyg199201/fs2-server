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
//
// 场景注册表（Task 17 起）：
//   - scenes     sceneID -> *Scene，场景自身的运行时容器仍由 Scene 文件管理
//   - uidScene   State.UID -> sceneID，"发言者所在场景"的唯一索引
//
// 两张表都只用 w.mu 保护，与 online/byName 同一把锁，遵守"注册表一把锁"的约定。
// 业务状态（成员进出、位置）仍不在此处串行化 —— Scene 无锁，
// Enter/Leave/OnMove 由调用方按场景调度路径串行调用（见 scene.go 文件头）。
type World struct {
	online   map[uint32]*PlayerActor
	byName   map[string]*PlayerActor
	scenes   map[int32]*Scene
	uidScene map[uint32]int32
	mu       sync.RWMutex
}

func NewWorld() *World {
	return &World{
		online:   map[uint32]*PlayerActor{},
		byName:   map[string]*PlayerActor{},
		scenes:   map[int32]*Scene{},
		uidScene: map[uint32]int32{},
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
	// 下线同时清掉场景索引，避免 uidScene 残留指向已离线玩家。
	// 注意：这里只删索引，不调 Scene.Leave（Leave 会走广播路径，不能在注册表锁内做）。
	// 成员表的实际移除仍由场景调度路径负责 —— 目前全库无 LeaveScene 调用方，
	// 场景成员清理由后续接登录/下线流程的任务补齐（同 Task 13 遗留的 Out 侧退出分支）。
	delete(w.uidScene, uid)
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

// RegisterScene 注册一个场景。同 ID 已存在时返回 false 且不覆盖。
//
// 顺手把 s.World 指向本 World：Scene.Broadcast 靠它回 World.ByUID 找 actor，
// 注册路径上统一回填可以让调用方不必记得手工设置 Scene.World。
func (w *World) RegisterScene(s *Scene) bool {
	if w == nil || s == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, dup := w.scenes[s.ID]; dup {
		return false
	}
	// 显式指定过 World 的场景不覆盖；未指定则回填。
	// Scene.Broadcast/sendToActor 靠它回 World.ByUID 找 actor，World 为 nil 时
	// 所有场景广播都会被静默丢弃（S0-8 单向可见的根因类问题）。
	if s.World == nil {
		s.World = w
	}
	w.scenes[s.ID] = s
	return true
}

// SceneOfID 按 ID 查场景，找不到返回 nil。
func (w *World) SceneOfID(sceneID int32) *Scene {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.scenes[sceneID]
}

// JoinScene 把 actor 加入指定场景，先落 uidScene 索引再调 Scene.Enter。
// 索引键统一 State.UID（Task 12 I1 fix 后的权威键），不读冗余字段 a.UID。
// actor 非法时静默返回。
//
// **懒创建（S0-8）**：生产启动流程从不调 RegisterScene，原实现里
// `SceneOfID` 恒为 nil 直接 return —— 即"场景成员表根本不存在"，两个账号
// 因此永远看不到彼此。这里在场景缺失时就地创建并注册，注册失败（并发下
// 他人先建）则回查一次。这是让 Enter/Leave/移动广播真正生效的前提。
//
// Enter 在锁外调用：它内部会走广播路径，不能在 w.mu 临界区内做业务派发。
func (w *World) JoinScene(sceneID int32, a *PlayerActor, x, y float32) {
	if w == nil || a == nil || a.State == nil {
		return
	}
	s := w.SceneOfID(sceneID)
	if s == nil {
		// 懒创建：显式带上 World（不能只依赖 RegisterScene 回填，见其注释；
		// S0-8 真机曾出现"先登录者看不到后登录者"——广播因 World 缺失被丢弃）。
		s = &Scene{ID: sceneID, Members: map[uint32]*SceneMember{}, World: w}
		if !w.RegisterScene(s) {
			// 并发下别的 goroutine 先注册了：回查权威实例。
			s = w.SceneOfID(sceneID)
			if s == nil {
				return
			}
		}
	}
	w.mu.Lock()
	w.uidScene[a.State.UID] = sceneID
	w.mu.Unlock()
	s.Enter(a, x, y)
}

// LeaveScene 把 uid 移出其所在场景：先调 Scene.Leave 再删索引。
// Leave 在锁外调用，同 JoinScene 的理由。
func (w *World) LeaveScene(uid uint32) {
	if w == nil {
		return
	}
	w.mu.RLock()
	sceneID, ok := w.uidScene[uid]
	w.mu.RUnlock()
	if !ok {
		return
	}
	if s := w.SceneOfID(sceneID); s != nil {
		s.Leave(uid)
	}
	w.mu.Lock()
	delete(w.uidScene, uid)
	w.mu.Unlock()
}

// SceneOf 查某 uid 当前所在场景；未加入任何场景返回 nil。
// 这是聊天层"只广播给同场景"的唯一入口。
func (w *World) SceneOf(uid uint32) *Scene {
	w.mu.RLock()
	sceneID, ok := w.uidScene[uid]
	w.mu.RUnlock()
	if !ok {
		return nil
	}
	return w.SceneOfID(sceneID)
}
