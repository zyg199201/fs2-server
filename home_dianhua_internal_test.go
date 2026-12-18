package fs2server

// home_dianhua_internal_test.go —— 他人家园灵物点化（§12）核心规则红测。
// TDD 纪律：这些测试在 homeDianhua 实现之前必须编译失败/失败。

import (
	"testing"
)

// TestHomeDianhuaCore 点化核心：访问者得灵气（基础+科技）、目标计数+1、被访者灵气不变。
func TestHomeDianhuaCore(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	visitor := newHomeTestState()                   // UID 90001
	visitor.Home.Learned = []string{"S104", "S105"} // 点化加成 1+2=3
	before := visitor.Home.Lingqi

	host := newHomeTestState()
	host.UID = 90002
	host.Home.Lingqi = 50
	hostBefore := host.Home.Lingqi

	// 造一座已建成的 L 类灵物地块。
	id := uint32(0)
	host.Home.Buildings = append(host.Home.Buildings, HomeBuilding{
		ID: 99001, Type: "L011", State: 0, ZoneID: 1, X: 0, Y: 0,
	})
	id = 99001

	got, errMsg := Dianhua(visitor, host, id)
	if errMsg != "" {
		t.Fatalf("点化应成功: %s", errMsg)
	}
	// 基础 5 + 科技 3 = 8。
	if got != 8 {
		t.Fatalf("奖励灵气=%d want 8", got)
	}
	if visitor.Home.Lingqi != before+8 {
		t.Fatalf("访问者灵气=%d want %d", visitor.Home.Lingqi, before+8)
	}
	if host.Home.Lingqi != hostBefore {
		t.Fatalf("被访者灵气被改动: %d want %d", host.Home.Lingqi, hostBefore)
	}
	if host.Home.DianhuaCount[id] != 1 {
		t.Fatalf("点化次数=%d want 1", host.Home.DianhuaCount[id])
	}
	// 再点一次，计数累加。
	if _, errMsg := Dianhua(visitor, host, id); errMsg != "" {
		t.Fatalf("第二次点化失败: %s", errMsg)
	}
	if host.Home.DianhuaCount[id] != 2 {
		t.Fatalf("点化次数=%d want 2", host.Home.DianhuaCount[id])
	}
}

// TestHomeDianhuaClamp 灵气加到上限时封顶。
func TestHomeDianhuaClamp(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	visitor := newHomeTestState()
	visitor.Home.Lingqi = visitor.Home.LingqiMax - 2 // 距上限 2
	host := newHomeTestState()
	host.Home.Buildings = append(host.Home.Buildings, HomeBuilding{ID: 99002, Type: "L011", State: 0})

	got, errMsg := Dianhua(visitor, host, 99002)
	if errMsg != "" {
		t.Fatalf("点化失败: %s", errMsg)
	}
	if got != 2 || visitor.Home.Lingqi != visitor.Home.LingqiMax {
		t.Fatalf("封顶异常: 奖励=%d 灵气=%d max=%d", got, visitor.Home.Lingqi, visitor.Home.LingqiMax)
	}
}

// TestHomeDianhuaReject 拒绝条件：建筑不存在、非 L 类、未建成。
func TestHomeDianhuaReject(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	visitor := newHomeTestState()
	before := visitor.Home.Lingqi

	cases := []struct {
		name string
		b    []HomeBuilding
		id   uint32
	}{
		{"建筑不存在", nil, 99999},
		{"非灵物B类", []HomeBuilding{{ID: 99003, Type: "B011", State: 0}}, 99003},
		{"未建成", []HomeBuilding{{ID: 99004, Type: "L011", State: 1}}, 99004},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHomeTestState()
			h.Home.Buildings = tc.b
			_, errMsg := Dianhua(visitor, h, tc.id)
			if errMsg == "" {
				t.Fatalf("应拒绝: %s", tc.name)
			}
			if visitor.Home.Lingqi != before {
				t.Fatalf("拒绝时不应扣/加灵气: %d want %d", visitor.Home.Lingqi, before)
			}
		})
	}
}

// TestHomeDianhuaCountRoundtrip 点化次数随存档序列化往返保留。
func TestHomeDianhuaCountRoundtrip(t *testing.T) {
	dir := t.TempDir()
	st := newHomeTestState()
	st.Home.DianhuaCount = map[uint32]int32{99001: 3, 99002: 7}
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Home.DianhuaCount[99001] != 3 || got.Home.DianhuaCount[99002] != 7 {
		t.Fatalf("点化次数未持久化: %+v", got.Home.DianhuaCount)
	}
	// 老档（无该字段）惰性建表后可用。
	old := newHomeTestState()
	old.Home.DianhuaCount = nil
	old.NormalizeHome()
	if old.Home.DianhuaCount == nil {
		t.Fatal("NormalizeHome 未初始化 DianhuaCount")
	}
}

// TestHomeDianhuaDailyLimit 每个灵物每天最多被点化 10 次（用户 2026-12-09 修正口径）。
func TestHomeDianhuaDailyLimit(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	if got := HomeRule().DianhuaDailyLimit; got != 10 {
		t.Fatalf("每日点化上限=%d want 10", got)
	}
	visitor := newHomeTestState()
	host := newHomeTestState()
	host.UID = 90002
	host.Home.Buildings = append(host.Home.Buildings, HomeBuilding{ID: 99001, Type: "L011", State: 0})

	// 前 10 次成功。
	for i := 0; i < 10; i++ {
		if _, errMsg := Dianhua(visitor, host, 99001); errMsg != "" {
			t.Fatalf("第 %d 次点化应成功: %s", i+1, errMsg)
		}
	}
	if host.Home.DianhuaCount[99001] != 10 {
		t.Fatalf("计数=%d want 10", host.Home.DianhuaCount[99001])
	}
	// 第 11 次拒绝；访问者灵气不再增加。
	before := visitor.Home.Lingqi
	if _, errMsg := Dianhua(visitor, host, 99001); errMsg == "" {
		t.Fatal("第 11 次点化应被拒绝")
	}
	if visitor.Home.Lingqi != before {
		t.Fatalf("超限后不应加灵气: %d want %d", visitor.Home.Lingqi, before)
	}
	if host.Home.DianhuaCount[99001] != 10 {
		t.Fatalf("拒绝后计数不应增加: %d", host.Home.DianhuaCount[99001])
	}
}

// TestHomeDianhuaDailyReset 跨天后当日计数归零，可重新点化。
func TestHomeDianhuaDailyReset(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	visitor := newHomeTestState()
	host := newHomeTestState()
	host.UID = 90002
	host.Home.DianhuaDay = "2020-01-01" // 旧日期
	host.Home.DianhuaCount = map[uint32]int32{99001: 10}
	host.Home.Buildings = append(host.Home.Buildings, HomeBuilding{ID: 99001, Type: "L011", State: 0})

	got, errMsg := Dianhua(visitor, host, 99001)
	if errMsg != "" {
		t.Fatalf("跨天后应可点化: %s", errMsg)
	}
	if got != HomeRule().DianhuaBaseLingqi {
		t.Fatalf("跨天后奖励=%d want %d", got, HomeRule().DianhuaBaseLingqi)
	}
	if host.Home.DianhuaCount[99001] != 1 {
		t.Fatalf("跨天计数应重置为 1，实际=%d", host.Home.DianhuaCount[99001])
	}
	if host.Home.DianhuaDay != activityToday() {
		t.Fatalf("日期未更新: %s want %s", host.Home.DianhuaDay, activityToday())
	}
}

// TestHomeVisitSnapshotIsolation 快照与原件隔离：改快照不影响在线玩家 State。
func TestHomeVisitSnapshotIsolation(t *testing.T) {
	src := newHomeTestState()
	src.Home.Buildings = append(src.Home.Buildings, HomeBuilding{ID: 99001, Type: "L011", State: 0})
	src.Home.DianhuaCount = map[uint32]int32{99001: 2}
	src.Home.Learned = []string{"S104"}

	snap := HomeVisitSnapshot(src)
	if snap == nil || len(snap.Home.Buildings) != 1 {
		t.Fatalf("快照异常: %+v", snap)
	}
	// 改快照的计数/建筑/科技，原件不变。
	snap.Home.DianhuaCount[99001] = 99
	snap.Home.Buildings[0].State = 1
	snap.Home.Learned[0] = "S999"
	if src.Home.DianhuaCount[99001] != 2 {
		t.Fatalf("快照改动污染了原件计数: %d", src.Home.DianhuaCount[99001])
	}
	if src.Home.Buildings[0].State != 0 {
		t.Fatalf("快照改动污染了原件建筑: %d", src.Home.Buildings[0].State)
	}
	if src.Home.Learned[0] != "S104" {
		t.Fatalf("快照改动污染了原件科技: %s", src.Home.Learned[0])
	}
}

// TestHomeDianhuaApplyMsg Apply 在目标 actor 内覆盖计数并存档。
func TestHomeDianhuaApplyMsg(t *testing.T) {
	dir := t.TempDir()
	host := newHomeTestState()
	host.UID = 98002
	host.Home.DianhuaCount = map[uint32]int32{99001: 1}
	counts := map[uint32]int32{99001: 5, 99002: 3}
	actor := &PlayerActor{UID: host.UID, State: host, PlayersDir: dir}

	HomeDianhuaApplyMsg{DianhuaCount: counts, DianhuaDay: "2026-12-09"}.Apply(host, actor)
	if host.Home.DianhuaCount[99001] != 5 || host.Home.DianhuaCount[99002] != 3 {
		t.Fatalf("Apply 未覆盖计数: %+v", host.Home.DianhuaCount)
	}
	if host.Home.DianhuaDay != "2026-12-09" {
		t.Fatalf("Apply 未覆盖日期: %s", host.Home.DianhuaDay)
	}
	// 存档落盘。
	got, err := LoadPlayer(dir, host.UID)
	if err != nil || got.Home.DianhuaCount[99001] != 5 {
		t.Fatalf("Apply 未落盘: got=%+v err=%v", got, err)
	}
}
