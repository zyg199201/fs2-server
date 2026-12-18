package test

import (
	"errors"
	"fs2server/internal/config"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadConfigNotExistIsFsErrNotExist 锁定首次启动自动生成配置的判定基础：
// LoadConfig 对不存在的文件必须用 %w 包装错误，保证 errors.Is(err, fs.ErrNotExist)
// 能判中（main.go 靠它走"自动生成默认 ini"分支）。
// 曾经 main.go 用 os.IsNotExist 判断，而 os.IsNotExist 不解包 fmt.Errorf 的 %w
// 包装，导致"首次启动自动生成默认 ini"分支是死代码、首次启动必 fatal。
// 注意：本测试只约束 LoadConfig 的错误包装，拦不住 main.go 判断处改回
// os.IsNotExist 的回归；即使 LoadConfig 日后直接返回 *fs.PathError，
// errors.Is 也应当照常判中。
func TestLoadConfigNotExistIsFsErrNotExist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.ini")
	_, err := config.LoadConfig(path)
	if err == nil {
		t.Fatal("不存在的文件应当报错")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("errors.Is(err, fs.ErrNotExist) = false, err = %v", err)
	}
	// 反向断言：os.IsNotExist 对 %w 包装的错误判不中——这正是当年的死代码
	// 根因，用来锁定 LoadConfig 必须走 fmt.Errorf("%w") 的包装路径。
	if os.IsNotExist(err) {
		t.Fatal("os.IsNotExist 判中了，说明 LoadConfig 不再用 %w 包装 *fs.PathError")
	}
}

// TestSaveDefaultContent 检查自动生成的 server.ini 内容：四个默认键值 +
// 19800 端口冲突风险注释。
func TestSaveDefaultContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.ini")
	if err := config.DefaultConfig().SaveDefault(path); err != nil {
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
		"19800",
		"冲突",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("生成的 ini 缺少 %q:\n%s", want, text)
		}
	}
	// 生成的 ini 必须能被 LoadConfig 原样读回（roundtrip）。
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	def := config.DefaultConfig()
	if cfg.Addr != def.Addr || cfg.ServerID != def.ServerID ||
		cfg.PlayersDir != def.PlayersDir || cfg.LogDir != def.LogDir {
		t.Fatalf("roundtrip 不一致: got %+v, want %+v", cfg, def)
	}
}
