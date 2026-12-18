package fs2server

// shajie_bonfire_internal_test.go —— 战斗内火堆（冰冻岐山营前火堆）回归。
//
// 口径（设计 §7.2，2026-12-14）：
//   - 泼水兵的冰封术把玩家封成「不能动也不能被选中」；
//   - 玩家对火堆造成伤害即解封：清全队 cannot_act + 按火堆气血比例回血；
//   - 同一回合只解一次、只回一次血；
//   - 火堆本身是不可击杀的物件，靠 surrender 在友军清空后逃跑，战斗才收得掉。

import (
	fightpkg "fs2server/internal/fight"
	"testing"
)

// newBonfireBattle 造一场「火堆 + 泼水兵」的单人战斗，返回战斗状态与关键 fighter_id。
func newBonfireBattle(t *testing.T) (*Server, *BattleState, *session, int32, int32) {
	t.Helper()
	srv := newFinalServer()
	sess, _, st := newFinalSession(t, srv, 700501)
	fire := &FightEnemy{
		ID: 900001, Name: "火堆", HP: 999999, MaxHP: 999999,
		Order: 20, SupportOnly: true, Surrender: true,
		Object: true, PurgeOnHit: true, PurgeBubble: "火堆噼啪一声，冰壳化了",
	}
	splasher := &FightEnemy{ID: 900002, Name: "泼水兵", HP: 5000, MaxHP: 5000, Order: 21}
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, []*FightEnemy{fire, splasher}, FightOpts{})
	if fs == nil {
		t.Fatal("开战失败")
	}
	t.Cleanup(func() { fs.killTurnTimer() })
	if len(fs.Participants) == 0 {
		t.Fatal("没有参战者")
	}
	return srv, fs, sess, fire.ID, fs.Participants[0]
}

// TestBonfirePurgesSealOnHit：冰封 → 打火堆 → 解封 + 回血。
func TestBonfirePurgesSealOnHit(t *testing.T) {
	srv, fs, sess, fireID, heroFID := newBonfireBattle(t)

	// 泼水兵的冰封术结果：状态（traits 含 cannot_act/untargetable）+ 控制标记。
	fs.Ctx.AddState(heroFID, &activeState{
		Key: "冰封", Turns: 2, Negative: true,
		Traits: []string{"cannot_act", "untargetable"},
	})
	fs.Ctx.SetFlag(heroFID, FlagNoAct)
	fs.Ctx.SetFlag(heroFID, FlagUntargetable)
	if !fs.Ctx.HasFlag(heroFID, FlagNoAct) {
		t.Fatal("冰封状态没置上不可操作标记")
	}
	// 打掉一半血，回血才看得见。
	fp := fs.playerOfFID(heroFID)
	if fp == nil {
		t.Fatal("找不到玩家状态层")
	}
	_, maxHP, ok := fs.Ctx.HPInfoOf(heroFID)
	if !ok || maxHP <= 0 {
		t.Fatalf("读取气血上限失败 ok=%v maxHP=%d", ok, maxHP)
	}
	fp.HP = maxHP / 2
	hpBefore := fp.HP

	// 玩家一刀砍在火堆上：伤害咽喉记账（不需要走完整指令链路）。
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{}}
	eng.emitDamage(fireID, 100, true)
	if !fs.Ctx.ObjectHit {
		t.Fatal("打火堆没有记账（ObjectHit 仍为 false）")
	}

	if !fs.shouldBonfirePurge() {
		t.Fatal("本回合打了火堆，却判定不该解封")
	}
	// 回血是走组流落库的（castPlan → applyPlan），必须给真实资源表，否则
	// 白名单校验拒包、血量不落——那不是「没回血」，是测试环境缺表。
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗资源表: %v", err)
	}
	srv.Fight().applyBonfirePurge(sess, fs, tables)

	if fs.Ctx.HasFlag(heroFID, FlagNoAct) {
		t.Error("解封后仍带 noact：玩家这回合还是出不了手")
	}
	if fs.Ctx.HasFlag(heroFID, FlagUntargetable) {
		t.Error("解封后仍不可选中")
	}
	for _, s := range fs.Ctx.StatesOf(heroFID) {
		if s.Key == "冰封" {
			t.Error("冰封状态没被清掉")
		}
	}
	if fp.HP <= hpBefore {
		t.Fatalf("解封没有回血：%d -> %d", hpBefore, fp.HP)
	}
	// 回血量 = 火堆 MaxHP × 6%（60000），超过缺口就回满。
	wantHP := int(hpBefore) + 59999
	if wantHP > int(maxHP) {
		wantHP = int(maxHP)
	}
	if int(fp.HP) != wantHP {
		t.Errorf("解封后气血=%d want %d（回 6%% 且不溢出上限 %d）", fp.HP, wantHP, maxHP)
	}
	if fs.BonfireTurn != fs.Turn.Load() {
		t.Errorf("BonfireTurn=%d 未记当回合 %d", fs.BonfireTurn, fs.Turn.Load())
	}
}

// TestBonfireOncePerTurn：同一回合的第二刀不再回血；下一回合可以再解。
func TestBonfireOncePerTurn(t *testing.T) {
	_, fs, _, fireID, heroFID := newBonfireBattle(t)
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{}}

	eng.emitDamage(fireID, 100, true)
	if !fs.shouldBonfirePurge() {
		t.Fatal("第一刀应触发解封")
	}
	// 同回合第二刀：ObjectHit 会被消费掉，但即使再置位，BonfireTurn 也拦住。
	eng.emitDamage(fireID, 100, true)
	if fs.shouldBonfirePurge() {
		t.Fatal("同一回合第二刀又解封了一次（回血会叠加）")
	}
	// 下一回合：允许再解。
	fs.Turn.Add(1)
	eng.emitDamage(fireID, 100, true)
	if !fs.shouldBonfirePurge() {
		t.Fatal("下一回合应当允许再次解封")
	}
	// 没打到火堆的回合不解封。
	fs.Turn.Add(1)
	if fs.shouldBonfirePurge() {
		t.Fatal("本回合没打火堆却解封了")
	}
	_ = heroFID
}

// TestBonfireOnlyObjectNotesHit：普通敌人被命中不置 ObjectHit（零值路径不变）。
func TestBonfireOnlyObjectNotesHit(t *testing.T) {
	_, fs, _, _, _ := newBonfireBattle(t)
	eng := &engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{}}
	eng.emitDamage(900002, 100, true) // 泼水兵不是 object
	if fs.Ctx.ObjectHit {
		t.Fatal("打普通小怪也记成了「打了火堆」")
	}
	if fs.shouldBonfirePurge() {
		t.Fatal("没打火堆却触发解封")
	}
}
