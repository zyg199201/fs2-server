package fs2server

import (
	"testing"
)

// TestXuanGuanStartChallengeHandler 测试开始挑战处理器
func TestXuanGuanStartChallengeHandler(t *testing.T) {
	srv := NewServer(nil)
	handler := XuanGuanStartChallenge{Server: srv}

	if handler.Server == nil {
		t.Fatal("处理器 Server 为空")
	}

	// 测试 nil 安全
	handler.Handle(nil, nil)
	handler.Handle(&PlayerActor{UID: 999}, nil) // 不存在的 uid
}

// TestXuanGuanPopSkipPanelHandler 测试跳层面板处理器
func TestXuanGuanPopSkipPanelHandler(t *testing.T) {
	srv := NewServer(nil)
	handler := XuanGuanPopSkipPanel{Server: srv}

	if handler.Server == nil {
		t.Fatal("处理器 Server 为空")
	}

	// 测试 nil 安全
	handler.Handle(nil, nil)
	handler.Handle(&PlayerActor{UID: 999}, nil)
}

// TestXuanGuanSkipLevelsHandler 测试跳层处理器
func TestXuanGuanSkipLevelsHandler(t *testing.T) {
	srv := NewServer(nil)
	handler := XuanGuanSkipLevels{Server: srv}

	if handler.Server == nil {
		t.Fatal("处理器 Server 为空")
	}

	// 测试 nil 安全
	handler.Handle(nil, nil)
	handler.Handle(&PlayerActor{UID: 999}, nil)
}

// TestRegisterXuanGuanHandlers 测试获取处理器映射
func TestRegisterXuanGuanHandlers(t *testing.T) {
	srv := NewServer(nil)

	handlers := GetXuanGuanHandlers(srv)

	// 验证注册成功
	if _, ok := handlers[1120]; !ok {
		t.Error("1120 开始挑战处理器未注册")
	}
	if _, ok := handlers[1117]; !ok {
		t.Error("1117 跳层面板处理器未注册")
	}
	if _, ok := handlers[1119]; !ok {
		t.Error("1119 跳层处理器未注册")
	}
}
