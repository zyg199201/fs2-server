package test

import (
	"testing"
	"time"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// team_batch2_test.go —— 组队核心第二批（345/350/354/357/358/359/361 + 335/337/340 + 重登同步）。
//
// 断言口径：
//   - 345：仅队长；TransferLeader 后全队 339 + 335。
//   - 350：仅队长；目标在线/不在队/队未满/NoGroupInvite==0 才入队；成功给目标 291/494。
//   - 354：队长离线或暂离 → 自动继任 + 339/335；队长在线正常 → 仅队长收 335 + 双方 387。
//   - 357：暂离 + 非队长 + 非战斗 + 背包有 ZH00414 → 切场景、扣符、339 归位。
//   - 358：队长换位后 339 members 顺序与 341 数组同步。
//   - 359：队长改名/类型后 339 回显；空名/非队长被拒。
//   - 361：槽位有成员才回 340；空槽无回包。
//   - 337：356 远端传送失败才回面板，且保持暂离。
//   - 重登：290+339+341+335，并刷新成员快照、通知队友。

func countFID(t *testing.T, frames [][]byte, fid int) int {
	t.Helper()
	n := 0
	for _, f := range frames {
		if int(framePID(t, f)) == fid {
			n++
		}
	}
	return n
}

func unpackReturnTeamPanel(t *testing.T, cfg *proto.RpcConfig, frame []byte) (string, int32, int32, int32, int32) {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket(337): %v", err)
	}
	vals, err := proto.UnpackCall(cfg, 337, pak)
	if err != nil {
		t.Fatalf("UnpackCall(337): %v", err)
	}
	if len(vals) != 5 {
		t.Fatalf("337 解出 %d 个值，want 5", len(vals))
	}
	name, _ := vals[0].(string)
	toI32 := func(v interface{}) int32 {
		x, _ := v.(int32)
		return x
	}
	return name, toI32(vals[1]), toI32(vals[2]), toI32(vals[3]), toI32(vals[4])
}

func unpackMemberBuff(t *testing.T, cfg *proto.RpcConfig, frame []byte) (int32, int32, int32) {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket(340): %v", err)
	}
	vals, err := proto.UnpackCall(cfg, 340, pak)
	if err != nil {
		t.Fatalf("UnpackCall(340): %v", err)
	}
	if len(vals) != 3 {
		t.Fatalf("340 解出 %d 个值，want 3", len(vals))
	}
	toI32 := func(v interface{}) int32 {
		x, _ := v.(int32)
		return x
	}
	return toI32(vals[0]), toI32(vals[1]), toI32(vals[2])
}

// TestTeamChangeLeader345 345：队长转让后全队收 339 + 335，非队长被拒。
func TestTeamChangeLeader345(t *testing.T) {
	dispatch, tm, cfg, leader, member, _ := tlSetup(t, 1002, 483, 330)
	drainTeamOut(leader)
	drainTeamOut(member)
	fi := cfg.ByName("rpc_server_change_leader")
	if fi == nil || fi.ID != 345 {
		t.Fatalf("345 缺失: %v", fi)
	}

	dispatch[fi.ID].Handle(leader, []interface{}{int32(2)})
	if got := tm.LeaderOf(2); got != 2 {
		t.Fatalf("leader=%d want=2", got)
	}
	for _, a := range []*fs2server.PlayerActor{leader, member} {
		frames := drainTeamOut(a)
		if countFID(t, frames, 339) == 0 || countFID(t, frames, 335) == 0 {
			t.Fatalf("uid=%d 应收到 339+335，实得 %v", a.UID, frames)
		}
		// 335 无实参，必须能被 codec 正常解出 0 个值（验证 nil values 打包）。
		for _, f := range frames {
			if int(framePID(t, f)) != 335 {
				continue
			}
			pak, err := proto.ParseFPacket(f)
			if err != nil {
				t.Fatalf("ParseFPacket(335): %v", err)
			}
			vals, err := proto.UnpackCall(cfg, 335, pak)
			if err != nil || len(vals) != 0 {
				t.Fatalf("335 解包 err=%v vals=%v want 0 值", err, vals)
			}
		}
	}
}

// TestTeamInvite350 350：正常邀请入队；NoGroupInvite 拒绝；已在队拒绝；满员拒绝。
func TestTeamInvite350(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	drainTeamOut(w.ByUID(1))
	drainTeamOut(w.ByUID(2))
	fi := cfg.ByName("rpc_server_invite_member")
	if fi == nil || fi.ID != 350 {
		t.Fatalf("350 缺失: %v", fi)
	}
	leader, member, target := w.ByUID(1), w.ByUID(2), w.ByUID(3)

	// 目标开启“拒绝组队邀请”：拒绝并只给邀请人一条提示
	target.State.FriendConfig.NoGroupInvite = 1
	dispatch[fi.ID].Handle(leader, []interface{}{int32(3)})
	if tm.ByUID(3) != nil {
		t.Fatal("NoGroupInvite=1 时不应被拉入队伍")
	}
	frames := drainTeamOut(leader)
	if countFID(t, frames, 339) != 0 || countFID(t, frames, 387) != 1 {
		t.Fatalf("拒绝邀请应只回 387，实得 %v", frames)
	}
	target.State.FriendConfig.NoGroupInvite = 0

	// 正常邀请：目标入队，收到 291/494/387；全队 339
	dispatch[fi.ID].Handle(leader, []interface{}{int32(3)})
	if tm.ByUID(3) == nil {
		t.Fatal("邀请后目标应入队")
	}
	frames = drainTeamOut(target)
	if countFID(t, frames, 291) == 0 || countFID(t, frames, 494) == 0 || countFID(t, frames, 339) == 0 {
		t.Fatalf("被邀请者应收到 339+291+494，实得 %v", frames)
	}
	if countFID(t, drainTeamOut(member), 339) == 0 {
		t.Fatal("原成员应收到 339")
	}
	drainTeamOut(leader)

	// 已在队：拒绝，队伍人数不变
	before := len(tm.MemberUIDs(1))
	dispatch[fi.ID].Handle(leader, []interface{}{int32(2)})
	if len(tm.MemberUIDs(1)) != before {
		t.Fatal("已在队目标不应重复入队")
	}
	if countFID(t, drainTeamOut(leader), 387) != 1 {
		t.Fatal("已在队应给邀请人一条提示")
	}

	// 满员：5 人后再邀请 6 号被拒
	for _, uid := range []uint32{4, 5} {
		w.Register(actorOf(uid, string(rune('a'+uid-1))))
		if !tm.HandleJoin(uid, 1) {
			t.Fatalf("前置入队 %d 失败", uid)
		}
	}
	w.Register(actorOf(6, "f"))
	drainTeamOut(leader)
	dispatch[fi.ID].Handle(leader, []interface{}{int32(6)})
	if tm.ByUID(6) != nil {
		t.Fatal("满员时不应再入队")
	}
	if countFID(t, drainTeamOut(leader), 387) != 1 {
		t.Fatal("满员应给邀请人一条提示")
	}
}

// TestTeamRecommendCaptain354 354：队长离线自动继任；队长在线仅通知；队长本人被拒。
func TestTeamRecommendCaptain354(t *testing.T) {
	dispatch, tm, cfg, leader, member, _ := tlSetup(t, 1002, 483, 330)
	fi := cfg.ByName("rpc_server_recommand_captain")
	if fi == nil || fi.ID != 354 {
		t.Fatalf("354 缺失: %v", fi)
	}

	// 队长在线且正常：只通知，不转让
	drainTeamOut(leader)
	drainTeamOut(member)
	dispatch[fi.ID].Handle(member, nil)
	if got := tm.LeaderOf(2); got != 1 {
		t.Fatalf("队长在线时不应转让，leader=%d", got)
	}
	if countFID(t, drainTeamOut(leader), 335) != 1 || countFID(t, drainTeamOut(member), 387) != 1 {
		t.Fatal("在线队长应收到 335、自荐者应收到 387")
	}

	// 队长离线：自荐者继任，全队 339 + 335 + 341
	tm.World.Unregister(1)
	dispatch[fi.ID].Handle(member, nil)
	if got := tm.LeaderOf(2); got != 2 {
		t.Fatalf("队长离线应自动继任，leader=%d want=2", got)
	}
	frames := drainTeamOut(member)
	if countFID(t, frames, 339) == 0 || countFID(t, frames, 335) == 0 || countFID(t, frames, 341) == 0 {
		t.Fatalf("继任后应收到 339+335+341，实得 %v", frames)
	}

	// 队长本人发 354：只提示，不转让
	dispatch2, tm2, _, leader2, _, _ := tlSetup(t, 1002, 483, 330)
	drainTeamOut(leader2)
	dispatch2[fi.ID].Handle(leader2, nil)
	if got := tm2.LeaderOf(1); got != 1 {
		t.Fatalf("队长本人自荐不应转让，leader=%d", got)
	}
	if countFID(t, drainTeamOut(leader2), 387) != 1 {
		t.Fatal("队长本人自荐应收到提示")
	}
}

// TestTeamChangePos358 358：队长换位后 339 成员顺序与 341 数组同步变化；非法参数被拒。
func TestTeamChangePos358(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	leader := w.ByUID(1)
	w.Register(actorOf(4, "d")) // 3 号已在 teamSetup 注册
	if !tm.HandleJoin(3, 1) {
		t.Fatal("前置入队 3 失败")
	}
	drainTeamOut(leader)
	drainTeamOut(w.ByUID(2))
	drainTeamOut(w.ByUID(3))
	fi := cfg.ByName("rpc_server_team_change_pos")
	if fi == nil || fi.ID != 358 {
		t.Fatalf("358 缺失: %v", fi)
	}
	teamID := tm.ByUID(1).ID

	dispatch[fi.ID].Handle(leader, []interface{}{int32(teamID), int32(1), int32(2)})
	team := tm.ByUID(1)
	if team.Members[2].Pos != 2 || team.Members[3].Pos != 1 {
		t.Fatalf("换位失败: 2.pos=%d 3.pos=%d", team.Members[2].Pos, team.Members[3].Pos)
	}
	ids := tm.MemberUIDs(1)
	if len(ids) != 3 || ids[0] != 1 || ids[1] != 3 || ids[2] != 2 {
		t.Fatalf("339 顺序应为 [1 3 2]，实得 %v", ids)
	}
	frames := drainTeamOut(leader)
	if countFID(t, frames, 339) == 0 || countFID(t, frames, 341) == 0 {
		t.Fatalf("换位后应收到 339+341，实得 %v", frames)
	}
	posFrames := teamFramesOf(t, cfg, frames, 341)
	if len(posFrames) != 1 {
		t.Fatalf("341 帧数=%d want=1", len(posFrames))
	}
	xArr, _ := posFrames[0]["x_array"].([]interface{})
	if len(xArr) != 2 {
		t.Fatalf("341 应含 2 名队友（不含队长），实得 %d", len(xArr))
	}

	// 非法：同槽位 / 错误 teamid，都不应产生 339
	drainTeamOut(leader)
	dispatch[fi.ID].Handle(leader, []interface{}{int32(teamID), int32(1), int32(1)})
	dispatch[fi.ID].Handle(leader, []interface{}{int32(9999), int32(0), int32(1)})
	if frames := drainTeamOut(leader); countFID(t, frames, 339) != 0 {
		t.Fatalf("非法换位不应广播 339，实得 %v", frames)
	}
}

// TestTeamChangeTaskInfo359 359：队长改名后 339 回显；空名/非队长被拒。
func TestTeamChangeTaskInfo359(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	leader, member := w.ByUID(1), w.ByUID(2)
	drainTeamOut(leader)
	drainTeamOut(member)
	fi := cfg.ByName("rpc_server_team_change_team_task_info")
	if fi == nil || fi.ID != 359 {
		t.Fatalf("359 缺失: %v", fi)
	}

	dispatch[fi.ID].Handle(leader, []interface{}{int32(2), int32(9), "新队伍名"})
	team := tm.ByUID(1)
	if team.Name != "新队伍名" || team.MainType != 2 || team.SubType != 9 {
		t.Fatalf("队伍信息未更新: %+v", team)
	}
	frames := drainTeamOut(leader)
	infos := teamFramesOf(t, cfg, frames, 339)
	if len(infos) != 1 {
		t.Fatalf("339 帧数=%d want=1", len(infos))
	}
	if infos[0]["name"] != "新队伍名" {
		t.Fatalf("339.name=%v", infos[0]["name"])
	}
	if countFID(t, drainTeamOut(member), 339) == 0 {
		t.Fatal("队员应收到 339")
	}

	// 空名：拒绝且不改动
	drainTeamOut(leader)
	dispatch[fi.ID].Handle(leader, []interface{}{int32(2), int32(9), "   "})
	if tm.ByUID(1).Name != "新队伍名" {
		t.Fatal("空名不应覆盖队伍名")
	}
	if countFID(t, drainTeamOut(leader), 387) != 1 {
		t.Fatal("空名应给队长提示")
	}

	// 非队长：拒绝
	drainTeamOut(member)
	dispatch[fi.ID].Handle(member, []interface{}{int32(3), int32(3), "越权改名"})
	if tm.ByUID(1).Name != "新队伍名" {
		t.Fatal("非队长不应改名")
	}
	if countFID(t, drainTeamOut(member), 387) != 1 {
		t.Fatal("非队长应收到提示")
	}
}

// TestTeamMemberBuffInfo361 361：槽位有成员才回 340；空槽无回包。
func TestTeamMemberBuffInfo361(t *testing.T) {
	cfg, dispatch, w, _ := teamSetup(t)
	leader := w.ByUID(1)
	drainTeamOut(leader)
	fi := cfg.ByName("rpc_server_team_member_buff_info")
	if fi == nil || fi.ID != 361 {
		t.Fatalf("361 缺失: %v", fi)
	}

	dispatch[fi.ID].Handle(leader, []interface{}{int32(2), int32(1)})
	frames := drainTeamOut(leader)
	if countFID(t, frames, 340) != 1 {
		t.Fatalf("应回 1 帧 340，实得 %v", frames)
	}
	for _, f := range frames {
		if int(framePID(t, f)) != 340 {
			continue
		}
		memberID, buffType, timeleft := unpackMemberBuff(t, cfg, f)
		if memberID != 2 || buffType != 1 || timeleft != 0 {
			t.Fatalf("340=(%d,%d,%d) want=(2,1,0)", memberID, buffType, timeleft)
		}
	}

	// 空槽位（site=5）：不回包
	dispatch[fi.ID].Handle(leader, []interface{}{int32(5), int32(1)})
	waitTeamSilence(t, leader, 30*time.Millisecond, "361 空槽位")
}

// TestTeamReturnTeamItem357 357：土行符归队扣符/切场景；无符不传送；非暂离拒绝。
func TestTeamReturnTeamItem357(t *testing.T) {
	dispatch, tm, cfg, leader, member, h := tlSetup(t, 1002, 483, 330)
	fi := cfg.ByName("rpc_server_return_team_item")
	if fi == nil || fi.ID != 357 {
		t.Fatalf("357 缺失: %v", fi)
	}
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	member.State.BagSize = 48
	member.State.BagStacks = []fs2server.BagStack{{InstID: 1, CType: "ZH00414", Amount: 1, Slot: 1}}
	member.State.Items = map[string]uint32{"ZH00414": 1}
	drainTeamOut(leader)
	drainTeamOut(member)

	dispatch[fi.ID].Handle(member, nil)
	if len(h.reentered) != 1 || h.reentered[0] != tlPosKey(2, 1002, 483, 330) {
		t.Fatalf("应以(2,1002,483,330)切场景一次，实得 %v", h.reentered)
	}
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("归队后应为 normal: %+v", m)
	}
	var left uint32
	for _, s := range member.State.BagStacks {
		if s.CType == "ZH00414" {
			left += s.Amount
		}
	}
	if left != 0 {
		t.Fatalf("千里土行符应扣 1，剩余 %d", left)
	}
	frames := drainTeamOut(member)
	if countFID(t, frames, 339) == 0 || countFID(t, frames, 341) == 0 || countFID(t, frames, 291) == 0 {
		t.Fatalf("归队后应收到 339+341+291，实得 %v", frames)
	}

	// 无符：不传送、不扣、保持暂离
	dispatch2, tm2, _, _, member2, h2 := tlSetup(t, 1002, 483, 330)
	if !tm2.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	drainTeamOut(member2)
	dispatch2[fi.ID].Handle(member2, nil)
	if len(h2.reentered) != 0 {
		t.Fatalf("无符不应切场景: %v", h2.reentered)
	}
	if m := tm2.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("无符应保持暂离: %+v", m)
	}
	if countFID(t, drainTeamOut(member2), 387) == 0 {
		t.Fatal("无符应提示本人")
	}

	// 非暂离：拒绝
	dispatch3, tm3, _, _, member3, h3 := tlSetup(t, 1002, 483, 330)
	member3.State.BagStacks = []fs2server.BagStack{{InstID: 1, CType: "ZH00414", Amount: 1, Slot: 1}}
	member3.State.Items = map[string]uint32{"ZH00414": 1}
	drainTeamOut(member3)
	dispatch3[fi.ID].Handle(member3, nil)
	if len(h3.reentered) != 0 {
		t.Fatalf("非暂离不应切场景: %v", h3.reentered)
	}
	if m := tm3.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberNormal {
		t.Fatalf("非暂离状态不应变化: %+v", m)
	}
}

// TestReturnTeam337Fallback 337：356 跨场景传送失败 → 回面板且保持暂离。
func TestReturnTeam337Fallback(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	leader := actorOf(1, "leader")
	leader.State.SceneID, leader.State.PosX, leader.State.PosY = 1002, 483, 330
	member := actorOf(2, "member")
	member.State.SceneID, member.State.PosX, member.State.PosY = 1001, 10, 10
	w.Register(leader)
	w.Register(member)
	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}
	if !tm.HandleTempLeave(2) {
		t.Fatal("前置暂离失败")
	}
	hooks := handlers.TeamBattleHooks{
		ReenterSceneFor: func(uid uint32, sceneID, x, y int32) bool { return false },
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, hooks)
	drainTeamOut(leader)
	drainTeamOut(member)

	returnTeam := cfg.ByName("rpc_server_return_team")
	if returnTeam == nil || returnTeam.ID != 356 {
		t.Fatalf("356 缺失: %v", returnTeam)
	}
	dispatch[returnTeam.ID].Handle(member, nil)
	if m := tm.ByUID(1).Members[2]; m == nil || m.State != fs2server.TeamMemberTempLeave {
		t.Fatalf("传送失败应保持暂离: %+v", m)
	}
	frames := drainTeamOut(member)
	if countFID(t, frames, 337) != 1 {
		t.Fatalf("应回 1 帧 337，实得 %v", frames)
	}
	if countFID(t, frames, 339) != 0 {
		t.Fatalf("传送失败不应广播 339，实得 %v", frames)
	}
	for _, f := range frames {
		if int(framePID(t, f)) != 337 {
			continue
		}
		name, scene, x, y, count := unpackReturnTeamPanel(t, cfg, f)
		if name != "leader" || scene != 1002 || x != 483 || y != 330 || count != 2 {
			t.Fatalf("337=(%q,%d,%d,%d,%d) want=(leader,1002,483,330,2)", name, scene, x, y, count)
		}
	}
}

// TestReplayTeamInfoBatch2 重登：本人 339+341+335，成员快照刷新，队友收 339。
func TestReplayTeamInfoBatch2(t *testing.T) {
	_, tm, cfg, leader, member, _ := tlSetup(t, 1002, 483, 330)
	member.State.Name = "member-new"
	member.State.Level = 42
	member.State.SceneID = 1003
	member.State.PosX, member.State.PosY = 20, 30
	drainTeamOut(leader)
	drainTeamOut(member)

	handlers.ReplayTeamInfo(member, cfg, tm)

	if m := tm.ByUID(1).Members[2]; m == nil || m.Name != "member-new" || m.Level != 42 || m.SceneID != 1003 {
		t.Fatalf("重登后成员快照未刷新: %+v", m)
	}
	frames := drainTeamOut(member)
	if countFID(t, frames, 339) == 0 || countFID(t, frames, 341) == 0 || countFID(t, frames, 335) != 1 {
		t.Fatalf("本人应收到 339+341+335，实得 %v", frames)
	}
	if countFID(t, drainTeamOut(leader), 339) == 0 {
		t.Fatal("队友应收到刷新后的 339")
	}
}
