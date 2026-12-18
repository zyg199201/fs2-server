package fs2server

import (
	"strings"
	"testing"
	"time"
)

// fight_turnabort_internal_test.go —— 团灭后不得再开新回合（2026-12-14 真机取证）。
//
// 证据：replay/100003/战斗录像100003-2026-12-14-07-58-07.fsrep 第 4 桶——
//   7 施法开始 1110101 → 一条群体伤害把 100003/100008 各打 7545 →
//   两人 50,die + 82 死亡离场 →
//   紧接着 66 可操作列表 / 18 当前回合 / 19 回合开始 / 16 等待指令 60。
// 玩家双亡后服务端仍开了新回合并等满 60 秒（客户端表现「团灭了一直读秒」），
// 新回合里法宝和尸体还各动了一次才 0 战斗立即结束。
//
// 修复：beginNextTurn 在 Turn++ 之前兜一次全灭，发现全灭直接 FinishFight 收场。
// 本测试守这一条：全灭时回合号不动、18/19/16 一帧不发、战斗已收场。

// TestBeginNextTurnAbortsOnAllHeroesDead 全灭后推进回合 → 必须收场且不发回合开场帧。
func TestBeginNextTurnAbortsOnAllHeroesDead(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	// 全员阵亡（fixture 只有一个英雄）。
	for _, p := range fs.Players {
		p.HP = 0
	}
	fs.Ctx.SetSource(fs)
	drainFrames(ch, 50*time.Millisecond)

	armedFor := fs.Turn.Load()
	srv.Fight().beginNextTurn(sess, fs, armedFor)
	frames := drainFrames(ch, 300*time.Millisecond)

	if got := fs.Turn.Load(); got != armedFor {
		t.Fatalf("团灭后回合号不应推进：%d → %d", armedFor, got)
	}
	for _, p := range frames {
		s := fightMsgPayload(p)
		if s == "19" || s == "16,60" || strings.HasPrefix(s, "18,") {
			t.Fatalf("团灭后不应再发回合开场帧，实得 %q", s)
			break
		}
	}
	if fs.Active || !fs.Finishing {
		t.Fatalf("团灭后应立即收场：Active=%v Finishing=%v", fs.Active, fs.Finishing)
	}
}

// TestHeroHPWriteThroughOnDeath 取证：敌方一次致死伤害后，FightPlayer.HP 有没有
// 真的被写成 0（allHeroesDead 读的就是它）。若这里 HP 不为 0 而帧里已发 die，
// 说明「血量双源」——die/15 走 Ctx，allHeroesDead 读的是旧值，settleTurn 的全灭
// 检查就会漏，团灭读秒的根因即在这一点。
func TestHeroHPWriteThroughOnDeath(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	tables := mustFightTables(t)
	solo := fs.playerOfUID(100002)
	if solo == nil {
		t.Fatal("fixture 缺玩家")
	}
	solo.HP = 500
	for _, e := range fs.Enemies {
		e.Attack = 99999
	}
	fs.Ctx.SetSource(fs)
	drainFrames(ch, 50*time.Millisecond)

	srv.Fight().enemyTurn(sess, tables)
	frames := drainFrames(ch, 500*time.Millisecond)

	dieSent := false
	for _, p := range frames {
		if strings.Contains(fightMsgPayload(p), "50,100002,die") {
			dieSent = true
		}
	}
	hp, maxHP, ok := fs.Ctx.HPInfoOf(100002)
	t.Logf("enemyTurn 后：FightPlayer.HP=%d  源HP=%d/%d(ok=%v)  allHeroesDead=%v  die已发=%v",
		solo.HP, hp, maxHP, ok, fs.allHeroesDead(), dieSent)
	if dieSent && solo.HP <= 0 != (fs.allHeroesDead()) {
		t.Fatalf("血量双源不一致：die=%v 已发，但 allHeroesDead=%v（HP=%d）", dieSent, fs.allHeroesDead(), solo.HP)
	}
}

// TestTickLingersWritesHPOnDeath 取证：回合末 DOT 跳伤打死玩家时，FightPlayer.HP
// 会不会被 applyPlan 回写成 0。录像里第 4 桶（2026-12-14 07:58）正是一条 tick 壳
// 群伤把两名玩家打死，如果这条路径不回写 HP，allHeroesDead 就永远判不到全灭，
// 「团灭后一直读秒」的根因即在此。
func TestTickLingersWritesHPOnDeath(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	tables := mustFightTables(t)
	fs.Ctx.Lingers = []LingerTick{{
		Target: 100002, Key: "毒", Formula: "20000", Rounds: 3,
		Scope: map[string]uint64{"iAttack": 0}, Owner: 900001,
	}}
	fs.Ctx.SetSource(fs)
	drainFrames(ch, 50*time.Millisecond)

	srv.Fight().tickLingers(sess, tables)
	frames := drainFrames(ch, 500*time.Millisecond)

	dieSent := false
	for _, p := range frames {
		if strings.Contains(fightMsgPayload(p), "50,100002,die") {
			dieSent = true
		}
	}
	solo := fs.playerOfUID(100002)
	t.Logf("tickLingers 后：FightPlayer.HP=%d  allHeroesDead=%v  die已发=%v  Frames=%d",
		solo.HP, fs.allHeroesDead(), dieSent, len(frames))
	if dieSent && solo.HP > 0 {
		t.Fatalf("tick 击杀了玩家却未回写 HP（HP=%d）：allHeroesDead 会误判存活", solo.HP)
	}
}

// TestBeginNextTurnRunsWhenHeroesAlive 对照：有人活着时正常推进（防止护栏误伤）。
func TestBeginNextTurnRunsWhenHeroesAlive(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	fs.Ctx.SetSource(fs)
	drainFrames(ch, 50*time.Millisecond)

	armedFor := fs.Turn.Load()
	srv.Fight().beginNextTurn(sess, fs, armedFor)
	frames := drainFrames(ch, 300*time.Millisecond)

	if got := fs.Turn.Load(); got != armedFor+1 {
		t.Fatalf("正常回合应推进 %d → %d，实得 %d", armedFor, armedFor+1, got)
	}
	open := 0
	for _, p := range frames {
		s := fightMsgPayload(p)
		if s == "19" || s == "16,60" {
			open++
		}
	}
	if open < 2 {
		t.Fatalf("正常推进应发 19 与 16,60，实得 %d 条", open)
	}
}
