// Package fs2server 昏睡受击解除的守卫测试：数据完整性 + 引擎唤醒/不唤醒边界。
package fs2server

import (
	"strings"
	"testing"
)

// TestMengDieWakeOnDamageData 梦蝶 5 档必须声明受击唤醒与抗火命中公式。
func TestMengDieWakeOnDamageData(t *testing.T) {
	data := LoadSkillDataForTest()
	for _, sid := range []string{"1620601", "1620602", "1620603", "1620604", "1620605"} {
		ent := data.ByID[sid]
		if ent == nil {
			t.Fatalf("%s 不在 skills_data.json", sid)
		}
		found := false
		for _, d := range ent.EffectDefs {
			if d.Type != "control" {
				continue
			}
			found = true
			if b, _ := d.Params["wake_on_damage"].(bool); !b {
				t.Errorf("%s control 缺 wake_on_damage", sid)
			}
			f, _ := d.Params["hit_chance_formula"].(string)
			if !strings.Contains(f, "iQianghuo") {
				t.Errorf("%s hit_chance_formula 应为抗火公式，实得 %q", sid, f)
			}
		}
		if !found {
			t.Errorf("%s 缺 control 效果", sid)
		}
	}
}

// TestWakeOnDamageStates 昏睡类状态受击唤醒；封印等回合制控制不因受击解除。
func TestWakeOnDamageStates(t *testing.T) {
	cases := []struct {
		key  string
		wake bool
	}{
		{"梦蝶", true},
		{"请君入梦", true},
		{"昏睡", true},
		{"封印", false},
	}
	for _, tc := range cases {
		ctx := NewTurnCtx()
		ctx.RegisterAt(100001, UnitHero, 1, 8)
		ctx.AddState(100001, &activeState{Key: tc.key, Turns: 3, Negative: true, Traits: []string{"cannot_act"}})
		ctx.SetFlag(100001, FlagNoAct)
		ctx.AddLinger(LingerTick{Target: 100001, Key: tc.key, Rounds: 3, Flag: FlagNoAct})

		eng := &engine{ctx: ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 900001}}
		eng.wakeOnDamage(100001)

		hasState := ctx.HasState(100001, tc.key)
		hasFlag := ctx.HasFlag(100001, FlagNoAct)
		hasLinger := false
		for _, lt := range ctx.Lingers {
			if lt.Target == 100001 && lt.Key == tc.key {
				hasLinger = true
			}
		}
		if tc.wake {
			if hasState || hasFlag || hasLinger {
				t.Errorf("%s 受击后应清除：state=%v flag=%v linger=%v", tc.key, hasState, hasFlag, hasLinger)
			}
		} else {
			if !hasState || !hasFlag || !hasLinger {
				t.Errorf("%s 不应受击解除：state=%v flag=%v linger=%v", tc.key, hasState, hasFlag, hasLinger)
			}
		}
	}
}
