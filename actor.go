package fs2server

import (
	"log"
	"net"
	"sync"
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

	closeOnce sync.Once
}

// Close 关闭 actor 的入队。幂等；Run 观察到 In 被关闭后会执行清理（关 Conn、close Out）。
func (a *PlayerActor) Close() {
	a.closeOnce.Do(func() {
		close(a.In)
	})
}

// Run 启动 actor 主循环：只消费 In/Out 两个 channel。
// 退出条件：In 关闭（登录流程决定下线）或 Out 被关闭（例如 Conn 写失败后清理）。
func (a *PlayerActor) Run() {
	defer func() {
		if a.Conn != nil {
			a.Conn.Close()
		}
		if a.Out != nil {
			close(a.Out)
		}
	}()
	for {
		select {
		case m, ok := <-a.In:
			if !ok {
				return
			}
			m.Apply(a.State, a)
		case b, ok := <-a.Out:
			if !ok {
				return
			}
			if a.Conn != nil {
				if _, err := a.Conn.Write(b); err != nil {
					log.Printf("actor uid=%d conn write err=%v", a.State.UID, err)
					return
				}
			}
		}
	}
}

// ApplyMsg 把一个任意 Msg 打包进 actor 队列，等价于 a.In <- m。
// 保留是为了将来把"匿名函数式 Msg"作为函数值传入。
type ApplyMsg struct{ F Msg }

// SaveMsg 触发存档。当前为占位：Task 13 起接入 storage.Save。
type SaveMsg struct{}

// KickMsg 断开连接。Reason 只写日志；实际 kick 逻辑由 Task 13+ 的 handler 编排。
type KickMsg struct{ Reason string }

func (m ApplyMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.F != nil {
		m.F.Apply(st, a)
	}
}

func (SaveMsg) Apply(st *PlayerState, a *PlayerActor) {
	// 占位：Task 13 实现。
	_ = st
	_ = a
}

func (m KickMsg) Apply(st *PlayerState, a *PlayerActor) {
	log.Printf("kick uid=%d reason=%s", st.UID, m.Reason)
}