package fs2server

import (
	"encoding/binary"
	"log"
	"sync"
)

// 场景同步层（P1 + S0-8）。
//
// 职责：维护"某个场景内当前有哪些角色"的成员表，以及成员位置的视野过滤。
// 不做 RPC 封包——rpc_server_update_player / rpc_server_update_status 之类的具体
// 报文由 handler 层封装；进入 / 离开 / 移动这类由 C++ 实现的原始 pid 帧
// （17 add_player、82 player_info、41 del_char、30 move）在本文件用最小手拼帧发出。
//
// 并发约定（S0-8 修订）：原先要求"由场景调度路径串行调用"，但登录 spawnActor
// （各连接 goroutine 并发）与移动 HandleMove 实际都会并发进入，因此 Scene 自带
// 一把 mu 保护 Members；锁内只做 map 读写与 uid 快照，锁外再向各 actor 的 Out
// 非阻塞投递，避免持锁做 channel 发送。锁顺序：s.mu 内不取 World.mu。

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
	mu      sync.Mutex // 保护 Members；零值可用，字面量构造的旧测试无需改动
}

// VisionRadius 视野半径（米 / 游戏世界单位）。
// 超过该距离的其他成员不接收移动推送。
const VisionRadius float32 = 200.0

// VisibleIn 判断以 (x,y) 为观察点时，成员 om 是否落在视野内（含边界，<=）。
// 单独抽成函数：让"200 米"这条 P1 验收公式可被单测直接覆盖。
func VisibleIn(om *SceneMember, x, y float32) bool {
	if om == nil {
		return false
	}
	dx := om.X - x
	dy := om.Y - y
	return dx*dx+dy*dy <= VisionRadius*VisionRadius
}

// Enter 把 actor 加入场景，并把新角色推给同场景其他人。
//
// 广播序列（每条都经 Broadcast 发给除自己外的成员）：
//
//	290 rpc_client_player_detail_info —— 先建 player_prop_cache（uid->icon），
//	    否则他人客户端 add_player 拿不到映射会生成不可见实体（与登录同坑）；
//	17  rpc_client_add_player         —— 真正把角色实体加进场景；
//	82  rpc_client_player_info        —— 名字/称号。
func (s *Scene) Enter(a *PlayerActor, x, y float32) {
	if a == nil || a.State == nil {
		return
	}
	s.mu.Lock()
	if s.Members == nil {
		s.Members = map[uint32]*SceneMember{}
	}
	s.Members[a.UID] = &SceneMember{
		UID: a.UID, Name: a.State.Name, X: x, Y: y, Scene: s,
	}
	memberCount := len(s.Members)
	s.mu.Unlock()

	// 诊断：World 缺失会让下面所有广播被 sendToActor 静默丢弃（S0-8 单向可见根因类）。
	if s.World == nil {
		log.Printf("scene: 警告 uid=%d 进入 scene=%d 但 Scene.World=nil，广播将被丢弃", a.UID, s.ID)
	} else if memberCount > 1 {
		log.Printf("scene: uid=%d 进入 scene=%d，向 %d 名在场玩家广播", a.UID, s.ID, memberCount-1)
	}

	for _, pkt := range buildSceneAddPackets(a, x, y) {
		s.Broadcast(a, a.UID, pkt)
	}
}

// Leave 把 uid 移出场景，并通知同场景其他人移除该角色。
// 移除包用 pid=41 rpc_client_del_char（msg_del_char_s{charid} 单字段，
// 见 embed/rpc.cfg:41）；这是客户端 C++ 侧的角色移除命令。
func (s *Scene) Leave(uid uint32) {
	s.mu.Lock()
	m := s.Members[uid]
	if m != nil {
		delete(s.Members, uid)
	}
	s.mu.Unlock()
	if m == nil {
		return
	}
	s.Broadcast(nil, uid, buildSceneDelCharPacket(uid))
}

// OnMove 更新成员位置，并按视野过滤推送给同场景其他人。
// 不在场景内的 uid 静默忽略（例如移动包晚于 Leave 到达）。
func (s *Scene) OnMove(uid uint32, x, y float32) {
	s.moveAndBroadcast(uid, x, y)
}

// BroadcastMove 与 OnMove 等价（保留历史导出名，供旧调用方使用）。
func (s *Scene) BroadcastMove(uid uint32, x, y float32) {
	s.moveAndBroadcast(uid, x, y)
}

// moveAndBroadcast 是 OnMove / BroadcastMove 的共同实现：
// 锁内更新坐标并抓取"新位置 200 米内"的其他 uid 快照，锁外再投递移动帧。
func (s *Scene) moveAndBroadcast(uid uint32, x, y float32) {
	s.mu.Lock()
	m, ok := s.Members[uid]
	if !ok {
		s.mu.Unlock()
		return
	}
	ox, oy := m.X, m.Y
	m.X, m.Y = x, y
	var targets []uint32
	for otherUID, om := range s.Members {
		if otherUID == uid {
			continue
		}
		if !VisibleIn(om, x, y) {
			continue
		}
		targets = append(targets, otherUID)
	}
	s.mu.Unlock()

	// pid=30 rpc_client_move（msg_player_move_s{id, cur_pos, mov_pos}），
	// cur_pos/mov_pos 为 (x<<16)|y 的打包格坐标，见 docs/重登录位置还原方案.md:30。
	// 若真机验证发现移动端应使用 35 rpc_client_walk，只需改这里的 pid。
	pkt := buildSceneMovePacket(uid, packPos(int32(ox), int32(oy)), packPos(int32(x), int32(y)))
	for _, otherUID := range targets {
		s.sendToActor(otherUID, pkt)
	}
}

// Broadcast 把已打包好的报文 pkt 转发给同场景内、除 excludeUID 外的所有成员。
// 这是 handler 层（聊天等）与场景自身（进入/离开）的通用广播出口：
// 不解析、不封包，只做"按成员表投递"。
//
// 锁内只抓 uid 快照，锁外 World.ByUID + 非阻塞投递；Out 满则丢弃。
func (s *Scene) Broadcast(_ *PlayerActor, excludeUID uint32, pkt []byte) {
	if s == nil || len(pkt) == 0 {
		return
	}
	s.mu.Lock()
	uids := make([]uint32, 0, len(s.Members))
	for uid := range s.Members {
		if uid == excludeUID {
			continue
		}
		uids = append(uids, uid)
	}
	s.mu.Unlock()

	for _, uid := range uids {
		s.sendToActor(uid, pkt)
	}
}

// sendToActor 把一帧非阻塞投递到目标 actor 的 Out（Out 满丢弃）。
// 失败分支打日志：真机"看不到某人"时能据此判断是 actor 不在线还是 Out 满。
func (s *Scene) sendToActor(uid uint32, pkt []byte) {
	if s == nil || s.World == nil || len(pkt) == 0 {
		return
	}
	target := s.World.ByUID(uid)
	if target == nil {
		log.Printf("scene: 广播丢弃 uid=%d（actor 不在线）", uid)
		return
	}
	if target.Out == nil {
		log.Printf("scene: 广播丢弃 uid=%d（Out 为 nil）", uid)
		return
	}
	pid := uint32(0)
	if len(pkt) >= 4 {
		pid = binary.LittleEndian.Uint32(pkt[:4])
	}
	// 走 SendOut：actor 关闭后返回 false 而不是向已关闭 channel 发送 panic
	//（审查 P1-2 —— 这里是全仓最高频的发送点，真机已崩过一次）。
	if !target.SendOut(pkt) {
		log.Printf("scene: 广播丢弃 uid=%d（Out 已满或 actor 已关闭） pid=%d", uid, pid)
		return
	}
	// 投递成功日志：真机"看不到某人"时用它确认帧确实进了目标 actor 的 Out。
	// 移动(30)是每帧都走的最高频包，100 人在线可达上千行/秒（审查 P2-4），
	// 因此默认跳过 30，只保留 17/41/290/82 这类低频关键包。
	if pid != 30 { // 30 = rpc_client_player_move（移动广播，最高频）
		log.Printf("scene: 广播投递 uid=%d pid=%d", uid, pid)
	}
}

// memberSnapshot 返回成员快照（copy），供登录补推等只读遍历使用，
// 避免调用方直接摸 Members 与并发写冲突。
func (s *Scene) memberSnapshot() []SceneMember {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	out := make([]SceneMember, 0, len(s.Members))
	for _, m := range s.Members {
		if m != nil {
			out = append(out, *m)
		}
	}
	s.mu.Unlock()
	return out
}

// buildSceneAddPackets 构造"让其他客户端看见某角色"的帧序列：290 -> 17 -> 82。
// 290 必须先发（建 player_prop_cache），否则 17 会生成不可见实体。
//
// 只读取 State 中登录后不可变的 Icon / Name（避免跨 goroutine 读 Level 等
// 可能变化的字段）；290 的 grade/school/jingjie 取安全缺省，仅用于建立
// uid->icon 映射，真正的详情由该角色自己的登录链路下发。
//
// ⚠️ 这里的 detail_version **必须是 0**（不能传 PlayerDetailVersion）：
// 这是"占位"详情，grade=1、school/jingjie=1 都是假值。客户端
// get_player_prop 只在 `占位.version < 339 里成员的 version` 时才发 315 重取，
// 占位填 1 会让它认定缓存已是最新，队伍面板永远显示占位数据（头像白块）。
// 0 < PlayerDetailVersion(1) 才能把客户端推去拉真详情（315→290）。
func buildSceneAddPackets(a *PlayerActor, x, y float32) [][]byte {
	if a == nil || a.State == nil {
		return nil
	}
	st := a.State
	uid := int32(st.UID)
	icon := st.Icon
	if icon == 0 {
		icon = defaultIcon
	}
	name := st.Name
	return [][]byte{
		BuildPlayerDetail(uid, icon, 0, 1, name, "", "", 0, 1),
		BuildAddPlayer(uid, icon, packPos(int32(x), int32(y)), 1),
		BuildPlayerInfo(uid, name),
	}
}

// buildSceneDelCharPacket 构造 pid=41 rpc_client_del_char：[pid][charid]。
func buildSceneDelCharPacket(uid uint32) []byte {
	return buildDelCharPacketByID(int32(uid))
}

// buildDelCharPacketByID 是 41 的按实体 id 版本（副本内动态 NPC 也走这条）。
func buildDelCharPacketByID(id int32) []byte {
	p := u32LE(41)
	return append(p, i32LE(id)...)
}

// buildSceneMovePacket 构造 pid=30 rpc_client_move：[pid][id][cur_pos][mov_pos]。
func buildSceneMovePacket(uid uint32, curPos, movPos int32) []byte {
	p := u32LE(30)
	p = append(p, i32LE(int32(uid))...)
	p = append(p, i32LE(curPos)...)
	return append(p, i32LE(movPos)...)
}
