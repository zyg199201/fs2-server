package fs2server

import "sync"

// 杀劫投票层（P2 第二步：在通用组队之上做副本准入投票）。
//
// 客户端依据（_offline/exported/game/panel2/shajie/shajie_enter_panel.lua.dec）：
//
//	update_team_member_info 里的 all_confirm 固定遍历 5 个槽位，
//	槽位为 nil（队伍不足 5 人）时**不计入**统计，只有非 nil 槽位未确认才置
//	all_confirm = false；随后 self.btn_enter:enable(all_confirm) 放行"进入副本"。
//	也就是说客户端侧 1 人队也能点亮按钮，**2 人下限是服务端加的**：
//	杀劫是组队本，单人起票没有意义，StartVote 与 allConfirmedLocked 都校验 >=2。
//
// 数据结构：
//
//	VoteSession  一个队伍的当前投票：成员快照 + 已确认集合 + 状态 + 副本参数。
//	VoteManager  投票注册表：Sessions（按队伍 id）。
//
// 并发约定（与 team.go 同一纪律，避免死锁）：
//
//	只有一把 vm.mu，保护 Sessions 表与每个 VoteSession 的内部字段。
//	持锁期间**绝不**再调任何自己会取 vm.mu 的对外方法；需要复用同一段逻辑时
//	调 xxxLocked 后缀的无锁版本（调用者保证已持有 vm.mu）。
//
//	反面教材（brief 原始写法，已修）：EnterCopy 在 vm.mu 下调 AllConfirmed，
//	而 AllConfirmed 内部又 vm.mu.Lock() —— sync.Mutex 不可重入，直接死锁。

// VoteState 是投票状态机。
//
//	VoteNotStarted  初始/已取消：该队当前没有进行中的投票。
//	VoteInProgress  队长已设置参数，等成员确认。
//	VoteConfirmed   全体成员都已确认（btn_enter 点亮的服务端等价态）。
//	VoteFinished    队长已收票，可进本。
type VoteState int

const (
	VoteNotStarted VoteState = iota
	VoteInProgress
	VoteConfirmed
	VoteFinished
)

// VoteSession 是一个队伍的一次杀劫投票。
//
//	Members   起票时的成员快照（uid → 占位 true）。用快照而不是实时读 team.Members，
//	            避免投票进行中有人离队/进队导致统计口径漂移。
//	Confirmed 已投过"确认"的 uid 集合。投票只认 Members 里的人（见 allConfirmedLocked）。
//	CopyID    副本 id，来自 rpc_server_shajie_leader_setting 的 args[0]（info_shajiecopy）。
type VoteSession struct {
	TeamID    uint32
	LeaderUID uint32
	Members   map[uint32]bool
	Confirmed map[uint32]bool
	State     VoteState
	CopyID    int32
	// CopyName 是副本权威名（shajie_data.json 的 Name），供 995 vote_info_t.shajie_name
	// 回传：客户端 task.lua.dec:172-181 用它拼 "新ui/loading/<name>_N.fsi" 预贴 loading 图，
	// 空串会导致贴图缺失。由起票路径写入（RPC 999 的 class178 暂不带名字时留空，
	// NPC 菜单 startShajieVoteFromMenu 有权威 copyName 时经 SetCopyName 落库）。
	CopyName string
	// Step / Difficulty 是 661 面板选中的关卡与难度（E4）。由 ShajieLeaderSetting
	// 在 StartVote 后从 ShajieSelectionManager 快照写入；NPC 菜单起票未经过
	// 661 时由调用方按权威数据回填默认值，998 进本用它查 Process/经验。
	Step       int32
	Difficulty string
	// MinMembers 本次投票的最少成员数（起票时由副本权威数据决定）：
	// 0 表示未指定，按旧口径 2 人；单人杀劫（shajie_data 的 solo）为 1。
	MinMembers int
}

// VoteManager 是投票注册表。
//
// 字段命名：brief 原本要求导出字段 `Sessions`，这里保留导出以便 handler/测试直读；
// 但所有**写**路径都必须在 vm.mu 下进行，不要跨 goroutine 裸改。
type VoteManager struct {
	World    *World
	Sessions map[uint32]*VoteSession
	// Cfg 是 *proto.RpcConfig，声明成 interface{} 避免根包反向依赖 proto
	// （与 TeamManager.Cfg 同一处理，见 team.go）。封包由 handler 层负责。
	Cfg interface{}
	mu  sync.Mutex // 保护 Sessions 与各 session 内部字段，绝不嵌套
}

func NewVoteManager(w *World, cfg interface{}) *VoteManager {
	return &VoteManager{
		World:    w,
		Sessions: map[uint32]*VoteSession{},
		Cfg:      cfg,
	}
}

// StartVote 由队长起票。队伍不存在或不足 2 人返回 false。
// 同一个队伍重复起票会覆盖旧 session（客户端的"重开投票"路径）。
//
// 签名说明（brief 缺陷 A）：按测试调用点定死为 StartVote(teamID, team)，
// teamID 用来索引 vm.Sessions；brief Step 3 里那个 cfgID int32 参数是占位、
// 从未被读取，已删掉，副本参数改由 VoteSession.CopyID 承载。
func (vm *VoteManager) StartVote(teamID uint32, team *Team) bool {
	return vm.StartVoteWithMin(teamID, team, 2)
}

// StartVoteWithMin 与 StartVote 相同，但可指定最少成员数（min）。
//
// 用途：官方口径里「梦境朝歌」是单人杀劫（单人即可完成），而午门法场/东海龙宫
// 仍是多人副本。副本是否单人由 shajie_data.json 的 solo 标记决定，调用方按权威
// 数据传 1 或 2，服务端不写死副本名。
//
// min <= 0 或 nil 队伍一律拒绝；min 会被夹到「不超过实际成员数」之外不做夹取
// （由调用方的数据决定下限，服务端只做 >= 判定）。
func (vm *VoteManager) StartVoteWithMin(teamID uint32, team *Team, min int) bool {
	if team == nil {
		return false
	}
	if min <= 0 {
		min = 1
	}
	// 人数下限的判定必须放在 team.mu 下：Members 由 team.mu 保护
	// （team.go 头部并发约定 + HandleJoin/HandleLeave 都在 team.mu 下写 Members），
	// 锁外读 len(team.Members) 与那些写路径是 data race。
	team.mu.Lock()
	if len(team.Members) < min {
		team.mu.Unlock()
		return false
	}
	members := make(map[uint32]bool, len(team.Members))
	for uid := range team.Members {
		members[uid] = true
	}
	leader := team.LeaderUID
	team.mu.Unlock()

	vm.mu.Lock()
	vm.Sessions[teamID] = &VoteSession{
		TeamID:     teamID,
		LeaderUID:  leader,
		Members:    members,
		Confirmed:  map[uint32]bool{},
		State:      VoteInProgress,
		MinMembers: min,
	}
	vm.mu.Unlock()
	return true
}

// Confirm 记录 uid 的一次确认。teamID 用来定位 session（brief 缺陷 B）。
//
// 返回 false 表示：该队没有进行中的投票，或 uid 不是本次投票的成员。
//
// brief 的原始写法是遍历 vm.Sessions、见 Confirmed != nil 就写入 —— 而 StartVote
// 初始化时 Confirmed 一律非 nil，于是 Confirm(uid) 会把该 uid 投进**每一个**
// 队伍。两支队伍各 2 人时，A 队的 uid=1 一确认就同时把 B 队的投票也凑满，
// 两个队伍互相放行。这里改成按 teamID 索引，并只认真正在场的成员。
func (vm *VoteManager) Confirm(uid, teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.confirmLocked(uid, teamID)
}

// confirmLocked 是 Confirm 的无锁版本：调用者必须已持有 vm.mu。
func (vm *VoteManager) confirmLocked(uid, teamID uint32) bool {
	s := vm.Sessions[teamID]
	if s == nil || s.State == VoteNotStarted {
		return false
	}
	// VoteConfirmed 是终态：全员确认后成员不能再用 Confirm 改写状态。
	// 否则客户端"点非 agree/refuse 的 confirm 按钮"会发 vote=0 撤回，
	// 而 Confirm 只加不减、又无条件把状态拨到 VoteConfirmed——成员先确认后
	// 反悔，服务端记录不回退，队长 Finish 照样放行，投票在该成员已表示
	// 撤回的情况下推进。这里直接拒绝，配合 Active() 只认 VoteInProgress
	// 的口径，"确认"与"进入副本"两个按钮的状态机才是闭合的。
	// （撤票目前确实没有实现，见 handlers/vote.go MemberConfirm 注释。）
	if s.State == VoteConfirmed {
		return false
	}
	if _, ok := s.Members[uid]; !ok {
		return false
	}
	s.Confirmed[uid] = true
	if vm.allConfirmedLocked(s) {
		s.State = VoteConfirmed
	}
	return true
}

// AllConfirmed 对外查询：该队是否全员确认。持锁版本。
func (vm *VoteManager) AllConfirmed(teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.allConfirmedLocked(vm.Sessions[teamID])
}

// allConfirmedLocked 是 AllConfirmed 的无锁版本：调用者必须已持有 vm.mu。
// 传 nil 安全地返回 false，调用方不必先判空。
//
// 口径与 shajie_enter_panel.lua 的 all_confirm 一致：只看**在场成员**（nil 槽位
// 不计），全部确认才为真；再叠服务端的 2 人下限。
func (vm *VoteManager) allConfirmedLocked(s *VoteSession) bool {
	if s == nil {
		return false
	}
	need := s.MinMembers
	if need <= 0 {
		need = 2 // 零值兼容：未标注人数下限的旧会话仍是 2 人
	}
	if len(s.Members) < need {
		return false
	}
	for uid := range s.Members {
		if !s.Confirmed[uid] {
			return false
		}
	}
	return true
}

// Active 该队是否处于"投票进行中"。
// 保持只认 VoteInProgress：进入 VoteConfirmed 后 Active 即翻 false，
// 客户端据此把"确认"按钮换成"进入副本"，不再允许反复确认。
//
// 与 confirmLocked 的口径必须一致：Active 在 VoteConfirmed 下为 false，
// 那么服务端也必须真的拒绝该状态下的 Confirm（否则二次确认被静默接受，
// 还会让"撤回"路径把投票继续推进）。两处语义由
// test/vote_test.go TestVoteConfirmRejectedAfterAllConfirmed 钉住。
func (vm *VoteManager) Active(teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	return s != nil && s.State == VoteInProgress
}

// State 查状态。未知队伍按 VoteNotStarted 返回。
func (vm *VoteManager) State(teamID uint32) VoteState {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil {
		return VoteNotStarted
	}
	return s.State
}

// Cancel 只有队长能取消，且只作用于自己那一队的 session（brief 缺陷 B 同源问题：
// 原始写法遍历所有 session 按 LeaderUID 匹配，多队时可能同时命中）。
// 取消后把状态拨回 VoteNotStarted 并从表中移除，下一次起票是全新的一轮。
func (vm *VoteManager) Cancel(uid, teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil || s.LeaderUID != uid {
		return false
	}
	delete(vm.Sessions, teamID)
	return true
}

// Finish 队长收票：全员确认之后才允许把状态推到 VoteFinished（可进本）。
// 未经全员确认就收票会被拒绝——那正是 btn_enter:enable(all_confirm) 的服务端化。
func (vm *VoteManager) Finish(uid, teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil || s.LeaderUID != uid {
		return false
	}
	if !vm.allConfirmedLocked(s) {
		return false
	}
	s.State = VoteFinished
	return true
}

// EnterCopy 队长进本。
//
// 死锁修复（brief 缺陷 C）：条件判断全部在 vm.mu 下就地完成，
// 需要"是否全员确认"时调 allConfirmedLocked 而不调 AllConfirmed ——
// 后者会再取一次 vm.mu，sync.Mutex 不可重入，原写法必死锁。
//
// 允许 VoteConfirmed 与 VoteFinished 两种状态进本：客户端点 btn_enter 时
// 服务端可能还没来得及处理 finish_vote（两包并发到达），此时状态还停在
// VoteConfirmed，若只认 VoteFinished 就会把合法进本误拒。
//
// 返回值只表示"准入成立"，实际切场景由 handler 编排（见 handlers/vote.go）。
func (vm *VoteManager) EnterCopy(uid, teamID uint32) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil || s.LeaderUID != uid {
		return false
	}
	if s.State != VoteConfirmed && s.State != VoteFinished {
		return false
	}
	if !vm.allConfirmedLocked(s) {
		return false
	}
	return true
}

// Session 只读查某队的投票（供 handler 封包/日志用）。nil 表示没有进行中的投票。
// 注意：返回的是活引用，调用方**只读**，不要就地改字段（字段受 vm.mu 保护）。
func (vm *VoteManager) Session(teamID uint32) *VoteSession {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.Sessions[teamID]
}

// SetCopyID 由队长设置副本编号（rpc_server_shajie_leader_setting 的 args[0]）。
// 单独出一个写入口，而不是让调用方拿到 Session 活引用后裸改字段：
// CopyID 和其他 session 字段一样受 vm.mu 保护，跨 goroutine 直写会 data race。
func (vm *VoteManager) SetCopyID(teamID uint32, copyID int32) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if s := vm.Sessions[teamID]; s != nil {
		s.CopyID = copyID
	}
}

// CopyID 查副本编号。未知队伍返回 0。
func (vm *VoteManager) CopyID(teamID uint32) int32 {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if s := vm.Sessions[teamID]; s != nil {
		return s.CopyID
	}
	return 0
}

// SetCopyName 记录本次投票的副本权威名（供 995 shajie_name 预贴 loading 图）。
// 与 SetCopyID 同款写入口，避免调用方拿 Session 活引用裸改字段（vm.mu 保护）。
func (vm *VoteManager) SetCopyName(teamID uint32, name string) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if s := vm.Sessions[teamID]; s != nil {
		s.CopyName = name
	}
}

// CopyName 查副本权威名。未知队伍/未设置返回空串。
func (vm *VoteManager) CopyName(teamID uint32) string {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if s := vm.Sessions[teamID]; s != nil {
		return s.CopyName
	}
	return ""
}

// SetSelection 把 661 选中的关卡/难度写进本次投票（E4）。
// 同样只走 vm.mu 写入口，避免调用方拿 Session 活引用裸改字段。
func (vm *VoteManager) SetSelection(teamID uint32, step int32, difficulty string) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if s := vm.Sessions[teamID]; s != nil {
		s.Step = step
		s.Difficulty = difficulty
	}
}

// Selection 返回该队投票的副本名/关卡/难度快照（E4 进本取用）。
// 返回的是值拷贝，不受后续写操作影响。
func (vm *VoteManager) Selection(teamID uint32) (name string, step int32, difficulty string) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil {
		return "", 0, ""
	}
	return s.CopyName, s.Step, s.Difficulty
}

// ConfirmedSnapshot 返回该队已确认成员 uid 的快照（vm.mu 下拷贝），
// 供 handler 封包只读。直接读 Session().Confirmed 是跨 goroutine 裸读 map——
// Confirm 会在另一个 goroutine 写同一张 map，构成 data race（go test -race 会报）。
// 返回的是新 map，调用方可任意读，不持有内部结构。
func (vm *VoteManager) ConfirmedSnapshot(teamID uint32) map[uint32]bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	s := vm.Sessions[teamID]
	if s == nil {
		return nil
	}
	out := make(map[uint32]bool, len(s.Confirmed))
	for uid := range s.Confirmed {
		out[uid] = true
	}
	return out
}
