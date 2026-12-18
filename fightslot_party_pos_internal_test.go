package fs2server

// fightslot_party_pos_internal_test.go —— 组队默认站位（按队伍头像位）与
// 阵法站位「按阵法标明位置」的守卫：
//
//	1. 槽位表的几何口径：英雄站后排、灵兽站同一列前排；1P 居中 x2，
//	   屏幕从左到右 4P-2P-1P-3P-5P；
//	2. 未设阵法时按 MemberPos 站，不按 participants 下标——队友发起战斗时
//	   发起者排到 participants[0]，按下标会把 1P 挤走；
//	3. 阵法站位必须与 info_zhenyan 里登记的 人k/宠k 号一致（数据驱动，
//	   不是硬编码），且同一 force 内 10 个号互不重复。

import (
	"fmt"
	"strconv"
	"testing"
)

// TestFightSlotTablePosLayout 校验默认槽位表的列/排口径。
func TestFightSlotTablePosLayout(t *testing.T) {
	// 屏幕从左到右：4P-2P-1P-3P-5P
	wantX := []int32{2, 1, 3, 0, 4}
	for pos, slot := range fightSlotTable {
		hero, summon := slot[0], slot[1]
		hx, hy := (hero-1)%5, (hero-1)/5
		sx, sy := (summon-1)%5, (summon-1)/5
		if hx != wantX[pos] {
			t.Errorf("pos%d 英雄列 x=%d，应为 x=%d（4P-2P-1P-3P-5P）", pos, hx, wantX[pos])
		}
		if hy != 1 || sy != 0 {
			t.Errorf("pos%d 英雄应在后排(y=1) 实得 y=%d，灵兽应在前排(y=0) 实得 y=%d", pos, hy, sy)
		}
		if sx != hx {
			t.Errorf("pos%d 灵兽列 x=%d 与英雄列 x=%d 不同列（宠物须与归属玩家同列）", pos, sx, hx)
		}
		if sy != hy-1 {
			t.Errorf("pos%d 灵兽 y=%d 未在英雄 y=%d 的正前方", pos, sy, hy)
		}
	}
}

// TestPartyFightDefaultSlotsByPos 5 人组队、2P 发起（participants 顺序打乱）、
// 未设阵法：站位必须按头像位 1P..5P 落到 8/7/9/6/10。
func TestPartyFightDefaultSlotsByPos(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	uids := []uint32{510001, 510002, 510003, 510004, 510005}
	sess := make([]*session, len(uids))
	sts := make([]*PlayerState, len(uids))
	for i, uid := range uids {
		sess[i], _, sts[i] = newFinalSession(t, srv, uid)
		srv.World.Register(sess[i].actor)
		sts[i].Name = fmt.Sprintf("P%d", i+1)
	}
	srv.Teams = NewTeamManager(srv.World, nil)
	if srv.Teams.HandleCreate(uids[0]) == nil {
		t.Fatal("建队失败")
	}
	for i := 1; i < len(uids); i++ {
		if !srv.Teams.HandleJoin(uids[i], uids[0]) {
			t.Fatalf("P%d 入队失败", i+1)
		}
		if pos, ok := srv.Teams.MemberPos(uids[i]); !ok || pos != int32(i) {
			t.Fatalf("P%d 头像位=%d,%v，应为 %d", i+1, pos, ok, i)
		}
	}

	// 2P 发起，participants 与头像位顺序刻意不同。
	parts := []int32{int32(uids[1]), int32(uids[4]), int32(uids[0]), int32(uids[3]), int32(uids[2])}
	fs := srv.Fight().StartPartyFight(sess[1], parts, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	defer fs.killTurnTimer()
	if fs.LineupID != 0 {
		t.Fatalf("未设阵法 LineupID=%d", fs.LineupID)
	}

	want := map[uint32]int32{
		uids[0]: 8,  // 1P 中列后排
		uids[1]: 7,  // 2P 左一
		uids[2]: 9,  // 3P 右一
		uids[3]: 6,  // 4P 最左
		uids[4]: 10, // 5P 最右
	}
	for uid, order := range want {
		p := fs.playerOfFID(int32(uid))
		if p == nil {
			t.Errorf("uid=%d 未登记 FightPlayer", uid)
			continue
		}
		if p.Order != order {
			t.Errorf("uid=%d 站位 order=%d，应为 %d", uid, p.Order, order)
		}
	}
}

// TestLineupSeatOrderFollowsData 6 个阵 × 5 位 × {人,宠}：
// LineupSeatOrder 必须返回 info_zhenyan 里登记的阵眼号，且号不重复。
func TestLineupSeatOrderFollowsData(t *testing.T) {
	ids := LineupIDs()
	if len(ids) == 0 {
		t.Fatal("阵法配置未加载")
	}
	for _, id := range ids {
		seen := map[int32]bool{}
		for pos := int32(0); pos < TeamMaxSize; pos++ {
			for _, pet := range []bool{false, true} {
				order, ok := LineupSeatOrder(id, pet, pos)
				if !ok {
					t.Fatalf("阵 %d pos%d pet=%v 取不到阵眼", id, pos, pet)
				}
				want := "人"
				if pet {
					want = "宠"
				}
				want += strconv.Itoa(int(pos) + 1)
				eye, ok := LineupEyeAt(id, order)
				if !ok {
					t.Fatalf("阵 %d 阵眼 %d 不存在", id, order)
				}
				if eye.SeatSuffix != want {
					t.Errorf("阵 %d pos%d pet=%v 取到阵眼 %d 座位=%q，应为 %q", id, pos, pet, order, eye.SeatSuffix, want)
				}
				if seen[order] {
					t.Errorf("阵 %d 阵眼 %d 被两个成员位占用", id, order)
				}
				seen[order] = true
			}
		}
		if len(seen) != int(TeamMaxSize)*2 {
			t.Errorf("阵 %d 只占到 %d 个阵眼，应为 %d", id, len(seen), TeamMaxSize*2)
		}
	}
}

// TestLineup1001Seats 山河社稷阵的站位号锁值：客户端阵法面板 wnd_k 即阵眼 k，
// 这些号一旦漂移，玩家看到的阵型就和面板不一致。
func TestLineup1001Seats(t *testing.T) {
	want := []struct {
		pos    int32
		hero   int32
		summon int32
	}{
		{0, 1, 2},
		{1, 5, 4},
		{2, 12, 6},
		{3, 13, 8},
		{4, 14, 10},
	}
	for _, w := range want {
		if got, ok := LineupSeatOrder(1001, false, w.pos); !ok || got != w.hero {
			t.Errorf("1001 pos%d 英雄阵眼=%d,%v，应为 %d", w.pos, got, ok, w.hero)
		}
		if got, ok := LineupSeatOrder(1001, true, w.pos); !ok || got != w.summon {
			t.Errorf("1001 pos%d 灵兽阵眼=%d,%v，应为 %d", w.pos, got, ok, w.summon)
		}
	}
}
