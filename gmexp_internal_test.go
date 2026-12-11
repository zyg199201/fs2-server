package fs2server

// gmexp_internal_test.go —— ApplyExpGain 纯函数（GrantExp 的离线可用部分）。

import (
	"testing"
)

// TestApplyExpGainLevels 累加经验跨多级：等级/ExpNext/Attrs 都要跟上。
func TestApplyExpGainLevels(t *testing.T) {
	st := &PlayerState{UID: 1, Level: 5, Exp: 10}
	st.ExpNext = ExpNextForLevel(5)

	// 给远超一级的经验，必升多级。
	levels := ApplyExpGain(st, ExpNextForLevel(5)+ExpNextForLevel(6)+5)
	if levels < 2 {
		t.Fatalf("应至少升 2 级，实得 %d（Level=%d Exp=%d ExpNext=%d）", levels, st.Level, st.Exp, st.ExpNext)
	}
	if st.Level < 6 {
		t.Fatalf("等级未涨: %d", st.Level)
	}
	// 门槛必须与等级一致（权威值）。
	if st.ExpNext != ExpNextForLevel(st.Level) {
		t.Fatalf("ExpNext=%d 与等级 %d 不一致", st.ExpNext, st.Level)
	}
	// 派生属性必须按新等级重建：核心键存在且 HP 上限非 0。
	if len(st.Attrs) == 0 {
		t.Fatal("升级后 Attrs 为空")
	}
	if st.Attrs["iHpMax"] == 0 {
		t.Fatalf("升级后 iHpMax 为 0: %+v", st.Attrs)
	}
}

// TestApplyExpGainCapAtMaxLevel 满级封顶：经验清零、门槛固定。
func TestApplyExpGainCapAtMaxLevel(t *testing.T) {
	st := &PlayerState{UID: 2, Level: MaxLevel, Exp: 0}
	levels := ApplyExpGain(st, 10_000_000)
	if levels != 0 {
		t.Fatalf("满级不能再升级: levels=%d", levels)
	}
	if st.Exp != 0 {
		t.Fatalf("满级经验应清零，实得 %d", st.Exp)
	}
	if st.ExpNext != ExpNextForLevel(MaxLevel) {
		t.Fatalf("满级门槛应为 150 级值")
	}
}

// TestApplyExpGainNilSafe nil 与 0 经验是安全空操作。
func TestApplyExpGainNilSafe(t *testing.T) {
	if n := ApplyExpGain(nil, 100); n != 0 {
		t.Fatalf("nil 入参应返回 0: %d", n)
	}
	st := &PlayerState{UID: 3, Level: 10, Exp: 5}
	origExp, origLevel := st.Exp, st.Level
	if n := ApplyExpGain(st, 0); n != 0 {
		t.Fatalf("0 经验应返回 0: %d", n)
	}
	if st.Exp != origExp || st.Level != origLevel {
		t.Fatalf("0 经验不应改状态: exp %d→%d level %d→%d", origExp, st.Exp, origLevel, st.Level)
	}
}

// TestApplyExpGainNoNetwork 纯函数：不依赖任何 actor/session，nil 环境不 panic。
// （若未来误把推帧代码挪进来，这个测试会炸。）
func TestApplyExpGainNoNetwork(t *testing.T) {
	st := &PlayerState{UID: 4, Level: 1, Exp: 0}
	_ = ApplyExpGain(st, ExpNextForLevel(1)*3)
	// 只断言跑通且状态一致。
	if st.ExpNext != ExpNextForLevel(st.Level) {
		t.Fatalf("ExpNext 未与等级同步")
	}
}
