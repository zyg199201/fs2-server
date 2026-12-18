package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"testing"
)

// TestShapeResIDForState 变身状态映射：圣巫与南斗星官都用 10008。
func TestShapeResIDForState(t *testing.T) {
	for _, st := range []string{"圣巫", "南斗星官"} {
		r, ok := shapeResIDForState(st)
		if !ok {
			t.Fatalf("%q 应识别为变身状态", st)
		}
		if r != 10008 {
			t.Fatalf("%q 的 res_id=%d，期望 10008", st, r)
		}
	}
	// 非变身状态必须返回 false（否则会把普通 buff 当变身，发出错误外形）
	for _, st := range []string{"", "无敌", "热血沸腾", "不存在的状态"} {
		if _, ok := shapeResIDForState(st); ok {
			t.Fatalf("%q 不应识别为变身状态", st)
		}
	}
}

// TestSetShapeFreezesOriginal 登记变身必须同时冻结原始 res_id。
func TestSetShapeFreezesOriginal(t *testing.T) {
	c := &TurnCtx{}
	c.SetShape(7, 10008, 22001)

	if got := c.ShapeOf(7); got != 10008 {
		t.Fatalf("ShapeOf=%d 期望 10008", got)
	}
	sh, ok := c.ClearShape(7)
	if !ok {
		t.Fatal("ClearShape 应返回 true")
	}
	if sh.ResID != 10008 || sh.OrigResID != 22001 {
		t.Fatalf("登记内容错：res=%d orig=%d", sh.ResID, sh.OrigResID)
	}
	// 清掉之后不再有记录
	if got := c.ShapeOf(7); got != 0 {
		t.Fatalf("ClearShape 后 ShapeOf=%d 期望 0", got)
	}
}

// TestSetShapeIdempotent 重复登记不覆盖（保留最初的原始外形）。
func TestSetShapeIdempotent(t *testing.T) {
	c := &TurnCtx{}
	c.SetShape(7, 10008, 22001)
	c.SetShape(7, 10009, 99999) // 第二次不应生效
	sh, ok := c.ClearShape(7)
	if !ok || sh.ResID != 10008 || sh.OrigResID != 22001 {
		t.Fatalf("重复登记被覆盖：%+v", sh)
	}
}

// TestRestoreShapeAppendsRow 还原必须向当前组追加一条 80（原 res_id）。
func TestRestoreShapeAppendsRow(t *testing.T) {
	c := &TurnCtx{}
	g := &ActionGroup{}
	e := &engine{ctx: c, g: g}

	c.SetShape(7, 10008, 22001)
	e.restoreShape(7)

	if len(g.Shapes) != 1 {
		t.Fatalf("应有 1 条还原行，实际 %d", len(g.Shapes))
	}
	if g.Shapes[0].Target != 7 || g.Shapes[0].ResID != 22001 {
		t.Fatalf("还原行错：%+v", g.Shapes[0])
	}
	// 二次还原不应重复发
	e.restoreShape(7)
	if len(g.Shapes) != 1 {
		t.Fatalf("二次还原多发了：%d", len(g.Shapes))
	}
}

// TestRestoreShapeSkipsWhenNoOrig 原始 resid 未知时不发（避免白块）。
func TestRestoreShapeSkipsWhenNoOrig(t *testing.T) {
	c := &TurnCtx{}
	g := &ActionGroup{}
	e := &engine{ctx: c, g: g}

	c.SetShape(7, 10008, 0) // 没记到原始外形
	e.restoreShape(7)

	if len(g.Shapes) != 0 {
		t.Fatalf("原始 resid 未知时不应发还原行，实际 %d", len(g.Shapes))
	}
}

// TestRestoreAllShapes 战斗结束还原全部变身单位。
func TestRestoreAllShapes(t *testing.T) {
	c := &TurnCtx{}
	g := &ActionGroup{}
	e := &engine{ctx: c, g: g}

	c.SetShape(7, 10008, 22001)
	c.SetShape(8, 10008, 22002)
	if n := e.RestoreAllShapes(); n != 2 {
		t.Fatalf("应还原 2 个，实际 %d", n)
	}
	if len(g.Shapes) != 2 {
		t.Fatalf("应产生 2 条还原行，实际 %d", len(g.Shapes))
	}
	// 再调一次应为 0（都还原完了）
	if n := e.RestoreAllShapes(); n != 0 {
		t.Fatalf("二次还原应为 0，实际 %d", n)
	}
}

// TestApplyShapeChangeOnlyForShapeStates 只有变身状态才会产生 80 行。
func TestApplyShapeChangeOnlyForShapeStates(t *testing.T) {
	c := &TurnCtx{}
	g := &ActionGroup{}
	e := &engine{ctx: c, g: g}

	e.applyShapeChange(7, "无敌") // 非变身
	if len(g.Shapes) != 0 {
		t.Fatalf("非变身状态不应产生 80：%+v", g.Shapes)
	}

	e.applyShapeChange(7, "圣巫")
	if len(g.Shapes) != 1 || g.Shapes[0].ResID != 10008 {
		t.Fatalf("圣巫应产生 1 条 80(res=10008)：%+v", g.Shapes)
	}
	// 同组重复挂同一变身只发一条
	e.applyShapeChange(7, "圣巫")
	if len(g.Shapes) != 1 {
		t.Fatalf("同组重复变身应合并：%d", len(g.Shapes))
	}
}

// TestShengwuSkillProducesShapeRow 端到端：用真实 skills_data 跑「圣巫」的
// buff 效果，必须在动作组里产生一条 80 变身（res_id=10008）。
func TestShengwuSkillProducesShapeRow(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("加载 skills_data: %v", err)
	}
	defs := data.EffectDefsOf("1320901") // 圣巫
	if len(defs) == 0 {
		t.Skip("skills_data 缺 1320901（数据版本差异）")
	}
	// 找到「圣巫」这条 buff 效果
	var buff Effect
	found := false
	for _, d := range defs {
		if d.Type != "buff" && d.Type != "debuff" {
			continue
		}
		if st := effStringOr(d.Params, "state", ""); st == "圣巫" {
			buff = Effect{Type: d.Type, Params: d.Params}
			found = true
			break
		}
	}
	if !found {
		t.Skip("1320901 的 effect_defs 里没有 state=圣巫 的 buff（数据版本差异）")
	}

	ctx := &TurnCtx{}
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{
		Caster:    7,
		SkillID:   "1320901",
		Scope:     map[string]uint64{},
		GroupSpec: &targetSpec{Side: "self", Selector: "single"},
	}}
	if err := e.applyBuffDebuff(buff, false); err != nil {
		t.Fatalf("applyBuffDebuff: %v", err)
	}

	if len(g.Shapes) == 0 {
		t.Fatalf("圣巫应产生 80 变身行，实际 0（g.Shapes=%+v）", g.Shapes)
	}
	got := g.Shapes[0]
	if got.Target != 7 || got.ResID != 10008 {
		t.Fatalf("变身行错：%+v，期望 {7, 10008}", got)
	}
	if ctx.ShapeOf(7) != 10008 {
		t.Fatalf("变身未登记：ShapeOf=%d", ctx.ShapeOf(7))
	}
}

// effStringOr 读 string 参数，缺失时返回 def。
func effStringOr(p map[string]any, key, def string) string {
	if v, ok := p[key]; ok {
		if s, ok2 := v.(string); ok2 && s != "" {
			return s
		}
	}
	return def
}
