package fs2server

import (
	"strings"
	"testing"
	"time"
)

// npc_handler_internal_test.go —— NPC 点击(36)/菜单返回(331) 的白盒测试（M3）。

func TestClickNPCAndMenuReturn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 100001, State: &PlayerState{UID: 100001, SceneState: SceneState{SceneID: 1002}}}

	list := NPCsInScene(1002)
	if len(list) == 0 {
		t.Fatal("场景 1002 无 NPC")
	}
	var npc NPC
	idx := 0
	for i, n := range list {
		if strings.Contains(n.Name, "车夫") {
			npc = n
			idx = i
			break
		}
	}
	if npc.Name == "" {
		npc = list[0]
		idx = 0
	}
	id := NPCEntityID(1002, idx)
	menu := NPCMenuFor(id, npc)

	// 36 点击 -> 326 菜单
	if !srv.Login().handleLogin(sess, 36, append(le32t(36), le32t(uint32(id))...)) {
		t.Fatal("36 应由登录链路处理")
	}
	p := <-ch
	if got := payloadPID(p); got != 326 {
		t.Fatalf("点击 NPC 回包 pid=%d，期望 326", got)
	}

	// 331 菜单返回：第一个动作（teleport 或 talk）
	if len(menu.Actions) == 0 {
		t.Fatal("菜单无动作")
	}
	payload := append(le32t(331), le32t(uint32(id))...)
	payload = append(payload, le32t(1)...)
	if !srv.Login().handleLogin(sess, 331, payload) {
		t.Fatal("331 应由登录链路处理")
	}
	select {
	case <-ch: // teleport -> 28 / talk -> 327 / quest -> 473，至少有一帧
	case <-time.After(100 * time.Millisecond):
		t.Fatal("菜单动作未产生任何回包")
	}
}
