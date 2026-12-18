package fs2server

// xuanguan_casts_internal_test.go —— 敌方施法阵营翻转与目标选择（设计 §4.1-§4.3）。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"fs2server/internal/assets"
	dungeoncfg "fs2server/internal/dungeon"
	proto "fs2server/internal/protocol"
	skillpkg "fs2server/internal/skill"
	"math/rand"
	"testing"
	"time"
)

// TestEnemyCastSideFlip targetsOf：敌方施法时 enemy<->ally 翻转，self 不变。
func TestEnemyCastSideFlip(t *testing.T) {
	ctx := newAttackCtx(testIAttack)

	// 敌对技能：声明 side=enemy（玩家视角=怪物），敌方施法翻转后应打玩家。
	env := &EffectEnv{
		Caster: 900001, SkillID: "test", CmdForce: 1, CmdOrder: 8,
		GroupSpec: &targetSpec{Side: "enemy", Selector: "single"}, EnemyCast: true,
	}
	e := &engine{ctx: ctx, g: &ActionGroup{}, env: env}
	got := e.targetsOf(Effect{Params: map[string]any{
		"target": map[string]any{"side": "enemy", "selector": "single"},
	}})
	if len(got) != 1 || got[0] != 100001 {
		t.Fatalf("敌方敌对技能应指向玩家 100001，实得 %v", got)
	}

	// 友方技能：声明 side=ally（玩家视角=玩家方），敌方施法翻转后应指向怪物。
	env = &EffectEnv{
		Caster: 900001, SkillID: "test", CmdForce: 2, CmdOrder: 8,
		GroupSpec: &targetSpec{Side: "ally", Selector: "single"}, EnemyCast: true,
	}
	e = &engine{ctx: ctx, g: &ActionGroup{}, env: env}
	got = e.targetsOf(Effect{Params: map[string]any{
		"target": map[string]any{"side": "ally", "selector": "single"},
	}})
	if len(got) != 1 || got[0] != 900002 {
		t.Fatalf("敌方友方技能应指向怪物 900002，实得 %v", got)
	}

	// self 不翻转：混合技能的自增益仍作用于施法者。
	got = e.targetsOf(Effect{Params: map[string]any{
		"target": map[string]any{"side": "self", "selector": "single"},
	}})
	if len(got) != 1 || got[0] != 900001 {
		t.Fatalf("self 目标应保持施法者 900001，实得 %v", got)
	}
}

// TestEnemyCastBuildSpellPlan 真实技能数据：敌方施放治疗落在友军，自增益留在自身。
func TestEnemyCastBuildSpellPlan(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	fs := &BattleState{Ctx: ctx}
	s := &Server{}
	e := &FightEnemy{ID: 900001}

	// 空灵决（1320702，ally single heal）：目标选残血友军 900002。
	plan := s.Fight().buildEnemySpellPlan(fs, e, 900002, EnemySkill{ID: "1320702"})
	if plan == nil {
		t.Fatal("敌方治疗技能应产出 CastPlan")
	}
	healed := false
	for _, r := range plan.Groups[0].Rows {
		if r.Kind == "hp" && r.Value > 0 {
			if r.Target != 900002 {
				t.Fatalf("治疗应落在友军 900002，实得目标 %d", r.Target)
			}
			healed = true
		}
	}
	if !healed {
		t.Fatalf("未产出治疗行: %+v", plan.Groups[0].Rows)
	}

	// 祭剑（1110301）：伤害打玩家，自增益「祭剑」挂在自己身上。
	plan = s.Fight().buildEnemySpellPlan(fs, e, 100001, EnemySkill{ID: "1110301"})
	if plan == nil {
		t.Fatal("敌方祭剑应产出 CastPlan")
	}
	damaged, buffed := false, false
	for _, r := range plan.Groups[0].Rows {
		if r.Kind == "hp" && r.Value < 0 {
			if r.Target != 100001 {
				t.Fatalf("祭剑伤害应落在玩家 100001，实得 %d", r.Target)
			}
			damaged = true
		}
	}
	for _, a := range plan.Groups[0].Addons {
		if a.Target == 900001 && !a.Clear {
			buffed = true
		}
	}
	if !damaged || !buffed {
		t.Fatalf("祭剑应伤害玩家并给自己挂祭剑: damaged=%v buffed=%v rows=%+v addons=%+v",
			damaged, buffed, plan.Groups[0].Rows, plan.Groups[0].Addons)
	}
}

// TestEnemyHealSelfScopeTargetsAlly 普渡 6411（scope=TARGET_SIDE_SELF、无组目标、
// 效果 target=ally single）：AI 必须选友军并治疗友军，不能落到玩家身上。
func TestEnemyHealSelfScopeTargetsAlly(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	e1 := &FightEnemy{ID: 900001, HP: 5000, MaxHP: 5000, MP: 1000, MaxMP: 1000}
	e2 := &FightEnemy{ID: 900002, HP: 100, MaxHP: 500, MP: 1000, MaxMP: 1000}
	fs := &BattleState{Ctx: ctx, Enemies: []*FightEnemy{e1, e2}}
	s := &Server{}
	sk := EnemySkill{ID: "6411", Name: "普渡", Category: "heal", Heal: true}

	target, ok := s.XuanGuan().enemySkillTarget(fs, e1, sk)
	if !ok {
		t.Fatal("普渡应能找到友方目标")
	}
	if target != 900002 {
		t.Fatalf("应选血量百分比最低的友军 900002，实得 %d", target)
	}

	plan := s.Fight().buildEnemySpellPlan(fs, e1, target, sk)
	if plan == nil {
		t.Fatal("普渡应产出 CastPlan")
	}
	healed := false
	for _, r := range plan.Groups[0].Rows {
		if r.Kind == "hp" && r.Value > 0 {
			if r.Target == 100001 {
				t.Fatalf("敌方普渡治到了玩家 100001")
			}
			if r.Target == 900002 {
				healed = true
			}
		}
	}
	if !healed {
		t.Fatalf("普渡应治疗友军 900002，实得 rows=%+v force=%d order=%d",
			plan.Groups[0].Rows, plan.Force, plan.Order)
	}
}

// TestEnemySkillTargetMode 技能组目标 → AI 目标类型分类。
func TestEnemySkillTargetMode(t *testing.T) {
	cases := []struct {
		spec      *targetSpec
		hostile   bool
		needCentr bool
	}{
		{&targetSpec{Side: "enemy", Selector: "single"}, true, true},
		{&targetSpec{Side: "enemy", Selector: "area"}, true, true},
		{&targetSpec{Side: "enemy", Selector: "all"}, true, false},
		{&targetSpec{Side: "ally", Selector: "single"}, false, true},
		{&targetSpec{Side: "ally", Selector: "all"}, false, false},
		{&targetSpec{Side: "self", Selector: "single"}, false, false},
	}
	for _, c := range cases {
		hostile, center := enemySkillTargetMode(c.spec)
		if hostile != c.hostile || center != c.needCentr {
			t.Fatalf("%+v: got hostile=%v center=%v, want %v/%v",
				c.spec, hostile, center, c.hostile, c.needCentr)
		}
	}
}

// TestEnemySkillScopePanel 敌方法术作用域补齐面板键并叠加状态加成。
func TestEnemySkillScopePanel(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	e := &FightEnemy{
		ID: 900001, Attack: 1000, Defence: 50, Grade: 30, Jingjie: 2,
		MaxHP: 5000, HP: 4000,
		Qiang: map[string]int32{"iQianghuo": 120},
	}
	fs := &BattleState{Ctx: ctx, Enemies: []*FightEnemy{e}}
	ctx.AddState(e.ID, &activeState{Key: "狂暴", Attrs: map[string]int32{"iAttack": 500}})
	scope := enemySkillScope(fs, e)
	if scope["iAttack"] != 1500 {
		t.Fatalf("iAttack 应为基础 1000 + 状态 500 = 1500，实得 %d", scope["iAttack"])
	}
	if scope["iHpMax"] != 5000 || scope["iHp"] != 4000 {
		t.Fatalf("血量面板不符: iHpMax=%d iHp=%d", scope["iHpMax"], scope["iHp"])
	}
	if scope["iQianghuo"] != 120 || scope["iQiangshui"] != 2000 {
		t.Fatalf("强法面板不符: 火=%d 水=%d", scope["iQianghuo"], scope["iQiangshui"])
	}
	if scope["iGrade"] != 30 || scope["iJingjie"] != 2 {
		t.Fatalf("等级/境界面板不符: grade=%d jingjie=%d", scope["iGrade"], scope["iJingjie"])
	}
	if v, err := evalSkillExpr("#k(iHpMax)/3+340", scope); err != nil || v != 2007 {
		t.Fatalf("iHpMax 公式求值应为 2007，实得 %d err=%v", v, err)
	}
}

// TestEnemySkillPanelBonus 同一敌人在 +500 攻击状态前后，技能伤害同步提升。
func TestEnemySkillPanelBonus(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	e := &FightEnemy{ID: 900001, Attack: 1000, Grade: 30, MaxHP: 5000, HP: 5000}
	fs := &BattleState{Ctx: ctx, Enemies: []*FightEnemy{e}}
	s := &Server{}

	dmgOf := func(plan *CastPlan) int32 {
		if plan == nil {
			t.Fatal("技能应产出 CastPlan")
		}
		for _, r := range plan.Groups[0].Rows {
			if r.Kind == "hp" && r.Value < 0 {
				return -r.Value
			}
		}
		t.Fatalf("未产出伤害行: %+v", plan.Groups[0].Rows)
		return 0
	}
	base := dmgOf(s.Fight().buildEnemySpellPlan(fs, e, 100001, EnemySkill{ID: "1110102"}))
	ctx.AddState(e.ID, &activeState{Key: "狂暴", Attrs: map[string]int32{"iAttack": 500}})
	buffed := dmgOf(s.Fight().buildEnemySpellPlan(fs, e, 100001, EnemySkill{ID: "1110102"}))
	if buffed <= base {
		t.Fatalf("+500 攻击后技能伤害应提升，base=%d buffed=%d", base, buffed)
	}
	if buffed-base != 500 {
		t.Fatalf("战击公式含 iAttack，伤害应 +500，base=%d buffed=%d", base, buffed)
	}
}

// TestEnemySkillMetadata 连招/蓄力/治疗元数据从技能数据推导。
func TestEnemySkillMetadata(t *testing.T) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		t.Fatalf("技能数据加载失败: %v", err)
	}
	ji, ok := newEnemySkill(data, "1110301", 60)
	if !ok {
		t.Fatal("祭剑 1110301 应为可施放技能")
	}
	if !containsStr(ji.GrantsStates, "祭剑") {
		t.Fatalf("祭剑应授予自身「祭剑」，实得 %v", ji.GrantsStates)
	}
	zhan, ok := newEnemySkill(data, "1110102", 60)
	if !ok {
		t.Fatal("战击 1110102 应为可施放技能")
	}
	if !containsStr(zhan.ConsumesStates, "祭剑") {
		t.Fatalf("战击应消耗「祭剑」，实得 %v", zhan.ConsumesStates)
	}
	xu, ok := newEnemySkill(data, "1430801", 60)
	if !ok || xu.Xuli <= 0 {
		t.Fatalf("后羿射日应为蓄力技，实得 ok=%v xuli=%d", ok, xu.Xuli)
	}
	heal, ok := newEnemySkill(data, "1320702", 60)
	if !ok || !heal.Heal {
		t.Fatalf("空灵决应为治疗技，实得 ok=%v heal=%v", ok, heal.Heal)
	}
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TestBuildEnemySkillsKeepsComboPair 技能组强制保留「祭剑+战击」连招对。
func TestBuildEnemySkillsKeepsComboPair(t *testing.T) {
	data, _ := skillpkg.LoadSkillData()
	pool := []string{"1110102", "1110301", "1320702", "1310101", "1110601"}
	rng := rand.New(rand.NewSource(7))
	skills := buildEnemySkills(data, pool, "damage", false, rng, 60)
	ids := map[string]bool{}
	for _, sk := range skills {
		ids[sk.ID] = true
	}
	if !ids["1110301"] || !ids["1110102"] {
		t.Fatalf("技能组应同时包含祭剑 1110301 与战击 1110102，实得 %v", ids)
	}
}

// TestChooseEnemySkillCombo 已有祭剑状态时 AI 优先使用战击。
func TestChooseEnemySkillCombo(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	fs := &BattleState{Ctx: ctx}
	data, _ := skillpkg.LoadSkillData()
	ji, _ := newEnemySkill(data, "1110301", 60)
	zhan, _ := newEnemySkill(data, "1110102", 60)
	e := &FightEnemy{ID: 900001, HP: 5000, MaxHP: 5000, MP: 5000, MaxMP: 5000,
		Skills: []EnemySkill{ji, zhan}}
	ctx.AddState(e.ID, &activeState{Key: "祭剑", Turns: 3, Layers: 1})
	srv := &Server{}
	if got := srv.XuanGuan().chooseEnemySkill(fs, e); got == nil || got.ID != "1110102" {
		t.Fatalf("祭剑状态存在时应优先战击 1110102，实得 %+v", got)
	}
}

// TestEnemyChargeTwoTurns 敌方蓄力：第 1 回合只发姿势，第 2 回合释放并清 xuli。
func TestEnemyChargeTwoTurns(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	fs := sess.battle

	data, _ := skillpkg.LoadSkillData()
	sk, ok := newEnemySkill(data, "1430801", 60)
	if !ok || sk.Xuli <= 0 {
		t.Fatalf("测试前提：后羿射日 1430801 应为蓄力技，ok=%v", ok)
	}
	id := fs.Enemies[0].ID
	e := &FightEnemy{ID: id, Name: "测试蓄力怪", HP: 100000, MaxHP: 100000,
		MP: 100000, MaxMP: 100000, Order: 13, Attack: 300, Grade: 60, Jingjie: 1,
		Skills: []EnemySkill{sk}}
	fs.Enemies = []*FightEnemy{e}

	pose := srv.Fight().enemyTurn(sess, tables)
	if len(pose) != 1 || !pose[0].NoCast {
		t.Fatalf("第 1 回合应只有 1 条蓄力姿势（NoCast），实得 %+v", pose)
	}
	if e.ChargingSkill != sk.ID {
		t.Fatalf("姿势后应记录 ChargingSkill=%s，实得 %q", sk.ID, e.ChargingSkill)
	}
	if e.MP != 100000 {
		t.Fatalf("蓄力姿势不应扣蓝，实得 MP=%d", e.MP)
	}
	drainFrames(ch, 50*time.Millisecond)

	release := srv.Fight().enemyTurn(sess, tables)
	if len(release) != 1 || !release[0].Release || release[0].NoCast {
		t.Fatalf("第 2 回合应释放蓄力技（Release），实得 %+v", release)
	}
	if e.ChargingSkill != "" {
		t.Fatalf("释放后应清空 ChargingSkill，实得 %q", e.ChargingSkill)
	}
	cleared := false
	for _, a := range release[0].Groups[0].Addons {
		if a.Key == chargeStateKey && a.Clear {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("释放组应含 51,self,xuli 清蓄力，实得 %+v", release[0].Groups[0].Addons)
	}
	if e.MP >= 100000 {
		t.Fatalf("释放时应扣蓝，实得 MP=%d", e.MP)
	}
}

// TestEnemyChargeDelayedByControl 蓄力期间被控制：保留蓄力，解除后释放。
func TestEnemyChargeDelayedByControl(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	fs := sess.battle

	data, _ := skillpkg.LoadSkillData()
	sk, _ := newEnemySkill(data, "1430801", 60)
	id := fs.Enemies[0].ID
	e := &FightEnemy{ID: id, Name: "测试蓄力怪", HP: 100000, MaxHP: 100000,
		MP: 100000, MaxMP: 100000, Order: 13, Attack: 300, Grade: 60, Jingjie: 1,
		Skills: []EnemySkill{sk}, ChargingSkill: sk.ID}
	fs.Enemies = []*FightEnemy{e}
	fs.Ctx.SetFlag(e.ID, FlagNoAct)

	if plans := srv.Fight().enemyTurn(sess, tables); len(plans) != 0 {
		t.Fatalf("被控制时不应出手，实得 %d 条", len(plans))
	}
	if e.ChargingSkill != sk.ID {
		t.Fatalf("被控制应延后而非取消蓄力，实得 %q", e.ChargingSkill)
	}
	fs.Ctx.ClearFlag(e.ID, FlagNoAct)
	release := srv.Fight().enemyTurn(sess, tables)
	if len(release) != 1 || !release[0].Release {
		t.Fatalf("解除控制后应释放蓄力技，实得 %+v", release)
	}
}

// TestXuanGuanOrdersCompact 站位表按数量紧凑排列。
func TestXuanGuanOrdersCompact(t *testing.T) {
	cases := map[int][]int32{
		1: {13}, 2: {13, 8}, 3: {13, 8, 12}, 4: {13, 8, 12, 14}, 5: {13, 8, 18, 12, 14},
	}
	for n, want := range cases {
		got := xuanGuanOrders(n)
		if len(got) != len(want) {
			t.Fatalf("数量 %d 站位长度不符: %v", n, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("数量 %d 站位应为 %v，实得 %v", n, want, got)
			}
		}
	}
}

// TestXuanGuanUsesLevelConfig 阵容数量/名字/站位来自每层配置。
func TestXuanGuanUsesLevelConfig(t *testing.T) {
	for _, level := range []int32{20, 21, 60, 100} {
		lvl := dungeoncfg.GetXuanGuanLevel(level)
		if lvl == nil {
			t.Fatalf("第%d层配置为空", level)
		}
		enemies := buildXuanGuanEnemies(lvl)
		want := int(lvl.MonsterCount)
		if want < 2 {
			want = 2
		}
		if want > 5 {
			want = 5
		}
		if len(enemies) != want {
			t.Fatalf("第%d层敌人数量应为配置 %d，实得 %d", level, want, len(enemies))
		}
		orders := xuanGuanOrders(len(enemies))
		for i, e := range enemies {
			if e.Order != orders[i] {
				t.Fatalf("第%d层第%d只站位应为 %d，实得 %d", level, i, orders[i], e.Order)
			}
		}
	}
	// 首领层：最后一只名字带“首领·”前缀。
	lvl := dungeoncfg.GetXuanGuanLevel(20)
	enemies := buildXuanGuanEnemies(lvl)
	last := enemies[len(enemies)-1]
	rules := LoadXuanGuanEnemyRules()
	if last.Name != "首领·"+rules.Boss.Name {
		t.Fatalf("第20层首领名应为 %q，实得 %q", "首领·"+rules.Boss.Name, last.Name)
	}
}

// TestXuanGuanLineupVaries 相邻层配置不同时阵容必须不同；整体阵容有足够变化。
func TestXuanGuanLineupVaries(t *testing.T) {
	lineup := func(level int32) string {
		s := ""
		for _, e := range buildXuanGuanEnemies(dungeoncfg.GetXuanGuanLevel(level)) {
			s += fmt.Sprintf("%s|%d|%s|%s|%s|%d;", e.Name, e.Order, e.Faction, e.Race, e.Role, e.Shape)
		}
		return s
	}
	sameConfig := func(a, b *dungeoncfg.XuanGuanLevelConfig) bool {
		if a == nil || b == nil || a.MonsterCount != b.MonsterCount || len(a.Monsters) != len(b.Monsters) {
			return false
		}
		for i := range a.Monsters {
			if a.Monsters[i] != b.Monsters[i] {
				return false
			}
		}
		return true
	}
	seen := map[string]bool{}
	for level := int32(2); level <= 100; level++ {
		cur, prev := lineup(level), lineup(level-1)
		seen[cur] = true
		if !sameConfig(dungeoncfg.GetXuanGuanLevel(level), dungeoncfg.GetXuanGuanLevel(level-1)) && cur == prev {
			t.Fatalf("第%d层与第%d层配置不同但阵容完全相同: %s", level, level-1, cur)
		}
	}
	if len(seen) < 30 {
		t.Fatalf("1~100 层阵容变化过少：仅 %d 种", len(seen))
	}
}

// loadBattleSayServer 构造带 rpc.cfg 的服务器（389 需要 PackCall 配置）。
func loadBattleSayServer(t *testing.T) *Server {
	t.Helper()
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	return srv
}

// TestSendBattleSay389 战斗喊话复用 389，参数为 fighter_id / 文本 / 秒数。
func TestSendBattleSay389(t *testing.T) {
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)

	srv.Shajie().SendBattleSay(100002, 900001, "阵眼不破，万法难伤！", 3)
	frames := drainFrames(ch, 100*time.Millisecond)
	if len(frames) != 1 {
		t.Fatalf("应收到 1 条喊话，实得 %d", len(frames))
	}
	p := frames[0]
	if payloadPID(p) != 389 {
		t.Fatalf("应为 389 rpc_client_npc_say，实得 %d", payloadPID(p))
	}
	if len(p) < 12 {
		t.Fatalf("389 帧过短: %d", len(p))
	}
	if npc := int32(binary.LittleEndian.Uint32(p[4:8])); npc != 900001 {
		t.Fatalf("389 npc_id 应为 fighter_id 900001，实得 %d", npc)
	}
	if !bytes.Contains(p, []byte("阵眼不破")) {
		t.Fatalf("389 帧未包含喊话文本: %x", p)
	}
	if sec := int32(binary.LittleEndian.Uint32(p[len(p)-4:])); sec != 3 {
		t.Fatalf("389 秒数应为 3，实得 %d", sec)
	}
}

// TestSendBattleSayAll 广播给全部参战者。
func TestSendBattleSayAll(t *testing.T) {
	srv := loadBattleSayServer(t)
	sess, ch := captureSession(t, srv)
	srv.registerSession(100002, sess)
	fs := &BattleState{Sessions: map[uint32]*session{100002: sess}}
	srv.Shajie().SendBattleSayAll(fs, 900001, "同伴倒下，我会更强！", 2)
	frames := drainFrames(ch, 100*time.Millisecond)
	if len(frames) != 1 || payloadPID(frames[0]) != 389 {
		t.Fatalf("广播应收到 1 条 389，实得 %d 条", len(frames))
	}
}

// TestEnemyLowestHPPeer 友方目标选血量百分比最低者。
func TestEnemyLowestHPPeer(t *testing.T) {
	fs := &BattleState{Enemies: []*FightEnemy{
		{ID: 900001, HP: 500, MaxHP: 1000},
		{ID: 900002, HP: 100, MaxHP: 1000},
		{ID: 900003, HP: 0, MaxHP: 1000},
		{ID: 900004, HP: 300, MaxHP: 1000},
	}}
	if got := fs.enemyLowestHPPeer(fs.Enemies[0]); got != 900002 {
		t.Fatalf("应选血量百分比最低的 900002，实得 %d", got)
	}
}

// TestTauntOverridePlayerAttack 玩家被嘲讽后普攻强制改打嘲讽者。
func TestTauntOverridePlayerAttack(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	ctx.SetTaunt(900002, 100001) // 900002 嘲讽玩家 100001
	plans, err := attackHandler{}.Resolve(ctx, FightCmd{
		OpID: 100001, Action: "attack", Force: 2, Order: 13,
	})
	if err != nil {
		t.Fatalf("Resolve 失败: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("应产出 1 个 CastPlan，实得 %d", len(plans))
	}
	if plans[0].Force != 2 || plans[0].Order != 8 {
		t.Fatalf("嘲讽后应改打 900002（force=2,order=8），实得 force=%d order=%d",
			plans[0].Force, plans[0].Order)
	}
	for _, r := range plans[0].Groups[0].Rows {
		if r.Kind == "hp" && r.Value < 0 && r.Target != 900002 {
			t.Fatalf("伤害应落在嘲讽者 900002，实得 %d", r.Target)
		}
	}
}

// TestTauntOverrideSkillSide 友方技能不因嘲讽改向；嘲讽者死亡后普攻恢复原目标。
func TestTauntOverrideSkillSide(t *testing.T) {
	ctx := newAttackCtx(testIAttack)
	ctx.SetTaunt(900002, 100001)
	cmd := FightCmd{OpID: 100001, Action: "skill", Force: 2, Order: 13, SkillID: "1320702"}
	heal := &skillpkg.SkillData{Target: map[string]any{"side": "ally", "selector": "single"}}
	if got := tauntOverride(ctx, cmd, heal); got.Force != 2 || got.Order != 13 {
		t.Fatalf("友方技能不应改向，实得 force=%d order=%d", got.Force, got.Order)
	}
	// 全体技能不改向。
	all := &skillpkg.SkillData{Target: map[string]any{"side": "enemy", "selector": "all"}}
	if got := tauntOverride(ctx, cmd, all); got.Force != 2 || got.Order != 13 {
		t.Fatalf("全体技能不应改向，实得 force=%d order=%d", got.Force, got.Order)
	}
	// 嘲讽者死亡后忽略改向。
	src := ctx.src.(*stubUnitSource)
	src.hps[900002] = [2]int32{0, 500}
	dmg := &skillpkg.SkillData{Target: map[string]any{"side": "enemy", "selector": "single"}}
	if got := tauntOverride(ctx, cmd, dmg); got.Force != 2 || got.Order != 13 {
		t.Fatalf("嘲讽者死亡后不应改向，实得 force=%d order=%d", got.Force, got.Order)
	}
}
