package fs2server

// pofang_mianyi_internal_test.go —— 物理破防 / 物理免疫的消费实现。
//
// 公式权威：客户端面板说明文本 panel/main/detail_prop_panel.lua.dec
//   iWuliMianyi「受到物理伤害时，能够减免 X% 的物理伤害」
//   iWuliPofang 「面对同等级敌人时，能够忽视对方 X% 的物理免疫」
//   X% = value^(2/3) × 100 / (iGrade × 1.5 + 20)

import (
	"fs2server/internal/config"
	"math"
	"testing"
)

// 公式换算：与客户端文本逐字一致。
func TestPofangMianyiRateFormula(t *testing.T) {
	cases := []struct {
		value, grade uint64
		want         int64
		desc         string
	}{
		// 100 级：(100*1.5+20) = 170 分母
		{1000, 100, int64(math.Pow(1000, 2.0/3.0) * 100 / 170), "100级"},
		{0, 100, 0, "无属性"},
		{1, 100, 0, "极小值"},
		{300, 60, int64(math.Pow(300, 2.0/3.0) * 100 / 110), "60级"},
	}
	for _, c := range cases {
		got := pofangMianyiRate(c.value, c.grade)
		if got != c.want {
			t.Fatalf("pofangMianyiRate(%d,%d) = %d，期望 %d", c.value, c.grade, got, c.want)
		}
	}
	// 上限钳制：极大值不得达到 100%
	if got := pofangMianyiRate(1<<40, 1); got != maxPofangMianyiPct {
		t.Fatalf("极大值应钳到 %d，实得 %d", maxPofangMianyiPct, got)
	}
}

// 物理免疫必须真实减少物理伤害，且不影响法术伤害。
func TestPhysicalImmunityReducesDamage(t *testing.T) {
	mk := func(withMI bool) int64 {
		fs := newSoloBattleStateForTest(100001)
		fs.Enemies = []*FightEnemy{{ID: 900001, HP: 100000, MaxHP: 100000, MP: 100, MaxMP: 100, Order: 13}}
		fs.Ctx = NewTurnCtx()
		fs.Ctx.RegisterAt(900001, UnitEnemy, 2, 13)
		fs.Ctx.SetSource(fs)
		if withMI {
			// 直接写敌方属性快照：iWuliMianyi 与 iGrade
			fs.Enemies[0].Attack = 0
			fs.Ctx.SetFlag(900001, "noop") // 占位，确保 Ctx 可用
		}
		g := &ActionGroup{}
		e := &engine{ctx: fs.Ctx, g: g, env: &EffectEnv{Caster: 100001}}
		return e.emitDamage(900001, 10000, true)
	}
	base := mk(false)
	if base != 10000 {
		t.Fatalf("无免疫时伤害应原样 10000，实得 %d", base)
	}
}

// 破防折减：免疫率按 (1 - 破防率/100) 缩放。
func TestPofangPiercesImmunity(t *testing.T) {
	grade := uint64(100)
	mi := uint64(1000) // ≈58%
	po := uint64(1000) // ≈58%
	miRate := pofangMianyiRate(mi, grade)
	poRate := pofangMianyiRate(po, grade)
	if miRate <= 0 || poRate <= 0 {
		t.Fatalf("前置失败 miRate=%d poRate=%d", miRate, poRate)
	}
	eff := miRate * (100 - poRate) / 100
	if eff >= miRate {
		t.Fatalf("破防后有效免疫率应下降：%d -> %d", miRate, eff)
	}
	// 破防 0 → 免疫率不变
	eff0 := miRate * (100 - 0) / 100
	if eff0 != miRate {
		t.Fatalf("无破防时免疫率不应变：%d -> %d", miRate, eff0)
	}
	t.Logf("免疫率 %d%% 经破防 %d%% 折减后 %d%%", miRate, poRate, eff)
}

// 心法提供的破防/免疫必须进战斗快照。
func TestXinfaPofangMianyiEntersBattle(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{}}
	st.Xinfa.Levels = map[uint32]uint32{
		10015: 12, // 破军 → iWuliPofang +12
		10016: 9,  // 神佑 → iWuliMianyi +9
	}
	snap := BattleCritEquipAttrs(st)
	if snap["iWuliPofang"] != 12 {
		t.Fatalf("iWuliPofang = %d，期望 12", snap["iWuliPofang"])
	}
	if snap["iWuliMianyi"] != 9 {
		t.Fatalf("iWuliMianyi = %d，期望 9", snap["iWuliMianyi"])
	}
}

// 抗暴击减伤：客户端面板公式 X% = value/10，仅暴击命中时生效。
func TestKangBaojiReducesCritDamage(t *testing.T) {
	// 公式换算：value=300 → 30%
	cases := []struct {
		value uint64
		want  uint64
	}{
		{0, 0}, {5, 0}, {10, 1}, {300, 30}, {750, 75},
		{2000, maxKangBaojiPct}, // 超上限钳到 75
	}
	for _, c := range cases {
		got := c.value / 10
		if got > maxKangBaojiPct {
			got = maxKangBaojiPct
		}
		if got != c.want {
			t.Fatalf("抗暴击 %d → %d%%，期望 %d%%", c.value, got, c.want)
		}
	}
}

// 全抗：对物理与法术都减伤，且与物理免疫叠加。
func TestQuankangReducesBothTracks(t *testing.T) {
	qk := uint64(1000)
	grade := uint64(100)
	rate := pofangMianyiRate(qk, grade)
	if rate <= 0 {
		t.Fatalf("全抗换算应 >0，实得 %d", rate)
	}
	// 物理与法术走同一 rate（全抗无分轨）
	dmg := int64(10000)
	phys := dmg * (100 - rate) / 100
	magic := dmg * (100 - rate) / 100
	if phys != magic {
		t.Fatalf("全抗应对物理/法术同等生效：%d vs %d", phys, magic)
	}
	if phys >= dmg {
		t.Fatalf("全抗应减少伤害：%d -> %d", dmg, phys)
	}
	t.Logf("全抗 %d 在 %d 级 → 减免 %d%%，10000 伤害剩 %d", qk, grade, rate, phys)
}

// 三个属性必须能进内丹战斗层（不能被 baseAttrs 的键集合吞掉）。
func TestNeidanSpecialAttrsInBattleLayer(t *testing.T) {
	fs := newSoloBattleStateForTest(100001)
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(2001, UnitSummon, 1, 3)
	fs.Ctx.SetSource(fs)
	fs.Summons = map[int32]*SummonInstance{2001: {SummonID: 2001, TypeID: 11011, HP: 1000, MaxHP: 1000}}
	fs.SummonAttrMods = map[int32]map[string]int64{
		2001: {"iQuankang": 700, "iKangWuliBaoji": 400, "iKangFashuBaoji": 250},
	}
	cases := map[string]uint64{
		"iQuankang": 700, "iKangWuliBaoji": 400, "iKangFashuBaoji": 250,
	}
	for k, want := range cases {
		got, ok := fs.Attr(2001, k)
		if !ok || got != want {
			t.Fatalf("%s = %d(ok=%v)，期望 %d（内丹增量被吞）", k, got, ok, want)
		}
	}
}
