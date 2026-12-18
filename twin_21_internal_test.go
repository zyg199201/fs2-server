package fs2server

// twin_21_internal_test.go —— 无极玄关第 21 层「同生共死」收场卡死。
//
// 真机现象（uid=100008，2026-12-08 08:59:43 开始挑战第 21 层）：
// 玩家用挽歌 1410802 一次打死全部敌人，但战斗既不胜利也不失败，最后掉线。

import (
	fightpkg "fs2server/internal/fight"
	"testing"
	"time"
)

// buildTwinBattle 造一场「4 敌 + 第 21 层真实机制」的玄关战斗。
func buildTwinBattle(t *testing.T) (*Server, *session, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := fightSession(t, srv)
	st := sess.actor.State
	st.Summons = nil
	st.FightSummonID = 0
	srv.DrawDoneWait = 10 * time.Second

	enemies := []*FightEnemy{
		{ID: 101, Name: "妖狐", HP: 100, MaxHP: 100, MP: 50, MaxMP: 50, Order: 8},
		{ID: 102, Name: "妖狐", HP: 100, MaxHP: 100, MP: 50, MaxMP: 50, Order: 12},
		{ID: 103, Name: "骷髅兵", HP: 100, MaxHP: 100, MP: 50, MaxMP: 50, Order: 13},
		{ID: 104, Name: "骷髅兵", HP: 100, MaxHP: 100, MP: 50, MaxMP: 50, Order: 14},
	}
	srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{})
	fs := sess.battle
	fs.Ctx.Mech = newXuanGuanMechRuntime(21, fs.Enemies)
	return srv, sess, fs
}

// TestTwin21MechanicSelected 钉住"第 21 层确实是同生共死"这个前提。
func TestTwin21MechanicSelected(t *testing.T) {
	_, _, fs := buildTwinBattle(t)
	m := fs.Ctx.Mech
	if m == nil || !m.has("twin") {
		t.Fatalf("第 21 层应选中 twin，实得 %+v", m)
	}
	if len(m.twinIDs) != 2 {
		t.Fatalf("twin 应绑定 2 只怪，实得 %v", m.twinIDs)
	}
	t.Logf("第21层 twin 绑定 %v", m.twinIDs)
}

// TestTwin21AoeAllDead 核心：挽歌一次打死**全部 4 只**（含 twin 两只同组），
// 战斗必须收场。这是用户口述的真实操作。
func TestTwin21AoeAllDead(t *testing.T) {
	srv, sess, fs := buildTwinBattle(t)
	m := fs.Ctx.Mech
	t.Logf("twin 绑定 %v", m.twinIDs)

	// 构造一条"全部 4 只同组致死"的 CastPlan（挽歌 AOE）。
	rows := make([]EffectRow, 0, len(fs.Enemies))
	dies := make([]int32, 0, len(fs.Enemies))
	for _, e := range fs.Enemies {
		rows = append(rows, EffectRow{Target: e.ID, Value: -9999, Kind: "hp", Hit: true})
		dies = append(dies, e.ID)
	}
	plan := &CastPlan{
		CasterID: int32(uint32(100002)),
		SkillID:  "1410802",
		Groups:   []ActionGroup{{Rows: rows, Dies: dies}},
	}
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	ok := srv.Fight().castPlan(sess, plan, tables)
	t.Logf("castPlan 返回=%v", ok)

	for _, e := range fs.Enemies {
		t.Logf("敌 %d HP=%d/%d DeathTurn=%d", e.ID, e.HP, e.MaxHP, e.DeathTurn)
	}
	if m := fs.Ctx.Mech; m != nil {
		t.Logf("twinRevives=%v", m.twinRevives)
	}
	finished := fs.Finishing
	t.Logf("castPlan 后 Finishing=%v", finished)
	if !finished {
		// 再跑一次胜利判定，看是否只是时机问题
		if srv.Fight().checkVictory(sess, fs, tables) {
			t.Fatalf("Victory 判定能过但 castPlan 内没有触发收场（收场时机缺陷）")
		}
		alive := 0
		for _, e := range fs.Enemies {
			if e.HP > 0 {
				alive++
			}
		}
		t.Fatalf("缺陷复现：敌方存活=%d（共%d），战斗未结束", alive, len(fs.Enemies))
	}
}

// TestTwin21CanFinishIgnoresTwin 单独验证 canFinish 对 twin 的判定。
func TestTwin21CanFinishIgnoresTwin(t *testing.T) {
	_, _, fs := buildTwinBattle(t)
	m := fs.Ctx.Mech
	for _, e := range fs.Enemies {
		e.HP = 0
	}
	if !m.canFinish(fs) {
		t.Fatal("canFinish 在敌方全灭时应允许收场")
	}
	t.Log("canFinish 对双全灭返回 true（说明卡死点不在 canFinish）")
}

// TestTwin21SingleKillSchedulesRevive 反面约束：只打死 twin 其中一只时，
// 必须登记待复活（用户口径：回合结束后复活，而不是死亡当刻立即回血）。
func TestTwin21SingleKillSchedulesRevive(t *testing.T) {
	srv, sess, fs := buildTwinBattle(t)
	m := fs.Ctx.Mech
	id := m.twinIDs[0]
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	plan := &CastPlan{
		CasterID: 100002,
		SkillID:  "1410802",
		Groups: []ActionGroup{{
			Rows: []EffectRow{{Target: id, Value: -9999, Kind: "hp", Hit: true}},
			Dies: []int32{id},
		}},
	}
	srv.Fight().castPlan(sess, plan, tables)
	// 死亡当刻不立即回血（复活延后到回合末）
	if hp := fs.enemyByID(id).HP; hp > 0 {
		t.Fatalf("复活应延后到回合末，此刻不该恢复：HP=%d", hp)
	}
	if _, queued := m.twinPending[id]; !queued {
		t.Fatalf("未登记待复活：%v", m.twinPending)
	}
	if fs.Finishing {
		t.Fatal("仍可复活时不该收场")
	}
	t.Logf("已登记待复活：id=%d revives=%d", id, m.twinRevives[id])
}
