package test

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 召唤域（39 条 summon C2S）的 P4 安全回归：
// 非法参数必须在入队/改状态/发帧前被拒绝并 reject 留痕。

type summonSecOp struct {
	op    string
	types string // i=int32, s=string, l=list
}

var summonSecOps = []summonSecOp{
	{"rpc_server_click_summon", "i"},
	{"rpc_server_drop_summon", "i"},
	{"rpc_server_other_summon_info", "i"},
	{"rpc_server_set_summon_fight", "i"},
	{"rpc_server_set_train_summon", "ii"},
	{"rpc_server_set_summon_show", "i"},
	{"rpc_server_shoulong_renew", "i"},
	{"rpc_server_shoulong_skills", "i"},
	{"rpc_server_summon_change_resid", "ii"},
	{"rpc_server_summon_egg_batch_new", "i"},
	{"rpc_server_summon_egg_get_summon", "ii"},
	{"rpc_server_summon_egg_open_batch_panel", "i"},
	{"rpc_server_summon_element", "i"},
	{"rpc_server_summon_talent", "i"},
	{"rpc_server_summon_talent_confirm", "ii"},
	{"rpc_server_summon_wield_skill", "iisi"},
	{"rpc_server_summon_yuanbao_active_skill", "is"},
	{"rpc_server_use_shoulong", "i"},
	{"rpc_server_summon_renew_egg", "i"},
	{"rpc_server_summon_ronghe", "iii"},
	{"rpc_server_summon_ronghe_shoulong", "iii"},
	{"rpc_server_summon_shoulong_info", "i"},
	{"rpc_server_summon_shoulong_skills", "i"},
	{"rpc_server_summon_skills", "i"},
	{"rpc_server_summon_start_super_lianyao", "i"},
	{"rpc_server_summon_super_lianyao", "il"},
	{"rpc_server_summon_super_talent_confirm", "ii"},
	{"rpc_server_summon_swap", "ii"},
	{"rpc_server_summon_exchange_qinmi", "i"},
	{"rpc_server_summon_jinhua", "ii"},
	{"rpc_server_summon_lianyao", "i"},
	{"rpc_server_summon_mythic", "ii"},
	{"rpc_server_summon_niepan_section_info", "i"},
	{"rpc_server_summon_pawn", "i"},
	{"rpc_server_summon_pawnlist", ""},
	{"rpc_server_summon_qinmi_info", "i"},
	{"rpc_server_summon_qinmi_set_wuxing", "il"},
	{"rpc_server_summon_redeem", "i"},
	{"rpc_server_summon_rename", "is"},
}

func summonStateFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("name=%q fight=%d train=%d/%d summons=%v items=%v",
		st.Name, st.FightSummonID, st.TrainSummonID, st.TrainType, st.Summons, st.Items)
}

func summonArgsByTypes(types string, overwriteIdx int, overwriteVal interface{}) []interface{} {
	out := make([]interface{}, 0, len(types))
	for i := 0; i < len(types); i++ {
		var v interface{}
		switch types[i] {
		case 'i':
			v = int32(1)
		case 's':
			v = "a"
		case 'l':
			v = []interface{}{}
		}
		if i == overwriteIdx {
			v = overwriteVal
		}
		out = append(out, v)
	}
	return out
}

func summonWrongValue(t byte) interface{} {
	if t == 'i' {
		return "x"
	}
	if t == 's' {
		return int32(1)
	}
	return int32(1) // list 位置给非列表
}

func TestSummonSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterSummonHandlers(dispatch, cfg)

	type row struct {
		name string
		op   string
		args []interface{}
	}
	var rows []row
	for _, spec := range summonSecOps {
		n := len(spec.types)
		if n > 0 {
			rows = append(rows, row{spec.op + "/missing", spec.op, make([]interface{}, n-1)})
		}
		rows = append(rows, row{spec.op + "/extra_int", spec.op, append(summonArgsByTypes(spec.types, -1, nil), int32(1))})
		rows = append(rows, row{spec.op + "/extra_str", spec.op, append(summonArgsByTypes(spec.types, -1, nil), "x")})
		for i := 0; i < n; i++ {
			rows = append(rows, row{
				fmt.Sprintf("%s/wrong_arg%d", spec.op, i),
				spec.op,
				summonArgsByTypes(spec.types, i, summonWrongValue(spec.types[i])),
			})
		}
	}

	long65 := strings.Repeat("a", 65)
	bigList33 := make([]interface{}, 33)
	for i := range bigList33 {
		bigList33[i] = "lock"
	}
	badList9 := make([]interface{}, 9)
	for i := range badList9 {
		badList9[i] = int32(1)
	}
	rows = append(rows,
		row{"set_train_tid0", "rpc_server_set_train_summon", []interface{}{int32(1), int32(0)}},
		row{"set_train_tid4", "rpc_server_set_train_summon", []interface{}{int32(1), int32(4)}},
		row{"set_train_neg", "rpc_server_set_train_summon", []interface{}{int32(-1), int32(1)}},
		row{"wield_action2", "rpc_server_summon_wield_skill", []interface{}{int32(1), int32(2), "a", int32(0)}},
		row{"wield_name_empty", "rpc_server_summon_wield_skill", []interface{}{int32(1), int32(1), "", int32(0)}},
		row{"wield_name_long", "rpc_server_summon_wield_skill", []interface{}{int32(1), int32(1), long65, int32(0)}},
		row{"wield_slot_neg", "rpc_server_summon_wield_skill", []interface{}{int32(1), int32(1), "a", int32(-1)}},
		row{"yuanbao_empty", "rpc_server_summon_yuanbao_active_skill", []interface{}{int32(1), ""}},
		row{"yuanbao_long", "rpc_server_summon_yuanbao_active_skill", []interface{}{int32(1), long65}},
		row{"super_lock_notlist", "rpc_server_summon_super_lianyao", []interface{}{int32(1), "x"}},
		row{"super_lock_badelem", "rpc_server_summon_super_lianyao", []interface{}{int32(1), []interface{}{int32(1)}}},
		row{"super_lock_toomany", "rpc_server_summon_super_lianyao", []interface{}{int32(1), bigList33}},
		row{"super_lock_elem_long", "rpc_server_summon_super_lianyao", []interface{}{int32(1), []interface{}{long65}}},
		row{"wuxing_notlist", "rpc_server_summon_qinmi_set_wuxing", []interface{}{int32(1), "x"}},
		row{"wuxing_badelem", "rpc_server_summon_qinmi_set_wuxing", []interface{}{int32(1), []interface{}{"1"}}},
		row{"wuxing_toomany", "rpc_server_summon_qinmi_set_wuxing", []interface{}{int32(1), badList9}},
		row{"jinhua_kind0", "rpc_server_summon_jinhua", []interface{}{int32(1), int32(0)}},
		row{"jinhua_kind3", "rpc_server_summon_jinhua", []interface{}{int32(1), int32(3)}},
		row{"ronghe_adv2", "rpc_server_summon_ronghe", []interface{}{int32(1), int32(2), int32(2)}},
		row{"ronghe_shoulong_adv2", "rpc_server_summon_ronghe_shoulong", []interface{}{int32(1), int32(2), int32(2)}},
		row{"rename_empty", "rpc_server_summon_rename", []interface{}{int32(1), ""}},
		row{"rename_long", "rpc_server_summon_rename", []interface{}{int32(1), long65}},
	)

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
			a := actorOf(40001, "召唤测试")
			a.State.FightSummonID = 9
			a.State.TrainSummonID = 8
			a.State.TrainType = 2
			before := summonStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := summonStateFingerprint(a.State); before != after {
				t.Fatalf("非法召唤请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法召唤请求不应进入 actor 队列，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法召唤请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func TestSummonValidArgsStillEnqueue(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterSummonHandlers(dispatch, cfg)
	valid := []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_click_summon", []interface{}{int32(1)}},
		{"rpc_server_summon_pawnlist", []interface{}{}},
		{"rpc_server_set_train_summon", []interface{}{int32(1), int32(2)}},
		{"rpc_server_summon_wield_skill", []interface{}{int32(1), int32(1), "a", int32(0)}},
		{"rpc_server_summon_yuanbao_active_skill", []interface{}{int32(1), "a"}},
		{"rpc_server_summon_super_lianyao", []interface{}{int32(1), []interface{}{"iZZSpeed"}}},
		{"rpc_server_summon_qinmi_set_wuxing", []interface{}{int32(1), []interface{}{int32(1), int32(2)}}},
		{"rpc_server_summon_rename", []interface{}{int32(1), "新名字"}},
		{"rpc_server_summon_jinhua", []interface{}{int32(1), int32(1)}},
		{"rpc_server_summon_ronghe", []interface{}{int32(1), int32(2), int32(0)}},
		{"rpc_server_summon_ronghe_shoulong", []interface{}{int32(1), int32(2), int32(1)}},
	}
	for _, tc := range valid {
		t.Run(tc.op, func(t *testing.T) {
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			a := actorOf(40002, "召唤合法参数")
			h.Handle(a, tc.args)
			if n := len(a.In); n != 1 {
				t.Fatalf("合法参数应入队 1 个 mutate，实际=%d", n)
			}
		})
	}
}
