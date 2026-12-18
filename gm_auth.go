package fs2server

import (
	"net/http"

	gm "fs2server/internal/gm"
)

// gm_auth.go —— GM 控制台口令校验的根包适配层。
//
// 真正的校验与随机口令生成统一收口在 internal/gm/auth.go：
//   - 口令来自 config.ServerConfig.GmToken（server.ini 的 gm_token），启动时缺省则生成随机值；
//   - 页面壳 GET / 不校验，所有 /api/* 校验；
//   - 服务端口令为空时一律拒（未配置 = 不通）；
//   - header 值 TrimSpace 后用常量时间比较，header 名大小写由 net/http canonical 规则处理。

// gmTokenHeader 是 GM 口令的请求头名。
const gmTokenHeader = gm.HeaderName

// gmAuthWrap 给一个 /api 处理函数包上口令校验：不符直接 401 JSON。
func (m *GMService) gmAuthWrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !m.GmCheckToken(r, m.gmToken()) {
			detail := r.Method + " " + r.URL.Path
			if len(detail) > 512 {
				detail = detail[:512]
			}
			// 未授权访问同样留痕（方案 §安全：401/403 有审计记录）。
			m.GmAuditAppend(GmAuditEntry{Action: "auth_denied", Target: r.RemoteAddr, Detail: detail, OK: false})
			gmWriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "口令无效或缺失"})
			return
		}
		h(w, r)
	}
}

// gmToken 取配置里的口令；Cfg 为空返回空串（进而一律拒）。
func (m *GMService) gmToken() string {
	if m.Server == nil || m.Cfg == nil {
		return ""
	}
	return m.Cfg.GmToken
}

// GmCheckToken 判定请求携带的口令是否匹配。token 为期望值（来自配置）。
// 空 token 或空 header 一律 false。
func (m *GMService) GmCheckToken(r *http.Request, token string) bool {
	return gm.VerifyToken(r, token)
}

// GenerateGmToken 生成 16 位小写 hex 口令（crypto/rand 8 字节）。
func GenerateGmToken() string {
	return gm.GenerateToken()
}
