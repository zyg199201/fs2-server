package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// TestTransportRejectedWhileFlying 飞行中必须拒绝传送阵请求。
//
// 需求（用户 2026-12-07）：飞行中要屏蔽传送节点，不允许进入药店/钱庄。
//
// 为什么必须服务端挡：
// 客户端 context2.lua 的 on_hero_goto/get_dest 判定是
//
//	if dx*dx + dy*dy < 36 then   -- 6 格触发半径
//	    return dest_pos
//	end
//
// **完全不判断 is_flying**。飞过传送点 6 格内就会自动发起 498，
// 于是"飞行路过传送阵"= "被动传送"，飞行轨迹被打断后卡死
// （真机 2026-12-07 12:14 卡在传送点 (474,162) 就是这条链路）。
func TestTransportRejectedWhileFlying(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	st := &PlayerState{UID: 11, Name: "飞行者", SceneState: SceneState{SceneID: 1002, PosX: 506, PosY: 194}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, 506, 194)
	sess := &session{s: s, actor: a}
	s.registerSession(11, sess)
	s.SceneTransport = testTransportFile()

	// 飞行中
	s.Teams.SetFlying(11, true)
	st.FlySpeed = 14

	payload := make([]byte, 8)
	putI32LE(payload, 0, 498)
	putI32LE(payload, 4, 1) // 传送表 index=1
	s.Quest().HandleMove(sess, payload, true)

	// 不应切场景
	if st.SceneID != 1002 {
		t.Fatalf("飞行中不应被传送到场景 %d", st.SceneID)
	}
	// 不应改写坐标
	if st.PosX != 506 || st.PosY != 194 {
		t.Fatalf("飞行中不应改写坐标，实际 (%d,%d)", st.PosX, st.PosY)
	}
	// 也不应投递 reenterSceneMsg
	if len(a.In) != 0 {
		t.Fatalf("飞行中不应投递切场景消息，In 队列长度 %d", len(a.In))
	}
}

// TestTransportWorksOnGround 落地后传送必须恢复正常。
func TestTransportWorksOnGround(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	st := &PlayerState{UID: 12, Name: "步行者", SceneState: SceneState{SceneID: 1002, PosX: 506, PosY: 194}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, 506, 194)
	sess := &session{s: s, actor: a}
	s.registerSession(12, sess)
	s.SceneTransport = testTransportFile()

	s.Teams.SetFlying(12, false)
	st.FlySpeed = 0

	payload := make([]byte, 8)
	putI32LE(payload, 0, 498)
	putI32LE(payload, 4, 1)
	s.Quest().HandleMove(sess, payload, true)

	if len(a.In) == 0 {
		t.Fatal("落地后传送应正常投递 reenterSceneMsg")
	}
}

// testTransportFile 造一条 1002 -> 1005 的传送点。
func testTransportFile() *SceneTransportDataFile {
	d := &SceneTransportDataFile{}
	d.Entries = []*SceneTransportEntry{{
		Start: "1002,506,194", Dest: "1005,35,134",
		StartScene: 1002, StartX: 506, StartY: 194,
		DestScene: 1005, DestX: 35, DestY: 134,
		Type: "场景",
	}}
	return d
}
