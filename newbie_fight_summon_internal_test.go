package fs2server

// newbie_fight_summon_internal_test.go —— M005 收服灵宠改版回归测试
//（2026-12-11 用户口径：战前升 6 级、随机刺灵/小狐狸精、NPC/战斗/发放三处一致）。

import (
	summonpkg "fs2server/internal/summon"
	"testing"
)

// TestNewbieFightSummonRoll stage5 spawn 后应掷定 typeid 且在候选池内，
// 形象 resid 合法（刺灵 22001 / 小狐狸精 22003），并且掷定后不再变化。
func TestNewbieFightSummonRoll(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 5
	st.NewbieStep = 1
	st.SceneID = 1001

	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().newbieSpawnScene(sess, st)

	tid := st.NewbieFightSummon
	if tid != 11011 && tid != 22011 {
		t.Fatalf("spawn 后 typeid 应掷定为 11011/22011，实得 %d", tid)
	}
	resid := summonpkg.SummonResid(tid)
	if resid != 22001 && resid != 22003 {
		t.Fatalf("typeid=%d 的形象 resid=%d 不合法", tid, resid)
	}
	// 二次调用不应重掷
	if again := newbieFightSummonTypeID(st); again != tid {
		t.Fatalf("typeid 应保持一致，实得 %d want %d", again, tid)
	}
	_ = ch
}

// TestNewbieForceLevelAtStage5 M004 完成推进到 M005 时，等级应被提到 6 级
// （属性成长走 growLevelAttrs，ExpNext 同步校正）。
func TestNewbieForceLevelAtStage5(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 4
	st.NewbieStep = 2 // M004 最后一步（talk 汉文）
	st.Level = 5
	st.SceneID = 1001

	srv := NewServer(nil)
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().newbieAdvance(sess, st)

	if st.NewbieStage != 5 {
		t.Fatalf("应推进到 M005，实得 stage=%d", st.NewbieStage)
	}
	if st.Level < 6 {
		t.Fatalf("进入 M005 应至少 6 级，实得 %d", st.Level)
	}
	if st.ExpNext != ExpNextForLevel(st.Level) {
		t.Fatalf("ExpNext 未按新等级校正: %d want %d", st.ExpNext, ExpNextForLevel(st.Level))
	}
	// 已 >=6 级的玩家不应被降级/改动
	st2 := newEscortTestState(2)
	st2.NewbieStage = 4
	st2.NewbieStep = 2
	st2.Level = 9
	st2.SceneID = 1001
	sess2, _ := captureSession(t, srv)
	sess2.actor = &PlayerActor{UID: st2.UID, State: st2}
	srv.newbie().newbieAdvance(sess2, st2)
	if st2.NewbieStage == 5 && st2.Level != 9 {
		t.Fatalf("9 级玩家进入 M005 不应被改级，实得 %d", st2.Level)
	}
	_ = ch
}

// TestNewbieGrantFightSummon 战斗胜利发放：入包实例 typeid 与收服时掷定的
// 一致，Pos 追加在末尾，实例 id 不与既有冲突。
func TestNewbieGrantFightSummon(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieFightSummon = 22011 // 小狐狸精
	before := len(st.Summons)

	srv := NewServer(nil)
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}

	srv.newbie().grantNewbieFightSummon(sess, st)

	if len(st.Summons) != before+1 {
		t.Fatalf("应新增 1 只灵兽，%d → %d", before, len(st.Summons))
	}
	got := st.Summons[len(st.Summons)-1]
	if got.TypeID != 22011 {
		t.Fatalf("新灵兽 typeid=%d want 22011", got.TypeID)
	}
	if got.Pos != int32(len(st.Summons)) {
		t.Fatalf("Pos=%d want %d", got.Pos, len(st.Summons))
	}
	for _, su := range st.Summons[:len(st.Summons)-1] {
		if su.SummonID == got.SummonID {
			t.Fatalf("实例 id %d 与既有灵兽冲突", got.SummonID)
		}
	}
	if summonpkg.SummonProp(22011).Name != "小狐狸精" {
		t.Fatalf("图鉴名不符: %q", summonpkg.SummonProp(22011).Name)
	}
}
