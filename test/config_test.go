package test

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"fs2server"
)

// TestLoadConfigNotExistIsFsErrNotExist 锁定首次启动自动生成配置的判定基础：
// LoadConfig 对不存在的文件返回的错误必须能被 errors.Is(err, fs.ErrNotExist) 判中。
// 曾经 main.go 用 os.IsNotExist 判断，而 os.IsNotExist 不解包 fmt.Errorf 的 %w
// 包装，导致"首次启动自动生成默认 ini"分支是死代码、首次启动必 fatal。
func TestLoadConfigNotExistIsFsErrNotExist(t *testing.T) {
	dir := t.TempDir()
	_, err := fs2server.LoadConfig(dir + "/server.ini")
	if err == nil {
		t.Fatal("不存在的文件应当报错")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false, err = %v", err)
	}
	// 反向锁定历史缺陷：os.IsNotExist 判不中（保留此断言防止有人改回去）。
	if os.IsNotExist(err) {
		t.Fatal("os.IsNotExist 不应判中 %w 包装的错误（这正是当年的死代码根因）")
	}
}

// TestSaveDefaultContent 检查自动生成的 server.ini 内容：四个默认键值 +
// 19800 端口冲突风险注释。
func TestSaveDefaultContent(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/server.ini"
	if err := fs2server.DefaultConfig().SaveDefault(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"addr=0.0.0.0:19800",
		"server_id=104001",
		"players_dir=players",
		"log_dir=logs",
		"19800 与原版 Python 模拟器冲突风险",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("生成的 ini 缺少 %q:\n%s", want, text)
		}
	}
	// 生成的 ini 必须能被 LoadConfig 原样读回（roundtrip）。
	cfg, err := fs2server.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	def := fs2server.DefaultConfig()
	if cfg.Addr != def.Addr || cfg.ServerID != def.ServerID ||
		cfg.PlayersDir != def.PlayersDir || cfg.LogDir != def.LogDir {
		t.Fatalf("roundtrip 不一致: got %+v, want %+v", cfg, def)
	}
}
