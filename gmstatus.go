package fs2server

import (
	itembag "fs2server/internal/bag"
	"fs2server/internal/config"
	"net/http"
)

// gmstatus.go —— GM 控制台的 /api/status 状态端点。
//
// 页面顶部状态条靠它显示"服务正常 · 在线 N · 存档 M · 端口"。只读标量字段，
// 不碰 *PlayerState 的 map/slice（在线判定只看 session 是否存在）。

// gmStatus 是 GET /api/status 的响应。
type gmStatus struct {
	Online  int    `json:"online"`  // 当前在线角色数
	Players int    `json:"players"` // 内存档案表里的角色总数
	Items   int    `json:"items"`   // 物品元数据条数（分类树/搜索同源）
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
func (m *GMService) gmHandleStatus(w http.ResponseWriter, r *http.Request) {
	online := 0
	m.RangePlayers(func(uid uint32, _ *PlayerState) {
		if m.lookupSession(uid) != nil {
			online++
		}
	})
	addr := ""
	if m.Cfg != nil {
		addr = m.Cfg.GmAddr
	}
	if addr == "" {
		// 注：这里不需要处理 "off"——后台关闭时 gm_addr=off，服务根本不监听，
		// 该端点不可达。GmAddr 为空只发生在配置缺项，用默认值兜底。
		addr = config.DefaultGmAddr
	}
	// 物品总数：与分类树/搜索同一个懒加载索引，失败时 0。
	items := 0
	if err := itembag.EnsureItemMeta(); err == nil {
		items = len(itembag.ItemMetaMap())
	}
	gmWriteJSON(w, http.StatusOK, gmStatus{
		Online:  online,
		Players: m.PlayerCount(),
		Items:   items,
		Addr:    addr,
		Version: gmVersion,
		TokenOn: m.gmToken() != "",
	})
}
