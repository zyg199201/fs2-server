package fs2server

import (
	"bytes"
	"testing"
	"time"
)

// fight_panel_internal_test.go —— 战斗内任务追踪面板（649）。

func panelState(sess *session, boss *FightEnemy, supports ...*FightEnemy) *BattleState {
	fs := &BattleState{
		Active:    true,
		PanelDesc: "李艮 {p}% · 器魂 {k} 具在位",
		Sessions:  map[uint32]*session{100002: sess},
	}
	fs.Enemies = append([]*FightEnemy{boss}, supports...)
	return fs
}

// TestBattlePanelPushAndDedup 首刷带主怪血量与器魂数；同台阶/同器魂数不重复推。
func TestBattlePanelPushAndDedup(t *testing.T) {
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)

	boss := &FightEnemy{ID: 900001, HP: 20000, MaxHP: 20000, IsBoss: true}
	sup1 := &FightEnemy{ID: 900002, HP: 20000, MaxHP: 20000, SupportOnly: true}
	sup2 := &FightEnemy{ID: 900003, HP: 20000, MaxHP: 20000, SupportOnly: true}
	fs := panelState(sess, boss, sup1, sup2)

	srv.Fight().refreshBattlePanel(fs)
	frames := drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 {
		t.Fatalf("首刷应 1 条 649，实得 %d", len(frames))
	}
	if payloadPID(frames[0]) != 649 {
		t.Fatalf("应为 649，实得 %d", payloadPID(frames[0]))
	}
	if !bytes.Contains(frames[0], []byte("100")) {
		t.Fatalf("面板应含 100%%: %q", frames[0])
	}
	if !bytes.Contains(frames[0], []byte("2")) {
		t.Fatalf("面板应含器魂数 2: %q", frames[0])
	}

	// 同一状态再刷：不推。
	srv.Fight().refreshBattlePanel(fs)
	if got := drainFrames(ch, 120*time.Millisecond); len(got) != 0 {
		t.Fatalf("同台阶不应重复推送，实得 %d 条", len(got))
	}

	// 血量从 100% 掉到 72%：跨到 7 台阶，推。
	boss.HP = 14400
	srv.Fight().refreshBattlePanel(fs)
	frames = drainFrames(ch, 150*time.Millisecond)
	if len(frames) != 1 {
		t.Fatalf("台阶变化应推 1 条，实得 %d", len(frames))
	}
	if !bytes.Contains(frames[0], []byte("72")) {
		t.Fatalf("面板应含 72%%: %q", frames[0])
	}

	// 72% → 70%：台阶仍是 7，不推。
	boss.HP = 14000
	srv.Fight().refreshBattlePanel(fs)
	if got := drainFrames(ch, 120*time.Millisecond); len(got) != 0 {
		t.Fatalf("同台阶（72%%→70%%）不应重复推送，实得 %d 条", len(got))
	}

	// 拆掉一具器魂：器魂数变化，立即推。
	sup1.HP = 0
	srv.Fight().refreshBattlePanel(fs)
	if got := drainFrames(ch, 150*time.Millisecond); len(got) != 1 {
		t.Fatalf("器魂被拆应立即推 1 条，实得 %d", len(got))
	}
}

// TestBattlePanelNoBossNoPush 模板含 {p} 但主怪已死：不推「0%」这种误导文本。
func TestBattlePanelNoBossNoPush(t *testing.T) {
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)
	boss := &FightEnemy{ID: 900001, HP: 0, MaxHP: 20000, IsBoss: true}
	fs := panelState(sess, boss, &FightEnemy{ID: 900002, HP: 1, MaxHP: 20000, SupportOnly: true})
	srv.Fight().refreshBattlePanel(fs)
	if got := drainFrames(ch, 120*time.Millisecond); len(got) != 0 {
		t.Fatalf("主怪已死不推面板，实得 %d 条", len(got))
	}
}

// TestBattlePanelNoTemplateNilDesc 普通战斗没有面板模板：零开销、不发包。
func TestBattlePanelNoTemplateNilDesc(t *testing.T) {
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)
	fs := panelState(sess, &FightEnemy{ID: 900001, HP: 100, MaxHP: 100, IsBoss: true})
	fs.PanelDesc = ""
	srv.Fight().refreshBattlePanel(fs)
	if got := drainFrames(ch, 100*time.Millisecond); len(got) != 0 {
		t.Fatalf("无模板不应发包，实得 %d 条", len(got))
	}
}
