package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGmAuditAppendAndListNewestFirst 追加两条后列表最新在前，且落盘 JSONL 两行。
func TestGmAuditAppendAndListNewestFirst(t *testing.T) {
	dir := t.TempDir()
	s := &Server{Cfg: &config.ServerConfig{LogDir: dir}}
	s.GM().GmAuditAppend(GmAuditEntry{Action: "send", Target: "100003", Detail: "YP01003x1", OK: true})
	s.GM().GmAuditAppend(GmAuditEntry{Action: "send", Target: "100005", Detail: "fail", OK: false})

	list := s.GM().GmAuditList(10)
	if len(list) != 2 {
		t.Fatalf("len=%d want 2", len(list))
	}
	if list[0].Target != "100005" {
		t.Fatalf("最新应在前: %+v", list)
	}
	if list[0].Time == "" {
		t.Fatal("Time 应自动填充")
	}

	raw, err := os.ReadFile(filepath.Join(dir, "gm_audit.log"))
	if err != nil {
		t.Fatalf("读审计文件失败: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("落盘行数=%d want 2", len(lines))
	}
	var e GmAuditEntry
	if err := json.Unmarshal([]byte(lines[1]), &e); err != nil {
		t.Fatalf("JSONL 解析失败: %v", err)
	}
	if e.Target != "100005" || e.OK {
		t.Fatalf("落盘内容不符: %+v", e)
	}
}

// TestGmAuditRingKeepsLast500 环形缓冲只保留最近 500 条。
func TestGmAuditRingKeepsLast500(t *testing.T) {
	s := &Server{Cfg: &config.ServerConfig{LogDir: t.TempDir()}}
	for i := 0; i < 600; i++ {
		s.GM().GmAuditAppend(GmAuditEntry{Action: "x", Target: fmt.Sprint(i)})
	}
	list := s.GM().GmAuditList(10000)
	if len(list) != 500 {
		t.Fatalf("len=%d want 500", len(list))
	}
	// 最新在前：第 599 条应在首位。
	if list[0].Target != "599" {
		t.Fatalf("首位=%s want 599", list[0].Target)
	}
}
