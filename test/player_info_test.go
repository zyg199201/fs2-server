package test

import (
	"encoding/binary"
	"testing"

	"fs2server"
)

// test/player_info_test.go —— pid=82 player_info 帧布局守卫。
// Python stub_login.py:1464 的 msg_player_prop_s 共 5 字段：
//
//	[i32 uid][i32 version][str title][str name][i32 title_color]
//
// 真机进图崩溃（"网络协议错误"）根因：Go 版曾只发 [i32 uid][str name]，
// C++ 解析 uid 后把字符串长度当 version，字段错位越界崩溃。
// 进图与每个 NPC 都发 82，畸形帧会打崩客户端。

func TestBuildPlayerInfoLayout(t *testing.T) {
	p := fs2server.BuildPlayerInfo(100001, "测试号")
	if len(p) < 4 || binary.LittleEndian.Uint32(p[:4]) != 82 {
		t.Fatalf("帧头不是 82: %x", p)
	}
	pos := 4
	// [i32 uid][i32 version]
	if pos+8 > len(p) || binary.LittleEndian.Uint32(p[pos:pos+4]) != 100001 {
		t.Fatalf("uid 字段错: %x", p[pos:pos+4])
	}
	pos += 4
	if pos+4 > len(p) || binary.LittleEndian.Uint32(p[pos:pos+4]) != 0 {
		t.Fatalf("version 字段应为 0: %x", p[pos:pos+4])
	}
	pos += 4
	// [str title][str name]
	titleLen := binary.LittleEndian.Uint32(p[pos : pos+4])
	pos += 4
	if titleLen != 0 {
		t.Fatalf("默认 title 应为空串，长度=%d", titleLen)
	}
	pos += int(titleLen)
	if pos+4 > len(p) {
		t.Fatal("name 长度前缀缺失")
	}
	nameLen := binary.LittleEndian.Uint32(p[pos : pos+4])
	pos += 4
	if pos+int(nameLen) > len(p) || string(p[pos:pos+int(nameLen)]) != "测试号" {
		t.Fatalf("name 字段错: len=%d", nameLen)
	}
	pos += int(nameLen)
	// [i32 title_color]
	if pos+4 > len(p) {
		t.Fatal("缺 title_color 字段")
	}
	if binary.LittleEndian.Uint32(p[pos:pos+4]) != 0 {
		t.Fatalf("title_color 应为 0: %x", p[pos:pos+4])
	}
	pos += 4
	if pos != len(p) {
		t.Fatalf("帧长度 %d，期望 %d（多出字段）", len(p), pos)
	}
}
