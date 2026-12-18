package test

import (
	"encoding/binary"
	"testing"

	"fs2server/internal/protocol"
)

func TestPackUnpackRoundtrip(t *testing.T) {
	cfg := loadCfg(t)
	// 选一条 c_imp:0 且参数全为 int32 的函数
	fi := cfg.ByName("rpc_server_chat")
	if fi == nil {
		t.Fatal("rpc_server_chat missing")
	}

	// 用空值组一个包
	values := make([]interface{}, len(fi.ArgList)-2)
	for i := range values {
		a := fi.ArgList[i+2]
		switch {
		case a.StructIndex != 0:
			values[i] = map[string]interface{}{}
		case a.ArtType == 1:
			values[i] = ""
		case a.ArtType == 5:
			values[i] = []byte{}
		default:
			values[i] = int32(0)
		}
	}
	pak, err := proto.PackCall(cfg, fi.ID, values)
	if err != nil {
		t.Fatal(err)
	}

	got, err := proto.UnpackCall(cfg, fi.ID, pak)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(values) {
		t.Fatalf("len got=%d want=%d", len(got), len(values))
	}
}

func TestPackCallEmptyArgs(t *testing.T) {
	cfg := loadCfg(t)
	// 找一条 arg_count=0 的 C2S 函数
	var target *proto.FuncInfo
	for _, f := range cfg.ServerFuncs {
		if len(f.ArgList) == 1 {
			target = f
			break
		}
	}
	if target == nil {
		t.Skip("no zero-arg function found")
	}
	pak, err := proto.PackCall(cfg, target.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pak.Bytes()) != 4 {
		t.Fatalf("empty call bytes=%d want=4 (pid only)", len(pak.Bytes()))
	}
}

func TestUnpackNegativeLengthFails(t *testing.T) {
	cfg := loadCfg(t)
	// 找一条首个有效参数 array==-1（长度前缀）的 C2S 函数；rpc_server_chat 首个参数是 -2
	var fi *proto.FuncInfo
	for _, f := range cfg.ServerFuncs {
		if len(f.ArgList) > 2 && f.ArgList[2].Array == -1 {
			fi = f
			break
		}
	}
	if fi == nil {
		t.Fatal("no function with array==-1 first arg found")
	}
	// 伪造帧：pid + int32(-1)
	raw := make([]byte, 8)
	binary.LittleEndian.PutUint32(raw[0:4], uint32(fi.ID))
	binary.LittleEndian.PutUint32(raw[4:8], 0x80000000)
	pak, err := proto.ParseFPacket(raw)
	if err != nil {
		t.Fatal(err)
	}

	var got []interface{}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("UnpackCall panicked on negative length: %v", r)
			}
		}()
		got, err = proto.UnpackCall(cfg, fi.ID, pak)
	}()
	if err == nil {
		t.Fatalf("UnpackCall negative length: err=nil got=%v want error", got)
	}
}

// TestCodecFirstArgIsCtxPlaceholder 锁死"丢首参"是两端对称的 ctx 占位设计，
// 不是 bug：ArgList[0] 是 ctx 占位、ArgList[1] 是首参占位，PackCall/UnpackCall
// 都从 ArgList[2] 开始，所以线上有效参数 = arg_count-1，两端一致不丢数据。
// 任何人"修复"成从 ArgList[1] 开始，本测试会立刻红（客户端侧仍按旧约定发）。
func TestCodecFirstArgIsCtxPlaceholder(t *testing.T) {
	cfg := loadCfg(t)

	// fid 1000 = rpc_server_shajie_member_confirm，arg_count=3 全 int32
	// → 有效参数 2 枚（首参是 ctx 占位）
	fi := cfg.ByID(1000)
	if fi == nil {
		t.Fatal("fid 1000 missing")
	}
	if got := len(fi.ArgList) - 2; got != 2 {
		t.Fatalf("fid 1000 有效参数=%d want=2（arg_count=%d）", got, len(fi.ArgList)-1)
	}
	pak, err := proto.PackCall(cfg, 1000, []interface{}{int32(11), int32(22)})
	if err != nil {
		t.Fatalf("PackCall(1000): %v", err)
	}
	got, err := proto.UnpackCall(cfg, 1000, pak)
	if err != nil {
		t.Fatalf("UnpackCall(1000): %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("fid 1000 解出 %d 个值 want=2: %#v", len(got), got)
	}
	if got[0] != int32(11) || got[1] != int32(22) {
		t.Fatalf("fid 1000 args=%#v want=[11 22]（首参被丢或串位）", got)
	}

	// fid 999 = rpc_server_shajie_leader_setting，arg_count=2（int32 + struct）
	// → 有效参数 1 枚，且必须是 struct（map）
	fi = cfg.ByID(999)
	if fi == nil {
		t.Fatal("fid 999 missing")
	}
	pak, err = proto.PackCall(cfg, 999, []interface{}{map[string]interface{}{}})
	if err != nil {
		t.Fatalf("PackCall(999): %v", err)
	}
	got, err = proto.UnpackCall(cfg, 999, pak)
	if err != nil {
		t.Fatalf("UnpackCall(999): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("fid 999 解出 %d 个值 want=1: %#v", len(got), got)
	}
	if _, ok := got[0].(map[string]interface{}); !ok {
		t.Fatalf("fid 999 唯一值应为 struct(map)，实得 %T", got[0])
	}
}
