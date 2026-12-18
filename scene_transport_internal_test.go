package fs2server

import (
	"fs2server/internal/assets"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

// scene_transport_internal_test.go —— 跨场景传送表（498 号协议实参来源）的守卫测试。
//
// 【为什么必须有这条测试】
// 498 号协议 rpc_server_goto_position 的实参是**传送表的 1-based 索引**
// （客户端 game/scene/transport.lua:12 用 ipairs 取 index，:17 写入 info.start.index，
// 再由 transport.lua:205/226/260 发出）。服务端本表若与客户端表顺序错位，
// 玩家点传送点会被送到**错误的地点**，且不会有任何报错 —— 属于静默数据事故。
//
// 本测试直接比对客户端原始 .dec 文件，逐条断言 start/dest 字符串一致。

// 客户端传送表原始文件（相对仓库根目录）。
const clientTransportFile = "../_offline/exported/data/info/info_scene_transport.lua.dec"

// 匹配一条传送记录里的 start = "..." 与 dest = "..."。
var (
	transportStartRe = regexp.MustCompile(`start\s*=\s*"([^"]*)"`)
	transportDestRe  = regexp.MustCompile(`dest\s*=\s*"([^"]*)"`)
)

// clientTransportEntries 从客户端 .dec 原文里按出现顺序抽出 (start, dest) 对。
func clientTransportEntries(t *testing.T) [][2]string {
	t.Helper()
	raw, err := os.ReadFile(clientTransportFile)
	if err != nil {
		t.Skipf("客户端传送表不可读（%v），跳过对齐校验", err)
	}
	s := string(raw)
	var out [][2]string
	for _, blk := range splitTransportBlocks(s) {
		ms := transportStartRe.FindStringSubmatch(blk)
		md := transportDestRe.FindStringSubmatch(blk)
		if ms == nil || md == nil {
			continue
		}
		out = append(out, [2]string{ms[1], md[1]})
	}
	return out
}

// splitTransportBlocks 把顶层表切成一个个 {...} 记录块。
func splitTransportBlocks(s string) []string {
	var blocks []string
	depth := 0
	start := -1
	for i, ch := range s {
		switch ch {
		case '{':
			depth++
			if depth == 2 { // 第 1 层是表本身，第 2 层是记录
				start = i + 1
			}
		case '}':
			if depth == 2 && start >= 0 {
				blocks = append(blocks, s[start:i])
				start = -1
			}
			depth--
		}
	}
	return blocks
}

// TestSceneTransportIndexAlignmentWithClient 断言服务端传送表与客户端表逐条对齐。
func TestSceneTransportIndexAlignmentWithClient(t *testing.T) {
	client := clientTransportEntries(t)
	if len(client) == 0 {
		t.Skip("客户端传送表解析为空，跳过")
	}

	d, err := LoadSceneTransportData()
	if err != nil {
		t.Fatalf("加载服务端传送表: %v", err)
	}
	if d.Count() != len(client) {
		t.Fatalf("传送表条目数不一致: 服务端 %d 条, 客户端 %d 条", d.Count(), len(client))
	}
	for i := range client {
		e, ok := d.ByIndex(int32(i + 1))
		if !ok {
			t.Fatalf("索引 %d 越界", i+1)
		}
		if e.Start != client[i][0] || e.Dest != client[i][1] {
			t.Fatalf("索引 %d 与客户端不一致: 服务端 start=%q dest=%q, 客户端 start=%q dest=%q",
				i+1, e.Start, e.Dest, client[i][0], client[i][1])
		}
	}
}

// TestSceneTransportByIndexBounds 断言索引越界返回 false（不 panic）。
func TestSceneTransportByIndexBounds(t *testing.T) {
	d, err := LoadSceneTransportData()
	if err != nil {
		t.Fatalf("加载服务端传送表: %v", err)
	}
	for _, bad := range []int32{0, -1, int32(d.Count()) + 1, int32(d.Count()) + 1000} {
		if _, ok := d.ByIndex(bad); ok {
			t.Fatalf("越界索引 %d 不应命中", bad)
		}
	}
	if _, ok := d.ByIndex(1); !ok {
		t.Fatal("索引 1 应命中")
	}
	if _, ok := d.ByIndex(int32(d.Count())); !ok {
		t.Fatalf("末位索引 %d 应命中", d.Count())
	}
}

// TestSceneTransportNilSafe 断言 nil 接收者安全（未注入传送表时不 panic）。
func TestSceneTransportNilSafe(t *testing.T) {
	var d *SceneTransportDataFile
	if _, ok := d.ByIndex(1); ok {
		t.Fatal("nil 表不应命中")
	}
	if d.Count() != 0 {
		t.Fatalf("nil 表条目数应为 0，实得 %d", d.Count())
	}
}

// TestSceneTransportFromFS 断言从任意 FS 加载的路径可用（可测试性）。
func TestSceneTransportFromFS(t *testing.T) {
	d, err := LoadSceneTransportDataFromFS(assets.EmbedAll)
	if err != nil {
		t.Fatalf("从 embed 加载: %v", err)
	}
	if d.Count() == 0 {
		t.Fatal("传送表不应为空")
	}
	var _ fs.FS = assets.EmbedAll
	_ = strings.TrimSpace("")
}
