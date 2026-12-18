package fs2server

// lineup_party_internal_test.go —— 组队阵法接入 StartPartyFight 的端到端回归：
// 站位按阵眼（人k/宠k → 62 order），加成按队长该阵等级叠加到全队英雄。

import (
	"strings"
	"testing"
	"time"
)

// TestPartyFightLineupSeats 双人组队、阵法 1001（3 级）：
//   - 队长 pos0 英雄站位 = 人1 阵眼 1，队员 pos1 = 人2 阵眼 5；
//   - 62 帧里两人的 order 必须分别是 1 和 5（客户端据此摆位）；
//   - 队长 3 级 → 人1 攻击 +400、人2 强风 +400，全队英雄都吃；
//   - 无阵法时回到旧槽位表（8/9），逐帧等价。
func TestPartyFightLineupSeats(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, chA, stA := newFinalSession(t, srv, 400001)
	sessB, chB, stB := newFinalSession(t, srv, 400002)
	stA.Name, stB.Name = "甲", "乙"
	srv.World.Register(sessA.actor)
	srv.World.Register(sessB.actor)
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(stA.UID) == nil || !srv.Teams.HandleJoin(stB.UID, stA.UID) {
		t.Fatal("建队失败")
	}
	// 队长学会 1001 到 3 级；队员自己的阵法等级不影响加成。
	stA.Lineups = map[int32]LineupState{1001: {Level: 3}}
	stA.LineupDefault = 1001
	if _, ok := srv.Teams.SetLineup(stA.UID, 1001); !ok {
		t.Fatal("设置队伍阵法失败")
	}

	fs := srv.Fight().StartPartyFight(sessA, []int32{int32(stA.UID), int32(stB.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	defer fs.killTurnTimer()

	if fs.LineupID != 1001 || fs.LineupLevel != 3 {
		t.Fatalf("战斗阵法 = %d 级 %d，应为 1001/3", fs.LineupID, fs.LineupLevel)
	}
	if p := fs.playerOfFID(int32(stA.UID)); p == nil || p.Order != 1 {
		t.Fatalf("队长英雄站位 = %+v，应为 1", p)
	}
	if p := fs.playerOfFID(int32(stB.UID)); p == nil || p.Order != 5 {
		t.Fatalf("队员英雄站位 = %+v，应为 5", p)
	}

	// 属性：两英雄都在阵里，各拿人1 攻击 400 + 人2 强风 400。
	if got, ok := fs.Attr(int32(stA.UID), "iAttack"); !ok || got != stA.Attrs["iAttack"]+400 {
		t.Fatalf("队长攻击 = %d,%v，应为 %d（基础+400）", got, ok, stA.Attrs["iAttack"]+400)
	}
	if got, ok := fs.Attr(int32(stB.UID), "iQiangfeng"); !ok || got != stB.Attrs["iQiangfeng"]+400 {
		t.Fatalf("队员强风 = %d,%v，应为 %d", got, ok, stB.Attrs["iQiangfeng"]+400)
	}
	if got, ok := fs.Attr(int32(stB.UID), "iAttack"); !ok || got != stB.Attrs["iAttack"]+400 {
		t.Fatalf("队员攻击 = %d,%v，应为 %d", got, ok, stB.Attrs["iAttack"]+400)
	}

	framesA := drainFrames(chA, 100*time.Millisecond)
	all := joinedPayload(framesA)
	if !strings.Contains(all, "62,"+"400001"+",甲,1,1,") {
		t.Errorf("缺队长 62 站位 1：\n%s", all)
	}
	if !strings.Contains(all, "62,"+"400002"+",乙,1,5,") {
		t.Errorf("缺队员 62 站位 5：\n%s", all)
	}
	_ = drainFrames(chB, 100*time.Millisecond)
}

// TestPartyFightNoLineup 无阵法时站位回旧槽位表（8/9），不叠加阵法属性。
func TestPartyFightNoLineup(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sessA, _, stA := newFinalSession(t, srv, 400011)
	sessB, _, stB := newFinalSession(t, srv, 400012)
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
	defer fs.killTurnTimer()
	if fs.LineupID != 0 {
		t.Fatalf("无阵法 LineupID=%d", fs.LineupID)
	}
	if p := fs.playerOfFID(int32(stA.UID)); p == nil || p.Order != fightSlotHeroOrder(fightSlotForIndex(0)) {
		t.Fatalf("队长旧站位 = %+v", p)
	}
	if p := fs.playerOfFID(int32(stB.UID)); p == nil || p.Order != fightSlotHeroOrder(fightSlotForIndex(1)) {
		t.Fatalf("队员旧站位 = %+v", p)
	}
	if got, _ := fs.Attr(int32(stA.UID), "iAttack"); got != 300 {
		t.Fatalf("无阵法攻击 = %d，应为 300", got)
	}
}
