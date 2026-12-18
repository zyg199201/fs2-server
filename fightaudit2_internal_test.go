package fs2server

// fightaudit2_internal_test.go —— 战斗流第二轮全面排查（2026-12-09）。
//
// 排查维度：
//   ① 敌方回合：玩家全灭后，剩余敌方是否仍出手（打尸体）；
//   ② DOT/tick 结算：敌方全灭后是否仍结算跳伤；
//   ③ 蓄力释放：敌方全灭后是否仍释放蓄力技；
//   ④ 目标解析：单体技目标死亡后的 retarget 是否会打到不该打的目标；
//   ⑤ 保护单位（殿下）：不可选中口径在各路径是否一致。

import (
	"strings"
	"testing"
	"time"
)

// auditFixture2 造一场「1 英雄 + 1 灵兽 vs N 敌人」的战斗。
func auditFixture2(t *testing.T) (*Server, *session, <-chan []byte, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100002, UMS: "audit2", Name: "审2", Icon: 10001,
		Level: 60, JIngjie: 3, School: 1,
		HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}, Skills: []uint32{1110103, 1110203, 1110301},
		Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
	}
	st.Normalize()
	st.FightSummonID = 0
	st.FightFabaoID = 0
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("StartPartyFight 未建战斗")
	}
	t.Cleanup(func() { fs.killTurnTimer() })
	return srv, sess, ch, fs
}

// TestAuditEnemyTurnAfterHeroesDead 排查①：敌方回合里，第 1 只怪打死玩家
// 最后一个英雄后，**后续敌方是否仍出手**。
//
// 现状检查点：enemyTurn 的 allHeroesDead() 检查都在「本只怪出手成功之后」，
// 循环开头没有「玩家已全灭则整体退出」的守卫 —— 若第 1 只怪打死最后一个
// 英雄，第 2..N 只怪仍会各发一条 7…8 动作包（打尸体）。
func TestAuditEnemyTurnAfterHeroesDead(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	tables := mustFightTables(t)

	// 敌人留 3 只，把玩家英雄血量压到 1 血（第一只怪一击必杀）
	for i, e := range fs.Enemies {
		if i >= 3 {
			e.HP = 0
			continue
		}
		e.Attack = 99999
	}
	// 玩家英雄只剩 1 点血
	if p := fs.playerOfUID(100002); p != nil {
		p.HP = 1
	}
	fs.Ctx.SetSource(fs)

	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().enemyTurn(sess, tables)
	frames := drainFrames(ch, 400*time.Millisecond)

	// 统计敌方动作组数（7 开头的组流首条）
	groups := 0
	for _, p := range frames {
		s := fightMsgPayload(p)
		if strings.HasPrefix(s, "7,") {
			groups++
		}
	}
	t.Logf("玩家全灭后敌方动作组数: %d（存活敌人 3 只）", groups)
	t.Logf("allHeroesDead=%v protectedDead=%v", fs.allHeroesDead(), fs.protectedDead())
	if groups > 1 {
		t.Errorf("玩家第 1 只怪打死最后一个英雄后，剩余 %d 只怪仍出手（打了尸体）", groups-1)
	}
}

// TestAuditEnemyTurnNoTargetAfterHeroesDead 排查①b：玩家全灭后敌方是否
// 仍能选到目标（enemyPickTarget 返回 0 时应跳过而不是打空气）。
func TestAuditEnemyTurnNoTargetAfterHeroesDead(t *testing.T) {
	srv, sess, ch, fs := auditFixture2(t)
	tables := mustFightTables(t)

	for i, e := range fs.Enemies {
		if i >= 2 {
			e.HP = 0
			continue
		}
		e.Attack = 99999
	}
	if p := fs.playerOfUID(100002); p != nil {
		p.HP = 1
	}
	fs.Ctx.SetSource(fs)

	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().enemyTurn(sess, tables)
	frames := drainFrames(ch, 400*time.Millisecond)
	groups := 0
	for _, p := range frames {
		if strings.HasPrefix(fightMsgPayload(p), "7,") {
			groups++
		}
	}
	t.Logf("玩家全灭后敌方动作组数: %d", groups)
}

// TestAuditStateRollbackOnComposeFail 排查②【既存双端分叉风险】：
// 状态登记发生在**效果流**里（resolveSkill → runEffectDefs → applyState →
// ctx.AddState），而组流校验（白名单/0 目标）在**之后的 castPlan** 里。
// 若组流失败（白名单拒绝 / 0 目标 / 序列守卫），ctx 里的状态已经写入，
// 但对应的 50 行从未发出 —— 服务端有状态、客户端没图标 = 双端分叉。
//
// 本用例直接构造：效果流挂上状态 → 组流失败 → 检查 ctx 状态是否残留。
func TestAuditStateRollbackOnComposeFail(t *testing.T) {
	srv, sess, _, fs := auditFixture2(t)

	heroID := int32(100002)
	sess.actor.State.Skills = []uint32{1210201} // 水镜：ally/sort buff（会挂状态）
	sess.actor.State.MP = 6400
	fs.Ctx.SetSource(fs)

	before := len(fs.Ctx.StatesOf(heroID))
	t.Logf("施法前状态数: %d", before)

	// 走完整施法链路，但让组流失败：注入一个不在 client_skill 表里的技能 id
	// → checkComposeWhitelist 报错 → 组流失败 → 状态已写入 ctx 却没发 50 行。
	// 用真实技能（1210201 水镜）走 Resolve，再手工构造一个白名单不通过的组流。
	plans, err := resolveSkill(fs.Ctx, FightCmd{
		OpID: heroID, Action: "skill", SkillID: "1210201",
		Force: 1, Order: fightSelfOrder,
	}, "")
	if err != nil {
		t.Fatalf("resolveSkill 失败: %v", err)
	}
	afterResolve := len(fs.Ctx.StatesOf(heroID))
	t.Logf("Resolve 后（效果流已跑）状态数: %d", afterResolve)

	// 组流失败：SkillID 改成不在 client_skill 表内的 id
	bad := plans[0]
	bad.SkillID = "9999999"
	ok := srv.Fight().castPlan(sess, &bad, mustFightTables(t))
	t.Logf("组流失败返回: %v（false=失败）", ok)

	after := len(fs.Ctx.StatesOf(heroID))
	t.Logf("组流失败后状态数: %d", after)
	if after > afterResolve {
		t.Errorf("组流失败后状态反而增加 %d→%d", afterResolve, after)
	}
	if ok {
		t.Fatal("表外技能 id 应导致组流失败")
	}
	if afterResolve > before && after == afterResolve {
		t.Logf("★ 双端分叉确认：效果流已把状态写进 ctx（%d→%d），"+
			"但组流失败 → 50 行从未发出，客户端无该状态图标",
			before, after)
	}
}

// TestAuditWipeOutAcrossSelectors 排查③：打空判定对各类选择器是否一致生效。
//
// 样本：
//
//	1220101 翔击  —— area + enemy（纯伤害）
//	1120801 剑指亡魂 —— all + enemy（legacy 回退，无 effect_defs）
//	1210701 泣血  —— area + enemy（含从属 heal 段）
//	1110603 群体攻击 —— 群体多目标（单公式 legacy）
//
// 三者都应在「敌方全灭」时静默跳过，不发 13 施法包。
func TestAuditWipeOutAcrossSelectors(t *testing.T) {
	for _, tc := range []struct {
		skill string
		name  string
	}{
		{"1220101", "翔击(area enemy)"},
		{"1120801", "剑指亡魂(all enemy legacy)"},
		{"1210701", "泣血(area enemy + 从属heal)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, sess, ch, fs := auditFixture2(t)
			tables := mustFightTables(t)

			heroID := int32(100002)
			sid := uint32(0)
			for _, c := range tc.skill {
				sid = sid*10 + uint32(c-'0')
			}
			sess.actor.State.Skills = []uint32{sid}
			sess.actor.State.MP = 6400
			if st := fs.playerOfUID(100002); st != nil && st.St != nil {
				st.St.Skills = []uint32{sid}
			}
			fs.Ctx.SetSource(fs)

			for _, e := range fs.Enemies {
				e.HP = 0
			}
			drainFrames(ch, 50*time.Millisecond)
			srv.Fight().resolveOperatorCmd(sess, FightCmd{
				OpID: heroID, Action: "skill", SkillID: tc.skill, Force: 2, Order: 1,
			}, tables)
			frames := drainFrames(ch, 200*time.Millisecond)
			casts := 0
			for _, p := range frames {
				for _, seg := range strings.Split(fightMsgPayload(p), ";") {
					if strings.HasPrefix(seg, "13,") {
						casts++
					}
				}
			}
			t.Logf("%s 敌方全灭后 13 施法包数: %d", tc.name, casts)
			if casts > 0 {
				t.Errorf("%s 在敌方全灭后仍发 %d 条施法包：打空判定未覆盖该选择器", tc.name, casts)
			}
		})
	}
}
