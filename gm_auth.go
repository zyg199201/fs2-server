package fs2server

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

// gm_auth.go —— GM 控制台口令校验。
//
// 背景：GM 后台能量大（能改任意角色存档），而 server.ini 里 gm_addr 可能是 0.0.0.0
// 对外监听。仅靠"只绑本机"和 JSON Content-Type 防 CSRF 不够，故加一道口令。
//
// 口径：
//   - 口令来自 ServerConfig.GmToken（server.ini 的 gm_token），启动时缺省则生成随机值；
//   - 页面壳 GET / 不校验（否则连输入口令的界面都打不开），所有 /api/* 校验；
//   - 服务端口令为空时一律拒（未配置 = 不通，运行期由启动流程保证非空）；
//   - header 值 TrimSpace 后等值比较（防止复制粘贴带空白），header 名大小写由 net/http
//     的 canonical 规则处理。

// gmTokenHeader 是 GM 口令的请求头名。
const gmTokenHeader = "X-GM-Token"

// gmAuthWrap 给一个 /api 处理函数包上口令校验：不符直接 401 JSON。
func (s *Server) gmAuthWrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.GmCheckToken(r, s.gmToken()) {
			gmWriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "口令无效或缺失"})
			return
		}
		h(w, r)
	}
}

// gmToken 取配置里的口令；Cfg 为空返回空串（进而一律拒）。
func (s *Server) gmToken() string {
	if s == nil || s.Cfg == nil {
		return ""
	}
	return s.Cfg.GmToken
}

// GmCheckToken 判定请求携带的口令是否匹配。token 为期望值（来自配置）。
// 空 token 或空 header 一律 false。
func (s *Server) GmCheckToken(r *http.Request, token string) bool {
	if r == nil || token == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get(gmTokenHeader))
	return got != "" && got == token
}

// GenerateGmToken 生成 16 位小写 hex 口令（crypto/rand 8 字节）。
// 随机源失败时退化为纳秒时间戳派生的 8 字节，保证长度与可用性。
func GenerateGmToken() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		n := time.Now().UnixNano()
		for i := 0; i < 8; i++ {
			b[i] = byte(n >> (8 * i))
		}
	}
	return hex.EncodeToString(b)
}
