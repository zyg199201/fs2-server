package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 法宝（1105-1112）与内丹（1533-1544）域的 P4 安全回归：
// 非法参数必须在进入业务层/actor 队列前拒绝，不改状态、不发下行帧。

func fabaoFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("fight=%d list=%v items=%v cash=%d",
		st.FightFabaoID, st.FabaoList, st.Items, st.Cash)
}

func TestFabaoSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"exchange_extra", "rpc_server_fabao_exchange_material", []interface{}{int32(1)}},
		{"exchange_string", "rpc_server_fabao_exchange_material", []interface{}{"x"}},
		{"init_extra", "rpc_server_fabao_init", []interface{}{int32(1)}},
		{"init_string", "rpc_server_fabao_init", []interface{}{"x"}},
		{"init_allpos_extra", "rpc_server_fabao_init_allpos", []interface{}{int32(1)}},
		{"init_allpos_string", "rpc_server_fabao_init_allpos", []interface{}{"x"}},
		{"jilian_no_args", "rpc_server_fabao_jilian", nil},
		{"jilian_three_args", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1)}},
		{"jilian_id_zero", "rpc_server_fabao_jilian", []interface{}{int32(0), int32(1), int32(1), []interface{}{}}},
		{"jilian_id_string", "rpc_server_fabao_jilian", []interface{}{"1", int32(1), int32(1), []interface{}{}}},
		{"jilian_idx_zero", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(0), int32(1), []interface{}{}}},
		{"jilian_level_zero", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(0), []interface{}{}}},
		{"jilian_level_four", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(4), []interface{}{}}},
		{"jilian_locks_not_list", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), "x"}},
		{"jilian_locks_bad_elem", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), []interface{}{"0"}}},
		{"jilian_locks_too_many", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), []interface{}{int32(0), int32(1), int32(2), int32(3), int32(4), int32(0)}}},
		{"jilian_lock_pos_oob", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), []interface{}{int32(5)}}},
		{"jilian_lock_pos_negative", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), []interface{}{int32(-1)}}},
		{"jilian_extra", "rpc_server_fabao_jilian", []interface{}{int32(1), int32(1), int32(1), []interface{}{}, int32(0)}},
		{"confirm_no_args", "rpc_server_fabao_jilian_confirm", nil},
		{"confirm_one_arg", "rpc_server_fabao_jilian_confirm", []interface{}{int32(1)}},
		{"confirm_id_zero", "rpc_server_fabao_jilian_confirm", []interface{}{int32(0), int32(1)}},
		{"confirm_id_string", "rpc_server_fabao_jilian_confirm", []interface{}{"1", int32(1)}},
		{"confirm_idx_zero", "rpc_server_fabao_jilian_confirm", []interface{}{int32(1), int32(0)}},
		{"confirm_idx_string", "rpc_server_fabao_jilian_confirm", []interface{}{int32(1), "1"}},
		{"confirm_extra", "rpc_server_fabao_jilian_confirm", []interface{}{int32(1), int32(1), int32(0)}},
		{"chant_no_args", "rpc_server_fabao_set_chant", nil},
		{"chant_one_arg", "rpc_server_fabao_set_chant", []interface{}{int32(1)}},
		{"chant_id_zero", "rpc_server_fabao_set_chant", []interface{}{int32(0), "名"}},
		{"chant_name_type", "rpc_server_fabao_set_chant", []interface{}{int32(1), int32(2)}},
		{"chant_name_long", "rpc_server_fabao_set_chant", []interface{}{int32(1), strings.Repeat("名", 22)}},
		{"chant_extra", "rpc_server_fabao_set_chant", []interface{}{int32(1), "名", int32(0)}},
		{"setfight_no_args", "rpc_server_fabao_setfight", nil},
		{"setfight_string", "rpc_server_fabao_setfight", []interface{}{"1"}},
		{"setfight_negative", "rpc_server_fabao_setfight", []interface{}{int32(-1)}},
		{"setfight_extra", "rpc_server_fabao_setfight", []interface{}{int32(1), int32(0)}},
		{"swap_no_args", "rpc_server_fabao_swap", nil},
		{"swap_one_arg", "rpc_server_fabao_swap", []interface{}{int32(1)}},
		{"swap_id1_zero", "rpc_server_fabao_swap", []interface{}{int32(0), int32(1)}},
		{"swap_id2_zero", "rpc_server_fabao_swap", []interface{}{int32(1), int32(0)}},
		{"swap_string", "rpc_server_fabao_swap", []interface{}{"1", int32(2)}},
		{"swap_extra", "rpc_server_fabao_swap", []interface{}{int32(1), int32(2), int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFabaoHandlers(dispatch, cfg)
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
			a := actorOf(30001, "法宝测试")
			a.State.Cash = 5000
			a.State.Items = map[string]uint32{"FL01001": 3}
			a.State.FightFabaoID = 77
			before := fabaoFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := fabaoFingerprint(a.State); before != after {
				t.Fatalf("非法法宝请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法法宝请求不应进入 actor 队列，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法法宝请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func neidanFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("cash=%d yuanbao=%d cap=%d pack=%v", st.Cash, st.Yuanbao, st.NeidanCap, st.NeidanPack)
}

func TestNeidanSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	cases := []struct {
		name string
		op   string
		args []interface{}
	}{
		{"auto_extra", "rpc_server_neidan_auto_lianhua", []interface{}{int32(1)}},
		{"auto_string", "rpc_server_neidan_auto_lianhua", []interface{}{"x"}},
		{"buy_extra", "rpc_server_neidan_buy_lianhua", []interface{}{int32(1)}},
		{"buy_string", "rpc_server_neidan_buy_lianhua", []interface{}{"x"}},
		{"can_auto_extra", "rpc_server_neidan_can_auto_lianhua", []interface{}{int32(1)}},
		{"can_auto_string", "rpc_server_neidan_can_auto_lianhua", []interface{}{"x"}},
		{"drag_no_args", "rpc_server_neidan_drag", nil},
		{"drag_two_args", "rpc_server_neidan_drag", []interface{}{int32(1001), int32(7)}},
		{"drag_id_string", "rpc_server_neidan_drag", []interface{}{"1001", int32(7), int32(2)}},
		{"drag_id_negative", "rpc_server_neidan_drag", []interface{}{int32(-1), int32(7), int32(2)}},
		{"drag_owner_string", "rpc_server_neidan_drag", []interface{}{int32(1001), "7", int32(2)}},
		{"drag_idx_negative", "rpc_server_neidan_drag", []interface{}{int32(1001), int32(7), int32(-1)}},
		{"drag_idx_string", "rpc_server_neidan_drag", []interface{}{int32(1001), int32(7), "2"}},
		{"drag_extra", "rpc_server_neidan_drag", []interface{}{int32(1001), int32(7), int32(2), int32(0)}},
		{"lianhua_no_args", "rpc_server_neidan_lianhua", nil},
		{"lianhua_idx_zero", "rpc_server_neidan_lianhua", []interface{}{int32(0)}},
		{"lianhua_idx_negative", "rpc_server_neidan_lianhua", []interface{}{int32(-1)}},
		{"lianhua_idx_string", "rpc_server_neidan_lianhua", []interface{}{"2"}},
		{"lianhua_extra", "rpc_server_neidan_lianhua", []interface{}{int32(2), int32(0)}},
		{"lianhua_info_extra", "rpc_server_neidan_lianhua_info", []interface{}{int32(1)}},
		{"lianhua_info_string", "rpc_server_neidan_lianhua_info", []interface{}{"x"}},
		{"merge_all_extra", "rpc_server_neidan_merge_all", []interface{}{int32(1)}},
		{"merge_all_string", "rpc_server_neidan_merge_all", []interface{}{"x"}},
		{"open_pack_no_args", "rpc_server_neidan_open_pack", nil},
		{"open_pack_negative", "rpc_server_neidan_open_pack", []interface{}{int32(-1)}},
		{"open_pack_string", "rpc_server_neidan_open_pack", []interface{}{"2"}},
		{"open_pack_extra", "rpc_server_neidan_open_pack", []interface{}{int32(2), int32(0)}},
		{"pack_info_no_args", "rpc_server_neidan_pack_info", nil},
		{"pack_info_string", "rpc_server_neidan_pack_info", []interface{}{"x"}},
		{"pack_info_extra", "rpc_server_neidan_pack_info", []interface{}{int32(-1), int32(0)}},
		{"right_summ_no_args", "rpc_server_neidan_right_click_summ_neidan", nil},
		{"right_summ_negative", "rpc_server_neidan_right_click_summ_neidan", []interface{}{int32(-1)}},
		{"right_summ_string", "rpc_server_neidan_right_click_summ_neidan", []interface{}{"1002"}},
		{"right_summ_extra", "rpc_server_neidan_right_click_summ_neidan", []interface{}{int32(1002), int32(0)}},
		{"right_user_no_args", "rpc_server_neidan_right_click_user_neidan", nil},
		{"right_user_one_arg", "rpc_server_neidan_right_click_user_neidan", []interface{}{int32(1001)}},
		{"right_user_id_string", "rpc_server_neidan_right_click_user_neidan", []interface{}{"1001", int32(7)}},
		{"right_user_summon_string", "rpc_server_neidan_right_click_user_neidan", []interface{}{int32(1001), "7"}},
		{"right_user_extra", "rpc_server_neidan_right_click_user_neidan", []interface{}{int32(1001), int32(7), int32(0)}},
		{"zhaohuan_no_args", "rpc_server_neidan_zhaohuan", nil},
		{"zhaohuan_flag_zero", "rpc_server_neidan_zhaohuan", []interface{}{int32(0)}},
		{"zhaohuan_flag_three", "rpc_server_neidan_zhaohuan", []interface{}{int32(3)}},
		{"zhaohuan_flag_string", "rpc_server_neidan_zhaohuan", []interface{}{"1"}},
		{"zhaohuan_extra", "rpc_server_neidan_zhaohuan", []interface{}{int32(1), int32(0)}},
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterNeidanHandlers(dispatch, cfg)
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
			a := actorOf(30002, "炼丹测试")
			a.State.Cash = 5000
			a.State.Yuanbao = 5000
			a.State.NeidanCap = 3
			before := neidanFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := neidanFingerprint(a.State); before != after {
				t.Fatalf("非法炼丹请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法炼丹请求不应进入 actor 队列，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法炼丹请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}
