package handlers

// shajie_bdqs_optional_internal_test.go —— 冰冻岐山「可选实体 + 按人计数」回归
// （实现计划 Task 1：可选实体不阻塞节点、处理即按人累加计数，供 2100 判定）。
//
// 不写死任务 id 与坐标：节点与实体都在测试里临时构造，只验证引擎语义。

import (
	shajiepkg "fs2server/internal/shajie"
	"testing"

	"fs2server"
)

// TestShajieOptionalEntityCountsWithoutAdvancingNode：
// 冰原上的商兵/百姓都是可选实体——点掉它们只涨计数，不能把 reach 节点推走。
func TestShajieOptionalEntityCountsWithoutAdvancingNode(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("进本失败")
	}
	node := fs2server.ShajieFlowNode{
		Quest: "sj_bdqsM0012",
		Kind:  fs2server.ShajieNodeReach,
		Entities: []fs2server.ShajieFlowEntity{
			{Key: "soldier1", Name: "商兵", Action: fs2server.ShajieEntityKill, Optional: true,
				Tool: "RW01141", CountKey: "bdqs_soldier_frozen"},
			{Key: "civil1", Name: "冻僵的百姓", Action: fs2server.ShajieEntityTalk, Optional: true,
				Tool: "RW01140", CountKey: "bdqs_civil_saved"},
		},
	}
	questFinishesBefore := len(f.questFinishes)

	f.flow.clearEntity(1, node, node.Entities[0], 9001)
	st := f.w.ByUID(1).State
	if got := st.ShajieCounters["bdqs_soldier_frozen"]; got != 1 {
		t.Fatalf("商兵计数=%d want 1", got)
	}
	// 全队每人都要各自有一份（成就是按人发的）。
	if got := f.w.ByUID(2).State.ShajieCounters["bdqs_soldier_frozen"]; got != 1 {
		t.Fatalf("队友商兵计数=%d want 1", got)
	}
	// 重复点击同一实体不加计数（清实体只认第一次）。
	f.flow.clearEntity(1, node, node.Entities[0], 9001)
	if got := st.ShajieCounters["bdqs_soldier_frozen"]; got != 1 {
		t.Fatalf("重复处理后计数=%d want 1", got)
	}
	// 可选实体不得把 reach 节点推走。
	if len(f.questFinishes) != questFinishesBefore {
		t.Fatalf("可选实体推进了任务：finishes=%v", f.questFinishes)
	}

	f.flow.clearEntity(1, node, node.Entities[1], 9002)
	if got := st.ShajieCounters["bdqs_civil_saved"]; got != 1 {
		t.Fatalf("百姓计数=%d want 1", got)
	}
	if len(f.questFinishes) != questFinishesBefore {
		t.Fatalf("两名可选实体都处理完仍推进了任务：finishes=%v", f.questFinishes)
	}
}

// TestShajieOptionalEntityRequiresTool：没拿火符/水符时点不动可选实体。
func TestShajieOptionalEntityRequiresTool(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("进本失败")
	}
	ent := fs2server.ShajieFlowEntity{Tool: "RW01141", Optional: true, CountKey: "bdqs_soldier_frozen"}
	if f.flow.hasItem(1, ent.Tool) {
		t.Fatal("背包里没有水符，却判定持有")
	}
	f.w.ByUID(1).State.Items = map[string]uint32{"RW01141": 1}
	if !f.flow.hasItem(1, ent.Tool) {
		t.Fatal("给了水符仍判定不持有")
	}
}

// TestShajieCountersMinAchievement：2100 的判定口径（8 商兵 + 4 百姓都满）。
func TestShajieCountersMinAchievement(t *testing.T) {
	a := shajiepkg.ShajieAchievement{
		Trigger: shajiepkg.ShajieAchieveCountersMin,
		Counters: map[string]int32{
			"bdqs_soldier_frozen": 8,
			"bdqs_civil_saved":    4,
		},
	}
	fl := &ShajieFlow{}
	st := &fs2server.PlayerState{ShajieState: fs2server.ShajieState{ShajieCounters: map[string]int32{"bdqs_soldier_frozen": 8, "bdqs_civil_saved": 3}}}
	if fl.copyAchievementMet(a, st, "冰冻岐山") {
		t.Fatal("百姓只救 3 个，不该达成 2100")
	}
	st.ShajieCounters["bdqs_civil_saved"] = 4
	if !fl.copyAchievementMet(a, st, "冰冻岐山") {
		t.Fatal("8+4 都满，应达成 2100")
	}
	// 没有配 counters 的脏配置不算达成。
	if fl.copyAchievementMet(shajiepkg.ShajieAchievement{Trigger: shajiepkg.ShajieAchieveCountersMin}, st, "冰冻岐山") {
		t.Fatal("counters 为空时不应判定达成")
	}
}

// TestShajieFightAchievementsBdqs：2101/2102/2103 三条战斗成就。
func TestShajieFightAchievementsBdqs(t *testing.T) {
	// 2101：费仲尤浑同回合授首（多名单口径）。
	a2101 := shajiepkg.ShajieAchievement{
		Trigger: shajiepkg.ShajieAchieveUnitsSameTurnDeath,
		Units:   []string{"费仲", "尤浑"},
		Count:   2,
	}
	sameTurn := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		{Name: "费仲", Dead: true, DeathTurn: 4},
		{Name: "尤浑", Dead: true, DeathTurn: 4},
	}}
	if !fightAchievementMet(a2101, sameTurn) {
		t.Fatal("费仲尤浑同回合死，2101 应达成")
	}
	diffTurn := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		{Name: "费仲", Dead: true, DeathTurn: 3},
		{Name: "尤浑", Dead: true, DeathTurn: 5},
	}}
	if fightAchievementMet(a2101, diffTurn) {
		t.Fatal("两人不同回合死，2101 不该达成")
	}
	onlyOne := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		{Name: "费仲", Dead: true, DeathTurn: 4},
		{Name: "尤浑", Dead: false},
	}}
	if fightAchievementMet(a2101, onlyOne) {
		t.Fatal("尤浑没死，2101 不该达成")
	}

	spider := func(turn int32, dead bool) fs2server.EnemyFightStat {
		return fs2server.EnemyFightStat{Name: "小蜘蛛", Dead: dead, DeathTurn: turn}
	}
	a2102 := shajiepkg.ShajieAchievement{Trigger: shajiepkg.ShajieAchieveUnitsAllDeadWithinTurns, Unit: "小蜘蛛", Count: 6, Turns: 8}
	fast := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		spider(2, true), spider(3, true), spider(5, true), spider(6, true), spider(7, true), spider(8, true),
	}}
	if !fightAchievementMet(a2102, fast) {
		t.Fatal("6 只都在 8 回合内死了，2102 应达成")
	}
	// 有一只活到战斗结束：不算「杀死所有」。
	alive := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		spider(2, true), spider(3, true), spider(5, true), spider(6, true), spider(7, true), spider(8, true),
		spider(0, false),
	}}
	if fightAchievementMet(a2102, alive) {
		t.Fatal("还有小蜘蛛活着，2102 不该达成")
	}
	// 拖到第 9 回合：超时。
	slow := fs2server.FightResult{Win: true, Enemies: []fs2server.EnemyFightStat{
		spider(2, true), spider(3, true), spider(5, true), spider(6, true), spider(7, true), spider(9, true),
	}}
	if fightAchievementMet(a2102, slow) {
		t.Fatal("第 9 回合才杀完，2102 不该达成")
	}
	// 判负局不判。
	if fightAchievementMet(a2102, fs2server.FightResult{Win: false, Enemies: fast.Enemies}) {
		t.Fatal("判负局不该达成 2102")
	}

	a2103 := shajiepkg.ShajieAchievement{Trigger: shajiepkg.ShajieAchieveBossSoulBelow, Count: 3}
	if !fightAchievementMet(a2103, fs2server.FightResult{Win: true, SoulEnergyMax: 2}) {
		t.Fatal("怒气峰值 2，2103 应达成")
	}
	if fightAchievementMet(a2103, fs2server.FightResult{Win: true, SoulEnergyMax: 3}) {
		t.Fatal("怒气到过 3 层，2103 不该达成")
	}
}
