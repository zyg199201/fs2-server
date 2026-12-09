package fs2server

import (
	"sync"
	"time"
)

// shajie_run.go —— 乙阶段 E5 的地基：一局杀劫的统计状态（纯新增，不接线）。
//
// 数据口径（来自 E5 只读研究，不确定项已显式标注）：
//   - CopyName 用 shajie_data.json 的权威 Name（如「冰冻岐山」）；CopyID 只由
//     调用方从 VoteSession.CopyID 回填（SetCopyID），shajie_data.json 没有
//     name → 数字 id 的映射，本文件不臆造。
//   - Step 是 1-based 关卡序号，Difficulty 是数据里的难度 key（普通/困难/神话）；
//     合法性判定复用 ShajieDataFile.HasDifficulty，这里不枚举难度名。
//   - TimeMinutes = Finish 时相对 Begin 的 wall-clock 耗时，向下取整到分钟。
//     原服究竟记「用时」还是「剩余时间」无权威源（协议只说明单位是分钟），
//     这里按「用时」实现；若 E5 接线阶段确定改口径，只需改 minutesBetween 一处。
//   - KillAmount / DieTimes 由 AddKill / AddDie 累加；现有战斗引擎没有这些
//     计数器，E5 完整实现阶段再在 markDies / applyPlan 处接线。
//   - 经验值不落在本结构里：Exp(data) 每次查 shajie_data.json 的
//     Process[step-1].ExpByDifficulty[difficulty]（见 shajie_data.go:37-43）。
//
// 并发纪律参照 vote.go:20-27 / team.go:17-25：只有一把 mu 保护 runs 表与
// 每个 ShajieRun 的内部字段；持锁期间绝不调用自己会再取 mu 的对外方法。
// Get / Begin / Finish 返回的是快照副本，调用方只读，避免跨 goroutine 裸改
// 内部状态；所有写入都必须走 AddKill / AddDie / SetCopyID / Finish。

// ShajieRun 一名玩家一局杀劫的运行时统计。
type ShajieRun struct {
	UID         uint32
	CopyName    string
	CopyID      int32 // 可选回填（VoteSession.CopyID）；0=未知，不查表猜
	Step        int32 // 1-based
	Difficulty  string
	StartTime   time.Time
	KillAmount  int32
	DieTimes    int32
	TimeMinutes int32
}

// NowMinutes 返回从 StartTime 到当前时刻的整分钟数（未结束时的即时口径）。
// nil / 零 StartTime / 时钟回拨一律返回 0，不产出负数。
func (r *ShajieRun) NowMinutes() int32 {
	if r == nil {
		return 0
	}
	return minutesBetween(r.StartTime, time.Now())
}

// Exp 按权威数据查本关本难度经验值；查不到（副本名/关卡/难度任一非法）
// 返回 (0, false)，调用方不得用 0 之外的猜测值兜底。
func (r *ShajieRun) Exp(data *ShajieDataFile) (int32, bool) {
	if r == nil || data == nil {
		return 0, false
	}
	copyCfg := data.CopyByName(r.CopyName)
	if copyCfg == nil || !copyCfg.HasDifficulty(r.Step, r.Difficulty) {
		return 0, false
	}
	return copyCfg.Process[r.Step-1].ExpByDifficulty[r.Difficulty], true
}

// minutesBetween 把时间差向下取整到分钟并钳到 [0, MaxInt32]。
// 这是唯一的时长口径实现点；原服用时/剩余时间的歧义见文件头。
func minutesBetween(start, now time.Time) int32 {
	if start.IsZero() {
		return 0
	}
	d := now.Sub(start)
	if d <= 0 {
		return 0
	}
	m := int64(d / time.Minute)
	const maxInt32 = int64(^uint32(0) >> 1)
	if m > maxInt32 {
		return int32(maxInt32)
	}
	return int32(m)
}

// ShajieRunManager 按 uid 索引进行中的杀劫统计。
type ShajieRunManager struct {
	mu   sync.Mutex
	runs map[uint32]*ShajieRun
	// now 仅供单测注入假时钟；nil 走 time.Now。读写都在 mu 下完成。
	now func() time.Time
}

func NewShajieRunManager() *ShajieRunManager {
	return &ShajieRunManager{runs: map[uint32]*ShajieRun{}}
}

func (m *ShajieRunManager) nowTime() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

// Begin 开始一局：同 uid 重复 Begin 覆盖旧局（与 VoteManager.StartVote 的
// 「重开投票」同口径）。返回初始快照，StartTime 取当前时钟。
func (m *ShajieRunManager) Begin(uid uint32, copyName string, step int32, diff string) *ShajieRun {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runs == nil {
		m.runs = make(map[uint32]*ShajieRun)
	}
	r := &ShajieRun{
		UID:        uid,
		CopyName:   copyName,
		Step:       step,
		Difficulty: diff,
		StartTime:  m.nowTime(),
	}
	m.runs[uid] = r
	out := *r
	return &out
}

// Restore 按存档重建一局（重登恢复用）：保留原计时起点，不重置为当前时刻。
// start 为零值时退回当前时钟（老档没有计时起点）。
func (m *ShajieRunManager) Restore(uid uint32, copyName string, step int32, diff string, start time.Time) *ShajieRun {
	r := m.Begin(uid, copyName, step, diff)
	if r == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.runs[uid]; cur != nil && !start.IsZero() {
		cur.StartTime = start
		out := *cur
		return &out
	}
	return r
}

// Get 返回当前快照；false 表示该 uid 没有进行中的杀劫。
func (m *ShajieRunManager) Get(uid uint32) (*ShajieRun, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[uid]
	if r == nil {
		return nil, false
	}
	out := *r
	return &out, true
}

// AddKill / AddDie 累加统计；没有进行中的局时静默忽略，不臆造一局。
func (m *ShajieRunManager) AddKill(uid uint32) {
	m.add(uid, func(r *ShajieRun) { r.KillAmount++ })
}

func (m *ShajieRunManager) AddDie(uid uint32) {
	m.add(uid, func(r *ShajieRun) { r.DieTimes++ })
}

// SetCopyID 可选回填数字副本 id（来自 VoteSession.CopyID）。
func (m *ShajieRunManager) SetCopyID(uid uint32, copyID int32) bool {
	ok := false
	m.add(uid, func(r *ShajieRun) {
		r.CopyID = copyID
		ok = true
	})
	return ok
}

func (m *ShajieRunManager) add(uid uint32, fn func(*ShajieRun)) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.runs[uid]; r != nil {
		fn(r)
	}
}

// Finish 结算并移除该局：计算 TimeMinutes 后返回最终快照。
// 重复 Finish（已移除或从未 Begin）返回 (nil, false)，保证统计只发一次。
func (m *ShajieRunManager) Finish(uid uint32) (*ShajieRun, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[uid]
	if r == nil {
		return nil, false
	}
	r.TimeMinutes = minutesBetween(r.StartTime, m.nowTime())
	delete(m.runs, uid)
	out := *r
	return &out, true
}
