package test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 组队域（team.go / team_join.go）P4 安全回归：
// 参数数量、类型、范围、长度任一项非法，必须在进入业务层前拒绝，
// 结果是不改队伍状态、不发下行帧。

func teamFingerprint(tm *fs2server.TeamManager, leaderUID uint32) string {
	team := tm.ByUID(leaderUID)
	if team == nil {
		return "team=nil"
	}
	uids := make([]uint32, 0, len(team.Members))
	for uid := range team.Members {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	pending := tm.PendingList(leaderUID)
	return fmt.Sprintf("id=%d leader=%d name=%q main=%d sub=%d members=%v pending=%v count=%d",
		team.ID, team.LeaderUID, team.Name, team.MainType, team.SubType, uids, pending, tm.TeamCount())
}

func TestTeamSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"create_extra", "rpc_server_create_team", []interface{}{int32(1)}},
		{"create_info_no_args", "rpc_server_create_team_with_info", nil},
		{"create_info_name_type", "rpc_server_create_team_with_info", []interface{}{int32(1), int32(0), int32(0)}},
		{"create_info_name_long", "rpc_server_create_team_with_info", []interface{}{strings.Repeat("a", 65), int32(0), int32(0)}},
		{"create_info_main_type", "rpc_server_create_team_with_info", []interface{}{"队", "1", int32(0)}},
		{"create_info_extra", "rpc_server_create_team_with_info", []interface{}{"队", int32(0), int32(0), int32(1)}},

		{"join_no_args", "rpc_server_join_team", nil},
		{"join_zero", "rpc_server_join_team", []interface{}{int32(0)}},
		{"join_negative", "rpc_server_join_team", []interface{}{int32(-1)}},
		{"join_string", "rpc_server_join_team", []interface{}{"1"}},
		{"join_extra", "rpc_server_join_team", []interface{}{int32(1), int32(1)}},
		{"leave_extra", "rpc_server_leave_team", []interface{}{int32(1)}},
		{"accept_no_args", "rpc_server_accept_player", nil},
		{"accept_zero", "rpc_server_accept_player", []interface{}{int32(0)}},
		{"accept_string", "rpc_server_accept_player", []interface{}{"1"}},
		{"accept_extra", "rpc_server_accept_player", []interface{}{int32(1), int32(2)}},
		{"refuse_no_args", "rpc_server_refuse_player", nil},
		{"refuse_zero", "rpc_server_refuse_player", []interface{}{int32(0)}},
		{"refuse_extra", "rpc_server_refuse_player", []interface{}{int32(1), int32(2)}},
		{"kick_no_args", "rpc_server_kick_member", nil},
		{"kick_zero", "rpc_server_kick_member", []interface{}{int32(0)}},
		{"kick_string", "rpc_server_kick_member", []interface{}{"2"}},
		{"kick_extra", "rpc_server_kick_member", []interface{}{int32(2), int32(0)}},
		{"temp_leave_extra", "rpc_server_temp_leave", []interface{}{int32(1)}},
		{"return_team_extra", "rpc_server_return_team", []interface{}{int32(1)}},
		{"callback_no_args", "rpc_server_call_back_member", nil},
		{"callback_zero", "rpc_server_call_back_member", []interface{}{int32(0)}},
		{"callback_string", "rpc_server_call_back_member", []interface{}{"2"}},
		{"callback_extra", "rpc_server_call_back_member", []interface{}{int32(2), int32(0)}},
		{"member_pos_no_args", "rpc_server_team_member_pos", nil},
		{"member_pos_string", "rpc_server_team_member_pos", []interface{}{"1"}},
		{"member_pos_extra", "rpc_server_team_member_pos", []interface{}{int32(1), int32(0)}},
		{"fetch_page_no_args", "rpc_server_team_fetch_page", nil},
		{"fetch_page_one_arg", "rpc_server_team_fetch_page", []interface{}{int32(1)}},
		{"fetch_page_string", "rpc_server_team_fetch_page", []interface{}{"1", int32(0)}},
		{"fetch_page_extra", "rpc_server_team_fetch_page", []interface{}{int32(1), int32(0), int32(0)}},

		{"try_join_no_args", "rpc_server_team_try_join_team", nil},
		{"try_join_zero", "rpc_server_team_try_join_team", []interface{}{int32(0)}},
		{"try_join_string", "rpc_server_team_try_join_team", []interface{}{"1"}},
		{"try_join_extra", "rpc_server_team_try_join_team", []interface{}{int32(1), int32(0)}},
		{"get_req_list_extra", "rpc_server_get_req_list", []interface{}{int32(1)}},
		{"clear_req_list_extra", "rpc_server_clear_req_list", []interface{}{int32(1)}},
		{"recommend_captain_extra", "rpc_server_recommand_captain", []interface{}{int32(1)}},
		{"return_team_item_extra", "rpc_server_return_team_item", []interface{}{int32(1)}},
		{"change_leader_no_args", "rpc_server_change_leader", nil},
		{"change_leader_zero", "rpc_server_change_leader", []interface{}{int32(0)}},
		{"change_leader_negative", "rpc_server_change_leader", []interface{}{int32(-1)}},
		{"change_leader_string", "rpc_server_change_leader", []interface{}{"2"}},
		{"change_leader_extra", "rpc_server_change_leader", []interface{}{int32(2), int32(0)}},
		{"invite_no_args", "rpc_server_invite_member", nil},
		{"invite_zero", "rpc_server_invite_member", []interface{}{int32(0)}},
		{"invite_negative", "rpc_server_invite_member", []interface{}{int32(-1)}},
		{"invite_string", "rpc_server_invite_member", []interface{}{"2"}},
		{"invite_extra", "rpc_server_invite_member", []interface{}{int32(2), int32(0)}},
		{"change_pos_no_args", "rpc_server_team_change_pos", nil},
		{"change_pos_two_args", "rpc_server_team_change_pos", []interface{}{int32(1), int32(0)}},
		{"change_pos_zero_team", "rpc_server_team_change_pos", []interface{}{int32(0), int32(0), int32(1)}},
		{"change_pos_from_negative", "rpc_server_team_change_pos", []interface{}{int32(1), int32(-1), int32(1)}},
		{"change_pos_to_oob", "rpc_server_team_change_pos", []interface{}{int32(1), int32(0), int32(fs2server.TeamMaxSize)}},
		{"change_pos_string", "rpc_server_team_change_pos", []interface{}{"1", int32(0), int32(1)}},
		{"change_task_no_args", "rpc_server_team_change_team_task_info", nil},
		{"change_task_two_args", "rpc_server_team_change_team_task_info", []interface{}{int32(1), int32(2)}},
		{"change_task_name_type", "rpc_server_team_change_team_task_info", []interface{}{int32(1), int32(2), int32(3)}},
		{"change_task_name_long", "rpc_server_team_change_team_task_info", []interface{}{int32(1), int32(2), strings.Repeat("a", 257)}},
		{"change_task_main_type", "rpc_server_team_change_team_task_info", []interface{}{"1", int32(2), "名"}},
		{"change_task_extra", "rpc_server_team_change_team_task_info", []interface{}{int32(1), int32(2), "名", int32(0)}},
		{"buff_no_args", "rpc_server_team_member_buff_info", nil},
		{"buff_one_arg", "rpc_server_team_member_buff_info", []interface{}{int32(1)}},
		{"buff_site_zero", "rpc_server_team_member_buff_info", []interface{}{int32(0), int32(1)}},
		{"buff_site_oob", "rpc_server_team_member_buff_info", []interface{}{int32(fs2server.TeamMaxSize + 1), int32(1)}},
		{"buff_type_negative", "rpc_server_team_member_buff_info", []interface{}{int32(1), int32(-1)}},
		{"buff_type_string", "rpc_server_team_member_buff_info", []interface{}{int32(1), "1"}},
		{"buff_extra", "rpc_server_team_member_buff_info", []interface{}{int32(1), int32(1), int32(0)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := fs2server.NewWorld()
			leader := actorOf(1, "队长")
			member := actorOf(2, "队员")
			w.Register(leader)
			w.Register(member)
			tm := fs2server.NewTeamManager(w, nil)
			tm.HandleCreate(1)
			if !tm.HandleJoin(2, 1) {
				t.Fatal("setup join failed")
			}
			dispatch := map[int]handlers.Handler{}
			handlers.RegisterTeamHandlers(dispatch, cfg, tm, handlers.TeamBattleHooks{})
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
				t.Fatalf("非法输入改变了队伍状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(leader.Out); n != 0 {
				t.Fatalf("非法输入不应向发起者下发帧，实际=%d", n)
			}
			if n := len(member.Out); n != 0 {
				t.Fatalf("非法输入不应向成员下发帧，实际=%d", n)
			}
		})
	}
}

func drainOut(a *fs2server.PlayerActor) {
	for {
		select {
		case <-a.Out:
		default:
			return
		}
	}
}

var _ = handlers.Handler(nil)
