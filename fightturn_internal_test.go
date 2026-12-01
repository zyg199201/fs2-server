package fs2server

// fightturn_internal_test.go —— 操作者队列白盒测试（T4.1，设计 §4.4）。
// 项目还没有灵兽参战（M5 接 UnitSummon），双操作者路径用注入假灵兽单位验证：
// Ctx.RegisterAt(UnitSummon) + beginTurn 重新收集 66 列表。

import (
	"strconv"
	"testing"
	"time"
)

// injectSummon 注入一只假灵兽单位（M5 前的测试替身）：Ctx 登记 UnitSummon
// 并重新收集本回合 66 列表，断言它进入操作者列表。返回灵兽 fighter_id。
func injectSummon(t *testing.T, sess *session) int32 {
	t.Helper()
	petID := int32(100003)
	sess.battle.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	sess.battle.beginTurn()
	if !sess.battle.operatorInTurn(petID) {
		t.Fatal("灵兽登记后应进入本回合操作者列表")
	}
	t.Cleanup(func() { sess.battle.killTurnTimer() })
	return petID
}

// summonHPStub 灵兽血量测试桩：仅 HPInfo 有效（其余查询一律 ok=false），
// 供 turnOperators 的存活判定用。
type summonHPStub struct{ hp map[int32]int32 }

func (s summonHPStub) Attr(int32, string) (uint64, bool) { return 0, false }
func (s summonHPStub) HPInfo(id int32) (int32, int32, bool) {
	hp, ok := s.hp[id]
	if !ok {
		return 0, 0, false
	}
	return hp, 100, true
}
func (s summonHPStub) MPInfo(int32) (int32, int32, bool)     { return 0, 0, false }
func (s summonHPStub) Attrs(int32) (map[string]uint64, bool) { return nil, false }
func (s summonHPStub) SkillList(int32) ([]uint32, bool)      { return nil, false }

// TestTurnOperatorsFilterControlled 66 列表生成（设计 §4.4"读 Flags，被控单位
// 不在列表"+存活判定）：玩家恒在；被控（FlagNoAct）与死亡灵兽均被过滤。
// FlagNoAct 的写入归 T4.6 控制效果，此处手动置标记构造。
func TestTurnOperatorsFilterControlled(t *testing.T) {
	fs := &BattleState{PlayerUID: 1, Ctx: NewTurnCtx()}
	fs.Ctx.RegisterAt(1, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(2, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(3, UnitSummon, 1, 10)
	fs.Ctx.SetFlag(2, FlagNoAct)                                      // 被控
	fs.Ctx.SetSource(summonHPStub{hp: map[int32]int32{2: 100, 3: 0}}) // 3 死亡

	got := fs.turnOperators()
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("被控与死亡灵兽均不应出现在 66 列表，实得 %v", got)
	}
}

// TestTurnOperatorsPlayerFirstSummonAfter 66 列表顺序（设计 §4.4"玩家先、
// 灵兽后"）：多只灵兽按 fighter_id 升序排在玩家之后，列表生成确定可复现。
func TestTurnOperatorsPlayerFirstSummonAfter(t *testing.T) {
	fs := &BattleState{PlayerUID: 7, Ctx: NewTurnCtx()}
	fs.Ctx.RegisterAt(7, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(30, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(20, UnitSummon, 1, 10)

	got := fs.turnOperators()
	want := []int32{7, 20, 30}
	if len(got) != len(want) {
		t.Fatalf("66 列表应为 %v，实得 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("66 列表应为 %v（玩家先、灵兽后），实得 %v", want, got)
		}
	}
}

// TestFightTurnQueueDualOperators 双操作者主路径（任务验证项①）：玩家+灵兽
// 两条 325 集齐才结算；每条 325 缓存后发 6,op 熄角标（设计 §3.2/§4.4）；
// 20 只在回合动作末尾出现一次（设计 §4.5）。
func TestFightTurnQueueDualOperators(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	petID := injectSummon(t, sess)
	petStr := strconv.FormatInt(int64(petID), 10)

	// 只收到玩家 325：灵兽未交，不结算、不推进回合
	srv.handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 0 {
		t.Fatalf("灵兽未交指令不应结算，实得 %d 个 20", n)
	}
	if sess.battle.Turn != 1 {
		t.Fatalf("不应推进回合，实得 Turn=%d", sess.battle.Turn)
	}
	if n := countCmd(frames, "6,100002"); n != 1 {
		t.Fatalf("玩家指令缓存后应发 6,op 熄角标，实得 %d", n)
	}

	// 灵兽 325：集齐 → 结算并推进回合
	srv.handleLogin(sess, 325, buildFightPayload(petID, "attack", "attack", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	if n := countCmd(frames, "6,"+petStr); n != 1 {
		t.Fatalf("灵兽指令缓存后应发 6,op 熄角标，实得 %d", n)
	}
	if sess.battle.Turn != 2 {
		t.Fatalf("集齐后应结算并推进到回合 2，实得 Turn=%d", sess.battle.Turn)
	}
	// 两条指令各结算一次（过渡 damage 流程各 100）：5000-200
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-200 {
		t.Fatalf("双操作者应各结算一次（掉血 200），实得 hp=%d", hp)
	}
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("整回合 20 应只出现 1 次（设计 §4.5），实得 %d", n)
	}
	// 熄角标先于回合推进帧（18）：6,op 在缓存时发、18 在结算末尾发
	sixIdx, eighteenIdx := -1, -1
	for i, f := range frames {
		s := fightMsgPayload(f)
		if sixIdx < 0 && (s == "6,"+petStr || s == "6,"+petStr+",") {
			sixIdx = i
		}
		if s == "18,2" {
			eighteenIdx = i
		}
	}
	if sixIdx < 0 || eighteenIdx < 0 || sixIdx > eighteenIdx {
		t.Fatalf("6,op 应先于回合推进帧 18，实得 6@%d 18@%d", sixIdx, eighteenIdx)
	}
}

// TestFightTurnTimeoutDefenseFallback 超时兜底（任务验证项②）：操作者 30s
// 未交指令按 defense 处理（敌方伤害减半）后照常结算推进回合。测试注入短
// 阈值，不真等 30s；短阈值下结算链每回合快进，断言对回合数鲁棒：
// 每回合兜底承伤 = fightEnemyATK/2，总扣血 = (Turn-1) × 减半值。
func TestFightTurnTimeoutDefenseFallback(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	// 注入短超时并重新武装定时器
	sess.battle.TurnTimeout = 80 * time.Millisecond
	srv.armTurnFightTimer(sess)

	hp0 := sess.battle.PlayerHP
	// 轮询等待超时结算首次触发（不能用 drainFrames：它的 select 每次迭代
	// 重建 time.After，短阈值结算链的持续帧流会让它永远等不到超时）
	deadline := time.Now().Add(2 * time.Second)
	for sess.battle.Turn < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// 终止定时器链并等在途结算跑完，再读状态断言
	sess.battle.killTurnTimer()
	time.Sleep(100 * time.Millisecond)

	if sess.battle.Turn < 2 {
		t.Fatalf("超时应触发兜底结算并推进回合，实得 Turn=%d", sess.battle.Turn)
	}
	perTurn := fightEnemyATK / 2
	want := (sess.battle.Turn - 1) * perTurn
	if got := hp0 - sess.battle.PlayerHP; got != want {
		t.Fatalf("超时兜底应按 defense 减半承伤：Turn=%d 期望总扣 %d，实得 %d",
			sess.battle.Turn, want, got)
	}
	uid := int32(sess.actor.State.UID)
	if sess.battle.Ctx.HasFlag(uid, FlagDefending) {
		t.Fatal("兜底 defense 标志应在回合收尾清除，否则减伤常驻")
	}
}
