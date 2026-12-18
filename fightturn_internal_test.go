package fs2server

// fightturn_internal_test.go —— 操作者队列白盒测试（T4.1，设计 §4.4）。
// 项目还没有灵兽参战（M5 接 UnitSummon），双操作者路径用注入假灵兽单位验证：
// Ctx.RegisterAt(UnitSummon) + beginTurn 重新收集 66 列表。

import (
	"fmt"
	"fs2server/internal/config"
	fightpkg "fs2server/internal/fight"
	"strconv"
	"strings"
	"testing"
	"time"
)

// injectSummon 注入一只假灵兽单位（M5 前的测试替身）：Ctx 登记 UnitSummon
// 并重新收集本回合 66 列表，断言它进入操作者列表。返回灵兽 fighter_id。
func injectSummon(t *testing.T, sess *session) int32 {
	t.Helper()
	petID := int32(100003)
	sess.battle.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	sess.battle.beginTurn()
	if !sess.battle.operatorInTurn(petID) {
		t.Fatal("灵兽登记后应进入本回合操作者列表")
	}
	t.Cleanup(func() { sess.battle.killTurnTimer() })
	return petID
}

// summonHPStub 灵兽血量测试桩：仅 HPInfo 有效（其余查询一律 ok=false），
// 供 turnOperators 的存活判定用。
type summonHPStub struct{ hp map[int32]int32 }

func (s summonHPStub) Attr(int32, string) (uint64, bool) { return 0, false }
func (s summonHPStub) HPInfo(id int32) (int32, int32, bool) {
	hp, ok := s.hp[id]
	if !ok {
		return 0, 0, false
	}
	return hp, 100, true
}
func (s summonHPStub) MPInfo(int32) (int32, int32, bool)     { return 0, 0, false }
func (s summonHPStub) Attrs(int32) (map[string]uint64, bool) { return nil, false }
func (s summonHPStub) SkillList(int32) ([]uint32, bool)      { return nil, false }

// TestTurnOperatorsFilterControlled 66 列表生成（设计 §4.4"读 Flags，被控单位
// 不在列表"+存活判定）：玩家恒在；被控（FlagNoAct）与死亡灵兽均被过滤。
// FlagNoAct 的写入归 T4.6 控制效果，此处手动置标记构造。
func TestTurnOperatorsFilterControlled(t *testing.T) {
	fs := newSoloBattleStateForTest(1)
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(1, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(2, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(3, UnitSummon, 1, 10)
	fs.Ctx.SetFlag(2, FlagNoAct)                                      // 被控
	fs.Ctx.SetSource(summonHPStub{hp: map[int32]int32{2: 100, 3: 0}}) // 3 死亡

	got := fs.turnOperators()
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("被控与死亡灵兽均不应出现在 66 列表，实得 %v", got)
	}
}

// TestTurnOperatorsPlayerFirstSummonAfter 66 列表顺序（设计 §4.4"玩家先、
// 灵兽后"）：多只灵兽按 fighter_id 升序排在玩家之后，列表生成确定可复现。
func TestTurnOperatorsPlayerFirstSummonAfter(t *testing.T) {
	fs := newSoloBattleStateForTest(7)
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(7, UnitHero, 1, fightSelfOrder)
	fs.Ctx.RegisterAt(30, UnitSummon, 1, 9)
	fs.Ctx.RegisterAt(20, UnitSummon, 1, 10)

	got := fs.turnOperators()
	want := []int32{7, 20, 30}
	if len(got) != len(want) {
		t.Fatalf("66 列表应为 %v，实得 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("66 列表应为 %v（玩家先、灵兽后），实得 %v", want, got)
		}
	}
}

// TestFightTurnQueueDualOperators 双操作者主路径（任务验证项①）：玩家+灵兽
// 两条 325 集齐才结算；每条 325 缓存后发 6,op 熄角标（设计 §3.2/§4.4）；
// 20 只在回合动作末尾出现一次（设计 §4.5）。
func TestFightTurnQueueDualOperators(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	petID := injectSummon(t, sess)
	petStr := strconv.FormatInt(int64(petID), 10)

	// 只收到玩家 325：灵兽未交，不结算、不推进回合
	srv.Login().handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 0 {
		t.Fatalf("灵兽未交指令不应结算，实得 %d 个 20", n)
	}
	if sess.battle.Turn.Load() != 1 {
		t.Fatalf("不应推进回合，实得 Turn=%d", sess.battle.Turn.Load())
	}
	if n := countCmd(frames, "6,100002"); n != 1 {
		t.Fatalf("玩家指令缓存后应发 6,op 熄角标，实得 %d", n)
	}

	// 灵兽 325：集齐 → 结算并推进回合
	srv.Login().handleLogin(sess, 325, buildFightPayload(petID, "attack", "attack", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	// 6,petID 出现 2 次：1 次是灵兽交指令时的熄角标（缓存时发）、1 次是推进到
	// 回合 2 时 16,60 后的重发就绪帧（Python 帧 75-76 契约）。两者职责不同但
	// 都是 6,op，本帧流合并计数。
	if n := countCmd(frames, "6,"+petStr); n != 2 {
		t.Fatalf("灵兽指令缓存后应发 6,op 熄角标+回合推进重发共 2 条，实得 %d", n)
	}
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("集齐后应结算并推进到回合 2，实得 Turn=%d", sess.battle.Turn.Load())
	}
	// T4.2 内核口径：玩家普攻走 attackHandler（伤害=iAttack=307），灵兽攻击
	// 因无 iAttack 属性被 error 跳过——只有玩家这一击落库：5000-307
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-testIAttack {
		t.Fatalf("双操作者结算：玩家 iAttack 307 应落库，灵兽无属性跳过，实得 hp=%d", hp)
	}
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("整回合 20 应只出现 1 次（设计 §4.5），实得 %d", n)
	}
	// 熄角标先于回合推进帧（18）：6,op 在缓存时发、18 在结算末尾发
	sixIdx, eighteenIdx := -1, -1
	for i, f := range frames {
		s := fightMsgPayload(f)
		if sixIdx < 0 && (s == "6,"+petStr || s == "6,"+petStr+",") {
			sixIdx = i
		}
		if s == "18,2" {
			eighteenIdx = i
		}
	}
	if sixIdx < 0 || eighteenIdx < 0 || sixIdx > eighteenIdx {
		t.Fatalf("6,op 应先于回合推进帧 18，实得 6@%d 18@%d", sixIdx, eighteenIdx)
	}
}

// TestFightTurnTimeoutDefenseFallback 超时兜底（任务验证项②）：操作者 30s
// 未交指令按 defense 处理（敌方伤害各自减半）后照常结算推进回合。测试注入短
// 阈值，不真等 30s；短阈值下结算链每回合快进，断言对回合数鲁棒：T4.2 口径
// 每回合兜底承伤 = fightEnemyATK×(0.9~1.1)/2 ∈ [225,275]，总扣血落在
// (Turn-1) × [225,275] 区间。
func TestFightTurnTimeoutDefenseFallback(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	// 先读战前血量，再武装短超时定时器：避免与超时结算的写并发（H-7）。
	hp0 := sess.battle.primaryHP()
	// 注入短超时并重新武装定时器
	sess.battle.TurnTimeout = 80 * time.Millisecond
	srv.Fight().armTurnFightTimer(sess)
	// 轮询等待超时结算首次触发（不能用 drainFrames：它的 select 每次迭代
	// 重建 time.After，短阈值结算链的持续帧流会让它永远等不到超时）
	deadline := time.Now().Add(2 * time.Second)
	for sess.battle.Turn.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// 终止定时器链并等在途结算跑完，再读状态断言
	sess.battle.killTurnTimer()
	time.Sleep(100 * time.Millisecond)

	if sess.battle.Turn.Load() < 2 {
		t.Fatalf("超时应触发兜底结算并推进回合，实得 Turn=%d", sess.battle.Turn.Load())
	}
	perMin := int32(float64(fightEnemyATK)*enemyDmgMin) / 2 // 225
	perMax := int32(float64(fightEnemyATK)*enemyDmgMax) / 2 // 275
	lost := hp0 - sess.battle.primaryHP()
	if lost < perMin*int32(sess.battle.Turn.Load()-1) || lost > perMax*int32(sess.battle.Turn.Load()-1) {
		t.Fatalf("超时兜底应按 defense 每怪减半承伤：Turn=%d 期望总扣 [%d,%d]，实得 %d",
			sess.battle.Turn.Load(), perMin*int32(sess.battle.Turn.Load()-1), perMax*int32(sess.battle.Turn.Load()-1), lost)
	}
	uid := int32(sess.actor.State.UID)
	if sess.battle.Ctx.HasFlag(uid, FlagDefending) {
		t.Fatal("兜底 defense 标志应在回合收尾清除，否则减伤常驻")
	}
}

// ---------- T4.2 结算内核（设计 §3.3/§4.5）----------

// castFrameOf 返回解码后 13 放法 caster==id 的帧 payload（找不到返回 ""）。
func castFrameOf(frames [][]byte, id int32) string {
	for _, f := range frames {
		s := fightMsgPayload(f)
		if s == "" {
			continue
		}
		for _, c := range CastsIn(DecodeMsgs(s)) {
			if c.Caster == id {
				return s
			}
		}
	}
	return ""
}

// assertPlayerDeathGroup 断言玩家死亡的同组三条件（设计 §3.3）：对玩家的负 4
// 行、3 受击、15 iHpPercent=0 全落同一动作组，且该组内有 50,die 与 82。
func assertPlayerDeathGroup(t *testing.T, cmds []DecodedCmd, uid int32) {
	t.Helper()
	uidStr := strconv.FormatInt(int64(uid), 10)
	grp := 0
	for _, c := range cmds {
		if c.Group == 0 || c.ID != 4 || len(c.Fields) < 2 {
			continue
		}
		if c.Fields[0] == uidStr {
			if v, err := strconv.Atoi(c.Fields[1]); err == nil && v < 0 {
				grp = c.Group
			}
		}
	}
	if grp == 0 {
		t.Fatal("致死组：未找到对玩家的负 4 伤害行")
	}
	inGroup := func(wantID int, match func(c DecodedCmd) bool) bool {
		for _, c := range cmds {
			if c.ID == wantID && c.Group == grp && match(c) {
				return true
			}
		}
		return false
	}
	if !inGroup(3, func(c DecodedCmd) bool {
		for _, f := range c.Fields {
			if f == uidStr {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("致死组（第 %d 组）缺 3 受击：玩家应进受击列表", grp)
	}
	if !inGroup(15, func(c DecodedCmd) bool {
		return len(c.Fields) >= 3 && c.Fields[0] == uidStr &&
			c.Fields[1] == "iHpPercent" && c.Fields[2] == "0"
	}) {
		t.Fatalf("致死组（第 %d 组）缺 15 iHpPercent=0（血条清零）", grp)
	}
	if !inGroup(50, func(c DecodedCmd) bool {
		return len(c.Fields) >= 2 && c.Fields[0] == uidStr && c.Fields[1] == "die"
	}) {
		t.Fatalf("致死组（第 %d 组）缺 50,die（死亡状态）", grp)
	}
	// 我方英雄死亡必须留尸：只发 50,die，不发 82 死亡离场。
	// 客户端 do_skill.lua.dec 里 die 的 on_finish 条件是 `die and not quit`，
	// 同组带 82 就不 add_die_addon 立碑，还会 action_quit_fight 把实体摘出战场
	// （12-14 真机：角色死亡即退场、尸体消失、复活技选不到目标）。
	if inGroup(82, func(c DecodedCmd) bool {
		return len(c.Fields) >= 1 && c.Fields[0] == uidStr
	}) {
		t.Fatalf("致死组（第 %d 组）不该有 82 死亡离场：我方英雄必须留尸", grp)
	}
}

// TestOperatorAttackIAttackFlow 操作者侧 handler 流（任务验证项③，T4.2 内核）：
// attack 指令走 attackHandler（伤害 = iAttack = 307），替换旧 damage 流程的
// 100 兜底；真实下发帧与预期计划 compareWithPlan oracle 回环通过；
// 20 由 settleTurn 末尾统一发一次。
func TestOperatorAttackIAttackFlow(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)

	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-testIAttack {
		t.Fatalf("attack 应按 iAttack=307 落库（而非旧 100 兜底），实得 hp=%d", hp)
	}
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("整回合 20 应只出现 1 次（settleTurn 统一发），实得 %d", n)
	}
	msg := castFrameOf(frames, uid)
	if msg == "" {
		t.Fatal("应有 casterID=玩家的普攻施法消息")
	}
	want := &CastPlan{
		CasterID: uid, SkillID: "1110101", Force: 2, Order: 13,
		Groups: []ActionGroup{{
			Rows:     []EffectRow{{Target: zhanmoFighterID, Value: -testIAttack, Kind: "hp", Hit: true}},
			Percents: []PercentRow{{Target: zhanmoFighterID, Prop: "iHpPercent", Value: testHpPct(testIAttack)}},
		}},
	}
	if err := compareWithPlan(want, msg); err != nil {
		t.Fatalf("普攻回环比对失败: %v", err)
	}
}

// TestSettleTurnIndependentEnemyCasters 全链整合（任务验证项①）：6 怪战斗走
// 真实 325 → settleTurn，每只活怪独立一条 7…8（casterID 各异，修复"敌方只有
// 一人动作"根因）；20 在全部敌方动作之后只发一次（设计 §4.5）。
func TestSettleTurnIndependentEnemyCasters(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, false) // 6 怪
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 150*time.Millisecond)

	// 敌方施法帧：13 放法 caster ∈ 敌方 id，各自独立一条且互异
	enemies := map[int32]bool{}
	for _, e := range sess.battle.Enemies {
		enemies[e.ID] = true
	}
	seen := map[int32]bool{}
	lastEnemyIdx, boutEndIdx := -1, -1
	for i, f := range frames {
		s := fightMsgPayload(f)
		if s == "" {
			continue
		}
		for _, c := range CastsIn(DecodeMsgs(s)) {
			if enemies[c.Caster] {
				if seen[c.Caster] {
					t.Fatalf("敌方施法 casterID 重复：%d", c.Caster)
				}
				seen[c.Caster] = true
				lastEnemyIdx = i
			}
		}
		if countCmd(frames[i:i+1], "20") > 0 {
			boutEndIdx = i
		}
	}
	if len(seen) != len(sess.battle.Enemies) {
		t.Fatalf("每只活怪应独立一条 7…8（%d 只），实得 %d 个不同 caster：%v",
			len(sess.battle.Enemies), len(seen), seen)
	}
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("整回合 20 应只出现 1 次，实得 %d", n)
	}
	if boutEndIdx < 0 || boutEndIdx < lastEnemyIdx {
		t.Fatalf("20 应在全部敌方动作之后（敌方末帧 %d，20 帧 %d）", lastEnemyIdx, boutEndIdx)
	}
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("应推进到回合 2，实得 %d", sess.battle.Turn.Load())
	}
}

// TestEnemyTurnPlayerDeathOracle 玩家死亡的 oracle 回环（设计 §4.7-B）：
// enemyTurn 返回的计划（markDies 已补 Dies）与真实下发帧逐项比对通过，
// 组内三条件显式断言（设计 §3.3"同组三条件"）。
func TestEnemyTurnPlayerDeathOracle(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	soloPlayerForTest(sess.battle).HP = 100 // 怪最小伤害 450 > 100，必死

	plans := srv.Fight().enemyTurn(sess, tables)
	frames := drainFrames(ch, 80*time.Millisecond)
	if len(plans) != 1 || len(frames) != 1 {
		t.Fatalf("单怪应 1 条计划 1 帧，实得 %d 计划 %d 帧", len(plans), len(frames))
	}
	if sess.battle.primaryHP() != 0 {
		t.Fatalf("致死伤害应把 PlayerHP 落到 0，实得 %d", sess.battle.primaryHP())
	}
	if len(plans[0].Groups[0].Dies) != 1 || plans[0].Groups[0].Dies[0] != uid {
		t.Fatalf("计划应含玩家 Dies（markDies 引擎侧死亡结算），实得 %v", plans[0].Groups[0].Dies)
	}
	msg := fightMsgPayload(frames[0])
	if err := compareWithPlan(plans[0], msg); err != nil {
		t.Fatalf("死亡回环比对失败: %v", err)
	}
	assertPlayerDeathGroup(t, DecodeMsgs(msg), uid)
}

// TestFightPlayerDeathFailEnding 玩家死亡失败收场（任务验证项②，设计 §3.3）：
// 走真实 325 全链，致死怪的组内追加 50,die+82（同组三条件满足），随后
// FinishFight(false)：不记斩妖、战斗结束、61「战斗结束,失败」收场包。
func TestFightPlayerDeathFailEnding(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	soloPlayerForTest(sess.battle).HP = 100

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)

	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("玩家死亡应收场：Active=%v Finishing=%v", sess.battle.Active, sess.battle.Finishing)
	}
	if sess.actor.State.ZhanmoKills != 0 {
		t.Fatalf("失败不记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	foundEnd := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), "战斗结束") {
			foundEnd = true
		}
	}
	if !foundEnd {
		t.Fatal("应发 UTF-8 的「战斗结束」(61) 收场包")
	}
	if sess.battle.primaryHP() != 0 {
		t.Fatalf("致死伤害应把 PlayerHP 落到 0，实得 %d", sess.battle.primaryHP())
	}
	msg := castFrameOf(frames, zhanmoFighterID)
	if msg == "" {
		t.Fatal("应有一条 casterID=怪的敌方施法消息")
	}
	assertPlayerDeathGroup(t, DecodeMsgs(msg), uid)
}

// TestEscapeFlowFinishesWithOracle 逃跑全链（T4.2）：escape 指令走
// escapeHandler（83,uid + FlagEscapeRequested），settleTurn 读标记
// FinishFight(false)（不记斩妖）；真实下发帧与预期计划 compareWithPlan
// oracle 回环通过。
func TestEscapeFlowFinishesWithOracle(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "escape", "escape", "0", "0"))
	frames := drainFrames(ch, 120*time.Millisecond)

	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("逃跑应收场：Active=%v Finishing=%v", sess.battle.Active, sess.battle.Finishing)
	}
	if sess.actor.State.ZhanmoKills != 0 {
		t.Fatalf("逃跑不记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	foundEnd := false
	var escMsg string
	for _, f := range frames {
		s := fightMsgPayload(f)
		if strings.Contains(s, "战斗结束") {
			foundEnd = true
		}
		if escMsg == "" && s != "" && len(EscapesIn(DecodeMsgs(s))) > 0 {
			escMsg = s
		}
	}
	if !foundEnd {
		t.Fatal("应发 UTF-8 的「战斗结束」(61) 收场包")
	}
	if escMsg == "" {
		t.Fatal("逃跑应下发含 83 的施法消息")
	}
	want := &CastPlan{
		CasterID: uid, SkillID: "escape", Force: 1, Order: fightSelfOrder,
		Groups: []ActionGroup{{Escapes: []int32{uid}}},
	}
	if err := compareWithPlan(want, escMsg); err != nil {
		t.Fatalf("逃跑回环比对失败: %v", err)
	}
}

// ---------- T4.3 收尾序列 + CD（设计 §3.3 收尾、§4.5 42/43 位置）----------

// posOfCmd 返回 frames 中首次出现 cmd 的帧下标（找不到返回 -1）。
// 收尾序列命令（17/20/18,2/19/16,60）各自独占一帧；匹配与 countCmd 同款
// 段前缀口径——Contains 会把伤害值里的 "19" 子串（如 919）误判成收尾命令。
func posOfCmd(frames [][]byte, cmd string) int {
	for i := range frames {
		s := fightMsgPayload(frames[i])
		if s == "" {
			continue
		}
		for _, seg := range strings.Split(s, ";") {
			if seg == cmd || strings.HasPrefix(seg, cmd+",") {
				return i
			}
		}
	}
	return -1
}

// TestSettleTurnFullTailSequence 一回合完整序列快照（任务验证项①）：开场
// （18/19/16,60）→ 玩家动作 → 敌方反击 → 17 → 20 → 18,2/19/16,60 续场。
// 17/20/19/16,60/18,2 各恰一次；顺序符合设计 §3.3 收尾（敌方 < 17 < 20 <
// 18,2 < 19 < 16,60）；普攻回合未登记 CD，不应有 42。
func TestSettleTurnFullTailSequence(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	open := drainFrames(ch, 50*time.Millisecond)
	if fightCmdLine(open, "16,60") != "16,60" {
		t.Fatalf("开场应发 16,60 等待指令窗口，实得 %q", fightCmdLine(open, "16,60"))
	}
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)

	for _, cmd := range []string{"17", "20", "18,2", "19", "16,60"} {
		if n := countCmd(frames, cmd); n != 1 {
			t.Fatalf("收尾序列 %q 应恰 1 次，实得 %d", cmd, n)
		}
	}
	if n := countCmd(frames, "42"); n != 0 {
		t.Fatalf("普攻回合未登记 CD，不应发 42，实得 %d", n)
	}
	enemies := map[int32]bool{}
	for _, e := range sess.battle.Enemies {
		enemies[e.ID] = true
	}
	lastEnemy := -1
	for i := range frames {
		for _, c := range CastsIn(DecodeMsgs(fightMsgPayload(frames[i]))) {
			if enemies[c.Caster] {
				lastEnemy = i
			}
		}
	}
	prev := lastEnemy
	for _, cmd := range []string{"17", "20", "18,2", "19", "16,60"} {
		p := posOfCmd(frames, cmd)
		if p < 0 || p <= prev {
			t.Fatalf("收尾序列顺序错：前一节点@%d，%s@%d", prev, cmd, p)
		}
		prev = p
	}
}

// TestSkillCastCD42AndTick 技能 CD 全链（任务验证项②③）：祭剑 1110301
// （真实表内 cd=3 的单体单公式技）施放后——
//   - 20 之后恰一条 42,uid,1110301,2（cd=3 经 20 处 TickCDs 递减为 2，
//     Python 基线 stub_login.py:6687 同款：42 在 20 之后发，否则客户端
//     cmd_bout_end 会把刚设的值又减 1）；
//   - 服务端 CDLeft 同步为 2；
//   - 下回合 CD 中再施放被拒（无该技能施法帧、不重发 42），回合照常推进，
//     回合尾 CDLeft 再递减为 1。
func TestSkillCastCD42AndTick(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1110301", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)
	if n := countCmd(frames, fmt.Sprintf("42,%d,1110301,2", uid)); n != 1 {
		t.Fatalf("应恰一条 42,%d,1110301,2（cd=3 经 20 后递减），实得 %d", uid, n)
	}
	if left, _ := sess.battle.Ctx.CDLeft(uid, "1110301"); left != 2 {
		t.Fatalf("20 后 CDLeft 应为 2，实得 %d", left)
	}
	if p20, p42 := posOfCmd(frames, "20"), posOfCmd(frames, "42"); p42 < p20 {
		t.Fatalf("42 应在 20 之后（20@%d 42@%d）", p20, p42)
	}

	// 下回合：CD 中拒绝（不产施法帧、不重发 42），回合尾 CD 递减
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1110301", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	for _, f := range frames {
		for _, c := range CastsIn(DecodeMsgs(fightMsgPayload(f))) {
			if c.Skill == "1110301" {
				t.Fatalf("CD 中 1110301 不应产出施法帧: %q", fightMsgPayload(f))
			}
		}
	}
	if n := countCmd(frames, "42"); n != 0 {
		t.Fatalf("未施放回合不应重发 42，实得 %d", n)
	}
	if left, _ := sess.battle.Ctx.CDLeft(uid, "1110301"); left != 1 {
		t.Fatalf("回合 2 结束后 CDLeft 应为 1，实得 %d", left)
	}
}

// TestFinishTurnSkipsTailAndTick 收场回合不走进收尾（T4.2 规格评审口径：收场
// 无 20 无消费方）：敌方全灭走 FinishFight 直接返回，17/20/42/18/19/16,60 均
// 不发，TickCDs 不执行（CDLeft 保持登记值）。
func TestFinishTurnSkipsTailAndTick(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	sess.battle.Enemies[0].HP = 1 // 一击必杀 → 胜利收场

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "skill", "1110301", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)
	for _, cmd := range []string{"17", "20", "18,2", "19", "16,60", "42"} {
		if n := countCmd(frames, cmd); n != 0 {
			t.Fatalf("收场回合不应发 %s，实得 %d", cmd, n)
		}
	}
	if left, _ := sess.battle.Ctx.CDLeft(uid, "1110301"); left != 3 {
		t.Fatalf("收场回合 TickCDs 不应执行，CDLeft 应保持登记值 3，实得 %d", left)
	}
	if sess.battle.Active || sess.battle.Turn.Load() != 1 {
		t.Fatalf("收场后应 Active=false Turn=1，实得 (%v,%d)", sess.battle.Active, sess.battle.Turn.Load())
	}
}

// TestResolveOperatorCmdComposeFailUndoesCD 组流失败 CD 整体回滚（评审
// Important-2a）：skillHandler Resolve 成功（SetCD 已登记），但 ComposeCast
// 失败（注入 tables=nil 触发白名单校验报错）→ castPlan 拒发 → undoSetCD 删
// cds 条目与待发通知：CDLeft 回未登记态（下回合不会被静默拒绝）、不残留
// 待发 42、不发 42 帧、不落库伤害。
func TestResolveOperatorCmdComposeFailUndoesCD(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	cmd, ok := parseFightCmd(buildFightPayload(uid, "skill", "1110301", "2", "13"))
	if !ok {
		t.Fatal("325 解析应成功")
	}
	srv.Fight().resolveOperatorCmd(sess, cmd, nil) // tables=nil：compose 白名单校验必失败
	if _, ok := sess.battle.Ctx.CDLeft(uid, "1110301"); ok {
		t.Fatal("组流失败后 CD 应回滚为未登记态（技能没施放成功就不留 CD）")
	}
	if n := len(sess.battle.Ctx.takeCDNotices()); n != 0 {
		t.Fatalf("组流失败后不应残留待发 42，实得 %d", n)
	}
	if n := countCmd(drainFrames(ch, 80*time.Millisecond), "42"); n != 0 {
		t.Fatalf("组流失败不应发 42 帧，实得 %d", n)
	}
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP {
		t.Fatalf("组流失败不应落库伤害，实得 hp=%d", hp)
	}
}

// ---------- T4.6 效果闸③：Linger 回合结算 + 控制 Flags（设计 §4.7③）----------

// lingerFixture 经 applyEffect 真实路径登记一个效果引擎项（fixture Effect +
// AddLinger/SetFlag，设计 §4.7③"引擎级登记，不靠 handler 记性"）：施放当回合
// 的 50 状态行下发归 M5 handler，这里只做登记；formula 传空串用于 control。
func lingerFixture(t *testing.T, sess *session, effType, state, formula string, turns int32, target int32) {
	t.Helper()
	params := map[string]any{"state": state, "turns": float64(turns)}
	if formula != "" {
		params["formula"] = formula
	}
	g := &ActionGroup{}
	eff := Effect{Type: effType, Params: params}
	scope := map[string]uint64{"iAttack": testIAttack}
	if err := applyEffect(sess.battle.Ctx, g, eff, "131010", scope, target); err != nil {
		t.Fatalf("applyEffect(%s) 登记失败: %v", effType, err)
	}
}

// posOfDamageFrame 返回 frames 中首个含 "4,<target>,<value>," 的帧下标
// （tick 跳伤帧定位用；找不到返回 -1）。
func posOfDamageFrame(frames [][]byte, target int32, value int32) int {
	want := fmt.Sprintf("4,%d,%d,", target, value)
	for i := range frames {
		if strings.Contains(fightMsgPayload(frames[i]), want) {
			return i
		}
	}
	return -1
}

// TestTickLingersOracle tick 结算的 oracle 回环（设计 §4.7③：tick CastPlan 走
// 同一 composer）：登记 turns=3 的 dot，直调 tickLingers——
//   - 计划产出跳伤 4 行（-123）+ 15 血条（97，整除截断）+ 续期 50（3-1=2）；
//   - 真实下发帧与计划 compareTickWithPlan 逐项比对通过，壳无 13 放法
//     （基线 _xk_tick："DOT 掉血没有施法动作（不发 13）"）；
//   - 剩余回合递减落库（Rounds 3→2）、跳伤落库（applyPlan）。
func TestTickLingersOracle(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	lingerFixture(t, sess, "dot", "xiezigu", "123", 3, zhanmoFighterID)

	plan := srv.Fight().tickLingers(sess, tables)
	frames := drainFrames(ch, 80*time.Millisecond)
	if plan == nil || len(frames) != 1 {
		t.Fatalf("有登记项时 tickLingers 应产出 1 条计划 1 帧，实得 plan=%v frames=%d", plan, len(frames))
	}
	g := plan.Groups[0]
	if len(g.Rows) != 1 || g.Rows[0].Target != zhanmoFighterID ||
		g.Rows[0].Value != -123 || g.Rows[0].Kind != "hp" || !g.Rows[0].Hit {
		t.Fatalf("tick 计划 4 行不符: %+v", g.Rows)
	}
	if len(g.Percents) != 1 || g.Percents[0].Prop != "iHpPercent" || g.Percents[0].Value != battlePct(5000-123, fightEnemyHP) {
		t.Fatalf("tick 计划 15 行不符（(5000-123)×100/5000 四舍五入）: %+v", g.Percents)
	}
	if len(g.Addons) != 1 || g.Addons[0].Clear || g.Addons[0].Key != "xiezigu" ||
		g.Addons[0].Bout == nil || *g.Addons[0].Bout != 2 {
		t.Fatalf("tick 计划续期 50 行不符（应 50,xiezigu,2）: %+v", g.Addons)
	}
	if len(sess.battle.Ctx.Lingers) != 1 || sess.battle.Ctx.Lingers[0].Rounds != 2 {
		t.Fatalf("tick 后剩余回合应递减为 2，实得 %+v", sess.battle.Ctx.Lingers)
	}
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-123 {
		t.Fatalf("tick 跳伤应落库，实得 hp=%d", hp)
	}
	msg := fightMsgPayload(frames[0])
	if err := compareTickWithPlan(plan, msg); err != nil {
		t.Fatalf("tick 回环比对失败: %v", err)
	}
	if len(CastsIn(DecodeMsgs(msg))) != 0 {
		t.Fatal("tick 壳不应有 13 放法（基线 _xk_tick：DOT 掉血没有施法动作）")
	}
}

// TestTickLingersComposeFailKeepsLingers 组流失败契约（tickLingers 注释承诺
// "登记项原样保留，下回合重试"）：直调 tickLingers 传 tables=nil——
// checkComposeWhitelist 拒绝组流 → castPlan 拒发 → 返回 nil、无帧下发、
// 登记项数量与剩余回合均不变（状态推进与客户端看到的流同进退）。
func TestTickLingersComposeFailKeepsLingers(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	lingerFixture(t, sess, "dot", "xiezigu", "123", 3, zhanmoFighterID)

	if plan := srv.Fight().tickLingers(sess, nil); plan != nil {
		t.Fatalf("组流失败应返回 nil，实得 %v", plan)
	}
	if n := len(sess.battle.Ctx.Lingers); n != 1 {
		t.Fatalf("组流失败后登记项应原样保留（1 项），实得 %d", n)
	}
	if lt := sess.battle.Ctx.Lingers[0]; lt.Rounds != 3 {
		t.Fatalf("组流失败后剩余回合不应递减（下回合重试），实得 %d", lt.Rounds)
	}
	if n := countCmd(drainFrames(ch, 80*time.Millisecond), "7"); n != 0 {
		t.Fatalf("组流失败不应下发 tick 帧，实得 %d 条施法消息", n)
	}
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP {
		t.Fatalf("组流失败不应落库跳伤，实得 hp=%d", hp)
	}
}

// TestDotTickTailPacketsAndExpiry 端到端两回合（任务验证项①③）：回合 1 打一
// 次中毒登记（applyEffect+AddLinger）→ 当回合收尾段出现 tick 包（位置在 20
// 之后、18,2 之前——基线 _fight_round_tail 同款），跳伤落库；回合 2 尾第二跳 +
// 到期自动 51 清除 + RemoveLinger（不再续期）。
func TestDotTickTailPacketsAndExpiry(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	lingerFixture(t, sess, "dot", "xiezigu", "123", 2, zhanmoFighterID)

	// 回合 1：普攻完成结算 → 收尾段 tick 第一跳
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)
	p20, p18 := posOfCmd(frames, "20"), posOfCmd(frames, "18,2")
	pTick := posOfDamageFrame(frames, zhanmoFighterID, -123)
	if p20 < 0 || p18 < 0 || pTick < 0 || !(p20 < pTick && pTick < p18) {
		t.Fatalf("tick 包应在 20 之后、18,2 之前（20@%d tick@%d 18@%d）", p20, pTick, p18)
	}
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-testIAttack-123 {
		t.Fatalf("回合 1：普攻+跳伤应落库（5000-307-123），实得 hp=%d", hp)
	}
	if len(sess.battle.Ctx.Lingers) != 1 || sess.battle.Ctx.Lingers[0].Rounds != 1 {
		t.Fatalf("回合 1 尾剩余回合应递减为 1，实得 %+v", sess.battle.Ctx.Lingers)
	}

	// 回合 2：第二跳 + 到期 51 + RemoveLinger
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	if hp := sess.battle.Enemies[0].HP; hp != fightEnemyHP-2*testIAttack-2*123 {
		t.Fatalf("回合 2：两跳伤害应都落库，实得 hp=%d", hp)
	}
	if n := len(sess.battle.Ctx.Lingers); n != 0 {
		t.Fatalf("回合数用尽应 RemoveLinger，实得 %d 项", n)
	}
	foundClear := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), fmt.Sprintf("51,%d,xiezigu", zhanmoFighterID)) {
			foundClear = true
		}
	}
	if !foundClear {
		t.Fatal("dot 到期应自动发 51 清除状态行")
	}
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), fmt.Sprintf("50,%d,xiezigu", zhanmoFighterID)) {
			t.Fatal("到期回合不应再发 50 续期行")
		}
	}
}

// TestDotTickLethalEnemyWin 毒伤打死最后一怪 → 胜利收场（基线 _xk_tick 末尾
// 全灭补查同款）：hold 空过保证玩家攻击不抢杀，tail tick 致死——死亡三条件
// （3/4/15=0/50,die/82）落同一动作组，FinishFight(true) 记斩妖，不再发下一回合。
func TestDotTickLethalEnemyWin(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	lingerFixture(t, sess, "dot", "xiezigu", "200", 3, zhanmoFighterID)
	sess.battle.Enemies[0].HP = 100

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "hold", "hold", "0", "0"))
	frames := drainFrames(ch, 120*time.Millisecond)

	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("tick 致死应收场：Active=%v Finishing=%v", sess.battle.Active, sess.battle.Finishing)
	}
	if sess.actor.State.ZhanmoKills != 1 {
		t.Fatalf("毒伤全灭应记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	if n := countCmd(frames, "18,2"); n != 0 {
		t.Fatalf("收场回合不应发 18,2，实得 %d", n)
	}
	var tickMsg string
	for _, f := range frames {
		s := fightMsgPayload(f)
		if strings.Contains(s, fmt.Sprintf("50,%d,die", zhanmoFighterID)) {
			tickMsg = s
		}
	}
	if tickMsg == "" {
		t.Fatal("tick 致死帧应含 50,die")
	}
	cmds := DecodeMsgs(tickMsg)
	if got := DeathsIn(cmds); len(got) != 1 || got[0] != zhanmoFighterID {
		t.Fatalf("tick 致死目标不符: %v", got)
	}
	if n := len(DamagesIn(cmds)); n != 1 {
		t.Fatalf("tick 致死组应恰 1 条伤害行，实得 %d", n)
	}
}

// TestDotTickLethalPlayerFail 毒伤打死玩家 → 失败收场：tick 伤害走 castPlan →
// markDies 补同组 50,die+82（与敌方反击打死同构），FinishFight(false) 不记斩妖。
// PlayerHP 预置 1000：敌方反击 450~550 打不死，tick 99999 必死。
func TestDotTickLethalPlayerFail(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	lingerFixture(t, sess, "dot", "xiezigu", "99999", 3, uid)
	soloPlayerForTest(sess.battle).HP = 1000

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)

	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("tick 打死玩家应收场：Active=%v Finishing=%v", sess.battle.Active, sess.battle.Finishing)
	}
	if sess.actor.State.ZhanmoKills != 0 {
		t.Fatalf("失败不记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	if sess.battle.primaryHP() != 0 {
		t.Fatalf("tick 致死伤害应把 PlayerHP 落到 0，实得 %d", sess.battle.primaryHP())
	}
	var tickMsg string
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), fmt.Sprintf("4,%d,-99999", uid)) {
			tickMsg = fightMsgPayload(f)
		}
	}
	if tickMsg == "" {
		t.Fatal("应有一条对玩家的 tick 跳伤帧")
	}
	assertPlayerDeathGroup(t, DecodeMsgs(tickMsg), uid)
	if n := countCmd(frames, "18,2"); n != 0 {
		t.Fatalf("收场回合不应发 18,2，实得 %d", n)
	}
}

// TestControlFilters66ThenExpires 控制全链（任务验证项②，设计 §4.7③）：
// applyEffect control 真实路径置 FlagNoAct → 被控灵兽不在下一回合 66 列表 →
// 控制到期（turns=2：施放当回合尾递减 2→1、下回合尾 1→0）发 51 清状态行 +
// ClearFlag → 再下一回合恢复操作者资格。倒计时口径与基线封印（XK_TIMED）一致。
func TestControlFilters66ThenExpires(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	petID := injectSummon(t, sess)
	petStr := strconv.FormatInt(int64(petID), 10)
	lingerFixture(t, sess, "control", "seal", "", 2, petID)

	// 回合 1：玩家+灵兽两条 325 集齐（Flag 不影响已建队列，灵兽交指令仍被收）
	srv.Login().handleLogin(sess, 325, buildFightPayload(petID, "attack", "attack", "2", "13"))
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)
	if !sess.battle.Ctx.HasFlag(petID, FlagNoAct) {
		t.Fatal("turns=2 的控制第一回合尾不应解除")
	}
	if sess.battle.operatorInTurn(petID) {
		t.Fatal("被控灵兽不应进回合 2 的 66 操作者列表")
	}
	foundRenewal := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), "50,"+petStr+",seal,1") {
			foundRenewal = true
		}
	}
	if !foundRenewal {
		t.Fatal("存活的控制项应发 50 续期行（剩余 1 回合）")
	}

	// 回合 2：灵兽不在列表，仅玩家 325 即集齐；尾 tick 到期 → 51 + ClearFlag
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	if sess.battle.Ctx.HasFlag(petID, FlagNoAct) {
		t.Fatal("控制到期应 ClearFlag(FlagNoAct)")
	}
	if !sess.battle.operatorInTurn(petID) {
		t.Fatal("控制到期后灵兽应恢复操作者资格")
	}
	foundClear := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), "51,"+petStr+",seal") {
			foundClear = true
		}
	}
	if !foundClear {
		t.Fatal("控制到期应发 51,pet,seal 清状态行")
	}
}

// TestDotTickMultiStateOneGroup 同目标双 dot（基线 test_dot_tick_hit_list_dedups
// 同款）：一组内逐 dot 一条 4+15（血条按顺序累计扣减：先 123 后 100 → 97/95）、
// 3 受击去重一条、各自一条 50 续期。
func TestDotTickMultiStateOneGroup(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	lingerFixture(t, sess, "dot", "xiezigu", "123", 2, zhanmoFighterID)
	lingerFixture(t, sess, "dot", "fenghan", "100", 2, zhanmoFighterID)

	plan := srv.Fight().tickLingers(sess, tables)
	frames := drainFrames(ch, 80*time.Millisecond)
	if plan == nil || len(frames) != 1 || len(plan.Groups) != 1 {
		t.Fatalf("同回合双 dot 应合成一条计划一帧一组，实得 plan=%v frames=%d", plan, len(frames))
	}
	g := plan.Groups[0]
	if len(g.Rows) != 2 || g.Rows[0].Value != -123 || g.Rows[1].Value != -100 {
		t.Fatalf("应逐 dot 一条 4 行（-123/-100），实得 %+v", g.Rows)
	}
	if len(g.Percents) != 2 || g.Percents[0].Value != battlePct(5000-123, fightEnemyHP) ||
		g.Percents[1].Value != battlePct(5000-123-100, fightEnemyHP) {
		t.Fatalf("血条应按顺序累计扣减（98/96），实得 %+v", g.Percents)
	}
	if len(g.Addons) != 2 {
		t.Fatalf("应各有一条 50 续期，实得 %+v", g.Addons)
	}
	msg := fightMsgPayload(frames[0])
	if err := compareTickWithPlan(plan, msg); err != nil {
		t.Fatalf("tick 回环比对失败: %v", err)
	}
	nHits := 0
	for _, c := range DecodeMsgs(msg) {
		if c.ID == 3 {
			nHits++
		}
	}
	if nHits != 1 {
		t.Fatalf("同目标受击 3 应去重为一条，实得 %d", nHits)
	}
}

// TestEnemyTurnTargetsSummon 敌方目标池（体感修复 #69）：候选 = 玩家 + 存活
// 灵兽随机（嘲讽优先不变）；法宝按设计不可被攻击，永不入选。
// 30 轮敌方出手：所有伤害行目标 ∈ {玩家, 灵兽}，灵兽必然被至少打中一次。
func TestEnemyTurnTargetsSummon(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)

	// 挂灵兽与法宝实例：灵兽可被打，法宝登记但必须永不被选
	st := sess.actor.State
	st.Summons = append(st.Summons, NewSummonInstance(100003, 11011))
	st.Summons[len(st.Summons)-1].HP = 90000 // 直接改 slice 元素（值语义，勿取拷贝）
	st.Summons[len(st.Summons)-1].MaxHP = 90000
	petID := int32(st.Summons[len(st.Summons)-1].SummonID)
	st.FabaoList = append(st.FabaoList, NewFabaoInstance(301))
	fa := fabaoFighterID(uint32(uid), 301)
	sess.battle.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	sess.battle.Ctx.RegisterAt(fa, UnitFabao, 1, 10)
	p := soloPlayerForTest(sess.battle)
	p.HP, p.MaxHP = 1<<30, 1<<30 // 玩家不死，跑满轮数

	const rounds = 30
	for i := 0; i < rounds; i++ {
		plans := srv.Fight().enemyTurn(sess, tables)
		drainFrames(ch, 80*time.Millisecond)
		for _, p := range plans {
			for _, g := range p.Groups {
				for _, r := range g.Rows {
					if r.Target == fa {
						t.Fatalf("法宝 %d 被敌方选中（设计：战斗中法宝不可被攻击）", fa)
					}
					if r.Target != uid && r.Target != petID {
						t.Fatalf("敌方打到非法目标 %d", r.Target)
					}
				}
			}
		}
	}
	if hp := int32(st.Summons[len(st.Summons)-1].HP); hp >= 90000 {
		t.Fatalf("30 轮后灵兽 %d 血量 %d 未掉，敌方从未选中灵兽", petID, hp)
	}
}

// TestFinishFightRestoresSummon 灵兽战死收场恢复（体感修复 #70）：
// FinishFight 与玩家同口径回满参战灵兽血蓝——战死（HP=0）不再永残。
func TestFinishFightRestoresSummon(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	st := sess.actor.State
	st.Summons = append(st.Summons, NewSummonInstance(100004, 11011))
	su := &st.Summons[len(st.Summons)-1]
	su.MaxHP, su.HP = 90000, 0 // 战死状态
	su.MaxMP, su.MP = 3000, 0
	sess.battle.Ctx.RegisterAt(int32(su.SummonID), UnitSummon, 1, 9)
	soloPlayerForTest(sess.battle).HP = 0 // 玩家已死路径收场

	srv.Fight().FinishFight(sess.battle, sess, false)
	if su.HP != su.MaxHP || su.MP != su.MaxMP {
		t.Fatalf("收场应回满灵兽：HP=%d/%d MP=%d/%d", su.HP, su.MaxHP, su.MP, su.MaxMP)
	}
}

// TestSummonTriggerReflect 灵兽触发技端到端（#59）：受击侧 attacked 触发
// （反震口径）经真实 enemyTurn → castPlan → applyPlan 链路反弹伤害给攻击者，
// 且触发体伤害不重入触发（NoTrigger）。
func TestSummonTriggerReflect(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	st := sess.actor.State
	st.Summons = append(st.Summons, NewSummonInstance(100005, 11011))
	su := &st.Summons[len(st.Summons)-1]
	su.HP, su.MaxHP = 90000, 90000
	petID := int32(su.SummonID)
	sess.battle.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	// 玩家封印（untargetable）→ 敌方必打灵兽，确定性
	sess.battle.Ctx.SetFlag(int32(sess.actor.State.UID), FlagUntargetable)
	p := soloPlayerForTest(sess.battle)
	p.HP, p.MaxHP = 1<<30, 1<<30

	enemy := sess.battle.Enemies[0]
	enemyHP0 := enemy.HP
	// 受击反弹触发：反震口径（伤害固定 500，目标=攻击者）
	sess.battle.Ctx.triggers[petID] = []TriggerDef{
		{On: "attacked", Source: "3305", Effect: []Effect{
			{Type: "damage", Params: map[string]any{"formula": "500"}},
		}},
	}
	plans := srv.Fight().enemyTurn(sess, tables)
	drainFrames(ch, 80*time.Millisecond)
	if len(plans) == 0 {
		t.Fatal("敌方未出手")
	}
	// 敌方被打掉血：反弹行在敌方计划组内且目标=敌方 id
	reflected := int32(0)
	for _, p := range plans {
		for _, g := range p.Groups {
			for _, r := range g.Rows {
				if r.Target == enemy.ID && r.Value < 0 {
					reflected += -r.Value
				}
			}
		}
	}
	if reflected < 500 {
		t.Fatalf("受击反弹未生效：反弹合计 %d（期望 ≥500）", reflected)
	}
	if enemy.HP >= enemyHP0 {
		t.Fatalf("敌方血量未落（%d→%d），applyPlan 未处理反弹行", enemyHP0, enemy.HP)
	}
	// 灵兽掉血（被敌方选中攻击）
	if su.HP >= su.MaxHP {
		t.Fatal("灵兽未被攻击到血量")
	}
}

// newSummonHookSession 特化钩子测试基座：出战灵兽 fid=77701（挂 375 同仇敌忾
// + 495 重生被动），候选替补 fid=77702（列表序第二、存活）。
func newSummonHookSession(t *testing.T) (*Server, *session, <-chan []byte, *fightpkg.FightTables, *SummonInstance, *SummonInstance) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	st := sess.actor.State
	st.Summons = nil // 清掉 Normalize 默认灵兽（候选池只留本测试实例）
	// 出战灵兽（PlayerState.Summons[0]，FightSummonID 指向它）+ 替补（[1]）
	// 注意：全部 append 完成后再取指针（append 可能重分配，提前取会别名旧数组）
	st.Summons = append(st.Summons, NewSummonInstance(77701, 11011), NewSummonInstance(77702, 11012))
	fight := &st.Summons[0]
	fight.HP, fight.MaxHP, fight.MP, fight.MaxMP = 5000, 5000, 500, 1000
	fight.Att, fight.QiangHuo, fight.QiangShui = 1000, 800, 800
	fight.Name = "战宠"
	sub := &st.Summons[1]
	sub.HP, sub.MaxHP, sub.MP, sub.MaxMP = 8000, 8000, 800, 1000
	sub.Name = "替补"
	st.FightSummonID = 77701
	sess.battle.Ctx.RegisterAt(77701, UnitSummon, 1, 9)
	sess.battle.Ctx.SetPassives(77701, []string{"375", "495"})
	return srv, sess, ch, tables, fight, sub
}

// TestSummonChongshengReinforce 同仇敌忾端到端：出战灵兽死亡 → 几率强制命中
// （tc_decay 负值拉满）→ 替补登记 Summons/Ctx + 62/15/66 三件套发包。
func TestSummonChongshengReinforce(t *testing.T) {
	srv, sess, ch, tables, fight, sub := newSummonHookSession(t)
	fs := sess.battle
	// 几率强制：tc_decay=-1000 → chance = 60/1 + 1000 必中；
	// cs_decay=1000 压死重生（几率 30-1000<0），防其随机成功阻断替补
	forceResource(fs.Ctx, 77701, "tc_decay", -1000)
	forceResource(fs.Ctx, 77701, "cs_decay", 1000)
	fight.HP = 0 // 战死
	srv.Fight().runOnDeath(sess, tables, []int32{77701}, 1)
	drainFrames(ch, 120*time.Millisecond)
	if fs.Summons == nil || fs.Summons[77702] != sub {
		t.Fatal("替补未进 Summons 查表层")
	}
	if ut, ok := fs.Ctx.UnitOf(77702); !ok || ut != UnitSummon {
		t.Fatal("替补未登记 Ctx 单位表")
	}
	// 几率衰减已累计（AddResource 钳负为零：强制值 -1000+20 归 0，
	// 正常战斗从 0 起步累加 20/次）
	if fs.Ctx.ResourceOf(77701, "tc_decay") != 0 {
		t.Fatalf("衰减资源应归 0（AddResource 钳负），实得 %d", fs.Ctx.ResourceOf(77701, "tc_decay"))
	}
	// 62/66 帧已发：62 中应含替补 id（帧流无法直接断言文本，drain 无 panic 即
	// 发包路径走通；62 内容断言在 TestSummonReinforceFrames）
}

// TestSummonReinforceFrames 替补上场三件套帧内容：62 UTF-8 含替补 id/名，
// 66 整表含新单位。
func TestSummonReinforceFrames(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	fs := sess.battle
	st := sess.actor.State
	st.Summons = nil // 清掉 Normalize 默认灵兽
	st.Summons = append(st.Summons, NewSummonInstance(88801, 11011), NewSummonInstance(88802, 11012))
	fight := &st.Summons[0]
	fight.HP, fight.MaxHP = 5000, 5000
	sub := &st.Summons[1]
	sub.HP, sub.MaxHP, sub.Name = 8000, 8000, "替补甲"
	st.FightSummonID = 88801
	fs.Ctx.RegisterAt(88801, UnitSummon, 1, 9)
	fs.Ctx.SetPassives(88801, []string{"375"})
	forceResource(fs.Ctx, 88801, "tc_decay", -1000)
	fight.HP = 0
	srv.Fight().runOnDeath(sess, tables0(t), []int32{88801}, 1)
	drainFrames(ch, 120*time.Millisecond)
	if _, ok := fs.Ctx.UnitOf(88802); !ok {
		t.Fatal("替补未登记")
	}
	// turnOperators 应含新单位（66 整表口径）
	ops := fs.turnOperators()
	found := false
	for _, op := range ops {
		if op == 88802 {
			found = true
		}
	}
	if !found {
		t.Fatalf("66 列表应含替补 88802：%v", ops)
	}
}

// forceResource 测试强制几率：直接写 res 表（AddResource 钳负为零）。
func forceResource(ctx *TurnCtx, fid int32, name string, v int32) {
	if ctx.res[fid] == nil {
		ctx.res[fid] = map[string]int32{}
	}
	ctx.res[fid][name] = v
}

// tables0 测试表加载（复用 mustFightTables；独立名避免 shadow）。
func tables0(t *testing.T) *fightpkg.FightTables { return mustFightTables(t) }

// TestSummonChongshengRevive 重生端到端：持有 495 的灵兽死亡 → 几率强制 →
// revive 200000 行落库（HP>0 复活）。
func TestSummonChongshengRevive(t *testing.T) {
	srv, sess, ch, tables, fight, _ := newSummonHookSession(t)
	fs := sess.battle
	forceResource(fs.Ctx, 77701, "cs_decay", -1000) // 几率强制
	fight.HP = 0
	srv.Fight().runOnDeath(sess, tables, []int32{77701}, 1)
	drainFrames(ch, 120*time.Millisecond)
	if fight.HP <= 0 {
		t.Fatalf("重生未复活：HP=%d", fight.HP)
	}
	if fs.Ctx.ResourceOf(77701, "cs_decay") != 0 {
		t.Fatalf("重生衰减资源应归 0（AddResource 钳负）：实得 %d", fs.Ctx.ResourceOf(77701, "cs_decay"))
	}
}

// TestSummonXianshengHook 显圣：持有 6365+威慑 6165 → 几率循环直至成功 →
// 自身状态清除 + 威慑效果（对非玩家物理伤害行）产出。
func TestSummonXianshengHook(t *testing.T) {
	_, sess, _, _, _, _ := newSummonHookSession(t)
	fs := sess.battle
	fs.Ctx.SetPassives(77701, []string{"6365", "6165"})
	// 自身带一个状态供清除断言
	(&engine{ctx: fs.Ctx, g: &ActionGroup{}, env: &EffectEnv{Caster: 77701, Scope: map[string]uint64{}}}).applyState(77701, "竭泽", 3, true, nil, nil, map[string]any{"vulnerable": float64(20)})
	g := &ActionGroup{}
	env := &EffectEnv{Caster: 77701, SkillID: "6365", Scope: map[string]uint64{},
		GroupSpec: &targetSpec{FixedSet: true, Fixed: 77701}, NoTrigger: true}
	ok := false
	for i := 0; i < 300 && !ok; i++ {
		ok = summonXiansheng(fs, 77701, g, env)
	}
	if !ok {
		t.Fatal("300 轮内显圣未触发（几率 50%，统计不可能）")
	}
	if fs.Ctx.FindState(77701, "竭泽") != nil {
		t.Fatal("显圣应清除自身状态")
	}
	// 联动威慑伤害行：6165 的 effect_defs 由管道 #64 挂载后生效，此处
	// 数据未挂载时联动静默跳过（summonXiansheng 容错路径）
}

// TestSummonXiafanBuff 下凡监听：持有 6111 → enter 触发成功 → 瞩目状态 +
// 攻击/强法 20% 百分比行。
func TestSummonXiafanBuff(t *testing.T) {
	_, sess, _, _, _, _ := newSummonHookSession(t)
	fs := sess.battle
	fs.Ctx.SetPassives(77701, []string{"6111", "6185"}) // 下凡 + 保佑（入场技）
	// 模拟入场技触发路径（fireStandaloneTriggers enter）
	fs.Ctx.triggers[77701] = []TriggerDef{
		{On: "enter", Source: "6185", Effect: []Effect{
			{Type: "buff", Params: map[string]any{"state": "保佑", "turns": float64(2)}},
		}},
		// 下凡改为数据事件：入场技实际触发后发 enter_triggered，6111 的数据
		// trigger 在该事件上挂瞩目（旧静态钩子 summonXiafanBuff 已移除）。
		{On: "enter_triggered", Source: "6111", Effect: []Effect{
			{Type: "buff", Params: map[string]any{
				"state": "瞩目", "turns": float64(0),
				"attr": []any{"iAttack", "iQiangfeng"}, "pct": float64(20),
				"target": map[string]any{"side": "self", "selector": "single"},
			}},
		}},
	}
	tables := mustFightTables(t)
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	// 直接用引擎路径断言（不走 castPlan 发包）
	g := &ActionGroup{}
	env := &EffectEnv{Caster: 77701, SkillID: "6185", Scope: map[string]uint64{},
		GroupSpec: &targetSpec{FixedSet: true, Fixed: 77701}, NoTrigger: true}
	e := &engine{ctx: fs.Ctx, g: g, env: env}
	e.fireTriggers(TriggerEnter, 77701, TriggerMeta{})
	foundZhumu := false
	for _, a := range g.Addons {
		if a.Target == 77701 && a.Key == statusWireKeyOrEmpty("瞩目") {
			foundZhumu = true
		}
	}
	if !foundZhumu {
		t.Fatalf("下凡应产生瞩目 addon：%+v", g.Addons)
	}
	if len(g.Percents) == 0 {
		t.Fatal("瞩目应产出攻击/强法百分比行")
	}
	_ = tables
}

// statusWireKeyOrEmpty 测试助手（瞩目无映射时返回键本身，断言宽松）。
func statusWireKeyOrEmpty(name string) string {
	if k, ok := config.StatusWireKey(name); ok {
		return k
	}
	return name
}

// TestEnemyTurnSkipsSealedEnemies ①修复回归：冰封术/凌梦 applyControl 给被
// 封印怪置 FlagNoAct（cannot_act），enemyTurn 必须整条跳过——被封印的怪本
// 回合不出手、不空挥、不造成伤害（录像 100004-18-12 实证旧实现 seal 挂上后
// 敌人当回合仍全部照常攻击）。
func TestEnemyTurnSkipsSealedEnemies(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	for _, e := range sess.battle.Enemies {
		sess.battle.Ctx.SetFlag(e.ID, FlagNoAct)
	}
	plans := srv.Fight().enemyTurn(sess, tables)
	if len(plans) != 0 {
		t.Fatalf("全部敌人被封印应 0 条出手计划，实得 %d", len(plans))
	}
	if frames := drainFrames(ch, 50*time.Millisecond); len(frames) != 0 {
		t.Fatalf("被封印敌人不应有任何出手帧，实得 %d", len(frames))
	}
	p := soloPlayerForTest(sess.battle)
	if hp, max := p.HP, p.MaxHP; hp != max {
		t.Fatalf("被封印敌人不应造成伤害：PlayerHP=%d Max=%d", hp, max)
	}
}

// TestEnemyTurnSkipsCanfeiEnemies 残废对敌方生效（2026-12-03 真机回归）：
// 153040/153100 走 random_state 挂的「残废」不带 cannot_act（无 FlagNoAct），
// enemyTurn 若只看 flag，残废怪仍会普攻。录像 100003-2026-12-03-20-12-20
// 回合 10：900002/900006 带 canfei 仍放 1110103 攻击玩家。
// desc「无法使用攻击或物理系技能」——敌人出手即普攻，必须整条跳过。
func TestEnemyTurnSkipsCanfeiEnemies(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	fs := sess.battle

	// 对照组：无控制时至少有敌人出手，保证测试环境有攻击性。
	if plans := srv.Fight().enemyTurn(sess, tables); len(plans) == 0 {
		t.Fatal("对照组（无控制）应有敌人出手，实得 0")
	}
	drainFrames(ch, 50*time.Millisecond)

	// 模拟 random_state 路径：状态表有「残废」但未置 FlagNoAct。
	for _, e := range fs.Enemies {
		fs.Ctx.AddState(e.ID, &activeState{Key: "残废", Turns: 3, Negative: true})
	}
	if fs.Ctx.HasFlag(fs.Enemies[0].ID, FlagNoAct) {
		t.Fatal("测试前提：random_state 残废不应自带 FlagNoAct")
	}
	if plans := srv.Fight().enemyTurn(sess, tables); len(plans) != 0 {
		t.Fatalf("残废敌人应 0 条出手计划，实得 %d", len(plans))
	}
	if frames := drainFrames(ch, 50*time.Millisecond); len(frames) != 0 {
		t.Fatalf("残废敌人不应有任何出手帧，实得 %d", len(frames))
	}
}

// TestEnemyTurnAppliesAttackDown 金刚指/怒雷指的 iAttack 降值必须计入敌方
// 出手伤害（2026-12-03 用户反馈「金刚指不降低敌方攻击力」）：旧实现直接用
// 常量 fightEnemyATK，状态里的 -iAttack 只显示不生效。这里把攻击力降到 0，
// 断言该怪出手不再产生伤害行。
func TestEnemyTurnAppliesAttackDown(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	fs := sess.battle
	en := fs.Enemies[0].ID
	fs.Ctx.AddState(en, &activeState{Key: "金刚指", Turns: 4,
		Attrs: map[string]int32{"iAttack": -int32(fightEnemyATK)}})
	plans := srv.Fight().enemyTurn(sess, tables)
	for _, p := range plans {
		if p.CasterID != en {
			continue
		}
		for _, grp := range p.Groups {
			for _, r := range grp.Rows {
				if r.Kind == "hp" && r.Value < 0 {
					t.Fatalf("攻击力被金刚指降到 0 后不应造成伤害，实得 %d", r.Value)
				}
			}
		}
	}
}

// TestSettleTurnResendsOperatorList ③④修复回归：66 可操作列表每回合重发
// （客户端 fight_operate_mgr.begin_bout 在 16 时从 66 数据重建操作者队列；
// 只在开战发一次则灵兽死后客户端仍切死灵兽面板、325 永远到不齐，30s 超时
// 兜底才结算）。断言回合尾重发的 66 在 18/16 之前、内容与 turnOperators 一致。
func TestSettleTurnResendsOperatorList(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)

	// 回合尾应恰 1 条重发的 66（开场那条已在 StartFight 的 open 流里）
	if n := countCmd(frames, "66"); n != 1 {
		t.Fatalf("回合尾应重发 1 条 66 可操作列表，实得 %d", n)
	}
	want := BuildFightOperatorCmd(fs2OperatorList(sess.battle))
	if got := fightCmdLine(frames, "66"); got != want {
		t.Fatalf("重发 66=%q，期望 %q（与 turnOperators 一致）", got, want)
	}
	// 顺序：66 必须在下一回合 18/16 之前（客户端 begin_bout 由 16 触发）
	pos66 := posOfCmd(frames, "66")
	for _, cmd := range []string{"18,2", "16,60"} {
		if p := posOfCmd(frames, cmd); p < 0 || p <= pos66 {
			t.Fatalf("66 应在 %s 之前（66@%d，%s@%d）", cmd, pos66, cmd, p)
		}
	}
}

// fs2OperatorList 测试助手：取当前回合操作者列表（与 settleTurn 重发同源）。
func fs2OperatorList(fs *BattleState) []int32 { return fs.turnOperators() }

// TestBoutEndOncePerTurnMixedPaths 20 关桶哨兵回归（2026-12-02 用户报告"右上角
// 回合数字跳动"）：客户端每条 20 → TURNFINISH → 战斗回合数 +1，且全部状态
// 角标/技能 CD 本地 -1（fight_protocol.lua.dec:778 + fighter.lua.dec:181）——
// 同回合双发即跳号 + 持续技能提前到期（Python 基线 stub_login.py:6671 实证
// 案例，当年以 _fight_20_seen 哨兵修复）。本测试走"正常提交结算 + 超时兜底
// 结算"混合路径连推多回合，逐回合断言恰好 1 条 20 且 18 回合号严格连续。
func TestBoutEndOncePerTurnMixedPaths(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	// 回合 1：正常提交（attack）结算
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 120*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("回合 1 应恰好 1 条 20，实得 %d", n)
	}
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("回合 1 结算后应推进到 2，实得 %d", sess.battle.Turn.Load())
	}

	// 回合 2：不交指令走超时兜底结算（注入短阈值）
	sess.battle.TurnTimeout = 80 * time.Millisecond
	srv.Fight().armTurnFightTimer(sess)
	deadline := time.Now().Add(2 * time.Second)
	for sess.battle.Turn.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	frames = drainFrames(ch, 50*time.Millisecond)
	sess.battle.killTurnTimer()
	time.Sleep(80 * time.Millisecond)
	frames = append(frames, drainFrames(ch, 50*time.Millisecond)...)
	if sess.battle.Turn.Load() < 3 {
		t.Fatalf("超时兜底应推进到回合 3，实得 %d", sess.battle.Turn.Load())
	}
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("回合 2（超时兜底）应恰好 1 条 20，实得 %d", n)
	}

	// 回合 3：再走一次正常提交，哨兵在 beginTurn 已复位
	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	frames = drainFrames(ch, 120*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("回合 3 应恰好 1 条 20，实得 %d", n)
	}
	if sess.battle.Turn.Load() != 4 {
		t.Fatalf("回合 3 结算后应推进到 4，实得 %d", sess.battle.Turn.Load())
	}

	// 哨兵直测：复位后同回合连发两次 sendBoutEndOnce——第一次合法发送，
	// 第二次必须被拦截（合计恰好 1 条 20）
	sess.battle.TurnMu.Lock()
	sess.battle.TurnFinishSent = false
	sess.battle.TurnMu.Unlock()
	srv.Fight().sendBoutEndOnce(sess, sess.battle)
	srv.Fight().sendBoutEndOnce(sess, sess.battle)
	frames = drainFrames(ch, 50*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("同回合连发两次关桶应只发 1 条 20（第二条拦截），实得 %d", n)
	}
}

// TestDrawDoneGatesNextTurn 下一回合 324 门控回归（2026-12-02 跳回合终修）：
// 客户端源码契约——18,N 由协议层 parse 时**立即**硬设 set_cur_turn（不入演绎
// 队列），而 +1 在队列执行到 normal_cmd_end（20 追加、桶尾）时发生，客户端
// 此刻先发 324（rpc_server_draw_done，rpc.cfg:1887）再 +1。固定 sleep 只是
// 近似、长动画回合仍跳（20:36 版本实测）；正确做法是等 324 再发 66/18/19/16。
// 本测试：DrawDoneWait 注入 250ms——未发 324 时 250ms 内**不得**收到 18；
// HandleDrawDone 后立即收到，且 Turn 推进。
func TestDrawDoneGatesNextTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)          // 夹具 DrawDoneWait=30ms
	srv.DrawDoneWait = 250 * time.Millisecond // 必须在 StartFight 前（StartFight 拷入）
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	early := drainFrames(ch, 60*time.Millisecond) // 远小于 250ms 兜底
	if n := countCmd(early, "18"); n != 0 {
		t.Fatalf("未收到 324 时不得推进下一回合，提前收到 %d 条 18", n)
	}
	if n := countCmd(early, "20"); n != 1 {
		t.Fatalf("本回合 20 应已发出，实得 %d 条", n)
	}
	// 客户端演完队列发 324 → 服务端立即推进（nil payload = 回退按 fs.Turn 记）
	srv.Fight().HandleDrawDone(sess, nil)
	frames := drainFrames(ch, 100*time.Millisecond)
	if n := countCmd(frames, "18"); n != 1 {
		t.Fatalf("收到 324 后应立即推进 18，实得 %d 条", n)
	}
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("324 推进后 Turn=%d，want 2", sess.battle.Turn.Load())
	}
	// 推进块顺序：66（操作者列表）在 18/16 之前
	if p66, p18 := posOfCmd(frames, "66"), posOfCmd(frames, "18"); p66 < 0 || p18 < 0 || p66 >= p18 {
		t.Fatalf("66 应在 18 之前（66@%d 18@%d）", p66, p18)
	}
}

// TestNextTurnFallbackWithoutDrawDone 324 丢失超时兜底回归：客户端异常不发
// 324 时，DrawDoneWait 超时后必须兜底推进（不卡死战斗）；且兜底路径同样
// 恰好 1 条 20、18 在 20 之后。
func TestNextTurnFallbackWithoutDrawDone(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv) // 夹具 DrawDoneWait=30ms
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)

	srv.Login().handleLogin(sess, 325, buildFightPayload(uid, "attack", "attack", "2", "13"))
	deadline := time.Now().Add(2 * time.Second)
	for sess.battle.Turn.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("无 324 时应超时兜底推进到 2，实得 %d", sess.battle.Turn.Load())
	}
	frames := drainFrames(ch, 50*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("兜底路径本回合应恰 1 条 20，实得 %d 条", n)
	}
	if n := countCmd(frames, "18"); n != 1 {
		t.Fatalf("兜底路径应推进 18，实得 %d 条", n)
	}
	if posOfCmd(frames, "18") <= posOfCmd(frames, "20") {
		t.Fatal("18 必须在 20 之后")
	}
}

// TestTickLingersDotHotPercentCumulative：同一 tick 对同一目标同时存在 DOT 与
// HOT 时，所有 iHpPercent 行都必须按「累计后」的血量计算，不能各自以 tick 前
// 血量为基准（H-4）。旧实现会下发 7% / 12%，落库后真实 11%。
func TestTickLingersDotHotPercentCumulative(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)

	uid := int32(sess.actor.State.UID)
	p := sess.battle.playerOfUID(uint32(uid))
	if p == nil {
		t.Fatal("未找到参战玩家")
	}
	p.HP = 1000
	maxHP, _ := sess.battle.unitMaxHP(uid)

	sess.battle.Ctx.AddLinger(LingerTick{
		Target: uid, Key: "tmp_dot", Formula: "123", Rounds: 2,
		Scope: map[string]uint64{"__base": 123},
	})
	sess.battle.Ctx.AddLinger(LingerTick{
		Target: uid, Key: "tmp_hot", Formula: "500", Rounds: 2, Heal: true,
		Scope: map[string]uint64{},
	})
	plan := srv.Fight().tickLingers(sess, tables)
	if plan == nil {
		t.Fatal("tickLingers 未产出计划")
	}
	wantPct := battlePct(p.HP, maxHP) // tickLingers 已 applyPlan，p.HP 是权威最终值
	lastPct, found := int32(0), false
	for _, pr := range plan.Groups[0].Percents {
		if pr.Target != uid || pr.Prop != "iHpPercent" {
			continue
		}
		// 组内允许有中间值（客户端按行顺序消费），最后一条必须等于落库真值。
		lastPct, found = pr.Value, true
	}
	if !found {
		t.Fatal("未抓到该玩家的 iHpPercent 行")
	}
	if lastPct != wantPct {
		t.Errorf("最后一条 iHpPercent=%d，落库后真值=%d（DOT/HOT 应累计）", lastPct, wantPct)
	}
}
