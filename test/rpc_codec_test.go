package test

import (
	"encoding/binary"
	"testing"

	"fs2server/proto"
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
