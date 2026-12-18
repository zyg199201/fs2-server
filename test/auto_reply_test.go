package test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"fs2server/internal/protocol"
)

// loadAutoCfg 载入 rpc.cfg（与 loadFriendCfg 同一来源，不另造配置）。
func loadAutoCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

// TestAutoReplyHandMapped 逐条锁定 rpc_auto.py:48-57 手工补的那 8 条映射 ——
// 它们是登录主链路（version/verify/login_key/login/new_uid/fast_register/player_info），
// 名字不同名，只能靠硬编码。任何一条回归都会让 Python 模拟器跑通的那条链路断掉。
func TestAutoReplyHandMapped(t *testing.T) {
	cfg := loadAutoCfg(t)
	ar := proto.NewAutoResponder(cfg)

	want := map[int]int{
		2: 3, 60: 266, 62: 264, 63: 275, 64: 270, 66: 271, 71: 260, 80: 82,
	}
	for sid, cid := range want {
		if got := ar.ClientFor(sid); got != cid {
			t.Fatalf("ClientFor(%d)=%d，期望 %d", sid, got, cid)
		}
		if fi := cfg.ClientFuncs[cid]; fi == nil {
			t.Fatalf("client fid %d 不在 rpc.cfg 的 client 表里", cid)
		}
	}
	if len(want) != 8 {
		t.Fatalf("手工映射应为 8 条，实际 %d 条", len(want))
	}
}

// TestAutoReplySameName 校验"去掉前缀同名即配对"这条通用规则。
// rpc_server_move(37) → rpc_client_move(30)，取自 embed/rpc.cfg 的 function_name 行。
func TestAutoReplySameName(t *testing.T) {
	cfg := loadAutoCfg(t)
	ar := proto.NewAutoResponder(cfg)

	srv := cfg.ByName("rpc_server_move")
	cli := cfg.ByName("rpc_client_move")
	if srv == nil || cli == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_move / rpc_client_move")
	}
	if got := ar.ClientFor(srv.ID); got != cli.ID {
		t.Fatalf("ClientFor(%d)=%d，期望 %d", srv.ID, got, cli.ID)
	}
	if srv.ID == cli.ID {
		t.Fatalf("sanity: 两个 fid 相同 %d", srv.ID)
	}
}

// TestAutoReplyMappingParity 与 Python 模拟器做基数对照：
// `PYTHONPATH=. python -c "from fs2_emu.rpc_auto import AutoResponder;
//
//	print(AutoResponder(r'E:/封神2/fs2_server/embed/rpc.cfg').stats())"`
//
// 实测 stats = {'server_funcs': 794, 'client_funcs': 885, 'mapped': 310}。
// 2026-12-08 排行榜修复新增 1900/1901（灵兽总榜），基线上调 1。
// mapped 的口径是"去掉前缀同名配对 + 8 条手工映射"的去重后条数。
func TestAutoReplyMappingParity(t *testing.T) {
	cfg := loadAutoCfg(t)
	if len(cfg.ServerFuncs) != 794 || len(cfg.ClientFuncs) != 885 {
		t.Fatalf("rpc.cfg 解析口径与 Python 不符：server=%d client=%d（期望 794/885）",
			len(cfg.ServerFuncs), len(cfg.ClientFuncs))
	}
	ar := proto.NewAutoResponder(cfg)
	mapped := 0
	for sid := range cfg.ServerFuncs {
		if ar.ClientFor(sid) != 0 {
			mapped++
		}
	}
	if mapped != 310 {
		t.Fatalf("已映射 %d 条，Python AutoResponder.stats()['mapped']=310", mapped)
	}
}

// TestAutoReplyBuildEmpty 双验收：
//  1. 字节级对照 Python `build_empty_for_server` 的真实输出（golden 写死在下面），
//     防止"零值编码规则"写错（比如 string 误发 4 字节 0x00）。
//  2. 帧能被 proto.UnpackCall 逐字段解包且**零字节未消费**（照抄 test/friend_test.go
//     对 527 帧的写法）——这是防槽位错位假绿的关键。
func TestAutoReplyBuildEmpty(t *testing.T) {
	cfg := loadAutoCfg(t)
	ar := proto.NewAutoResponder(cfg)

	golden := []struct {
		serverPID int
		hex       string
	}{
		{2, "030000000000000000000000"},
		{37, "1e000000000000000000000000000000"},
		{60, "0a010000000000000000000000000000"},
		{64, "0e0100000000000000000000"},
		{66, "0f0100000000000000000000"},
		{80, "520000000000000000000000000000000000000000000000"},
	}
	for _, g := range golden {
		frame, ok := ar.BuildEmptyForServer(g.serverPID)
		if !ok {
			t.Fatalf("BuildEmptyForServer(%d) 返回 ok=false", g.serverPID)
		}
		if h := hex.EncodeToString(frame); h != g.hex {
			t.Fatalf("serverPID=%d: Go=%s\n       Python golden=%s", g.serverPID, h, g.hex)
		}
		if len(frame) < 4 {
			t.Fatalf("serverPID=%d: 帧只有 %d 字节，连 [4:pid] 都不够", g.serverPID, len(frame))
		}
	}

	// 三个含结构体 / 长度前缀数组参数的 S2C 帧，逐字段解包 + 0 字节未消费。
	// 266 是 struct 单值 + struct 长度前缀数组；270/82 是 struct 单值（含 string 字段）。
	for _, pc := range []struct{ serverPID, cid int }{
		{60, 266}, {64, 270}, {80, 82},
	} {
		if got := ar.ClientFor(pc.serverPID); got != pc.cid {
			t.Fatalf("ClientFor(%d)=%d，期望 %d", pc.serverPID, got, pc.cid)
		}
		frame, ok := ar.BuildEmptyForServer(pc.serverPID)
		if !ok {
			t.Fatalf("BuildEmptyForServer(%d) 返回 ok=false", pc.serverPID)
		}
		pak, err := proto.ParseFPacket(frame)
		if err != nil {
			t.Fatalf("解析 fid %d 帧: %v", pc.cid, err)
		}
		if int(pak.PID()) != pc.cid {
			t.Fatalf("fid %d 帧头 pid=%d（下行帧是 [4:pid][args...]，不能再加长度前缀）",
				pc.cid, pak.PID())
		}
		if _, err := proto.UnpackCall(cfg, pc.cid, pak); err != nil {
			t.Fatalf("UnpackCall(%d): %v", pc.cid, err)
		}
		if left := pak.Len() - pak.Pos(); left != 0 {
			t.Fatalf("fid %d 有 %d 字节未消费（零值槽位错位）", pc.cid, left)
		}
	}

	// 266 = rpc_client_verify_return：verify_t{result=0, msg=""} + class31[] count=0。
	// 展开逐字段看一遍，确认"string 零值 = <I 0 长度前缀"这条规则真的生效。
	frame, _ := ar.BuildEmptyForServer(60)
	pak, _ := proto.ParseFPacket(frame)
	args, err := proto.UnpackCall(cfg, 266, pak)
	if err != nil {
		t.Fatalf("UnpackCall 266: %v", err)
	}
	if len(args) != 2 {
		t.Fatalf("266 解出 %d 个参数，期望 2（verify_t + class31[]）", len(args))
	}
	ret, ok := args[0].(map[string]interface{})
	if !ok {
		t.Fatalf("266 首个参数不是 struct map：%T", args[0])
	}
	if v := ret["result"]; v != int32(0) {
		t.Fatalf("verify_t.result=%v，期望 int32(0)", v)
	}
	if v := ret["msg"]; v != "" {
		t.Fatalf("verify_t.msg=%q，期望空串（string 零值是 <I 0 不是 4 字节 0x00）", v)
	}
	list, ok := args[1].([]interface{})
	if !ok {
		t.Fatalf("266 第二个参数不是数组：%T", args[1])
	}
	if len(list) != 0 {
		t.Fatalf("长度前缀数组零值应为 count=0，实际 %d 项", len(list))
	}
}

// TestAutoReplyNoClient 没有配对 client 的 server fid 必须返回 (nil, false)，
// 而不是发出一个瞎编的帧。rpc_server_click_npc(36) 在 rpc.cfg 里没有 rpc_client_click_npc。
func TestAutoReplyNoClient(t *testing.T) {
	cfg := loadAutoCfg(t)
	ar := proto.NewAutoResponder(cfg)

	srv := cfg.ByName("rpc_server_click_npc")
	if srv == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_click_npc")
	}
	if got := ar.ClientFor(srv.ID); got != 0 {
		t.Fatalf("ClientFor(%d)=%d，期望 0（无配对）", srv.ID, got)
	}
	frame, ok := ar.BuildEmptyForServer(srv.ID)
	if ok || frame != nil {
		t.Fatalf("无配对的 server fid %d 应返回 (nil, false)，实际 ok=%v frame=%x", srv.ID, ok, frame)
	}

	// 完全陌生的 fid 也一样
	if _, ok := ar.BuildEmptyForServer(0x7fffffff); ok {
		t.Fatal("陌生 fid 不应返回 ok=true")
	}
}
