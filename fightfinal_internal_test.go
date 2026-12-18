package fs2server

// fightfinal_internal_test.go —— S4 回场/逃跑/掉线/动态门控收口测试。
// 只新增断言，不改既有测试。所有夹具复用本包已有 captureSession / drainFrames。

import (
	"fs2server/internal/config"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newFinalServer 建一个带短测试阈值的 Server（leaveFightTo 要走 lookupSession）。
func newFinalServer() *Server {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond
	return srv
}

// newFinalSession 在给定 Server 上建一名在线玩家 + 登记 byUID 的会话。
func newFinalSession(t *testing.T, srv *Server, uid uint32) (*session, <-chan []byte, *PlayerState) {
	t.Helper()
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: uid, UMS: "final", Name: "final", Icon: 10001,
		Level: 60, JIngjie: 3, School: 1,
		HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}, Skills: []uint32{1110103, 1110203},
		Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
	}
	st.Normalize()
	st.FightSummonID = 0
	st.FightFabaoID = 0
	sess.actor = &PlayerActor{UID: uid, State: st, In: make(chan Msg, 8)}
	srv.registerSession(uid, sess)
	t.Cleanup(func() {
		if b := sess.getBattle(); b != nil {
			b.killTurnTimer()
		}
	})
	return sess, ch, st
}

// newFinalFixture 单玩家便利夹具。
func newFinalFixture(t *testing.T, uid uint32) (*Server, *session, <-chan []byte, *PlayerState) {
	t.Helper()
	srv := newFinalServer()
	sess, ch, st := newFinalSession(t, srv, uid)
	return srv, sess, ch, st
}

// TestPartyStageTwoInterfaces 乙阶段接口检查（S4-9，仅检查不实现）：
//   - FightOpts{CopyID, Step, Zhanmo} 三字段存在且可透传 StartPartyFight；
//   - leaveFightTo(uid, scene, x, y) 接受任意目标场景（乙阶段副本回场点）；
//   - onFightEnd(uid, FightResult) 可按人挂载结算逻辑。
//
// 甲阶段刻意不消费 CopyID/Step、不写副本逻辑；本用例只保证四要素存在且
// 参数贯通，乙阶段可直接挂实现而不改签名。
func TestPartyStageTwoInterfaces(t *testing.T) {
	opts := FightOpts{CopyID: 4242, Step: 3, Zhanmo: true}
	if opts.CopyID != 4242 || opts.Step != 3 || !opts.Zhanmo {
		t.Fatalf("FightOpts 字段不可读写: %+v", opts)
	}
	srv := newFinalServer()
	sess, _, st := newFinalSession(t, srv, 300401)
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, buildFightEnemies(false), opts)
	if fs == nil {
		t.Fatal("StartPartyFight 未接住 FightOpts")
	}
	defer fs.killTurnTimer()
	// 结算钩子可挂载且不改现有语义（空实现）。
	srv.Fight().onFightEnd(nil, st.UID, FightResult{Win: true})
	// 回场目标可任意指定（乙阶段副本/城镇）。
	srv.Login().leaveFightTo(st.UID, opts.CopyID, 11, 22)
	if st.SceneID != opts.CopyID || st.PosX != 11 || st.PosY != 22 {
		t.Errorf("leaveFightTo 未落到指定副本目标: %+v", st)
	}
}

// TestLeaveFightToPackets 回场全序列 + 清会话（S4-4）：
// 28 → 284 → 290 → 17 → 284 → 82，坐标落到调用方指定点，sess.battle=nil。
func TestLeaveFightToPackets(t *testing.T) {
	srv, sess, ch, st := newFinalFixture(t, 300001)
	sess.battle = &BattleState{Active: true}
	st.HP, st.MP = 0, 0

	srv.Login().leaveFightTo(st.UID, 1001, 7, 8)

	frames := drainFrames(ch, 1500*time.Millisecond)
	pids := make([]uint32, 0, len(frames))
	for _, p := range frames {
		pids = append(pids, payloadPID(p))
	}
	want := []uint32{28, 284, 290, 17, 284, 82}
	// 帧流里按序找到 want 即可（NPC/宠物栏等注入帧允许夹在中间）。
	idx := 0
	for _, pid := range pids {
		if idx < len(want) && pid == want[idx] {
			idx++
		}
	}
	if idx != len(want) {
		t.Fatalf("回场帧序不完整: got=%v want=%v", pids, want)
	}
	if st.SceneID != 1001 || st.PosX != 7 || st.PosY != 8 {
		t.Errorf("回场坐标未落到指定点: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	if sess.battle != nil {
		t.Error("leaveFightTo 后 sess.battle 应为 nil")
	}
}

// TestFinishFightSkipsExitedPlayer P2-1：已退出玩家不得被 FinishFight 二次回场。
// B 逃跑后仍留在 fs.Players（供全灭判定/生命周期收口），但已在 Participants/
// Sessions 中摘除；A 打完后 FinishFight 只给 A 发收场包，B 不再收到任何帧。
func TestFinishFightSkipsExitedPlayer(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 300501)
	sessB, chB, stB := newFinalSession(t, srv, 300502)
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)

	// B 逃跑并耗尽其回场帧。
	fs.Ctx.SetFlag(int32(stB.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sessA)
	drainFrames(chB, 1500*time.Millisecond)

	// A 打完收场：A 必须收到 61「战斗结束」，B 不得再收到任何帧。
	srv.Fight().FinishFight(sessA.battle, sessA, true)
	framesA := drainFrames(chA, 2500*time.Millisecond)
	assertFightEndSignal(t, framesA, "胜利")
	if late := drainFrames(chB, 300*time.Millisecond); len(late) != 0 {
		t.Errorf("B 已退出却被 FinishFight 二次回场，收到 %d 帧", len(late))
	}
	// 生命周期收口仍覆盖所有 FightPlayer（含已退出者）。
	for uid, p := range fs.Players {
		if p.St != nil {
			t.Errorf("uid=%d 收场后 FightPlayer.St 未置 nil", uid)
		}
	}
	fs.killTurnTimer()
}

// TestPartyMemberChangeMidTurn 动态参战者门控（S4-8）：回合中一人逃跑后，
// 剩余玩家交齐自己的 325/324 即可推进，不等待已退出者。
func TestPartyMemberChangeMidTurn(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 300301)
	sessB, chB, stB := newFinalSession(t, srv, 300302)
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)
	if got := fs.turnOperators(); len(got) != 2 {
		t.Fatalf("回合初始应有两名操作者，实得 %v", got)
	}

	// B 中途逃跑：从参战集合与回合队列摘除。
	fs.Ctx.SetFlag(int32(stB.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sessA)
	if len(fs.Participants) != 1 || fs.Participants[0] != int32(stA.UID) {
		t.Fatalf("B 未摘除: %v", fs.Participants)
	}
	if got := fs.turnOperators(); len(got) != 1 || got[0] != int32(stA.UID) {
		t.Fatalf("退出者不应再占 66 分母，实得 %v", got)
	}

	// A 只交自己的 325 → 应直接结算推进（不等待 B）。
	srv.Login().handleLogin(sessA, 325, buildFightPayload(int32(stA.UID), "attack", "attack", "2", "13"))
	deadline := time.Now().Add(2 * time.Second)
	for fs.Turn.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fs.Turn.Load() < 2 {
		t.Fatalf("A 交完 325 后回合应推进，实得 Turn=%d", fs.Turn.Load())
	}

	// 下一回合的 324 分母同样只剩 A：A 一交即推进。
	fs.TurnMu.Lock()
	// 清掉上一回合超时兜底留下的"迟到 324 丢弃"标记（本用例直接注入 324）。
	delete(fs.IgnoreDrawDoneFor, stA.UID)
	fs.NextTurnPending = true
	fs.PendingFor = fs.Turn.Load()
	fs.DrawDoneBy = map[uint32]bool{}
	fs.TurnMu.Unlock()
	turn := fs.Turn.Load()
	srv.Fight().HandleDrawDone(sessA, nil)
	if fs.Turn.Load() != turn+1 {
		t.Fatalf("仅剩 A 时一条 324 就应推进: %d→%d", turn, fs.Turn.Load())
	}
	fs.killTurnTimer()
}

// TestDisconnectExitWritesBackState 掉线单人退出（S4-7，决策 8）：
// B 掉线 → 单独回写满血蓝+入战前坐标并存盘、队伍暂离；A 的战斗继续。
func TestDisconnectExitWritesBackState(t *testing.T) {
	dir := t.TempDir()
	srv := newFinalServer()
	srv.Cfg = &config.ServerConfig{PlayersDir: dir}
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 300201)
	sessB, chB, stB := newFinalSession(t, srv, 300202)
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}

	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil || sessA.battle != fs || sessB.battle != fs {
		t.Fatal("双人开战失败")
	}
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)

	// 模拟战中残血/被传送到别的场景。
	stB.HP, stB.MP = 1, 0
	stB.SceneID, stB.PosX, stB.PosY = 9999, 777, 888
	srv.Login().logout(sessB)

	if stB.HP != uint32(stB.HPMax) || stB.MP != uint32(stB.MPMax) {
		t.Errorf("掉线玩家存档未回满血蓝: %d/%d %d/%d", stB.HP, stB.HPMax, stB.MP, stB.MPMax)
	}
	if stB.SceneID != 1002 || stB.PosX != 483 || stB.PosY != 330 {
		t.Errorf("掉线玩家未回入战前坐标: scene=%d pos=(%d,%d)", stB.SceneID, stB.PosX, stB.PosY)
	}
	if got, err := LoadPlayer(dir, stB.UID); err != nil || got.HP != stB.HP || got.SceneID != 1002 {
		t.Errorf("掉线玩家存档落盘不符: got=%+v err=%v", got, err)
	}
	if sessB.battle != nil || srv.lookupSession(stB.UID) != nil {
		t.Error("掉线玩家应清 battle 并注销 byUID")
	}
	if ms, ok := srv.Teams.MemberStateOf(stB.UID); !ok || ms != TeamMemberTempLeave {
		t.Errorf("掉线玩家应显示暂离: state=%d ok=%v", ms, ok)
	}
	if sessA.getBattle() != fs || !fs.Active || len(fs.Participants) != 1 || fs.Participants[0] != int32(stA.UID) {
		t.Errorf("A 应继续战斗且 Participants 只剩 A: battle=%v active=%v parts=%v",
			sessA.getBattle() == fs, fs.Active, fs.Participants)
	}
	fs.killTurnTimer()
}

// TestOnFightEndHookIsNoop 结算钩子（S4-1）空实现：调用前后无副作用，
// FightResult 只带 Win 一个字段，乙阶段可挂经验/掉落而不改签名。
func TestOnFightEndHookIsNoop(t *testing.T) {
	srv := NewServer(nil)
	r := FightResult{Win: true}
	if !r.Win {
		t.Fatal("FightResult.Win 应可读")
	}
	srv.Fight().onFightEnd(nil, 1, r)
	srv.Fight().onFightEnd(nil, 1, FightResult{Win: false})
}

// TestPartyEscapeSingleExit 逃跑单人退出（S4-6）：B 逃跑 → B 回场且 battle 清空、
// 队伍显示暂离；A 仍在战斗且 Participants 只剩 A。
func TestPartyEscapeSingleExit(t *testing.T) {
	srv := newFinalServer()
	sessA, chA, stA := newFinalSession(t, srv, 300101)
	sessB, chB, stB := newFinalSession(t, srv, 300102)

	srv.World = NewWorld()
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	team := srv.Teams.HandleCreate(stA.UID)
	if team == nil {
		t.Fatal("建队失败")
	}
	srv.Teams.HandleJoin(stB.UID, stA.UID)

	parts := []int32{int32(stA.UID), int32(stB.UID)}
	fs := srv.Fight().StartPartyFight(sessA, parts, buildFightEnemies(false), FightOpts{})
	if fs == nil || sessA.battle != fs || sessB.battle != fs {
		t.Fatal("双人开战失败")
	}
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)

	// B 请求逃跑。
	fs.Ctx.SetFlag(int32(stB.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sessA)

	if got := fs.Participants; len(got) != 1 || got[0] != int32(stA.UID) {
		t.Errorf("逃跑后 Participants 应只剩 A，实得 %v", got)
	}
	if sessA.battle != fs || !fs.Active {
		t.Errorf("A 应仍在战斗: battle=%v active=%v", sessA.battle != fs, fs.Active)
	}
	if sessB.battle != nil {
		if !waitBattleCleared(t, sessB, 3*time.Second) {
			t.Error("B 逃跑后 sess.battle 应清空（61 演出窗口后异步回场）")
		}
	}
	if stB.SceneID != 1002 || stB.PosX != 483 || stB.PosY != 330 {
		t.Errorf("B 未回入战前坐标: scene=%d pos=(%d,%d)", stB.SceneID, stB.PosX, stB.PosY)
	}
	if ms, ok := srv.Teams.MemberStateOf(stB.UID); !ok || ms != TeamMemberTempLeave {
		t.Errorf("B 应显示暂离: state=%d ok=%v", ms, ok)
	}
	if ms, ok := srv.Teams.MemberStateOf(stA.UID); !ok || ms != TeamMemberNormal {
		t.Errorf("A 应保持正常: state=%d ok=%v", ms, ok)
	}
	// 回场包确实下发给 B（至少 28）。
	found := false
	for _, p := range drainFrames(chB, 2500*time.Millisecond) {
		if payloadPID(p) == 28 {
			found = true
			break
		}
	}
	if !found {
		t.Error("B 未收到回场 28")
	}
	fs.killTurnTimer()
}

// TestLeaderEscapeKeepsBattleAlive 真机回归（2026-12-04 17:36 崩服）：
// 2 人队，队长（anySession 首选）本人逃跑。settleEscape 摘除队长并经
// leaveFightTo 清空其 sess.battle 后，settleTurn 仍以该会话执行 enemyTurn/
// castPlan/tickLingers，导致 nil 解引用 panic。修复后应换用仍在场的队员
// 会话继续结算，服务端不崩、队员继续战斗。
func TestLeaderEscapeKeepsBattleAlive(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 301901) // 队长（开战者）
	sessB, chB, stB := newFinalSession(t, srv, 301902) // 队员
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	drainFrames(chA, 50*time.Millisecond)
	drainFrames(chB, 50*time.Millisecond)
	defer fs.killTurnTimer()

	// 队长 A 交 escape、队员 B 交 attack，集齐后 settleTurn 用 anySession()=队长 A。
	srv.Login().handleLogin(sessA, 325, buildFightPayload(int32(stA.UID), "escape", "escape", "1", "13"))
	srv.Login().handleLogin(sessB, 325, buildFightPayload(int32(stB.UID), "attack", "attack", "1", "13"))

	if sessA.getBattle() != nil {
		if !waitBattleCleared(t, sessA, 3*time.Second) {
			t.Error("队长 A 逃跑后 sess.battle 应清空（61 演出窗口后异步回场）")
		}
	}
	if sessB.getBattle() != fs || !fs.Active {
		t.Errorf("队员 B 应仍在战斗: battle=%v active=%v", sessB.getBattle() == fs, fs.Active)
	}
	if len(fs.Participants) != 1 || fs.Participants[0] != int32(stB.UID) {
		t.Errorf("逃跑后 Participants 应只剩 B，实得 %v", fs.Participants)
	}
	// 队长逃跑后队长身份必须转给剩余队员（队伍与战斗两处都要转）。
	if got := srv.Teams.IsLeader(stB.UID); !got {
		t.Error("队长逃跑后，剩余队员 B 应成为新队长")
	}
	if srv.Teams.IsLeader(stA.UID) {
		t.Error("逃跑的队长 A 不应再是队长")
	}
	if fs.LeaderUID != stB.UID {
		t.Errorf("战斗 LeaderUID 应转给 B，实得 %d", fs.LeaderUID)
	}
}

// TestEscapeKeepsOtherPlayerPetOperator 真机回归（2026-12-04 17:52 录像实证）：
// 2 人队各带 1 宠，一方（B）逃跑后，留下的一方（A）下一回合 66 可操作列表
// 必须仍含自己的宠物 fid。录像里 100005 逃跑后，留下的 100007 的 66 从
// "100007,10000701" 退化成 "100007"，宠物 op 丢失导致无法操作宠物。
func TestEscapeKeepsOtherPlayerPetOperator(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 302101) // 队长（留下）
	sessB, chB, stB := newFinalSession(t, srv, 302102) // 队员（逃跑）
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	// 各带 1 宠。
	petA := int32(stA.UID*100 + 1)
	petB := int32(stB.UID*100 + 1)
	stA.Summons = []SummonInstance{NewSummonInstance(uint32(petA), 11011)}
	stA.FightSummonID = uint32(petA)
	stB.Summons = []SummonInstance{NewSummonInstance(uint32(petB), 11011)}
	stB.FightSummonID = uint32(petB)
	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	drainFrames(chA, 80*time.Millisecond)
	drainFrames(chB, 80*time.Millisecond)
	defer fs.killTurnTimer()

	// 逃跑前：A 的 66 含英雄+自己宠物。
	if ops := fs.localOperators(stA.UID); !containsFID(ops, petA) {
		t.Fatalf("逃跑前 A 的 localOperators 应含宠物 %d，实得 %v", petA, ops)
	}

	// B 逃跑。
	fs.Ctx.SetFlag(int32(stB.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sessA)
	drainFrames(chB, 800*time.Millisecond)

	// 逃跑后：A 的 66 仍须含自己宠物。
	ops := fs.localOperators(stA.UID)
	if !containsFID(ops, petA) {
		t.Errorf("逃跑后 A 的 localOperators 丢了宠物 %d，实得 %v", petA, ops)
	}
	if !containsFID(ops, int32(stA.UID)) {
		t.Errorf("逃跑后 A 的 localOperators 丢了英雄，实得 %v", ops)
	}
	// A 的宠物 OpOwner 不得被逃跑摘除误删。
	if o, ok := fs.OpOwner[petA]; !ok || o != stA.UID {
		t.Errorf("逃跑后 A 宠物 owner 应仍是 %d，实得 owner=%d ok=%v", stA.UID, o, ok)
	}
	fs.killTurnTimer()
}

func containsFID(ops []int32, fid int32) bool {
	for _, op := range ops {
		if op == fid {
			return true
		}
	}
	return false
}

// TestEscapeRemovesPetFromBattle 真机回归（2026-12-04 录像实证）：逃跑者的
// 宠物/法宝必须随主人一起退出战斗——不再被敌方 AI 选为目标，且给留下的
// 玩家广播 83 退场帧让客户端移除实体。修复前宠物留场持续挨打。
func TestEscapeRemovesPetFromBattle(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 303101) // 队长（留下）
	sessB, chB, stB := newFinalSession(t, srv, 303102) // 队员（逃跑）
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	petB := int32(stB.UID*100 + 1)
	stB.Summons = []SummonInstance{NewSummonInstance(uint32(petB), 11011)}
	stB.FightSummonID = uint32(petB)
	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	drainFrames(chA, 80*time.Millisecond)
	drainFrames(chB, 80*time.Millisecond)
	defer fs.killTurnTimer()

	// 逃跑前宠物可选。
	if fs.Ctx.HasFlag(petB, FlagUntargetable) {
		t.Fatal("逃跑前宠物不应不可选")
	}

	// B 逃跑。
	fs.Ctx.SetFlag(int32(stB.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sessA)

	// 逃跑后宠物必须不可选中（敌方 AI 不再打它）。
	if !fs.Ctx.HasFlag(petB, FlagUntargetable) {
		t.Error("逃跑后宠物应被标记 FlagUntargetable（不再被 AI 选中）")
	}
	// 敌方多轮选目标都不得选中逃跑者及其宠物。
	for i := 0; i < 30; i++ {
		target := srv.Fight().enemyPickTarget(fs, fs.Enemies[0].ID)
		if target == int32(stB.UID) || target == petB {
			t.Fatalf("逃跑后敌方仍选中已退出目标 %d", target)
		}
	}
	// 留下的玩家必须收到一条完整动作组里的宠物 83。独立 83 在客户端会被
	// `if cur_action then` 静默丢弃，宠物会一直留在战斗场景并显示「准备中」。
	framesA := drainFrames(chA, 300*time.Millisecond)
	joined := joinedPayload(framesA)
	wantGroup := "7,escape;1;83," + strconv.FormatInt(int64(petB), 10) + ";2;8"
	if !containsString(joined, wantGroup) {
		t.Errorf("留下玩家未收到动作组内宠物退场帧 %q：\n%s", wantGroup, joined)
	}
	// 逃跑者自己的客户端必须先收到 61「战斗结束,逃跑」再收 28 回场：
	// 61 走客户端演绎队列（83 演出播完才拆场），28 排在它之后到达。
	framesB := drainFrames(chB, 2500*time.Millisecond)
	endAt, sceneAt := -1, -1
	endPayload := ""
	for i, p := range framesB {
		if s := fightMsgPayload(p); endAt < 0 && strings.Contains(s, "战斗结束") {
			endAt, endPayload = i, s
		}
		if sceneAt < 0 && payloadPID(p) == 28 {
			sceneAt = i
		}
	}
	if endAt < 0 {
		t.Fatalf("逃跑者未收到个人「战斗结束」收场包：\n%s", joinedPayload(framesB))
	}
	if !strings.Contains(endPayload, "逃跑") {
		t.Errorf("单人逃跑收场结果词应为「逃跑」，实得 %q", endPayload)
	}
	if sceneAt < 0 {
		t.Fatalf("逃跑者未收到 28 回场：\n%s", joinedPayload(framesB))
	}
	if endAt > sceneAt {
		t.Errorf("「战斗结束」必须先于 28 回场：end=%d scene=%d", endAt, sceneAt)
	}
	fs.killTurnTimer()
}

// TestLastEscapeLeavesFightOnce 真机回归（2026-12-04 19:33 录像）：最后一名
// 参战者逃跑时，FinishFight 已经排了「61 收场 + 回场重建」；若
// exitPlayerFromFight 再 leaveFightTo 一次，同玩家会在 0s 与 5.5s 各走一遍
// 完整 reenterScene，客户端角色实体二次重建后看不到人物。收场包与 28 回场
// 帧必须各只出现一次。
func TestLastEscapeLeavesFightOnce(t *testing.T) {
	srv, sess, ch, st := newFinalFixture(t, 304101)
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	defer fs.killTurnTimer()
	drainFrames(ch, 80*time.Millisecond)

	fs.Ctx.SetFlag(int32(st.UID), FlagEscapeRequested)
	srv.Fight().settleEscape(fs, sess)

	if !fs.Finishing {
		t.Fatal("最后一名参战者逃跑后应进入收场")
	}
	// 回场交给 FinishFight 的延迟路径，不能在这里同步清掉 sess.battle。
	if sess.battle != fs {
		t.Fatalf("最后一名参战者逃跑后不应在 exitPlayerFromFight 内同步回场，battle=%v", sess.battle)
	}

	frames := drainFrames(ch, 2500*time.Millisecond)
	enterScene, ends := 0, 0
	for _, p := range frames {
		if payloadPID(p) == 28 {
			enterScene++
		}
		if strings.Contains(fightMsgPayload(p), "战斗结束") {
			ends++
		}
	}
	if ends != 1 {
		t.Errorf("「战斗结束」收场包应只出现 1 次，实得 %d", ends)
	}
	if enterScene != 1 {
		t.Errorf("回场 28 应只出现 1 次（重复 reenterScene 会导致角色不可见），实得 %d", enterScene)
	}
	if sess.battle != nil {
		t.Error("延迟收场完成后 sess.battle 应清空")
	}
}

func containsString(s, sub string) bool {
	return strings.Contains(s, sub)
}

// waitBattleCleared 等 sess.battle 被清空：单人逃跑退出改成「61 收场 →
// 演出窗口 fightEscapeReplayWait → 异步 leaveFightTo」后，回场不再同步完成，
// 断言侧必须等它落地。
func waitBattleCleared(t *testing.T, sess *session, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if sess.getBattle() == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
