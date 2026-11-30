package fs2server

// 场景同步层（P1）。
//
// 职责：维护"某个场景内当前有哪些角色"的成员表，以及成员位置的视野过滤。
// 不做协议封包——rpc_server_update_player / rpc_server_update_status 之类的具体
// 报文由 Task 14 起的 handler 层封装，本文件只提供结构与公式。
//
// 并发约定：Scene 不加锁。Enter / Leave / OnMove 必须由场景的调度路径串行调用
// （例如经目标 actor 的 In channel 投递，或在场景自己的 goroutine 里处理）。
// 这与"零并行锁"的整体设计一致：业务状态写入始终串行化到单个 goroutine。

// SceneMember 是场景成员表的一项：某角色在场景内的位置 + 场景回指。
// Name 冗余一份，避免广播时需要再回 World 查 actor。
type SceneMember struct {
	UID   uint32
	Name  string
	X, Y  float32
	Scene *Scene
}

// Scene 是一个场景的运行时容器。
type Scene struct {
	ID      int32
	Members map[uint32]*SceneMember
	World   *World
}

// VisionRadius 视野半径（米 / 游戏世界单位）。
// 超过该距离的其他成员不接收移动推送。
const VisionRadius float32 = 200.0

// VisibleIn 判断以 (x,y) 为观察点时，成员 om 是否落在视野内（含边界，<=）。
// 单独抽成函数：让"200 米"这条 P1 验收公式可被单测直接覆盖，不必依赖占位的 broadcast。
func VisibleIn(om *SceneMember, x, y float32) bool {
	if om == nil {
		return false
	}
	dx := om.X - x
	dy := om.Y - y
	return dx*dx+dy*dy <= VisionRadius*VisionRadius
}

// Enter 把 actor 加入场景。
func (s *Scene) Enter(a *PlayerActor, x, y float32) {
	if a == nil || a.State == nil {
		return
	}
	s.Members[a.UID] = &SceneMember{
		UID: a.UID, Name: a.State.Name, X: x, Y: y, Scene: s,
	}
	// 广播给同场景其他人：新成员进入
	s.BroadcastEnterLeave(a.UID, a.State.Name, true)
}

// Leave 把 uid 移出场景。找不到时静默返回。
func (s *Scene) Leave(uid uint32) {
	m := s.Members[uid]
	if m == nil {
		return
	}
	name := m.Name
	delete(s.Members, uid)
	s.BroadcastEnterLeave(uid, name, false)
}

// OnMove 更新成员位置，并按视野过滤推送给同场景其他人。
// 不在场景内的 uid 静默忽略（例如移动包晚于 Leave 到达）。
func (s *Scene) OnMove(uid uint32, x, y float32) {
	m, ok := s.Members[uid]
	if !ok {
		return
	}
	m.X, m.Y = x, y
	// 视野过滤：仅推给 200 米内其他人
	s.BroadcastMove(uid, x, y)
}

// BroadcastEnterLeave 占位：新成员进入 / 离开时的广播。
// 由 handler 层实现实际协议封装，此处仅演示结构。
func (s *Scene) BroadcastEnterLeave(uid uint32, name string, entering bool) {
	_ = uid
	_ = name
	_ = entering
}

// BroadcastMove 占位：把 (x,y) 推送给 200 米内的其他成员。
// 视野过滤公式已生效（VisibleIn）；实际报文由 handler 层封装（rpc_server_update_player）。
func (s *Scene) BroadcastMove(uid uint32, x, y float32) {
	m := s.Members[uid]
	if m == nil {
		return
	}
	// 只给 200 米内的其他成员推送移动包
	for otherUID, om := range s.Members {
		if otherUID == uid {
			continue
		}
		if !VisibleIn(om, x, y) {
			continue
		}
		// 由 handler 层封装具体协议（rpc_server_update_player）
	}
}

// Broadcast 把已打包好的报文 pkt 转发给同场景内、除 excludeUID 外的所有成员。
//
// 这是 handler 层的通用广播出口：不解析、不封包，只做"按成员表投递"。
// 通过 World.ByUID 找到成员对应的 actor，向 Out 非阻塞投递；Out 满则丢弃，
// 避免阻塞 actor goroutine（与 handlers.Send 的丢弃策略一致）。
//
// SceneMember 只存 UID（不存 *PlayerActor），这样成员表持有的是不可变快照，
// actor 的生命周期仍由 World + 连接层管理。
//
// 导出（Task 17）：handlers 是独立子包，调不到未导出的 broadcast，
// 聊天层的场景广播走这里。sender 参数保留但不使用，签名与调用方约定一致。
func (s *Scene) Broadcast(_ *PlayerActor, excludeUID uint32, pkt []byte) {
	if s == nil || s.World == nil || len(pkt) == 0 {
		return
	}
	for otherUID := range s.Members {
		if otherUID == excludeUID {
			continue
		}
		target := s.World.ByUID(otherUID)
		if target == nil || target.Out == nil {
			continue
		}
		select {
		case target.Out <- pkt:
		default:
			// Out 满时丢弃（避免阻塞 actor goroutine）
		}
	}
}
