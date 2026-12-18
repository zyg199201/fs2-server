package handlers

// handlers/shortcut.go —— 快捷栏保存 642/643 → PlayerState.Shortcuts。
//
// 642 普通栏、643 战斗栏，参数均为 (index 数组, link 数组)；单向协议不回包。
// 登录时由 login.go 的 sendFightShortcut / sendNormalShortcut 以 620 回放
// （战斗页 index=1、普通页 index=0；见 fs2server/shortcut_fill.go）。

import (
	"encoding/json"
	"log"

	"fs2server"
	"fs2server/internal/protocol"
)

const (
	fnServerShortcutSave       = "rpc_server_shortcut_save"        // 643：战斗栏
	fnServerShortcutNormalSave = "rpc_server_shortcut_normal_save" // 642：普通栏
)

// shortcutEntries 把已严格校验的 (index 数组, link 数组) 合并成 620 的 shortcut_t 列表。
func shortcutEntries(idxs []int32, links []string) []fs2server.ShortcutEntry {
	out := make([]fs2server.ShortcutEntry, 0, len(idxs))
	for i := range idxs {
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
			opName := fnServerShortcutNormalSave
			if isFight {
				opName = fnServerShortcutSave
			}
			if !guardArgCount(a, opName, args, 2, 2) {
				return false
			}
			idxs, ok := guardInt32ListAllowEmpty(a, opName, args, 0, 64)
			if !ok {
				return false
			}
			links, ok := guardStringListAllowEmpty(a, opName, args, 1, 64)
			if !ok {
				return false
			}
			if len(idxs) != len(links) {
				reject(a, opName, "shortcut index/link length mismatch")
				return false
			}
			for _, link := range links {
				if len(link) > 128 {
					reject(a, opName, "shortcut link too long")
					return false
				}
			}
			entries := shortcutEntries(idxs, links)
			d := fs2server.ParseShortcuts(st.Shortcuts)
			if isFight {
				d.Fight = entries
				// 三个职业系的技能完全不同：按当前系各存一份，切回来时能恢复
				// 玩家自己的摆法（登录/切系读取 by_depart[前缀]）。
				if prefix := fs2server.PlayerSkillPrefix(st); prefix != "" {
					if d.ByDepart == nil {
						d.ByDepart = make(map[string][]fs2server.ShortcutEntry, 1)
					}
					d.ByDepart[prefix] = entries
				}
			} else {
				d.Normal = entries
			}
			raw, err := json.Marshal(d)
			if err != nil {
				log.Printf("shortcut: 序列化失败 uid=%d: %v", st.UID, err)
				return false
			}
			fs2server.SetShortcuts(st, string(raw))
			SaveAfter(a)
			return false
		}}
	}
	reg(fnServerShortcutNormalSave, false)
	reg(fnServerShortcutSave, true)
}
