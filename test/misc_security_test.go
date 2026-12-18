package test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// P4 第十批：排行榜、组队阵法、聊天、杀劫信息/阶段/道具、玩家详情、技能学习、龙钰。
// 目标：所有非法 C2S 输入在改状态、入队或发下行帧之前被 reject 拦截。

type miscSecRow struct {
	name string
	op   string
	args []interface{}
}

func miscCloneArgs(in []interface{}) []interface{} {
	out := make([]interface{}, len(in))
	copy(out, in)
	return out
}

func miscStateFingerprint(st *fs2server.PlayerState) string {
	return fmt.Sprintf("name=%q cash=%d yb=%d lvl=%d lineup=%d skills=%v items=%v",
		st.Name, st.Cash, st.Yuanbao, st.Level, st.LineupDefault, st.Skills, st.Items)
}

func newMiscSecurityDispatch(t *testing.T, cfg *proto.RpcConfig) map[int]handlers.Handler {
	t.Helper()
	dispatch := map[int]handlers.Handler{}

	// 排行榜
	svc := fs2server.NewRankingService(filepath.Join(t.TempDir(), "players"))
	handlers.RegisterRankingHandlers(dispatch, cfg, svc)

	// 聊天
	handlers.RegisterChatHandlers(dispatch, cfg, &handlers.ChatService{World: fs2server.NewWorld(), Cfg: cfg})

	// 阵法（直接绑定两个入口，避免依赖整张组队注册表）
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	if fi := cfg.ByName("rpc_server_lineup_info"); fi != nil {
		dispatch[fi.ID] = handlers.LineupInfo{Cfg: cfg}
	}
	if fi := cfg.ByName("rpc_server_lineup_set_default"); fi != nil {
		dispatch[fi.ID] = handlers.LineupSetDefault{TM: tm, Cfg: cfg}
	}

	// 杀劫信息/关卡
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	handlers.RegisterShajieHandlers(dispatch, cfg, data)
	handlers.RegisterShajieItemUseHandlers(dispatch, cfg, &handlers.ShajieFlow{Cfg: cfg})
	handlers.RegisterShajieStageHandlers(dispatch, cfg, &handlers.ShajieFlow{Cfg: cfg})

	// 玩家详情、技能学习、龙钰
	handlers.RegisterPlayerDetailHandlers(dispatch, cfg, fs2server.NewWorld())
	handlers.RegisterSkillLearnHandler(dispatch, cfg)
	handlers.RegisterLongyuHandlers(dispatch, cfg)
	return dispatch
}

func TestMiscSecurityRejectsMalformedArgs(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newMiscSecurityDispatch(t, cfg)
	long65 := strings.Repeat("a", 65)
	long1025 := strings.Repeat("a", 1025)
	long33 := strings.Repeat("1", 33)

	var rows []miscSecRow
	add := func(op string, suffix string, args []interface{}) {
		rows = append(rows, miscSecRow{op + "/" + suffix, op, args})
	}

	// ---- 排行榜：所有解析模式都覆盖缺参、多参、逐位置错类型、页号越界 ----
	rankValid := []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_rank_user_grade_page", []interface{}{int32(7), int32(1)}},
		{"rpc_server_rank_user_grade_school_page", []interface{}{int32(7), int32(1), int32(1)}},
		{"rpc_server_rank_user_ability_jingjie_page", []interface{}{int32(7), int32(2), int32(1)}},
		{"rpc_server_rank_user_ability_kinds_page", []interface{}{int32(7), int32(14), int32(1)}},
		{"rpc_server_rank_digong_page", []interface{}{int32(2), int32(7), int32(1)}},
		{"rpc_server_rank_fabao_page", []interface{}{int32(1), int32(7), int32(1)}},
		{"rpc_server_rank_user_shajie", []interface{}{int32(7), int32(1), int32(2), int32(1)}},
		{"rpc_server_hero_party_rank_page", []interface{}{"kaiguang", int32(1), int32(7), int32(1)}},
	}
	for _, rv := range rankValid {
		n := len(rv.args)
		add(rv.op, "missing", rv.args[:n-1])
		add(rv.op, "extra", append(miscCloneArgs(rv.args), int32(1)))
		for i, v := range rv.args {
			var wrong interface{} = "x"
			if _, ok := v.(string); ok {
				wrong = int32(1)
			}
			a := miscCloneArgs(rv.args)
			a[i] = wrong
			add(rv.op, fmt.Sprintf("wrong_arg%d", i), a)
		}
		a0 := miscCloneArgs(rv.args)
		a0[n-1] = int32(0)
		add(rv.op, "page0", a0)
		aNeg := miscCloneArgs(rv.args)
		aNeg[n-1] = int32(-1)
		add(rv.op, "page_neg", aNeg)
	}
	add("rpc_server_rank_user_ability_kinds_page", "kind_neg", []interface{}{int32(7), int32(-1), int32(1)})
	add("rpc_server_rank_fabao_page", "fabao_type0", []interface{}{int32(0), int32(7), int32(1)})
	add("rpc_server_rank_fabao_page", "fabao_type3", []interface{}{int32(3), int32(7), int32(1)})
	add("rpc_server_rank_user_shajie", "copy_neg", []interface{}{int32(7), int32(-1), int32(2), int32(1)})
	add("rpc_server_rank_user_shajie", "boss_neg", []interface{}{int32(7), int32(1), int32(-1), int32(1)})
	add("rpc_server_hero_party_rank_page", "group_long", []interface{}{long65, int32(1), int32(7), int32(1)})
	add("rpc_server_rank_personal", "missing", []interface{}{int32(1)})
	add("rpc_server_rank_personal", "extra", []interface{}{int32(1), int32(7), int32(1)})
	add("rpc_server_rank_personal", "typ_wrong", []interface{}{"1", int32(7)})
	add("rpc_server_rank_personal", "ver_wrong", []interface{}{int32(1), "7"})
	add("rpc_server_rank_personal", "typ_neg", []interface{}{int32(-1), int32(7)})

	// ---- 阵法 ----
	add("rpc_server_lineup_info", "extra_int", []interface{}{int32(1)})
	add("rpc_server_lineup_info", "extra_str", []interface{}{"x"})
	add("rpc_server_lineup_set_default", "missing", nil)
	add("rpc_server_lineup_set_default", "three_args", []interface{}{int32(1), int32(2), int32(3)})
	add("rpc_server_lineup_set_default", "arg0_bool", []interface{}{true})
	add("rpc_server_lineup_set_default", "arg0_float", []interface{}{float64(1001)})
	add("rpc_server_lineup_set_default", "arg1_bool", []interface{}{int32(1), true})
	add("rpc_server_lineup_set_default", "str_long", []interface{}{long65})
	add("rpc_server_lineup_set_default", "str_not_num", []interface{}{"abc"})
	add("rpc_server_lineup_set_default", "str_empty", []interface{}{""})
	add("rpc_server_lineup_set_default", "id_9999", []interface{}{int32(9999)})
	add("rpc_server_lineup_set_default", "id_neg", []interface{}{int32(-1)})
	add("rpc_server_lineup_set_default", "combo_bad_id", []interface{}{"lineup", "abc"})

	// ---- 聊天 ----
	add("rpc_server_chat", "missing_msg", []interface{}{int32(2)})
	add("rpc_server_chat", "extra_arg", []interface{}{int32(2), "hi", int32(1)})
	add("rpc_server_chat", "channel_wrong", []interface{}{"2", "hi"})
	add("rpc_server_chat", "channel_neg", []interface{}{int32(-1), "hi"})
	add("rpc_server_chat", "channel_system", []interface{}{int32(4), "hi"})
	add("rpc_server_chat", "channel_private", []interface{}{int32(1), "hi"})
	add("rpc_server_chat", "channel_unknown", []interface{}{int32(13), "hi"})
	add("rpc_server_chat", "msg_wrong", []interface{}{int32(2), int32(1)})
	add("rpc_server_chat", "msg_empty", []interface{}{int32(2), ""})
	add("rpc_server_chat", "msg_long", []interface{}{int32(2), long1025})
	add("rpc_server_broadcast", "missing", nil)
	add("rpc_server_broadcast", "extra", []interface{}{"hi", int32(1)})
	add("rpc_server_broadcast", "msg_wrong", []interface{}{int32(1)})
	add("rpc_server_broadcast", "msg_empty", []interface{}{""})
	add("rpc_server_broadcast", "msg_long", []interface{}{long1025})

	// ---- 杀劫信息 / 关卡 ----
	add("rpc_server_shajie_info_req", "extra_int", []interface{}{int32(1)})
	add("rpc_server_shajie_info_req", "extra_str", []interface{}{"x"})
	stepOp := "rpc_server_shajie_step_req"
	add(stepOp, "missing", nil)
	add(stepOp, "extra", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": int32(1)}, int32(1)})
	add(stepOp, "nil_arg", []interface{}{nil})
	add(stepOp, "top_wrong", []interface{}{int32(1)})
	add(stepOp, "map_missing_name", []interface{}{map[string]interface{}{"diffcult": "困难", "step": int32(1)}})
	add(stepOp, "map_name_wrong", []interface{}{map[string]interface{}{"shajie_name": int32(1), "diffcult": "困难", "step": int32(1)}})
	add(stepOp, "map_name_empty", []interface{}{map[string]interface{}{"shajie_name": "", "diffcult": "困难", "step": int32(1)}})
	add(stepOp, "map_name_long", []interface{}{map[string]interface{}{"shajie_name": long65 + long65, "diffcult": "困难", "step": int32(1)}})
	add(stepOp, "map_diff_empty", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "", "step": int32(1)}})
	add(stepOp, "map_diff_wrong", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": int32(1), "step": int32(1)}})
	add(stepOp, "map_step_wrong", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": "1"}})
	add(stepOp, "map_step_float", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": float64(1)}})
	add(stepOp, "map_step0", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": int32(0)}})
	add(stepOp, "map_step_neg", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": int32(-1)}})
	add(stepOp, "slice_len2", []interface{}{[]interface{}{"轩辕坟洞", "困难"}})
	add(stepOp, "slice_len4", []interface{}{[]interface{}{"轩辕坟洞", "困难", int32(1), int32(2)}})
	add(stepOp, "slice_name_wrong", []interface{}{[]interface{}{int32(1), "困难", int32(1)}})
	add(stepOp, "slice_diff_wrong", []interface{}{[]interface{}{"轩辕坟洞", int32(1), int32(1)}})
	add(stepOp, "slice_step_wrong", []interface{}{[]interface{}{"轩辕坟洞", "困难", "1"}})
	add(stepOp, "copy_unknown", []interface{}{map[string]interface{}{"shajie_name": "不存在的副本", "diffcult": "困难", "step": int32(1)}})
	add(stepOp, "diff_unknown", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "不存在难度", "step": int32(1)}})
	add(stepOp, "step_99", []interface{}{map[string]interface{}{"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": int32(99)}})

	// ---- 玩家详情 ----
	pd := "rpc_server_player_detail_info_req"
	add(pd, "missing", nil)
	add(pd, "extra", []interface{}{int32(1), int32(2)})
	add(pd, "wrong_type", []interface{}{"1"})
	add(pd, "uid0", []interface{}{int32(0)})
	add(pd, "uid_neg", []interface{}{int32(-1)})

	// ---- 道具使用（383） ----
	iu := "rpc_server_item_use"
	add(iu, "missing", nil)
	add(iu, "one_arg", []interface{}{int32(1)})
	add(iu, "three_args", []interface{}{int32(1), int32(1), int32(0)})
	add(iu, "item_wrong", []interface{}{"1", int32(1)})
	add(iu, "item0", []interface{}{int32(0), int32(1)})
	add(iu, "item_neg", []interface{}{int32(-1), int32(1)})
	add(iu, "user_wrong", []interface{}{int32(1), "1"})
	add(iu, "user_neg", []interface{}{int32(1), int32(-1)})

	// ---- 阶段击杀（307） ----
	sk := "rpc_server_do_kill_npc"
	add(sk, "missing", nil)
	add(sk, "extra", []interface{}{int32(1), int32(2)})
	add(sk, "wrong_type", []interface{}{"1"})
	add(sk, "id_neg", []interface{}{int32(-1)})

	// ---- 技能学习（645） ----
	sl := "rpc_server_learn_skill"
	add(sl, "missing", nil)
	add(sl, "one_arg", []interface{}{"1110102"})
	add(sl, "three_args", []interface{}{"1110102", int32(0), int32(0)})
	add(sl, "sid_wrong", []interface{}{int32(1110102), int32(0)})
	add(sl, "sid_empty", []interface{}{"", int32(0)})
	add(sl, "sid_not_num", []interface{}{"abc", int32(0)})
	add(sl, "sid_zero", []interface{}{"0", int32(0)})
	add(sl, "sid_neg", []interface{}{"-1", int32(0)})
	add(sl, "sid_overflow", []interface{}{"99999999999999999999", int32(0)})
	add(sl, "sid_long", []interface{}{long33, int32(0)})
	add(sl, "flag_wrong", []interface{}{"1110102", "0"})
	add(sl, "flag_neg", []interface{}{"1110102", int32(-1)})
	add(sl, "flag_2", []interface{}{"1110102", int32(2)})

	// ---- 龙钰 4 条零参 C2S ----
	for _, op := range []string{
		"rpc_server_longyu_cuilian_gain",
		"rpc_server_longyu_cuilian_info",
		"rpc_server_longyu_cuilian_quicken",
		"rpc_server_longyu_cuilian_start",
	} {
		add(op, "extra_int", []interface{}{int32(1)})
		add(op, "extra_str", []interface{}{"x"})
	}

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
			a := actorOf(41001, "杂项安全测试")
			before := miscStateFingerprint(a.State)
			h.Handle(a, tc.args)
			if after := miscStateFingerprint(a.State); before != after {
				t.Fatalf("非法请求改变了状态:\nbefore=%s\nafter =%s", before, after)
			}
			if n := len(a.In); n != 0 {
				t.Fatalf("非法请求不应进入 actor 队列，实际=%d", n)
			}
			if n := len(a.Out); n != 0 {
				t.Fatalf("非法请求不应产生下行帧，实际=%d", n)
			}
		})
	}
}

func TestMiscValidArgsStillWork(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := newMiscSecurityDispatch(t, cfg)

	// 排行榜合法参数应回一帧。
	rankValid := []struct {
		op   string
		args []interface{}
	}{
		{"rpc_server_rank_user_grade_page", []interface{}{int32(7), int32(1)}},
		{"rpc_server_rank_user_grade_school_page", []interface{}{int32(7), int32(1), int32(1)}},
		{"rpc_server_rank_user_ability_jingjie_page", []interface{}{int32(7), int32(2), int32(1)}},
		{"rpc_server_rank_user_ability_kinds_page", []interface{}{int32(7), int32(14), int32(1)}},
		{"rpc_server_rank_digong_page", []interface{}{int32(2), int32(7), int32(1)}},
		{"rpc_server_rank_fabao_page", []interface{}{int32(1), int32(7), int32(1)}},
		{"rpc_server_rank_user_shajie", []interface{}{int32(7), int32(1), int32(2), int32(1)}},
		{"rpc_server_hero_party_rank_page", []interface{}{"kaiguang", int32(1), int32(7), int32(1)}},
		{"rpc_server_rank_personal", []interface{}{int32(1), int32(7)}},
	}
	for _, tc := range rankValid {
		t.Run(tc.op, func(t *testing.T) {
			fi := cfg.ByName(tc.op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", tc.op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", tc.op)
			}
			a := actorOf(41002, "排行合法")
			h.Handle(a, tc.args)
			if n := len(a.Out); n != 1 {
				t.Fatalf("合法排行榜请求应回 1 帧，实际=%d", n)
			}
		})
	}

	// 龙钰 4 条零参请求仍应入队 1 个 mutate。
	for _, op := range []string{
		"rpc_server_longyu_cuilian_gain",
		"rpc_server_longyu_cuilian_info",
		"rpc_server_longyu_cuilian_quicken",
		"rpc_server_longyu_cuilian_start",
	} {
		t.Run(op, func(t *testing.T) {
			fi := cfg.ByName(op)
			if fi == nil {
				t.Fatalf("rpc.cfg 缺 %s", op)
			}
			h := dispatch[fi.ID]
			if h == nil {
				t.Fatalf("handler 未注册 %s", op)
			}
			a := actorOf(41003, "龙钰合法")
			h.Handle(a, []interface{}{})
			if n := len(a.In); n != 1 {
				t.Fatalf("合法零参请求应入队 1 个 mutate，实际=%d", n)
			}
		})
	}

	// 杀劫信息（零参）与关卡（struct map）合法请求应回帧。
	t.Run("shajie_info_valid", func(t *testing.T) {
		fi := cfg.ByName("rpc_server_shajie_info_req")
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 rpc_server_shajie_info_req")
		}
		a := actorOf(41004, "杀劫信息")
		dispatch[fi.ID].Handle(a, nil)
		if n := len(a.Out); n != 1 {
			t.Fatalf("合法 660 应回 1 帧，实际=%d", n)
		}
	})
	t.Run("shajie_step_valid", func(t *testing.T) {
		fi := cfg.ByName("rpc_server_shajie_step_req")
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 rpc_server_shajie_step_req")
		}
		a := actorOf(41005, "杀劫关卡")
		dispatch[fi.ID].Handle(a, []interface{}{map[string]interface{}{
			"shajie_name": "轩辕坟洞", "diffcult": "困难", "step": int32(1),
		}})
		if n := len(a.Out); n != 1 {
			t.Fatalf("合法 661 应回 1 帧，实际=%d", n)
		}
	})
}
