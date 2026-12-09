package fs2server

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
)

// password.go —— 账号凭据的比对口径。
//
// 为什么需要单独一个口径：
// 客户端在**不同入口**发的东西不一样（反编译证据）：
//
//	game/login/ui/login_panel.lua.dec:552  pwd = win32.GetStrMD5(pwd)   登录面板 → 60 verify 发 md5 摘要
//	game/login/ui/login_panel.lua.dec:506  rpc_server_fast_register(..., pwd, ...) 注册面板 → 260 发明文
//	game/login/ui2/login_panel.lua.dec:751 flang == "vn" 时不哈希 → 60 verify 也可能发明文
//
// 而账号表的 Password 有两种历史口径：
//
//	"775412699"                       —— 注册接口 / cmd/setpasswd 写入的明文
//	"5bdb9786c8ed8e0598c139840e7c7d51" —— 旧版 verify 自动注册把收到的 md5 原样存储
//
// 两边口径不一致时（注册写明文、登录发摘要）严格 == 比较必然失败，
// 真机日志实证：2026/12/07 11:28 verify: 密码错误 ums="player02"（连错三次）。
// 所以这里统一按「明文 ↔ 摘要可互换」比较。

// md5Hex 返回 s 的 32 位小写十六进制 md5 摘要，与 win32.GetStrMD5 一致。
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// isMD5Hex 判断 s 是否形如客户端发来的 md5 摘要（32 位十六进制）。
// 用于日志与分支判断，不做安全用途。
func isMD5Hex(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

// credentialKind 把凭据归类成日志用的口径说明（绝不输出密码本身）。
func credentialKind(s string) string {
	if s == "" {
		return "空"
	}
	if isMD5Hex(s) {
		return "md5摘要"
	}
	return "明文"
}

// passwordMatches 比对「账号表里存的凭据」与「本次客户端提交的凭据」。
//
// 命中任一即通过：
//  1. 两者字面相同（大小写不敏感）——摘要对摘要、明文对明文；
//  2. md5(存档) == 提交 —— 存档是明文，客户端发的是摘要（登录面板的常态）；
//  3. md5(提交) == 存档 —— 存档是摘要，客户端发的是明文（vn 语言包 / 手工测试）。
//
// 不截断、不做 trim：客户端与落盘写入的都是原始串，裁剪反而会放过
// "密码尾部空格" 这类本应失败的输入。
func passwordMatches(stored, given string) bool {
	if stored == "" || given == "" {
		return false
	}
	if strings.EqualFold(stored, given) {
		return true
	}
	if strings.EqualFold(md5Hex(stored), given) {
		return true
	}
	if strings.EqualFold(md5Hex(given), stored) {
		return true
	}
	return false
}
