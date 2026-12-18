package fs2server

// shortcut_state.go —— 快捷栏存档字段写入边界。
// handler 负责解析提交内容并序列化，写入存档字段统一收口到这里。

// SetShortcuts 写入玩家快捷栏 JSON 字符串。
func SetShortcuts(st *PlayerState, raw string) {
	if st == nil {
		return
	}
	st.Shortcuts = raw
}
