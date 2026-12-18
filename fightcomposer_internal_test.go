package fs2server

import (
	fightpkg "fs2server/internal/fight"
	"strings"
	"testing"

	"fs2server/internal/fightbuilder"
)

// fightcomposer_internal_test.go —— CastPlan → WireBuilder 命令流（M4/Task 2.2，设计 §4.5）。
// 表驱动四条：单组伤害 / 多组连击 / 带死亡 / 带逃跑；违规两条：SkillID / AddonID 白名单。
// 断言风格对齐 fightbuilder/builder_test.go 的 cmdIDs。

func compCmdIDs(cmds []fightbuilder.Cmd) []int {
	out := []int{}
	for _, c := range cmds {
		out = append(out, c[0].(int))
	}
	return out
}

func compCmdAt(t *testing.T, cmds []fightbuilder.Cmd, idx int) fightbuilder.Cmd {
	t.Helper()
	if idx >= len(cmds) {
		t.Fatalf("下标 %d 越界，共 %d 条: %v", idx, len(cmds), compCmdIDs(cmds))
	}
	return cmds[idx]
}

func TestComposeCast(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		plan    *CastPlan
		wantIDs []int // 完整 Cmd 序列
		check   func(t *testing.T, cmds []fightbuilder.Cmd)
	}{
		{
			name: "单组伤害",
			plan: &CastPlan{
				CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
				Groups: []ActionGroup{{
					Rows:     []EffectRow{{Target: 900001, Value: -1289, Kind: "hp", Hit: true}},
					Percents: []PercentRow{{Target: 900001, Prop: "iHpPercent", Value: 74}},
				}},
			},
			// 7,11,12 | 1,13,3,4,15 | 2 | 8
			wantIDs: []int{7, 11, 12, 1, 13, 3, 4, 15, 2, 8},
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
			// 两段 1…2，各带 13/3/4/15
			wantIDs: []int{7, 11, 12, 1, 13, 3, 4, 15, 2, 1, 13, 3, 4, 15, 2, 8},
			check: func(t *testing.T, cmds []fightbuilder.Cmd) {
				// 第二段 4 行带"暴击"（下标 9=1,10=13,11=3,12=4）
				c := compCmdAt(t, cmds, 12)
				if len(c) != 5 || c[4] != "暴击" {
					t.Fatalf("连击第二段 4 行应带暴击标记: %v", c)
				}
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
			// composer 补 iHp=0 + iHpPercent=0：4,15,15 在 die(50)+82 前
			wantIDs: []int{7, 11, 12, 1, 13, 3, 4, 15, 15, 50, 82, 2, 8},
			check: func(t *testing.T, cmds []fightbuilder.Cmd) {
				hpAbs := compCmdAt(t, cmds, 7) // 15 iHp
				if hpAbs[1] != int32(900001) || hpAbs[2] != "iHp" || hpAbs[3] != int32(0) {
					t.Fatalf("死亡应自动补 iHp=0，实得 %v", hpAbs)
				}
				hpPct := compCmdAt(t, cmds, 8) // 15 iHpPercent
				if hpPct[1] != int32(900001) || hpPct[2] != "iHpPercent" || hpPct[3] != int32(0) {
					t.Fatalf("死亡应自动补 iHpPercent=0，实得 %v", hpPct)
				}
				die := compCmdAt(t, cmds, 9) // 50,die
				if die[1] != int32(900001) || die[2] != "die" {
					t.Fatalf("死亡应写 50,die，实得 %v", die)
				}
				quit := compCmdAt(t, cmds, 10) // 82
				if quit[1] != int32(900001) {
					t.Fatalf("死亡应写 82，实得 %v", quit)
				}
			},
		},
		{
			name: "带逃跑",
			plan: &CastPlan{
				CasterID: 100002, SkillID: "die", Force: 2, Order: 13, // die 为内置键，逃跑施法本身可无技能特效
				Groups: []ActionGroup{{
					Escapes: []int32{100002},
				}},
			},
			// 逃跑只写 83
			wantIDs: []int{7, 11, 12, 1, 13, 83, 2, 8},
			check: func(t *testing.T, cmds []fightbuilder.Cmd) {
				esc := compCmdAt(t, cmds, 5)
				if esc[1] != int32(100002) {
					t.Fatalf("83 应带逃跑者 id，实得 %v", esc)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmds, err := ComposeCast(tc.plan, tables)
			if err != nil {
				t.Fatalf("ComposeCast 失败: %v", err)
			}
			ids := compCmdIDs(cmds)
			if len(ids) != len(tc.wantIDs) {
				t.Fatalf("命令数 %d 期望 %d: %v", len(ids), len(tc.wantIDs), ids)
			}
			for i := range tc.wantIDs {
				if ids[i] != tc.wantIDs[i] {
					t.Fatalf("第 %d 条 Cmd=%d 期望 %d: %v", i, ids[i], tc.wantIDs[i], ids)
				}
			}
			if tc.check != nil {
				tc.check(t, cmds)
			}
			if err := fightbuilder.CheckSeq(cmds); err != nil {
				t.Fatalf("产出的命令流应通过 CheckSeq: %v", err)
			}
		})
	}
}

// hits-only 组：Hits 是派生字段（W3），不可独立成组——
// 只填 Hits 会走"空动作组"响亮报错，而不是静默并入前段动作组。
func TestComposeCastHitsOnlyGroup(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	plan := &CastPlan{
		CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
		Groups: []ActionGroup{{
			Hits: []int32{900001}, // 只有派生字段，无实际行
		}},
	}
	if _, err := ComposeCast(plan, tables); err == nil || !strings.Contains(err.Error(), "空动作组") {
		t.Fatalf("hits-only 组应报空动作组错，实得 %v", err)
	}
}

// 白名单违规：SkillID 不在 client_skill 也不在内置键 → error，不发脏流。
func TestComposeCastBadSkillID(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	plan := &CastPlan{
		CasterID: 100001, SkillID: "9999999", Force: 2, Order: 13,
		Groups: []ActionGroup{{Rows: []EffectRow{{Target: 900001, Value: -1, Kind: "hp", Hit: true}}}},
	}
	if _, err := ComposeCast(plan, tables); err == nil || !strings.Contains(err.Error(), "client_skill") {
		t.Fatalf("违规 SkillID 应报 client_skill 错，实得 %v", err)
	}
}

// 白名单违规：AddonID 不在 fight_status → error。
func TestComposeCastBadAddonID(t *testing.T) {
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatal(err)
	}
	plan := &CastPlan{
		CasterID: 100001, SkillID: "1110103", Force: 2, Order: 13,
		Groups: []ActionGroup{{
			Rows:   []EffectRow{{Target: 900001, Value: -1, Kind: "hp", Hit: true}},
			Addons: []AddonRow{{Target: 900001, Key: "not_a_status"}},
		}},
	}
	if _, err := ComposeCast(plan, tables); err == nil || !strings.Contains(err.Error(), "fight_status") {
		t.Fatalf("违规 AddonID 应报 fight_status 错，实得 %v", err)
	}
}
