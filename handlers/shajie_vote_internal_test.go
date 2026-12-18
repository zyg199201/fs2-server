package handlers

import (
	"encoding/binary"
	shajiepkg "fs2server/internal/shajie"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// shajie_vote_internal_test.go —— 乙阶段 E3（995/993/992 投票广播）wire 级守卫。
//
// 与 E2 共用 newGroupFixture / decodeCall / readShajieReply。
// 验证点：起票→995 广播全队（vote_info_t 字段来源与无权威源默认）、
// 确认→993、取消/进本→992（wire 0 值）、994 无权威源不广播。

// newVoteFixture 在 group fixture 上挂一个 VoteManager。
func newVoteFixture(t *testing.T) (*proto.RpcConfig, *fs2server.TeamManager, *fs2server.World, *fs2server.VoteManager, uint32) {
	t.Helper()
	cfg, tm, w, teamID := newGroupFixture(t)
	vm := fs2server.NewVoteManager(w, cfg)
	return cfg, tm, w, vm, teamID
}

// startVoteByHandler 用真帧驱动 999 起票（同时验证 995 广播由 handler 触发）。
// sel 可选：注入 E4 selection（Record 副本权威名），验证 shajie_name 回填。
func startVoteByHandler(t *testing.T, cfg *proto.RpcConfig, tm *fs2server.TeamManager, w *fs2server.World, vm *fs2server.VoteManager, difficult, reward string, sel ...*shajiepkg.ShajieSelectionManager) {
	t.Helper()
	var selMgr *shajiepkg.ShajieSelectionManager
	if len(sel) > 0 {
		selMgr = sel[0]
	}
	h := ShajieLeaderSetting{VM: vm, TM: tm, Cfg: cfg, Sel: selMgr}
	// 999 wire 值 = arg_count-1 = 1：class178 vote_setting_t{difficult, reward_method}。
	// 客户端 shajie_enter_panel 送的是 {hard_level, reward_type}。
	args := decodeCall(t, cfg, cfg.ByName("rpc_server_shajie_leader_setting").ID,
		[]interface{}{map[string]interface{}{"difficult": difficult, "reward_method": reward}})
	h.Handle(w.ByUID(1), args)
}

// TestPopVoteDialog_995：起票成功 → 全队每人收到 995（vote_info_t + is_speed_mode + agent_yb）。
// vote_info_t 字段：leader/members 权威；difficult/reward_method 来自起票参数；
// shajie_name/jingli/enable_difficults/can_use_haitang/susha_st 无权威源回默认。
func TestPopVoteDialog_995(t *testing.T) {
	cfg, tm, w, vm, teamID := newVoteFixture(t)
	startVoteByHandler(t, cfg, tm, w, vm, "神话", "掉落全部")
	if !vm.Active(teamID) {
		t.Fatal("起票后投票未激活")
	}
	fid := cfg.ByName("rpc_client_shajie_pop_vote_dialog").ID
	uids := tm.MemberUIDs(1)
	for _, uid := range uids {
		got := readShajieReply(t, cfg, w.ByUID(uid), fid)
		if len(got) != 3 {
			t.Fatalf("uid=%d 995 有效参数=%d want 3", uid, len(got))
		}
		vi, ok := got[0].(map[string]interface{})
		if !ok {
			t.Fatalf("uid=%d vote_info 类型 %T want map", uid, got[0])
		}
		if vi["leader"] != int32(1) {
			t.Fatalf("uid=%d leader=%v want int32(1)", uid, vi["leader"])
		}
		if vi["difficult"] != "神话" || vi["reward_method"] != "掉落全部" {
			t.Fatalf("uid=%d 副本参数 difficult=%v reward_method=%v", uid, vi["difficult"], vi["reward_method"])
		}
		for _, k := range []string{"shajie_name"} {
			if vi[k] != "" {
				t.Fatalf("uid=%d %s=%v want 空串（无权威源）", uid, k, vi[k])
			}
		}
		if vi["jingli"] != int32(0) || vi["can_use_haitang"] != int32(0) {
			t.Fatalf("uid=%d jingli/can_use_haitang 应为 0（无权威源）: %v", uid, vi)
		}
		if eds, ok := vi["enable_difficults"].([]interface{}); !ok || len(eds) != 0 {
			t.Fatalf("uid=%d enable_difficults=%v want 空数组（无权威源）", uid, vi["enable_difficults"])
		}
		// is_speed_mode / agent_yb 无权威源 → 0/0
		if got[1] != int32(0) || got[2] != int32(0) {
			t.Fatalf("uid=%d is_speed_mode/agent_yb=%v/%v want 0/0", uid, got[1], got[2])
		}
		members, ok := vi["members"].([]interface{})
		if !ok || len(members) != 3 {
			t.Fatalf("uid=%d members=%v want 3 项", uid, vi["members"])
		}
		for i, raw := range members {
			m := raw.(map[string]interface{})
			if m["uid"] != int32(uids[i]) {
				t.Fatalf("uid=%d members[%d].uid=%v want %d", uid, i, m["uid"], uids[i])
			}
			if m["name"] == "" || m["school"] == "" {
				t.Fatalf("uid=%d members[%d] name/school 为空: %v", uid, i, m)
			}
			if m["vote_result"] != int32(0) {
				t.Fatalf("uid=%d members[%d].vote_result=%v want 0（起票无人确认）", uid, i, m["vote_result"])
			}
			if m["susha_st"] != int32(0) {
				t.Fatalf("uid=%d members[%d].susha_st=%v want 0（994 无权威源）", uid, i, m["susha_st"])
			}
		}
	}
}

// TestPopVoteDialog_995_CopyName：起票路径写入 CopyName 后，995 的 shajie_name
// 回填副本权威名（E4 loading 图预贴 "新ui/loading/<name>_N.fsi" 依赖此字段）。
func TestPopVoteDialog_995_CopyName(t *testing.T) {
	cfg, tm, w, vm, _ := newVoteFixture(t)
	sel := shajiepkg.NewShajieSelectionManager()
	sel.Record(1, shajiepkg.ShajieSelection{Name: "冰冻岐山", Diff: "困难", Step: 1})
	startVoteByHandler(t, cfg, tm, w, vm, "困难", "掉落经验", sel)
	fid := cfg.ByName("rpc_client_shajie_pop_vote_dialog").ID
	got := readShajieReply(t, cfg, w.ByUID(2), fid)
	vi := got[0].(map[string]interface{})
	if vi["shajie_name"] != "冰冻岐山" {
		t.Fatalf("shajie_name=%v want 冰冻岐山（CopyName 回填）", vi["shajie_name"])
	}
}

// TestPopVoteDialog_995_EnableDifficulties：真机"无法选择难度"回归守卫。
// 客户端 set_enable_level_setting_button 先 disable 全部难度按钮，只按
// enable_difficults 里的名字逐个 enable；服务端必须把该副本权威主表里
// ExpByDifficulty 的 key 填进去，否则玩家一个难度都选不了。
func TestPopVoteDialog_995_EnableDifficulties(t *testing.T) {
	cfg, tm, w, vm, _ := newVoteFixture(t)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("加载权威副本表: %v", err)
	}
	sel := shajiepkg.NewShajieSelectionManager()
	sel.Record(1, shajiepkg.ShajieSelection{Name: "冰冻岐山", Diff: "困难", Step: 1})
	// 用真帧驱动起票，Handler 带 Data（生产路径 main 注入同款）。
	h := ShajieLeaderSetting{VM: vm, TM: tm, Cfg: cfg, Sel: sel, Data: data}
	args := decodeCall(t, cfg, cfg.ByName("rpc_server_shajie_leader_setting").ID,
		[]interface{}{map[string]interface{}{"difficult": "", "reward_method": "随机"}})
	h.Handle(w.ByUID(1), args)

	fid := cfg.ByName("rpc_client_shajie_pop_vote_dialog").ID
	got := readShajieReply(t, cfg, w.ByUID(2), fid)
	vi := got[0].(map[string]interface{})
	eds, ok := vi["enable_difficults"].([]interface{})
	if !ok || len(eds) == 0 {
		t.Fatalf("enable_difficults=%v want 非空（含副本权威难度）", vi["enable_difficults"])
	}
	want := map[string]bool{}
	for _, d := range data.CopyByName("冰冻岐山").Difficulties() {
		want[d] = true
	}
	if len(eds) != len(want) {
		t.Fatalf("enable_difficults=%v want %v", eds, want)
	}
	for _, raw := range eds {
		d, _ := raw.(string)
		if !want[d] {
			t.Fatalf("enable_difficults 含非权威难度 %q", d)
		}
	}
	// 空 difficult 应回填数据首个难度，避免客户端没有一个预勾选。
	if vi["difficult"] == "" {
		t.Fatal("difficult 空串未回填，客户端将无难度预勾选")
	}
	if !want[vi["difficult"].(string)] {
		t.Fatalf("回填的 difficult=%v 不在权威难度表", vi["difficult"])
	}
}

// TestNoSushaBroadcast_994：起票/确认链路不产生 994 帧（速通状态无权威源，跳过）。
func TestNoSushaBroadcast_994(t *testing.T) {
	cfg, tm, w, vm, _ := newVoteFixture(t)
	startVoteByHandler(t, cfg, tm, w, vm, "困难", "掉落经验")
	// 起票已发 995；清掉后确认再发 993。全程不应出现 994。
	for _, uid := range []uint32{1, 2, 3} {
		drainFrames(w.ByUID(uid), cfg.ByName("rpc_client_shajie_pop_vote_dialog").ID)
	}
	h := MemberConfirm{VM: vm, TM: tm, Cfg: cfg}
	h.Handle(w.ByUID(2), decodeCall(t, cfg, cfg.ByName("rpc_server_shajie_member_confirm").ID,
		[]interface{}{int32(0), int32(1)}))
	fid994 := cfg.ByName("rpc_client_shajie_member_susha_st").ID
	for _, uid := range []uint32{1, 2, 3} {
		a := w.ByUID(uid)
		select {
		case frame := <-a.Out:
			pid := int(binary.LittleEndian.Uint32(frame[:4]))
			if pid == fid994 {
				t.Fatalf("uid=%d 不应产生 994（速通无权威源）", uid)
			}
		default:
		}
	}
}

// TestMemberConfirmBroadcast_993：确认成功 → 全队收到 993(player_id, result)，result=1。
func TestMemberConfirmBroadcast_993(t *testing.T) {
	cfg, tm, w, vm, teamID := newVoteFixture(t)
	if !vm.StartVote(teamID, tm.ByUID(1)) {
		t.Fatal("StartVote 失败")
	}
	h := MemberConfirm{VM: vm, TM: tm, Cfg: cfg}
	// 1000 wire 值 = 2：args[0]=is_use_item, args[1]=vote(=is_confirm)。
	h.Handle(w.ByUID(2), decodeCall(t, cfg, cfg.ByName("rpc_server_shajie_member_confirm").ID,
		[]interface{}{int32(0), int32(1)}))
	fid := cfg.ByName("rpc_client_shajie_member_confirm").ID
	for _, uid := range []uint32{1, 2, 3} {
		got := readShajieReply(t, cfg, w.ByUID(uid), fid)
		if len(got) != 2 || got[0] != int32(2) || got[1] != int32(1) {
			t.Fatalf("uid=%d 993=%v want [2 1]", uid, got)
		}
	}
}

// TestCloseVoteBroadcast_992：取消/进本 → 992（wire 0 值，无有效参数）广播全队。
func TestCloseVoteBroadcast_992(t *testing.T) {
	t.Run("取消", func(t *testing.T) {
		cfg, tm, w, vm, teamID := newVoteFixture(t)
		if !vm.StartVote(teamID, tm.ByUID(1)) {
			t.Fatal("StartVote 失败")
		}
		h := CancelVote{VM: vm, TM: tm, Cfg: cfg}
		h.Handle(w.ByUID(1), nil)
		fid := cfg.ByName("rpc_client_shajie_close_vote_dialog").ID
		for _, uid := range []uint32{1, 2, 3} {
			got := readShajieReply(t, cfg, w.ByUID(uid), fid)
			if len(got) != 0 {
				t.Fatalf("uid=%d 992 有效参数=%d want 0", uid, len(got))
			}
		}
	})
	t.Run("进本", func(t *testing.T) {
		cfg, tm, w, vm, teamID := newVoteFixture(t)
		if !vm.StartVote(teamID, tm.ByUID(1)) {
			t.Fatal("StartVote 失败")
		}
		vm.Confirm(1, teamID)
		vm.Confirm(2, teamID)
		vm.Confirm(3, teamID)
		h := EnterCopy{VM: vm, TM: tm, Cfg: cfg}
		h.Handle(w.ByUID(1), nil)
		fid := cfg.ByName("rpc_client_shajie_close_vote_dialog").ID
		for _, uid := range []uint32{1, 2, 3} {
			got := readShajieReply(t, cfg, w.ByUID(uid), fid)
			if len(got) != 0 {
				t.Fatalf("uid=%d 992 有效参数=%d want 0", uid, len(got))
			}
		}
	})
}

// TestRegisterVoteHandlers_CfgWired：注册后各 handler 持有 Cfg（广播可发）。
func TestRegisterVoteHandlers_CfgWired(t *testing.T) {
	cfg, tm, w, vm, _ := newVoteFixture(t)
	dispatch := map[int]Handler{}
	RegisterVoteHandlers(dispatch, cfg, vm, tm)
	for fid, want := range map[int]bool{
		cfg.ByName("rpc_server_shajie_leader_setting").ID: true,
		cfg.ByName("rpc_server_shajie_member_confirm").ID: true,
		cfg.ByName("rpc_server_shajie_cancel_vote").ID:    true,
		cfg.ByName("rpc_client_enter_copy").ID:            true,
	} {
		if !want {
			continue
		}
		if dispatch[fid] == nil {
			t.Fatalf("dispatch 缺 fid=%d", fid)
		}
	}
	_ = w
}
