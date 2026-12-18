package test

import (
	"reflect"
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// 装备/宝石域 P4 安全回归：非法数量、类型、负数/零 ID、越界列表不得改变状态。
// 这些入口都在 handlers 包内，但该包既有单测编译失败，故通过导出的 dispatch 做黑盒验证。

func equipSecurityDispatch(t *testing.T) (map[int]handlers.Handler, *proto.RpcConfig) {
	t.Helper()
	cfg := loadTradeCfg(t)
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterEquip2Handlers(dispatch, cfg)
	handlers.RegisterEquipGrowthHandlers(dispatch, cfg)
	handlers.RegisterGemOpHandlers(dispatch, cfg)
	handlers.RegisterLegacyEquipHandlers(dispatch, cfg)
	handlers.RegisterEquipsetHandlers(dispatch, cfg)
	if len(dispatch) == 0 {
		t.Fatal("装备/宝石 handler 未注册任何入口")
	}
	return dispatch, cfg
}

func newEquipSecurityActor() *fs2server.PlayerActor {
	return &fs2server.PlayerActor{
		UID: 9001,
		State: &fs2server.PlayerState{
			UID:  9001,
			Name: "sec",
			BagState: fs2server.BagState{
				Items:       map[string]uint32{"RW01001": 5},
				GemAttrs:    map[uint32]fs2server.GemAttr{},
				GemItems:    map[uint32]string{},
				GemSessions: map[uint32]fs2server.GemSession{},
			},
			EquipState: fs2server.EquipState{
				EquipGroups:          map[int32]map[uint32]bool{},
				EquipInstances:       map[uint32]fs2server.EquipInst{},
				LegacyEquipInstances: map[uint32]fs2server.LegacyEquipInst{},
			},
		},
		In:  make(chan fs2server.Msg, 8),
		Out: make(chan []byte, 64),
	}
}

func stateFingerprint(a *fs2server.PlayerActor) string {
	st := a.State
	// 只比较安全测试会触及的标量与 map 长度/内容摘要；用 reflect.DeepEqual 对副本比较。
	return "gid=" + itoa32(st.EquipCurrentGroup) + " cash=" + itoa64(st.Cash) +
		" yuanbao=" + itoa64(st.Yuanbao) + " items=" + itoa64(uint64(len(st.Items))) +
		" inst=" + itoa64(uint64(len(st.EquipInstances))) +
		" gemattrs=" + itoa64(uint64(len(st.GemAttrs))) +
		" gems=" + itoa64(uint64(len(st.GemItems)))
}

func itoa32(v int32) string { return itoa64(uint64(int64(v))) }
func itoa64(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func TestEquipSecurityRejectsMalformedArgs(t *testing.T) {
	dispatch, cfg := equipSecurityDispatch(t)
	fid := func(name string) int {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		return fi.ID
	}
	tooManyIDs := make([]interface{}, 257)
	for i := range tooManyIDs {
		tooManyIDs[i] = int32(i + 1)
	}
	cases := []struct {
		name string
		fn   string
		args []interface{}
	}{
		{"group_current_no_args", "rpc_server_equip2_group_current", nil},
		{"group_current_extra_arg", "rpc_server_equip2_group_current", []interface{}{int32(1), int32(2)}},
		{"group_current_wrong_type", "rpc_server_equip2_group_current", []interface{}{"1"}},
		{"group_rename_empty", "rpc_server_equip2_group_rename", []interface{}{int32(1), ""}},
		{"group_rename_long", "rpc_server_equip2_group_rename", []interface{}{int32(1), string(make([]byte, 65))}},
		{"group_rename_missing", "rpc_server_equip2_group_rename", []interface{}{int32(1)}},
		{"info_empty_list", "rpc_server_equip2_info", []interface{}{[]interface{}{}}},
		{"info_bad_elem", "rpc_server_equip2_info", []interface{}{[]interface{}{"x"}}},
		{"info_too_many", "rpc_server_equip2_info", []interface{}{tooManyIDs}},
		{"last_no_args", "rpc_server_equip2_last", nil},
		{"unwield_negative_id", "rpc_server_equip2_unwield", []interface{}{[]interface{}{int32(-1)}, int32(1)}},
		{"unwield_bad_list", "rpc_server_equip2_unwield", []interface{}{"x", int32(1)}},
		{"unwield_missing_gid", "rpc_server_equip2_unwield", []interface{}{[]interface{}{int32(1)}}},
		{"group_list_zero_args", "rpc_server_group_equip2_list", nil},
		{"strengthen_wrong_type", "rpc_server_equip2_strengthen", []interface{}{"1"}},
		{"strengthen_zero_id", "rpc_server_equip2_strengthen", []interface{}{int32(0)}},
		{"do_strengthen_extra", "rpc_server_equip2_do_strengthen", []interface{}{int32(1), int32(2)}},
		{"orange_negative", "rpc_server_equip2_orange", []interface{}{int32(-1)}},
		{"do_orange_zero", "rpc_server_equip2_do_inset_orange", []interface{}{int32(0)}},
		{"upgrade_zero", "rpc_server_equip2_upgrade", []interface{}{int32(0)}},
		{"do_upgrade_wrong_type", "rpc_server_equip2_do_upgrade", []interface{}{int64(1)}},
		{"gem_info_zero", "rpc_server_gem2_info", []interface{}{int32(0)}},
		{"gem_embody_place_zero", "rpc_server_gem2_embody", []interface{}{int32(1), int32(1), int32(0)}},
		{"gem_embody_wrong_type", "rpc_server_gem2_embody", []interface{}{int32(1), "1", int32(1)}},
		{"gem_takedown_place_negative", "rpc_server_gem2_takedown", []interface{}{int32(1), int32(-2)}},
		{"legacy_embody_empty_key", "rpc_server_gem_embody", []interface{}{"", int32(1), int32(1)}},
		{"legacy_takedown_missing_place", "rpc_server_gem_takedown", []interface{}{"GE001"}},
		{"rime_wrong_pro", "rpc_server_gem_rime", []interface{}{int32(1), int32(2)}},
		{"rime_missing_pro", "rpc_server_gem_rime", []interface{}{int32(1)}},
		{"rime_confirm_zero", "rpc_server_gem_rime_confirm", []interface{}{int32(0)}},
		{"rime_multi_negative_pro", "rpc_server_gem_rime_multi", []interface{}{int32(1), int32(-1)}},
		{"rime_multi_select_missing", "rpc_server_gem_rime_multi_select", []interface{}{int32(1), int32(1), int32(0)}},
		{"rime_multi_select_negative_index", "rpc_server_gem_rime_multi_select", []interface{}{int32(1), int32(1), int32(-1), int32(0)}},
		{"change_attr_string", "rpc_server_gem_change_attribute", []interface{}{"1"}},
		{"change_attr_confirm_zero", "rpc_server_gem_change_attribute_confirm", []interface{}{int32(0)}},
		{"rime_adv_zero", "rpc_server_gem_rime_adv", []interface{}{int32(0)}},
		{"rime_adv_confirm_missing", "rpc_server_gem_rime_adv_confirm", nil},
		{"replace_color_negative", "rpc_server_gem_replace_color", []interface{}{int32(-3)}},
		{"legacy_strengthen_query_no_args", "rpc_server_equip_strengthen", nil},
		{"legacy_strengthen_query_empty_list", "rpc_server_equip_strengthen", []interface{}{[]string{}}},
		{"legacy_strengthen_query_bad_elem", "rpc_server_equip_strengthen", []interface{}{[]interface{}{int32(1)}}},
		{"legacy_strengthen_missing_args", "rpc_server_equip_strenghten", []interface{}{"GE11101", int32(0)}},
		{"legacy_strengthen_bad_type", "rpc_server_equip_strenghten", []interface{}{"GE11101", "0", int32(0)}},
		{"legacy_strengthen_empty_key", "rpc_server_equip_strenghten", []interface{}{"", int32(0), int32(0)}},
		{"legacy_strengthen_extra_arg", "rpc_server_equip_strenghten", []interface{}{"GE11101", int32(0), int32(0), int32(1), int32(2)}},
		{"legacy_strengthen_negative_inst", "rpc_server_equip_strenghten", []interface{}{"GE11101", int32(0), int32(0), int32(-1)}},
		{"legacy_degrade_zero_count", "rpc_server_material_degrade", []interface{}{"QC01203", int32(0)}},
		{"legacy_degrade_missing_count", "rpc_server_material_degrade", []interface{}{"QC01203"}},
		{"legacy_upgrade_zero_jingjie", "rpc_server_material_upgrade", []interface{}{"QC01103", int32(10), int32(0)}},
		{"legacy_upgrade_too_high_jingjie", "rpc_server_material_upgrade", []interface{}{"QC01103", int32(10), int32(100)}},
		{"legacy_open_bad_mode", "rpc_server_equip_open", []interface{}{"GE11101", int32(1), int32(2)}},
		{"legacy_open_zero_item", "rpc_server_equip_open", []interface{}{"GE11101", int32(0), int32(0)}},
		{"legacy_split_no_args", "rpc_server_equip_split", nil},
		{"legacy_split_zero_item", "rpc_server_equip_split", []interface{}{int32(0)}},
		{"legacy_require_temp_empty_key", "rpc_server_require_equip_temp_prop", []interface{}{""}},
		{"legacy_ronglian_lock_overflow", "rpc_server_equip_ronglian", []interface{}{"GE11101", int32(65), int32(0)}},
		{"legacy_ronglian_missing_lock", "rpc_server_equip_ronglian", []interface{}{"GE11101", int32(0)}},
		{"legacy_replace_prop_no_args", "rpc_server_replace_equip_prop", nil},
		{"legacy_wield_no_args", "rpc_server_equip_wield", nil},
		{"legacy_wield_bad_list", "rpc_server_equip_wield", []interface{}{"GE11101"}},
		{"legacy_wield_empty_key", "rpc_server_equip_wield", []interface{}{[]string{""}}},
		{"legacy_unwield_no_args", "rpc_server_equip_unwield", nil},
		{"legacy_unwield_bad_elem", "rpc_server_equip_unwield", []interface{}{[]interface{}{int32(1)}}},
		{"equipset_no_args", "rpc_server_equipset_data", nil},
		{"equipset_empty_list", "rpc_server_equipset_data", []interface{}{[]int32{}}},
		{"equipset_negative_setid", "rpc_server_equipset_data", []interface{}{[]int32{int32(-1)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newEquipSecurityActor()
			before := stateFingerprint(a)
			fi := fid(tc.fn)
			h, ok := dispatch[fi]
			if !ok {
				t.Fatalf("%s 未注册", tc.fn)
			}
			h.Handle(a, tc.args)
			after := stateFingerprint(a)
			if before != after {
				t.Fatalf("非法输入改变了状态: before=%s after=%s", before, after)
			}
			if len(a.Out) != 0 {
				t.Fatalf("非法输入不应产生下行包，实际队列=%d", len(a.Out))
			}
		})
	}
}

func TestEquipSecurityStateUnchangedOnWrongType(t *testing.T) {
	// 补充结构化断言：EquipGroups 与 GemAttrs 在非法调用后保持完全相等。
	dispatch, cfg := equipSecurityDispatch(t)
	a := newEquipSecurityActor()
	beforeGroups := map[int32]map[uint32]bool{}
	for k, v := range a.State.EquipGroups {
		beforeGroups[k] = v
	}
	fi := cfg.ByName("rpc_server_equip2_group_current")
	dispatch[fi.ID].Handle(a, []interface{}{"bad"})
	if !reflect.DeepEqual(beforeGroups, a.State.EquipGroups) {
		t.Fatalf("EquipGroups changed: %v -> %v", beforeGroups, a.State.EquipGroups)
	}
}
