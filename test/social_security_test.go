package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 社交（好友/私聊/分组/设置）与杀劫投票域的 P4 安全回归：
// 非法参数必须在进入业务层前被拒绝，结果是不改状态、不发下行帧。

func socialFingerprint(a *fs2server.PlayerActor) string {
	st := a.State
	return fmt.Sprintf("name=%q profile=%q cfg=%+v friends=%#v sections=%#v sectionOf=%#v comments=%#v inbox=%#v",
		st.Name, st.Profile, st.FriendConfig, st.Friends, st.FriendSections,
		st.FriendSectionOf, st.FriendComments, st.FriendInbox)
}

func TestFriendSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"apply_no_args", "rpc_server_add_friend", nil},
		{"apply_wrong_type", "rpc_server_add_friend", []interface{}{"100007"}},
		{"apply_zero", "rpc_server_add_friend", []interface{}{int32(0)}},
		{"apply_extra", "rpc_server_add_friend", []interface{}{int32(100007), int32(1)}},
		{"confirm_zero_from", "rpc_server_add_friend_confirm", []interface{}{int32(0), int32(1)}},
		{"confirm_bad_decision", "rpc_server_add_friend_confirm", []interface{}{int32(100007), int32(3)}},
		{"confirm_extra", "rpc_server_add_friend_confirm", []interface{}{int32(100007), int32(1), int32(0)}},
		{"del_no_args", "rpc_server_del_friend", nil},
		{"del_wrong_type", "rpc_server_del_friend", []interface{}{"100007"}},
		{"query_info_no_args", "rpc_server_friend_query_info", nil},
		{"query_info_wrong_type", "rpc_server_friend_query_info", []interface{}{"100007"}},
		{"query_info_extra", "rpc_server_friend_query_info", []interface{}{int32(-1), int32(0)}},
		{"query_detail_no_args", "rpc_server_query_friend", nil},
		{"query_detail_zero", "rpc_server_query_friend", []interface{}{"0"}},
		{"query_detail_non_numeric", "rpc_server_query_friend", []interface{}{"abc"}},
		{"query_detail_overflow", "rpc_server_query_friend", []interface{}{"4294967296"}},
		{"query_detail_extra", "rpc_server_query_friend", []interface{}{"100007", "extra"}},
		{"chat_no_args", "rpc_server_friend_message", nil},
		{"chat_one_arg", "rpc_server_friend_message", []interface{}{int32(100007)}},
		{"chat_zero_target", "rpc_server_friend_message", []interface{}{int32(0), "x"}},
		{"chat_non_string_text", "rpc_server_friend_message", []interface{}{int32(100007), int32(1)}},
		{"chat_too_long", "rpc_server_friend_message", []interface{}{int32(100007), strings.Repeat("a", 4097)}},
		{"fetch_one_arg", "rpc_server_msg_fetch", []interface{}{int32(1)}},
		{"fetch_bad_itype", "rpc_server_msg_fetch", []interface{}{int32(3), int32(100007)}},
		{"fetch_zero_peer", "rpc_server_msg_fetch", []interface{}{int32(1), int32(0)}},
		{"fetch_peer_string", "rpc_server_msg_fetch", []interface{}{int32(1), "100007"}},
		{"comment_one_arg", "rpc_server_friend_comment", []interface{}{int32(100007)}},
		{"comment_zero_target", "rpc_server_friend_comment", []interface{}{int32(0), "x"}},
		{"comment_non_string", "rpc_server_friend_comment", []interface{}{int32(100007), int32(1)}},
		{"new_section_extra_arg", "rpc_server_new_section", []interface{}{int32(1)}},
		{"rename_sid_system", "rpc_server_change_section_name", []interface{}{int32(1), "名字"}},
		{"rename_empty", "rpc_server_change_section_name", []interface{}{int32(100), ""}},
		{"rename_missing_name", "rpc_server_change_section_name", []interface{}{int32(100)}},
		{"rename_extra", "rpc_server_change_section_name", []interface{}{int32(100), "名字", int32(0)}},
		{"del_section_sid_system", "rpc_server_del_section", []interface{}{int32(1)}},
		{"del_section_wrong_type", "rpc_server_del_section", []interface{}{"100"}},
		{"del_section_extra", "rpc_server_del_section", []interface{}{int32(100), int32(0)}},
		{"move_zero_uid", "rpc_server_move_friend", []interface{}{int32(0), int32(1)}},
		{"move_wrong_sid", "rpc_server_move_friend", []interface{}{int32(100007), "1"}},
		{"move_missing_sid", "rpc_server_move_friend", []interface{}{int32(100007)}},
		{"profile_no_args", "rpc_server_friend_profile", nil},
		{"profile_non_string", "rpc_server_friend_profile", []interface{}{int32(1)}},
		{"profile_too_long", "rpc_server_friend_profile", []interface{}{strings.Repeat("a", 4097)}},
		{"config_five_args", "rpc_server_friend_config_set", []interface{}{int32(1), int32(1), int32(0), "a", int32(1)}},
		{"config_bad_flag", "rpc_server_friend_config_set", []interface{}{int32(1), int32(2), int32(0), "a", int32(0), int32(0)}},
		{"config_auth_string", "rpc_server_friend_config_set", []interface{}{"1", int32(0), int32(0), "", int32(0), int32(0)}},
		{"auth_two_args", "rpc_server_friend_auth_confirm", []interface{}{int32(100007), "hi"}},
		{"auth_zero_uid", "rpc_server_friend_auth_confirm", []interface{}{int32(0), "hi", int32(1)}},
		{"auth_bad_action", "rpc_server_friend_auth_confirm", []interface{}{int32(100007), "hi", int32(2)}},
		{"auth_non_string_input", "rpc_server_friend_auth_confirm", []interface{}{int32(100007), int32(1), int32(1)}},
		{"forbid_one_arg", "rpc_server_friend_forbidmsg", []interface{}{int32(100007)}},
		{"forbid_zero_uid", "rpc_server_friend_forbidmsg", []interface{}{int32(0), "x"}},
		{"forbid_non_string", "rpc_server_friend_forbidmsg", []interface{}{int32(100007), int32(1)}},
		{"state_zero_uid", "rpc_server_friend_state", []interface{}{int32(0)}},
		{"state_extra", "rpc_server_friend_state", []interface{}{int32(100007), int32(0)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := fs2server.NewWorld()
			me := actorOf(100005, "九黎")
			peer := actorOf(100007, "河洛")
			w.Register(me)
			w.Register(peer)
			me.State.Friends = map[uint32]string{100007: "河洛"}
			me.State.FriendSections = map[int32]string{100: "旧组"}
			me.State.FriendSectionOf = map[uint32]int32{100007: 100}
			fs := newFriendService(cfg, w)
			h := friendHandler(t, cfg, fs, tc.op)
			if h == nil {
				t.Fatalf("rpc.cfg 未找到 handler %s", tc.op)
			}
			before := socialFingerprint(me)
			h.Handle(me, tc.args)
			if after := socialFingerprint(me); before != after {
				t.Fatalf("非法输入改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if len(me.Out) != 0 {
				t.Fatalf("非法输入不应产生下行包，实际=%d", len(me.Out))
			}
		})
	}
}

func TestVoteSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a1 := &fs2server.PlayerActor{UID: 1, State: &fs2server.PlayerState{UID: 1, Name: "a"}, In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 64)}
	a2 := &fs2server.PlayerActor{UID: 2, State: &fs2server.PlayerState{UID: 2, Name: "b"}, In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 64)}
	w.Register(a1)
	w.Register(a2)
	tm := fs2server.NewTeamManager(w, nil)
	tm.HandleCreate(1)
	tm.HandleJoin(2, 1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	vm := fs2server.NewVoteManager(w, nil)
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterVoteHandlersFull(dispatch, cfg, vm, tm, nil, nil, nil)
	fid := func(name string) int {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		return fi.ID
	}
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"leader_no_args", "rpc_server_shajie_leader_setting", nil},
		{"leader_bad_struct", "rpc_server_shajie_leader_setting", []interface{}{"bad"}},
		{"leader_bad_field", "rpc_server_shajie_leader_setting", []interface{}{map[string]interface{}{"difficult": int32(1)}}},
		{"leader_too_long_field", "rpc_server_shajie_leader_setting", []interface{}{map[string]interface{}{"difficult": strings.Repeat("x", 65)}}},
		{"leader_extra_arg", "rpc_server_shajie_leader_setting", []interface{}{int32(1), nil, int32(0)}},
		{"confirm_no_args", "rpc_server_shajie_member_confirm", nil},
		{"confirm_bad_use_item", "rpc_server_shajie_member_confirm", []interface{}{int32(2), int32(1)}},
		{"confirm_bad_vote", "rpc_server_shajie_member_confirm", []interface{}{int32(0), int32(2)}},
		{"confirm_extra", "rpc_server_shajie_member_confirm", []interface{}{int32(0), int32(1), int32(0)}},
		{"finish_extra", "rpc_server_shajie_finish_vote", []interface{}{int32(1)}},
		{"cancel_extra", "rpc_server_shajie_cancel_vote", []interface{}{int32(1)}},
		{"enter_copy_extra", "rpc_client_enter_copy", []interface{}{int32(1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := vm.State(team.ID)
			dispatch[fid(tc.op)].Handle(a1, tc.args)
			if after := vm.State(team.ID); after != before {
				t.Fatalf("非法投票请求改变了状态: %v -> %v", before, after)
			}
		})
	}
}

var (
	_ = handlers.Handler(nil)
)
