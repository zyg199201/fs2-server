package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server/handlers"
	"fs2server/internal/fight"
	"fs2server/internal/protocol"
)

// P4 第十一批：心法域 9 条 C2S、家园 19 条 C2S、战斗占位入口。

func newXinfaHomeDispatch(t *testing.T, cfg *proto.RpcConfig) map[int]handlers.Handler {
	t.Helper()
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterXinfaHandlers(dispatch, cfg)
	handlers.RegisterHomeHandlers(dispatch, cfg)
	return dispatch
}

func TestXinfaSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newXinfaHomeDispatch(t, cfg)

	var rows []miscSecRow
	add := func(op, suffix string, args []interface{}) {
		rows = append(rows, miscSecRow{op + "/" + suffix, op, args})
	}
	for _, op := range []string{
		"rpc_server_xinfa_show_panel",
		"rpc_server_xinfa_book_remain_cnt",
		"rpc_server_xinfa_reset_skill",
		"rpc_server_xinfa_show_shengwang_panel",
		"rpc_server_xinfa_try_wing",
		"rpc_server_xinfa_use_cunfang",
	} {
		add(op, "extra_int", []interface{}{int32(1)})
		add(op, "extra_str", []interface{}{"x"})
	}
	add("rpc_server_xinfa_learn_skill", "missing", nil)
	add("rpc_server_xinfa_learn_skill", "extra", []interface{}{int32(10001), int32(1)})
	add("rpc_server_xinfa_learn_skill", "wrong_type", []interface{}{"10001"})
	add("rpc_server_xinfa_learn_skill", "id0", []interface{}{int32(0)})
	add("rpc_server_xinfa_learn_skill", "id_neg", []interface{}{int32(-1)})
	add("rpc_server_xinfa_learn_skill", "id_unknown", []interface{}{int32(99999999)})
	add("rpc_server_xinfa_exchange_shengwang", "missing", nil)
	add("rpc_server_xinfa_exchange_shengwang", "extra", []interface{}{int32(10), int32(1)})
	add("rpc_server_xinfa_exchange_shengwang", "wrong_type", []interface{}{"10"})
	add("rpc_server_xinfa_exchange_shengwang", "amount0", []interface{}{int32(0)})
	add("rpc_server_xinfa_exchange_shengwang", "amount_neg", []interface{}{int32(-1)})
	add("rpc_server_xinfa_set_auto_use", "missing", nil)
	add("rpc_server_xinfa_set_auto_use", "extra", []interface{}{int32(1), int32(0)})
	add("rpc_server_xinfa_set_auto_use", "wrong_type", []interface{}{"1"})
	add("rpc_server_xinfa_set_auto_use", "flag_neg", []interface{}{int32(-1)})
	add("rpc_server_xinfa_set_auto_use", "flag_2", []interface{}{int32(2)})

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
			a := actorOf(42001, "心法安全")
			before := miscStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := miscStateFingerprint(a.State); before != after {
				t.Fatalf("非法心法请求改了状态: before=%s after=%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法心法请求不应入队，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法心法请求不应发帧，实际=%d", n)
			}
		})
	}
}

func TestHomeSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newXinfaHomeDispatch(t, cfg)
	long65 := strings.Repeat("a", 65)
	long513 := strings.Repeat("b", 513)
	layout := map[string]interface{}{
		"type": "B011", "zoneid": int32(1), "pixel_x": int32(120), "pixel_y": int32(220), "dir": int32(0),
	}

	var rows []miscSecRow
	add := func(op, suffix string, args []interface{}) {
		rows = append(rows, miscSecRow{op + "/" + suffix, op, args})
	}

	validOps := []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_click_building", []interface{}{int32(1)}},
		{"rpc_server_try_lay_building", []interface{}{layout}},
		{"rpc_server_move_building", []interface{}{int32(1), int32(1), int32(120), int32(220), int32(0)}},
		{"rpc_server_home_dlg_delete_opt", []interface{}{int32(1)}},
		{"rpc_server_home_dlg_reseach_opt", []interface{}{int32(1), "S001"}},
		{"rpc_server_home_dlg_gain_opt", []interface{}{int32(1)}},
		{"rpc_server_home_dlg_gain_and_plant_opt", []interface{}{}},
		{"rpc_server_home_dlg_get_jiasu_price", []interface{}{int32(1), "S001"}},
		{"rpc_server_home_dlg_jiasu_opt", []interface{}{int32(1), "S001"}},
		{"rpc_server_home_dlg_jitijiasu_opt", []interface{}{}},
		{"rpc_server_home_dlg_fabao_exp_opt", []interface{}{int32(1), int32(101)}},
		{"rpc_server_home_dlg_fabao_xiulian_opt", []interface{}{int32(1), int32(101)}},
		{"rpc_server_home_dlg_stop_fabao_xiulian_opt", []interface{}{int32(1)}},
		{"rpc_server_home_dlg_summon_xiulian_opt", []interface{}{int32(1), int32(201), int32(1)}},
		{"rpc_server_home_dlg_stop_summon_xiulian_opt", []interface{}{int32(1)}},
		{"rpc_server_visit_home", []interface{}{int32(1)}},
		{"rpc_server_home_dlg_dianhua_opt", []interface{}{int32(1)}},
		{"rpc_server_comment_courtyard", []interface{}{"88001", "留言", int32(5)}},
		{"rpc_server_query_courtyard_comment", []interface{}{"88001"}},
	}
	for _, rv := range validOps {
		n := len(rv.args)
		if n == 0 {
			add(rv.op, "extra_int", []interface{}{int32(1)})
			add(rv.op, "extra_str", []interface{}{"x"})
			continue
		}
		add(rv.op, "missing", rv.args[:n-1])
		add(rv.op, "extra", append(miscCloneArgs(rv.args), int32(1)))
		for i, v := range rv.args {
			var wrong interface{} = "x"
			switch v.(type) {
			case string:
				wrong = int32(1)
			case map[string]interface{}:
				wrong = int32(1)
			}
			a := miscCloneArgs(rv.args)
			a[i] = wrong
			add(rv.op, fmt.Sprintf("wrong_arg%d", i), a)
		}
	}

	// 编号类范围非法（首参必须为正整数；visit_home 的 0 合法，单独测负数）。
	for _, op := range []string{
		"rpc_server_click_building",
		"rpc_server_home_dlg_delete_opt",
		"rpc_server_home_dlg_reseach_opt",
		"rpc_server_home_dlg_gain_opt",
		"rpc_server_home_dlg_get_jiasu_price",
		"rpc_server_home_dlg_jiasu_opt",
		"rpc_server_home_dlg_fabao_exp_opt",
		"rpc_server_home_dlg_fabao_xiulian_opt",
		"rpc_server_home_dlg_stop_fabao_xiulian_opt",
		"rpc_server_home_dlg_summon_xiulian_opt",
		"rpc_server_home_dlg_stop_summon_xiulian_opt",
		"rpc_server_home_dlg_dianhua_opt",
	} {
		// 沿用该 op 的合法参数形态，只把第一个 int 改为 0 / -1。
		var base []interface{}
		for _, rv := range validOps {
			if rv.op == op {
				base = rv.args
				break
			}
		}
		for _, bad := range []int32{0, -1} {
			a := miscCloneArgs(base)
			a[0] = bad
			add(op, fmt.Sprintf("id_%d", bad), a)
		}
	}
	add("rpc_server_visit_home", "target_neg", []interface{}{int32(-1)})

	// move_building 范围。
	for _, mv := range []struct {
		idx int
		bad int32
	}{{1, -1}, {2, -1}, {3, -1}, {4, 4}} {
		a := []interface{}{int32(1), int32(1), int32(120), int32(220), int32(0)}
		a[mv.idx] = mv.bad
		add("rpc_server_move_building", fmt.Sprintf("arg%d_bad", mv.idx), a)
	}
	// 带字符串业务参数的入口。
	add("rpc_server_home_dlg_reseach_opt", "sid_empty", []interface{}{int32(1), ""})
	add("rpc_server_home_dlg_reseach_opt", "sid_long", []interface{}{int32(1), long65})
	add("rpc_server_home_dlg_get_jiasu_price", "research_empty", []interface{}{int32(1), ""})
	add("rpc_server_home_dlg_get_jiasu_price", "research_long", []interface{}{int32(1), long65})
	add("rpc_server_home_dlg_jiasu_opt", "research_empty", []interface{}{int32(1), ""})
	add("rpc_server_home_dlg_jiasu_opt", "research_long", []interface{}{int32(1), long65})
	add("rpc_server_home_dlg_fabao_exp_opt", "fabao0", []interface{}{int32(1), int32(0)})
	add("rpc_server_home_dlg_fabao_exp_opt", "fabao_neg", []interface{}{int32(1), int32(-1)})
	add("rpc_server_home_dlg_fabao_xiulian_opt", "fabao0", []interface{}{int32(1), int32(0)})
	add("rpc_server_home_dlg_fabao_xiulian_opt", "fabao_neg", []interface{}{int32(1), int32(-1)})
	add("rpc_server_home_dlg_summon_xiulian_opt", "summon0", []interface{}{int32(1), int32(0), int32(1)})
	add("rpc_server_home_dlg_summon_xiulian_opt", "summon_neg", []interface{}{int32(1), int32(-1), int32(1)})
	add("rpc_server_home_dlg_summon_xiulian_opt", "award0", []interface{}{int32(1), int32(201), int32(0)})
	add("rpc_server_home_dlg_summon_xiulian_opt", "award3", []interface{}{int32(1), int32(201), int32(3)})

	// try_lay_building 的 layout 字段存在性/数量/类型/范围/长度。
	badLayouts := []struct {
		name string
		val  interface{}
	}{
		{"not_map", int32(1)},
		{"nil_map", map[string]interface{}(nil)},
		{"missing_dir", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1)}},
		{"extra_field", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0), "x": int32(1)}},
		{"type_empty", map[string]interface{}{"type": "", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0)}},
		{"type_long", map[string]interface{}{"type": long65, "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0)}},
		{"type_wrong", map[string]interface{}{"type": int32(1), "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0)}},
		{"zone_wrong", map[string]interface{}{"type": "B011", "zoneid": "1", "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0)}},
		{"zone_neg", map[string]interface{}{"type": "B011", "zoneid": int32(-1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(0)}},
		{"x_wrong", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": "1", "pixel_y": int32(1), "dir": int32(0)}},
		{"x_neg", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(-1), "pixel_y": int32(1), "dir": int32(0)}},
		{"y_wrong", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": "1", "dir": int32(0)}},
		{"y_neg", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(-1), "dir": int32(0)}},
		{"dir_wrong", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": "0"}},
		{"dir_neg", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(-1)}},
		{"dir_4", map[string]interface{}{"type": "B011", "zoneid": int32(1), "pixel_x": int32(1), "pixel_y": int32(1), "dir": int32(4)}},
	}
	for _, bl := range badLayouts {
		add("rpc_server_try_lay_building", "layout_"+bl.name, []interface{}{bl.val})
	}

	// 庭院留言 / 查询。
	add("rpc_server_comment_courtyard", "key_empty", []interface{}{"", "留言", int32(5)})
	add("rpc_server_comment_courtyard", "key_long", []interface{}{long65, "留言", int32(5)})
	add("rpc_server_comment_courtyard", "key_bad", []interface{}{"bad", "留言", int32(5)})
	add("rpc_server_comment_courtyard", "comment_empty", []interface{}{"88001", "", int32(5)})
	add("rpc_server_comment_courtyard", "comment_long", []interface{}{"88001", long513, int32(5)})
	add("rpc_server_comment_courtyard", "count0", []interface{}{"88001", "留言", int32(0)})
	add("rpc_server_comment_courtyard", "count8", []interface{}{"88001", "留言", int32(8)})
	add("rpc_server_comment_courtyard", "count_neg", []interface{}{"88001", "留言", int32(-1)})
	add("rpc_server_query_courtyard_comment", "key_empty", []interface{}{""})
	add("rpc_server_query_courtyard_comment", "key_long", []interface{}{long65})
	add("rpc_server_query_courtyard_comment", "key_bad", []interface{}{"bad"})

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
			a := actorOf(42002, "家园安全")
			before := miscStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := miscStateFingerprint(a.State); before != after {
				t.Fatalf("非法家园请求改了状态: before=%s after=%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法家园请求不应入队，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法家园请求不应发帧，实际=%d", n)
			}
		})
	}
}

func TestXinfaHomeValidSmoke(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newXinfaHomeDispatch(t, cfg)

	// 心法合法参数应入队 1 个 mutate。
	xinfaValid := []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_xinfa_show_panel", []interface{}{}},
		{"rpc_server_xinfa_book_remain_cnt", []interface{}{}},
		{"rpc_server_xinfa_learn_skill", []interface{}{int32(10001)}},
		{"rpc_server_xinfa_exchange_shengwang", []interface{}{int32(10)}},
		{"rpc_server_xinfa_reset_skill", []interface{}{}},
		{"rpc_server_xinfa_set_auto_use", []interface{}{int32(1)}},
		{"rpc_server_xinfa_show_shengwang_panel", []interface{}{}},
		{"rpc_server_xinfa_try_wing", []interface{}{}},
		{"rpc_server_xinfa_use_cunfang", []interface{}{}},
	}
	for _, tc := range xinfaValid {
		t.Run(tc.op, func(t *testing.T) {
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			a := actorOf(42003, "心法合法")
			h.Handle(a, tc.args)
			if n := len(a.In); n != 1 {
				t.Fatalf("合法心法请求应入队 1 个 mutate，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("handler 阶段不应直接发帧，实际=%d", n)
			}
		})
	}

	// 家园合法形状应进入业务层（未知建筑类型会回提示帧，而不是被安全校验拒绝）。
	t.Run("home_try_lay_valid_shape_reaches_business", func(t *testing.T) {
		fi := cfg.ByName("rpc_server_try_lay_building")
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 rpc_server_try_lay_building")
		}
		a := actorOf(42004, "家园合法")
		dispatch[fi.ID].Handle(a, []interface{}{map[string]interface{}{
			"type": "UNKNOWN_TYPE", "zoneid": int32(1), "pixel_x": int32(0), "pixel_y": int32(0), "dir": int32(0),
		}})
		if n := len(a.Out); n != 1 {
			t.Fatalf("合法布局应进入业务层并回 1 条提示帧，实际=%d", n)
		}
	})

	// 战斗占位入口：带多余实参必须拒绝且不改状态、不发帧。
	t.Run("fight_placeholder_rejects_extra_args", func(t *testing.T) {
		a := actorOf(42005, "战斗占位")
		before := miscStateFingerprint(a.State)
		handlers.FightStart{FSM: &fight.FightState{}}.Handle(a, []interface{}{int32(1)})
		if after := miscStateFingerprint(a.State); before != after {
			t.Fatalf("战斗占位入口改动了状态")
		}
		if len(a.In) != 0 || len(a.Out) != 0 {
			t.Fatalf("战斗占位入口非法参数不应入队/发帧: in=%d out=%d", len(a.In), len(a.Out))
		}
	})
}
