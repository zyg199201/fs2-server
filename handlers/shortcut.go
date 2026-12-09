package handlers

// handlers/shortcut.go —— 快捷栏保存 642/643 → PlayerState.Shortcuts。
//
// 642 普通栏、643 战斗栏，参数均为 (index 数组, link 数组)；单向协议不回包。
// 登录时由 login.go 的 sendShortcuts 以 620 回放。

import (
	"encoding/json"
	"log"

	"fs2server"
	"fs2server/proto"
)

const (
	fnServerShortcutSave       = "rpc_server_shortcut_save"        // 643：战斗栏
	fnServerShortcutNormalSave = "rpc_server_shortcut_normal_save" // 642：普通栏
)

// argStringList 读取字符串数组参数（兼容 []string 与 []interface{}）。
func argStringList(args []interface{}, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// shortcutEntries 把 (index 数组, link 数组) 合并成 620 的 shortcut_t 列表。
func shortcutEntries(args []interface{}, indexArg, linkArg int) []fs2server.ShortcutEntry {
	idxs := equip2ArgIDs(args, indexArg)
	links := argStringList(args, linkArg)
	n := len(idxs)
	if len(links) < n {
		n = len(links)
	}
	out := make([]fs2server.ShortcutEntry, 0, n)
	for i := 0; i < n; i++ {
		if idxs[i] <= 0 || links[i] == "" {
			continue
		}
		out = append(out, fs2server.ShortcutEntry{Index: idxs[i], Link: links[i]})
	}
	return out
}

// RegisterShortcutHandlers 注册 642/643 快捷栏保存（单向，不回包）。
func RegisterShortcutHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	reg := func(name string, isFight bool) {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("shortcut: rpc.cfg 缺 %s", name)
			return
		}
		dispatch[fi.ID] = equip2Handler{cfg: cfg, fn: func(st *fs2server.PlayerState, a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) bool {
			entries := shortcutEntries(args, 0, 1)
			d := fs2server.ParseShortcuts(st.Shortcuts)
			if isFight {
				d.Fight = entries
			} else {
				d.Normal = entries
			}
			raw, err := json.Marshal(d)
			if err != nil {
				log.Printf("shortcut: 序列化失败 uid=%d: %v", st.UID, err)
				return false
			}
			st.Shortcuts = string(raw)
			SaveAfter(a)
			return false
		}}
	}
	reg(fnServerShortcutNormalSave, false)
	reg(fnServerShortcutSave, true)
}
