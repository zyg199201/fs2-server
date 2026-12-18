package gm

// auth.go —— GM 控制台口令校验与生成（唯一鉴权入口）。
//
// 权限矩阵当前只有一级：持有正确 X-GM-Token 才能访问所有 /api/* 路由；
// 页面壳 GET / 不需要口令。后续如引入分级权限，应在本包扩展并在
// RegisterGmHTTP 处统一接入，禁止在单个 handler 内自行判断口令。

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

// HeaderName 是 GM 口令的请求头名。
const HeaderName = "X-GM-Token"

// VerifyToken 使用常量时间比较请求头中的口令与期望值。
// 请求为空、期望口令为空或请求未带口令一律返回 false。
func VerifyToken(r *http.Request, expected string) bool {
	if r == nil || expected == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get(HeaderName))
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// GenerateToken 生成 16 位小写 hex 口令（crypto/rand 8 字节）。
// 随机源失败时退化为纳秒时间戳派生的 8 字节，保证长度与可用性。
func GenerateToken() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		n := time.Now().UnixNano()
		for i := 0; i < 8; i++ {
			b[i] = byte(n >> (8 * i))
		}
	}
	return hex.EncodeToString(b)
}
