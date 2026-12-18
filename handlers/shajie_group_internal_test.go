package handlers

import (
	"fmt"
	"strings"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// shajie_group_internal_test.go —— 乙阶段 E2（copy/group 646-659）wire 级守卫。
//
// S2C（646-650）用真帧 ParseFPacket + UnpackCall 断言字段；
// C2S（655-659）用 proto.PackCall 造客户端真帧 → ParseFPacket → UnpackCall
// 解出 args 再喂给 handler，断言 TeamManager 状态变更与触发的 S2C 广播。
// 复用 shajie_internal_test.go 的 readShajieReply 与 team_broadcast_internal_test.go
// 的 waitOneFrame（同包）。

// newGroupFixture 组一支 3 人杀劫团（uid 1/2/3，队长 1），每人有可收帧的 actor，
// 并登记进 World（World.ByUID 是广播出口，见 broadcastTeamInfo）。
func newGroupFixture(t *testing.T) (*proto.RpcConfig, *fs2server.TeamManager, *fs2server.World, uint32) {
	t.Helper()
	cfg := loadSummonCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	for _, uid := range []uint32{1, 2, 3} {
		a := &fs2server.PlayerActor{
			UID: uid,
			State: &fs2server.PlayerState{
				UID: uid, Name: fmt.Sprintf("p%d", uid), School: int32(uid), SceneState: fs2server.
					// 杀劫进本准入（等级）：测试号统一给满级；境界按副本要求在各用例里单独设。
					SceneState{SceneID: 1001}, Level: 150, JIngjie: 5,
			},
			In:  make(chan fs2server.Msg, 8),
			Out: make(chan []byte, 64), // 副本结算一次可推 15+ 帧 365，8 会丢包
		}
		w.Register(a)
	}
	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) || !tm.HandleJoin(3, 1) {
		t.Fatal("组杀劫团失败")
	}
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("队长不在队")
	}
	return cfg, tm, w, team.ID
}

// decodeCall 造客户端上行真帧 → 解出 handler 接收的 args（模拟 server.go 主循环）。
func decodeCall(t *testing.T, cfg *proto.RpcConfig, fid int, values []interface{}) []interface{} {
	t.Helper()
	pak, err := proto.PackCall(cfg, fid, values)
	if err != nil {
		t.Fatalf("PackCall(fid=%d): %v", fid, err)
	}
	parsed, err := proto.ParseFPacket(pak.Bytes())
	if err != nil {
		t.Fatalf("ParseFPacket(fid=%d): %v", fid, err)
	}
	args, err := proto.UnpackCall(cfg, fid, parsed)
	if err != nil {
		t.Fatalf("UnpackCall(fid=%d): %v", fid, err)
	}
	return args
}

// TestSendGroupInfo_648：648 wire 1 值 = msg_group_info_t（class110），
// group_leader/members 取自 TeamManager 权威状态，copy_name 无权威源回空串。
func TestSendGroupInfo_648(t *testing.T) {
	cfg, tm, w, teamID := newGroupFixture(t)
	a := w.ByUID(1)
	if err := sendGroupInfo(a, cfg, tm, teamID); err != nil {
		t.Fatalf("sendGroupInfo: %v", err)
	}
	fid := cfg.ByName(fnClientGroupUpdateInfo).ID
	got := readShajieReply(t, cfg, a, fid)
	if len(got) != 1 {
		t.Fatalf("648 有效参数=%d want 1", len(got))
	}
	group, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("648 group 类型 %T want map", got[0])
	}
	if group["group_leader"] != int32(1) {
		t.Fatalf("group_leader=%v want int32(1)", group["group_leader"])
	}
	if group["copy_name"] != "" {
		t.Fatalf("copy_name=%v want 空串（无权威源）", group["copy_name"])
	}
	members, ok := group["members"].([]interface{})
	if !ok || len(members) != 3 {
		t.Fatalf("members=%v want 3 项", group["members"])
	}
	uids := tm.MemberUIDs(1)
	for i, raw := range members {
		m, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("members[%d] 类型 %T", i, raw)
		}
		if m["uid"] != int32(uids[i]) {
			t.Fatalf("members[%d].uid=%v want %d（pos 序同源）", i, m["uid"], uids[i])
		}
		for _, k := range []string{"uid", "state", "detail_version"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("members[%d] 缺字段 %q", i, k)
			}
		}
	}
}

// TestSendGroupInviteInfo_646：646 wire 1 值 = group_invite_info_t（class117），
// leader/members(uid/name/school) 来自权威状态，其余无权威源回 0/空串。
// TestSendGroupInfoEmpty_648：离队者空 648（E5 据此清 iInShajie）。
// wire 1 值 = msg_group_info_t；group_leader=0、members 空数组、copy_name 空串。
func TestSendGroupInfoEmpty_648(t *testing.T) {
	cfg, _, w, _ := newGroupFixture(t)
	a := w.ByUID(1)
	if err := SendGroupInfoEmpty(a, cfg); err != nil {
		t.Fatalf("SendGroupInfoEmpty: %v", err)
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if len(got) != 1 {
		t.Fatalf("空 648 有效参数=%d want 1", len(got))
	}
	group, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("空 648 group 类型 %T want map", got[0])
	}
	if group["group_leader"] != int32(0) {
		t.Fatalf("空 648 group_leader=%v want 0", group["group_leader"])
	}
	if group["copy_name"] != "" {
		t.Fatalf("空 648 copy_name=%v want 空串", group["copy_name"])
	}
	members, ok := group["members"].([]interface{})
	if !ok {
		t.Fatalf("空 648 members 类型 %T want []interface{}", group["members"])
	}
	if len(members) != 0 {
		t.Fatalf("空 648 members=%v want 空数组", members)
	}
}

func TestSendGroupInviteInfo_646(t *testing.T) {
	cfg, tm, w, teamID := newGroupFixture(t)
	invitee := w.ByUID(2) // 被邀请人
	if err := sendGroupInviteInfo(invitee, cfg, tm, teamID); err != nil {
		t.Fatalf("sendGroupInviteInfo: %v", err)
	}
	fid := cfg.ByName(fnClientGroupInviteInfo).ID
	got := readShajieReply(t, cfg, invitee, fid)
	if len(got) != 1 {
		t.Fatalf("646 有效参数=%d want 1", len(got))
	}
	info, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("646 invite_info 类型 %T", got[0])
	}
	if info["leader"] != int32(1) {
		t.Fatalf("leader=%v want int32(1)", info["leader"])
	}
	for _, k := range []string{"copy_name", "difficult", "reward_method", "process", "CopyId"} {
		if info[k] != "" {
			t.Fatalf("%s=%v want 空串（无权威源）", k, info[k])
		}
	}
	for _, k := range []string{"jingli", "can_use_haitang"} {
		if info[k] != int32(0) {
			t.Fatalf("%s=%v want int32(0)（无权威源）", k, info[k])
		}
	}
	members, ok := info["members"].([]interface{})
	if !ok || len(members) != 3 {
		t.Fatalf("members=%v want 3 项", info["members"])
	}
	first := members[0].(map[string]interface{})
	if first["uid"] != int32(1) || first["name"] != "p1" || first["school"] != fs2server.SCHOOL_NAMES[1] {
		t.Fatalf("members[0]=%v want uid=1 name=p1 school=%q", first, fs2server.SCHOOL_NAMES[1])
	}
}

// TestSendGroupMiscS2C：647/649/650 无副本上下文时降级 0/空串，wire 值数=arg_count-1。
func TestSendGroupMiscS2C(t *testing.T) {
	cfg, _, w, _ := newGroupFixture(t)
	a := w.ByUID(1)

	if err := sendGroupUpdateEnergy(a, cfg); err != nil {
		t.Fatalf("sendGroupUpdateEnergy: %v", err)
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateEnergy).ID)
	if len(got) != 2 || got[0] != int32(0) || got[1] != int32(0) {
		t.Fatalf("647=%v want [0 0]（无副本上下文降级）", got)
	}

	if err := sendGroupUpdateTaskDesc(a, cfg); err != nil {
		t.Fatalf("sendGroupUpdateTaskDesc: %v", err)
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateTaskDesc).ID)
	if len(got) != 2 || got[0] != "" || got[1] != int32(0) {
		t.Fatalf("649=%v want [\"\" 0]（无 step 上下文降级）", got)
	}

	if err := sendGroupUpdateTime(a, cfg); err != nil {
		t.Fatalf("sendGroupUpdateTime: %v", err)
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateTime).ID)
	if len(got) != 1 || got[0] != int32(0) {
		t.Fatalf("650=%v want [0]（无副本上下文降级）", got)
	}
}

// TestSendGroupMiscS2C_WithData：有副本权威数据时 647/650 从 shajie_data.json 取真值。
// 冰冻岐山：condition.energy=30、time=240、process[0].boss=费仲尤浑。
// 649 的 desc 需 step 上下文（E4 selection 域），本批即使有副本也无 step → 空串。
func TestSendGroupMiscS2C_WithData(t *testing.T) {
	cfg, _, w, _ := newGroupFixture(t)
	a := w.ByUID(1)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	const copyName = "冰冻岐山"
	copyCfg := data.CopyByName(copyName)
	if copyCfg == nil {
		t.Fatalf("权威表缺 %q", copyName)
	}

	if err := SendGroupUpdateEnergyWithData(a, cfg, data, copyName); err != nil {
		t.Fatalf("SendGroupUpdateEnergyWithData: %v", err)
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateEnergy).ID)
	if len(got) != 2 || got[0] != copyCfg.Condition.Energy || got[1] != copyCfg.Condition.Energy {
		t.Fatalf("647=%v want [%d %d]（total=condition.energy, remain=total）", got,
			copyCfg.Condition.Energy, copyCfg.Condition.Energy)
	}

	if err := SendGroupUpdateTimeWithData(a, cfg, data, copyName); err != nil {
		t.Fatalf("SendGroupUpdateTimeWithData: %v", err)
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateTime).ID)
	if len(got) != 1 || got[0] != copyCfg.Time {
		t.Fatalf("650=%v want [%d]（copy.time）", got, copyCfg.Time)
	}

	// 有副本+step=1 → desc 取 process[0].boss
	if err := SendGroupUpdateTaskDescWithData(a, cfg, data, copyName, 1); err != nil {
		t.Fatalf("SendGroupUpdateTaskDescWithData: %v", err)
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateTaskDesc).ID)
	if len(got) != 2 || got[0] != copyCfg.Process[0].Boss || got[1] != int32(0) {
		t.Fatalf("649=%v want [%q 0]", got, copyCfg.Process[0].Boss)
	}

	// 无 step（0）→ 不猜关卡，降级空串
	if err := SendGroupUpdateTaskDescWithData(a, cfg, data, copyName, 0); err != nil {
		t.Fatalf("SendGroupUpdateTaskDescWithData(step=0): %v", err)
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateTaskDesc).ID)
	if len(got) != 2 || got[0] != "" || got[1] != int32(0) {
		t.Fatalf("649(step=0)=%v want [\"\" 0]（不猜关卡）", got)
	}
}

// TestGroupInviteResponse_655：被邀请人同意(agree=1) → HandleJoin 入队 → 全队刷 648。
func TestGroupInviteResponse_655(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a4 := &fs2server.PlayerActor{
		UID: 4, State: &fs2server.PlayerState{UID: 4, Name: "p4", School: 4, SceneState: fs2server.SceneState{SceneID: 1001}},
		In: make(chan fs2server.Msg, 8), Out: make(chan []byte, 8),
	}
	w.Register(a4)
	fid := cfg.ByName(fnServerGroupInviteResponse).ID
	h := GroupInviteResponse{TM: tm, Cfg: cfg}
	// copy_id(string), leader_id(int32), agree(int32)=1, is_check(int32)
	args := decodeCall(t, cfg, fid, []interface{}{"副本A", int32(1), int32(1), int32(0)})
	h.Handle(a4, args)
	if tm.ByUID(4) == nil {
		t.Fatal("agree=1 后 uid4 应入队")
	}
	if !tm.IsLeader(1) {
		t.Fatal("队长不应变化")
	}
	// 入队成功 → 全队（含新成员）各收一帧 648
	refresh := cfg.ByName(fnClientGroupUpdateInfo).ID
	for _, uid := range []uint32{1, 2, 3, 4} {
		got := readShajieReply(t, cfg, w.ByUID(uid), refresh)
		if len(got) != 1 {
			t.Fatalf("uid=%d 648 参数=%d want 1", uid, len(got))
		}
	}
}

// TestGroupKickLeaveSetLeader：657/658/659 桥接 HandleKick/HandleLeave/TransferLeader。
func TestGroupKickLeaveSetLeader(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	leader := w.ByUID(1)

	// 659 set_leader：队长 1 → 目标 2
	fidSet := cfg.ByName(fnServerGroupSetLeader).ID
	hSet := GroupSetLeader{TM: tm, Cfg: cfg}
	hSet.Handle(leader, decodeCall(t, cfg, fidSet, []interface{}{int32(2)}))
	if !tm.IsLeader(2) || tm.IsLeader(1) {
		t.Fatalf("659 后 IsLeader(2)=%v IsLeader(1)=%v", tm.IsLeader(2), tm.IsLeader(1))
	}
	// 新队长 2 踢 3
	drainFrames(w.ByUID(2), cfg.ByName(fnClientGroupUpdateInfo).ID)
	hKick := GroupKickMember{TM: tm, Cfg: cfg}
	hKick.Handle(w.ByUID(2), decodeCall(t, cfg, cfg.ByName(fnServerGroupKickMember).ID, []interface{}{int32(3)}))
	if tm.ByUID(3) != nil {
		t.Fatal("657 后 uid3 应被踢出")
	}
	// 658 leave：uid2 自己退队（wire 0 值）
	refreshFid := cfg.ByName(fnClientGroupUpdateInfo).ID
	drainFrames(w.ByUID(1), refreshFid)
	drainFrames(w.ByUID(2), refreshFid) // 清掉 659/657 累积帧，只留 658 新发
	hLeave := GroupLeave{TM: tm, Cfg: cfg}
	hLeave.Handle(w.ByUID(2), decodeCall(t, cfg, cfg.ByName(fnServerGroupLeave).ID, []interface{}{}))
	if tm.ByUID(2) != nil {
		t.Fatal("658 后 uid2 应离队")
	}
	// 离队者本人收到 members 为空的 648（客户端据此清 iInShajie）
	got := readShajieReply(t, cfg, w.ByUID(2), refreshFid)
	if len(got) != 1 {
		t.Fatalf("658 离队者 648 参数=%d want 1", len(got))
	}
	group, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("658 离队者 648 类型 %T want map", got[0])
	}
	if members, ok := group["members"].([]interface{}); !ok || len(members) != 0 {
		t.Fatalf("658 离队者 members=%v want 空数组", group["members"])
	}
}

// drainFrames 清掉 actor.Out 中已 accumulation 的指定 fid 帧（避免干扰后续断言）。
func drainFrames(a *fs2server.PlayerActor, fid int) {
	if a == nil {
		return
	}
	for {
		select {
		case <-a.Out:
		default:
			return
		}
	}
}

// TestGroupInviteRequest_656：队长邀请 uid4 → 给被邀请人发 646 邀请面板，并写入 Pending。
func TestGroupInviteRequest_656(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a4 := &fs2server.PlayerActor{
		UID: 4, State: &fs2server.PlayerState{UID: 4, Name: "p4", School: 4, SceneState: fs2server.SceneState{SceneID: 1001}},
		In: make(chan fs2server.Msg, 8), Out: make(chan []byte, 8),
	}
	w.Register(a4)
	h := GroupInviteRequest{TM: tm, Cfg: cfg}
	h.Handle(w.ByUID(1), decodeCall(t, cfg, cfg.ByName(fnServerGroupInviteRequest).ID, []interface{}{int32(4)}))
	got := readShajieReply(t, cfg, a4, cfg.ByName(fnClientGroupInviteInfo).ID)
	if len(got) != 1 {
		t.Fatalf("被邀请人应收到 646 邀请面板，实得参数=%d", len(got))
	}
	found := false
	for _, uid := range tm.PendingList(1) {
		if uid == 4 {
			found = true
		}
	}
	if !found {
		t.Fatal("656 应把 uid4 写入队长 Pending（待响应）")
	}
}

// TestRegisterShajieGroupHandlers：5 条 C2S 按 rpc.cfg 函数名注册到 655-659；
// 不覆盖已有的 352/353（语义等价但不同 fid）。
func TestRegisterShajieGroupHandlers(t *testing.T) {
	cfg, tm, _, _ := newGroupFixture(t)
	dispatch := map[int]Handler{}
	RegisterShajieGroupHandlers(dispatch, cfg, tm)
	for _, name := range []string{
		fnServerGroupInviteResponse, fnServerGroupInviteRequest,
		fnServerGroupKickMember, fnServerGroupLeave, fnServerGroupSetLeader,
	} {
		fi := cfg.ByName(name)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", name)
		}
		if dispatch[fi.ID] == nil {
			t.Fatalf("dispatch 缺 %s (fid=%d)", name, fi.ID)
		}
	}
	// 352/353 未被 E2 覆盖：E2 只注册 655-659。
	if _, ok := dispatch[352]; ok {
		t.Fatal("E2 不应覆盖 352 rpc_server_kick_member")
	}
	if _, ok := dispatch[353]; ok {
		t.Fatal("E2 不应覆盖 353 rpc_server_leave_team")
	}
}

// ---- 副本内 658 = 暂离（SHJ-EXIT-001） ----

// readTeamTip 取一帧 rpc_client_chat 弹窗正文（sendTeamTip 的防呆提示）。
func readTeamTip(t *testing.T, cfg *proto.RpcConfig, a *fs2server.PlayerActor) string {
	t.Helper()
	fi := cfg.ByName("rpc_client_chat")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_client_chat")
	}
	got := readShajieReply(t, cfg, a, fi.ID)
	if len(got) != 1 {
		t.Fatalf("rpc_client_chat 参数=%d want 1", len(got))
	}
	m, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("rpc_client_chat 参数类型 %T want map", got[0])
	}
	if m["poptype"] != int32(1) {
		t.Fatalf("弹窗提示 poptype=%v want 1", m["poptype"])
	}
	msg, _ := m["message"].(string)
	return msg
}

// inCopyActor 给 uid2 挂上副本身份（PlayerState 是 658 判断是否副本内的权威字段）。
func inCopyActor(t *testing.T, w *fs2server.World) *fs2server.PlayerActor {
	t.Helper()
	a := w.ByUID(2)
	if a == nil || a.State == nil {
		t.Fatal("fixture 缺 uid2")
	}
	a.State.ShajieCopyName = "冰冻岐山"
	a.State.ShajieStep = 2
	a.State.ShajieDifficulty = "困难"
	return a
}

// TestGroupLeaveInCopy_TempLeaveAndGuard：副本内 658 不删队伍/不清进度，
// 成员状态置 -1 并刷新带副本名的 648；已暂离时再点一次才真退出（清进度 + 退队）。
func TestGroupLeaveInCopy_TempLeaveAndGuard(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	realHits, tempHits := 0, 0
	h := GroupLeave{
		TM: tm, Cfg: cfg,
		OnLeave:     func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		OnTempLeave: func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	}
	fid := cfg.ByName(fnServerGroupLeave).ID
	h.Handle(a, decodeCall(t, cfg, fid, []interface{}{}))

	// 队伍关系与副本进度都保留。
	if tm.ByUID(2) == nil {
		t.Fatal("副本内 658 后 uid2 应仍在队伍（ByUID 非 nil）")
	}
	if state, ok := tm.MemberStateOf(2); !ok || state != fs2server.TeamMemberTempLeave {
		t.Fatalf("副本内 658 后成员状态=%d ok=%v want -1", state, ok)
	}
	if a.State.ShajieCopyName != "冰冻岐山" || a.State.ShajieStep != 2 || a.State.ShajieDifficulty != "困难" {
		t.Fatalf("副本内 658 清掉了进度: %+v", a.State)
	}
	if realHits != 0 || tempHits != 1 {
		t.Fatalf("hook 命中 real=%d temp=%d want 0/1", realHits, tempHits)
	}
	// 暂离者本人仍收到非空 648（iInShajie 不清 0），且自己的状态是 -1。
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if len(got) != 1 {
		t.Fatalf("暂离者 648 参数=%d want 1", len(got))
	}
	gi := got[0].(map[string]interface{})
	if gi["copy_name"] != "冰冻岐山" {
		t.Fatalf("暂离者 648 copy_name=%v want 冰冻岐山", gi["copy_name"])
	}
	members := gi["members"].([]interface{})
	if len(members) != 3 {
		t.Fatalf("暂离者 648 members=%d want 3（不能发空 648）", len(members))
	}
	found := false
	for _, raw := range members {
		m := raw.(map[string]interface{})
		if m["uid"] == int32(2) {
			found = true
			if m["state"] != int32(fs2server.TeamMemberTempLeave) {
				t.Fatalf("暂离者 648 state=%v want -1", m["state"])
			}
		}
	}
	if !found {
		t.Fatal("暂离者 648 members 里没有 uid2")
	}
	// 队友也收到状态更新（648 仍按全队刷）。
	got = readShajieReply(t, cfg, w.ByUID(1), cfg.ByName(fnClientGroupUpdateInfo).ID)
	if len(got) != 1 || len(got[0].(map[string]interface{})["members"].([]interface{})) != 3 {
		t.Fatalf("队友 648=%v want 3 成员", got)
	}

	// 二次 658：已暂离 → 真退出（清进度 + 退队 + 空 648），temp hook 不再命中。
	drainFrames(a, fid)
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	h.Handle(a, decodeCall(t, cfg, fid, []interface{}{}))
	if realHits != 1 || tempHits != 1 {
		t.Fatalf("二次 658 应只触发真退本 hook: real=%d temp=%d want 1/1", realHits, tempHits)
	}
	if tm.ByUID(2) != nil {
		t.Fatal("二次 658（暂离中）应真退出队伍")
	}
	got = readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if len(got) != 1 {
		t.Fatalf("真退出后本人 648 参数=%d want 1", len(got))
	}
	if members := got[0].(map[string]interface{})["members"].([]interface{}); len(members) != 0 {
		t.Fatalf("真退出后本人应收到空 648，实得 %v", members)
	}
}

// TestGroupLeaveInCopy_SecondClickIsRealLeave：只有「先暂离、再点一次」才真退出，
// 单击永远只是暂离（用户口径：在副本内必须处于暂离状态才能退出副本）。
func TestGroupLeaveInCopy_SecondClickIsRealLeave(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	realHits, tempHits := 0, 0
	h := GroupLeave{
		TM: tm, Cfg: cfg,
		OnLeave:     func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		OnTempLeave: func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	}
	fid := cfg.ByName(fnServerGroupLeave).ID
	// 第一次：暂离，队伍与进度都保留。
	h.Handle(a, decodeCall(t, cfg, fid, []interface{}{}))
	if tm.ByUID(2) == nil || tempHits != 1 || realHits != 0 {
		t.Fatalf("首次 658 应只暂离: inTeam=%v temp=%d real=%d", tm.ByUID(2) != nil, tempHits, realHits)
	}
	if a.State.ShajieCopyName != "冰冻岐山" || a.State.ShajieStep != 2 {
		t.Fatalf("暂离不应清进度: %+v", a.State)
	}
	// 第二次：真退出。
	h.Handle(a, decodeCall(t, cfg, fid, []interface{}{}))
	if tm.ByUID(2) != nil || realHits != 1 || tempHits != 1 {
		t.Fatalf("二次 658 应真退出: inTeam=%v temp=%d real=%d", tm.ByUID(2) != nil, tempHits, realHits)
	}
}

// TestGroupLeaveLeaderTempLeave_TransfersTo2P：队长在副本内点 658 暂离时，
// 队长位必须交给第一个在线且未暂离的成员（2P），否则没人能起票/收票。
func TestGroupLeaveLeaderTempLeave_TransfersTo2P(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	leader := w.ByUID(1)
	leader.State.ShajieCopyName = "冰冻岐山"
	leader.State.ShajieStep = 1
	leader.State.ShajieDifficulty = "困难"
	// uid2 也暂离：2P 必须跳过它，落到 uid3。
	if !tm.SetTempLeave(2, true) {
		t.Fatal("预置 uid2 暂离失败")
	}
	h := GroupLeave{TM: tm, Cfg: cfg}
	h.Handle(leader, decodeCall(t, cfg, cfg.ByName(fnServerGroupLeave).ID, []interface{}{}))

	if state, ok := tm.MemberStateOf(1); !ok || state != fs2server.TeamMemberTempLeave {
		t.Fatalf("队长应转为暂离: state=%d ok=%v", state, ok)
	}
	if got := tm.LeaderOf(1); got != 3 {
		t.Fatalf("队长位应交给第一个在线且未暂离的成员 uid3，实得 %d", got)
	}
	if tm.ByUID(1) == nil {
		t.Fatal("队长暂离不应退队")
	}
	// 648 的 group_leader 必须同步刷新，客户端杀劫团面板才显示新队长。
	got := readShajieReply(t, cfg, leader, cfg.ByName(fnClientGroupUpdateInfo).ID)
	gi := got[0].(map[string]interface{})
	if gi["group_leader"] != int32(3) {
		t.Fatalf("648 group_leader=%v want 3", gi["group_leader"])
	}
}

// TestShajieLeaveFromMenu_TempLeaveKeepsProgress：副本执事 / 副本出口的 331 菜单
// 与 658 同语义——在副本里点「离开副本」是暂离（保留队伍 + 进度），不是清进度真退。
func TestShajieLeaveFromMenu_TempLeaveKeepsProgress(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	realHits, tempHits := 0, 0
	ShajieLeaveFromMenu(cfg, tm, a,
		func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	)
	if realHits != 0 || tempHits != 1 {
		t.Fatalf("菜单离开应走暂离 hook: real=%d temp=%d want 0/1", realHits, tempHits)
	}
	if tm.ByUID(2) == nil {
		t.Fatal("菜单暂离不应退队（否则点杨戬会提示需要组队）")
	}
	if state, ok := tm.MemberStateOf(2); !ok || state != fs2server.TeamMemberTempLeave {
		t.Fatalf("菜单暂离后成员状态=%d ok=%v want -1", state, ok)
	}
	if a.State.ShajieCopyName != "冰冻岐山" || a.State.ShajieStep != 2 {
		t.Fatalf("菜单暂离不应清进度: %+v", a.State)
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	gi := got[0].(map[string]interface{})
	if len(gi["members"].([]interface{})) != 3 {
		t.Fatalf("菜单暂离后 648 必须带全队（iInShajie 不能清 0）: %v", gi)
	}
	// 已暂离再点菜单 → 真退出。
	ShajieLeaveFromMenu(cfg, tm, a,
		func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	)
	if realHits != 1 || tempHits != 1 || tm.ByUID(2) != nil {
		t.Fatalf("暂离中再点菜单应真退出: real=%d temp=%d inTeam=%v",
			realHits, tempHits, tm.ByUID(2) != nil)
	}
}

// TestShajieLeaveFromMenu_NoTeamKeepsExitFallback：无队伍时临时执事仍要能退出
// （它本来就是给脏状态兜底的出口），走清进度 hook + 空 648。
func TestShajieLeaveFromMenu_NoTeamKeepsExitFallback(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a9 := &fs2server.PlayerActor{
		UID: 9, State: &fs2server.PlayerState{
			UID: 9, Name: "p9", ShajieState: fs2server.ShajieState{ShajieCopyName: "冰冻岐山", ShajieStep: 1, ShajieDifficulty: "困难"},
		},
		In: make(chan fs2server.Msg, 4), Out: make(chan []byte, 8),
	}
	w.Register(a9)
	realHits, tempHits := 0, 0
	ShajieLeaveFromMenu(cfg, tm, a9,
		func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	)
	if realHits != 1 || tempHits != 0 {
		t.Fatalf("无队伍应走真退出 hook: real=%d temp=%d want 1/0", realHits, tempHits)
	}
	got := readShajieReply(t, cfg, a9, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if len(got[0].(map[string]interface{})["members"].([]interface{})) != 0 {
		t.Fatalf("无队伍退出应收到空 648: %v", got)
	}
}

// TestGroupLeaveOutsideCopy_RealLeaveUnchanged：非副本 658 仍是真退队 + 空 648。
func TestGroupLeaveOutsideCopy_RealLeaveUnchanged(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := w.ByUID(2)
	if a.State.ShajieCopyName != "" {
		t.Fatal("fixture 默认不应有副本身份")
	}
	realHits, tempHits := 0, 0
	h := GroupLeave{
		TM: tm, Cfg: cfg,
		OnLeave:     func(*fs2server.PlayerActor, *fs2server.Team) { realHits++ },
		OnTempLeave: func(*fs2server.PlayerActor, *fs2server.Team) { tempHits++ },
	}
	h.Handle(a, decodeCall(t, cfg, cfg.ByName(fnServerGroupLeave).ID, []interface{}{}))
	if tm.ByUID(2) != nil {
		t.Fatal("非副本 658 后 uid2 应已离队")
	}
	if realHits != 1 || tempHits != 0 {
		t.Fatalf("非副本 hook 命中 real=%d temp=%d want 1/0", realHits, tempHits)
	}
	got := readShajieReply(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	gi := got[0].(map[string]interface{})
	if len(gi["members"].([]interface{})) != 0 {
		t.Fatalf("真退队者应收到空 648，实得 %v", gi)
	}
}

// TestGroupLeaveNoTeam_ShowsTip：未组队时点退本给明确提示，不静默。
func TestGroupLeaveNoTeam_ShowsTip(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	// uid9 不在任何队伍，但客户端仍可能显示退本按钮（暂离/脏状态）。
	a9 := &fs2server.PlayerActor{
		UID: 9, State: &fs2server.PlayerState{
			UID: 9, Name: "p9", ShajieState: fs2server.ShajieState{ShajieCopyName: "冰冻岐山", ShajieStep: 1, ShajieDifficulty: "困难"},
		},
		In: make(chan fs2server.Msg, 4), Out: make(chan []byte, 8),
	}
	w.Register(a9)
	h := GroupLeave{TM: tm, Cfg: cfg}
	h.Handle(a9, decodeCall(t, cfg, cfg.ByName(fnServerGroupLeave).ID, []interface{}{}))
	if msg := readTeamTip(t, cfg, a9); !strings.Contains(msg, "未组队") {
		t.Fatalf("未组队提示=%q want 含“未组队”", msg)
	}
}

// TestTeamLeaveUnchangedInCopy：353（普通队伍面板真退队）不受 658 暂离分支影响。
func TestTeamLeaveUnchangedInCopy(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	TeamLeave{TM: tm, Cfg: cfg}.Handle(a, nil)
	if tm.ByUID(2) != nil {
		t.Fatal("副本内 353 仍应真退队")
	}
}

// 非队长在副本内放弃杀劫：先退本 hook，再离队；离队者收到空 648，剩余成员收到刷新。
func TestShajieAbandonLeave_LeavesTeamAndRefreshesRest(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w) // uid 2（非队长）
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	called := 0
	ok := ShajieAbandonLeave(cfg, tm, a, func(x *fs2server.PlayerActor, team *fs2server.Team) bool {
		called++
		if x != a || team == nil || team.ID == 0 {
			t.Fatalf("exitCopy 入参不对: actor=%v team=%v", x, team)
		}
		return true
	})
	if !ok || called != 1 {
		t.Fatalf("ShajieAbandonLeave=%v called=%d want true/1", ok, called)
	}
	if tm.ByUID(2) != nil {
		t.Fatal("放弃杀劫后应已离队")
	}
	got := readShajieReplySkipping(t, cfg, a, cfg.ByName(fnClientGroupUpdateInfo).ID, 291, 334)
	if members, ok := got[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 0 {
		t.Fatalf("离队者应收到空 648: %v", got[0])
	}
	// 剩余队员（uid1 队长）收到刷新后的 648，成员只剩 2 人。
	rest := readShajieReplySkipping(t, cfg, w.ByUID(1), cfg.ByName(fnClientGroupUpdateInfo).ID, 291, 334, 290)
	if members, ok := rest[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 2 {
		t.Fatalf("剩余队员 648 应为 2 人: %v", rest[0])
	}
}

// 队长在副本内放弃杀劫：队长自动移交且自己也离队。
func TestShajieAbandonLeave_LeaderTransfers(t *testing.T) {
	cfg, tm, w, teamID := newGroupFixture(t)
	a := w.ByUID(1)
	a.State.ShajieCopyName = "冰冻岐山"
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return true })
	if !ok || tm.ByUID(1) != nil {
		t.Fatalf("队长放弃应成功且离队: ok=%v inTeam=%v", ok, tm.ByUID(1))
	}
	// LeaderOf(1) 按 uid 查所在队伍，离队后 uid1 已无队伍必为 0；新队长要从队伍快照看。
	team := tm.TeamByID(teamID)
	if team == nil || team.LeaderUID == 0 || team.LeaderUID == 1 {
		t.Fatalf("队长离队后应有新队长: team=%+v", team)
	}
}

// 无队伍：只走 exitCopy + 空 648，不 panic。
func TestShajieAbandonLeave_NoTeamOnlyEmpty648(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a9 := &fs2server.PlayerActor{
		UID: 9, State: &fs2server.PlayerState{UID: 9, Name: "p9", ShajieState: fs2server.ShajieState{ShajieCopyName: "冰冻岐山"}},
		In: make(chan fs2server.Msg, 4), Out: make(chan []byte, 16),
	}
	w.Register(a9)
	called := 0
	ok := ShajieAbandonLeave(cfg, tm, a9, func(*fs2server.PlayerActor, *fs2server.Team) bool { called++; return true })
	if !ok || called != 1 {
		t.Fatalf("无队伍也应走 exitCopy: ok=%v called=%d", ok, called)
	}
	got := readShajieReply(t, cfg, a9, cfg.ByName(fnClientGroupUpdateInfo).ID)
	if members, ok := got[0].(map[string]interface{})["members"].([]interface{}); !ok || len(members) != 0 {
		t.Fatalf("无队伍放弃应收到空 648: %v", got[0])
	}
}

// exitCopy 拒绝（无权威 ExitPos / 已在退本中）：不离队、不发帧。
func TestShajieAbandonLeave_ExitFailKeepsTeam(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	drainFrames(a, cfg.ByName(fnClientGroupUpdateInfo).ID)
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return false })
	if ok {
		t.Fatal("exitCopy 失败应返回 false")
	}
	if tm.ByUID(2) == nil {
		t.Fatal("退本失败不应离队")
	}
	if len(a.Out) != 0 {
		t.Fatalf("退本失败不应下发任何帧, got %d", len(a.Out))
	}
}

// 已暂离（-1）成员放弃杀劫：同样直接真退 + 离队，不留 -1 残留。
func TestShajieAbandonLeave_TempLeaveMemberLeavesCleanly(t *testing.T) {
	cfg, tm, w, _ := newGroupFixture(t)
	a := inCopyActor(t, w)
	if !tm.SetTempLeave(2, true) {
		t.Fatal("设置暂离失败")
	}
	ok := ShajieAbandonLeave(cfg, tm, a, func(*fs2server.PlayerActor, *fs2server.Team) bool { return true })
	if !ok || tm.ByUID(2) != nil {
		t.Fatalf("暂离成员放弃应直接离队: ok=%v inTeam=%v", ok, tm.ByUID(2))
	}
}
