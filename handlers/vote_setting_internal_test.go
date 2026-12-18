package handlers

import (
	shajiepkg "fs2server/internal/shajie"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// vote_setting_internal_test.go —— 真机回归：投票面板「确认设置」也走 999，
// 不能覆盖已有投票的副本名/copyID/成员确认状态。
//
// 真机现象（2026-12-04 21:56）：队长选神话 → 队员看不到难度 → 全员同意 →
// 点「进入副本」无反应。根因是 999 无条件 StartVote 覆盖 session，把 NPC 菜单
// 起票写入的 CopyName 清空，998 收票后 name="" 被拒绝。

func leaderSettingFrame(t *testing.T, cfg *proto.RpcConfig, difficult, reward string) []interface{} {
	t.Helper()
	fid := cfg.ByName("rpc_server_shajie_leader_setting").ID
	return decodeCall(t, cfg, fid, []interface{}{
		map[string]interface{}{"difficult": difficult, "reward_method": reward},
	})
}

func TestLeaderSetting_999_KeepsExistingVote(t *testing.T) {
	cfg, tm, w, vm, teamID := newVoteFixture(t)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本表: %v", err)
	}
	// 模拟 NPC 菜单「进入副本」起票：副本名/copyID 已落库，队员已确认。
	if !vm.StartVote(teamID, tm.ByUID(1)) {
		t.Fatal("起票失败")
	}
	vm.SetCopyName(teamID, "冰冻岐山")
	vm.SetCopyID(teamID, 108)
	vm.SetSelection(teamID, 1, "普通")
	if !vm.Confirm(2, teamID) {
		t.Fatal("队员确认失败")
	}
	h := ShajieLeaderSetting{VM: vm, TM: tm, Cfg: cfg, Data: data}
	h.Handle(w.ByUID(1), leaderSettingFrame(t, cfg, "神话", "随机"))

	if got := vm.CopyName(teamID); got != "冰冻岐山" {
		t.Fatalf("999 后 CopyName=%q want 冰冻岐山（不能被覆盖成空）", got)
	}
	if got := vm.CopyID(teamID); got != 108 {
		t.Fatalf("999 后 CopyID=%d want 108", got)
	}
	name, step, diff := vm.Selection(teamID)
	if name != "冰冻岐山" || step != 1 || diff != "神话" {
		t.Fatalf("999 后 Selection=(%q,%d,%q) want (冰冻岐山,1,神话)", name, step, diff)
	}
	if !vm.ConfirmedSnapshot(teamID)[2] {
		t.Fatal("999 后成员 2 的确认状态丢失")
	}

	// 995 必须把神话难度与可用难度列表广播给全队（队员能看到难度）。
	fid := cfg.ByName("rpc_client_shajie_pop_vote_dialog").ID
	got := readShajieReply(t, cfg, w.ByUID(2), fid)
	vi := got[0].(map[string]interface{})
	if vi["shajie_name"] != "冰冻岐山" || vi["difficult"] != "神话" {
		t.Fatalf("995 shajie_name/difficult=%v/%v want 冰冻岐山/神话", vi["shajie_name"], vi["difficult"])
	}
	eds, ok := vi["enable_difficults"].([]interface{})
	if !ok || len(eds) == 0 {
		t.Fatalf("995 enable_difficults=%v want 非空（队员按钮才可用）", vi["enable_difficults"])
	}
	found := false
	for _, raw := range eds {
		if raw == "神话" {
			found = true
		}
	}
	if !found {
		t.Fatalf("995 enable_difficults 缺神话: %v", eds)
	}
}

func TestLeaderSetting_999_FirstVoteFromSelection(t *testing.T) {
	cfg, tm, w, vm, teamID := newVoteFixture(t)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本表: %v", err)
	}
	// 玩家先在查询面板选了副本（661 落 selection），再走 999 首次起票。
	sel := shajiepkg.NewShajieSelectionManager()
	sel.Record(1, shajiepkg.ShajieSelection{Name: "冰冻岐山", Diff: "困难", Step: 2})
	h := ShajieLeaderSetting{VM: vm, TM: tm, Cfg: cfg, Data: data, Sel: sel}
	h.Handle(w.ByUID(1), leaderSettingFrame(t, cfg, "困难", "随机"))

	if got := vm.CopyName(teamID); got != "冰冻岐山" {
		t.Fatalf("首次 999 CopyName=%q want 冰冻岐山", got)
	}
	name, step, diff := vm.Selection(teamID)
	if name != "冰冻岐山" || step != 2 || diff != "困难" {
		t.Fatalf("首次 999 Selection=(%q,%d,%q) want (冰冻岐山,2,困难)", name, step, diff)
	}
}

// TestLeaderSetting_999_ThenEnterCopy 把真机失败链路完整走一遍：
// 菜单起票 → 999 改神话 → 全员确认 → 998 收票 → 进本编排成功。
func TestLeaderSetting_999_ThenEnterCopy(t *testing.T) {
	f := newFlowFixture(t)
	data := f.flow.Data
	if !f.vm.StartVote(f.teamID, f.tm.ByUID(1)) {
		t.Fatal("起票失败")
	}
	f.vm.SetCopyName(f.teamID, "冰冻岐山")
	f.vm.SetCopyID(f.teamID, 108)
	f.vm.SetSelection(f.teamID, 1, "普通")
	// 队长在投票窗把难度改成神话（999）
	h := ShajieLeaderSetting{VM: f.vm, TM: f.tm, Cfg: f.cfg, Data: data}
	h.Handle(f.w.ByUID(1), leaderSettingFrame(t, f.cfg, "神话", "随机"))
	for _, uid := range []uint32{1, 2, 3} {
		if !f.vm.Confirm(uid, f.teamID) {
			t.Fatalf("uid=%d 确认失败", uid)
		}
	}
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("神话难度全员确认后 998 进本仍失败")
	}
	// 进本不自动开战；点击冰冻岐山当前关 BOSS「费仲尤浑」才开打。
	// 冰冻岐山是 strict_order 副本，先把链推到第一关 BOSS 节点（等价于点完姜子牙/少年士兵）。
	f.gotoBossNode(t, "费仲尤浑")
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("点击当前关 BOSS 应开战")
	}
	r, ok := f.runs.Get(1)
	if !ok || r.Difficulty != "神话" {
		t.Fatalf("开战后统计难度=%v ok=%v want 神话", r, ok)
	}
}
