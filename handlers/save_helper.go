package handlers

import "fs2server"

// SaveAfter 在养成操作成功后异步落盘：往 actor 的 In 非阻塞投递一条
// SaveMsg{UID: a.UID}，Dir 留空，由 SaveMsg.Apply 回退到 a.PlayersDir。
//
// 这里不等待落盘完成——养成 handler 只需保证"写入已进入 actor 队列"，
// 状态串行化仍由 actor 的 In 保证，不引入新锁或全局状态。
// 需要同步等到落盘后才继续（例如下线）的场景，直接投递带 Done 的 SaveMsg。
func SaveAfter(a *fs2server.PlayerActor) {
	if a == nil || a.In == nil {
		return
	}
	select {
	case a.In <- fs2server.SaveMsg{UID: a.UID}:
	default:
		// In 已满时丢弃本次通知：后续养成操作或定时/下线存档仍会落盘，
		// 不能为了一次通知阻塞 handler。
	}
}
