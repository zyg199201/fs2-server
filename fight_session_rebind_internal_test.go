package fs2server

// fight_session_rebind_internal_test.go —— P0 阻断修复的回归测试：
//   B-1 顶号后战斗帧必须投到新连接；
//   B-2 掉线不得永久杀死共享战斗的回合定时器；
//   M-3 旧连接的注销不得删掉新连接。

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// TestRebindSessionMovesBattleFramesToNewConnection：顶号重绑后，
// fs.Sessions[uid] 指向新连接，sendBattleTo 不再投给旧连接。
func TestRebindSessionMovesBattleFramesToNewConnection(t *testing.T) {
	srv := NewServer(nil)
	oldSess, oldCh := captureSession(t, srv)
	newSess, newCh := captureSession(t, srv)

	const uid = uint32(300001)
	fs := &BattleState{Active: true, Turn: 1, Sessions: map[uint32]*session{}}
	fs.bindSession(uid, oldSess)

	payload := []byte("15,300001,iHpPercent,100")
	srv.Fight().sendBattleTo(fs, uid, payload)
	select {
	case <-oldCh:
	case <-time.After(time.Second):
		t.Fatal("重绑前旧连接未收到帧，测试基线不成立")
	}

	if !fs.rebindSession(uid, newSess) {
		t.Fatal("Active 战斗的 rebindSession 应返回 true")
	}
	if got := fs.sessionOf(uid); got != newSess {
		t.Fatalf("重绑后 sessionOf=%p want=%p", got, newSess)
	}

	srv.Fight().sendBattleTo(fs, uid, payload)
	select {
	case <-newCh:
	case <-time.After(time.Second):
		t.Fatal("重绑后新连接未收到战斗帧")
	}
	select {
	case <-oldCh:
		t.Fatal("重绑后旧连接仍收到战斗帧")
	case <-time.After(100 * time.Millisecond):
	}
}

// TestRebindSessionSkippedAfterFinish：已收场的战斗不再迁移会话，
// 收场帧走 byUID 兜底，避免把收场状态挂到新连接上。
func TestRebindSessionSkippedAfterFinish(t *testing.T) {
	srv := NewServer(nil)
	oldSess, _ := captureSession(t, srv)
	newSess, _ := captureSession(t, srv)

	const uid = uint32(300002)
	fs := &BattleState{Active: true, Turn: 1, Sessions: map[uint32]*session{}}
	fs.bindSession(uid, oldSess)
	fs.Finishing = true

	if fs.rebindSession(uid, newSess) {
		t.Fatal("Finishing 战斗不应迁移会话")
	}
	if got := fs.sessionOf(uid); got != oldSess {
		t.Fatalf("收场后会话被改写：got=%p want=%p", got, oldSess)
	}
}

// TestSendBattleToFallsBackWhenRegisteredSessionClosed：登记表里的会话
// 已关闭时，sendBattleTo 继续走 byUID 兜底，而不是把帧投进死连接。
func TestSendBattleToFallsBackWhenRegisteredSessionClosed(t *testing.T) {
	srv := NewServer(nil)
	oldSess, _ := captureSession(t, srv)
	newSess, newCh := captureSession(t, srv)

	const uid = uint32(300003)
	fs := &BattleState{Active: true, Turn: 1, Sessions: map[uint32]*session{}}
	fs.bindSession(uid, oldSess)
	oldSess.closed.Store(true)
	srv.registerSession(uid, newSess)

	srv.Fight().sendBattleTo(fs, uid, []byte("6,300003"))
	select {
	case <-newCh:
	case <-time.After(time.Second):
		t.Fatal("陈旧会话未回落到 byUID 新连接")
	}
}

// TestUnregisterSessionKeepsNewOwner：旧连接的迟到 logout 不得删掉新连接。
func TestUnregisterSessionKeepsNewOwner(t *testing.T) {
	srv := NewServer(nil)
	const uid = uint32(300004)

	oldSess := &session{}
	fresh := &session{}
	srv.registerSession(uid, oldSess)
	srv.registerSession(uid, fresh)

	srv.unregisterSession(uid, oldSess)
	if got := srv.lookupSession(uid); got != fresh {
		t.Fatalf("旧连接注销删掉了新连接：got=%p want=%p", got, fresh)
	}

	srv.unregisterSession(uid, fresh)
	if got := srv.lookupSession(uid); got != nil {
		t.Fatalf("当前属主注销后仍残留 %p", got)
	}
}

// TestLogoutKeepsSharedTurnTimer：多人战斗里一名玩家掉线，战斗仍 Active，
// 不得永久置位 TurnTimerKilled（否则剩余玩家的回合超时被一起杀死）。
func TestLogoutKeepsSharedTurnTimer(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 310001, Name: "掉线者"}
	sess := newTestSession(s, 1)
	s.Login().spawnActor(sess, st)

	fs := &BattleState{Active: true, Turn: 1, Sessions: map[uint32]*session{}}
	fs.bindSession(st.UID, sess)
	sess.battle = fs

	s.Login().logout(sess)
	if fs.TurnTimerKilled {
		t.Fatal("战斗仍 Active 时掉线杀死了共享回合定时器")
	}
	if sess.battle != nil {
		t.Fatal("logout 未清 sess.battle")
	}
}

// TestLogoutKillsTimerAfterFightEnded：战斗已收场（Finishing）时，
// logout 可以安全终止定时器链。
func TestLogoutKillsTimerAfterFightEnded(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 310002, Name: "收场后下线"}
	sess := newTestSession(s, 2)
	s.Login().spawnActor(sess, st)

	fs := &BattleState{Active: false, Finishing: true, Turn: 1, Sessions: map[uint32]*session{}}
	fs.bindSession(st.UID, sess)
	sess.battle = fs

	s.Login().logout(sess)
	if !fs.TurnTimerKilled {
		t.Fatal("收场后 logout 未终止定时器链")
	}
}
