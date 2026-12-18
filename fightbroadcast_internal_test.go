package fs2server

// fightbroadcast_internal_test.go —— S2-B 发包通道：多玩家（双人）等价测试。
//
// 生产入口 StartFight 仍是单人（S3 才加 StartPartyFight），所以这里手工构造
// 一份两人共享的 BattleState（两个 FightPlayer + Participants + OpOwner + Ctx
// 登记），并把两条 captureSession 登记进 fs.Sessions（测试环境不注册 byUID，
// 正是 Sessions 表要覆盖的场景）。开战发包段抽成 sendBattleOpenFrames，双人
// 战斗可直接驱动它验证广播/单发分离；回合内 helper（localOperators/flushSkull）
// 直接调用即可。

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

type partyFixture struct {
	srv   *Server
	fs    *BattleState
	sessA *session
	chA   <-chan []byte
	sessB *session
	chB   <-chan []byte
	a, b  *FightPlayer
}

// newPartyFixture 构造两人参战的最小 BattleState（各带独立存档、无灵兽/法宝）。
func newPartyFixture(t *testing.T) *partyFixture {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sessA, chA := captureSession(t, srv)
	sessB, chB := captureSession(t, srv)

	mkState := func(uid uint32, name string, icon int32, hp, mp uint32) *PlayerState {
		st := &PlayerState{
			UID: uid, UMS: name, Name: name, Icon: icon,
			Level: 60, JIngjie: 3, School: 1,
			HPMax: hp, HP: hp, MPMax: mp, MP: mp, SceneState: SceneState{SceneID: 1002, PosX: 1, PosY: 2}, Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
		}
		st.Normalize()
		st.FightSummonID = 0
		st.FightFabaoID = 0
		return st
	}
	stA := mkState(200001, "甲", 10001, 12800, 6400)
	stB := mkState(200002, "乙", 10002, 10000, 5000)
	stA.Skills = []uint32{1110103, 1110203}
	stB.Skills = []uint32{1110301, 1110401}

	sessA.actor = &PlayerActor{UID: stA.UID, State: stA}
	sessB.actor = &PlayerActor{UID: stB.UID, State: stB}

	fs := &BattleState{
		Active: true, Turn: 1, Zhado: true,
		CD:             map[string]int32{},
		PendingCharges: map[int32]*CastPlan{},
		Sessions:       map[uint32]*session{},
	}
	mkPlayer := func(st *PlayerState, order int32) *FightPlayer {
		return &FightPlayer{
			UID: st.UID, St: st, HeroFID: int32(st.UID), Order: order,
			MaxHP: int32(st.HPMax), HP: int32(st.HPMax),
			MaxMP: int32(st.MPMax), MP: int32(st.MPMax),
			BackScene: st.SceneID, BackX: st.PosX, BackY: st.PosY,
		}
	}
	a := mkPlayer(stA, fightSelfOrder)
	b := mkPlayer(stB, fightSelfOrder+1)
	fs.addPlayer(a)
	fs.addPlayer(b)
	fs.Participants = []int32{a.HeroFID, b.HeroFID}
	fs.LeaderUID = stA.UID

	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(a.HeroFID, UnitHero, 1, a.Order)
	fs.Ctx.RegisterAt(b.HeroFID, UnitHero, 1, b.Order)
	fs.Enemies = []*FightEnemy{{
		ID: zhanmoFighterID, Name: "斩妖怪", Shape: 21001,
		HP: fightEnemyHP, MaxHP: fightEnemyHP, MP: fightEnemyHP / 2, MaxMP: fightEnemyHP / 2, Order: 13,
	}}
	fs.Ctx.RegisterAt(zhanmoFighterID, UnitEnemy, 2, 13)
	fs.Ctx.SetSource(fs)

	fs.Sessions[stA.UID] = sessA
	fs.Sessions[stB.UID] = sessB
	sessA.battle = fs
	sessB.battle = fs

	t.Cleanup(func() { fs.killTurnTimer() })
	return &partyFixture{srv: srv, fs: fs, sessA: sessA, chA: chA, sessB: sessB, chB: chB, a: a, b: b}
}

func joinedPayload(frames [][]byte) string {
	var b strings.Builder
	for _, p := range frames {
		b.WriteString(fightMsgPayload(p))
		b.WriteByte('\n')
	}
	return b.String()
}

// TestPartyStartReplayOnlyTarget：顶号/重连重放（only=uid）必须把完整开场快照
// 只发给目标玩家，其他队员零收帧；否则客户端没有 60 会丢弃后续所有战斗帧（H-1）。
func TestPartyStartReplayOnlyTarget(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, f.b.UID)
	fa := drainFrames(f.chA, 120*time.Millisecond)
	fb := drainFrames(f.chB, 120*time.Millisecond)

	if len(fa) != 0 {
		t.Fatalf("重放只应发给目标玩家，甲却收到 %d 帧: %s", len(fa), joinedPayload(fa))
	}
	if countCmd(fb, "60") == 0 {
		t.Fatal("目标玩家未收到 60 开战帧")
	}
	if countCmd(fb, "62") < 3 {
		t.Fatalf("目标玩家应收到全部单位 62（2 英雄 + 1 敌人），实得 %d 条", countCmd(fb, "62"))
	}
	if countCmd(fb, "15") == 0 {
		t.Fatal("目标玩家未收到 15 初始血蓝帧")
	}
	if countCmd(fb, "66") == 0 || countCmd(fb, "6") == 0 {
		t.Fatal("目标玩家未收到 66/6 可操作与就绪帧")
	}
	// 67/70 只应包含目标玩家自己的面板（乙），不能串到甲。
	if all := joinedPayload(fb); strings.Contains(all, "67,200001,") ||
		strings.Contains(all, "70,200001,") {
		t.Fatalf("重放串号：目标玩家收到了甲的面板: %s", all)
	}
}

// TestPartyStartBroadcastsWorld 开战包 60/65/62 必须发到每个参战玩家，且每个
// 英雄的 62 入场帧对所有人可见（S2-14）。
func TestPartyStartBroadcastsWorld(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	for name, frames := range map[string][][]byte{"A": fa, "B": fb} {
		all := joinedPayload(frames)
		if countCmd(frames, "60") == 0 {
			t.Fatalf("%s 未收到 60 开战帧", name)
		}
		if countCmd(frames, "65") == 0 {
			t.Fatalf("%s 未收到 65 战斗目的帧", name)
		}
		for _, fid := range []string{"200001", "200002"} {
			if !strings.Contains(all, "62,"+fid+",") {
				t.Fatalf("%s 的帧流缺英雄 62（fid=%s）：\n%s", name, fid, all)
			}
		}
	}
}

// TestParty15ForAllFids 15 初始血蓝必须覆盖所有参战英雄 fid（S2-15）。
func TestParty15ForAllFids(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	frames := drainFrames(f.chA, 100*time.Millisecond)

	init := ""
	for _, p := range frames {
		if s := fightMsgPayload(p); strings.Contains(s, fmt.Sprintf("15,%d,iHpMax", f.a.HeroFID)) {
			init = s
			break
		}
	}
	if init == "" {
		t.Fatal("未找到 15 初始血蓝帧")
	}
	want := []string{
		fmt.Sprintf("15,%d,iHpMax,%d", f.a.HeroFID, f.a.MaxHP),
		fmt.Sprintf("15,%d,iHp,%d", f.a.HeroFID, f.a.HP),
		fmt.Sprintf("15,%d,iMpMax,%d", f.a.HeroFID, f.a.MaxMP),
		fmt.Sprintf("15,%d,iHpMax,%d", f.b.HeroFID, f.b.MaxHP),
		fmt.Sprintf("15,%d,iHp,%d", f.b.HeroFID, f.b.HP),
		fmt.Sprintf("15,%d,iMpMax,%d", f.b.HeroFID, f.b.MaxMP),
	}
	for _, w := range want {
		if !strings.Contains(init, w) {
			t.Fatalf("15 帧缺 %q：\n%s", w, init)
		}
	}
}

// TestPartyFabao64 每个 player 的法宝各发一条 64（fabao_id,owner,type,jingjie），
// 且全员可见（S2-16）。
func TestPartyFabao64(t *testing.T) {
	f := newPartyFixture(t)

	faA := NewFabaoInstance(104)
	faA.FabaoID = 71
	f.a.St.FabaoList = []FabaoInstance{faA}
	f.a.FabaoFID = fabaoFighterID(f.a.UID, 71)
	f.fs.OpOwner[f.a.FabaoFID] = f.a.UID
	f.fs.Ctx.RegisterAt(f.a.FabaoFID, UnitFabao, 1, fightFabaoOrder)

	faB := NewFabaoInstance(101)
	faB.FabaoID = 72
	f.b.St.FabaoList = []FabaoInstance{faB}
	f.b.FabaoFID = fabaoFighterID(f.b.UID, 72)
	f.fs.OpOwner[f.b.FabaoFID] = f.b.UID
	f.fs.Ctx.RegisterAt(f.b.FabaoFID, UnitFabao, 1, fightFabaoOrder)

	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)
	wantA := fmt.Sprintf("64,%d,%d,104,1", fabaoFighterID(f.a.UID, 71), f.a.UID)
	wantB := fmt.Sprintf("64,%d,%d,101,1", fabaoFighterID(f.b.UID, 72), f.b.UID)
	for name, frames := range map[string][][]byte{"A": fa, "B": fb} {
		all := joinedPayload(frames)
		if !strings.Contains(all, wantA) || !strings.Contains(all, wantB) {
			t.Fatalf("%s 应同时收到两条 64（%q/%q）：\n%s", name, wantA, wantB, all)
		}
	}
}

// TestPartyPanelPerOwner 67/70 按 owner 单发：A 的面板绝不能出现 B 的英雄 id（反之亦然）。
func TestPartyPanelPerOwner(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	ownA := fmt.Sprintf("%d", f.a.UID)
	ownB := fmt.Sprintf("%d", f.b.UID)
	allA := joinedPayload(fa)
	allB := joinedPayload(fb)
	if !strings.Contains(allA, "67,"+ownA+",") || !strings.Contains(allA, "70,"+ownA+",") {
		t.Fatalf("A 缺自己的 67/70 面板：\n%s", allA)
	}
	if strings.Contains(allA, "67,"+ownB+",") || strings.Contains(allA, "70,"+ownB+",") {
		t.Fatalf("A 收到了 B 的 67/70 面板（串台）：\n%s", allA)
	}
	if !strings.Contains(allB, "67,"+ownB+",") || !strings.Contains(allB, "70,"+ownB+",") {
		t.Fatalf("B 缺自己的 67/70 面板：\n%s", allB)
	}
	if strings.Contains(allB, "67,"+ownA+",") || strings.Contains(allB, "70,"+ownA+",") {
		t.Fatalf("B 收到了 A 的 67/70 面板（串台）：\n%s", allB)
	}
}

// TestParty66Personalized 66 按玩家个性化：A 的 66 只含本机英雄 fid，不含 B。
func TestParty66Personalized(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	lineA := fightCmdLine(fa, "66")
	lineB := fightCmdLine(fb, "66")
	if want := fmt.Sprintf("66,%d", f.a.UID); lineA != want {
		t.Fatalf("A 的 66 应为 %q，实得 %q", want, lineA)
	}
	if want := fmt.Sprintf("66,%d", f.b.UID); lineB != want {
		t.Fatalf("B 的 66 应为 %q，实得 %q", want, lineB)
	}
	if strings.Contains(joinedPayload(fa), fmt.Sprintf("66,%d", f.b.UID)) {
		t.Fatal("A 的 66 混入了 B 的 fid（会切到别人的操作面板）")
	}
	if strings.Contains(joinedPayload(fb), fmt.Sprintf("66,%d", f.a.UID)) {
		t.Fatal("B 的 66 混入了 A 的 fid")
	}
}

// TestPartyReadyFrames 6 就绪帧只发本机 op：A 只收 6,A（两轮），绝不收 6,B。
func TestPartyReadyFrames(t *testing.T) {
	f := newPartyFixture(t)
	f.srv.Fight().sendBattleOpenFrames(f.fs, 0)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	sixA := fightCmdLines(fa, "6")
	sixB := fightCmdLines(fb, "6")
	wantA := fmt.Sprintf("6,%d", f.a.UID)
	wantB := fmt.Sprintf("6,%d", f.b.UID)
	if n := countStr(sixA, wantA); n != 2 {
		t.Fatalf("A 应收到 2 条 %q（66 后 + 16,60 后），实得 %d：%v", wantA, n, sixA)
	}
	if n := countStr(sixB, wantB); n != 2 {
		t.Fatalf("B 应收到 2 条 %q，实得 %d：%v", wantB, n, sixB)
	}
	if countStr(sixA, wantB) != 0 {
		t.Fatalf("A 收到了 B 的 6 就绪帧（串台）：%v", sixA)
	}
	if countStr(sixB, wantA) != 0 {
		t.Fatalf("B 收到了 A 的 6 就绪帧：%v", sixB)
	}
}

// TestPartySkullSoulPerHolder 74/75 只发给资源持有者本人：A 持掠骨只 A 收 75，
// B 持化魄只 B 收 74，互不串台（S2-21）。
func TestPartySkullSoulPerHolder(t *testing.T) {
	f := newPartyFixture(t)
	// A 的英雄持掠骨 131060，B 的英雄持化魄 132080。
	f.fs.Ctx.SetPassives(f.a.HeroFID, []string{"131060"})
	f.fs.Ctx.SetPassives(f.b.HeroFID, []string{"132080"})

	f.fs.Ctx.AddResource(f.a.HeroFID, "skull", 4)
	f.fs.Ctx.MarkSkullDirty()
	f.srv.Fight().flushSkull(f.sessA, false)
	fa := drainFrames(f.chA, 80*time.Millisecond)
	fb := drainFrames(f.chB, 80*time.Millisecond)
	if want := fmt.Sprintf("75,%d,4", f.a.HeroFID); !strings.Contains(joinedPayload(fa), want) {
		t.Fatalf("A（骷髅持有者）应收到 %q：\n%s", want, joinedPayload(fa))
	}
	if strings.Contains(joinedPayload(fb), "75,") {
		t.Fatalf("B 不该收到 A 的骷髅数：\n%s", joinedPayload(fb))
	}

	f.fs.Ctx.AddResource(f.b.HeroFID, "soul", 5)
	f.fs.Ctx.MarkSoulDirty()
	f.srv.Fight().flushSoul(f.sessB, false)
	fa = drainFrames(f.chA, 80*time.Millisecond)
	fb = drainFrames(f.chB, 80*time.Millisecond)
	if want := fmt.Sprintf("74,%d,5", f.b.HeroFID); !strings.Contains(joinedPayload(fb), want) {
		t.Fatalf("B（灵魂持有者）应收到 %q：\n%s", want, joinedPayload(fb))
	}
	if strings.Contains(joinedPayload(fa), "74,") {
		t.Fatalf("A 不该收到 B 的灵魂数：\n%s", joinedPayload(fa))
	}
}

func countStr(list []string, want string) int {
	n := 0
	for _, s := range list {
		if s == want {
			n++
		}
	}
	return n
}
