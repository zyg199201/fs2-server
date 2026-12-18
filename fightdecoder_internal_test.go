package fs2server

// fightdecoder_internal_test.go —— 解码回环 oracle 测试（设计 §4.7-B）：
// A 部分：用 fightbuilder.WireBuilder 现有构造方式（同 builder_test.go 用例）产出
// 命令流 → BuildFightMsg 真实串行化（321 帧）→ DecodeMsgs 解码 → 与构造意图逐项比对；
// B 部分：CastPlan → ComposeCast → BuildFightMsg → 解码 → compareWithPlan 回环，
// 含反例（篡改意图后比对必须失败），证明比对真的在比对而不是恒过。

import (
	fightpkg "fs2server/internal/fight"
	"strconv"
	"testing"

	"fs2server/internal/fightbuilder"
)

// decodePacket 走真实串行化路径（BuildFightMsg 321 帧），剥掉 8 字节帧头后解码。
// builder 产物全为数字/英文时 GBK 透传无损；含中文（如"暴击"）须走 UTF-8 路径
// （GBK 路径会把非 ASCII 替换成 "?"，见 fightdecoder 死亡用例）。
func decodePacket(t *testing.T, cmds []fightbuilder.Cmd) []DecodedCmd {
	return decodePacketEnc(t, cmds, false)
}

func decodePacketEnc(t *testing.T, cmds []fightbuilder.Cmd, utf8 bool) []DecodedCmd {
	t.Helper()
	pkt := BuildFightMsg(cmds, utf8)
	if len(pkt) <= 8 {
		t.Fatalf("321 帧不足 9 字节: %d", len(pkt))
	}
	return DecodeMsgs(string(pkt[8:]))
}

// buildMsg 组装一次施法（构造 → Build → 串行化 → 解码）。
// utf8 控制串行化编码：含中文标记（"暴击"）的用例必须传 true（GBK 路径替换成 "?"）。
func buildMsg(t *testing.T, boutEnd bool, utf8 bool, fn func(b *fightbuilder.WireBuilder)) []DecodedCmd {
	t.Helper()
	b := fightbuilder.NewWireBuilder(100001, "1110103")
	if err := b.Cast([]int32{900001}, 2, 13); err != nil {
		t.Fatal(err)
	}
	fn(b)
	cmds, err := b.Build(boutEnd)
	if err != nil {
		t.Fatal(err)
	}
	return decodePacketEnc(t, cmds, utf8)
}

func TestDecodeBasicAttackLoop(t *testing.T) {
	pct := int32(74)
	cmds := buildMsg(t, true, false, func(b *fightbuilder.WireBuilder) {
		b.Damage(900001, -1289, "hp", false, true)
		b.Percent(900001, "iHpPercent", pct)
	})
	// 7,11,12, 1,13,3,4,15,2, 8,20 —— 命令名序列与 builder_test.go TestBuildBasic 对齐
	wantNames := []string{"施法开始", "攻击者列表", "受击位置列表", "动作列表开始",
		"放法", "受击", "加血", "属性", "动作列表结束", "施法结束", "回合结束"}
	if len(cmds) != len(wantNames) {
		t.Fatalf("命令数 %d 期望 %d: %v", len(cmds), len(wantNames), cmds)
	}
	for i, c := range cmds {
		if c.Name != wantNames[i] {
			t.Fatalf("第 %d 条 %q 期望 %q", i, c.Name, wantNames[i])
		}
	}
	// 谁施法：13 放法的攻击者/技能/落点与 Cast 意图一致
	casts := CastsIn(cmds)
	if len(casts) != 1 || casts[0] != (DecodedCast{Caster: 100001, Skill: "1110103", Force: 2, Order: 13}) {
		t.Fatalf("放法解码不符: %v", casts)
	}
	// 谁掉血多少：4 行 target=900001 value=-1289，reason 空（builder 的 reason 恒空）
	dmgs := DamagesIn(cmds)
	if len(dmgs) != 1 || dmgs[0].Cmd != 4 || dmgs[0].Target != 900001 ||
		dmgs[0].Value != -1289 || dmgs[0].Reason != "" || len(dmgs[0].Extras) != 0 {
		t.Fatalf("加血行解码不符: %+v", dmgs)
	}
	// 3 受击列表包含目标（W3）
	for _, c := range cmds {
		if c.ID == 3 && (len(c.Fields) != 1 || c.Fields[0] != "900001") {
			t.Fatalf("受击列表解码不符: %+v", c)
		}
	}
	// 15 属性行字段序：target, prop, value（客户端「属性」分支位置语义）
	found := false
	for _, c := range cmds {
		if c.ID == 15 {
			if len(c.Fields) != 3 || c.Fields[0] != "900001" ||
				c.Fields[1] != "iHpPercent" || c.Fields[2] != "74" {
				t.Fatalf("属性行解码不符: %+v", c)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("缺 15 属性行")
	}
	// 窗口标记：11/12 在施法窗口（Cast=1）不在动作组；13/3/4/15 在组 1；7/8/1/2/20 边界为 0
	for i, c := range cmds {
		switch c.ID {
		case 11, 12:
			if c.Cast != 1 || c.Group != 0 {
				t.Fatalf("第 %d 条 %s 窗口标记不符: Cast=%d Group=%d", i, c.Name, c.Cast, c.Group)
			}
		case 13, 3, 4, 15:
			if c.Cast != 1 || c.Group != 1 {
				t.Fatalf("第 %d 条 %s 窗口标记不符: Cast=%d Group=%d", i, c.Name, c.Cast, c.Group)
			}
		case 7, 8, 1, 2, 20:
			if c.Cast != 0 || c.Group != 0 {
				t.Fatalf("第 %d 条边界 %s 应无窗口标记: Cast=%d Group=%d", i, c.Name, c.Cast, c.Group)
			}
		}
	}
}

func TestDecodeDeathAndEscape(t *testing.T) {
	// 死亡：负伤害 + 血量归零 + die() → 50,die 与 82（同组，W2）
	// 含"暴击"必须走 UTF-8 串行化（GBK 路径会把非 ASCII 替换成 "?"——
	// 现网 HandleFightCmd 用 GBK 路径，当前从不发暴击故无影响；T2.2 接暴击时要注意）
	pct := int32(0)
	cmds := buildMsg(t, false, true, func(b *fightbuilder.WireBuilder) {
		b.Damage(900001, -9999, "hp", true, true) // 暴击
		b.Percent(900001, "iHpPercent", pct)
		b.Die(900001)
	})
	deaths := DeathsIn(cmds)
	if len(deaths) != 1 || deaths[0] != 900001 {
		t.Fatalf("死亡目标解码不符: %v", deaths)
	}
	var dieRow, quitRow *DecodedCmd
	for i := range cmds {
		if cmds[i].ID == 50 && len(cmds[i].Fields) >= 2 && cmds[i].Fields[1] == "die" {
			dieRow = &cmds[i]
		}
		if cmds[i].ID == 82 {
			quitRow = &cmds[i]
		}
	}
	if dieRow == nil || len(dieRow.Fields) != 2 || dieRow.Fields[0] != "900001" {
		t.Fatalf("50,die 行解码不符: %+v", dieRow)
	}
	if quitRow == nil || len(quitRow.Fields) != 1 || quitRow.Fields[0] != "900001" {
		t.Fatalf("82 死亡离场解码不符: %+v", quitRow)
	}
	// 暴击标记：落在 4 行附加列表（客户端 msg[5..]），reason 仍为空
	dmgs := DamagesIn(cmds)
	if len(dmgs) != 1 || dmgs[0].Reason != "" ||
		len(dmgs[0].Extras) != 1 || dmgs[0].Extras[0] != "暴击" {
		t.Fatalf("暴击行解码不符: %+v", dmgs)
	}
	// 逃跑：Escape() → 83
	b := fightbuilder.NewWireBuilder(900001, "1110101")
	if err := b.Cast([]int32{100001}, 1, 8); err != nil {
		t.Fatal(err)
	}
	b.Escape(100001)
	ecs, err := b.Build(false)
	if err != nil {
		t.Fatal(err)
	}
	escapes := EscapesIn(decodePacket(t, ecs))
	if len(escapes) != 1 || escapes[0] != 100001 {
		t.Fatalf("逃跑目标解码不符: %v", escapes)
	}
}

func TestDecodeHealManaAddon(t *testing.T) {
	pct := int32(80)
	mpct := int32(66)
	bout := int32(3)
	cmds := buildMsg(t, false, false, func(b *fightbuilder.WireBuilder) {
		b.Heal(100001, 500, &pct)                     // W4：自动配 iHpPercent
		b.Mana(100001, 30, &mpct)                     // W4：自动配 iMpPercent
		b.Addon(900001, "poison", &bout, []int32{42}) // 50 + 52
		b.ClearAddon(900001, "poison")                // 51
	})
	dmgs := DamagesIn(cmds)
	if len(dmgs) != 2 {
		t.Fatalf("治疗/回蓝应各一条 4/5 行: %+v", dmgs)
	}
	if dmgs[0].Cmd != 4 || dmgs[0].Target != 100001 || dmgs[0].Value != 500 {
		t.Fatalf("加血行不符: %+v", dmgs[0])
	}
	if dmgs[1].Cmd != 5 || dmgs[1].Target != 100001 || dmgs[1].Value != 30 {
		t.Fatalf("加法行不符: %+v", dmgs[1])
	}
	// 15 百分比与 50/52/51 字段序（客户端「属性」「增加状态」「状态属性」分支）
	var hpPct, mpPct, addRow, paramRow, clearRow *DecodedCmd
	for i := range cmds {
		c := &cmds[i]
		switch {
		case c.ID == 15 && len(c.Fields) >= 2 && c.Fields[1] == "iHpPercent":
			hpPct = c
		case c.ID == 15 && len(c.Fields) >= 2 && c.Fields[1] == "iMpPercent":
			mpPct = c
		case c.ID == 50:
			addRow = c
		case c.ID == 52:
			paramRow = c
		case c.ID == 51:
			clearRow = c
		}
	}
	if hpPct == nil || hpPct.Fields[2] != "80" || mpPct == nil || mpPct.Fields[2] != "66" {
		t.Fatalf("百分比行不符: %+v %+v", hpPct, mpPct)
	}
	// 50 增加状态：target, addon_id, bout（可选第 4 字段）
	if addRow == nil || len(addRow.Fields) != 3 ||
		addRow.Fields[0] != "900001" || addRow.Fields[1] != "poison" || addRow.Fields[2] != "3" {
		t.Fatalf("50 行不符: %+v", addRow)
	}
	// 52 状态属性：target, addon_id, 参数…
	if paramRow == nil || len(paramRow.Fields) != 3 ||
		paramRow.Fields[0] != "900001" || paramRow.Fields[1] != "poison" || paramRow.Fields[2] != "42" {
		t.Fatalf("52 行不符: %+v", paramRow)
	}
	// 51 清除状态：target, addon_id
	if clearRow == nil || len(clearRow.Fields) != 2 ||
		clearRow.Fields[0] != "900001" || clearRow.Fields[1] != "poison" {
		t.Fatalf("51 行不符: %+v", clearRow)
	}
}

func TestDecodeMultiGroupWindows(t *testing.T) {
	cmds := buildMsg(t, true, false, func(b *fightbuilder.WireBuilder) {
		b.Damage(900001, -100, "hp", false, true) // 第 1 组
		b.BeginGroup()
		b.Damage(900001, -200, "hp", false, true) // 第 2 组（连击）
	})
	// 两组各有 1/2 边界，W6：20 只在最末一次
	begins, ends, boutEnds := 0, 0, 0
	for _, c := range cmds {
		switch c.ID {
		case 1:
			begins++
		case 2:
			ends++
		case 20:
			boutEnds++
		}
	}
	if begins != 2 || ends != 2 || boutEnds != 1 {
		t.Fatalf("组边界/回合结束计数不符: 1×%d 2×%d 20×%d", begins, ends, boutEnds)
	}
	// 组窗口序号：第 1 组的加血 Group=1、第 2 组的加血 Group=2
	dmgs := DamagesIn(cmds)
	if len(dmgs) != 2 || dmgs[0].Value != -100 || dmgs[1].Value != -200 {
		t.Fatalf("两组伤害解码不符: %+v", dmgs)
	}
	groupOf := map[int32]int{}
	for _, c := range cmds {
		if c.ID == 4 && len(c.Fields) >= 2 { // Fields[1] 是数值
			if v, err := strconv.Atoi(c.Fields[1]); err == nil {
				groupOf[int32(v)] = c.Group
			}
		}
	}
	if groupOf[-100] != 1 || groupOf[-200] != 2 {
		t.Fatalf("组窗口序号不符: %v", groupOf)
	}
}

func TestDecodeFlowRawMsgs(t *testing.T) {
	// fightflow.Fight().StartFight/FinishFight 风格的原始消息串（多段以 ";" 连接）
	msg := "60,1,1,1001,0,0,0" +
		";65,击败所有刀客" +
		";62,100001,玩家,1,8,9," +
		";67,100001,1110101,1110103" +
		";70,100001,attack,skill,defense,item,auto,escape,hold,summon,fabao,catch" +
		";66,100001" +
		";6,100001" +
		";18,1;19;16,60" +
		";战斗立即结束"
	cmds := DecodeMsgs(msg)
	want := []DecodedCmd{
		{ID: 60, Name: "战斗开始", Fields: []string{"1", "1", "1001", "0", "0", "0"}},
		{ID: 65, Name: "战斗目的", Fields: []string{"击败所有刀客"}},
		// 尾空字段保留：客户端 msg[7] 存在但 tonumber 失败 → name_color 为 nil
		{ID: 62, Name: "添加战士", Fields: []string{"100001", "玩家", "1", "8", "9", ""}},
		{ID: 67, Name: "技能列表", Fields: []string{"100001", "1110101", "1110103"}},
		{ID: 70, Name: "操作面板", Fields: []string{"100001", "attack", "skill", "defense", "item", "auto", "escape", "hold", "summon", "fabao", "catch"}},
		{ID: 66, Name: "可操作列表", Fields: []string{"100001"}},
		{ID: 6, Name: "准备完毕", Fields: []string{"100001"}},
		{ID: 18, Name: "当前回合", Fields: []string{"1"}},
		{ID: 19, Name: "回合开始", Fields: []string{}},
		{ID: 16, Name: "等待指令开始", Fields: []string{"60"}},
		{ID: 0, Name: "战斗立即结束", Fields: []string{}},
	}
	if len(cmds) != len(want) {
		t.Fatalf("命令数 %d 期望 %d: %+v", len(cmds), len(want), cmds)
	}
	for i, c := range cmds {
		if c.ID != want[i].ID || c.Name != want[i].Name {
			t.Fatalf("第 %d 条 %d/%q 期望 %d/%q", i, c.ID, c.Name, want[i].ID, want[i].Name)
		}
		if len(c.Fields) != len(want[i].Fields) {
			t.Fatalf("第 %d 条 %s 字段数 %d 期望 %d: %q", i, c.Name, len(c.Fields), len(want[i].Fields), c.Fields)
		}
		for j := range c.Fields {
			if c.Fields[j] != want[i].Fields[j] {
				t.Fatalf("第 %d 条 %s 字段 %d = %q 期望 %q", i, c.Name, j, c.Fields[j], want[i].Fields[j])
			}
		}
		// flow 消息都在窗口外
		if c.Cast != 0 || c.Group != 0 {
			t.Fatalf("第 %d 条 %s 应无窗口标记", i, c.Name)
		}
	}
}

func TestDecodeDropsOutsideWindow(t *testing.T) {
	// 客户端 cur_action 语义：窗口外的 4/13/50/82/83 直接丢弃，
	// 解码器保留命令但提取器（DamagesIn 等）必须同样过滤掉
	cmds := DecodeMsgs("4,900001,-100,,;13,1,x,2,13;50,900001,die;82,900001;83,900001")
	if n := len(DamagesIn(cmds)); n != 0 {
		t.Fatalf("窗口外 4 行应被丢弃，实得 %d", n)
	}
	if n := len(CastsIn(cmds)); n != 0 {
		t.Fatalf("窗口外 13 应被丢弃，实得 %d", n)
	}
	if n := len(DeathsIn(cmds)); n != 0 {
		t.Fatalf("窗口外 50,die 应被丢弃，实得 %d", n)
	}
	if n := len(EscapesIn(cmds)); n != 0 {
		t.Fatalf("窗口外 83 应被丢弃，实得 %d", n)
	}
}

// planToMsg B 部分回环通道：CastPlan → ComposeCast → BuildFightMsg 真实串行化，
// 返回剥掉 8 字节帧头后的消息体。统一走 UTF-8 路径（兼容"暴击"中文标记，
// ASCII 在两条路径下等价）。
func planToMsg(t *testing.T, plan *CastPlan) string {
	t.Helper()
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	cmds, err := ComposeCast(plan, tables)
	if err != nil {
		t.Fatalf("ComposeCast 失败: %v", err)
	}
	pkt := BuildFightMsg(cmds, true)
	if len(pkt) <= 8 {
		t.Fatalf("321 帧不足 9 字节: %d", len(pkt))
	}
	return string(pkt[8:])
}

// TestCompareWithPlanRoundTrip B 部分正例：对 composer 表驱动四场景
// （单组伤害/多组连击/带死亡/带逃跑）做完整回环，compareWithPlan 应全绿。
// plan 与 fightcomposer_internal_test.go 的 TestComposeCast 用例保持一致。
func TestCompareWithPlanRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		plan *CastPlan
	}{
		{
			name: "单组伤害",
			plan: &CastPlan{
				CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
				Groups: []ActionGroup{{
					// hp 伤害 + mp 回蓝双行：锁住 4/5 两条比对路径
					Rows: []EffectRow{
						{Target: 900001, Value: -1289, Kind: "hp", Hit: true},
						{Target: 100001, Value: 30, Kind: "mp"},
					},
					Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 74}},
				}},
			},
		},
		{
			name: "多组连击",
			plan: &CastPlan{
				CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
				Groups: []ActionGroup{
					{
						Rows:     []EffectRow{{Target: 900001, Value: -500, Kind: "hp", Hit: true}},
						Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 90}},
					},
					{
						Rows:     []EffectRow{{Target: 900001, Value: -300, Kind: "hp", Crit: true, Hit: true}},
						Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 84}},
					},
				},
			},
		},
		{
			name: "带死亡",
			plan: &CastPlan{
				CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
				Groups: []ActionGroup{{
					Rows: []EffectRow{{Target: 900001, Value: -5000, Kind: "hp", Hit: true}},
					Dies: []int32{900001},
				}},
			},
		},
		{
			name: "带逃跑",
			plan: &CastPlan{
				CasterID: 100002, SkillID: "die", Force: 2, Order: 13, // die 为内置键
				Groups: []ActionGroup{{
					Escapes: []int32{100002},
				}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := planToMsg(t, tc.plan)
			if err := compareWithPlan(tc.plan, msg); err != nil {
				t.Fatalf("回环比对应通过: %v", err)
			}
		})
	}
}

// TestCompareWithPlanNegative B 部分反例：同一份合法命令流，篡改比对用的
// CastPlan 意图后必须报错——证明比对真的在逐项核对。基础计划覆盖
// 13 放法 + 伤害（含暴击）+ 死亡 + 逃跑各维度。
func TestCompareWithPlanNegative(t *testing.T) {
	base := func() *CastPlan {
		return &CastPlan{
			CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
			Groups: []ActionGroup{{
				Rows:     []EffectRow{{Target: 900001, Value: -1289, Kind: "hp", Crit: true, Hit: true}},
				Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 74}},
				Dies:     []int32{900001},
				Escapes:  []int32{900002},
			}},
		}
	}
	msg := planToMsg(t, base())
	cases := []struct {
		name string
		mut  func(p *CastPlan)
	}{
		{"改伤害数值应失败", func(p *CastPlan) { p.Groups[0].Rows[0].Value = -500 }},
		{"改正负号应失败", func(p *CastPlan) { p.Groups[0].Rows[0].Value = 1289 }},
		{"改目标应失败", func(p *CastPlan) { p.Groups[0].Rows[0].Target = 900003 }},
		{"暴击标记不匹配应失败", func(p *CastPlan) { p.Groups[0].Rows[0].Crit = false }},
		{"漏一个 Dies 应失败", func(p *CastPlan) { p.Groups[0].Dies = nil }},
		{"多一个逃跑应失败", func(p *CastPlan) { p.Groups[0].Escapes = []int32{900001, 900002} }},
		{"改 SkillID 应失败", func(p *CastPlan) { p.SkillID = "1110101" }},
		{"改落点应失败", func(p *CastPlan) { p.Order = 9 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base()
			tc.mut(p)
			if err := compareWithPlan(p, msg); err == nil {
				t.Fatalf("篡改意图后比对应失败: %s", tc.name)
			}
		})
	}
}

// TestCompareWithPlanKnownBlindSpots §4.7-B 已知盲区测试化：compareWithPlan 只比对
// 施法/伤害/死亡/逃跑四个维度，15 百分比与 50/51/52 状态细节不在比对范围
// （fightdecoder.go 注释已声明）。本用例篡改 plan 侧盲区字段后断言比对仍通过——
// 防止未来读者误以为它是全字段 oracle；若未来扩大比对范围，此用例应同步更新。
func TestCompareWithPlanKnownBlindSpots(t *testing.T) {
	bout := int32(3)
	plan := &CastPlan{
		CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
		Groups: []ActionGroup{{
			Rows:     []EffectRow{{Target: 900001, Value: -1289, Kind: "hp", Hit: true}},
			Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 74}},
			Addons:   []AddonRow{{Target: 900001, Key: "dujian", Bout: &bout, Params: []int32{42}}},
		}},
	}
	msg := planToMsg(t, plan)
	// 篡改盲区：15 百分比数值 与 52 状态附加参数（dujian 为 fight_status 真实键）
	plan.Groups[0].Percents[0].Value = 99
	plan.Groups[0].Addons[0].Params = []int32{43}
	if err := compareWithPlan(plan, msg); err != nil {
		t.Fatalf("盲区字段（15/50/51/52）不在比对范围，篡改后仍应通过: %v", err)
	}
}
