package fs2server

import (
	"fmt"
	fabaocfg "fs2server/internal/fabao"
	"path/filepath"
	"testing"
	"time"
)

func writeRankState(t *testing.T, dir string, st *PlayerState) {
	t.Helper()
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatalf("SavePlayer uid=%d: %v", st.UID, err)
	}
}

func newRankTestService(t *testing.T) (*RankingService, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "players")
	return NewRankingService(dir), dir
}

func TestDepartLocation(t *testing.T) {
	if got := len(DepartLocations()); got != 18 {
		t.Fatalf("分系定位条目 = %d, want 18", got)
	}
	cases := []struct {
		school, depart int32
		wantKind       int32
		wantName       string
	}{
		{1, 11, RankTypeStrengthKindOut, "致命"},  // 物理输出
		{2, 12, RankTypeStrengthKindHeal, "无忧"}, // 治疗
		{4, 11, RankTypeStrengthKindOut, "重明"},  // 法术输出
		{1, 13, RankTypeStrengthKindDef, "问强"},  // 防护
		{3, 12, RankTypeStrengthKindHeal, "圣巫"}, // 治疗
		{5, 11, RankTypeStrengthKindOut, "风火"},  // 法术输出
		{6, 12, RankTypeStrengthKindCtrl, "混仪"}, // 控制
	}
	for _, c := range cases {
		st := &PlayerState{School: c.school, Depart: c.depart}
		if got := locationKindOf(st); got != c.wantKind {
			t.Errorf("school=%d depart=%d kind=%d, want %d", c.school, c.depart, got, c.wantKind)
		}
		if got := departmentNameOf(st); got != c.wantName {
			t.Errorf("school=%d depart=%d name=%q, want %q", c.school, c.depart, got, c.wantName)
		}
	}
	if got := locationKindOf(&PlayerState{School: 99, Depart: 11}); got != 0 {
		t.Errorf("未知门派 kind=%d, want 0", got)
	}
}

func TestRankHasData(t *testing.T) {
	empty := []int32{9, 10, 12, 13, 20, 22, 25, 26, 27, 28, 29, 30}
	for _, typ := range empty {
		if rankHasData(typ) {
			t.Errorf("榜 %d 应为空榜", typ)
		}
	}
	real := []int32{1, 2, 3, 4, 5, 6, 7, 8, 11, 14, 15, 16, 17, 21, 23, 24}
	for _, typ := range real {
		if !rankHasData(typ) {
			t.Errorf("榜 %d 应为真实榜", typ)
		}
	}
}

func TestGradeRankSortAndTiebreak(t *testing.T) {
	svc, dir := newRankTestService(t)
	writeRankState(t, dir, &PlayerState{UID: 1, Name: "A", Level: 10, Exp: 5})
	writeRankState(t, dir, &PlayerState{UID: 2, Name: "B", Level: 10, Exp: 9})
	writeRankState(t, dir, &PlayerState{UID: 3, Name: "C", Level: 12, Exp: 0})

	total, rows := svc.Page(RankTypeGradeAll, 0, 1, nil)
	if total != 1 {
		t.Fatalf("total_page = %d, want 1", total)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	want := []uint32{3, 2, 1}
	for i, uid := range want {
		if rows[i].UID != uid || rows[i].Rank != int32(i+1) {
			t.Errorf("row[%d] uid=%d rank=%d, want uid=%d rank=%d",
				i, rows[i].UID, rows[i].Rank, uid, i+1)
		}
	}
}

func TestGradeRankPagination(t *testing.T) {
	svc, dir := newRankTestService(t)
	for i := 1; i <= 11; i++ {
		writeRankState(t, dir, &PlayerState{UID: uint32(i), Name: fmt.Sprint(i), Level: uint32(i)})
	}
	total, rows := svc.Page(RankTypeGradeAll, 0, 1, nil)
	if total != 2 || len(rows) != 10 {
		t.Fatalf("page1 total=%d rows=%d, want 2/10", total, len(rows))
	}
	if rows[0].UID != 11 {
		t.Errorf("page1 row0 uid=%d, want 11", rows[0].UID)
	}
	total, rows = svc.Page(RankTypeGradeAll, 0, 99, nil)
	if total != 2 || len(rows) != 1 || rows[0].UID != 1 {
		t.Fatalf("page99 total=%d rows=%d uid=%d, want 2/1/1", total, len(rows), rows[0].UID)
	}
}

func TestRankFilters(t *testing.T) {
	svc, dir := newRankTestService(t)
	writeRankState(t, dir, &PlayerState{UID: 1, Name: "A", Level: 5, School: 1, JIngjie: 2})
	writeRankState(t, dir, &PlayerState{UID: 2, Name: "B", Level: 6, School: 2, JIngjie: 3})

	_, rows := svc.Page(RankTypeGradeSchool, 1, 1, nil)
	if len(rows) != 1 || rows[0].UID != 1 {
		t.Fatalf("门派榜 rows=%v", rows)
	}
	_, rows = svc.Page(RankTypeJingjieAbility, 3, 1, nil)
	if len(rows) != 1 || rows[0].UID != 2 {
		t.Fatalf("境界榜 rows=%v", rows)
	}
}

func TestStrengthKindRank(t *testing.T) {
	svc, dir := newRankTestService(t)
	st1 := &PlayerState{UID: 1, Name: "A", School: 1, Depart: 11, Attrs: map[string]uint64{"iAttack": 100}}
	st2 := &PlayerState{UID: 2, Name: "B", School: 2, Depart: 12, Attrs: map[string]uint64{"iAttack": 200}}
	writeRankState(t, dir, st1)
	writeRankState(t, dir, st2)

	_, rows := svc.Page(RankTypeStrengthKindOut, 0, 1, nil)
	if len(rows) != 1 || rows[0].UID != 1 || rows[0].SchoolDepartment != "致命" {
		t.Fatalf("输出分榜 rows=%+v", rows)
	}
	_, rows = svc.Page(RankTypeStrengthKindHeal, 0, 1, nil)
	if len(rows) != 1 || rows[0].UID != 2 || rows[0].SchoolDepartment != "无忧" {
		t.Fatalf("治疗分榜 rows=%+v", rows)
	}

	if rank, _ := svc.Personal(RankTypeStrengthKindOut, st1); rank != 1 {
		t.Errorf("本人输出分榜名次=%d, want 1", rank)
	}
	if rank, _ := svc.Personal(RankTypeStrengthKindHeal, st1); rank != 0 {
		t.Errorf("定位不匹配应回 0，实际 %d", rank)
	}
}

func TestXuanGuanRank(t *testing.T) {
	svc, dir := newRankTestService(t)
	writeRankState(t, dir, &PlayerState{UID: 1, Name: "A", JIngjie: 2, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 0}})
	writeRankState(t, dir, &PlayerState{UID: 2, Name: "B", JIngjie: 2, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 7}})
	writeRankState(t, dir, &PlayerState{UID: 3, Name: "C", JIngjie: 3, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 9}})

	_, rows := svc.Page(RankTypeXuanGuan, 2, 1, nil)
	if len(rows) != 1 || rows[0].UID != 2 || rows[0].Score != 7 {
		t.Fatalf("玄关榜 rows=%+v", rows)
	}
	if rank, _ := svc.Personal(RankTypeXuanGuan, &PlayerState{UID: 1, JIngjie: 2, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 0}}); rank != 0 {
		t.Errorf("未上榜个人名次=%d, want 0", rank)
	}
}

func TestSummonRank(t *testing.T) {
	svc, dir := newRankTestService(t)
	st := &PlayerState{
		UID:  1,
		Name: "A",
		SummonState: SummonState{Summons: []SummonInstance{
			{SummonID: 11, TypeID: 11011, Grade: 10, Grow: 2, Att: 100},
			{SummonID: 12, TypeID: 11012, Grade: 20, Grow: 3, Att: 500},
		}},
	}
	writeRankState(t, dir, st)

	_, rows := svc.Page(RankTypeSummonSingle, 0, 1, nil)
	if len(rows) != 2 {
		t.Fatalf("单灵兽榜 rows=%d, want 2", len(rows))
	}
	if rows[0].SummonID != 12 || rows[0].Rank != 1 {
		t.Errorf("单灵兽榜首行=%+v, want summon 12", rows[0])
	}

	_, rows = svc.Page(RankTypeSummonAll, 0, 1, nil)
	if len(rows) != 1 {
		t.Fatalf("灵兽总榜 rows=%d, want 1", len(rows))
	}
	if rows[0].UID != 1 || rows[0].Type != 11012 {
		t.Errorf("灵兽总榜行=%+v, want uid1 type11012", rows[0])
	}
	if rows[0].Score <= 0 {
		t.Errorf("灵兽总榜总值=%d, want >0", rows[0].Score)
	}
}

func TestFabaoRank(t *testing.T) {
	var attackID, assistID uint32
	for _, c := range fabaocfg.FabaoConfigs() {
		if attackID == 0 && c.Type == "攻击" {
			attackID = c.TypeID
		}
		if assistID == 0 && c.Type == "辅助" {
			assistID = c.TypeID
		}
	}
	if attackID == 0 || assistID == 0 {
		t.Skip("法宝配置缺失攻击/辅助样本")
	}

	svc, dir := newRankTestService(t)
	svc.SetOnline(func(uid uint32) bool { return uid == 1 })
	writeRankState(t, dir, &PlayerState{
		UID:  1,
		Name: "A",
		FabaoState: FabaoState{FabaoList: []FabaoInstance{
			{FabaoID: 101, TypeID: attackID, Jingjie: 3},
			{FabaoID: 102, TypeID: assistID, Jingjie: 5},
		}},
	})

	_, rows := svc.Page(RankTypeFabaoAttack, 0, 1, nil)
	if len(rows) != 1 || rows[0].Type != int32(attackID) || rows[0].Online != 1 {
		t.Fatalf("法宝攻击榜 rows=%+v", rows)
	}
	_, rows = svc.Page(RankTypeFabaoAssist, 0, 1, nil)
	if len(rows) != 1 || rows[0].Type != int32(assistID) {
		t.Fatalf("法宝辅助榜 rows=%+v", rows)
	}
}

func TestRankSnapshotModRank(t *testing.T) {
	svc, dir := newRankTestService(t)
	writeRankState(t, dir, &PlayerState{UID: 1, Name: "A", Level: 10})
	writeRankState(t, dir, &PlayerState{UID: 2, Name: "B", Level: 20})

	today := time.Now().In(cstZone).Format("2006-01-02")
	svc.snap = rankSnapshot{
		Date: today,
		Ranks: map[string]map[string]int32{
			"1": {"2": 1, "1": 3},
		},
	}

	_, rows := svc.Page(RankTypeGradeAll, 0, 1, nil)
	if len(rows) != 2 {
		t.Fatalf("rows=%d", len(rows))
	}
	if rows[0].UID != 2 || rows[0].ModRank != 0 {
		t.Errorf("uid2 rank=%d mod=%d, want rank1 mod0", rows[0].Rank, rows[0].ModRank)
	}
	if rows[1].UID != 1 || rows[1].ModRank != -1 {
		t.Errorf("uid1 rank=%d mod=%d, want rank2 mod-1", rows[1].Rank, rows[1].ModRank)
	}
}

func TestEmptyRanks(t *testing.T) {
	svc, _ := newRankTestService(t)
	for _, typ := range []int32{9, 10, 12, 13, 20, 22, 25, 26, 27, 28, 29, 30} {
		total, rows := svc.Page(typ, 0, 1, nil)
		if total != 1 || len(rows) != 0 {
			t.Errorf("空榜 %d total=%d rows=%d, want 1/0", typ, total, len(rows))
		}
		if rank, mod := svc.Personal(typ, &PlayerState{UID: 1}); rank != 0 || mod != 0 {
			t.Errorf("空榜 %d 个人名次=%d/%d, want 0/0", typ, rank, mod)
		}
	}
}

func TestPersonalTotalRank(t *testing.T) {
	svc, dir := newRankTestService(t)
	writeRankState(t, dir, &PlayerState{UID: 1, Name: "A", Level: 10})
	writeRankState(t, dir, &PlayerState{UID: 2, Name: "B", Level: 20})
	self := &PlayerState{UID: 1, Name: "A", Level: 99} // 未落盘，靠本人覆盖
	if rank, _ := svc.Personal(RankTypeGradeAll, self); rank != 1 {
		t.Errorf("本人覆盖后名次=%d, want 1", rank)
	}
}
