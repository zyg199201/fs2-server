package test

import (
	"os"
	"path/filepath"
	"testing"

	"fs2server/internal/protocol"
)

func loadCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("read rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRpcCfgParseCount(t *testing.T) {
	cfg := loadCfg(t)
	// 已知：rpc.cfg 共 1679 条 function_id（2026-12-08 排行榜修复新增 1900/1901）
	total := len(cfg.ServerFuncs) + len(cfg.ClientFuncs)
	if total != 1679 {
		t.Fatalf("funcs total=%d want=1679 (server=%d client=%d)",
			total, len(cfg.ServerFuncs), len(cfg.ClientFuncs))
	}
}

func TestRpcCfgByName(t *testing.T) {
	cfg := loadCfg(t)
	for _, name := range []string{
		"rpc_server_create_team",
		"rpc_client_update_status",
		"rpc_server_chat",
		"rpc_server_add_friend",
		// brief 原文写的是 rpc_server_trade_begin，但 rpc.cfg 里没有该名（只有 rpc_client_trade_begin，fid=662）
		"rpc_client_trade_begin",
	} {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("missing func %q", name)
		}
	}
}

func TestRpcCfgByIDConsistency(t *testing.T) {
	cfg := loadCfg(t)
	for fid, _ := range cfg.ServerFuncs {
		if got := cfg.ByID(fid); got == nil {
			t.Fatalf("ByID(%d) nil", fid)
		}
	}
	if len(cfg.ServerFuncs) == 0 {
		t.Fatal("no server funcs")
	}
}

func TestRpcCfgStructIndex(t *testing.T) {
	cfg := loadCfg(t)
	if len(cfg.Structs) < 100 {
		t.Fatalf("too few structs: %d", len(cfg.Structs))
	}
	if s := cfg.StructByIndex(1); s == nil {
		t.Fatal("struct 1 missing")
	}
}
