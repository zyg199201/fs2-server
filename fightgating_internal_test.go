package fs2server

// fightgating_internal_test.go —— S2-C 回合门控：多玩家（双人）门控测试。
//
// 复用 fightbroadcast_internal_test.go 的 newPartyFixture（两人参战、各自独立
// 存档、Sessions 已登记）。这里只验证「全员化」四处门控：
//   - turnOperators：两个英雄 + 各自灵兽，按 Order 升序、英雄在其灵兽前；
//   - 325 归属：替别人交指令被忽略；
//   - 324 集合：全员交齐才推进，超时兜底后只丢该 uid 的迟到 324；
//   - 超时 defense：未提交的每个 op 各自置 FlagDefending（不只队长）。

import (
	"testing"
	"time"
)

// addPartySummon 给指定玩家挂一只参战灵兽（Ctx 登记 + OpOwner + SummonFIDs +
// 实例表），返回 fighter_id。血量查询走 fs.Summons（summonByID 首选表）。
func addPartySummon(t *testing.T, f *partyFixture, owner *FightPlayer, id uint32, hp uint32) int32 {
	t.Helper()
	su := NewSummonInstance(id, 11011)
	su.HP, su.MaxHP = hp, 1000
	if f.fs.Summons == nil {
		f.fs.Summons = map[int32]*SummonInstance{}
	}
	f.fs.Summons[int32(id)] = &su
	f.fs.OpOwner[int32(id)] = owner.UID
	owner.SummonFIDs = append(owner.SummonFIDs, int32(id))
	f.fs.Ctx.RegisterAt(int32(id), UnitSummon, 1, fightSummonOrder)
	return int32(id)
}

func idxOfOp(list []int32, v int32) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

// TestTurnOperatorsAllHeroes 全员化（S2-23）：两名玩家各带一只灵兽时，
// turnOperators 必须同时包含两英雄与两灵兽；顺序按 Order 升序、且「英雄在
// 其灵兽之前」（A 的 block 在 B 之前）。
func TestTurnOperatorsAllHeroes(t *testing.T) {
	f := newPartyFixture(t)
	petA := addPartySummon(t, f, f.a, 501, 900)
	petB := addPartySummon(t, f, f.b, 502, 900)

	ops := f.fs.turnOperators()
	want := []int32{f.a.HeroFID, petA, f.b.HeroFID, petB}
	if len(ops) != len(want) {
		t.Fatalf("turnOperators=%v，期望 %v", ops, want)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("turnOperators=%v，期望 %v（Order 升序、英雄在其灵兽前）", ops, want)
		}
	}
	// 显式不变式：A 英雄 < A 灵兽 < B 英雄 < B 灵兽。
	ia, ipa, ib, ipb := idxOfOp(ops, f.a.HeroFID), idxOfOp(ops, petA),
		idxOfOp(ops, f.b.HeroFID), idxOfOp(ops, petB)
	if !(ia < ipa && ipa < ib && ib < ipb) {
		t.Fatalf("英雄/灵兽相对顺序错误：%v", ops)
	}
}

// TestPartyOpOwnership 跨玩家指令归属（S2-24）：A 替 B 的英雄交 325 被忽略，
// B 自己交才被接受。
func TestPartyOpOwnership(t *testing.T) {
	f := newPartyFixture(t)
	// 额外放一个永不提交的哨兵 op，避免 B 交完后集齐触发真实结算（本测试只
	// 关心归属校验与缓存）。
	f.fs.TurnOps = []int32{f.a.HeroFID, f.b.HeroFID, 999999}
	f.fs.TurnCmds = map[int32]FightCmd{}

	// A 冒充 B 的英雄 op（op=B 的 fid，但会话是 A）。
	f.srv.Fight().HandleFightCmd(f.sessA, buildFightPayload(f.b.HeroFID, "attack", "attack", "2", "13"))
	if _, got := f.fs.TurnCmds[f.b.HeroFID]; got {
		t.Fatal("A 替 B 交的 325 应被归属校验忽略")
	}
	if len(f.fs.TurnCmds) != 0 {
		t.Fatalf("跨玩家指令不得入队，实得 %v", f.fs.TurnCmds)
	}

	// B 自己交同一 op → 正常缓存。
	f.srv.Fight().HandleFightCmd(f.sessB, buildFightPayload(f.b.HeroFID, "attack", "attack", "2", "13"))
	if _, got := f.fs.TurnCmds[f.b.HeroFID]; !got {
		t.Fatal("B 自己交的 325 应被接受")
	}
}

// TestParty324AllCollect 324 全员集合（S2-27）：只一人发 324 不推进；两人都发
// 才推进下一回合（Turn++），且推进后记账清空。
func TestParty324AllCollect(t *testing.T) {
	f := newPartyFixture(t)
	f.fs.Turn = 1
	f.fs.TurnMu.Lock()
	f.fs.NextTurnPending = true
	f.fs.PendingFor = 1
	f.fs.DrawDoneBy = map[uint32]bool{}
	f.fs.DrawDoneEarlyBy = map[uint32]bool{}
	f.fs.TurnMu.Unlock()

	// A 单独交 324：仍差 B，不得推进。
	f.srv.Fight().HandleDrawDone(f.sessA, nil)
	f.fs.TurnMu.Lock()
	if !f.fs.NextTurnPending || f.fs.Turn.Load() != 1 {
		f.fs.TurnMu.Unlock()
		t.Fatalf("仅 A 交 324 时不应推进：pending=%v turn=%d", f.fs.NextTurnPending, f.fs.Turn.Load())
	}
	if !f.fs.DrawDoneBy[f.a.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatalf("A 的 324 应记入 DrawDoneBy：%v", f.fs.DrawDoneBy)
	}
	f.fs.TurnMu.Unlock()

	// B 补上 324：全员到齐 → 推进。
	f.srv.Fight().HandleDrawDone(f.sessB, nil)
	if f.fs.Turn.Load() != 2 {
		t.Fatalf("两人都交 324 后应推进到 Turn=2，实得 %d", f.fs.Turn.Load())
	}
	f.fs.TurnMu.Lock()
	if f.fs.NextTurnPending {
		f.fs.TurnMu.Unlock()
		t.Fatal("推进后 NextTurnPending 应复位")
	}
	if len(f.fs.DrawDoneBy) != 0 {
		f.fs.TurnMu.Unlock()
		t.Fatalf("推进后 DrawDoneBy 应清空，实得 %v", f.fs.DrawDoneBy)
	}
	f.fs.TurnMu.Unlock()
}

// TestPartyLate324Dropped 迟到 324 按 uid 丢弃（S2-28）：超时兜底推进后，只丢
// 「未交 324 的那名玩家」的迟到 324，不影响其他人，也不触发连跳。
func TestPartyLate324Dropped(t *testing.T) {
	f := newPartyFixture(t)
	f.fs.Turn = 1
	f.fs.TurnMu.Lock()
	f.fs.NextTurnPending = true
	f.fs.PendingFor = 1
	f.fs.DrawDoneBy = map[uint32]bool{f.a.UID: true} // A 已交，B 未交
	f.fs.DrawDoneEarlyBy = map[uint32]bool{}
	f.fs.TurnMu.Unlock()

	// 模拟超时兜底：只标记未交的 B，并推进到 2。
	f.srv.Fight().beginNextTurnIfPending(f.sessA, f.fs, 1)
	if f.fs.Turn.Load() != 2 {
		t.Fatalf("超时兜底应推进到 Turn=2，实得 %d", f.fs.Turn.Load())
	}
	f.fs.TurnMu.Lock()
	if !f.fs.IgnoreDrawDoneFor[f.b.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatalf("未交 324 的 B 应被标记丢弃迟到包：%v", f.fs.IgnoreDrawDoneFor)
	}
	if f.fs.IgnoreDrawDoneFor[f.a.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatal("已交 324 的 A 不应被标记丢弃")
	}
	f.fs.TurnMu.Unlock()

	// B 的迟到 324 被丢弃：不推进、不记为早到。
	f.srv.Fight().HandleDrawDone(f.sessB, nil)
	if f.fs.Turn.Load() != 2 {
		t.Fatalf("迟到 324 不应再次推进，Turn=%d", f.fs.Turn.Load())
	}
	f.fs.TurnMu.Lock()
	if f.fs.DrawDoneEarlyBy[f.b.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatal("B 的迟到 324 不应被记为早到")
	}
	if f.fs.IgnoreDrawDoneFor[f.b.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatal("丢弃一次后应清除 IgnoreDrawDoneFor[B]")
	}
	f.fs.TurnMu.Unlock()

	// A 的 324 不被误伤：正常记为早到（非 pending 分支）。
	f.srv.Fight().HandleDrawDone(f.sessA, nil)
	f.fs.TurnMu.Lock()
	if !f.fs.DrawDoneEarlyBy[f.a.UID] {
		f.fs.TurnMu.Unlock()
		t.Fatalf("A 的 324 应正常记为早到：%v", f.fs.DrawDoneEarlyBy)
	}
	f.fs.TurnMu.Unlock()
}

// TestPartyTimeoutDefends 超时兜底按 op 全部置 defense（S2-26）：TurnOps 里
// 每个未提交的操作者各自置 FlagDefending（不只队长）。
//
// 观察窗口：敌方全灭时 settleTurn 在「清防御标志」之前就 FinishFight 返回，
// 因此 defense 标志此刻仍可断言（正常回合收尾会清掉）。
func TestPartyTimeoutDefends(t *testing.T) {
	f := newPartyFixture(t)
	f.fs.FinishDelay = time.Millisecond
	f.fs.TickGapDelay = time.Millisecond
	f.fs.TurnOps = []int32{f.a.HeroFID, f.b.HeroFID}
	f.fs.TurnCmds = map[int32]FightCmd{} // 全员未提交
	f.fs.Enemies[0].HP = 0               // 敌方全灭：在清旗标前收场

	f.srv.Fight().maybeSettleTurn(f.fs, true)

	for name, fid := range map[string]int32{"A 英雄": f.a.HeroFID, "B 英雄": f.b.HeroFID} {
		if !f.fs.Ctx.HasFlag(fid, FlagDefending) {
			t.Fatalf("%s（fid=%d）超时未提交，应置 FlagDefending", name, fid)
		}
	}
	// 收场演绎 goroutine 用短阈值触发，排空帧避免残留写管道。
	drainFrames(f.chA, 20*time.Millisecond)
	drainFrames(f.chB, 20*time.Millisecond)
}

// ---------- S2-D 目标池与胜负 ----------

// TestEnemyTargetsAnyHero S2-30：敌方目标池必须覆盖全部存活英雄（不止队长）。
// 两名英雄都存活时，多次随机选目标应能命中第二个英雄；某英雄阵亡后应从候选池剔除。
func TestEnemyTargetsAnyHero(t *testing.T) {
	f := newPartyFixture(t)
	enemy := f.fs.Enemies[0].ID

	seen := map[int32]bool{}
	for i := 0; i < 300; i++ {
		seen[f.srv.Fight().enemyPickTarget(f.fs, enemy)] = true
	}
	if !seen[f.a.HeroFID] || !seen[f.b.HeroFID] {
		t.Fatalf("存活英雄应都进入候选池：命中集合=%v（期望含 %d、%d）",
			seen, f.a.HeroFID, f.b.HeroFID)
	}

	// B 阵亡 → 候选池只剩 A（存活英雄过滤）。
	f.b.HP = 0
	for i := 0; i < 300; i++ {
		if got := f.srv.Fight().enemyPickTarget(f.fs, enemy); got != f.a.HeroFID {
			t.Fatalf("B 阵亡后目标应恒为存活英雄 A=%d，实得 %d", f.a.HeroFID, got)
		}
	}
}

// TestEnemyDefendPerTarget S2-31：防御减半按「本怪实际打到的目标」判定，而非队长。
// 用嘲讽（TauntBy）把单只怪强制指向固定目标以获得确定性：打带防御的 A 伤害减半，
// 打没有防御的 B 全额。同时断言未被打的一方不掉血。
func TestEnemyDefendPerTarget(t *testing.T) {
	f := newPartyFixture(t)
	tables := mustFightTables(t)
	enemy := f.fs.Enemies[0].ID

	fullMin := int32(float64(fightEnemyATK) * enemyDmgMin)
	fullMax := int32(float64(fightEnemyATK) * enemyDmgMax)

	// 打 A（A 置 FlagDefending）：伤害减半，B 不受伤。
	f.fs.Ctx.SetTaunt(f.a.HeroFID, enemy)
	f.fs.Ctx.SetFlag(f.a.HeroFID, FlagDefending)
	hpA0, hpB0 := f.a.HP, f.b.HP
	if plans := f.srv.Fight().enemyTurn(f.sessA, tables); len(plans) != 1 {
		t.Fatalf("单怪应 1 条计划，实得 %d", len(plans))
	}
	lostA := hpA0 - f.a.HP
	if got := hpB0 - f.b.HP; got != 0 {
		t.Fatalf("怪被嘲讽打 A，B 不应掉血，实得 %d", got)
	}
	if lostA < fullMin/2 || lostA > fullMax/2 {
		t.Fatalf("打带防御的 A 伤害应减半 [%d,%d]，实得 %d", fullMin/2, fullMax/2, lostA)
	}

	// 打 B（B 无防御）：全额，A 不受伤。
	f.fs.Ctx.ClearTaunt(enemy)
	f.fs.Ctx.SetTaunt(f.b.HeroFID, enemy)
	f.fs.Ctx.ClearFlag(f.a.HeroFID, FlagDefending)
	hpA1, hpB1 := f.a.HP, f.b.HP
	if plans := f.srv.Fight().enemyTurn(f.sessA, tables); len(plans) != 1 {
		t.Fatalf("单怪应 1 条计划，实得 %d", len(plans))
	}
	lostB := hpB1 - f.b.HP
	if got := hpA1 - f.a.HP; got != 0 {
		t.Fatalf("怪被嘲讽打 B，A 不应掉血，实得 %d", got)
	}
	if lostB < fullMin || lostB > fullMax {
		t.Fatalf("打无防御的 B 伤害应全额 [%d,%d]，实得 %d", fullMin, fullMax, lostB)
	}
}

// TestAllHeroesDeadOnlyWhenEveryoneDown S2-32：全灭判定只在所有参战英雄都倒下时成立。
func TestAllHeroesDeadOnlyWhenEveryoneDown(t *testing.T) {
	f := newPartyFixture(t)
	if f.fs.allHeroesDead() {
		t.Fatal("两人都存活时不应全灭")
	}
	f.a.HP = 0
	if f.fs.allHeroesDead() {
		t.Fatal("仅 A 阵亡、B 仍存活时不应全灭")
	}
	if alive := f.fs.aliveHeroes(); len(alive) != 1 || alive[0] != f.b.HeroFID {
		t.Fatalf("仅 B 存活时 aliveHeroes 应为 [%d]，实得 %v", f.b.HeroFID, alive)
	}
	f.b.HP = 0
	if !f.fs.allHeroesDead() {
		t.Fatal("两名英雄都阵亡时应判定全灭")
	}
}
