package fs2server

// shajie_egg_internal_test.go —— 蛛卵定时孵化回归（冰冻岐山蜘蛛精战）。
//
// 口径（设计 §7.5）：第 3 回合起每 3 回合孵一次，每卵 2 只小蜘蛛，
// 场上小蜘蛛上限 12；同一只卵只孵一次；孵完卵自己退场，否则它永远是
// 「必须击杀」，战斗收不掉。

import (
	fightpkg "fs2server/internal/fight"
	"testing"
)

// newEggBattle 造一场「蜘蛛精 + 若干蛛卵」的战斗。
func newEggBattle(t *testing.T, eggs int32, limit int32) (*Server, *BattleState, *session, []int32) {
	t.Helper()
	srv := newFinalServer()
	sess, _, st := newFinalSession(t, srv, 700601)
	boss := &FightEnemy{ID: 900101, Name: "蜘蛛精", HP: 100000, MaxHP: 100000, Order: 13, IsBoss: true}
	enemies := []*FightEnemy{boss}
	eggIDs := []int32{}
	for i := int32(0); i < eggs; i++ {
		id := int32(900201 + i*10)
		egg := &FightEnemy{
			ID: id, Name: "蛛卵", HP: 5000, MaxHP: 5000, Order: 22 + i,
			HatchTurns: 3, HatchLimit: limit,
			HatchUnits: []HatchUnitSpec{
				{Name: "小蜘蛛", Shape: 23004, HP: 738, Order: 24 + i*2, Skill: ""},
				{Name: "小蜘蛛", Shape: 23004, HP: 738, Order: 25 + i*2, Skill: ""},
			},
		}
		enemies = append(enemies, egg)
		eggIDs = append(eggIDs, id)
	}
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	t.Cleanup(func() { fs.killTurnTimer() })
	return srv, fs, sess, eggIDs
}

func countAlive(fs *BattleState, name string) int {
	n := 0
	for _, e := range fs.Enemies {
		if e != nil && e.HP > 0 && e.Name == name {
			n++
		}
	}
	return n
}

// TestEggHatchesOnThirdTurn：第 2 回合不孵，第 3 回合孵出 2 只，且只孵一次。
func TestEggHatchesOnThirdTurn(t *testing.T) {
	srv, fs, sess, eggIDs := newEggBattle(t, 1, 12)
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗资源表: %v", err)
	}

	fs.Turn.Store(2)
	srv.Fight().hatchEggs(sess, tables)
	if got := countAlive(fs, "小蜘蛛"); got != 0 {
		t.Fatalf("第 2 回合就孵出了 %d 只小蜘蛛", got)
	}
	if fs.enemyByID(eggIDs[0]) == nil || fs.enemyByID(eggIDs[0]).HP <= 0 {
		t.Fatal("第 2 回合卵就消失了")
	}

	fs.Turn.Store(3)
	srv.Fight().hatchEggs(sess, tables)
	if got := countAlive(fs, "小蜘蛛"); got != 2 {
		t.Fatalf("第 3 回合小蜘蛛=%d want 2", got)
	}
	// 卵退场：HP 清零 + 记已孵。
	egg := fs.enemyByID(eggIDs[0])
	if egg == nil {
		t.Fatal("卵从编成里丢了（应保留记录、只清血）")
	}
	if egg.HP > 0 {
		t.Fatal("孵化后卵还在场（它会被当成必须击杀，战斗收不掉）")
	}
	if fs.Hatched[eggIDs[0]] != 3 {
		t.Fatalf("Hatched=%v want 3", fs.Hatched)
	}

	// 第 6 回合不再重复孵同一只卵。
	fs.Turn.Store(6)
	srv.Fight().hatchEggs(sess, tables)
	if got := countAlive(fs, "小蜘蛛"); got != 2 {
		t.Fatalf("同一只卵孵了两次：小蜘蛛=%d want 2", got)
	}
}

// TestEggHatchLimit：场上满额时本轮不生，也不消耗「这卵已孵」的名额。
func TestEggHatchLimit(t *testing.T) {
	srv, fs, sess, _ := newEggBattle(t, 2, 2)
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗资源表: %v", err)
	}
	fs.Turn.Store(3)
	srv.Fight().hatchEggs(sess, tables)
	if got := countAlive(fs, "小蜘蛛"); got != 2 {
		t.Fatalf("上限 2，却孵出 %d 只", got)
	}
	// 第二只卵这一轮没生，第 6 回合场上清空后应该补上。
	for _, e := range fs.Enemies {
		if e != nil && e.Name == "小蜘蛛" {
			e.HP = 0
		}
	}
	fs.Turn.Store(6)
	srv.Fight().hatchEggs(sess, tables)
	if got := countAlive(fs, "小蜘蛛"); got != 2 {
		t.Fatalf("清场后第二只卵没补生：小蜘蛛=%d want 2", got)
	}
}

// TestEggNoHatchWithoutTurn：没配 hatch_turns 的单位永远不孵（零值路径）。
func TestEggNoHatchWithoutTurn(t *testing.T) {
	srv := newFinalServer()
	sess, _, st := newFinalSession(t, srv, 700602)
	plain := &FightEnemy{ID: 900301, Name: "普通小怪", HP: 1000, MaxHP: 1000, Order: 13}
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, []*FightEnemy{plain}, FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	t.Cleanup(func() { fs.killTurnTimer() })
	fs.Turn.Store(3)
	srv.Fight().hatchEggs(sess, nil)
	if got := len(fs.Enemies); got != 1 {
		t.Fatalf("普通战斗凭空多出单位：%d", got)
	}
}
