package fs2server

import "net/http"

// gmstatus.go —— GM 控制台的 /api/status 状态端点。
//
// 页面顶部状态条靠它显示"服务正常 · 在线 N · 存档 M · 端口"。只读标量字段，
// 不碰 *PlayerState 的 map/slice（在线判定只看 session 是否存在）。

// gmStatus 是 GET /api/status 的响应。
type gmStatus struct {
	Online  int    `json:"online"`  // 当前在线角色数
	Players int    `json:"players"` // 内存档案表里的角色总数
	Addr    string `json:"addr"`    // GM 后台监听地址（未配置时用默认值）
	Version string `json:"version"` // 服务端版本标识
	TokenOn bool   `json:"tokenOn"` // 是否已启用口令（页面据此决定要不要提示输入）
}

// gmVersion 是 GM 状态里展示的版本标识；cmd/fs2server 可用 SetGmVersion 覆盖。
var gmVersion = "dev"

// SetGmVersion 由 main 注入发行版本号。
func SetGmVersion(v string) {
	if v != "" {
		gmVersion = v
	}
}

// gmHandleStatus GET /api/status
func (s *Server) gmHandleStatus(w http.ResponseWriter, r *http.Request) {
	online := 0
	s.RangePlayers(func(uid uint32, _ *PlayerState) {
		if s.lookupSession(uid) != nil {
			online++
		}
	})
	addr := ""
	if s.Cfg != nil {
		addr = s.Cfg.GmAddr
	}
	if addr == "" {
		// 注：这里不需要处理 "off"——后台关闭时 gm_addr=off，服务根本不监听，
		// 该端点不可达。GmAddr 为空只发生在配置缺项，用默认值兜底。
		addr = defaultGmAddr
	}
	gmWriteJSON(w, http.StatusOK, gmStatus{
		Online:  online,
		Players: s.PlayerCount(),
		Addr:    addr,
		Version: gmVersion,
		TokenOn: s.gmToken() != "",
	})
}
