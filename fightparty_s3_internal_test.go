package fs2server

// fightparty_s3_internal_test.go —— S3 队伍战斗入口回归：
//   - TestPartyStartTwoPlayers：StartPartyFight 双人开战帧与会话绑定
//   - TestNPCFightPullsTeammates：NPC 触发按队伍筛选（暂离/异场景/在战斗不拉）

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// s3PartyFixture 两名在线玩家（各自 PlayerState + session + byUID 登记）。
type s3PartyFixture struct {
	srv      *Server
	sessA    *session
	chA      <-chan []byte
	sessB    *session
	chB      <-chan []byte
	stA, stB *PlayerState
}

func newS3PartyFixture(t *testing.T, uidA, uidB uint32) *s3PartyFixture {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond

	sessA, chA := captureSession(t, srv)
	sessB, chB := captureSession(t, srv)
	mkState := func(uid uint32, name string, skills []uint32) *PlayerState {
		st := &PlayerState{
			UID: uid, UMS: name, Name: name, Icon: 10001,
			Level: 60, JIngjie: 3, School: 1,
			HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 1, PosY: 2}, Skills: skills,
			Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
		}
		st.Normalize()
		// 保持与既有战斗测试同口径：默认出战位清掉，只留英雄一个操作者。
		st.FightSummonID = 0
		st.FightFabaoID = 0
		return st
	}
	stA := mkState(uidA, "甲", []uint32{1110103, 1110203})
	stB := mkState(uidB, "乙", []uint32{1110301, 1110401})
	sessA.actor = &PlayerActor{UID: uidA, State: stA}
	sessB.actor = &PlayerActor{UID: uidB, State: stB}
	srv.registerSession(uidA, sessA)
	srv.registerSession(uidB, sessB)
	t.Cleanup(func() {
		for _, s := range []*session{sessA, sessB} {
			if s.battle != nil {
				s.battle.killTurnTimer()
			}
		}
	})
	return &s3PartyFixture{srv: srv, sessA: sessA, chA: chA, sessB: sessB, chB: chB, stA: stA, stB: stB}
}

// TestPartyStartTwoPlayers 双人 StartPartyFight：两人各自收到开战帧，按 owner
// 单发的 67 不串台，Sessions 两条且两个 session 都指向同一 BattleState。
func TestPartyStartTwoPlayers(t *testing.T) {
	f := newS3PartyFixture(t, 100002, 100003)
	const uidA, uidB = int32(100002), int32(100003)

	fs := f.srv.Fight().StartPartyFight(f.sessA, []int32{uidA, uidB}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("StartPartyFight 返回 nil")
	}
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	for name, frames := range map[string][][]byte{"A": fa, "B": fb} {
		for _, cmd := range []string{"60", "65", "62", "66"} {
			if countCmd(frames, cmd) == 0 {
				t.Errorf("%s 未收到 %s 开战帧：\n%s", name, cmd, joinedPayload(frames))
			}
		}
		// 两个英雄的 62 对双方都可见。
		all := joinedPayload(frames)
		for _, fid := range []int32{uidA, uidB} {
			if !strings.Contains(all, "62,"+strconv.Itoa(int(fid))+",") {
				t.Errorf("%s 的帧流缺英雄 62（fid=%d）", name, fid)
			}
		}
	}
	// 67/70 按 owner 单发：A 的面板只有 A 的技能，没有 B 的 1110301。
	lineA := fightCmdLine(fa, "67")
	lineB := fightCmdLine(fb, "67")
	if !strings.HasPrefix(lineA, "67,100002,") {
		t.Fatalf("A 的 67 应为 [67,100002,...]，实得 %q", lineA)
	}
	if !strings.HasPrefix(lineB, "67,100003,") {
		t.Fatalf("B 的 67 应为 [67,100003,...]，实得 %q", lineB)
	}
	if strings.Contains(lineA, "1110301") || strings.Contains(lineA, "1110401") {
		t.Fatalf("A 的 67 混入了 B 的技能：%q", lineA)
	}
	if strings.Contains(lineB, "1110103") || strings.Contains(lineB, "1110203") {
		t.Fatalf("B 的 67 混入了 A 的技能：%q", lineB)
	}

	// 共享 BattleState：Sessions 两条、两个 session 都绑定同一份 fs。
	if len(fs.Sessions) != 2 {
		t.Fatalf("fs.Sessions 应有 2 条，实得 %d", len(fs.Sessions))
	}
	if fs.Sessions[100002] != f.sessA || fs.Sessions[100003] != f.sessB {
		t.Fatal("fs.Sessions 里的会话映射错误")
	}
	if f.sessA.battle != fs || f.sessB.battle != fs {
		t.Fatal("两个 session 的 battle 都应指向同一 BattleState")
	}
	if len(fs.Participants) != 2 || fs.Participants[0] != uidA || fs.Participants[1] != uidB {
		t.Fatalf("fs.Participants 应按 participants 顺序写入，实得 %v", fs.Participants)
	}
	if fs.LeaderUID != 100002 {
		t.Fatalf("fs.LeaderUID 应为 100002，实得 %d", fs.LeaderUID)
	}
	if len(fs.Players) != 2 || fs.Players[100002] == nil || fs.Players[100003] == nil {
		t.Fatal("fs.Players 应有两名玩家")
	}
}

// newNPCFightFixture 在双人 fixture 上挂 World + TeamManager 并建 2 人队伍。
func newNPCFightFixture(t *testing.T) *s3PartyFixture {
	t.Helper()
	f := newS3PartyFixture(t, 100002, 100003)
	f.srv.World = NewWorld()
	f.srv.World.Register(f.sessA.actor)
	f.srv.World.Register(f.sessB.actor)
	f.srv.Teams = NewTeamManager(f.srv.World, nil)
	if f.srv.Teams.HandleCreate(100002) == nil {
		t.Fatal("HandleCreate 失败")
	}
	if !f.srv.Teams.HandleJoin(100003, 100002) {
		t.Fatal("HandleJoin 失败")
	}
	return f
}

// TestNPCFightPullsTeammates A 触发 NPC fight：同场景同队且在线的 B 被自动
// 拉入战斗；B 暂离 / 异场景 / 已在战斗时都不被拉入。
func TestNPCFightPullsTeammates(t *testing.T) {
	t.Run("同队同场景被拉入", func(t *testing.T) {
		f := newNPCFightFixture(t)
		f.srv.NPC().startFightFromNPC(f.sessA, false)
		if f.sessB.getBattle() == nil {
			t.Fatal("B 未自动入战：sessB.battle 为 nil")
		}
		fs := f.sessA.getBattle()
		if fs == nil || f.sessB.getBattle() != fs {
			t.Fatal("两人应共享同一 BattleState")
		}
		if len(fs.Participants) != 2 || fs.Participants[0] != 100002 || fs.Participants[1] != 100003 {
			t.Fatalf("参战列表应含 A、B 且 A 排第一，实得 %v", fs.Participants)
		}
		fb := drainFrames(f.chB, 100*time.Millisecond)
		if countCmd(fb, "60") == 0 || countCmd(fb, "66") == 0 {
			t.Fatalf("B 未收到开战帧：\n%s", joinedPayload(fb))
		}
	})

	t.Run("暂离不拉入", func(t *testing.T) {
		f := newNPCFightFixture(t)
		if !f.srv.Teams.HandleTempLeave(100003) {
			t.Fatal("HandleTempLeave 失败")
		}
		f.srv.NPC().startFightFromNPC(f.sessA, false)
		fs := f.sessA.battle
		if fs == nil || len(fs.Participants) != 1 || fs.Participants[0] != 100002 {
			t.Fatalf("B 暂离时只应有 A 参战，实得 %v", fs.Participants)
		}
		if f.sessB.battle != nil {
			t.Fatal("暂离的 B 不应被绑定战斗")
		}
	})

	t.Run("不同场景不拉入", func(t *testing.T) {
		f := newNPCFightFixture(t)
		f.stB.SceneID = 9999
		f.srv.NPC().startFightFromNPC(f.sessA, false)
		fs := f.sessA.battle
		if fs == nil || len(fs.Participants) != 1 {
			t.Fatalf("异场景 B 不应参战，实得 %v", fs.Participants)
		}
		if f.sessB.battle != nil {
			t.Fatal("异场景 B 不应被绑定战斗")
		}
	})

	t.Run("已在战斗不拉入", func(t *testing.T) {
		f := newNPCFightFixture(t)
		f.sessB.battle = &BattleState{Active: true}
		f.srv.NPC().startFightFromNPC(f.sessA, false)
		fs := f.sessA.battle
		if fs == nil || len(fs.Participants) != 1 {
			t.Fatalf("已在战斗的 B 不应被拉入，实得 %v", fs.Participants)
		}
	})
}

// TestFinishFightPerPlayer 组队收场：队长与队员都必须各自收到 61「战斗结束」、
// 各自回满血蓝回场点、各自清 sess.battle。
// 真机回归（2026-12-04）：旧实现只处理入口 sess，队员卡在战斗场景出不来。
func TestFinishFightPerPlayer(t *testing.T) {
	f := newS3PartyFixture(t, 100002, 100003)
	fs := f.srv.Fight().StartPartyFight(f.sessA, []int32{100002, 100003}, buildFightEnemies(false), FightOpts{})
	if fs == nil || f.sessA.battle != fs || f.sessB.battle != fs {
		t.Fatal("双人开战未给两人绑定同一 BattleState")
	}
	drainFrames(f.chA, 50*time.Millisecond)
	drainFrames(f.chB, 50*time.Millisecond)

	// 模拟战中掉血，收场后应各自回满。
	f.stA.HP, f.stA.MP = 0, 0
	f.stB.HP, f.stB.MP = 1, 0
	f.srv.Fight().FinishFight(f.sessA.battle, f.sessA, true)

	for _, st := range []*PlayerState{f.stA, f.stB} {
		if st.HP != uint32(st.HPMax) || st.MP != uint32(st.MPMax) {
			t.Errorf("uid=%d 战后未回满血蓝: HP=%d/%d MP=%d/%d", st.UID, st.HP, st.HPMax, st.MP, st.MPMax)
		}
		if st.SceneID != 1002 || st.PosX != 1 || st.PosY != 2 {
			t.Errorf("uid=%d 战后未回到入战场景: scene=%d pos=(%d,%d)", st.UID, st.SceneID, st.PosX, st.PosY)
		}
	}

	// FinishDelay=1ms + 1.5s 演绎等待，两条通道都要收到收场包。
	for name, ch := range map[string]<-chan []byte{"A": f.chA, "B": f.chB} {
		frames := drainFrames(ch, 2500*time.Millisecond)
		got := ""
		for _, p := range frames {
			if strings.Contains(fightMsgPayload(p), "战斗结束") {
				got = fightMsgPayload(p)
				break
			}
		}
		if got == "" {
			t.Errorf("%s 未收到 61「战斗结束」收场包", name)
		}
	}
	if f.sessA.getBattle() != nil || f.sessB.getBattle() != nil {
		t.Errorf("收场后会话仍持有 battle: A=%v B=%v", f.sessA.battle != nil, f.sessB.battle != nil)
	}
}
