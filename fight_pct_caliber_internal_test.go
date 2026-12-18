package fs2server

// fight_pct_caliber_internal_test.go —— 头顶血蓝百分比的**单一真值源**回归：
//
//	R-1  百分比运算溢出：hp*100 在 hp > 21,474,836 时溢出 int32，
//	     溢出后的负数被下游的「if pct < 0 { pct = 0 }」钳成 0（满血血条直接空）。
//	N-5  口径分裂：同一血量在开战 15 帧 / 伤害帧 / 回蓝帧算出的百分比必须相同，
//	     否则头顶血条在帧之间跳动。
//	A-1/A-2 面板 vs 战斗：装备/心法的加成键必须在战斗里与面板同源。
//
// 所有 iHpPercent / iMpPercent 的出口都必须走 battlePct —— 本文件锁死这条约定。

import (
	"fs2server/internal/config"
	"testing"
)

// TestBattlePctTable 锁死 battlePct 的取整与钳位口径。
func TestBattlePctTable(t *testing.T) {
	cases := []struct {
		name   string
		cur    int32
		max    int32
		expect int32
	}{
		{"满血", 100, 100, 100},
		{"空血", 0, 100, 0},
		{"一半", 50, 100, 50},
		{"上限为 0", 10, 0, 0},
		{"负血量", -5, 100, 0},
		{"超上限", 150, 100, 100},
		{"1/3 向零截断也是 33", 1, 3, 33},
		{"2/3 截断是 66、四舍五入是 67", 2, 3, 67},
		{"奇数分母四舍五入", 1, 2, 50},
		{"R-1 溢出场景（int32 乘法会回绕）", 30000000, 30000000, 100},
	}
	for _, c := range cases {
		if got := battlePct(c.cur, c.max); got != c.expect {
			t.Fatalf("%s: battlePct(%d,%d)=%d，期望 %d", c.name, c.cur, c.max, got, c.expect)
		}
	}
}

// TestBattlePctNoInt32Overflow 证明旧写法会溢出：int32 的 hp*100 回绕成负数，
// 随后被下游的「if pct < 0 { pct = 0 }」钳成 0 —— 满血单位的头顶血条直接空掉。
func TestBattlePctNoInt32Overflow(t *testing.T) {
	// 用变量而非常量：常量会被编译器判为溢出错误拦下，运行时才回绕。
	var hp int32 = 30000000
	var maxHP int32 = 30000000
	naive := hp * 100 / maxHP // int32 运行时运算：回绕成负数
	if naive >= 0 {
		t.Fatalf("前提失效：int32 乘法未回绕（得到 %d），本用例失去意义", naive)
	}
	clamped := naive
	if clamped < 0 {
		clamped = 0
	}
	if clamped != 0 {
		t.Fatalf("前提失效：旧写法钳位后应为 0，实得 %d", clamped)
	}
	if got := battlePct(hp, maxHP); got != 100 {
		t.Fatalf("battlePct(%d,%d)=%d，期望 100（int64 中间量）", hp, maxHP, got)
	}
}

// TestOpenFrameAndDamageFrameSamePercent 锁死「同一血量 = 同一个百分比」：
// 开战 15 帧走 HPInfo，伤害帧走 hpPercentAfter，两者必须一致。
func TestOpenFrameAndDamageFrameSamePercent(t *testing.T) {
	fs := &BattleState{
		Active:         true,
		Players:        map[uint32]*FightPlayer{},
		OpOwner:        map[int32]uint32{},
		Summons:        map[int32]*SummonInstance{},
		SummonAttrMods: map[int32]map[string]int64{},
		Ctx:            NewTurnCtx(),
	}
	const fid = int32(301)
	su := &SummonInstance{SummonID: uint32(fid), HP: 10000, MaxHP: 10000, MP: 500, MaxMP: 500}
	fs.Summons[fid] = su
	fs.SummonAttrMods[fid] = map[string]int64{"iHpMax": 32106}
	fs.Ctx.SetSource(fs)

	// 伤害帧口径（hpPercentAfter）：本次伤害落库后的百分比
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}}
	dmgPct, ok := eng.hpPercentAfter(fid, -3000)
	if !ok {
		t.Fatal("hpPercentAfter 不可用")
	}
	if dmgPct != 17 {
		t.Fatalf("伤害帧百分比=%d，期望 17（7000/42106 四舍五入）", dmgPct)
	}

	// 权威血量落库到 7000 后，任何一帧的开战口径（addProps 取 HPInfo）
	// 必须算出同一个百分比——否则头顶血条会在帧之间跳动。
	su.HP = 7000
	hp, hpMax, ok := fs.HPInfo(fid)
	if !ok {
		t.Fatal("HPInfo 不可用")
	}
	openPct := battlePct(hp, hpMax)
	if openPct != dmgPct {
		t.Fatalf("同一血量两套口径：开战帧 %d%% vs 伤害帧 %d%%（血条会在帧间跳动）", openPct, dmgPct)
	}
}

// TestPanelAndBattleShareXinfaBonusKeys 锁死 A-1/A-2：心法/装备的加成键
// 在战斗侧必须与面板同源（面板显示的值 == 战斗实际生效的值）。
func TestPanelAndBattleShareXinfaBonusKeys(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	// 12 条基础心法：乾坤(攻击) / 刚毅(防御) / 凌波(速度) / 四强 / 四抗 / 紫薇(血蓝上限)
	st := &PlayerState{
		Level: 100,
		Attrs: map[string]uint64{
			"iAttack": 100, "iDefence": 50, "iSpeed": 10,
			"iQianghuo": 20, "iQiangshui": 20, "iQiangfeng": 20, "iQiangdi": 20,
			"iKanghuo": 15, "iKangshui": 15, "iKangfeng": 15, "iKangdi": 15,
		},
		HPMax: 12000, MPMax: 800,
	}
	st.Xinfa.Levels = map[uint32]uint32{
		10001: 10, 10006: 10, 10012: 10,
		10002: 10, 10003: 10, 10004: 10, 10005: 10,
		10007: 10, 10008: 10, 10009: 10, 10010: 10,
		10011: 10,
	}
	bonus := BattleEquipAttrs(st)
	if len(bonus) == 0 {
		t.Fatal("夹具失效：心法加成为空")
	}

	// 面板值（CharAttributes 返回 prop id → 值）
	panel := map[string]int32{}
	for _, kv := range CharAttributes(st) {
		if name := config.PropIDToName(kv[0]); name != "" {
			panel[name] = kv[1]
		}
	}

	// 战斗值（开战快照 = 存档基础值 + 装备/心法增量）
	fs := &BattleState{
		Active:  true,
		Players: map[uint32]*FightPlayer{},
		OpOwner: map[int32]uint32{},
		Ctx:     NewTurnCtx(),
	}
	gearHP := GearHPMaxBonus(st)
	gearMP := GearMPMaxBonus(st)
	p := &FightPlayer{
		UID: 1, HeroFID: 1, St: st,
		HP: int32(st.HPMax), MaxHP: int32(st.HPMax),
		MP: int32(st.MPMax), MaxMP: int32(st.MPMax),
		GearHPMax: gearHP, GearMPMax: gearMP,
		BattleCritAttrs: BattleEquipAttrs(st),
	}
	fs.Players[1] = p
	fs.OpOwner[1] = 1
	fs.Ctx.SetSource(fs)
	attrs, ok := fs.Attrs(1)
	if !ok {
		t.Fatal("fs.Attrs(1) 不可用")
	}

	keys := []string{
		"iAttack", "iDefence", "iSpeed",
		"iQianghuo", "iQiangshui", "iQiangfeng", "iQiangdi",
		"iKanghuo", "iKangshui", "iKangfeng", "iKangdi",
	}
	for _, k := range keys {
		b, ok := bonus[k]
		if !ok || b == 0 {
			t.Fatalf("夹具失效：%s 没有心法/装备加成", k)
		}
		want := int32(st.Attrs[k]) + int32(b)
		if got := attrs[k]; got != uint64(want) {
			t.Fatalf("战斗 %s=%d，期望 %d（存档 %d + 加成 %d）", k, got, want, st.Attrs[k], b)
		}
		if got, ok := panel[k]; !ok || got != want {
			t.Fatalf("面板 %s=%d（存在=%v），期望 %d —— 面板与战斗必须同源", k, got, ok, want)
		}
	}

	// 血蓝上限：面板 = 存档上限 + 加成；战斗内 unitMaxHP 只能加一次
	mx, ok := fs.unitMaxHP(1)
	if !ok {
		t.Fatal("unitMaxHP 不可用")
	}
	if want := int32(st.HPMax) + gearHP; mx != want {
		t.Fatalf("战斗内气血上限=%d，期望 %d（GearHPMax 只加一次）", mx, want)
	}
	mmx, ok := fs.unitMaxMP(1)
	if !ok {
		t.Fatal("unitMaxMP 不可用")
	}
	if want := int32(st.MPMax) + gearMP; mmx != want {
		t.Fatalf("战斗内法力上限=%d，期望 %d（GearMPMax 只加一次）", mmx, want)
	}
	if p.MaxHP != int32(st.HPMax) {
		t.Fatalf("战斗污染了存档基础值 MaxHP=%d", p.MaxHP)
	}
}

// TestSummonEntryKeepsSaveHPPanelAndBattleSameSource 锁死灵兽血蓝的既定口径：
//
//	「上限涨了但当前血量不动（激活技能/内丹不回血）」——summon_payload.go:44
//	（面板 406）与战斗侧 unitMaxHP 同源：
//	  · 面板 maxhp = 存档 MaxHP + stat_mod/内丹 增量，面板 hp = 存档当前值；
//	  · 战斗内上限 = 存档 MaxHP + 同一增量，战斗内当前值 = 存档当前值。
//
// 所以带 iHpMax 被动（上限 10000→42106）的灵兽入场即 24% 血条，**面板与战斗
// 显示同一个比例，是同源而非错位**。
//
// 曾经的误判：把它当成「残血入场」并按上限回满，反而会与面板口径分裂
// （面板 24% / 战斗 100%），并让存档出现 HP > MaxHP。
func TestSummonEntryKeepsSaveHPPanelAndBattleSameSource(t *testing.T) {
	// 内丹 ND01009 = 气血 +2%（+20）。面板（406）与战斗都吃这一份增量，
	// 因此这是「面板 vs 战斗同源」的可验证夹具。
	const fid = int32(7001)
	st := &PlayerState{
		UID: 1,
		SummonState: SummonState{Summons: []SummonInstance{{
			SummonID: uint32(fid), TypeID: 11011, Grade: 61, Jingjie: 4,
			Att: 100, Spe: 50, MaxHP: 1000, MaxMP: 500, HP: 1000, MP: 500,
			Name: "同源灵兽", TalentInit: true,
		}}},
		NeidanState: NeidanState{NeidanPack: []NeidanSlot{
			{ID: 2, TypeID: 1009, SType: "ND01009", OwnerID: fid, Pos: 2, Level: 1},
		}},
	}
	fs := &BattleState{Ctx: NewTurnCtx()}
	p := &FightPlayer{UID: 1, St: st}
	fs.addPlayer(p)
	registerSummonUnit(fs, p, &st.Summons[0], 1)
	fs.Ctx.SetSource(fs) // hpPercentAfter 走 Ctx 的单位状态源，必须注入

	// 战斗内上限吃增量
	mx, ok := fs.unitMaxHP(fid)
	if !ok || mx != 1020 {
		t.Fatalf("unitMaxHP=%d ok=%v，期望 1020（1000 + 内丹 2%% 气血）", mx, ok)
	}
	// 但当前血量保持存档值：上限涨了不回血
	if st.Summons[0].HP != 1000 {
		t.Fatalf("灵兽入场血量=%d，期望 1000（当前值不随上限加成上涨）", st.Summons[0].HP)
	}
	// 面板（406 summon_t）与战斗同源：maxhp = 存档上限 + 增量，hp = 存档当前值
	panel := BuildSummonStructMapWith(st, &st.Summons[0])
	if got := int32(panel["maxhp"].(int32)); got != 1020 {
		t.Fatalf("面板 maxhp=%d，期望 1020", got)
	}
	if got := int32(panel["hp"].(int32)); got != 1000 {
		t.Fatalf("面板 hp=%d，期望 1000", got)
	}
	// 面板与战斗的「当前值/上限」比例必须一致（同源，不是错位）
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}}
	battlePctVal, ok := eng.hpPercentAfter(fid, 0)
	if !ok {
		t.Fatal("hpPercentAfter 不可用")
	}
	panelPct := battlePct(int32(panel["hp"].(int32)), int32(panel["maxhp"].(int32)))
	if battlePctVal != panelPct {
		t.Fatalf("面板 %d%% vs 战斗 %d%%：必须同源", panelPct, battlePctVal)
	}
}
