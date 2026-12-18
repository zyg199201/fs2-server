package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 活动面板（897/899/901/898）与成就（524/523/525、杀劫 523/525）域的 P4 安全回归：
// 非法参数必须在进入业务层前被拒绝，不改状态、不发下行帧。

func activityStateFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("liliangToday=%d total=%d claimed=%v date=%q items=%v daily=%v",
		st.LiliangToday, st.LiliangTotal, st.LiliangClaimed, st.LiliangDate, st.Items, st.ActivityDaily)
}

func newActivitySecActor() *fs2server.PlayerActor {
	st := &fs2server.PlayerState{
		UID:      10001,
		Name:     "活动安全测试",
		BagState: fs2server.BagState{Items: map[string]uint32{"ZH00004": 2}},
		ActivityState: fs2server.ActivityState{
			LiliangToday:  80,
			LiliangTotal:  120,
			LiliangDate:   "2026-12-17",
			ActivityDaily: map[int32]int32{19: 1},
		},
	}
	return &fs2server.PlayerActor{UID: st.UID, State: st, In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 64)}
}

func TestActivitySecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	bigList := make([]interface{}, 257)
	for i := range bigList {
		bigList[i] = int32(i + 1)
	}
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"finish_times_no_args", "rpc_server_task_finish_times", nil},
		{"finish_times_wrong_type", "rpc_server_task_finish_times", []interface{}{int32(19)}},
		{"finish_times_empty_list", "rpc_server_task_finish_times", []interface{}{[]interface{}{}}},
		{"finish_times_bad_elem", "rpc_server_task_finish_times", []interface{}{[]interface{}{int32(19), "38"}}},
		{"finish_times_too_long", "rpc_server_task_finish_times", []interface{}{bigList}},
		{"finish_times_extra", "rpc_server_task_finish_times", []interface{}{[]interface{}{int32(19)}, int32(0)}},
		{"reward_no_args", "rpc_server_task_panel_get_liliang_reward", nil},
		{"reward_zero", "rpc_server_task_panel_get_liliang_reward", []interface{}{int32(0)}},
		{"reward_negative", "rpc_server_task_panel_get_liliang_reward", []interface{}{int32(-1)}},
		{"reward_string", "rpc_server_task_panel_get_liliang_reward", []interface{}{"1"}},
		{"reward_extra", "rpc_server_task_panel_get_liliang_reward", []interface{}{int32(1), int32(0)}},
		{"open_shop_extra", "rpc_server_task_panel_open_shop", []interface{}{int32(1)}},
		{"open_shop_string", "rpc_server_task_panel_open_shop", []interface{}{"1"}},
		{"buy_no_args", "rpc_server_task_panel_buy_item", nil},
		{"buy_one_arg", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004"}},
		{"buy_ctype_type", "rpc_server_task_panel_buy_item", []interface{}{int32(1), int32(1)}},
		{"buy_ctype_empty", "rpc_server_task_panel_buy_item", []interface{}{"", int32(1)}},
		{"buy_ctype_long", "rpc_server_task_panel_buy_item", []interface{}{strings.Repeat("Z", 65), int32(1)}},
		{"buy_count_zero", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004", int32(0)}},
		{"buy_count_negative", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004", int32(-1)}},
		{"buy_count_over", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004", int32(101)}},
		{"buy_count_string", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004", "1"}},
		{"buy_extra", "rpc_server_task_panel_buy_item", []interface{}{"ZH00004", int32(1), int32(0)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newActivitySecActor()
			dispatch := map[int]handlers.Handler{}
			handlers.RegisterActivityHandlers(dispatch, cfg)
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			before := activityStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := activityStateFingerprint(a.State); before != after {
				t.Fatalf("非法输入改变了活动状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法输入不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func achievementFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("cash=%d friends=%v done=%v stats=%v",
		st.Cash, st.Friends, st.AchieveDone, st.AchieveStats)
}

func newAchieveSecActor() *fs2server.PlayerActor {
	st := &fs2server.PlayerState{
		UID:         10002,
		Name:        "成就安全测试",
		Cash:        10000,
		FriendState: fs2server.FriendState{Friends: map[uint32]string{1: "好友"}},
		AchieveState: fs2server.AchieveState{
			AchieveDone:  map[int32]int64{},
			AchieveStats: map[int32]int32{},
		},
	}
	return &fs2server.PlayerActor{UID: st.UID, State: st, In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 64)}
}

func TestAchieveSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"last_extra", "rpc_server_achieve_last", []interface{}{int32(1)}},
		{"last_string", "rpc_server_achieve_last", []interface{}{"x"}},
		{"get_no_args", "rpc_server_achieve_get", nil},
		{"get_two_args", "rpc_server_achieve_get", []interface{}{int32(0), "普通"}},
		{"get_version_type", "rpc_server_achieve_get", []interface{}{"0", "普通", int32(94001)}},
		{"get_type_type", "rpc_server_achieve_get", []interface{}{int32(0), int32(1), int32(94001)}},
		{"get_type_long", "rpc_server_achieve_get", []interface{}{int32(0), strings.Repeat("类", 22), int32(94001)}},
		{"get_id_type", "rpc_server_achieve_get", []interface{}{int32(0), "普通", "94001"}},
		{"get_extra", "rpc_server_achieve_get", []interface{}{int32(0), "普通", int32(94001), int32(0)}},
		{"progress_extra", "rpc_server_achieve_progress", []interface{}{int32(1)}},
		{"progress_string", "rpc_server_achieve_progress", []interface{}{"x"}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterAchieveAllHandlers(dispatch, cfg)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newAchieveSecActor()
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			before := achievementFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := achievementFingerprint(a.State); before != after {
				t.Fatalf("非法输入改变了成就状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法输入不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func TestShajieAchieveSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	flow := &handlers.ShajieFlow{Cfg: cfg}
	getH := handlers.ShajieAchieveGet{Flow: flow}
	progressH := handlers.ShajieAchieveProgress{Flow: flow}
	cases := []struct {
		name string
		h    handlers.Handler
		args []interface{}
	}{
		{"get_no_args", getH, nil},
		{"get_two_args", getH, []interface{}{int32(1), "杀劫"}},
		{"get_version_type", getH, []interface{}{"1", "杀劫", int32(1)}},
		{"get_type_type", getH, []interface{}{int32(1), int32(2), int32(1)}},
		{"get_type_long", getH, []interface{}{int32(1), strings.Repeat("杀", 22), int32(1)}},
		{"get_id_type", getH, []interface{}{int32(1), "杀劫", "1"}},
		{"get_extra", getH, []interface{}{int32(1), "杀劫", int32(1), int32(0)}},
		{"progress_extra", progressH, []interface{}{int32(1)}},
		{"progress_string", progressH, []interface{}{"x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newAchieveSecActor()
			before := achievementFingerprint(a.State)
			tc.h.Handle(a, tc.args)
			if after := achievementFingerprint(a.State); before != after {
				t.Fatalf("非法输入改变了杀劫成就状态")
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法输入不应产生下行帧，实际=%d", n)
			}
		})
	}
}
