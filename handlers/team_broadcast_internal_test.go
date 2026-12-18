package handlers

import (
	"encoding/binary"
	"testing"
	"time"

	"fs2server"
	"fs2server/internal/protocol"
)

// team_broadcast_internal_test.go —— S1-6（339 team_info）/ S1-7（341 member_pos）
// 的构造入口单测。
//
// 为什么在 handlers 包：sendTeamInfo / sendTeamMemberPos 是非导出的构造入口，
// 外部 test 包够不到（与 handlers/summon_internal_test.go 同一惯例）。
//
// 取帧用"阻塞 select + 总超时"而不是「负向断言 + 单次非阻塞读」：
// 后者的 `select default` 在帧晚到时只会假绿/假红（S0 期间已踩过 readFrameFID
// 抢跑判空的坑），广播类用例必须等到真超时才判负。

// waitOneFrame 从 actor.Out 取一帧；超过 timeout 判负。
func waitOneFrame(t *testing.T, a *fs2server.PlayerActor, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case f := <-a.Out:
			return f
		case <-deadline:
			t.Fatalf("等下行帧超时（%v）", timeout)
			return nil
		}
	}
}

// teamFixture 组一支 3 人队（uid 1/2/3，pos 0/1/2），并给 1 号配一个可收帧的 actor。
type teamFixture struct {
	cfg   *proto.RpcConfig
	tm    *fs2server.TeamManager
	team  *fs2server.Team
	actor *fs2server.PlayerActor
}

func newTeamFixture(t *testing.T) *teamFixture {
	t.Helper()
	cfg := loadSummonCfg(t) // 同一份 embed/rpc.cfg，复用既有加载助手
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	for _, uid := range []uint32{1, 2, 3} {
		a := &fs2server.PlayerActor{
			UID:   uid,
			State: &fs2server.PlayerState{UID: uid, Name: "p", SceneState: fs2server.SceneState{SceneID: 1001}, Level: 10},
			In:    make(chan fs2server.Msg, 8),
			Out:   make(chan []byte, 8),
		}
		w.Register(a)
	}
	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) || !tm.HandleJoin(3, 1) {
		t.Fatal("组队失败")
	}
	return &teamFixture{cfg: cfg, tm: tm, team: tm.ByUID(1), actor: w.ByUID(1)}
}

// TestSendTeamInfo 339：8 个顶层字段 + members 每项 9 个字段，pos 连续、uid 与
// MemberUIDs 同序（客户端按键名取字段，缺一个就是空白/???）。
func TestSendTeamInfo(t *testing.T) {
	f := newTeamFixture(t)
	if err := sendTeamInfo(f.actor, f.cfg, f.tm, f.team.ID); err != nil {
		t.Fatalf("sendTeamInfo: %v", err)
	}
	// 339 之前必须先发每个成员的 290（客户端 set_player 靠 prop 缓存填头像/名字，
	// 缺 290 就是真机上的白块）。这里按 pid 扫描，顺带校验 290 的条数。
	infoFID := f.cfg.ByName("rpc_client_team_info").ID
	detailFID := f.cfg.ByName("rpc_client_player_detail_info").ID
	var raw339 []byte
	detailCnt := 0
	for i := 0; i < 16 && raw339 == nil; i++ {
		frame := waitOneFrame(t, f.actor, 2*time.Second)
		switch pid := int(binary.LittleEndian.Uint32(frame[:4])); pid {
		case detailFID:
			detailCnt++
		case infoFID:
			raw339 = frame
		default:
			t.Fatalf("339 之前出现意外帧 pid=%d", pid)
		}
	}
	if raw339 == nil {
		t.Fatalf("没等到 339（期间 290 帧 %d 条）", detailCnt)
	}
	if detailCnt != 3 {
		t.Fatalf("339 之前应推 3 条成员 290（3 人队），实得 %d", detailCnt)
	}
	pak, err := proto.ParseFPacket(raw339)
	if err != nil {
		t.Fatalf("ParseFPacket: %v", err)
	}
	fi := f.cfg.ByName("rpc_client_team_info")
	got, err := proto.UnpackCall(f.cfg, fi.ID, pak)
	if err != nil {
		t.Fatalf("UnpackCall(339): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("339 有效参数=%d want 1", len(got))
	}
	info, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("339 参数类型 %T", got[0])
	}
	for _, k := range []string{"teamid", "leader", "average_level", "lineup", "members", "name", "mainType", "subType"} {
		if _, ok := info[k]; !ok {
			t.Fatalf("msg_team_info_t 缺字段 %q，实得 %v", k, info)
		}
	}
	if info["teamid"] != int32(f.team.ID) || info["leader"] != int32(1) {
		t.Fatalf("teamid/leader=%v/%v", info["teamid"], info["leader"])
	}
	members, ok := info["members"].([]interface{})
	if !ok {
		t.Fatalf("members 类型 %T", info["members"])
	}
	uids := f.tm.MemberUIDs(1)
	if len(members) != len(uids) {
		t.Fatalf("members=%d want=%d（应与 MemberUIDs 等长）", len(members), len(uids))
	}
	wantKeys := []string{"uid", "state", "pos", "online", "detail_version",
		"fight_summon_icon", "zhenyuangu", "auto_mission", "xiaoyaoyou"}
	for i, raw := range members {
		m, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("members[%d] 类型 %T", i, raw)
		}
		for _, k := range wantKeys {
			if _, ok := m[k]; !ok {
				t.Fatalf("member_t 缺字段 %q，实得 %v", k, m)
			}
		}
		if m["pos"] != int32(i) {
			t.Fatalf("members[%d].pos=%v want %d（pos 必须连续 0..4）", i, m["pos"], i)
		}
		if m["online"] != int32(1) {
			t.Fatalf("members[%d].online=%v want 1", i, m["online"])
		}
		if m["uid"] != int32(uids[i]) {
			t.Fatalf("members[%d].uid=%v want %d（应与 MemberUIDs 同序）", i, m["uid"], uids[i])
		}
	}
}

// TestSendTeamMemberPos 341：两数组等长同序，值 = 同场景成员的格坐标，
// 顺序与 MemberUIDs（过滤后）一致；跨场景成员不出现。
func TestSendTeamMemberPos(t *testing.T) {
	f := newTeamFixture(t)
	// 1/2 在 1001，3 在别的场景（不该出现在 1001 的小地图上）
	f.tm.UpdateMemberPos(1, 1001, 11, 21)
	f.tm.UpdateMemberPos(2, 1001, 12, 22)
	f.tm.UpdateMemberPos(3, 1002, 13, 23)

	if err := sendTeamMemberPos(f.actor, f.cfg, f.tm, 1001); err != nil {
		t.Fatalf("sendTeamMemberPos: %v", err)
	}
	fi := f.cfg.ByName("rpc_client_team_member_pos")
	pak, err := proto.ParseFPacket(waitOneFrame(t, f.actor, 2*time.Second))
	if err != nil {
		t.Fatalf("ParseFPacket: %v", err)
	}
	got, err := proto.UnpackCall(f.cfg, fi.ID, pak)
	if err != nil {
		t.Fatalf("UnpackCall(341): %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("341 有效参数=%d want 1", len(got))
	}
	body, ok := got[0].(map[string]interface{})
	if !ok {
		t.Fatalf("341 参数类型 %T", got[0])
	}
	xs, okX := body["x_array"].([]interface{})
	ys, okY := body["y_array"].([]interface{})
	if !okX || !okY {
		t.Fatalf("341 缺数组字段：%v", body)
	}
	if len(xs) != len(ys) {
		t.Fatalf("两数组不等长：x=%d y=%d", len(xs), len(ys))
	}
	// 341 只表达队友位置（不含请求者本人）：请求者是 uid1，同场景队友只有 uid 2
	wantX := []int32{12}
	wantY := []int32{22}
	if len(xs) != len(wantX) {
		t.Fatalf("x_array=%d want %d（只应含 1001 的**队友**，不含自己；全队在 %v）", len(xs), len(wantX), f.tm.MemberUIDs(1))
	}
	for i := range wantX {
		if xs[i] != wantX[i] || ys[i] != wantY[i] {
			t.Fatalf("第 %d 个坐标=(%v,%v) want=(%d,%d)（单位是格，不是像素）",
				i, xs[i], ys[i], wantX[i], wantY[i])
		}
	}

	// 不过滤（sceneID<=0）时队友 2、3 都在（仍不含自己）
	if err := sendTeamMemberPos(f.actor, f.cfg, f.tm, 0); err != nil {
		t.Fatalf("sendTeamMemberPos(0): %v", err)
	}
	pak, _ = proto.ParseFPacket(waitOneFrame(t, f.actor, 2*time.Second))
	got, _ = proto.UnpackCall(f.cfg, fi.ID, pak)
	body = got[0].(map[string]interface{})
	if n := len(body["x_array"].([]interface{})); n != 2 {
		t.Fatalf("sceneID=0 应返回队友 2 个点（不含自己），实得 %d", n)
	}
}

// TestSendTeamInfoNoTeam 入参缺队伍时报错而不是发空包（上层据此 skip 广播）。
func TestSendTeamInfoNoTeam(t *testing.T) {
	f := newTeamFixture(t)
	if err := sendTeamInfo(f.actor, f.cfg, f.tm, 99999); err == nil {
		t.Fatal("不存在的队伍应返回 error")
	}
	select {
	case p := <-f.actor.Out:
		t.Fatalf("不该发帧，实得 %x", p)
	case <-time.After(100 * time.Millisecond):
	}
}
