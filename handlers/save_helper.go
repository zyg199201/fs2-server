package handlers

import "fs2server"

// SaveAfter 在养成操作成功后异步落盘：往 actor 的 In 非阻塞投递一条
// SaveMsg{UID: a.UID}，Dir 留空，由 SaveMsg.Apply 回退到 a.PlayersDir。
//
// 这里不等待落盘完成——养成 handler 只需保证"写入已进入 actor 队列"，
// 状态串行化仍由 actor 的 In 保证，不引入新锁或全局状态。
// 需要同步等到落盘后才继续（例如下线）的场景，直接投递带 Done 的 SaveMsg。
func SaveAfter(a *fs2server.PlayerActor) {
	// 走 Send：In 满或 actor 已关闭时返回 false（不阻塞 handler、也不会因
	// 向已关闭 channel 发送而 panic）。丢弃通知是安全的——后续养成操作或
	// 定时/下线存档仍会落盘。
	// 必须先判 nil：`a.UID` 在调用前求值，nil actor 会直接空指针 panic。
	if a == nil {
		return
	}
	a.Send(fs2server.SaveMsg{UID: a.UID})
}
