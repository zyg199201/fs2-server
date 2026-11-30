package test

import (
	"testing"

	"fs2server/proto"
)

func TestPackUnpackRoundtrip(t *testing.T) {
	cfg := loadCfg(t)
	// 选一条 c_imp:0 且参数全为 int32 的函数
	fi := cfg.ByName("rpc_server_chat")
	if fi == nil { t.Fatal("rpc_server_chat missing") }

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
	if err != nil { t.Fatal(err) }

	got, err := proto.UnpackCall(cfg, fi.ID, pak)
	if err != nil { t.Fatal(err) }
	if len(got) != len(values) {
		t.Fatalf("len got=%d want=%d", len(got), len(values))
	}
}

func TestPackCallEmptyArgs(t *testing.T) {
	cfg := loadCfg(t)
	// 找一条 arg_count=0 的 C2S 函数
	var target *proto.FuncInfo
	for _, f := range cfg.ServerFuncs {
		if len(f.ArgList) == 1 { target = f; break }
	}
	if target == nil { t.Skip("no zero-arg function found") }
	pak, err := proto.PackCall(cfg, target.ID, nil)
	if err != nil { t.Fatal(err) }
	if len(pak.Bytes()) != 4 {
		t.Fatalf("empty call bytes=%d want=4 (pid only)", len(pak.Bytes()))
	}
}