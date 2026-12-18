package fs2server

import (
	"bytes"
	"testing"
	"time"
)

// fight_bubble_internal_test.go —— 战斗内喊话（设计 §13）。
//
// 三条硬约束：
//  1. 走 389 rpc_client_npc_say，npc_id 是战斗 fighter_id；
//  2. 每单位每类事件全场只喊一次（开场/每个血量档/死亡各自记账）；
//  3. 血量档判「当前比例 ≤ 档位」，不是「本回合跨档」——暴跌跨两档要连着补喊。

func bubbleServer(t *testing.T) (*Server, *session, <-chan []byte) {
	t.Helper()
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)
	return srv, sess, ch
}

func newBubbleState(sess *session, enemies ...*FightEnemy) *BattleState {
	return &BattleState{
		Enemies:  enemies,
		Sessions: map[uint32]*session{100002: sess},
	}
}

// TestFireBattleOpenBubblesOnce 开场只喊一次，且只喊配了 bubble 的单位。
func TestFireBattleOpenBubblesOnce(t *testing.T) {
	srv, sess, ch := bubbleServer(t)
	fs := newBubbleState(sess,
		&FightEnemy{ID: 900001, HP: 20000, MaxHP: 20000, IsBoss: true, Bubble: "巡海夜叉在此！"},
		&FightEnemy{ID: 900002, HP: 6000, MaxHP: 6000, Bubble: "海魂缠身……"},
		&FightEnemy{ID: 900003, HP: 4000, MaxHP: 4000}, // 无台词
	)
	srv.Fight().fireBattleOpenBubbles(fs)
	frames := drainFrames(ch, 900*time.Millisecond)
	if len(frames) != 2 {
		t.Fatalf("应收到 2 条开场喊话，实得 %d", len(frames))
	}
	for _, p := range frames {
		if payloadPID(p) != 389 {
			t.Fatalf("应为 389，实得 %d", payloadPID(p))
		}
	}
	if !bytes.Contains(frames[0], []byte("巡海夜叉在此")) {
		t.Fatalf("首条应为 BOSS 台词: %x", frames[0])
	}

	// 再跑一次（同一场战斗内不应重复）。
	srv.Fight().fireBattleOpenBubbles(fs)
	if got := drainFrames(ch, 200*time.Millisecond); len(got) != 0 {
		t.Fatalf("开场喊话不应重复，实得 %d 条", len(got))
	}
}

// TestTickBubblesBandOnce 血量档按比例判定，每档只喊一次。
func TestTickBubblesBandOnce(t *testing.T) {
	srv, sess, ch := bubbleServer(t)
	boss := &FightEnemy{
		ID: 900001, HP: 90000, MaxHP: 90000, IsBoss: true,
		HPBubble: []ShajieFlowBubble{
			{Pct: 0.7, Text: "龙鳞已开！刀来——三将出阵！"},
			{Pct: 0.4, Text: "三太子本相——现！"},
		},
	}
	fs := newBubbleState(sess, boss)

	// 满血：一档都没到，不喊。
	srv.Fight().tickBubbles(fs)
	if got := drainFrames(ch, 100*time.Millisecond); len(got) != 0 {
		t.Fatalf("满血不应喊话，实得 %d 条", len(got))
	}

	// 62%：跨过 70% 档，只喊那一句。
	boss.HP = 55800
	srv.Fight().tickBubbles(fs)
	frames := drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 || !bytes.Contains(frames[0], []byte("龙鳞已开")) {
		t.Fatalf("70%% 档应喊一次「龙鳞已开」，实得 %d 条", len(frames))
	}
	// 同档再跑：不重喊。
	srv.Fight().tickBubbles(fs)
	if got := drainFrames(ch, 150*time.Millisecond); len(got) != 0 {
		t.Fatalf("同一档不应重复，实得 %d 条", len(got))
	}

	// 30%：跨过 40% 档，只补这一句。
	boss.HP = 27000
	srv.Fight().tickBubbles(fs)
	frames = drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 || !bytes.Contains(frames[0], []byte("三太子本相")) {
		t.Fatalf("40%% 档应喊一次「三太子本相」，实得 %d 条", len(frames))
	}
}

// TestTickBubblesCrossTwoBands 一次暴跌跨两档：两档台词都要补喊，不能只喊最低档。
func TestTickBubblesCrossTwoBands(t *testing.T) {
	srv, sess, ch := bubbleServer(t)
	boss := &FightEnemy{
		ID: 900001, HP: 27000, MaxHP: 90000, IsBoss: true, // 30%，跨 70% 与 40%
		HPBubble: []ShajieFlowBubble{
			{Pct: 0.7, Text: "第一档"},
			{Pct: 0.4, Text: "第二档"},
		},
	}
	fs := newBubbleState(sess, boss)
	srv.Fight().tickBubbles(fs)
	frames := drainFrames(ch, 1100*time.Millisecond) // 第二条按 0.8s 错开
	if len(frames) != 2 {
		t.Fatalf("跨两档应补喊 2 条，实得 %d", len(frames))
	}
	if !bytes.Contains(frames[0], []byte("第一档")) || !bytes.Contains(frames[1], []byte("第二档")) {
		t.Fatalf("两档顺序/内容不对")
	}
}

// TestFireDeathBubbles 死亡台词只喊一次，且只对配了 death_bubble 的死者。
func TestFireDeathBubbles(t *testing.T) {
	srv, sess, ch := bubbleServer(t)
	fs := newBubbleState(sess,
		&FightEnemy{ID: 900001, HP: 0, MaxHP: 20000, IsBoss: true, DeathBubble: "哪吒小儿……你赢了……"},
		&FightEnemy{ID: 900004, HP: 0, MaxHP: 20000, DeathBubble: "……护我之物，竟碎了。"},
		&FightEnemy{ID: 900005, HP: 0, MaxHP: 4000},
	)
	srv.Fight().fireDeathBubbles(fs, []int32{900001, 900004, 900005})
	frames := drainFrames(ch, 1000*time.Millisecond)
	if len(frames) != 2 {
		t.Fatalf("应收到 2 条死亡喊话，实得 %d", len(frames))
	}
	if !bytes.Contains(frames[0], []byte("哪吒小儿")) {
		t.Fatalf("首条应为 BOSS 遗言: %x", frames[0])
	}
	srv.Fight().fireDeathBubbles(fs, []int32{900001, 900004})
	if got := drainFrames(ch, 200*time.Millisecond); len(got) != 0 {
		t.Fatalf("死亡喊话不应重复，实得 %d 条", len(got))
	}
}

// TestFirePhaseBubbleUsesBoss 阶段台词由 BOSS 本人喊；BOSS 不在场时退到增援。
func TestFirePhaseBubbleUsesBoss(t *testing.T) {
	srv, sess, ch := bubbleServer(t)
	boss := &FightEnemy{ID: 900001, HP: 60000, MaxHP: 90000, IsBoss: true}
	fs := newBubbleState(sess, boss)
	spec := FightPhaseSpec{
		Bubble: "龙鳞已开！刀来——三将出阵！",
		Units:  []*FightEnemy{{ID: 900007, HP: 9000, MaxHP: 9000}},
	}
	srv.Fight().firePhaseBubble(fs, 0, spec)
	frames := drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 {
		t.Fatalf("阶段喊话应 1 条，实得 %d", len(frames))
	}
	if !bytes.Contains(frames[0], []byte("龙鳞已开")) {
		t.Fatalf("阶段台词内容不对: %x", frames[0])
	}
	if got := drainFrames(ch, 120*time.Millisecond); len(got) != 0 {
		t.Fatalf("同一阶段不应重喊，实得 %d 条", len(got))
	}

	// BOSS 阵亡、阶段仍触发：改由增援单位喊，提示不丢。
	boss.HP = 0
	spec2 := FightPhaseSpec{
		Bubble: "三太子本相——现！",
		Units:  []*FightEnemy{{ID: 900008, HP: 9000, MaxHP: 9000}},
	}
	fs.Enemies = append(fs.Enemies, spec2.Units[0])
	srv.Fight().firePhaseBubble(fs, 1, spec2)
	frames = drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 || !bytes.Contains(frames[0], []byte("三太子本相")) {
		t.Fatalf("BOSS 不在场应由增援喊出阶段台词，实得 %d 条", len(frames))
	}
}
