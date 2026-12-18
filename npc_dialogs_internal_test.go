package fs2server

import (
	worldpkg "fs2server/internal/world"
	"strings"
	"testing"
)

// TestNPCDialogData 测试 NPC 对话数据加载
func TestNPCDialogData(t *testing.T) {
	// 测试加载对话数据
	data, err := worldpkg.LoadNPCDialogData()
	if err != nil {
		t.Fatalf("加载 NPC 对话数据失败: %v", err)
	}

	if data == nil {
		t.Fatal("NPC 对话数据为 nil")
	}

	// 测试获取姬发的对话
	dialog := worldpkg.GetNPCDialog("姬发")
	if dialog == "" {
		t.Error("姬发的对话为空")
	}

	// 验证对话内容来自客户端脚本
	if !strings.Contains(dialog, "殷商残暴") {
		t.Errorf("姬发的对话内容不正确，期望包含'殷商残暴'，实际: %s", dialog)
	}

	// 测试不存在的NPC
	dialog = worldpkg.GetNPCDialog("不存在的NPC")
	if dialog != "" {
		t.Errorf("不存在的NPC应该返回空字符串，实际: %s", dialog)
	}

	// 测试获取所有对话
	dialogs := worldpkg.GetNPCDialogs("姬发")
	if len(dialogs) == 0 {
		t.Error("姬发应该有多条对话")
	}
}
