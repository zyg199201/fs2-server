package fs2server

import (
	"fmt"
	"log"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// gmsnapshot.go —— 在线角色快照（深拷贝）。
//
// 背景：*PlayerState 的 map/slice 字段由该玩家的 actor goroutine 独占
// （server.go 里 RangePlayers/PlayerOf 的注释有约定）。GM 详情页要读 Attrs /
// BagStacks / Mailbox / QuestProgress 这些 map/slice，HTTP goroutine 直接读会与
// actor 写入并发——Go 的并发 map 读写是 fatal error（recover 不了，整进程崩）。
//
// 所以在线角色的深读一律：投递 gmSnapshotMsg 进 actor → actor 内 marshal 深拷贝 →
// 经 done 回传。HTTP 侧带超时，actor 忙时返回"角色繁忙"，绝不无限阻塞。
//
// 深拷贝用 msgpack 往返：与存档同一套编码，天然只拷持久字段（`msgpack:"-"` 的
// SlotIndex/FlySpeed 这类运行期派生字段会被丢弃，详情页不需要它们，背包展示用
// BagStacks）。

// gmSnapshotTimeoutDefault 是 GM 深读接口的默认超时。
const gmSnapshotTimeoutDefault = 2 * time.Second

// DeepCopyPlayerState 用 msgpack 往返做深拷贝。nil 入参返回 nil；序列化失败返回 nil。
func DeepCopyPlayerState(st *PlayerState) *PlayerState {
	if st == nil {
		return nil
	}
	b, err := msgpack.Marshal(st)
	if err != nil {
		log.Printf("gm snapshot: 深拷贝序列化失败 uid=%d: %v", st.UID, err)
		return nil
	}
	var cp PlayerState
	if err := msgpack.Unmarshal(b, &cp); err != nil {
		log.Printf("gm snapshot: 深拷贝反序列化失败 uid=%d: %v", st.UID, err)
		return nil
	}
	return &cp
}

// gmSnapshotMsg 是在 actor goroutine 内取深拷贝的消息。
type gmSnapshotMsg struct {
	done chan *PlayerState
}

// Apply 在 actor goroutine 内执行：拷贝当前状态并经 done 回传。
func (m gmSnapshotMsg) Apply(st *PlayerState, _ *PlayerActor) {
	m.done <- DeepCopyPlayerState(st)
}

// GmSnapshot 取角色状态快照：在线走 actor 消息（带超时），离线读存档。
// 角色不存在或超时返回中文错误。
func (m *GMService) GmSnapshot(uid uint32, timeout time.Duration) (*PlayerState, error) {
	if m.Server == nil || uid == 0 {
		return nil, fmt.Errorf("uid 非法")
	}
	if timeout <= 0 {
		timeout = gmSnapshotTimeoutDefault
	}
	if sess := m.lookupSession(uid); sess != nil && sess.actor != nil {
		m := gmSnapshotMsg{done: make(chan *PlayerState, 1)}
		if !sess.actor.Send(m) {
			// actor 已关闭/队列满：此时角色多半正在下线，回落到读存档比直接报错有用。
			log.Printf("gm snapshot: uid=%d 的 actor 队列不可用，回落读存档", uid)
		} else {
			select {
			case cp := <-m.done:
				if cp == nil {
					return nil, fmt.Errorf("角色快照失败（状态序列化出错）")
				}
				return cp, nil
			case <-time.After(timeout):
				return nil, fmt.Errorf("角色繁忙，请重试")
			}
		}
	}
	dir := m.playersDir()
	if dir == "" {
		return nil, fmt.Errorf("未配置角色存档目录")
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		return nil, fmt.Errorf("角色不存在（uid=%d）", uid)
	}
	return st, nil
}
