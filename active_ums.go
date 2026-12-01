package fs2server

import "sync"

// active_ums.go —— 跨连接继承账号身份（Python stub_login.py:68 ACTIVE_UMS 移植）。
//
// 客户端两条连接：验证服（conn 1）发 pid=60 verify 带 ums，游戏服（conn 2）
// 只发 pid=63 use_login_key 不带 ums。Python 用全局 ACTIVE_UMS 把验证服的
// ums 传给游戏服。Go 多玩家架构下不能简单用单全局变量，但账号身份的
// "最近一次 verify 的 ums"是登录期共享上下文，按 Python 语义用一把锁保护：
//   - verify(pid=60) 设置 activeUMS
//   - use_login_key(63)/new_uid(66)/login(64) 用 sess.ums or activeUMS 兜底
//
// 单人/单机闭环足够；多人并发时各连接 verify 会互相覆盖，这是 Python 既有
// 语义（单机本来就只一个账号），M6 多人加固时再换成 per-login-token 映射。

var (
	activeUMSMu sync.RWMutex
	activeUMS   string
)

// SetActiveUMS 记录最近一次 verify 的账号（Python: ACTIVE_UMS = ums）。
func SetActiveUMS(ums string) {
	if ums == "" {
		return
	}
	activeUMSMu.Lock()
	activeUMS = ums
	activeUMSMu.Unlock()
}

// GetActiveUMS 取最近一次 verify 的账号。
func GetActiveUMS() string {
	activeUMSMu.RLock()
	defer activeUMSMu.RUnlock()
	return activeUMS
}

// resolveUMS 按 Python `s.ums or ACTIVE_UMS` 兜底。
func resolveUMS(sessUMS string) string {
	if sessUMS != "" {
		return sessUMS
	}
	return GetActiveUMS()
}
