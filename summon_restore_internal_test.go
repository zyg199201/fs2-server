package fs2server

// summon_restore_internal_test.go —— 收场灵兽恢复回归（2026-12-08 用户口径）。
//
// 两条验收：
//  1. 战斗结束把参战玩家的**所有**灵兽回满血蓝，而不是只回满战斗上下文里
//     登记过的那只——换宠时原宠已被 unregisterSummonUnit 摘出 Ctx，未参战
//     宠从未登记，旧实现这两类都擦不到（战死原宠 HP=0 永久残留）。
//  2. 出战指针保持「战前选择」：战斗中换宠不改写 FightSummonID。

import (
	"testing"
	"time"
)

func TestFinishFightRestoresAllSummons(t *testing.T) {
	srv := newFinalServer()
	sess, ch, st := newFinalSession(t, srv, 304101)
	drainFrames(ch, 20*time.Millisecond)

	onField := NewSummonInstance(30410101, 11011)
	swappedOut := NewSummonInstance(30410102, 11011)
	idle := NewSummonInstance(30410103, 11011)
	// 被换下的原宠：已战死（旧实现永久残留 0 血）
	swappedOut.HP, swappedOut.MP = 0, 0
	// 从未上场的灵兽：残血
	idle.HP, idle.MP = idle.MaxHP/10, idle.MaxMP/10

	st.Summons = []SummonInstance{onField, swappedOut, idle}
	st.FightSummonID = onField.SummonID

	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	defer fs.killTurnTimer()

	if _, ok := fs.Ctx.UnitOf(int32(swappedOut.SummonID)); ok {
		t.Fatalf("战前选择的是 %d，%d 不该登记进战斗", onField.SummonID, swappedOut.SummonID)
	}

	// 模拟一次换宠：原出战宠被摘出战斗上下文（收场时它已不在 Ctx 里）。
	fs.unregisterSummonUnit(fs.playerOfUID(st.UID), int32(onField.SummonID))
	if _, ok := fs.Ctx.UnitOf(int32(onField.SummonID)); ok {
		t.Fatal("换宠后原宠应已摘出 Ctx")
	}

	srv.Fight().FinishFight(sess.battle, sess, true)

	for i := range st.Summons {
		su := &st.Summons[i]
		if su.HP != su.MaxHP || su.MP != su.MaxMP {
			t.Fatalf("灵兽 %d 收场未回满：hp=%d/%d mp=%d/%d",
				su.SummonID, su.HP, su.MaxHP, su.MP, su.MaxMP)
		}
	}
	if st.FightSummonID != onField.SummonID {
		t.Fatalf("出战指针应保持战前选择 %d，实得 %d", onField.SummonID, st.FightSummonID)
	}
}
