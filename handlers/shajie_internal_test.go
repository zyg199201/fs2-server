package handlers

import (
	"encoding/binary"
	"testing"
	"time"

	"fs2server"
	"fs2server/proto"
)

// shajie_internal_test.go —— E1（660→651 / 661→653）的 wire 级回归守卫。
//
// 不测 handler 内部字段，而是 actor.Out 取真帧 → ParseFPacket → UnpackCall，
// 与客户端实际收到的一帧完全同构（复用 team_broadcast_internal_test.go 的
// waitOneFrame 与本包 loadSummonCfg 的 rpc.cfg 加载助手）。

func newShajieFixture(t *testing.T) (*proto.RpcConfig, *fs2server.ShajieDataFile, *fs2server.PlayerActor) {
	t.Helper()
	cfg := loadSummonCfg(t)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	a := &fs2server.PlayerActor{
		UID:   1,
		State: &fs2server.PlayerState{UID: 1, Name: "p", SceneID: 1001, Level: 30},
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 8),
	}
	return cfg, data, a
}

// readShajieReply 取一帧并校验 pid，返回 UnpackCall 的有效值列表。
func readShajieReply(t *testing.T, cfg *proto.RpcConfig, a *fs2server.PlayerActor, fid int) []interface{} {
	t.Helper()
	frame := waitOneFrame(t, a, 2*time.Second)
	if got := int(binary.LittleEndian.Uint32(frame[:4])); got != fid {
		t.Fatalf("回包 pid=%d want %d", got, fid)
	}
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket: %v", err)
	}
	got, err := proto.UnpackCall(cfg, fid, pak)
	if err != nil {
		t.Fatalf("UnpackCall(%d): %v", fid, err)
	}
	return got
}

// TestShajieInfoReq_660to651：660 无实参 → 651 一条 class112 数组，
// 每项含 shajie_name/open_time 两字段，名字与权威主表一致。
func TestShajieInfoReq_660to651(t *testing.T) {
	cfg, data, a := newShajieFixture(t)
	h := ShajieInfoReq{Cfg: cfg, Data: data}

	// 660 的 ctx 参数两端跳过：wire 无实参，传 nil 也不能崩。
	h.Handle(a, nil)

	fid := cfg.ByName(fnClientShajieInfo).ID
	got := readShajieReply(t, cfg, a, fid)
	// 651 wire 值数 = arg_count-1 = 1（class112 数组）；int32 槽位不上线。
	if len(got) != 1 {
		t.Fatalf("651 有效参数=%d want 1", len(got))
	}
	list, ok := got[0].([]interface{})
	if !ok {
		t.Fatalf("651 参数类型 %T want []interface{}", got[0])
	}
	if len(list) != len(data.Copies) {
		t.Fatalf("651 列表=%d want=%d（权威主表条目数）", len(list), len(data.Copies))
	}
	wantNames := data.Names()
	for i, raw := range list {
		item, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("列表项[%d] 类型 %T", i, raw)
		}
		if _, ok := item["shajie_name"]; !ok {
			t.Fatalf("列表项[%d] 缺 shajie_name: %v", i, item)
		}
		ot, ok := item["open_time"].(int32)
		if !ok || ot != 0 {
			t.Fatalf("列表项[%d].open_time=%v want int32(0)（常开）", i, item["open_time"])
		}
		if item["shajie_name"] != wantNames[i] {
			t.Fatalf("列表项[%d]=%v want %q（顺序来自导出数据）", i, item["shajie_name"], wantNames[i])
		}
	}
}

// TestShajieStepReq_661to653：map 形状（unpackStruct 真实产出）与 slice 形状
// （客户端两参调用点）都要能回 653，字段与请求一致，equip_list 为空。
func TestShajieStepReq_661to653(t *testing.T) {
	cfg, data, a := newShajieFixture(t)
	h := ShajieStepReq{Cfg: cfg, Data: data}
	fid := cfg.ByName(fnClientShajieStep).ID

	cases := []struct {
		name string
		args []interface{}
	}{
		{
			name: "map（proto.unpackStruct 产出）",
			args: []interface{}{map[string]interface{}{
				"shajie_name": "轩辕坟洞", "diffcult": "神话", "step": int32(1),
			}},
		},
		{
			name: "slice（客户端表写法）",
			args: []interface{}{[]interface{}{"轩辕坟洞", "困难", int32(2)}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.Handle(a, tc.args)
			got := readShajieReply(t, cfg, a, fid)
			// 653 wire 值数 = arg_count-1 = 2（class114 结构 + class113 数组）。
			if len(got) != 2 {
				t.Fatalf("653 有效参数=%d want 2", len(got))
			}
			info, ok := got[0].(map[string]interface{})
			if !ok {
				t.Fatalf("step_info 类型 %T", got[0])
			}
			equip, ok := got[1].([]interface{})
			if !ok {
				t.Fatalf("equip_list 类型 %T", got[1])
			}
			if len(equip) != 0 {
				t.Fatalf("equip_list=%d want 0（掉落表无权威数据源）", len(equip))
			}
			for _, k := range []string{"shajie_name", "diffcult", "step"} {
				if _, ok := info[k]; !ok {
					t.Fatalf("step_info 缺 %q: %v", k, info)
				}
			}
			if info["shajie_name"] != "轩辕坟洞" {
				t.Fatalf("shajie_name=%v", info["shajie_name"])
			}
			if info["diffcult"] == "" || info["diffcult"] == nil {
				t.Fatalf("diffcult 为空: %v", info)
			}
			if info["step"] != int32(1) && info["step"] != int32(2) {
				t.Fatalf("step=%v want 1 或 2", info["step"])
			}
		})
	}
}

// TestShajieStepReq_Invalid：非法副本名 / 难度 / step / 形状都不回包、不 panic。
func TestShajieStepReq_Invalid(t *testing.T) {
	cfg, data, a := newShajieFixture(t)
	h := ShajieStepReq{Cfg: cfg, Data: data}
	cases := [][]interface{}{
		nil,                                                                       // 无参
		{map[string]interface{}{"shajie_name": "不存在的副本", "diffcult": "普通", "step": int32(1)}},
		{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "不存在难度", "step": int32(1)}},
		{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "普通", "step": int32(99)}},
		{[]interface{}{"普通", int32(1)}}, // 客户端两参表缺副本名
	}
	for i, args := range cases {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("case[%d] panic: %v", i, r)
				}
			}()
			h.Handle(a, args)
		}()
		select {
		case frame := <-a.Out:
			t.Fatalf("case[%d] 非法请求不应回包，实得 pid=%d", i, int(binary.LittleEndian.Uint32(frame[:4])))
		default:
		}
	}
}

// TestRegisterShajieHandlers：按 rpc.cfg 函数名注册到 660/661，缺数据不注册。
func TestRegisterShajieHandlers(t *testing.T) {
	cfg, data, _ := newShajieFixture(t)
	dispatch := map[int]Handler{}
	RegisterShajieHandlers(dispatch, cfg, data)
	for _, name := range []string{fnServerShajieInfo, fnServerShajieStep} {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		if dispatch[fi.ID] == nil {
			t.Fatalf("dispatch 缺 %s (fid=%d)", name, fi.ID)
		}
	}
	// nil 数据不应注册出半残 handler。
	empty := map[int]Handler{}
	RegisterShajieHandlers(empty, cfg, nil)
	if len(empty) != 0 {
		t.Fatalf("nil 数据仍注册了 %d 个 handler", len(empty))
	}
}
