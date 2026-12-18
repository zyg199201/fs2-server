package handlers

import (
	"log"

	"fs2server"
)

// reject 统一记录非法输入、重复提交或越权尝试，不改变任何状态。
// 只记录 uid、操作名与原因摘要，不打印敏感数据或完整请求体。
func reject(a *fs2server.PlayerActor, op, reason string) {
	uid := uint32(0)
	if a != nil {
		uid = a.UID
		if a.State != nil && a.State.UID != 0 {
			uid = a.State.UID
		}
	}
	log.Printf("reject: uid=%d op=%s reason=%s", uid, op, reason)
}

// rejectErr 记录参数校验错误。
func rejectErr(a *fs2server.PlayerActor, op string, err error) {
	if err == nil {
		return
	}
	reject(a, op, err.Error())
}

// allowDebounce 对真实网络会话的高风险写操作做玩家维度短时防抖，
// 拦截短时间内的重复提交；离线/单测构造的无连接 actor 不做限流以免影响用例。
func allowDebounce(a *fs2server.PlayerActor, op string) bool {
	if a == nil || a.Conn == nil {
		return true
	}
	g := a.RequestGuard()
	if g == nil {
		return true
	}
	uid := a.UID
	if a.State != nil && a.State.UID != 0 {
		uid = a.State.UID
	}
	return g.AllowDebounce(uid, op)
}
