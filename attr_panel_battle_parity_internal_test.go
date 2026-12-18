package fs2server

// attr_panel_battle_parity_internal_test.go —— P0 回归：
//   A-1/A-2 面板 CharAttributes 与战斗 baseAttrs 必须共享装备/心法增量；
//   A-5    祭剑 buff 必须写进 critLevel 真正读取的 iWuliBaoji；
//   上限只加一次：BattleCritAttrs 里的 iHpMax 不得让 unitMaxHP 双算。

import (
	"encoding/json"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"os"
	"testing"
)

func TestPanelAndBattleShareXinfaAttack(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{"iAttack": 100}}
	st.Xinfa.Levels = map[uint32]uint32{10001: 10} // 乾坤 → iAttack +10

	panel := int32(0)
	for _, kv := range CharAttributes(st) {
		if kv[0] == int32(propIAttack) {
			panel = kv[1]
			break
		}
	}
	if panel != 110 {
		t.Fatalf("面板 iAttack=%d，期望 110", panel)
	}

	fs := &BattleState{
		Active:  true,
		Players: map[uint32]*FightPlayer{},
		OpOwner: map[int32]uint32{},
		Ctx:     NewTurnCtx(),
	}
	p := &FightPlayer{
		UID: 1, HeroFID: 1, St: st,
		MaxHP: 1000, MaxMP: 500,
		BattleCritAttrs: BattleEquipAttrs(st),
	}
	fs.Players[1] = p
	fs.OpOwner[1] = 1
	fs.Ctx.SetSource(fs)

	attrs, ok := fs.Attrs(1)
	if !ok {
		t.Fatal("fs.Attrs(1) 不可用")
	}
	if got := attrs["iAttack"]; got != 110 {
		t.Fatalf("战斗 iAttack=%d，期望 110（面板与战斗必须同源）", got)
	}
	if got, ok := fs.Attr(1, "iAttack"); !ok || got != 110 {
		t.Fatalf("Attr(iAttack)=%d ok=%v，期望 110/true", got, ok)
	}
}

func TestUnitMaxHPDoesNotDoubleCountBattleAttrs(t *testing.T) {
	if err := config.LoadPropRule(); err != nil {
		t.Fatalf("config.LoadPropRule: %v", err)
	}
	st := &PlayerState{Level: 100, Attrs: map[string]uint64{}}
	st.Xinfa.Levels = map[uint32]uint32{10011: 10} // 紫薇 → iHpMax +10
	gear := GearHPMaxBonus(st)
	if gear != 10 {
		t.Fatalf("GearHPMaxBonus=%d，期望 10", gear)
	}

	fs := &BattleState{
		Active:  true,
		Players: map[uint32]*FightPlayer{},
		OpOwner: map[int32]uint32{},
		Ctx:     NewTurnCtx(),
	}
	p := &FightPlayer{
		UID: 1, HeroFID: 1, St: st,
		MaxHP: 1000, MaxMP: 500, GearHPMax: gear,
		// 快照里也含 iHpMax：unitMaxHP 不应再叠它
		BattleCritAttrs: BattleEquipAttrs(st),
	}
	fs.Players[1] = p
	fs.OpOwner[1] = 1
	fs.Ctx.SetSource(fs)

	mx, ok := fs.unitMaxHP(1)
	if !ok || mx != 1010 {
		t.Fatalf("unitMaxHP=%d ok=%v，期望 1010（GearHPMax 只加一次）", mx, ok)
	}
	if p.MaxHP != 1000 {
		t.Fatalf("unitMaxHP 污染了存档基础值 MaxHP=%d", p.MaxHP)
	}
}

// TestJijianBuffUsesWuliBaoji 断言**运行时真正读取**的那份声明（EffectDefsOf →
// GroupOf → by_group[id[:6]].effect_defs）。旧实现读的是 by_id.effects_detail，
// 那是零生产读取方的审计镜像 —— 上一轮改了镜像没改运行时源，测试通过但真机无效。
func TestJijianBuffUsesWuliBaoji(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// by_id.effects_detail 是 per-level 审计镜像（value 单值）；运行时走组级
	// value_by_grade，两份都必须写 critLevel 真正读取的 iWuliBaoji。
	// 用有序切片而非 map：value_by_grade 按等级下标取值，索引必须确定。
	order := []struct {
		sid string
		val int
	}{
		{"1110301", 60}, {"1110302", 120}, {"1110303", 190}, {"1110304", 280}, {"1110305", 280},
	}
	for idx, tc := range order {
		sid, val := tc.sid, tc.val
		defs := data.EffectDefsOf(sid)
		if len(defs) == 0 {
			t.Fatalf("%s 运行时无 effect_defs（GroupOf 取不到组级声明）", sid)
		}
		found := false
		for _, d := range defs {
			if d.Type != "buff" {
				continue
			}
			attr, _ := d.Params["attr"].(string)
			if attr == "" {
				continue
			}
			found = true
			if attr != "iWuliBaoji" {
				t.Errorf("%s 祭剑 buff attr=%q，期望 iWuliBaoji（critLevel 读取）", sid, attr)
			}
			grades, ok := d.Params["value_by_grade"].([]any)
			if !ok || len(grades) != len(order) {
				t.Fatalf("%s 祭剑缺 value_by_grade（运行时按等级索引取值）", sid)
			}
			if got := int(grades[idx].(float64)); got != val {
				t.Errorf("%s 祭剑 value_by_grade[%d]=%d，期望 %d（与 desc 一致）", sid, idx, got, val)
			}
		}
		if !found {
			t.Errorf("%s 运行时 effect_defs 缺祭剑 buff 声明", sid)
		}
	}
}

// TestJijianMirrorMatchesRuntime 审计镜像（by_id.effects_detail）必须与运行时源
// （by_group.effect_defs）同 attr，否则会出现「改了镜像没改运行时」的静默失败。
func TestJijianMirrorMatchesRuntime(t *testing.T) {
	raw, err := os.ReadFile("internal/assets/embed/data/skills_data.json")
	if err != nil {
		t.Fatalf("读 skills_data.json: %v", err)
	}
	var doc struct {
		ByID map[string]struct {
			EffectsDetail []struct {
				Type  string          `json:"type"`
				Attr  json.RawMessage `json:"attr"`
				Value float64         `json:"value"`
			} `json:"effects_detail"`
		} `json:"by_id"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("解析 skills_data.json: %v", err)
	}
	want := map[string]float64{"1110301": 60, "1110302": 120, "1110303": 190, "1110304": 280, "1110305": 280}
	for sid, val := range want {
		found := false
		for _, e := range doc.ByID[sid].EffectsDetail {
			if e.Type != "buff" || len(e.Attr) == 0 {
				continue
			}
			var attr string
			if err := json.Unmarshal(e.Attr, &attr); err != nil || attr == "" {
				continue
			}
			found = true
			if attr != "iWuliBaoji" {
				t.Errorf("%s 镜像 buff attr=%q，期望 iWuliBaoji", sid, attr)
			}
			if e.Value != val {
				t.Errorf("%s 镜像 value=%v，期望 %v（与 desc 一致）", sid, e.Value, val)
			}
		}
		if !found {
			t.Errorf("%s 镜像缺祭剑 buff 声明", sid)
		}
	}
}
