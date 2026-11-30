package fs2server

import (
	"sync"
	"time"
)

// 组队层（P2 第一步：通用组队，杀劫投票在 Task 15 复用 Team.Pending / Team.mu）。
//
// 数据结构：
//
//	TeamMember  队伍面板里展示的一个成员快照（名字/等级/门派/坐标）。
//	Team        一个队伍：成员表 + 待审批邀请表（Pending，key=申请方 uid）。
//	TeamManager 队伍注册表：Teams（按队伍 id）+ ByUID（按 uid 反查队伍）。
//
// 并发约定（重要，避免死锁）：
//
//	两把锁：
//	  - tm.mu    只保护 Teams / ByUID 两张注册表 map，以及 tm.nextID。
//	  - team.mu  只保护单个队伍的 Members / Pending 内部状态。
//
//	  全局锁顺序：先 tm.mu，后 team.mu —— 但**绝不嵌套**。
//	  任何时刻持有 team.mu 时，tm.mu 必须已经释放；反过来同理。
//
//	  因此每个 handler 都写成三段式：
//	    1) tm.mu 下只做查表（拿 *Team 指针），立刻释放 tm.mu；
//	    2) team.mu 下改 Members / Pending，改完立刻释放 team.mu；
//	    3) 需要更新注册表时**另起一次** tm.mu，不嵌套。
//
//	  反面教材（brief 原始写法，已修）：HandleAccept 持有 team.mu 时调用
//	  HandleJoin，而 HandleJoin 又要 team.mu —— sync.Mutex 不可重入，
//	  同一 goroutine 二次 Lock 即死锁。

// TeamMember 是队伍成员表的一项。
// Level 用 uint32 而非 brief Interfaces 声明里的 int32：PlayerState.Level 就是
// uint32，保留原类型免去每处 uint32↔int32 转换（Step 3 实现为权威）。
type TeamMember struct {
	UID     uint32
	Name    string
	Level   uint32
	School  int32
	SceneID int32
	X, Y    float32
}

// Team 是一个队伍的运行时容器。
type Team struct {
	ID        uint32
	LeaderUID uint32
	Members   map[uint32]*TeamMember
	// Pending 是待审批的加入/邀请请求队列：key=申请方 uid，value=请求过期时间。
	// 杀劫投票（Task 15）会复用同一张表表达"某 uid 是否投过票"。
	Pending map[uint32]time.Time
	mu      sync.Mutex // 保护本队伍内部（组队是集中事件，锁粒度小）
}

// TeamManager 是队伍注册表。
//
// 字段命名：brief 原本要求导出字段 `Teams` / `ByUID`，但 Go 不允许 struct 字段与
// 同名方法并存，而 brief Step 1 的测试又要求 `tm.ByUID(uid)` 是函数调用
// （与 World 的 byName/ByName 同一处理方式，见 Task 12）。
// 因此 map 用非导出字段 `teams` / `byUID`，对外访问统一走 `ByUID(uid)` 方法，
// 内部逻辑走 `teamOf(uid)`。
type TeamManager struct {
	teams map[uint32]*Team // 队伍 id → 队伍
	byUID map[uint32]*Team // 成员 uid → 所在队伍
	World *World
	// Cfg 是 *proto.RpcConfig，这里声明成 interface{} 以避免根包反向依赖
	// proto / handlers（handlers 已经 import fs2server）。handler 层做封包时
	// 自己持有真实的 *proto.RpcConfig，从这里取回后类型断言即可。
	Cfg    interface{}
	nextID uint32
	mu     sync.Mutex // 只在查/改注册表时锁，绝不与 team.mu 嵌套持有
}

// TeamMaxSize 队伍上限。客户端硬编码 5 人，服务端同样校验。
const TeamMaxSize = 5

// TeamInviteTimeout 邀请/加入请求的默认有效期。
// 当前 handler 只做"加入即生效"的免审批流，超时清扫由后续任务实现；
// 常量先在此声明，避免散落魔法数字。
const TeamInviteTimeout = 30 * time.Second

func NewTeamManager(w *World, cfg interface{}) *TeamManager {
	return &TeamManager{
		teams:  map[uint32]*Team{},
		byUID:  map[uint32]*Team{},
		World:  w,
		Cfg:    cfg,
		nextID: 1,
	}
}

// teamOf 在 tm.mu 下按 uid 反查队伍，返回指针后立即释放锁。
// 所有需要"先查表后操作队伍"的 handler 都从这里开始。
func (tm *TeamManager) teamOf(uid uint32) *Team {
	tm.mu.Lock()
	t := tm.byUID[uid]
	tm.mu.Unlock()
	return t
}

// teamMemberOf 取 uid 对应的 TeamMember 快照（Level/School/SceneID 等）。
// 返回 nil 表示该 uid 不在线或没有 PlayerState。
// 读 a.State.* 发生在 tm.mu / team.mu 之外，与其他 handler 对 PlayerState 的读法一致。
//
// X/Y 这里留 0：PlayerState 目前只持久化 server_id（migrate.go 的 "server_id" 列），
// 没有 pos_x/pos_y 字段。坐标由 rpc_server_team_member_pos（fid 362）的 handler
// 在队伍内部单独维护，Task 15+ 接入。
func (tm *TeamManager) teamMemberOf(uid uint32) *TeamMember {
	a := tm.World.ByUID(uid)
	if a == nil || a.State == nil {
		return nil
	}
	return &TeamMember{
		UID:     uid,
		Name:    a.State.Name,
		Level:   a.State.Level,
		School:  a.State.School,
		SceneID: a.State.ServerID,
	}
}

// removeFromRegistry 在 tm.mu 下摘除 uid 的 ByUID 映射；
// 当 destroy 为真时同时销毁整个队伍（队伍已空）。
// 单独抽出来保证"改注册表"这一步永远只持 tm.mu，不与 team.mu 嵌套。
func (tm *TeamManager) removeFromRegistry(team *Team, uid uint32, destroy bool) {
	tm.mu.Lock()
	delete(tm.byUID, uid)
	if destroy {
		delete(tm.teams, team.ID)
	}
	tm.mu.Unlock()
}

// ByUID 按 uid 查它所在的队伍，找不到返回 nil。
// 导出的查询出口：外部读路径统一走这里，不要直接摸 tm.ByUID map。
func (tm *TeamManager) ByUID(uid uint32) *Team {
	return tm.teamOf(uid)
}

// HandleCreate 创建队伍，uid 自己当队长并成为唯一成员。
// 已在任何队伍里的 uid 静默返回 nil（不能同时在两队）。
func (tm *TeamManager) HandleCreate(uid uint32) *Team {
	m := tm.teamMemberOf(uid)
	if m == nil {
		return nil
	}
	tm.mu.Lock()
	if _, ok := tm.byUID[uid]; ok {
		tm.mu.Unlock()
		return nil
	}
	t := &Team{
		ID:        tm.nextID,
		LeaderUID: uid,
		Members:   map[uint32]*TeamMember{uid: m},
		Pending:   map[uint32]time.Time{},
	}
	tm.nextID++
	tm.teams[t.ID] = t
	tm.byUID[uid] = t
	tm.mu.Unlock()
	return t
}

// HandleJoin 让 uid 加入 targetUID 所在的队伍。免审批：直接生效。
//
// 三段式（不嵌套 tm.mu / team.mu）：
//
//  1. tm.mu：确认 uid 自己还没在任何队伍、且 targetUID 有队伍（拿 team 指针）。
//  2. team.mu：校验上限 + 写入 Members。
//  3. tm.mu：复核 ByUID[uid] 是否仍无主；无主才把 ByUID[uid] 指过去，
//     已被别人占到则回滚第 2 步的 Members 写入并返回 false。
//
// 第 3 步的复核是同 uid 并发入队的仲裁点：段 1 只做了"当时无主"的快照判断，
// 同一 uid 的两个 goroutine 可以同时通过段 1、分别写入两队 A/B 的 Members，
// 随后段 3 里**先到的**抢到 ByUID[uid]，**后到的**发现已被占到、回滚自己那队
// 的 Members 并返回 false。这样 ByUID 对每个 uid 始终单值，不会出现"留在两队
// 里、HandleLeave 只能清一个"的幽灵成员。
//
// 若段 3 读到 ByUID[uid] 已经指向 team 自己，说明是**同一支队伍**的并发入队
// （两次 HandleJoin 都通过了段 1）：此时 Members[uid] 已是本队成员，直接返回
// false，不回滚——回滚会把已经生效的成员删掉。
func (tm *TeamManager) HandleJoin(uid, targetUID uint32) bool {
	// 1) tm.mu 下查表，立刻释放
	tm.mu.Lock()
	if _, ok := tm.byUID[uid]; ok {
		tm.mu.Unlock() // 已在其他队
		return false
	}
	team := tm.byUID[targetUID]
	tm.mu.Unlock()
	if team == nil {
		return false
	}

	// 2) team.mu 下改队伍内部状态
	team.mu.Lock()
	if len(team.Members) >= TeamMaxSize {
		team.mu.Unlock()
		return false
	}
	m := tm.teamMemberOf(uid)
	if m == nil {
		team.mu.Unlock()
		return false
	}
	team.Members[uid] = m
	delete(team.Pending, uid) // 加入成功后清掉该 uid 的历史请求
	team.mu.Unlock()

	// 3) 另起 tm.mu 复核并更新注册表
	tm.mu.Lock()
	if occupied := tm.byUID[uid]; occupied != nil {
		tm.mu.Unlock() // 不与 team.mu 嵌套：回滚另起一次锁
		if occupied == team {
			return false // 同队并发入队，已经是本队成员
		}
		// 并发下已被别的队伍占到：回滚第 2 步写入的成员。
		team.mu.Lock()
		delete(team.Members, uid)
		delete(team.Pending, uid)
		team.mu.Unlock()
		return false
	}
	tm.byUID[uid] = team
	tm.mu.Unlock()
	return true
}

// HandleLeave 让 uid 退出当前队伍。
// 队长退出时把队长位转给任意一名剩余成员；队伍变空则整队销毁。
func (tm *TeamManager) HandleLeave(uid uint32) {
	team := tm.teamOf(uid)
	if team == nil {
		return
	}
	team.mu.Lock()
	delete(team.Members, uid)
	empty := len(team.Members) == 0
	if !empty && team.LeaderUID == uid {
		// 转让队长：取任意一名剩余成员（map 迭代序不固定，队伍内成员等价）
		for mUID := range team.Members {
			team.LeaderUID = mUID
			break
		}
	}
	team.mu.Unlock()

	if empty {
		tm.removeFromRegistry(team, uid, true)
		return
	}
	tm.removeFromRegistry(team, uid, false)
}

// HandleAccept 队伍成员 fromUID 批准 targetUID 的加入请求。
//
// 死锁修复：先 team.mu 下只删 Pending 并释放，再**单独**调 HandleJoin。
// brief 的原始写法是在持有 team.mu 时调 HandleJoin，而 HandleJoin 第 2 步
// 又要 team.mu（同一个 team 对象）→ sync.Mutex 不可重入 → 死锁。
// 现在两条路径都是"team.mu 内不外调任何其他 handler"。
func (tm *TeamManager) HandleAccept(fromUID, targetUID uint32) bool {
	team := tm.teamOf(fromUID)
	if team == nil {
		return false
	}
	team.mu.Lock()
	delete(team.Pending, targetUID)
	team.mu.Unlock()
	// 实际入队走 HandleJoin 的完整校验（上限、是否已在队、是否在线）
	return tm.HandleJoin(targetUID, fromUID)
}

// HandleRefuse 队伍成员 fromUID 拒绝 targetUID 的加入请求。
// 与 HandleAccept 同样不嵌套：删完 Pending 即返回，不外调任何 handler。
func (tm *TeamManager) HandleRefuse(fromUID, targetUID uint32) {
	team := tm.teamOf(fromUID)
	if team == nil {
		return
	}
	team.mu.Lock()
	delete(team.Pending, targetUID)
	team.mu.Unlock()
}
