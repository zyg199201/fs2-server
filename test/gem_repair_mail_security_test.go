package test

import (
	"fmt"
	"testing"

	"fs2server/handlers"
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
)

// P4 第十二批：宝石合成/拆解、装备修理、邮件入口。

func newGemRepairMailDispatch(t *testing.T, cfg *proto.RpcConfig) map[int]handlers.Handler {
	t.Helper()
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterGemMergeHandlers(dispatch, cfg)
	handlers.RegisterRepairHandlers(dispatch, cfg)
	handlers.RegisterMailHandlers(dispatch, cfg, nil)
	return dispatch
}

func TestGemRepairMailSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newGemRepairMailDispatch(t, cfg)

	var rows []miscSecRow
	add := func(op, suffix string, args []interface{}) {
		rows = append(rows, miscSecRow{op + "/" + suffix, op, args})
	}
	addWrongTypes := func(op string, valid []interface{}, idxs ...int) {
		for _, i := range idxs {
			a := miscCloneArgs(valid)
			a[i] = "x"
			add(op, fmt.Sprintf("wrong_arg%d", i), a)
		}
	}

	// 504 计算修理费用 / 506 快速修理：wire 0 参。
	for _, op := range []string{"rpc_server_calc_repair_equip_cash", "rpc_server_fast_repair"} {
		add(op, "extra_int", []interface{}{int32(1)})
		add(op, "extra_str", []interface{}{"x"})
	}

	// 1140 宝石合成：恰好 4 个 int32（前 3 个为宝石实例，0 表示空槽；第 4 个为锁定实例，0 表示不锁）。
	validGemMerge := []interface{}{int32(1), int32(2), int32(3), int32(0)}
	add("rpc_server_gem_merge", "missing", validGemMerge[:3])
	add("rpc_server_gem_merge", "extra", append(miscCloneArgs(validGemMerge), int32(0)))
	addWrongTypes("rpc_server_gem_merge", validGemMerge, 0, 1, 2, 3)
	for i := 0; i < 4; i++ {
		a := miscCloneArgs(validGemMerge)
		a[i] = int32(-1)
		add("rpc_server_gem_merge", fmt.Sprintf("neg_arg%d", i), a)
	}

	// 1141 矿石批量合成：恰好 2 个正整数 int32。
	validMergeAll := []interface{}{int32(100), int32(3)}
	add("rpc_server_gem_merge_all", "missing", validMergeAll[:1])
	add("rpc_server_gem_merge_all", "extra", append(miscCloneArgs(validMergeAll), int32(1)))
	addWrongTypes("rpc_server_gem_merge_all", validMergeAll, 0, 1)
	for _, bad := range []int32{0, -1} {
		for i := 0; i < 2; i++ {
			a := miscCloneArgs(validMergeAll)
			a[i] = bad
			add("rpc_server_gem_merge_all", fmt.Sprintf("arg%d_%d", i, bad), a)
		}
	}

	// 1137 宝石拆解：恰好 1 个正整数 int32。
	add("rpc_server_gem_disassemble", "missing", nil)
	add("rpc_server_gem_disassemble", "extra", []interface{}{int32(1), int32(2)})
	add("rpc_server_gem_disassemble", "wrong_type", []interface{}{"1"})
	add("rpc_server_gem_disassemble", "id0", []interface{}{int32(0)})
	add("rpc_server_gem_disassemble", "id_neg", []interface{}{int32(-1)})

	// 728 领取邮件附件 / 729 邮件详情：恰好 1 个正整数（int32 或 uint64 线格式）。
	for _, op := range []string{"rpc_server_mail_fetch_pack", "rpc_server_mail_info"} {
		add(op, "missing", nil)
		add(op, "extra", []interface{}{int32(1), int32(1)})
		add(op, "wrong_type", []interface{}{"1"})
		add(op, "id0", []interface{}{int32(0)})
		add(op, "id_neg", []interface{}{int32(-1)})
		add(op, "wrong_bool", []interface{}{true})
	}
	// 730 打开邮箱：wire 0 参。
	add("rpc_server_mail_pad", "extra_int", []interface{}{int32(1)})
	add("rpc_server_mail_pad", "extra_str", []interface{}{"x"})

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			a := actorOf(43001, "宝石修理邮件安全")
			before := miscStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := miscStateFingerprint(a.State); before != after {
				t.Fatalf("非法请求改了状态: before=%s after=%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法请求不应入队，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法请求不应发帧，实际=%d", n)
			}
		})
	}
}

func TestGemRepairMailValidSmoke(t *testing.T) {
	if err := equipcfg.LoadEquipRules(); err != nil {
		t.Fatalf("LoadEquipRules: %v", err)
	}
	cfg := loadFriendCfg(t)
	dispatch := newGemRepairMailDispatch(t, cfg)

	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"repair_calc_zero_args", "rpc_server_calc_repair_equip_cash", []interface{}{}},
		{"repair_fast_zero_args", "rpc_server_fast_repair", []interface{}{}},
		{"gem_merge_zero_slots_reaches_business", "rpc_server_gem_merge", []interface{}{int32(0), int32(0), int32(0), int32(0)}},
		{"gem_merge_all_reaches_business", "rpc_server_gem_merge_all", []interface{}{int32(100), int32(3)}},
		{"gem_disassemble_reaches_business", "rpc_server_gem_disassemble", []interface{}{int32(1)}},
		{"mail_pad_zero_args", "rpc_server_mail_pad", []interface{}{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			a := actorOf(43002, "宝石修理邮件合法")
			h.Handle(a, tc.args)
			if len(a.Out) == 0 {
				t.Fatalf("合法请求应进入业务并发回业务帧（不应被严格解包误拒）")
			}
		})
	}

	// 728/729 合法未知 ID：通过校验后静默返回，不崩、不入队。
	for _, tc := range []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_mail_fetch_pack", []interface{}{int32(1)}},
		{"rpc_server_mail_info", []interface{}{uint64(1)}},
	} {
		fi := cfg.ByName(tc.op)
		a := actorOf(43003, "邮件合法未知ID")
		dispatch[fi.ID].Handle(a, tc.args)
		if len(a.In) != 0 {
			t.Fatalf("%s 不应入队", tc.op)
		}
	}
}
