package world

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"sync"
)

// npc_dialogs.go —— 普通场景 NPC 对话数据层。
//
// 数据源：embed/data/npc_dialogs.json
// 对话内容来自客户端 const_string_table（data/info/mission/*.lua.dec）。
// 每个 NPC 可以有多条对话，点击"说说话"时随机显示一条。

// NPCDialogData 是 npc_dialogs.json 的顶层结构。
type NPCDialogData struct {
	Meta struct {
		Source  string `json:"source"`
		Note    string `json:"note"`
		Version string `json:"version"`
	} `json:"meta"`
	Dialogs map[string][]string `json:"dialogs"`
}

var (
	npcDialogOnce sync.Once
	npcDialogData *NPCDialogData
	npcDialogErr  error
)

// LoadNPCDialogData 加载 embed 的 npc_dialogs.json（单例）。
func LoadNPCDialogData() (*NPCDialogData, error) {
	npcDialogOnce.Do(func() {
		npcDialogData, npcDialogErr = loadNPCDialogDataFromFS(assets.EmbedAll)
	})
	return npcDialogData, npcDialogErr
}

func loadNPCDialogDataFromFS(fsys fs.FS) (*NPCDialogData, error) {
	raw, err := fs.ReadFile(fsys, "embed/data/npc_dialogs.json")
	if err != nil {
		return nil, fmt.Errorf("读 npc_dialogs.json: %w", err)
	}
	var d NPCDialogData
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("解析 npc_dialogs.json: %w", err)
	}
	return &d, nil
}

// GetNPCDialog 获取 NPC 的对话内容。如果有多条对话，返回第一条（或随机一条）。
// 找不到时返回空字符串。
func GetNPCDialog(npcName string) string {
	d, err := LoadNPCDialogData()
	if err != nil || d == nil {
		return ""
	}
	dialogs, ok := d.Dialogs[npcName]
	if !ok || len(dialogs) == 0 {
		return ""
	}
	// 目前返回第一条，后续可以改为随机
	return dialogs[0]
}

// GetNPCDialogs 获取 NPC 的所有对话内容。
func GetNPCDialogs(npcName string) []string {
	d, err := LoadNPCDialogData()
	if err != nil || d == nil {
		return nil
	}
	return d.Dialogs[npcName]
}
