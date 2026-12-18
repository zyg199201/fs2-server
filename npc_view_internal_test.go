package fs2server

import (
	"encoding/binary"
	"fs2server/internal/config"
	"testing"
	"time"
)

func delCharID(p []byte) (int32, bool) {
	if payloadPID(p) != 41 || len(p) < 8 {
		return 0, false
	}
	return int32(binary.LittleEndian.Uint32(p[4:8])), true
}

func staticNPCIDSet(sceneID int32) map[int32]bool {
	list := NPCsInScene(sceneID)
	out := make(map[int32]bool, len(list))
	for i := range list {
		out[npcEntityIDFromList(list, sceneID, i)] = true
	}
	return out
}

// npc_view_internal_test.go —— 静态 NPC 视野同步回归守卫。
// 西岐 1002 有 101 个 NPC；旧逻辑进图一次性推 404+ 帧，客户端卡顿/动画加速。
// 服务端应按玩家坐标维护视野集合：进图只推视野内，移动增量 add(16)/del(41)。

func TestSceneNPCViewSyncOnlyVisibleAndIncremental(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	st := &PlayerState{UID: 63201, Name: "视野测试", Icon: 10001, Level: 10}
	NormalizeQuest(st)
	st.SceneID, st.PosX, st.PosY = 1002, 626, 172
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 63201, State: st}

	srv.NPC().pushSceneNPCsImpl(sess, 1002)
	frames := drainFrames(ch, 120*time.Millisecond)
	adds, dels := 0, 0
	staticIDs := staticNPCIDSet(1002)
	for _, p := range frames {
		switch payloadPID(p) {
		case 16:
			adds++
		case 41:
			if id, ok := delCharID(p); ok && staticIDs[id] {
				dels++
			}
		}
	}
	total := len(NPCsInScene(1002))
	want := countNPCsInView(NPCsInScene(1002), 1002, 626, 172)
	if total < 50 {
		t.Fatalf("测试前置失效：场景1002应有大量NPC，实得 %d", total)
	}
	if adds != want {
		t.Fatalf("进图只应下发视野内 NPC add_npc：want=%d got=%d（total=%d）", want, adds, total)
	}
	if adds >= total/3 {
		t.Fatalf("进图仍像全量推送：视野内 %d / 总 %d", adds, total)
	}
	if dels != 0 {
		t.Fatalf("首次进图不应发 41 del_char，实得 %d", dels)
	}
	if len(sess.npcViewIDs) != want {
		t.Fatalf("服务端可见集合数量应为 %d，实得 %d", want, len(sess.npcViewIDs))
	}

	// 移到远处：旧视野 NPC 应收到 41，新视野 NPC 应收到 16。
	st.PosX, st.PosY = 483, 327
	srv.NPC().syncSceneNPCView(sess, 1002, 483, 327, false, true)
	frames = drainFrames(ch, 120*time.Millisecond)
	adds, dels = 0, 0
	for _, p := range frames {
		switch payloadPID(p) {
		case 16:
			adds++
		case 41:
			dels++
		}
	}
	wantNew := countNPCsInView(NPCsInScene(1002), 1002, 483, 327)
	if dels == 0 {
		t.Fatal("移动到远处后应对离开视野的旧 NPC 下发 41 del_char")
	}
	if adds == 0 {
		t.Fatal("移动到远处后应对新进入视野的 NPC 下发 16 add_npc")
	}
	if len(sess.npcViewIDs) != wantNew {
		t.Fatalf("移动后可见集合数量应为 %d，实得 %d", wantNew, len(sess.npcViewIDs))
	}

	// 再移回原处：同样增量同步，集合回到原视野。
	st.PosX, st.PosY = 626, 172
	srv.NPC().syncSceneNPCView(sess, 1002, 626, 172, false, true)
	frames = drainFrames(ch, 120*time.Millisecond)
	adds, dels = 0, 0
	for _, p := range frames {
		switch payloadPID(p) {
		case 16:
			adds++
		case 41:
			dels++
		}
	}
	if dels == 0 || adds == 0 {
		t.Fatalf("移回原处应增量删除/补推 NPC，got add=%d del=%d", adds, dels)
	}
	if len(sess.npcViewIDs) != want {
		t.Fatalf("移回后可见集合数量应为 %d，实得 %d", want, len(sess.npcViewIDs))
	}
}
