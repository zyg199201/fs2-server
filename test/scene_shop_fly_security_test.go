package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 场景上报、NPC 商店、飞行、快捷栏、杀劫组队桥接域的 P4 安全回归：
// 非法参数必须在进入业务层前拒绝，不改状态、不发下行帧。

func TestSceneUpdateStatusSecurityRejectsMalformedArgs(t *testing.T) {
	h := handlers.SceneUpdateStatus{}
	scene := new(fs2server.Scene)
	cases := []struct {
		name string
		args []interface{}
	}{
		{"no_args", nil},
		{"one_arg", []interface{}{int32(1)}},
		{"x_type", []interface{}{"1", int32(2)}},
		{"y_type", []interface{}{int32(1), "2"}},
		{"extra", []interface{}{int32(1), int32(2), int32(3)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := actorOf(20001, "场景测试")
			h.Handle(a, scene, tc.args)
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法坐标上报不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func shopStateFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("cash=%d items=%v", st.Cash, st.Items)
}

func TestShopSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		args []interface{}
	}{
		{"no_args", nil},
		{"three_args", []interface{}{int32(5019), "YP01003", int32(1)}},
		{"npc_type", []interface{}{"5019", "YP01003", int32(1), int32(5019)}},
		{"ctype_type", []interface{}{int32(5019), int32(1), int32(1), int32(5019)}},
		{"ctype_empty", []interface{}{int32(5019), "", int32(1), int32(5019)}},
		{"ctype_long", []interface{}{int32(5019), strings.Repeat("Y", 65), int32(1), int32(5019)}},
		{"count_zero", []interface{}{int32(5019), "YP01003", int32(0), int32(5019)}},
		{"count_negative", []interface{}{int32(5019), "YP01003", int32(-1), int32(5019)}},
		{"count_over", []interface{}{int32(5019), "YP01003", int32(100), int32(5019)}},
		{"count_string", []interface{}{int32(5019), "YP01003", "1", int32(5019)}},
		{"section_zero", []interface{}{int32(5019), "YP01003", int32(1), int32(0)}},
		{"section_negative", []interface{}{int32(5019), "YP01003", int32(1), int32(-1)}},
		{"section_string", []interface{}{int32(5019), "YP01003", int32(1), "5019"}},
		{"extra", []interface{}{int32(5019), "YP01003", int32(1), int32(5019), int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterShopHandlers(dispatch, cfg)
	fi := cfg.ByName("rpc_server_buy")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_buy")
	}
	h := dispatch[fi.ID]
	if h == nil {
		t.Fatal("rpc_server_buy 未注册")
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := actorOf(20002, "商店测试")
			a.State.Cash = 1000
			a.State.Items = map[string]uint32{"YP01003": 1}
			before := shopStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := shopStateFingerprint(a.State); before != after {
				t.Fatalf("非法购买请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法购买请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func flyStateFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("cur=%q speed=%d pos=(%d,%d)", st.CurFlyTool, st.FlySpeed, st.PosX, st.PosY)
}

func TestFlySecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"panel_extra", "rpc_server_fly_panel_req", []interface{}{int32(1)}},
		{"panel_string", "rpc_server_fly_panel_req", []interface{}{"x"}},
		{"set_tool_no_args", "rpc_server_set_fly_tool", nil},
		{"set_tool_type", "rpc_server_set_fly_tool", []interface{}{int32(1)}},
		{"set_tool_empty", "rpc_server_set_fly_tool", []interface{}{""}},
		{"set_tool_long", "rpc_server_set_fly_tool", []interface{}{strings.Repeat("F", 65)}},
		{"set_tool_extra", "rpc_server_set_fly_tool", []interface{}{"F001", int32(0)}},
		{"set_tool_unowned", "rpc_server_set_fly_tool", []interface{}{"NO_SUCH_FLY_TOOL"}},
		{"start_extra", "rpc_server_try_fly_start", []interface{}{int32(1)}},
		{"start_string", "rpc_server_try_fly_start", []interface{}{"x"}},
		{"try_end_extra", "rpc_server_try_fly_end", []interface{}{int32(1)}},
		{"try_end_string", "rpc_server_try_fly_end", []interface{}{"x"}},
		{"end_extra", "rpc_server_fly_end", []interface{}{int32(1)}},
		{"end_string", "rpc_server_fly_end", []interface{}{"x"}},
		{"auto_no_args", "rpc_server_set_auto_fly", nil},
		{"auto_type", "rpc_server_set_auto_fly", []interface{}{"1"}},
		{"auto_over", "rpc_server_set_auto_fly", []interface{}{int32(2)}},
		{"auto_negative", "rpc_server_set_auto_fly", []interface{}{int32(-1)}},
		{"auto_extra", "rpc_server_set_auto_fly", []interface{}{int32(1), int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFlyHandlers(dispatch, cfg, nil, nil, nil)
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
			a := actorOf(20003, "飞行测试")
			a.State.PosX, a.State.PosY = 10, 20
			before := flyStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := flyStateFingerprint(a.State); before != after {
				t.Fatalf("非法飞行请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法飞行请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func TestShortcutSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	bigIdx := make([]interface{}, 65)
	bigLink := make([]interface{}, 65)
	for i := range bigIdx {
		bigIdx[i] = int32(i + 1)
		bigLink[i] = "skill"
	}
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"fight_no_args", "rpc_server_shortcut_save", nil},
		{"fight_one_arg", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1)}}},
		{"fight_idx_type", "rpc_server_shortcut_save", []interface{}{[]interface{}{"a"}, []interface{}{"a"}}},
		{"fight_idx_not_list", "rpc_server_shortcut_save", []interface{}{int32(1), []interface{}{"a"}}},
		{"fight_link_type", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1)}, []interface{}{int32(2)}}},
		{"fight_link_not_list", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1)}, "a"}},
		{"fight_len_mismatch", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1), int32(2)}, []interface{}{"a"}}},
		{"fight_idx_too_long", "rpc_server_shortcut_save", []interface{}{bigIdx, bigLink}},
		{"fight_link_too_long", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1)}, []interface{}{strings.Repeat("x", 129)}}},
		{"fight_extra", "rpc_server_shortcut_save", []interface{}{[]interface{}{int32(1)}, []interface{}{"a"}, int32(0)}},
		{"normal_no_args", "rpc_server_shortcut_normal_save", nil},
		{"normal_idx_bad_elem", "rpc_server_shortcut_normal_save", []interface{}{[]interface{}{int32(1), "2"}, []interface{}{"a", "b"}}},
		{"normal_link_bad_elem", "rpc_server_shortcut_normal_save", []interface{}{[]interface{}{int32(1)}, []interface{}{"a", int32(2)}}},
		{"normal_extra", "rpc_server_shortcut_normal_save", []interface{}{[]interface{}{int32(1)}, []interface{}{"a"}, int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterShortcutHandlers(dispatch, cfg)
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
			a := actorOf(20004, "快捷栏测试")
			a.State.Shortcuts = `{"normal":[{"index":1,"link":"keep"}],"fight":[]}`
			before := a.State.Shortcuts
			h.Handle(a, tc.args)
			if a.State.Shortcuts != before {
				t.Fatalf("非法快捷栏请求改变了存档: %q -> %q", before, a.State.Shortcuts)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法快捷栏请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func TestShajieGroupSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"invite_resp_no_args", "rpc_server_group_invite_reponse", nil},
		{"invite_resp_three_args", "rpc_server_group_invite_reponse", []interface{}{"副本A", int32(1), int32(1)}},
		{"invite_resp_copy_type", "rpc_server_group_invite_reponse", []interface{}{int32(1), int32(1), int32(1), int32(0)}},
		{"invite_resp_leader_zero", "rpc_server_group_invite_reponse", []interface{}{"副本A", int32(0), int32(1), int32(0)}},
		{"invite_resp_agree_bad", "rpc_server_group_invite_reponse", []interface{}{"副本A", int32(1), int32(2), int32(0)}},
		{"invite_resp_check_type", "rpc_server_group_invite_reponse", []interface{}{"副本A", int32(1), int32(1), "0"}},
		{"invite_resp_extra", "rpc_server_group_invite_reponse", []interface{}{"副本A", int32(1), int32(1), int32(0), int32(0)}},
		{"invite_req_no_args", "rpc_server_group_invite_requset", nil},
		{"invite_req_zero", "rpc_server_group_invite_requset", []interface{}{int32(0)}},
		{"invite_req_negative", "rpc_server_group_invite_requset", []interface{}{int32(-1)}},
		{"invite_req_string", "rpc_server_group_invite_requset", []interface{}{"3"}},
		{"invite_req_extra", "rpc_server_group_invite_requset", []interface{}{int32(3), int32(0)}},
		{"kick_no_args", "rpc_server_group_kick_member", nil},
		{"kick_zero", "rpc_server_group_kick_member", []interface{}{int32(0)}},
		{"kick_string", "rpc_server_group_kick_member", []interface{}{"2"}},
		{"kick_extra", "rpc_server_group_kick_member", []interface{}{int32(2), int32(0)}},
		{"leave_extra", "rpc_server_group_leave", []interface{}{int32(1)}},
		{"leave_string", "rpc_server_group_leave", []interface{}{"x"}},
		{"leader_no_args", "rpc_server_group_set_leader", nil},
		{"leader_zero", "rpc_server_group_set_leader", []interface{}{int32(0)}},
		{"leader_negative", "rpc_server_group_set_leader", []interface{}{int32(-1)}},
		{"leader_string", "rpc_server_group_set_leader", []interface{}{"2"}},
		{"leader_extra", "rpc_server_group_set_leader", []interface{}{int32(2), int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	var tm *fs2server.TeamManager
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := fs2server.NewWorld()
			leader := actorOf(1, "队长")
			member := actorOf(2, "队员")
			w.Register(leader)
			w.Register(member)
			tm = fs2server.NewTeamManager(w, nil)
			tm.HandleCreate(1)
			if !tm.HandleJoin(2, 1) {
				t.Fatal("setup join failed")
			}
			dispatch = map[int]handlers.Handler{}
			handlers.RegisterShajieGroupHandlers(dispatch, cfg, tm)
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			drainOut(leader)
			drainOut(member)
			before := teamFingerprint(tm, 1)
			h.Handle(leader, tc.args)
			if after := teamFingerprint(tm, 1); before != after {
				t.Fatalf("非法请求改变了队伍状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(leader.Out); n != 0 {
				t.Fatalf("非法请求不应向发起者下发帧，实际=%d", n)
			}
			if n := len(member.Out); n != 0 {
				t.Fatalf("非法请求不应向成员下发帧，实际=%d", n)
			}
		})
	}
}
