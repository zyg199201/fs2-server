package fs2server

// lineup_config_internal_test.go —— 组队阵法：配置解析、站位映射、属性加成、
// 队伍 339 回显的内部测试（2026-12-13）。

import "testing"

// TestLineupItemRule 六张阵图的右键规则：effect=lineup_skill、目标阵 id 正确、
// 每张图 +5 熟练（与客户端物品说明一致）。
func TestLineupItemRule(t *testing.T) {
	want := map[string]int32{
		"ZH00087": 1001, "ZH00088": 1002, "ZH00089": 1003,
		"ZH00090": 1004, "ZH00091": 1005, "ZH00092": 1006,
	}
	for ct, id := range want {
		r, ok := RuleForItem(ct)
		if !ok {
			t.Fatalf("%s 未命中物品规则", ct)
		}
		if r.Effect != "lineup_skill" || r.Lineup != id {
			t.Fatalf("%s 规则 effect=%q lineup=%d，应为 lineup_skill/%d", ct, r.Effect, r.Lineup, id)
		}
		if r.Exp != int(LineupSkillItemGain) {
			t.Fatalf("%s 熟练 += %d，应为 %d", ct, r.Exp, LineupSkillItemGain)
		}
	}
}

// TestLineupConfigParse 校验 info_zhenfa/info_zhenyan 的解析结果。
func TestLineupConfigParse(t *testing.T) {
	ids := LineupIDs()
	if len(ids) != 6 {
		t.Fatalf("阵法数量 %d，应为 6", len(ids))
	}
	cfg, ok := LineupCfgOf(1001)
	if !ok || cfg.Name != "山河社稷阵" {
		t.Fatalf("1001 配置 = %+v ok=%v", cfg, ok)
	}

	eye, ok := LineupEyeAt(1001, 1)
	if !ok || !eye.IsPerson() || eye.SeatIndex() != 1 {
		t.Fatalf("1001 眼1 = %+v ok=%v", eye, ok)
	}
	if eye.Attr != "iAttack" {
		t.Fatalf("1001 眼1 属性 = %q，应为 iAttack", eye.Attr)
	}
	want := []int64{50, 150, 400, 900, 1650}
	for i, v := range want {
		if eye.High[i] != v {
			t.Fatalf("1001 眼1 第 %d 档上限 = %d，应为 %d", i+1, eye.High[i], v)
		}
	}
	if got := eye.ValueAtLevel(3); got != 400 {
		t.Fatalf("1001 眼1 3 级加成 = %d，应为 400", got)
	}

	// 空位：1001 眼3 无 seat，不参与站位。
	if e3, _ := LineupEyeAt(1001, 3); e3.Attr != "" || e3.SeatSuffix != "" {
		t.Fatalf("1001 眼3 应为空位，实得 %+v", e3)
	}
	// 每阵 15 个阵眼齐全（含 5 空位）。
	for _, id := range ids {
		for o := int32(1); o <= LineupMaxOrder; o++ {
			if _, ok := LineupEyeAt(id, o); !ok {
				t.Fatalf("阵 %d 缺阵眼 %d", id, o)
			}
		}
	}
	// 属性键必须映射到服务端战斗属性（解析期未映射的属性会留空并打日志）。
	if e, _ := LineupEyeAt(1001, 13); e.Attr != "iWuliBaojiji" {
		t.Fatalf("1001 眼13 物理暴击键 = %q", e.Attr)
	}
}

// TestLineupSeatOrder 队伍 pos（0..4）→ 人k/宠k 阵眼号。
func TestLineupSeatOrder(t *testing.T) {
	cases := []struct {
		lineup int32
		pet    bool
		pos    int32
		want   int32
	}{
		{1001, false, 0, 1}, {1001, true, 0, 2},
		{1001, false, 1, 5}, {1001, true, 1, 4},
		{1001, false, 2, 12}, {1001, true, 2, 6},
		{1001, false, 3, 13}, {1001, true, 3, 8},
		{1001, false, 4, 14}, {1001, true, 4, 10},
	}
	for _, c := range cases {
		got, ok := LineupSeatOrder(c.lineup, c.pet, c.pos)
		if !ok || got != c.want {
			t.Fatalf("阵 %d pet=%v pos=%d → %d,%v，应为 %d", c.lineup, c.pet, c.pos, got, ok, c.want)
		}
	}
	if _, ok := LineupSeatOrder(1001, false, 5); ok {
		t.Fatal("pos 5 越界应返回 false")
	}
	if _, ok := LineupSeatOrder(0, false, 0); ok {
		t.Fatal("无阵法应返回 false")
	}
}

// TestPickFreeOrder 阵眼冲突时按 1..15 找空位，绝不产生重复站位。
func TestPickFreeOrder(t *testing.T) {
	used := map[int32]bool{}
	if got := pickFreeOrder(3, used); got != 3 {
		t.Fatalf("空表首选 3 实得 %d", got)
	}
	if got := pickFreeOrder(3, used); got != 4 {
		t.Fatalf("3 已占用应顺延 4，实得 %d", got)
	}
	for _, o := range []int32{1, 2, 4, 5, 6, 7, 8, 9, 10} {
		used[o] = true
	}
	if got := pickFreeOrder(3, used); got != 11 {
		t.Fatalf("3..10 占满应到 11，实得 %d", got)
	}
}

// TestLineupBattleBonus 阵法加成：按队长等级取档上限，只给我方英雄/灵兽，
// 且能引入单位自身没有的属性键；阵法层不污染存档属性表。
func TestLineupBattleBonus(t *testing.T) {
	// 1001 三档：人1 攻击 400、人2 强风 400、人4 物理暴击 103。
	st := &PlayerState{
		UID: 1, Name: "队长", HPMax: 1000, HP: 1000,
		Attrs: map[string]uint64{"iAttack": 100},
	}
	fp := &FightPlayer{UID: 1, HeroFID: 101, St: st, Order: 1, SummonOrder: 2}
	fs := &BattleState{
		Active: true,
		Players: map[uint32]*FightPlayer{
			1: fp,
		},
		LineupID:    1001,
		LineupLevel: 3,
		LineupEyes:  map[int32]int32{1: 101, 5: 101, 13: 101},
	}
	// 人1（自己占）：攻击 100+400。
	if got, ok := fs.Attr(101, "iAttack"); !ok || got != 500 {
		t.Fatalf("英雄攻击 = %d,%v，应为 500", got, ok)
	}
	// 人4 的物理暴击：单位本身没有该键，也要能取到 3 档 103。
	if got, ok := fs.Attr(101, "iWuliBaojiji"); !ok || got != 103 {
		t.Fatalf("物理暴击 = %d,%v，应为 103", got, ok)
	}
	// 全量属性表：叠加后不改存档原表。
	attrs, ok := fs.Attrs(101)
	if !ok {
		t.Fatal("Attrs 应成功")
	}
	if attrs["iAttack"] != 500 {
		t.Fatalf("Attrs 攻击 = %d，应为 500", attrs["iAttack"])
	}
	if st.Attrs["iAttack"] != 100 {
		t.Fatalf("存档属性被污染：iAttack=%d", st.Attrs["iAttack"])
	}
	// 敌方不享受阵法加成（同一阵眼表，非我方 fid）。
	if _, ok := fs.Attr(999, "iAttack"); ok {
		t.Fatal("敌方不应获得阵法加成")
	}
	// 无阵法时逐帧等价：不再叠加。
	fs.LineupID = 0
	if got, _ := fs.Attr(101, "iAttack"); got != 100 {
		t.Fatalf("无阵法攻击 = %d，应为 100", got)
	}
}

// TestLineupStateGrow 熟练成长与等级：每 100 点升 1 级，上限 5 级。
func TestLineupStateGrow(t *testing.T) {
	st := &PlayerState{UID: 1}
	st.NormalizeLineup()
	if len(st.Lineups) != len(LineupIDs()) {
		t.Fatalf("阵法表 %d 项，应为 %d", len(st.Lineups), len(LineupIDs()))
	}
	if lv := st.LineupLevel(1001); lv != 1 {
		t.Fatalf("初始等级 %d，应为 1", lv)
	}
	// 20 张阵图 = 100 熟练 → 2 级。
	for i := 0; i < 20; i++ {
		st.AddLineupSkill(1001, LineupSkillItemGain)
	}
	if lv := st.LineupLevel(1001); lv != 2 {
		t.Fatalf("100 熟练后等级 %d，应为 2", lv)
	}
	// 练到满级后不再增长。
	for i := 0; i < 200; i++ {
		st.AddLineupSkill(1001, LineupSkillItemGain)
	}
	if lv := st.LineupLevel(1001); lv != LineupMaxLevel {
		t.Fatalf("满级 = %d，应为 %d", lv, LineupMaxLevel)
	}
	if rows := LineupInfoRows(st); len(rows) != len(LineupIDs()) {
		t.Fatalf("1070 行数 %d", len(rows))
	}
}

// TestTeamLineupSnapshot 339 的 lineup 字段：建队继承队长默认阵，队长改阵后
// Snapshot 同步（组队阵法在队伍面板显示）。
func TestTeamLineupSnapshot(t *testing.T) {
	w := NewWorld()
	tm := NewTeamManager(w, nil)
	ls := &PlayerState{UID: 1, Name: "队长", LineupsState: LineupsState{LineupDefault: 1002}}
	ls.NormalizeLineup()
	w.Register(&PlayerActor{UID: 1, State: ls,
		In: make(chan Msg, 10), Out: make(chan []byte, 10)})
	w.Register(&PlayerActor{UID: 2, State: &PlayerState{UID: 2, Name: "队员"},
		In: make(chan Msg, 10), Out: make(chan []byte, 10)})
	tm.HandleCreateWithInfo(1, "阵法队", 0, 0)

	team := tm.TeamByID(1)
	if team == nil {
		t.Fatal("建队失败")
	}
	if got := tm.Snapshot(team)["lineup"]; got != int32(1002) {
		t.Fatalf("建队继承默认阵 = %v，应为 1002", got)
	}

	if _, ok := tm.SetLineup(2, 1003); ok {
		t.Fatal("非队长不应能改队伍阵法")
	}
	if _, ok := tm.SetLineup(1, 1003); !ok {
		t.Fatal("队长改阵失败")
	}
	if got := tm.Snapshot(team)["lineup"]; got != int32(1003) {
		t.Fatalf("改阵后 lineup = %v，应为 1003", got)
	}
	if pos, ok := tm.MemberPos(1); !ok || pos != 0 {
		t.Fatalf("队长 pos = %d,%v", pos, ok)
	}
	if leader := tm.LeaderUIDOf(1); leader != 1 {
		t.Fatalf("LeaderUIDOf(1) = %d，应为 1", leader)
	}
}
