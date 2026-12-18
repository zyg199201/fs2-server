package fs2server

import (
	equipcfg "fs2server/internal/equip"
	gatewaypkg "fs2server/internal/gateway"
	proto "fs2server/internal/protocol"
	"log"
	"net"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Msg 是发给 PlayerActor 的命令。实现 Apply 的方法在 actor 自己的 goroutine 里被调用，
// 因此可以安全地读/写 st（PlayerState），不必额外加锁。
type Msg interface {
	Apply(st *PlayerState, a *PlayerActor)
}

// PlayerActor 是"每玩家一 goroutine"的运行时。
//   - In:  外部（handler/定时器）通过它投递业务写入，禁止跨 goroutine 直改 State。
//   - Out: actor 内部要发出的字节流（已打包的 FPacket），由 Run 写入 Conn。
//   - UID: 冗余缓存，方便外部快速取 uid；权威值仍以 State.UID 为准。
//   - closeOnce: 让 Close() 幂等（零值可用），只允许 close(In) 一次。
type PlayerActor struct {
	UID   uint32
	State *PlayerState
	Conn  net.Conn
	In    chan Msg
	Out   chan []byte

	// Rpc 供 actor 内部主动下发 S2C 帧（目前只用于 621 装备集点亮通知）。
	Rpc *proto.RpcConfig

	// PlayersDir 是角色存档目录，登录时由 spawnActor 从 server cfg 注入，
	// 供 SaveMsg 在调用方未指定 Dir 时回退使用（零值可用）。
	PlayersDir string

	// VisitingUID 是当前正在访问的目标玩家 uid（§12 他人家园）；0 表示在自家。
	// 只在 actor goroutine 内读写，无需加锁。
	VisitingUID uint32

	// FriendApplyPushed 记录**本次会话**已经给客户端弹过 527 的申请（按申请者 uid）。
	// 在线收到的申请会立即弹一次；玩家首次打开好友面板拉 560(-1) 时还会
	// 补推离线申请单，若不去重，登录后刚收到的申请会重复弹框。
	// 存完整 FriendApply 而不是 bool：同一人带新验证信息再次申请（Time/Message 变化）
	// 仍应重新弹，只有"同一份申请"才跳过。
	// 每次登录都会新建 PlayerActor，天然重置；只在 actor goroutine 内读写。
	FriendApplyPushed map[uint32]FriendApply

	// done 是关闭广播（Close 只关它，不关 In/Out）；closed 供无锁快判。
	// 见 Close/Send/SendOut 的说明。
	done   chan struct{}
	closed atomic.Bool

	closeOnce sync.Once
	// initOnce 保证 ensureChans 只跑一次：Run() 与 Close() 并发时若各自新建
	// channel，先 close 的那个会被后来的赋值丢掉，done 信号丢失 → Run 永不退出
	// （goroutine 泄漏）。
	initOnce sync.Once
	// runDone 在 Run 退出时关闭，供测试/收服等待 actor 真正停下。
	// 不能用 `for range a.Out` 等：P1-2 之后 Out 永不 close（见 Close 说明）。
	runDone chan struct{}

	// reqGuardOnce/reqGuard 按需构造该玩家的请求守卫（序号去重 + 高风险防抖）。
	// 与角色会话同生命周期，每次登录新建 PlayerActor 时自然重置。
	reqGuardOnce sync.Once
	reqGuard     *gatewaypkg.Guard
}

// NewPlayerActor 建一个可运行的 actor。conn 可以为 nil（测试/无下行场景）。
//
// In/Out 都带缓冲且**永不 close**：关闭只通过 done 通知（见 Close）。
// 这是审查 P1-2 的核心修复 —— 全仓 19 处 `case a.In <- msg` / 7 处
// `case a.Out <- pkt` 都是 select+default，向已关闭 channel 发送会 panic 并
// 打崩整个进程；只要有一方可能 close，这些点就全部不可用。
func NewPlayerActor(st *PlayerState, conn net.Conn) *PlayerActor {
	a := &PlayerActor{
		State: st,
		Conn:  conn,
		// 与 spawnActor 同口径：In/Out 缓冲必须容纳「整理背包」这类突发
		// （客户端 sort_item 对每件物品各发一条 379，一次最多 144 条）。
		In:      make(chan Msg, 256),
		Out:     make(chan []byte, 256),
		done:    make(chan struct{}),
		runDone: make(chan struct{}),
	}
	if st != nil {
		a.UID = st.UID
	}
	return a
}

// ensureChans 给零值构造的 actor 补齐 channel（兼容测试里 &PlayerActor{...} 写法）。
func (a *PlayerActor) ensureChans() {
	if a == nil {
		return
	}
	a.initOnce.Do(func() {
		if a.In == nil {
			a.In = make(chan Msg, 256)
		}
		if a.Out == nil {
			a.Out = make(chan []byte, 256)
		}
		if a.done == nil {
			a.done = make(chan struct{})
		}
		if a.runDone == nil {
			a.runDone = make(chan struct{})
		}
	})
}

// Close 通知 actor 退出。幂等。
//
// **不 close(In)/close(Out)**：这两个 channel 有大量外部发送方，close 之后
// 任何一次投递都是 panic（select 也拦不住）。改用 done 广播退出信号，
// 发送方通过 Send/SendOut 里的 `case <-a.done` 感知关闭。
func (a *PlayerActor) Close() {
	if a == nil {
		return
	}
	a.closeOnce.Do(func() {
		a.ensureChans()
		a.closed.Store(true)
		close(a.done)
	})
}

// Wait 阻塞到 Run 退出（只应在 Run 已启动的 actor 上调用）。
//
// P1-2 之后 Out 永不 close，收尾方不能再 `for range a.Out` 等 Run 退出
// （会永久阻塞）；改用本方法。
func (a *PlayerActor) Wait() {
	if a == nil || a.runDone == nil {
		return
	}
	<-a.runDone
}

// Send 投递一条业务消息。返回 false 表示 actor 已关闭或 In 已满（非阻塞丢弃）。
func (a *PlayerActor) Send(m Msg) bool {
	if a == nil || m == nil {
		return false
	}
	if a.closed.Load() {
		return false
	}
	if a.In == nil {
		return false
	}
	select {
	case <-a.done:
		return false
	default:
	}
	select {
	case a.In <- m:
		return true
	case <-a.done:
		return false
	default:
		return false
	}
}

// SendOut 投递一帧已打包的字节。返回 false 表示已关闭或 Out 已满。
func (a *PlayerActor) SendOut(b []byte) bool {
	if a == nil || len(b) == 0 {
		return false
	}
	if a.closed.Load() {
		return false
	}
	if a.Out == nil {
		return false
	}
	select {
	case <-a.done:
		return false
	default:
	}
	select {
	case a.Out <- b:
		return true
	case <-a.done:
		return false
	default:
		return false
	}
}

// Run 启动 actor 主循环：消费 In（业务）与 Out（下行字节）。
// 退出条件：done 被关闭（Close）或 Conn 写失败。
func (a *PlayerActor) Run() {
	a.ensureChans()
	defer func() {
		// 通知等待方 Run 已退出（测试收尾用；在 drainOut 之后关闭）。
		defer func() {
			if a.runDone != nil {
				close(a.runDone)
			}
		}()
		// 退出前尽力把 Out 里已排队的帧写出去（最多 100ms），再关连接。
		// **不 close(a.Out)**：外部仍可能在投递，close 会让它们 panic。
		a.drainOut(100 * time.Millisecond)
		if a.Conn != nil {
			a.Conn.Close()
		}
	}()
	for {
		select {
		case <-a.done:
			return
		case m, ok := <-a.In:
			// 新约定是不 close(In)/close(Out)，但历史代码或测试可能仍关闭；
			// 关闭后若继续 <-In 会永远取到零值并 100% 空转，必须显式退出。
			if !ok {
				return
			}
			if !a.apply(m) {
				return
			}
		case b, ok := <-a.Out:
			if !ok {
				return
			}
			if a.Conn != nil {
				if _, err := a.Conn.Write(b); err != nil {
					log.Printf("actor uid=%d conn write err=%v", a.UID, err)
					return
				}
			}
		}
	}
}

// apply 执行一条业务消息；panic 时记录堆栈并让 Run 退出该玩家连接，
// 而不是让单个坏包打崩整个进程（Go 的 panic 不走 log，旧版只能靠控制台看见）。
// 返回 false 表示 actor 应退出：panic 后 State 可能停在半写状态，继续跑会扩大污染。
func (a *PlayerActor) apply(m Msg) (ok bool) {
	if m == nil {
		return true
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("actor uid=%d 处理 %T panic: %v\n%s", a.UID, m, r, debug.Stack())
			ok = false
		}
	}()
	m.Apply(a.State, a)
	return true
}

// drainOut 在退出前尽量把已排队的下行帧写完（best effort，超时即放弃）。
func (a *PlayerActor) drainOut(timeout time.Duration) {
	if a.Conn == nil || a.Out == nil {
		return
	}
	deadline := time.After(timeout)
	for {
		select {
		case b := <-a.Out:
			if _, err := a.Conn.Write(b); err != nil {
				return
			}
		case <-deadline:
			return
		default:
			return
		}
	}
}

// FlushEquipCollectNotices 把本轮 handler 首次点亮的装备集部位以 621 下发。
// 只由 actor goroutine 调用（DispatchMsg/ApplyMsg 结束时），Out 满时丢弃。
func (a *PlayerActor) FlushEquipCollectNotices() {
	if a == nil || a.State == nil || a.Rpc == nil {
		return
	}
	events := a.State.PendingEquipCollect
	if len(events) == 0 {
		return
	}
	a.State.PendingEquipCollect = nil
	fi := a.Rpc.ByName("rpc_client_slot_equip_active")
	if fi == nil {
		return
	}
	for _, ev := range events {
		// 新版装备按门派下发虚拟 setid，客户端据此点亮对应门派页签；
		// 门派为空时 equipcfg.CollectSetID 原样返回真实 setid。
		setID := equipcfg.CollectSetID(ev.SetID, ev.Dept)
		pak, err := proto.PackCall(a.Rpc, fi.ID, []interface{}{setID, ev.Slot})
		if err != nil {
			continue
		}
		a.SendOut(pak.Bytes())
	}
}

// ApplyMsg 把一个任意 Msg 打包进 actor 队列，等价于 a.In <- m。
// 保留是为了将来把"匿名函数式 Msg"作为函数值传入。
type ApplyMsg struct{ F Msg }

// SaveMsg 触发存档；Done 在 actor goroutine 内完成 SavePlayer 后关闭。
// 调用方往 a.In 投递本消息后等待 Done，即可保证"存档已落盘"再继续下线，
// 消除 logout 与测试 TempDir 清理之间的竞态（审核 P1-5）。
// Dir 留空时回退到 a.PlayersDir（养成 handler 拿不到 Server.Cfg，见 SaveAfter）。
type SaveMsg struct {
	Dir  string
	UID  uint32
	Done chan struct{}
}

// KickMsg 断开连接。Reason 只写日志；实际 kick 逻辑由 Task 13+ 的 handler 编排。
type KickMsg struct{ Reason string }

func (m ApplyMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.F != nil {
		m.F.Apply(st, a)
	}
	if a != nil {
		a.FlushEquipCollectNotices()
	}
}

func (m SaveMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.Done != nil {
		defer close(m.Done)
	}
	if st == nil {
		return
	}
	dir := m.Dir
	if dir == "" && a != nil {
		dir = a.PlayersDir
	}
	if err := SavePlayer(dir, m.UID, st); err != nil {
		log.Printf("SaveMsg: uid=%d 存档失败: %v", m.UID, err)
	}
}

func (m KickMsg) Apply(st *PlayerState, a *PlayerActor) {
	log.Printf("kick uid=%d reason=%s", st.UID, m.Reason)
}
