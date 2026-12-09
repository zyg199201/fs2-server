package fs2server

import "testing"

// fightparty_internal_test.go —— S2-A 测试辅助：手工构图测试用最小 FightPlayer。
// 生产路径由 StartFight 建立参战者；这里只服务历史单测的 `&BattleState{...}` 构图。

// newSoloBattleStateForTest 构造只含一名参战英雄、尚未开战的 BattleState。
func newSoloBattleStateForTest(uid uint32) *BattleState {
	fs := &BattleState{}
	p := &FightPlayer{UID: uid, HeroFID: int32(uid)}
	fs.addPlayer(p)
	fs.Participants = []int32{int32(uid)}
	fs.LeaderUID = uid
	return fs
}

// soloPlayerForTest 取队长 FightPlayer；未参战时补建（兼容只写了 uid 的构图）。
func soloPlayerForTest(fs *BattleState) *FightPlayer {
	uid := fs.primaryUID()
	if p := fs.playerOfUID(uid); p != nil {
		return p
	}
	for _, p := range fs.Players {
		if p != nil {
			return p
		}
	}
	p := &FightPlayer{UID: uid, HeroFID: int32(uid)}
	fs.addPlayer(p)
	if fs.LeaderUID == 0 {
		fs.LeaderUID = uid
	}
	if len(fs.Participants) == 0 {
		fs.Participants = []int32{int32(uid)}
	}
	return p
}

// heroStForTest 取队长存档状态（无则补建）。
func heroStForTest(fs *BattleState) *PlayerState {
	p := soloPlayerForTest(fs)
	if p.St == nil {
		p.St = &PlayerState{UID: p.UID}
	}
	return p.St
}

// TestFightPlayerAccessors S2-3 访问器契约：uid/fid 双向反查、owner 归属、
// 存活列表顺序与全灭判定，并验证 nil Players/OpOwner 的容忍度。
func TestFightPlayerAccessors(t *testing.T) {
	// nil 状态不得 panic。
	var nilFS *BattleState
	if nilFS.playerOfUID(1) != nil || nilFS.playerOfFID(1) != nil || nilFS.allHeroesDead() != true {
		t.Fatal("nil BattleState 访问器应安全返回零值")
	}
	if _, ok := nilFS.ownerOfFID(1); ok {
		t.Fatal("nil BattleState ownerOfFID 应返回 false")
	}

	fs := &BattleState{}
	p1 := &FightPlayer{UID: 11, HP: 100, MaxHP: 100, SummonFIDs: []int32{1101}}
	p2 := &FightPlayer{UID: 22, HP: 0, MaxHP: 100}
	fs.addPlayer(p1)
	fs.addPlayer(p2)
	fs.Participants = []int32{p1.HeroFID, p2.HeroFID}
	fs.LeaderUID = p1.UID
	fs.OpOwner[1101] = p1.UID // 灵兽归属

	if got := fs.playerOfUID(11); got != p1 {
		t.Fatalf("playerOfUID(11)=%p want %p", got, p1)
	}
	if got := fs.playerOfFID(p1.HeroFID); got != p1 {
		t.Fatalf("playerOfFID(hero)=%p want %p", got, p1)
	}
	if got := fs.playerOfFID(1101); got != nil {
		t.Fatalf("灵兽 fid 不属于英雄分派，应返回 nil，实得 %p", got)
	}
	if uid, ok := fs.ownerOfFID(1101); !ok || uid != 11 {
		t.Fatalf("ownerOfFID(灵兽)=(%d,%v) want (11,true)", uid, ok)
	}
	if uid, ok := fs.ownerOfFID(p2.HeroFID); !ok || uid != 22 {
		t.Fatalf("ownerOfFID(英雄)=(%d,%v) want (22,true)", uid, ok)
	}

	// 存活列表按 Participants 顺序，p2 HP=0 被过滤。
	alive := fs.aliveHeroes()
	if len(alive) != 1 || alive[0] != p1.HeroFID {
		t.Fatalf("aliveHeroes=%v want [%d]", alive, p1.HeroFID)
	}
	if fs.allHeroesDead() {
		t.Fatal("仍有存活英雄时 allHeroesDead 应为 false")
	}
	p1.HP = 0
	if !fs.allHeroesDead() {
		t.Fatal("全员阵亡时 allHeroesDead 应为 true")
	}
	if fs.primaryHP() != 0 {
		t.Fatalf("primaryHP 应读队长血量 0，实得 %d", fs.primaryHP())
	}
}
