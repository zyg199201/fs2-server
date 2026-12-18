package fs2server

// fight_entry_guard_internal_test.go —— P2 会话/收场一致性的回归测试：
//   C-9  FinishFight 只收调用方传入的 fs，不再二次解析 sess.battle；
//   C-10 重复入场被拒；IsInBattle 以战斗登记表为准；
//   M-5  整场超时兜底能强制收场。

import (
	"testing"
	"time"
)

// TestFinishFightUsesPassedBattle：sess.battle 指向 B，但调用方要收 A 时，
// 只能收 A，不能把 B 一起收掉。
func TestFinishFightUsesPassedBattle(t *testing.T) {
	srv := NewServer(nil)
	sess, _ := captureSession(t, srv)

	mk := func() *BattleState {
		return &BattleState{
			Active: true, Turn: 1,
			Players:  map[uint32]*FightPlayer{},
			Sessions: map[uint32]*session{},
			Ctx:      NewTurnCtx(),
		}
	}
	a, b := mk(), mk()
	sess.battle = b

	srv.Fight().FinishFight(a, sess, false)
	if !a.Finishing {
		t.Fatal("传入的 fs 未被收场")
	}
	if b.Finishing {
		t.Fatal("sess.battle 指向的另一场被误收")
	}
}

// TestStartPartyFightRejectsDoubleEntry：已在战斗中时重复入场必须返回 nil，
// 收场后 IsInBattle 归 false。
func TestStartPartyFightRejectsDoubleEntry(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	sess, ch := fightSession(t, srv)
	drainFrames(ch, 20*time.Millisecond)

	uid := int32(sess.actor.State.UID)
	fs := srv.Fight().StartPartyFight(sess, []int32{uid}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("首次入场失败")
	}
	drainFrames(ch, 30*time.Millisecond)

	if !srv.IsInBattle(uint32(uid)) {
		t.Fatal("开战后 IsInBattle 应为 true")
	}
	if again := srv.Fight().StartPartyFight(sess, []int32{uid}, buildFightEnemies(false), FightOpts{}); again != nil {
		t.Fatal("重复入场应被拒绝")
	}

	srv.Fight().FinishFight(fs, sess, false)
	if srv.IsInBattle(uint32(uid)) {
		t.Fatal("收场后 IsInBattle 应为 false")
	}
}

// TestBattleTimeoutForceFinishes：整场兜底定时器到期后强制收场，
// 不再出现"既不发指令也不超时"的永久卡死。
func TestBattleTimeoutForceFinishes(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.FightMaxDuration = 40 * time.Millisecond
	sess, ch := fightSession(t, srv)

	srv.Fight().StartFight(sess, false)
	drainFrames(ch, 20*time.Millisecond)
	fs := sess.battle
	if fs == nil {
		t.Fatal("开战失败")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fs.Finishing {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("整场超时未触发收场")
}
