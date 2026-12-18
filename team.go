package fs2server

import (
	"sort"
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

// PlayerDetailVersion 是"玩家详情版本号"，对应 339 成员槽位的 detail_version
// 与 290 msg_player_detail_prop_s 的 detail_version。
//
// 为什么必须非 0（真机 bug 根因，2026-12-04）：客户端
// game/character/player_prop_cache.lua.dec 的 get_player_prop 规则是
//
//	if not prop then 发315
//	elseif version and (prop.detail_version < version or version < 0) then 发315 end
//	if prop then callback(prop) end          -- 有缓存就直接拿缓存渲染
//
// 而进场景时 scene.go 会给周围玩家推一帧**占位 290**（grade=1、icon 取 st.Icon
// 但 school/jingjie 是占位值），其 detail_version 由 login.go 手写为 0。
// 服务端此前把 339 的 detail_version 也恒填 0 —— 于是 `0 < 0` 为假，客户端
// 认定缓存"已是最新"，**永不发 315**，队伍面板永远拿占位数据渲染：
// fchar:set_resid(占位值) → 白块，名字/等级空白。
//
// 填 1 > 占位 0，强制客户端在打开面板时走一次 315 拉真数据（315→290 已在
// handlers/player_detail.go 实现）。成员信息将来若有"改名/转职"等需要刷新的
// 场景，把这里改成单调递增计数器即可（必须只增不减，否则客户端不回退刷新）。
const PlayerDetailVersion int32 = 1

// PlayerPartsWeapon 是 290/17 里 parts_weapon 字段的取值。
//
// 为什么不能是 0（真机 bug 根因，2026-12-04）：客户端
// game/net/scene.lua.dec rpc_client_player_detail_info 的判断是
//
//	if p and p.set_part_type ~= nil and player_prop.parts_weapon then
//	    p.set_part_type(p, 1, player_prop.parts_weapon, true)
//
// Lua 里 **0 也是真值**，所以服务端发 0 会真的调用 set_part_type(1, 0, true)，
// 把角色第 1 层外观换成不存在的"0 号外观"。表现：模型资源确实被读盘加载了
// （resource/character/<icon>/stand.*.fsi 有 atime），但整个角色画成纯白块
// —— 队伍成员格、玩家信息头像、好友列表头像全白即此。
//
// 1 是客户端自己的缺省值：同文件 rpc_client_char_parts_equip_prop 里写明
// `if weapon == nil then weapon = 1 end`。发 1 等于"用默认外观层"。
const PlayerPartsWeapon int32 = 1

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
	// State 是成员状态，对应客户端 member_t.state（S1-4）：
	// 0=正常，-1=临时离队（客户端叫 templeave）。客户端只有在看到 -1 成员时
	// 才会在开小地图时请求 362 位置，所以组队战斗期间正常成员不得置 -1。
	State int32
	// Pos 是客户端头像格槽位（0..4），对应 member_t.pos。客户端
	// teampanel.lua.dec 按 `member_windows[member.pos+1]` 落位，所以槽位必须在
	// 队伍生命周期内**固定不漂移**：入队取最小空槽、退队释放该槽、其余成员不重排。
	Pos int32
}

// 成员状态取值（对齐客户端 member_t.state）。客户端不识别 0/-1 以外的值。
const (
	TeamMemberNormal    = 0  // 正常
	TeamMemberTempLeave = -1 // 临时离队（templeave）
)

// Team 是一个队伍的运行时容器。
type Team struct {
	ID        uint32
	LeaderUID uint32
	Members   map[uint32]*TeamMember
	// Name/MainType/SubType 是 348 create_team_with_info 的建队参数，
	// 339 Snapshot 原样回显；347 建队为空串/0（客户端只在标题处展示名字）。
	Name     string
	MainType int32
	SubType  int32
	// Lineup 队伍当前阵法 id（0 = 无阵法，1001..1006，见 zhenfa_config.go）。
	// 只有队长能改（1072），339 Snapshot 下发；建队时继承队长玩家默认阵法。
	Lineup int32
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

	// flyMu/flying 记录"正在飞行中的 uid"。
	//
	// 为什么必须由服务端跟踪（真机 bug 2026-12-07，uid=100003 卡在 549,195）：
	// 客户端飞行时会按飞行轨迹自行移动，而 followDrive 在队长停下且距离 > 12 格时
	// 每 400ms 下发一帧 30（强制位移到队长格）+ 494（让客户端开始寻路）。
	// 这两者会反复打断飞行：角色既到不了服务端指定点，也飞不完，
	// 表现为"降落之后一直卡在 549,195"（实测 210 秒内下发 328 帧 warp）。
	//
	// 客户端自己就把飞行与跟随视为互斥（panel/team/return_team_panel.lua.dec:46/82
	// 用 is_flying 判断后才允许归队），服务端必须同样遵守。
	//
	// 单独一把锁：不进 tm.mu，避免跟随的 400ms 高频检查与队伍增删互相拖慢。
	flyMu  sync.RWMutex
	flying map[uint32]bool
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
// SceneID 取 State.SceneID（场景 id，如 1001）：旧实现误取 ServerID（服务器/分线号），
// 快照里永远是 0 或分线号，341 位置广播与队伍面板拿不到真实场景。
// X/Y 取入队时刻的权威格坐标，之后由 UpdateMemberPos 随移动刷新——若这里留 0，
// 入队后未移动的成员在 341 里就画在地图 (0,0)，看起来就是"小地图看不到队友"。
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
		SceneID: a.State.SceneID,
		X:       float32(a.State.PosX),
		Y:       float32(a.State.PosY),
	}
}

// UpdateMemberPos 把玩家最新场景/格坐标回写进队伍成员快照（S0-5）。
// 341 位置广播与队伍面板读的是 TeamMember，移动后不同步就会"地图上走了、队友
// 面板里还停在原地"。沿用本文件的三段式：tm.mu 下只取队伍指针并立刻释放，
// 再在 team.mu 下改成员，两把锁不嵌套。
// 不在队伍、或并发退队导致 Members 里已无该 uid 时静默返回——移动是高频路径，
// 缺队伍不是异常。
func (tm *TeamManager) UpdateMemberPos(uid uint32, scene, x, y int32) {
	team := tm.teamOf(uid)
	if team == nil {
		return
	}
	team.mu.Lock()
	if m := team.Members[uid]; m != nil {
		m.SceneID = scene
		m.X, m.Y = float32(x), float32(y)
	}
	team.mu.Unlock()
}

// RefreshMember 用玩家当前 State 刷新队伍成员快照（第二批重登同步）。
// 名字/等级/门派/场景/坐标都可能随重登或转职变化，339 读的是 TeamMember，
// 不刷新就会让队友看到旧名字/旧坐标。三段式：锁外读 State，team.mu 下写成员。
func (tm *TeamManager) RefreshMember(uid uint32) bool {
	a := tm.World.ByUID(uid)
	if a == nil || a.State == nil {
		return false
	}
	st := a.State
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	m := team.Members[uid]
	if m != nil {
		m.Name = st.Name
		m.Level = st.Level
		m.School = st.School
		m.SceneID = st.SceneID
		m.X, m.Y = float32(st.PosX), float32(st.PosY)
	}
	team.mu.Unlock()
	return m != nil
}

// MemberPos 返回 uid 在队伍里的头像槽位（0..4，退队不重排）。
// 不在队伍返回 ok=false。
func (tm *TeamManager) MemberPos(uid uint32) (int32, bool) {
	team := tm.teamOf(uid)
	if team == nil {
		return 0, false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if m := team.Members[uid]; m != nil {
		return m.Pos, true
	}
	return 0, false
}

// LeaderUIDOf 返回 uid 所在队伍的队长 uid（不在队伍返回 0）。
// 战斗计算阵法等级用：等级只认队长的，队员自己的熟练不参与。
func (tm *TeamManager) LeaderUIDOf(uid uint32) uint32 {
	team := tm.teamOf(uid)
	if team == nil {
		return 0
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	return team.LeaderUID
}

// LineupForMember 返回 uid 所在队伍的阵法 id（0 = 无阵法/不在队伍）。
func (tm *TeamManager) LineupForMember(uid uint32) int32 {
	team := tm.teamOf(uid)
	if team == nil {
		return 0
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	return team.Lineup
}

// SetLineup 队长修改队伍阵法；非队长/非法阵 id 返回 false。
// 返回队伍指针供 handler 广播 339（调用方不要持有 tm/team 锁）。
func (tm *TeamManager) SetLineup(uid uint32, lineup int32) (*Team, bool) {
	id := NormalizeLineupID(lineup)
	if id < 0 {
		return nil, false
	}
	if id != 0 {
		if _, ok := LineupCfgOf(id); !ok {
			return nil, false
		}
	}
	team := tm.teamOf(uid)
	if team == nil {
		return nil, false
	}
	team.mu.Lock()
	if team.LeaderUID != uid {
		team.mu.Unlock()
		return nil, false
	}
	team.Lineup = id
	team.mu.Unlock()
	return team, true
}

// MemberUIDs 按 pos 0..4 顺序返回队伍成员 uid（S1-5）；uid 不在队伍返回 nil。
// 返回切片的索引就是 pos（客户端 member_windows[pos+1] 落位），是 339/341 共用的
// 唯一序源——不要另起排序，否则头像格与地图蓝点会错位。
func (tm *TeamManager) MemberUIDs(uid uint32) []uint32 {
	team := tm.teamOf(uid)
	if team == nil {
		return nil
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	return team.memberUIDsLocked()
}

// IsLeader 判断 uid 是否是所在队伍的队长。不在队伍返回 false。
// 三段式：tm.mu 下取队伍指针后立刻释放，再在 team.mu 下只读 LeaderUID。
func (tm *TeamManager) IsLeader(uid uint32) bool {
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	is := team.LeaderUID == uid
	team.mu.Unlock()
	return is
}

// LeaderOf 返回 uid 所在队伍的队长 uid（uid 自己不必是队长）。不在队伍返回 0。
// 供战斗队长退出转让后取新队长用；三段式与 IsLeader 同款。
func (tm *TeamManager) LeaderOf(uid uint32) uint32 {
	team := tm.teamOf(uid)
	if team == nil {
		return 0
	}
	team.mu.Lock()
	leader := team.LeaderUID
	team.mu.Unlock()
	return leader
}

// FollowersOf 返回 leaderUID 队伍里**需要跟随**的成员 uid（按 pos 升序）。
// 过滤条件：非队长本人、State == TeamMemberNormal（暂离者不跟随）。
// 队内序复用 memberUIDsLocked（pos 序），与 339/341 同源。
// leaderUID 不在队 / 不是队长 / 无队伍 → nil。
func (tm *TeamManager) FollowersOf(leaderUID uint32) []uint32 {
	team := tm.teamOf(leaderUID)
	if team == nil {
		return nil
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if team.LeaderUID != leaderUID {
		return nil
	}
	var out []uint32
	for _, id := range team.memberUIDsLocked() {
		if id == leaderUID {
			continue
		}
		if m := team.Members[id]; m != nil && m.State == TeamMemberNormal {
			out = append(out, id)
		}
	}
	return out
}

// MemberStateOf 取 uid 的队伍成员状态。ok=false 表示不在任何队伍/不在成员表；
// 只有 ok=true 时返回值才有效（0=正常，-1=暂离）。
func (tm *TeamManager) MemberStateOf(uid uint32) (int32, bool) {
	team := tm.teamOf(uid)
	if team == nil {
		return 0, false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	m := team.Members[uid]
	if m == nil {
		return 0, false
	}
	return m.State, true
}

// AllTeamMemberUIDs 返回当前所有队伍的成员 uid 列表（每队一项），供定时 341
// 推送遍历。遵循本文件的三段式：tm.mu 下只快照队伍指针并立刻释放，再逐个在
// team.mu 下取 memberUIDsLocked()，两把锁**不嵌套**。
func (tm *TeamManager) AllTeamMemberUIDs() [][]uint32 {
	tm.mu.Lock()
	teams := make([]*Team, 0, len(tm.teams))
	for _, t := range tm.teams {
		teams = append(teams, t)
	}
	tm.mu.Unlock()

	out := make([][]uint32, 0, len(teams))
	for _, t := range teams {
		t.mu.Lock()
		ids := t.memberUIDsLocked()
		t.mu.Unlock()
		if len(ids) > 0 {
			out = append(out, ids)
		}
	}
	return out
}

// FollowPair 是一支队伍的"队长 + 需要跟随的成员"快照，供跟随驱动遍历。
type FollowPair struct {
	Leader  uint32
	Members []uint32
}

// AllFollowPairs 返回当前所有队伍的队长与跟随成员（不含暂离者与队长本人）。
// 与 AllTeamMemberUIDs 同款三段式：tm.mu 下只快照队伍指针立刻释放，再逐个在
// team.mu 下读，两把锁**不嵌套**。单人队（只有队长）不返回，避免空转。
func (tm *TeamManager) AllFollowPairs() []FollowPair {
	tm.mu.Lock()
	teams := make([]*Team, 0, len(tm.teams))
	for _, t := range tm.teams {
		teams = append(teams, t)
	}
	tm.mu.Unlock()

	out := make([]FollowPair, 0, len(teams))
	for _, t := range teams {
		t.mu.Lock()
		leader := t.LeaderUID
		var members []uint32
		for _, id := range t.memberUIDsLocked() {
			if id == leader {
				continue
			}
			if m := t.Members[id]; m != nil && m.State == TeamMemberNormal {
				members = append(members, id)
			}
		}
		t.mu.Unlock()
		if leader != 0 && len(members) > 0 {
			out = append(out, FollowPair{Leader: leader, Members: members})
		}
	}
	return out
}

// TeamByID 按队伍 id 取队伍（S1-6 的 339 构造入口按 id 取快照用）；
// 队伍已销毁/不存在返回 nil。
func (tm *TeamManager) TeamByID(id uint32) *Team {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.teams[id]
}

// MemberPositions 返回 uid 所在队伍里**与 sceneID 同场景**成员的格坐标（S1-7）。
// 341 只表达"队友"位置，**不含请求者本人**：本机角色由客户端自己画（跟随镜头），
// 数组里带上自己会让队长的小地图多出一个"自己的蓝点"。
// 顺序与 MemberUIDs / 339 的 members[] 完全一致（队内 pos 升序），
// 341 的 x_array/y_array 按这个顺序成对下发。
// 坐标单位是**格**（与 37/498/494 同口径）：客户端
// panel2/main_ui/smap_panel.lua.dec 的 map_grid_to_window 是
// `kx = x / scene_grid_width` 再乘窗口宽，喂像素值会飞到地图外。
// sceneID <= 0 表示不过滤（调试/单测用）。
func (tm *TeamManager) MemberPositions(uid uint32, sceneID int32) (xs, ys []int32) {
	team := tm.teamOf(uid)
	if team == nil {
		return nil, nil
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	for _, id := range team.memberUIDsLocked() {
		if id == uid {
			continue // 自己是本机角色，客户端自绘；341 只画队友
		}
		m := team.Members[id]
		if m == nil || (sceneID > 0 && m.SceneID != sceneID) {
			continue
		}
		xs = append(xs, int32(m.X))
		ys = append(ys, int32(m.Y))
	}
	return xs, ys
}

// memberUIDsLocked 按 Pos 升序返回成员 uid（调用方必须持 team.mu）。
// 槽位是客户端头像格的落位依据（member_windows[pos+1]），所以排序键是 Pos 而
// 不是 uid：按 uid 排会让"退队后补位"的成员挤到队伍中间，头像格漂移。
// 上限截到 TeamMaxSize：pos 落在 0..4 是硬约束（越界取到 nil 会崩），超编属
// 异常数据，宁可不发多出来的那个。
func (t *Team) memberUIDsLocked() []uint32 {
	ids := make([]uint32, 0, len(t.Members))
	for id := range t.Members {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := t.Members[ids[i]], t.Members[ids[j]]
		if a == nil || b == nil {
			return ids[i] < ids[j]
		}
		if a.Pos != b.Pos {
			return a.Pos < b.Pos
		}
		return ids[i] < ids[j] // 同槽位属异常数据，按 uid 定序保证结果稳定
	})
	if len(ids) > TeamMaxSize {
		ids = ids[:TeamMaxSize]
	}
	return ids
}

// freePosLocked 取 0..TeamMaxSize-1 中最小的未占用槽位（调用方必须持 team.mu）；
// 槽位耗尽返回 -1。槽位由成员自带的 Pos 表达，删成员即释放——不重排其他成员。
func (t *Team) freePosLocked() int32 {
	var used [TeamMaxSize]bool
	for _, m := range t.Members {
		if m != nil && m.Pos >= 0 && int(m.Pos) < TeamMaxSize {
			used[m.Pos] = true
		}
	}
	for i := 0; i < TeamMaxSize; i++ {
		if !used[i] {
			return int32(i)
		}
	}
	return -1
}

// Snapshot 组 339 team_info 的 msg_team_info_t（S1-5）。字段名/顺序按
// embed/rpc.cfg class 48（8 字段）与 member_t class 47（9 字段）逐字对照，
// 不按 map 顺序猜。名字/等级/门派不在这个包里：客户端按成员 uid 发 315 拉 290，
// 故除 uid 外的详情字段一律 0；pos 直接取成员自带槽位（0..4，退队不重排）。
func (tm *TeamManager) Snapshot(team *Team) map[string]interface{} {
	if team == nil {
		return nil
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	ids := team.memberUIDsLocked()
	members := make([]interface{}, 0, len(ids))
	levelSum := int32(0)
	for _, id := range ids {
		m := team.Members[id]
		if m == nil {
			continue
		}
		levelSum += int32(m.Level)
		members = append(members, map[string]interface{}{
			"uid":               int32(id),
			"state":             m.State,
			"pos":               m.Pos,
			"online":            int32(1),            // 能进队伍表的都是在线成员；离线遮罩留给 S4 掉线场景
			"detail_version":    PlayerDetailVersion, // 必须 > 占位 290 的 0，见常量注释
			"fight_summon_icon": int32(0),
			"zhenyuangu":        int32(0),
			"auto_mission":      int32(0),
			"xiaoyaoyou":        int32(0),
		})
	}
	avg := int32(0)
	if len(ids) > 0 {
		avg = levelSum / int32(len(ids))
	}
	return map[string]interface{}{
		"teamid":        int32(team.ID),
		"leader":        int32(team.LeaderUID),
		"average_level": avg,
		"lineup":        team.Lineup,
		"members":       members,
		"name":          team.Name,     // 348 建队参数回显；347 建队为空串
		"mainType":      team.MainType, // 348 建队参数回显
		"subType":       team.SubType,  // 348 建队参数回显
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

// HandleCreate 创建队伍，uid 自己当队长并成为唯一成员（347，无命名入口）。
// 已在任何队伍里的 uid 静默返回 nil（不能同时在两队）。
func (tm *TeamManager) HandleCreate(uid uint32) *Team {
	return tm.HandleCreateWithInfo(uid, "", 0, 0)
}

// HandleCreateWithInfo 带队伍名/任务参数的建队（348 create_team_with_info）。
// 线上三参 = (name string, main_type int32, sub_type int32)——cfg 里 348 的
// 首个声明参（arg_type:3）位于 ArgList[1]，PackCall/UnpackCall 都从下标 2 起步
// 天然跳过（两端对称的 ctx 槽位约定），**无需动 codec**。
func (tm *TeamManager) HandleCreateWithInfo(uid uint32, name string, mainType, subType int32) *Team {
	m := tm.teamMemberOf(uid)
	if m == nil {
		return nil
	}
	// 队伍阵法继承队长玩家的默认阵法（1072 设置；0 = 无阵法）。
	// 在拿 tm.mu 之前读 World，避免 tm.mu ↔ World 锁序反转。
	lineup := int32(0)
	if tm.World != nil {
		if a := tm.World.ByUID(uid); a != nil && a.State != nil {
			lineup = NormalizeLineupID(a.State.LineupDefault)
			if lineup < 0 {
				lineup = 0
			}
		}
	}
	tm.mu.Lock()
	if _, ok := tm.byUID[uid]; ok {
		tm.mu.Unlock()
		return nil
	}
	m.Pos = 0 // 队长固定 0 号槽位
	t := &Team{
		ID:        tm.nextID,
		LeaderUID: uid,
		Name:      name,
		MainType:  mainType,
		SubType:   subType,
		Lineup:    lineup,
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
	// 槽位：取最小空槽（退队释放的槽会被下一个入队者复用，其余成员不重排）。
	// 与上面的上限校验双保险——两者都恒成立，除非 Pos 数据被外部改坏。
	pos := team.freePosLocked()
	if pos < 0 {
		team.mu.Unlock()
		return false
	}
	m.Pos = pos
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

// TransferLeaderOnExit 战斗逃跑/掉线时转让队长（S4 队长退出归属收口）。
// 与 HandleLeave 不同：逃跑/掉线**不移除队伍成员**（仅置暂离，见 SetTempLeave），
// 所以不能走那条删成员的转让分支。这里只把队长位从 uid 转给任意一名其他成员
// （队伍内成员等价，map 迭代序不固定），队伍关系与成员状态一律不动。
// uid 非队长 / 无其他成员 / 不在队伍时不做任何改动。三段式：tm.mu 下取指针即释放，
// team.mu 下读写，不嵌套、不外调。返回是否发生了转让。
func (tm *TeamManager) TransferLeaderOnExit(uid uint32) bool {
	team := tm.teamOf(uid)
	if team == nil {
		return false
	}
	team.mu.Lock()
	defer team.mu.Unlock()
	if team.LeaderUID != uid {
		return false
	}
	// 优先转给正常状态（未暂离）的成员，贴合"剩余队员"语义；没有正常
	// 成员时退回任意其他成员，保证队伍不留空队长位（与 HandleLeave 一致）。
	var fallback uint32
	for mUID, m := range team.Members {
		if mUID == uid {
			continue
		}
		if m != nil && m.State == TeamMemberNormal {
			team.LeaderUID = mUID
			return true
		}
		if fallback == 0 {
			fallback = mUID
		}
	}
	if fallback != 0 {
		team.LeaderUID = fallback
		return true
	}
	return false
}
