package fs2server

import (
	"encoding/binary"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
	"testing"
	"time"
)

// shajie_relogin_internal_test.go —— 杀劫副本重登的根包守卫：
// 登录 Pre/Post 两阶段、临时 NPC 当前坐标、退本 after 落盘顺序、投递超时不写 State。

func shajieCopyForTest(t *testing.T) *ShajieCopy {
	t.Helper()
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	cp := data.CopyByName("午门法场")
	if cp == nil || len(cp.InitPos) < 3 || len(cp.ExitPos) < 3 {
		t.Fatalf("午门法场主表缺 InitPos/ExitPos: %+v", cp)
	}
	return cp
}

func loadRPCForReloginTest(t *testing.T) *proto.RpcConfig {
	t.Helper()
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// reloginActorSession 造一条带 actor 的连接；不启动 actor.Run，
// 让测试能直接调用 reenterSceneMsg.Apply 精确控制时序。
func reloginActorSession(t *testing.T, srv *Server, st *PlayerState) (*session, <-chan []byte, *PlayerActor) {
	t.Helper()
	sess, ch := captureSession(t, srv)
	a := &PlayerActor{
		UID: st.UID, State: st, Conn: sess.wire,
		In: make(chan Msg, 1), Out: make(chan []byte, 64),
	}
	sess.actor = a
	srv.World.Register(a)
	srv.registerSession(st.UID, sess)
	return sess, ch, a
}

func TestShajieTempExitNPC_NoTeamReloginExit(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir})
	srv.World = NewWorld()
	srv.DisableNPCPush = true
	srv.RpcCfg = loadRPCForReloginTest(t)

	cp := shajieCopyForTest(t)
	sess, ch := captureSession(t, srv)
	// 故意让存档场景 != InitPos，验证临时 NPC 落在玩家当前坐标。
	st := &PlayerState{
		UID: 4242, Name: "复测号", Icon: 10001, Level: 60, SceneState: SceneState{SceneID: 1002, PosX: 12, PosY: 34}, ShajieState: ShajieState{ShajieCopyName: cp.Name, ShajieStep: 1, ShajieDifficulty: "普通"},
		QuestState: QuestState{QuestID: "sj_wmfcM001"},
	}
	srv.Players[st.UID] = st
	srv.Login().spawnActor(sess, st)

	npcID := ShajieTempExitNPCID(st.SceneID)
	leaveCalls := 0
	// 模拟 main 接线：Pre 只恢复任务；Post 在 472 之后补临时出口。
	srv.ShajieLoginRestore = func(s *PlayerState) bool { return true }
	srv.ShajieLoginPost = func(s *PlayerState) {
		srv.Shajie().PushShajieTempExitNPCAt(s.UID, s.SceneID, s.PosX, s.PosY)
	}
	srv.ShajieLeave = func(uid uint32) {
		leaveCalls++
		st.SceneID, st.PosX, st.PosY = cp.ExitPos[0], cp.ExitPos[1], cp.ExitPos[2]
		st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty, st.QuestID = "", 0, "", ""
		RemoveNPCMenu(npcID) // 退本成功后撤菜单，重复点击不再触发切图/648
		if err := SavePlayer(dir, uid, st); err != nil {
			t.Fatalf("退本落盘失败: %v", err)
		}
	}

	srv.Login().sendEnterGame(sess, st, false)
	frames := drainFrames(ch, 100*time.Millisecond)
	foundNPC, foundStub := false, false
	idxNPC, idx472 := -1, -1
	for i, p := range frames {
		switch payloadPID(p) {
		case 16: // add_npc
			if len(p) >= 16 && int32(binary.LittleEndian.Uint32(p[4:8])) == npcID {
				foundNPC = true
				idxNPC = i
				if got := int32(binary.LittleEndian.Uint32(p[12:16])); got != packPos(12, 34) {
					t.Fatalf("临时 NPC 坐标=%d want packPos(12,34)=%d（必须用玩家当前坐标）", got, packPos(12, 34))
				}
			}
		case 471: // 恢复成功时不应再发固定 stub 任务
			foundStub = true
		case 472: // mission_login_finish
			idx472 = i
		}
	}
	if !foundNPC {
		t.Fatalf("重登未补临时离开 NPC id=%d；帧数=%d", npcID, len(frames))
	}
	if idx472 < 0 || idxNPC < idx472 {
		t.Fatalf("Post 帧序错误：临时 NPC@%d 必须在 472@%d 之后", idxNPC, idx472)
	}
	if foundStub {
		t.Fatal("已恢复杀劫任务链时不应再发 stub_test_mission_1")
	}
	menu, ok := MenuForNPC(npcID)
	if !ok || len(menu.Actions) == 0 || menu.Actions[0].Kind != "shajie_leave" {
		t.Fatalf("临时 NPC 菜单错误: %+v ok=%v", menu, ok)
	}

	// 点击菜单第 1 项「离开副本」→ 应回 ExitPos 且清掉内存/磁盘副本状态。
	srv.NPC().HandleClickNPC(sess, npcID)
	drainFrames(ch, 20*time.Millisecond)
	srv.NPC().HandleMenuReturn(sess, npcID, 1)
	if leaveCalls != 1 {
		t.Fatalf("退本入口触发次数=%d want 1", leaveCalls)
	}
	if st.SceneID != cp.ExitPos[0] || st.PosX != cp.ExitPos[1] || st.PosY != cp.ExitPos[2] {
		t.Fatalf("离开副本后坐标=%d(%d,%d) want %v", st.SceneID, st.PosX, st.PosY, cp.ExitPos)
	}
	saved, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatalf("读回存档失败: %v", err)
	}
	if saved.ShajieCopyName != "" || saved.ShajieStep != 0 || saved.ShajieDifficulty != "" || saved.QuestID != "" {
		t.Fatalf("退本后存档副本状态未清空: %+v", saved)
	}

	// 菜单已撤：重复点击同一实体不应再触发退本/重复 648。
	if _, ok := MenuForNPC(npcID); ok {
		t.Fatal("退本后临时 NPC 菜单应从 menuTable 删除")
	}
	srv.NPC().HandleMenuReturn(sess, npcID, 1)
	if leaveCalls != 1 {
		t.Fatalf("重复点击不应再触发退本，leaveCalls=%d", leaveCalls)
	}
}

// TestReenterSceneMsg_AfterBeforeSaveCoord 验证质量门 #2 的时序：
// after 回调在 actor goroutine 内、saveCoord 之前执行——回调里磁盘仍是旧场景，
// Apply 结束后磁盘才是新场景。
func TestReenterSceneMsg_AfterBeforeSaveCoord(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir})
	srv.World = NewWorld()
	srv.DisableNPCPush = true
	st := &PlayerState{UID: 77, Name: "n", SceneState: SceneState{SceneID: 1001, PosX: 1, PosY: 2}}
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatal(err)
	}
	sess, _, a := reloginActorSession(t, srv, st)

	afterCalled := false
	diskSceneInAfter := int32(-1)
	msg := reenterSceneMsg{
		s: srv, sess: sess, sceneID: 2202, x: 3, y: 4,
		after: func() {
			afterCalled = true
			old, err := LoadPlayer(dir, st.UID)
			if err == nil {
				diskSceneInAfter = old.SceneID
			}
		},
	}
	msg.Apply(st, a)
	if !afterCalled {
		t.Fatal("after 回调未执行")
	}
	if diskSceneInAfter != 1001 {
		t.Fatalf("after 执行时磁盘 SceneID=%d want 1001（必须在 saveCoord 之前）", diskSceneInAfter)
	}
	now, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatal(err)
	}
	if now.SceneID != 2202 || now.PosX != 3 || now.PosY != 4 {
		t.Fatalf("saveCoord 未落新坐标: %+v", now)
	}
}

// TestReenterSceneForWithAfterTimeout_NoStateWrite 验证质量门 #2 的超时路径：
// In 队列已满时只调用 onTimeout 下发 28，不执行 after、不写 State、不落盘。
func TestReenterSceneForWithAfterTimeout_NoStateWrite(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir})
	srv.World = NewWorld()
	srv.DisableNPCPush = true
	st := &PlayerState{UID: 88, Name: "n", SceneState: SceneState{SceneID: 1001, PosX: 7, PosY: 8}}
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatal(err)
	}
	_, ch, a := reloginActorSession(t, srv, st)
	a.In <- reenterSceneMsg{} // 占满 cap=1，强制 2s 投递超时

	afterCalled, timeoutCalled := false, false
	ok := srv.Login().ReenterSceneForWithAfterTimeout(st.UID, 2202, 3, 4,
		func() { afterCalled = true },
		func() {
			timeoutCalled = true
			if !srv.Login().SendEnterSceneToUID(st.UID, 2202, 3, 4) {
				t.Error("onTimeout 应能向客户端下发 28")
			}
		})
	if ok {
		t.Fatal("In 队列已满时应返回 false")
	}
	if !timeoutCalled || afterCalled {
		t.Fatalf("超时应只走 onTimeout：timeout=%v after=%v", timeoutCalled, afterCalled)
	}
	if st.SceneID != 1001 || st.PosX != 7 || st.PosY != 8 {
		t.Fatalf("超时路径跨协程写了 State: %d(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	onDisk, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.SceneID != 1001 {
		t.Fatalf("超时路径不应落盘新场景，磁盘=%d", onDisk.SceneID)
	}
	frames := drainFrames(ch, 50*time.Millisecond)
	found28 := false
	for _, p := range frames {
		if payloadPID(p) != 28 {
			continue
		}
		found28 = true
		if len(p) >= 16 {
			if got := int32(binary.LittleEndian.Uint32(p[4:8])); got != 2202 {
				t.Fatalf("28 scene=%d want 2202", got)
			}
			if got := int32(binary.LittleEndian.Uint32(p[8:12])); got != 3*16 {
				t.Fatalf("28 x=%d want %d（像素口径）", got, 3*16)
			}
		}
	}
	if !found28 {
		t.Fatal("超时兜底未向客户端下发 pid=28")
	}
}

func TestPlayerState_ShajieFieldsRoundTripAndZeroValue(t *testing.T) {
	dir := t.TempDir()
	st := &PlayerState{UID: 7, SceneState: SceneState{SceneID: 2202}, ShajieState: ShajieState{ShajieCopyName: "午门法场", ShajieStep: 2, ShajieDifficulty: "困难"}}
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatalf("SavePlayer: %v", err)
	}
	got, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}
	if got.ShajieCopyName != "午门法场" || got.ShajieStep != 2 || got.ShajieDifficulty != "困难" {
		t.Fatalf("杀劫副本字段未随 msgpack 往返: %+v", got)
	}

	// 零值存档（老档缺字段 / 不在副本中）读出来必须是零值，不被误判为副本中。
	legacy := &PlayerState{UID: 8, SceneState: SceneState{SceneID: 2202}}
	if err := SavePlayer(dir, legacy.UID, legacy); err != nil {
		t.Fatalf("SavePlayer(legacy): %v", err)
	}
	old, err := LoadPlayer(dir, legacy.UID)
	if err != nil {
		t.Fatalf("LoadPlayer(legacy): %v", err)
	}
	if old.ShajieCopyName != "" || old.ShajieStep != 0 || old.ShajieDifficulty != "" {
		t.Fatalf("零值存档被误判为副本中: %+v", old)
	}
}
