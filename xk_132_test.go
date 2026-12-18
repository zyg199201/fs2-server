package fs2server

// xk_132_test.go —— 圣巫 132 保真修复守卫测试（#13）。
//
// 依据：tmp/sw_132/02_engine_gap.md（机制矩阵 §1-§9）、
// tmp/sw_132/03_client_gap.md（命令 74 wire 契约）、
// team-lead 拍板口径（2026-12-03）：
//   - 0 灵魂回魂咒（132100）：恰好复活 1 个尸体、不扣资源（用户确认，非缺陷）；
//   - 132050 露华引：3×3 范围内血量最低 4 个（E11：sort+shape 约束）；
//   - 骷髅/灵魂 wire：75/74（绝不允许 50/52）。
// 测试以 desc 与客户端权威表为准，不迎合实现；不删改 xk_131_test.go。

import (
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"strconv"
	"strings"
	"testing"
	"time"
)

const sw132Player = int32(100001)

// sw132Ctx 标准站位：玩家(order8) + 两名友方(order9/10) + 一名敌人(order13)。
func sw132Ctx() (*TurnCtx, *stubUnitSource) {
	ctx := NewTurnCtx()
	src := &stubUnitSource{
		attrs:  map[int32]map[string]uint64{},
		hps:    map[int32][2]int32{},
		mps:    map[int32][2]int32{},
		skills: map[int32][]uint32{},
	}
	ctx.RegisterAt(sw132Player, UnitHero, 1, 8)
	src.hps[sw132Player] = [2]int32{12800, 12800}
	src.attrs[sw132Player] = map[string]uint64{"iAttack": 307, "iQiangshui": 100, "iHpMax": 12800}
	for i, order := range []int32{9, 10} {
		id := int32(100002 + i)
		ctx.RegisterAt(id, UnitHero, 1, order)
		src.hps[id] = [2]int32{12800, 12800}
		src.attrs[id] = map[string]uint64{"iSpeed": 100}
	}
	ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	src.hps[900001] = [2]int32{fightEnemyHP, fightEnemyHP}
	src.attrs[900001] = map[string]uint64{"iSpeed": 100}
	ctx.SetSource(src)
	return ctx, src
}

func sw132Env(skillID string) *EffectEnv {
	return &EffectEnv{
		Caster: sw132Player, SkillID: skillID,
		Scope:    map[string]uint64{"iAttack": 307, "iQiangshui": 100},
		CmdForce: 1, CmdOrder: 8,
	}
}

// sw132Engine 独立引擎句柄（直接调单效果原语用，如 absorbAndReduce / applyCDSetGroup）。
func sw132Engine(ctx *TurnCtx, skillID string) *engine {
	return &engine{ctx: ctx, g: &ActionGroup{}, env: sw132Env(skillID)}
}

// sw132Run 用真实效果流跑一组声明（与 skillHandler 同构），失败即 Fatal。
func sw132Run(t *testing.T, ctx *TurnCtx, skillID string, defs ...Effect) *ActionGroup {
	t.Helper()
	g := &ActionGroup{}
	if err := runEffectDefs(ctx, g, defs, sw132Env(skillID)); err != nil {
		t.Fatalf("技能 %s 效果流失败: %v", skillID, err)
	}
	return g
}

// sw132RunAt 同 sw132Run，但点选位指向 order（友方 100002=order9、100003=order10）。
func sw132RunAt(t *testing.T, ctx *TurnCtx, skillID string, order int32, defs ...Effect) *ActionGroup {
	t.Helper()
	g := &ActionGroup{}
	env := sw132Env(skillID)
	env.CmdOrder = order
	if err := runEffectDefs(ctx, g, defs, env); err != nil {
		t.Fatalf("技能 %s(order=%d) 效果流失败: %v", skillID, order, err)
	}
	return g
}

func sw132FightSession(t *testing.T, skills ...uint32) (*Server, *session, <-chan []byte, int32) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	sess.actor.State.School = 3 // 圣巫：132 系（化魄/圣巫被动）
	sess.actor.State.Depart = 12
	sess.actor.State.Skills = skills
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	return srv, sess, ch, int32(sess.actor.State.UID)
}

func sw132GroupDefs(t *testing.T, group string) []skillpkg.EffectDef {
	t.Helper()
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	g := data.ByGroup[group]
	if g == nil {
		t.Fatalf("by_group 缺 %s", group)
	}
	return g.EffectDefs
}

func sw132FindDef(t *testing.T, group, typ string) *skillpkg.EffectDef {
	t.Helper()
	for i := range sw132GroupDefs(t, group) {
		if sw132GroupDefs(t, group)[i].Type == typ {
			d := sw132GroupDefs(t, group)[i]
			return &d
		}
	}
	t.Fatalf("%s 缺 %q 效果声明", group, typ)
	return nil
}

func sw132WantInt(t *testing.T, p map[string]any, key string) int {
	t.Helper()
	v, ok := p[key]
	if !ok {
		t.Fatalf("缺参数 %s", key)
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("参数 %s 非数字: %v", key, v)
	}
	return int(f)
}

// ---------- A. 数据守卫 ----------

func TestSW132DataGuards(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("skillpkg.LoadSkillData: %v", err)
	}
	// 11 个组级声明齐全（132010..132110）。
	for _, g := range []string{"132010", "132020", "132030", "132040", "132050",
		"132060", "132070", "132080", "132090", "132100", "132110"} {
		if data.ByGroup[g] == nil {
			t.Errorf("by_group 缺 %s", g)
		}
	}
	// 化魄被动：组级存在 + 1320801 passive=true（开战登记的灵魂来源）。
	if s := data.ByID["1320801"]; s == nil || !s.Passive {
		t.Errorf("1320801 应为被动（灵魂来源），实得 %+v", s)
	}

	// 132090 圣巫变身：耗 2 灵魂、无敌 2 回合、圣巫 buff 携带施法侧 +50%。
	spend := sw132FindDef(t, "132090", "spend")
	if got := sw132WantInt(t, spend.Params, "amount"); got != 2 {
		t.Errorf("132090 灵魂消耗=%d，应为 2", got)
	}
	var wudi, shengwu *skillpkg.EffectDef
	for i := range sw132GroupDefs(t, "132090") {
		d := sw132GroupDefs(t, "132090")[i]
		if d.Type != "buff" {
			continue
		}
		switch d.Params["state"] {
		case "无敌":
			wudi = &d
		case "圣巫":
			shengwu = &d
		}
	}
	if wudi == nil || sw132WantInt(t, wudi.Params, "turns") != 2 {
		t.Error("132090 缺 无敌 buff 或回合数≠2")
	}
	if shengwu == nil || sw132WantInt(t, shengwu.Params, "turns") != 2 {
		t.Error("132090 缺 圣巫 buff 或回合数≠2")
	} else {
		if v, ok := shengwu.Params["out_heal_bonus_pct"].(float64); !ok || int(v) != 50 {
			t.Errorf("圣巫 buff 应声明 out_heal_bonus_pct=50（施法侧），实得 %v", shengwu.Params["out_heal_bonus_pct"])
		}
	}
	cd := sw132FindDef(t, "132090", "cd_set_group")
	if cd.Params["skill"] != "132090" || cd.Params["exclude_caster"] != true ||
		sw132WantInt(t, cd.Params, "rounds") != 8 {
		t.Errorf("132090 cd_set_group 应为 {132090, exclude_caster, rounds=8}，实得 %v", cd.Params)
	}

	// 132100 回魂咒：spend 999=耗全部；cd_set_group 不排除施法者（desc「本方所有人」）。
	spend2 := sw132FindDef(t, "132100", "spend")
	if got := sw132WantInt(t, spend2.Params, "amount"); got != 999 {
		t.Errorf("132100 灵魂消耗=%d，应为 999（耗全部）", got)
	}
	if sw132FindDef(t, "132100", "revive") == nil {
		t.Error("132100 缺 revive 声明")
	}
	cd2 := sw132FindDef(t, "132100", "cd_set_group")
	if cd2.Params["skill"] != "132100" || sw132WantInt(t, cd2.Params, "rounds") != 5 {
		t.Errorf("132100 cd_set_group 应为 {132100, rounds=5}，实得 %v", cd2.Params)
	}
	if b, _ := cd2.Params["exclude_caster"].(bool); b {
		t.Error("132100 cd_set_group 不应 exclude_caster（desc：本方所有人进入冷却，含施法者）")
	}

	// 132110 同袍：shared + on_break_rain + turns 3；施放 +1 灵魂。
	sh := sw132FindDef(t, "132110", "shield")
	if sh.Params["state"] != "同袍" || sh.Params["shared"] != true || sh.Params["on_break_rain"] != true ||
		sw132WantInt(t, sh.Params, "turns") != 3 {
		t.Errorf("132110 shield 应为 {同袍, shared, on_break_rain, turns=3}，实得 %v", sh.Params)
	}
	gain := sw132FindDef(t, "132110", "gain")
	if gain.Params["resource"] != "soul" || sw132WantInt(t, gain.Params, "amount") != 1 {
		t.Errorf("132110 gain 应为 soul+1，实得 %v", gain.Params)
	}

	// 132040 清源咒：耗 1 灵魂 + 刷新雨泽咒/露华引至 4 回合。
	if p := sw132FindDef(t, "132040", "spend").Params; p["resource"] != "soul" || sw132WantInt(t, p, "amount") != 1 {
		t.Errorf("132040 spend 应为 soul-1，实得 %v", p)
	}
	rf := sw132FindDef(t, "132040", "refresh")
	states, _ := rf.Params["states"].([]any)
	if len(states) != 2 || states[0] != "雨泽咒" || states[1] != "露华引" ||
		sw132WantInt(t, rf.Params, "turns") != 4 {
		t.Errorf("132040 refresh 应为 {[雨泽咒,露华引], turns=4}，实得 %v", rf.Params)
	}

	// E11：132050 露华引 4 级 target = 3×3(around w3 h3) 内血量百分比最低 4 个。
	for _, sid := range []string{"1320501", "1320502", "1320503", "1320504"} {
		s := data.ByID[sid]
		if s == nil {
			t.Fatalf("by_id 缺 %s", sid)
		}
		tg := s.Target
		if tg == nil {
			t.Fatalf("%s 缺 target 声明", sid)
		}
		checks := []struct {
			key  string
			want any
		}{{"selector", "sort"}, {"shape", "around"}, {"w", float64(3)}, {"h", float64(3)},
			{"count", float64(4)}, {"by", "hp_percent"}, {"order", "asc"}}
		for _, c := range checks {
			if got := tg[c.key]; got != c.want {
				t.Errorf("%s target.%s=%v，期望 %v（E11：3×3 内血量最低 4 个）", sid, c.key, got, c.want)
			}
		}
	}
	// 复活技必须 include_dead（否则选不到尸体——131 报告 §六同款缺口）。
	for _, sid := range []string{"1320201", "1320202", "1321001", "1321002"} {
		s := data.ByID[sid]
		if s == nil || s.Target == nil {
			t.Fatalf("%s 缺 by_id/target", sid)
		}
		if b, _ := s.Target["include_dead"].(bool); !b {
			t.Errorf("%s target 缺 include_dead=true（复活技选不到尸体）", sid)
		}
	}
	// 回魂咒动态数量：count_resource{soul,min1,max10}。
	if s := data.ByID["1321001"]; s != nil {
		cr, _ := s.Target["count_resource"].(map[string]any)
		if cr == nil || cr["resource"] != "soul" {
			t.Errorf("1321001 target 缺 count_resource{soul}（回魂数量随灵魂数）")
		}
	}
	// 132010 水明决：by_id target 补 include_selected=true（点选目标占 1 席）。
	if s := data.ByID["1320101"]; s != nil {
		if b, _ := s.Target["include_selected"].(bool); !b {
			t.Errorf("1320101 target 缺 include_selected=true（数据契约 D1-D7）")
		}
	}
}

// TestSW132LuHuaYinShapeExclusion —— E11 交叉验证（独立反例，不与
// xk_132_targets_test.go 的 TestXK132LuHuaYinSortShape 重复断言）：
// 范围外全场血量最低的单位不得入选。站位（每行 5 列，order-1 → row/col）：
//
//	玩家 order8  = row1,col2（点选中心）
//	友方 100002 order9  = row1,col3（3×3 圈内，血量较低）
//	友方 100003 order10 = row1,col4（圈内边缘外：dc=2 超出 w3，全场血量最低）
//
// sort{by:hp_percent,asc,count:4,shape:around,w3,h3} 只能取到中心+圈内成员。
func TestSW132LuHuaYinShapeExclusion(t *testing.T) {
	ctx, src := sw132Ctx()
	// 点选中心 = 玩家本体（order8）；100002 在圈内且血量更低；100003 圈外且全场最低。
	src.hps[100002] = [2]int32{6000, 12800} // 46.9%
	src.hps[100003] = [2]int32{100, 12800}  // 0.8% 全场最低但在 3×3 圈外
	target := map[string]any{
		"side": "ally", "selector": "sort", "by": "hp_percent", "order": "asc",
		"count": float64(4), "shape": "around", "w": float64(3), "h": float64(3),
	}
	e := sw132Engine(ctx, "1320501")
	got := e.targetsOf(Effect{Type: "buff", Params: map[string]any{"target": target}})
	if len(got) != 2 {
		t.Fatalf("3×3 圈内应只有玩家+100002 两个候选，实得 %v", got)
	}
	for _, id := range got {
		if id == 100003 {
			t.Fatal("范围外全场血量最低的 100003 不应入选（E11 sort+shape 约束失效）")
		}
	}
	seen := map[int32]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if !seen[sw132Player] || !seen[100002] {
		t.Fatalf("应选中圈内 {玩家,100002}，实得 %v", got)
	}
}

// ---------- B. 灵魂 wire：74 / 51,linghun（严禁 50/52） ----------

func TestSW132SoulWire(t *testing.T) {
	srv, sess, ch, uid := sw132FightSession(t, 1110103, 1320801)
	ctx := sess.battle.Ctx
	if holders := ctx.HoldersOfPassive("132080"); len(holders) != 1 || holders[0] != uid {
		t.Fatalf("开战未登记化魄 132080 持有者：%v", holders)
	}
	uidStr := strconv.Itoa(int(uid))

	// +3 灵魂 → 74,uid,3（命令 74，不是 50/52）。
	ctx.AddResource(uid, "soul", 3)
	ctx.MarkSoulDirty()
	srv.Fight().flushSoul(sess, false)
	var frames []string
	for _, p := range drainFrames(ch, 60*time.Millisecond) {
		frames = append(frames, fightMsgPayload(p))
	}
	all := strings.Join(frames, "；")
	if !strings.Contains(all, "74,"+uidStr+",3") {
		t.Fatalf("入账 3 灵魂未下发 74,%s,3；帧流：%s", uidStr, all)
	}
	if strings.Contains(all, "50,"+uidStr+",linghun") || strings.Contains(all, "52,"+uidStr+",linghun") {
		t.Fatalf("灵魂不得走 50/52（客户端解析不了 param_list）；帧流：%s", all)
	}

	// 归零 → 51,uid,linghun 撤图标，且不得出现 74,uid,0。
	ctx.SpendResource(uid, "soul", 3)
	ctx.MarkSoulDirty()
	srv.Fight().flushSoul(sess, false)
	frames = nil
	for _, p := range drainFrames(ch, 60*time.Millisecond) {
		frames = append(frames, fightMsgPayload(p))
	}
	all = strings.Join(frames, "；")
	if !strings.Contains(all, "51,"+uidStr+",linghun") {
		t.Fatalf("灵魂归零未下发 51,%s,linghun（角标撤不掉）；帧流：%s", uidStr, all)
	}
	if strings.Contains(all, "74,"+uidStr+",0") {
		t.Fatalf("归零应发 51 撤图标而非 74,uid,0；帧流：%s", all)
	}

	// 回合末 refreshSouls 强制重发（客户端 set_hero 清帧后图标要挂回来）。
	ctx.AddResource(uid, "soul", 5) // 未置脏：只有 force=true 才发
	srv.Fight().refreshSouls(sess, mustFightTables(t))
	frames = nil
	for _, p := range drainFrames(ch, 60*time.Millisecond) {
		frames = append(frames, fightMsgPayload(p))
	}
	all = strings.Join(frames, "；")
	if !strings.Contains(all, "74,"+uidStr+",5") {
		t.Fatalf("回合末未强制重发 74,%s,5；帧流：%s", uidStr, all)
	}
}

// ---------- C. cd_set_group：7 位 CD 全档写入 + exclude_caster ----------

func TestSW132CDSetGroup(t *testing.T) {
	ctx, _ := sw132Ctx()
	e := sw132Engine(ctx, "1320901")
	if err := e.applyCDSetGroup(Effect{Type: "cd_set_group", Params: map[string]any{
		"skill": "132090", "scope": "allies", "exclude_caster": true, "rounds": 8,
	}}); err != nil {
		t.Fatalf("applyCDSetGroup: %v", err)
	}
	// 132090 圣巫仅 1320901 一级（sw-config：132090 只有 1 级）。
	for _, sid := range []string{"1320901"} {
		for _, ally := range []int32{100002, 100003} {
			if left, ok := ctx.CDLeft(ally, sid); !ok || left != 8 {
				t.Errorf("队友 %d 技能 %s CD=(%d,%v)，应写入 (8,true)——未施放过也要能进 CD", ally, sid, left, ok)
			}
		}
		if _, ok := ctx.CDLeft(sw132Player, sid); ok {
			t.Errorf("exclude_caster=true 时施法者不应被写 CD（%s）", sid)
		}
	}
	// 132100 口径：本方所有人（含施法者）。
	if err := e.applyCDSetGroup(Effect{Type: "cd_set_group", Params: map[string]any{
		"skill": "132100", "scope": "allies", "rounds": 5,
	}}); err != nil {
		t.Fatalf("applyCDSetGroup(132100): %v", err)
	}
	for _, sid := range []string{"1321001", "1321002", "1321003", "1321004"} {
		for _, fid := range []int32{sw132Player, 100002, 100003} {
			if left, ok := ctx.CDLeft(fid, sid); !ok || left != 5 {
				t.Errorf("%d 技能 %s CD=(%d,%v)，应写入 (5,true)", fid, sid, left, ok)
			}
		}
	}
}

// ---------- D. applyRefresh 同步 Linger.Rounds ----------

func TestSW132RefreshSyncsLinger(t *testing.T) {
	ctx, _ := sw132Ctx()
	target := sw132Player // 环境寻址 CmdOrder=8 → 玩家本体
	ctx.AddState(target, &activeState{Key: "露华引", Turns: 1})
	ctx.AddLinger(LingerTick{Target: target, Key: "露华引", Rounds: 1, Heal: true,
		Formula: "100", Scope: map[string]uint64{}})
	g := sw132Run(t, ctx, "1320401", Effect{Type: "refresh", Params: map[string]any{
		"states": []any{"雨泽咒", "露华引"}, "turns": 4,
		"target": map[string]any{"side": "ally", "selector": "single"},
	}})
	if st := ctx.FindState(target, "露华引"); st == nil || st.Turns != 4 {
		t.Fatalf("露华引 状态 Turns=%v，应刷新为 4", st)
	}
	rounds := int32(-1)
	for _, lt := range ctx.Lingers {
		if lt.Target == target && lt.Key == "露华引" {
			rounds = lt.Rounds
		}
	}
	if rounds != 4 {
		t.Fatalf("露华引 Linger.Rounds=%d，应同步为 4（否则 HOT 提前停跳，界面却显示 4 回合）", rounds)
	}
	if wk, ok := config.StatusWireKey("露华引"); ok {
		found := false
		for _, a := range g.Addons {
			if a.Target == target && a.Key == wk && a.Bout != nil && *a.Bout == 4 {
				found = true
			}
		}
		if !found {
			t.Errorf("refresh 未发 %s bout=4 的 50 行", wk)
		}
	}
}

// ---------- E. shared 护盾：全成员吸收 / 打爆雨泽咒 / 到期静默撤池 ----------

func TestSW132SharedShieldBreakAndExpiry(t *testing.T) {
	// A. 共享池：非中心成员挨打也走同一个池；打爆 → 全员雨泽咒。
	ctx, _ := sw132Ctx()
	sw132Run(t, ctx, "1321101", Effect{Type: "shield", Params: map[string]any{
		"state": "同袍", "absorb_formula": "1000", "turns": 3,
		"shared": true, "on_break_rain": true,
		"target": map[string]any{"side": "ally", "selector": "all"},
	}})
	pool := ctx.ShieldPool("同袍")
	if pool == nil || len(pool.Members) != 3 {
		t.Fatalf("同袍池应存在且覆盖 3 名成员，实得 %v", pool)
	}
	var center int32
	for fid := range pool.Members {
		if ctx.FindState(fid, "同袍") != nil {
			center = fid
		}
	}
	if center == 0 {
		t.Fatal("shared 池应有且仅有中心（首个目标）挂状态发 50 行")
	}
	var member int32
	for fid := range pool.Members {
		if fid != center {
			member = fid
			break
		}
	}
	if ctx.FindState(member, "同袍") != nil {
		t.Error("非中心成员不应挂状态（客户端只画一个罩子）")
	}
	e := sw132Engine(ctx, "1321101")
	if left := e.absorbAndReduce(member, 400, false); left != 0 {
		t.Fatalf("非中心成员 400 伤害未被池吸收，剩余 %d", left)
	}
	if pool.Amount != 600 {
		t.Fatalf("共享池余量=%d，应为 600", pool.Amount)
	}
	_ = e.absorbAndReduce(member, 600, false) // 打爆
	if ctx.ShieldPool("同袍") != nil {
		t.Fatal("池打爆后未移除")
	}
	rain := 0
	for _, lt := range ctx.Lingers {
		if lt.Key == "雨泽咒" {
			rain++
		}
	}
	if rain != 3 {
		t.Errorf("打爆后应有 3 名成员获得雨泽咒（on_break_rain），实得 %d", rain)
	}

	// B. 到期撤池：不打爆不给雨泽咒（tick 走 expirePool）。
	srv, sess, ch, uid := sw132FightSession(t, 1110103)
	bctx := sess.battle.Ctx
	sw132Run(t, bctx, "1321101", Effect{Type: "shield", Params: map[string]any{
		"state": "同袍", "absorb_formula": "1000", "turns": 3,
		"shared": true,
		"target": map[string]any{"side": "ally", "selector": "single"},
	}})
	for i := range bctx.Lingers {
		bctx.Lingers[i].Rounds = 1 // 直接推到最后一跳
	}
	srv.Fight().tickLingers(sess, mustFightTables(t))
	drainFrames(ch, 60*time.Millisecond)
	if bctx.ShieldPool("同袍") != nil {
		t.Fatal("护盾 turns 到期未撤池（3 回合后仍在吸收）")
	}
	if bctx.FindState(uid, "同袍") != nil {
		t.Error("到期后中心状态未清")
	}
	for _, lt := range bctx.Lingers {
		if lt.Key == "雨泽咒" {
			t.Error("到期撤池不得触发雨泽咒（desc：没打爆不给）")
		}
	}
}

// ---------- F. 复活 +1 灵魂 / 尸爆禁复活 / 0 灵魂回魂咒恰好 1 个 ----------

func TestSW132ReviveSoulAndZeroSoulHuihun(t *testing.T) {
	// A. 本系复活 → +1 灵魂（仅当施法者学化魄且尸体真被拉回）。
	ctx, src := sw132Ctx()
	ally := int32(100002)
	src.hps[ally] = [2]int32{0, 12800}
	ctx.SetPassives(sw132Player, []string{"1320801"})
	g := sw132RunAt(t, ctx, "1320201", 9, Effect{Type: "revive", Params: map[string]any{
		"formula": "500",
		"target":  map[string]any{"side": "ally", "selector": "single", "include_dead": true},
	}})
	dieClear := false
	for _, a := range g.Addons {
		if a.Target == ally && a.Key == "die" && a.Clear {
			dieClear = true
		}
	}
	if !dieClear {
		t.Error("复活未发 51,die 清死亡图标")
	}
	if got := ctx.ResourceOf(sw132Player, "soul"); got != 1 {
		t.Errorf("化魄复活 +1 灵魂，实得 %d", got)
	}
	if !ctx.TakeSoulDirty() {
		t.Error("灵魂入账未置脏标记（74 不会补发）")
	}

	// B. 尸爆禁复活：BlockRevive 拦截，不 +1、无 die 行。
	ctx2, src2 := sw132Ctx()
	src2.hps[ally] = [2]int32{0, 12800}
	ctx2.SetPassives(sw132Player, []string{"1320801"})
	ctx2.MarkBlockRevive(ally)
	g2 := sw132RunAt(t, ctx2, "1320201", 9, Effect{Type: "revive", Params: map[string]any{
		"formula": "500",
		"target":  map[string]any{"side": "ally", "selector": "single", "include_dead": true},
	}})
	for _, a := range g2.Addons {
		if a.Target == ally && a.Key == "die" {
			t.Error("尸爆尸体不应产出 die 行（复活被禁）")
		}
	}
	if got := ctx2.ResourceOf(sw132Player, "soul"); got != 0 {
		t.Errorf("禁复活不得入账灵魂，实得 %d", got)
	}

	// C. 0 灵魂回魂咒（用户口径）：恰好复活 1 个尸体、不扣资源、不报错。
	ctx3, src3 := sw132Ctx()
	src3.hps[100002] = [2]int32{0, 12800}
	src3.hps[100003] = [2]int32{0, 12800}
	g3 := sw132RunAt(t, ctx3, "1321001", 9,
		Effect{Type: "revive", Params: map[string]any{
			"formula": "100",
			"target": map[string]any{"side": "ally", "selector": "sort",
				"by": "hp_percent", "order": "asc",
				"count_resource": map[string]any{"resource": "soul", "min": float64(1), "max": float64(10)},
				"include_dead":   true},
		}},
		Effect{Type: "spend", Params: map[string]any{"resource": "soul", "amount": 999, "once": true}},
		Effect{Type: "cd_set_group", Params: map[string]any{"skill": "132100", "scope": "allies", "rounds": 5}},
	)
	revived := map[int32]bool{}
	for _, r := range g3.Rows {
		if r.Kind == "hp" && r.Value > 0 {
			revived[r.Target] = true
		}
	}
	for _, a := range g3.Addons {
		if a.Key == "die" && a.Clear {
			revived[a.Target] = true
		}
	}
	if len(revived) != 1 {
		t.Errorf("0 灵魂回魂咒应恰好复活 1 个尸体（count_resource min=1），实得 %d 个：%v", len(revived), revived)
	}
	if got := ctx3.ResourceOf(sw132Player, "soul"); got != 0 {
		t.Errorf("0 灵魂施放不得扣资源（耗全部=0），实得 %d", got)
	}
}

// ---------- G. 化魄治疗累计：满 10000 +1、有效治疗口径、cap 满不入账 ----------

func TestSW132HealAccSettle(t *testing.T) {
	srv, sess, _, uid := sw132FightSession(t, 1110103, 1320801)
	tables := mustFightTables(t)
	ctx := sess.battle.Ctx
	if cap := ctx.ResourceCap(uid, "soul"); cap != 10 {
		t.Fatalf("化魄应登记 soul cap=10（基线口径），实得 %d", cap)
	}
	ctx.AddHealAcc(uid, 12000)
	srv.Fight().settleHealAcc(sess, tables)
	if got := ctx.ResourceOf(uid, "soul"); got != 1 {
		t.Fatalf("12000 有效治疗应结算 +1 灵魂，实得 %d", got)
	}
	// 余数跨回合累计（基线 `while _acc>=10000: _acc-=10000` 保留余数）：
	// 12000 → +1 灵魂、余 2000 留在账本，下回合继续累计（旧实现清零会
	// 导致单回合不足 10000 时化魄永远攒不到灵魂）。
	if acc := ctx.TakeHealAcc(uid); acc != 2000 {
		t.Fatalf("结算后应保留余数 2000 跨回合累计，实得 %d", acc)
	}
	ctx.AddHealAcc(uid, 2000) // 放回账本（TakeHealAcc 已取走）
	ctx.AddHealAcc(uid, 20000)
	srv.Fight().settleHealAcc(sess, tables)
	if got := ctx.ResourceOf(uid, "soul"); got != 3 {
		t.Fatalf("20000 应结算 +2（每满 10000 +1），实得 %d", got)
	}
	// 整数除法口径：单次 25000 → +2（余 5000 丢弃，不滚存）。
	ctx.AddHealAcc(uid, 25000)
	srv.Fight().settleHealAcc(sess, tables)
	if got := ctx.ResourceOf(uid, "soul"); got != 5 {
		t.Fatalf("25000 应整数除法结算 +2（3→5），实得 %d", got)
	}
	// cap 满：扣减不入账。
	ctx.AddResource(uid, "soul", 7) // 3 → 10（cap）
	ctx.AddHealAcc(uid, 10000)
	srv.Fight().settleHealAcc(sess, tables)
	if got := ctx.ResourceOf(uid, "soul"); got != 10 {
		t.Fatalf("soul cap=10 时不得再入账，实得 %d", got)
	}

	// 有效治疗口径：满血目标 0 入账；溢出只按实际落血量。
	pctx, psrc := sw132Ctx()
	pctx.SetPassives(sw132Player, []string{"1320801"})
	healDef := func(expr string) Effect {
		return Effect{Type: "heal", Params: map[string]any{
			"formula": expr,
			"target":  map[string]any{"side": "ally", "selector": "single"},
		}}
	}
	// 满血目标：heal 100 全溢出 → 有效治疗 0。
	sw132RunAt(t, pctx, "1320901", 9, healDef("100"))
	if acc := pctx.TakeHealAcc(sw132Player); acc != 0 {
		t.Errorf("满血目标不应计入有效治疗，实得 %d", acc)
	}
	// 部分扣血：目标差 100 满时 heal 6000 → 只有 100 算有效治疗。
	psrc.hps[100002] = [2]int32{12700, 12800}
	sw132RunAt(t, pctx, "1320901", 9, healDef("6000"))
	if acc := pctx.TakeHealAcc(sw132Player); acc != 100 {
		t.Errorf("溢出治疗应按实际落血量（100）入账，实得 %d", acc)
	}
}

// ---------- H. 施法侧治疗加成 out_heal_bonus_pct=50（含 HOT 按 Owner） ----------

func TestSW132CasterHealBonus(t *testing.T) {
	// 即时治疗：圣巫形态下 100 → 150；叠加目标受治疗 +20% → 180。
	ctx, src := sw132Ctx()
	// 目标留足差额（2800），使 150/180 的治疗量能全部有效落血（满血不再产治疗行）。
	src.hps[100002] = [2]int32{10000, 12800}
	ctx.AddState(sw132Player, &activeState{Key: "圣巫", Turns: 2,
		Params: map[string]any{"out_heal_bonus_pct": float64(50)}})
	g := sw132RunAt(t, ctx, "1320901", 9, Effect{Type: "heal", Params: map[string]any{
		"formula": "100",
		"target":  map[string]any{"side": "ally", "selector": "single"},
	}})
	healRow := int32(-1)
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Target == 100002 && r.Value > 0 {
			healRow = r.Value
		}
	}
	if healRow != 150 {
		t.Fatalf("圣巫施法侧 +50%%：治疗 100 应发 150，实得 %d", healRow)
	}
	ctx.AddState(100002, &activeState{Key: "受疗测试", Turns: 2,
		Params: map[string]any{"heal_bonus_pct": float64(20)}})
	g = sw132RunAt(t, ctx, "1320901", 9, Effect{Type: "heal", Params: map[string]any{
		"formula": "100",
		"target":  map[string]any{"side": "ally", "selector": "single"},
	}})
	healRow = -1
	for _, r := range g.Rows {
		if r.Kind == "hp" && r.Target == 100002 && r.Value > 0 {
			healRow = r.Value
		}
	}
	if healRow != 180 {
		t.Fatalf("施法侧 +50%% × 受治疗 +20%%：应 180，实得 %d", healRow)
	}

	// HOT 跳血同样按 Owner 吃施法侧加成（露华引每回合跳）。
	srv, sess, ch, uid := sw132FightSession(t, 1110103, 1320801)
	// 玩家非满血：满血 HOT 不产回血行（用户口径 2026-12-03）。
	soloPlayerForTest(sess.battle).HP = 5000
	hctx := sess.battle.Ctx
	hctx.AddState(uid, &activeState{Key: "圣巫", Turns: 2,
		Params: map[string]any{"out_heal_bonus_pct": float64(50)}})
	hctx.AddLinger(LingerTick{Target: uid, Key: "露华引", Rounds: 2, Heal: true,
		Formula: "100", Scope: map[string]uint64{}, Owner: uid})
	plan := srv.Fight().tickLingers(sess, mustFightTables(t))
	drainFrames(ch, 60*time.Millisecond)
	hot := int32(-1)
	if plan != nil {
		for _, grp := range plan.Groups {
			for _, r := range grp.Rows {
				if r.Kind == "hp" && r.Target == uid && r.Value > 0 {
					hot = r.Value
				}
			}
		}
	}
	if hot != 150 {
		t.Fatalf("HOT 跳血应按 Owner 施法侧 +50%%：100 → 150，实得 %d", hot)
	}
}

// ---------- I. wire 键：无敌 → shengwu_wudi ----------

func TestSW132WireKeys(t *testing.T) {
	for _, c := range []struct{ key, want string }{
		{"无敌", "shengwu_wudi"}, {"圣巫无敌", "shengwu_wudi"},
		{"圣巫", "shengwu"}, {"同袍", "tongpao"},
	} {
		if got, ok := config.StatusWireKey(c.key); !ok || got != c.want {
			t.Errorf("config.StatusWireKey(%q)=(%q,%v)，期望 %q", c.key, got, ok, c.want)
		}
	}
	// buff 50 行必须用圣巫专属 wire 键（通用 wudi 图标 2000023 非圣巫变身）。
	ctx, _ := sw132Ctx()
	g := sw132RunAt(t, ctx, "1320901", 9, Effect{Type: "buff", Params: map[string]any{
		"state": "无敌", "turns": 2,
		"target": map[string]any{"side": "ally", "selector": "single"},
	}})
	found := false
	for _, a := range g.Addons {
		if a.Target == 100002 && a.Key == "shengwu_wudi" && a.Bout != nil && *a.Bout == 2 {
			found = true
		}
		if a.Key == "wudi" {
			t.Error("无敌状态不得发通用 wudi 键（应映射 shengwu_wudi）")
		}
	}
	if !found {
		t.Error("无敌 buff 未发 50,shengwu_wudi,bout=2")
	}
}
