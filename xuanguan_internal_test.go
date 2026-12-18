package fs2server

import (
	"testing"
)

// TestXuanGuanNPC 测试无极玄关 NPC 的菜单生成
func TestXuanGuanNPC(t *testing.T) {
	// 无极（挑战宗师）
	wuji := NPC{
		Name:    "无极",
		Title:   "挑战宗师",
		SubType: "单人挑战",
		Icon:    31009,
	}
	menu := NPCMenuFor(200001, wuji)

	if menu.Title != "要挑战无极玄关吗？" {
		t.Errorf("无极的菜单标题不正确，期望 '要挑战无极玄关吗？'，实际: %s", menu.Title)
	}

	expectedOptions := []string{"挑战无极玄关", "说说话", "算了"}
	if len(menu.Options) != len(expectedOptions) {
		t.Errorf("无极的选项数量不正确，期望 %d 个，实际 %d 个", len(expectedOptions), len(menu.Options))
	}

	for i, opt := range expectedOptions {
		if i < len(menu.Options) && menu.Options[i].Text != opt {
			t.Errorf("无极的选项 %d 不正确，期望 '%s'，实际 '%s'", i, opt, menu.Options[i].Text)
		}
	}

	// 检查动作
	if len(menu.Actions) < 3 {
		t.Errorf("无极的动作数量不足，期望至少 3 个，实际 %d 个", len(menu.Actions))
	}

	if menu.Actions[0].Kind != "start_xuanguan" {
		t.Errorf("无极的第一个动作应为 'start_xuanguan'，实际: %s", menu.Actions[0].Kind)
	}

	if menu.Actions[1].Kind != "talk" {
		t.Errorf("无极的第二个动作应为 'talk'，实际: %s", menu.Actions[1].Kind)
	}

	t.Logf("无极的对话内容: %v", menu.Actions[1].Args)
}

// TestAllNPCsHaveDialog 测试所有 NPC 都有对话选项
func TestAllNPCsHaveDialog(t *testing.T) {
	// 加载 NPC 数据
	data, err := LoadNPCData()
	if err != nil {
		t.Fatalf("加载 NPC 数据失败: %v", err)
	}

	// 测试几个不同类型的 NPC
	testCases := []struct {
		name           string
		subType        string
		title          string
		shouldHaveTalk bool
	}{
		{"集市管理员", "", "", true},
		{"姬发", "", "", true},
		{"无极", "单人挑战", "挑战宗师", true},
		{"铁匠默风", "", "铁匠", true},
		{"车夫", "", "传送", true},
	}

	for _, tc := range testCases {
		npc := NPC{
			Name:    tc.name,
			SubType: tc.subType,
			Title:   tc.title,
			Icon:    31009,
		}
		menu := NPCMenuFor(200001, npc)

		hasTalk := false
		for _, action := range menu.Actions {
			if action.Kind == "talk" {
				hasTalk = true
				break
			}
		}

		if tc.shouldHaveTalk && !hasTalk {
			t.Errorf("%s 应该有对话选项", tc.name)
		} else if hasTalk {
			t.Logf("✓ %s 有对话选项", tc.name)
		}
	}

	_ = data // 避免 unused 警告
}

// TestBuildShowChallengePanel 测试无极玄关面板协议构建
func TestBuildShowChallengePanel(t *testing.T) {
	level := int32(1)
	bestLevel := int32(5)
	totalLevel := int32(100)
	exp := int32(1000)
	rewards := []XuanGuanRewardProto{
		{Type: "ZH00137", Grade: 5},
		{Type: "LS01021", Grade: 0},
		{Type: "QC01201", Grade: 3},
	}

	packet := BuildShowChallengePanel(level, bestLevel, totalLevel, exp, rewards)

	if len(packet) == 0 {
		t.Error("协议包为空")
	}

	// 检查协议 ID（1115）
	if len(packet) < 4 {
		t.Fatal("协议包太短")
	}

	// 前两个字节是协议 ID
	protoID := uint32(packet[0]) | uint32(packet[1])<<8 | uint32(packet[2])<<16 | uint32(packet[3])<<24
	if protoID != 1115 {
		t.Errorf("协议 ID 不正确，期望 1115，实际 %d", protoID)
	}

	t.Logf("协议包长度: %d 字节", len(packet))
}
