package test

import (
	"strconv"
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// team_temp_leave_test.go —— S1-15/16/17（364 暂离 / 344 召回 / 356 归队）。
//
// 断言口径：
//   - 364 → 全队（含本人）收 342(leaveid=暂离者) + 339(state=-1)；
//     342 只在暂离方向发（客户端 342 handler 是"解除跟随"表现，归队方向发了会重放）。
//   - 344 → 仅队长、目标本队成员且 templeave、双方不在战斗、目标在线；
//     成功后目标 State=0 + ReenterSceneFor(目标, 队长 scene/x/y) + 全队 339(+341)。
//   - 356 → 自己 templeave 且不在战斗；不做距离校验、不切场景；State=0 + 339(+341)。
//
// 战斗/切场景经 TeamBattleHooks 注入（S1-18/19）：nil 回调=能力不可用；
// 本文件用可记录的桩回调断言"钩子被以正确参数调用"。

// tlSetup 建一个 2 人队（1 队长 + 2 队员）并返回 dispatch 与钩子记录器。
type tlHooks struct {
	inBattle  map[uint32]bool
	reentered []string // "uid,scene,x,y" 记录，供断言
	// deferAfter=true：把 ReenterSceneForAfter 的 after 收起来不执行，让用例能
	// 分开断言「传送已投递、归队还没落地」与「after 跑完、面板已更新」。
	deferAfter   bool
	afterFail    bool // 模拟投递失败（In 满 / actor 已关闭）
	pendingAfter func()
}

func tlSetup(t *testing.T, leaderScene int32, leaderX, leaderY int32) (
	map[int]handlers.Handler, *fs2server.TeamManager, *proto.RpcConfig,
	*fs2server.PlayerActor, *fs2server.PlayerActor, *tlHooks) {
	t.Helper()
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)

	leader := actorOf(1, "leader")
	leader.State.SceneID = leaderScene
	leader.State.PosX = leaderX
	leader.State.PosY = leaderY
	member := actorOf(2, "member")
	member.State.SceneID = leaderScene
	member.State.PosX = leaderX + 3
	member.State.PosY = leaderY + 3
	w.Register(leader)
	w.Register(member)

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}

	h := &tlHooks{inBattle: map[uint32]bool{}}
	hooks := handlers.TeamBattleHooks{
		IsInBattle: func(uid uint32) bool { return h.inBattle[uid] },
		ReenterSceneFor: func(uid uint32, sceneID, x, y int32) bool {
			h.reentered = append(h.reentered, tlPosKey(uid, sceneID, x, y))
			return true
		},
		// 生产注入的是 Server.ReenterSceneForAsync（非阻塞 Send）。这里默认
		// 直接执行 after，保持既有 344/356 用例的"发完即广播"断言口径；
		// 跨场景用例用 deferAfter 把它拦住，验证归队确实推迟到落地之后。
		ReenterSceneForAfter: func(uid uint32, sceneID, x, y int32, after func()) bool {
			h.reentered = append(h.reentered, tlPosKey(uid, sceneID, x, y))
			if h.afterFail {
				return false
			}
			if h.deferAfter {
				h.pendingAfter = after
				return true
			}
			after()
			return true
		},
	}

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, hooks)
	return dispatch, tm, cfg, leader, member, h
}

func tlPosKey(uid uint32, sceneID, x, y int32) string {
	return strconv.FormatUint(uint64(uid), 10) + "," +
		strconv.FormatInt(int64(sceneID), 10) + "," +
		strconv.FormatInt(int64(x), 10) + "," +
		strconv.FormatInt(int64(y), 10)
}

// unpackTeamInfo 解 339 帧，返回 uid→state 映射。
func unpackTeamInfo(t *testing.T, cfg *proto.RpcConfig, frame []byte) map[uint32]int32 {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket(339): %v", err)
	}
	args, err := proto.UnpackCall(cfg, 339, pak)
	if err != nil {
		t.Fatalf("UnpackCall(339): %v", err)
	}
	info, ok := args[0].(map[string]interface{})
	if !ok {
		t.Fatalf("339 帧解出的不是 msg_team_info_t map：%T", args[0])
	}
	members, _ := info["members"].([]interface{})
	states := map[uint32]int32{}
	for _, mi := range members {
		m, ok := mi.(map[string]interface{})
		if !ok {
			continue
		}
		uid, _ := m["uid"].(int32)
		state, _ := m["state"].(int32)
		states[uint32(uid)] = state
	}
	return states
}

func unpackLeaveID(t *testing.T, cfg *proto.RpcConfig, frame []byte, wantFID uint32) int32 {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket(%d): %v", wantFID, err)
	}
	args, err := proto.UnpackCall(cfg, int(wantFID), pak)
	if err != nil {
		t.Fatalf("UnpackCall(%d): %v", wantFID, err)
	}
	m, ok := args[0].(map[string]interface{})
	if !ok {
		t.Fatalf("fid=%d 帧解出的不是 map：%T", wantFID, args[0])
	}
	leaveid, _ := m["leaveid"].(int32)
	return leaveid
}

func mustFrameFID(t *testing.T, a *fs2server.PlayerActor, fid int) []byte {
	t.Helper()
	f, ok := readFrameFID(t, a, fid)
	if !ok {
		t.Fatalf("uid=%d 未收到 fid=%d 帧", a.UID, fid)
	}
	return f
}

// TestTempLeaveBroadcasts342And339 364 暂离：全队（含本人）收 342+339(state=-1)。
func TestTempLeaveBroadcasts342And339(t *testing.T) {
	dispatch, tm, cfg, leader, member, _ := tlSetup(t, 1002, 483, 330)
	tempLeave := cfg.ByName("rpc_server_temp_leave")
	if tempLeave == nil || tempLeave.ID != 364 {
		t.Fatalf("364 缺失: %v", tempLeave)
	}

	dispatch[tempLeave.ID].Handle(member, nil)

	// 队伍状态：成员 state=-1，队长不变
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("team nil")
	}
	if m := team.Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("成员 2 应为 templeave，实得 %+v", m)
	}
	if m := team.Members[1]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("队长 1 不应被暂离，实得 %+v", m)
	}

	// 队员本人：342(leaveid=2) + 339(state=-1)
	f342 := mustFrameFID(t, member, 342)
	if got := unpackLeaveID(t, cfg, f342, 342); got != 2 {
		t.Fatalf("342.leaveid=%d want=2", got)
	}
	states := unpackTeamInfo(t, cfg, mustFrameFID(t, member, 339))
	if states[2] != fs2server.TeamMemberTempLeave || states[1] != fs2server.TeamMemberNormal {
		t.Fatalf("339 状态错: %v", states)
	}

	// 队长：同样收 342 + 339
	if got := unpackLeaveID(t, cfg, mustFrameFID(t, leader, 342), 342); got != 2 {
		t.Fatalf("队长侧 342.leaveid=%d want=2", got)
	}
	states = unpackTeamInfo(t, cfg, mustFrameFID(t, leader, 339))
	if states[2] != fs2server.TeamMemberTempLeave {
		t.Fatalf("队长侧 339 状态错: %v", states)
	}
}

// TestCallBackMemberFlow 队长召回：State=0、按队长位置切场景、全队 339 刷新。
func TestCallBackMemberFlow(t *testing.T) {
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	callBack := cfg.ByName("rpc_server_call_back_member")
	if callBack == nil || callBack.ID != 344 {
		t.Fatalf("344 缺失: %v", callBack)
	}

	dispatch[callBack.ID].Handle(leader, []interface{}{int32(2)})

	// State 归位
	team := tm.ByUID(1)
	if m := team.Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("召回后成员 2 应为 normal，实得 %+v", m)
	}
	// 切场景以队长位置发起
	if len(h.reentered) != 1 || h.reentered[0] != tlPosKey(2, 1002, 483, 330) {
		t.Fatalf("ReenterSceneFor 应以(2,1002,483,330)调用一次，实得 %v", h.reentered)
	}
	// 全队 339 刷新 state=0
	states := unpackTeamInfo(t, cfg, mustFrameFID(t, leader, 339))
	if states[2] != fs2server.TeamMemberNormal {
		t.Fatalf("召回后队长侧 339 状态错: %v", states)
	}
	states = unpackTeamInfo(t, cfg, mustFrameFID(t, member, 339))
	if states[2] != fs2server.TeamMemberNormal {
		t.Fatalf("召回后成员侧 339 状态错: %v", states)
	}
}

// TestCallBackMemberRejections 344 的四类拒绝：非队长 / 非 templeave / 不在队 / 战斗中。
func TestCallBackMemberRejections(t *testing.T) {
	// 非队长发 344：目标（自己）保持 templeave，且队长收不到任何广播
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	callBack := cfg.ByName("rpc_server_call_back_member")

	dispatch[callBack.ID].Handle(member, []interface{}{int32(2)})
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("非队长召回不应生效: %+v", m)
	}
	if len(h.reentered) != 0 {
		t.Fatalf("非队长召回不应切场景: %v", h.reentered)
	}
	if f, ok := readFrame(t, leader); ok {
		t.Fatalf("非队长召回不应有广播，队长却收到 pid=%d", framePID(t, f))
	}

	// 目标非 templeave（重新建队后成员保持 normal）：队长召回被拒
	dispatch2, tm2, _, leader2, _, h2 := tlSetup(t, 1002, 483, 330)
	dispatch2[callBack.ID].Handle(leader2, []interface{}{int32(2)})
	if m := tm2.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("非 templeave 目标不应被改状态: %+v", m)
	}
	if len(h2.reentered) != 0 {
		t.Fatalf("非 templeave 目标不应切场景: %v", h2.reentered)
	}

	// 目标不在队（uid=99）：队长召回被拒
	dispatch3, _, _, leader3, _, h3 := tlSetup(t, 1002, 483, 330)
	dispatch3[callBack.ID].Handle(leader3, []interface{}{int32(99)})
	if len(h3.reentered) != 0 {
		t.Fatalf("不在队目标不应切场景: %v", h3.reentered)
	}

	// 召回者在战斗中：被拒（hooks 注入，IsInBattle=true）
	dispatch4, tm4, _, leader4, _, h4 := tlSetup(t, 1002, 483, 330)
	if !tm4.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	h4.inBattle[1] = true
	dispatch4[callBack.ID].Handle(leader4, []interface{}{int32(2)})
	if m := tm4.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("战斗中召回不应生效: %+v", m)
	}

	// 目标在战斗中：同样被拒
	dispatch5, tm5, _, leader5, _, h5 := tlSetup(t, 1002, 483, 330)
	if !tm5.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	h5.inBattle[2] = true
	dispatch5[callBack.ID].Handle(leader5, []interface{}{int32(2)})
	if m := tm5.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("目标战斗中召回不应生效: %+v", m)
	}
	_ = cfg
	_ = dispatch
}

// TestReturnTeamSelf 356 自归队：State=0 + 全队 339；战斗中被拒；非 templeave 被拒。
func TestReturnTeamSelf(t *testing.T) {
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	returnTeam := cfg.ByName("rpc_server_return_team")
	if returnTeam == nil || returnTeam.ID != 356 {
		t.Fatalf("356 缺失: %v", returnTeam)
	}

	// 未暂离先发 356：被拒
	dispatch[returnTeam.ID].Handle(member, nil)
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("非 templeave 归队不应改状态: %+v", m)
	}

	// 暂离后归队：State=0 + 339（队长侧可验）
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	dispatch[returnTeam.ID].Handle(member, nil)
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("归队后成员 2 应为 normal: %+v", m)
	}
	if len(h.reentered) != 0 {
		t.Fatalf("356 不应切场景（客户端自己走）: %v", h.reentered)
	}
	states := unpackTeamInfo(t, cfg, mustFrameFID(t, leader, 339))
	if states[2] != fs2server.TeamMemberNormal {
		t.Fatalf("归队后队长侧 339 状态错: %v", states)
	}

	// 战斗中归队：被拒
	if !tm.HandleTempLeave(2) {
		t.Fatal("二次暂离失败")
	}
	h.inBattle[2] = true
	dispatch[returnTeam.ID].Handle(member, nil)
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("战斗中归队不应生效: %+v", m)
	}
}

// TestReturnTeamCrossSceneWaitsForAfter 356 跨场景归队：传送投递成功时**不立刻**
// 归队，必须等传送落地（after）再切状态 + 广播 339。原因是 339 若在 28 之前发，
// 客户端正在重建场景，会把整帧丢掉 —— 真机现象就是「队长端显示自己是队长但
// 邀请被判非队长、队员端一直显示暂离、点回归队伍没反应」，重登才恢复。
func TestReturnTeamCrossSceneWaitsForAfter(t *testing.T) {
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	returnTeam := cfg.ByName("rpc_server_return_team")
	if returnTeam == nil || returnTeam.ID != 356 {
		t.Fatalf("356 缺失: %v", returnTeam)
	}
	// 成员在另一个场景（玉虚宫 ↔ 西昆仑那种跨主城）。
	member.State.SceneID = 1003
	member.State.PosX, member.State.PosY = 10, 10
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	h.deferAfter = true

	dispatch[returnTeam.ID].Handle(member, nil)

	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("传送未落地时不应先归队，实得 %+v", m)
	}
	if len(h.reentered) != 1 || h.reentered[0] != tlPosKey(2, 1002, 483, 330) {
		t.Fatalf("应以队长位置(2,1002,483,330)投递传送一次，实得 %v", h.reentered)
	}
	if h.pendingAfter == nil {
		t.Fatal("未拿到 after：跨场景归队必须排在传送完成之后")
	}
	h.pendingAfter()
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("after 执行后成员 2 应为 normal，实得 %+v", m)
	}
	states := unpackTeamInfo(t, cfg, mustFrameFID(t, leader, 339))
	if states[2] != fs2server.TeamMemberNormal {
		t.Fatalf("after 后队长侧 339 状态错: %v", states)
	}
}

// TestReturnTeamCrossSceneDeliverFail 356 跨场景但传送投递失败（In 满/会话已换）：
// 保持暂离并回 337 远程归队面板，绝不出现「状态改成已归队、人却留在原地」。
func TestReturnTeamCrossSceneDeliverFail(t *testing.T) {
	dispatch, tm, cfg, _, member, h := tlSetup(t, 1002, 483, 330)
	returnTeam := cfg.ByName("rpc_server_return_team")
	if returnTeam == nil || returnTeam.ID != 356 {
		t.Fatalf("356 缺失: %v", returnTeam)
	}
	member.State.SceneID = 1003
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	h.afterFail = true

	dispatch[returnTeam.ID].Handle(member, nil)

	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("投递失败必须保持暂离，实得 %+v", m)
	}
	if _, ok := readFrameFID(t, member, 337); !ok {
		t.Fatal("投递失败应回 337 远程归队面板，实际没收到")
	}
}
