package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// npc_teleport_internal_test.go —— 车夫「传送」切场景的回归守卫。
//
// 背景（2026-12-07 真机）：登录角色找车夫选「去安阳」，客户端卡在 loading，
// 看不到角色也无法移动。根因是 npcs.go 的 `case "teleport"` 只发了
// pid=28 enter_scene + pushSceneNPCs：
//   - 缺 284 hero_prop / 290 player_detail / 17 add_player / 82 player_info，
//     客户端**没有自己的 role 实体**（login.go:684-689 已记录同一坑）；
//   - 缺 600ms 的 player_prop_cache 建库等待；
//   - 缺 World.LeaveScene/JoinScene 场景成员迁移；
//   - 且在连接 goroutine 直写 st.SceneID/PosX/PosY，与 actor 的移动落点竞态。
//
// 现在改为投递 reenterSceneMsg 给玩家自己的 actor，走战斗回城/组队召回同一条
// 已验证的完整重建序列。

// teleportMenuOf 找场景内第一个带 teleport 动作的 NPC 菜单，返回实体 id 与 1-based 下标。
func teleportMenuOf(t *testing.T, sceneID int32) (int32, int32) {
	t.Helper()
	list := NPCsInScene(sceneID)
	for i, n := range list {
		id := NPCEntityID(sceneID, i)
		m := NPCMenuFor(id, n)
		for j, act := range m.Actions {
			if act.Kind == "teleport" {
				return id, int32(j + 1)
			}
		}
	}
	t.Fatalf("场景 %d 没有带 teleport 动作的 NPC（车夫菜单缺失）", sceneID)
	return 0, 0
}

// TestNPCTeleportRoutesThroughActor 守住「连接 goroutine 不得直接切场景」：
// 331 只把 reenterSceneMsg 投递给 actor，既不直接回 28，也不改写 State。
func TestNPCTeleportRoutesThroughActor(t *testing.T) {
	srv := NewServer(nil)
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	st := &PlayerState{UID: 63001, Name: "传送测试", Icon: 10001, Level: 60, SceneState: SceneState{SceneID: 1002, PosX: 549, PosY: 195}}
	sess, ch, a := reloginActorSession(t, srv, st)

	npcID, idx := teleportMenuOf(t, st.SceneID)

	// 先点 NPC 登记菜单上下文（HandleMenuReturn 依赖 menuTable）。
	srv.NPC().HandleClickNPC(sess, npcID)
	select {
	case <-ch: // 326 菜单
	case <-time.After(time.Second):
		t.Fatal("点击 NPC 未回 326 菜单")
	}

	srv.NPC().HandleMenuReturn(sess, npcID, idx)

	// ① 连接 goroutine 不能再直接下发 28（切图必须由 actor 完成）。
	select {
	case p := <-ch:
		t.Fatalf("331 传送不应在连接 goroutine 直接回包，收到 pid=%d", payloadPID(p))
	case <-time.After(150 * time.Millisecond):
	}

	// ② actor 的 In 必须收到 reenterSceneMsg，且目的地是安阳 (1001,100,100)。
	select {
	case m := <-a.In:
		rm, ok := m.(reenterSceneMsg)
		if !ok {
			t.Fatalf("期望 reenterSceneMsg，实得 %T", m)
		}
		if rm.sceneID != 1001 || rm.x != 100 || rm.y != 100 {
			t.Fatalf("传送目的地=(%d,%d,%d) want (1001,100,100)", rm.sceneID, rm.x, rm.y)
		}
	case <-time.After(time.Second):
		t.Fatal("331 传送未投递给 actor（场景成员迁移/角色重建将全部丢失）")
	}

	// ③ State 必须保持原场景：连接 goroutine 直写会与 37/498 落点竞态。
	if st.SceneID != 1002 || st.PosX != 549 || st.PosY != 195 {
		t.Fatalf("连接 goroutine 改写了 State: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
}

// TestNPCTeleportApplySendsFullReenterSequence 守住完整重建序列：
// 28/284/290 → 600ms → 17/284/82，且 State 与场景成员表同步迁移。
func TestNPCTeleportApplySendsFullReenterSequence(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir})
	srv.World = NewWorld()
	srv.DisableNPCPush = true

	st := &PlayerState{UID: 63002, Name: "重建测试", Icon: 10001, Level: 60, SceneState: SceneState{SceneID: 1002, PosX: 549, PosY: 195}}
	sess, ch, a := reloginActorSession(t, srv, st)

	msg := reenterSceneMsg{s: srv, sess: sess, sceneID: 1001, x: 100, y: 100}
	msg.Apply(st, a)

	// 物理序列：前 3 帧（28/284/290）、后 3 帧（17/284/82）。中间还可能有
	// 406/395/365 等栏位包与场景补推，只对前 6 帧做严格断言。
	want := []uint32{28, 284, 290, 17, 284, 82}
	got := make([]uint32, 0, len(want))
	deadline := time.After(5 * time.Second)
	for len(got) < len(want) {
		select {
		case p := <-ch:
			got = append(got, payloadPID(p))
		case <-deadline:
			t.Fatalf("切场景包序列不完整，已收 %v，期望 %v", got, want)
		}
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("切场景第 %d 帧 pid=%d want %d（实际序列 %v）", i+1, got[i], want[i], got)
		}
	}

	// State 与场景成员表必须都已迁到安阳。
	if st.SceneID != 1001 || st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("State 未切到安阳: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	if sc := srv.World.SceneOf(st.UID); sc == nil || sc.ID != 1001 {
		t.Fatalf("World 场景成员表未迁移到 1001: %+v", sc)
	}
}
