package fs2server

// fightwipe_internal_test.go —— 战斗流「清场后仍发包」审查（2026-12-09）。
//
// 审查目标：回合内敌方单位被清空后，后出手单位是否仍会释放技能/打空。
// 关注三条链路：
//   ① settleTurn 的操作者循环在 castPlan→maybeFinishOnWipe→FinishFight
//      之后是否继续发包（Finishing 哨兵缺失）；
//   ② 单体技能目标已死时的 retarget 兜底是否会「打空」（改打存活敌人）；
//   ③ 范围/群体技能在无存活敌人时是否仍产出 13 施法动画包。
//
// 本文件是**审查基线**：先以 t.Log 记录现状（不硬断言），待修复落地后
// 再把对应断言翻成 t.Errorf 作为回归守卫。

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// fmtSscan 解析一个十进制整数字符串（审查断言用，避免引入额外依赖）。
func fmtSscan(s string, out *int32) {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return
	}
	*out = int32(v)
}

// auditFixture 造一场「1 英雄 + 1 灵兽 vs 2 敌人」的战斗，供审查用。
// 返回服务器、会话、帧通道、战斗状态。
func auditFixture(t *testing.T) (*Server, *session, <-chan []byte, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100002, UMS: "audit", Name: "审", Icon: 10001,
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

// 找出帧流里所有 13 施法动画行（施法者, 技能, 落点force, 落点order）。
func castAnimations(frames [][]byte) []string {
	out := []string{}
	for _, p := range frames {
		for _, seg := range strings.Split(fightMsgPayload(p), ";") {
			if strings.HasPrefix(seg, "13,") {
				out = append(out, seg)
			}
		}
	}
	return out
}

// TestAuditWipeThenLaterActorStillCasts 审查①：灵兽先手清空敌方后，
// 英雄（同回合后出手）不应再释放任何技能——即清场后不应再有 13 施法包。
//
// 复现路径：settleTurn → normalOps 循环（灵兽先、英雄后，按速度降序）
// → 灵兽 castPlan 清场 → maybeFinishOnWipe → FinishFight（Finishing=true）
// → 循环继续轮到英雄 → resolveOperatorCmd 仍会 Resolve 并 castPlan。
func TestAuditWipeThenLaterActorStillCasts(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	// 灵兽：登记为单位 + 站位（我方 order 9）
	petID := int32(100003)
	fs.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	if fs.Summons == nil {
		fs.Summons = map[int32]*SummonInstance{}
	}
	fs.Summons[petID] = &SummonInstance{
		SummonID: 100003, TypeID: 3001, Grade: 60,
		HP: 5000, MaxHP: 5000, MP: 1000, MaxMP: 1000,
		Skills: []string{"1110101"},
	}
	fs.OpOwner = map[int32]uint32{petID: 100002}
	fs.Ctx.SetSource(fs)
	_ = heroID

	// 直接构造一个「清场后仍尝试施法」的单元测试：直接把英雄的指令解析
	// 在敌方已全灭后跑一遍，观察是否产出施法包。
	// （用 settleTurn 全链路过于重，这里先隔离验证 resolveOperatorCmd 层。）

	// 先清空所有敌方单位血量，模拟「灵兽已清场」
	for _, e := range fs.Enemies {
		e.HP = 0
	}
	// 敌方全灭 → 触发即时收场
	srv.Fight().maybeFinishOnWipe(sess, tables)
	if !fs.Finishing {
		t.Fatal("敌方全灭后应即时收场（Finishing=true）")
	}

	// 清场之后，英雄若再走一次施法链路，是否还会发 13 施法包？
	drainFrames(ch, 50*time.Millisecond) // 丢弃收场前的帧
	before := len(castAnimations(drainFrames(ch, 50*time.Millisecond)))

	cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: "1110301", Force: 2, Order: 1}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)
	after := len(castAnimations(drainFrames(ch, 100*time.Millisecond)))

	t.Logf("收场后英雄施法产生的 13 施法包数: %d（收场前 %d）", after, before)
	if after > 0 {
		t.Errorf("收场后仍发出 %d 条 13 施法包：清场后不应再有施法动画", after)
	}
}

// TestAuditAreaSkillAfterWipeEmitsCast 审查②（核心复现）：敌方被灵兽清空后，
// 后出手英雄若放一个**范围技**（area 选择器），服务端仍会发出 13 施法动画包
// ——但落点 (force,order) 指向的是早已消失的敌人格位，客户端表现为
// 「角色把技能放到了空白处」。
//
// 机制：
//   - resolveSkill 的单体严格校验只对 selector=single 生效；
//     area 分支走 resolveTargets 的 area 口径（中心=客户端点选坐标，
//     点选位已死亡仍按该坐标释放）——这是 2026-12-03 用户口径；
//   - 范围内已无存活敌人 → applyDamage 静默跳过（0 伤害行）；
//   - 但 heal/状态行仍落在施法者或范围内存活单位上 → planTargets 非空
//     → ComposeCast 通过 → 13 施法包照发。
func TestAuditAreaSkillAfterWipeEmitsCast(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	// 学会 1210701 泣血（area + damage + heal）
	sess.actor.State.Skills = []uint32{1210701}
	sess.actor.State.MP = 6400

	// 敌方全灭
	for _, e := range fs.Enemies {
		e.HP = 0
	}

	// 直接走 resolveOperatorCmd（等价 settleTurn 循环里的一次出手）
	drainFrames(ch, 50*time.Millisecond)
	cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: "1210701", Force: 2, Order: 1}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)

	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("敌方全灭后释放 area 技，13 施法包: %v", casts)
	if len(casts) > 0 {
		t.Errorf("敌方全灭后仍发出 area 技施法包 %v：0 目标应静默跳过", casts)
	}
}

// TestAuditAreaSkillPartialWipe 审查③：敌方**部分**存活时，area 技点选一个
// 已死亡的敌人格位 —— 服务端应按 2026-12-03 用户口径「按该坐标释放」，
// 但落点指向的格子已无人，客户端表现为「技能打到空白处」。
//
// 这条与审查②的区别：②是敌方全灭（0 存活），本条是**部分存活**——
// 范围内确实还有活人时行为正确，但**点选位本身**是尸体时，
// 13 施法包的落点(pos)仍是尸体格位。
func TestAuditAreaSkillPartialWipe(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	sess.actor.State.Skills = []uint32{1210701}
	sess.actor.State.MP = 6400

	// 只留最后一个敌人存活，其余清空
	for i, e := range fs.Enemies {
		if i == len(fs.Enemies)-1 {
			continue
		}
		e.HP = 0
	}
	// 点选一个已死亡的敌人格位
	deadOrder := fs.Enemies[0].Order
	t.Logf("存活敌人 %d 个；点选已死亡格位 order=%d", fs.aliveEnemies(), deadOrder)

	drainFrames(ch, 50*time.Millisecond)
	cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: "1210701", Force: 2, Order: deadOrder}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)

	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("部分存活时 area 技 13 施法包: %v", casts)
}

// TestAuditSummonSkillAfterWipe 审查④：灵兽/法宝路径不依赖 p.St，
// 因此 FinishFight 把 fp.St=nil 挡不住它们 —— 收场后灵兽仍可能发包。
// 用真实灵兽技 1110101（普攻系，pet kind）。
func TestAuditSummonSkillAfterWipe(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	petID := int32(100003)
	fs.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	if fs.Summons == nil {
		fs.Summons = map[int32]*SummonInstance{}
	}
	fs.Summons[petID] = &SummonInstance{
		SummonID: 100003, TypeID: 3001, Grade: 60,
		HP: 5000, MaxHP: 5000, MP: 1000, MaxMP: 1000,
		Skills: []string{"405"},
	}
	fs.OpOwner = map[int32]uint32{petID: 100002}
	fs.Ctx.SetSource(fs)

	// 敌方全灭 → 收场
	for _, e := range fs.Enemies {
		e.HP = 0
	}
	srv.Fight().maybeFinishOnWipe(sess, tables)
	if !fs.Finishing {
		t.Fatal("敌方全灭应即时收场")
	}

	drainFrames(ch, 50*time.Millisecond)
	cmd := FightCmd{OpID: petID, Action: "skill", SkillID: "405", Force: 2, Order: 1}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)

	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("收场后灵兽施法产生的 13 施法包: %v", casts)
	if len(casts) > 0 {
		t.Errorf("收场后灵兽仍发出 %v：Finishing 后不应再发战斗包", casts)
	}
}

// TestAuditE2EPetWipesThenHeroCasts 审查⑦【端到端复现用户场景 + 回归守卫】：
// 敌方单位被灵兽全部击杀后，同回合后出手的英雄**不应**再释放技能。
//
// 完整走 settleTurn 链路：
//
//	normalOps（按速度降序，灵兽 Spe=300 > 英雄 100 → 灵兽先手）
//	→ 灵兽 castPlan 清场 → maybeFinishOnWipe → checkVictory → FinishFight
//	→ 循环继续轮到英雄 → 修复前仍产出 13 施法包；修复后被 Finishing 守卫拦下。
//
// 覆盖两道修复：① 组流层 0 目标闸（planTargets 不把施法者扣蓝行算目标）
// ② 收场竞态守卫（操作者循环查 fs.Finishing）。
func TestAuditE2EPetWipesThenHeroCasts(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	_ = mustFightTables(t)

	heroID := int32(100002)
	petID := int32(100003)

	// 灵兽：比英雄快（iSpeed 300 > 100）→ normalOps 里先出手
	fs.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	if fs.Summons == nil {
		fs.Summons = map[int32]*SummonInstance{}
	}
	// 化烬 405（持有 5 级）的 need 是 `#k(iGrade)*4*1.5*3.4`，口径 A 下
	// `#k(iGrade)` = 灵兽等级 60 → 1224 点法力；这里法力给足 2000，否则
	// 施法被"蓝量不足"拦掉，本用例要守的收场时序就测不到了。
	fs.Summons[petID] = &SummonInstance{
		SummonID: 100003, TypeID: 3001, Grade: 60,
		HP: 5000, MaxHP: 5000, MP: 2000, MaxMP: 2000,
		Att: 5000, Spe: 300, QiangHuo: 5000,
		Skills: []string{"405"},
	}
	fs.OpOwner = map[int32]uint32{petID: 100002}
	fs.Ctx.SetSource(fs)

	// 英雄学会范围技（area + damage + heal）
	sess.actor.State.Skills = []uint32{1210701}
	sess.actor.State.MP = 6400

	// 只留最后一个敌人存活（其余已阵亡）——灵兽是单体技，一次只能清一个，
	// 要复现「灵兽清场 → 英雄后出手」，场上必须只剩一个活敌。
	for i, e := range fs.Enemies {
		if i == len(fs.Enemies)-1 {
			continue
		}
		e.HP = 0
	}
	lastEnemy := fs.Enemies[len(fs.Enemies)-1]
	lastEnemy.HP = 1
	lastEnemy.MaxHP = 1
	firstEnemyOrder := lastEnemy.Order
	t.Logf("灵兽将攻击敌方格位 order=%d；存活敌人=%d", firstEnemyOrder, fs.aliveEnemies())

	ops := []int32{heroID, petID}
	cmds := map[int32]FightCmd{
		petID:  {OpID: petID, Action: "skill", SkillID: "405", Force: 2, Order: firstEnemyOrder},
		heroID: {OpID: heroID, Action: "skill", SkillID: "1210701", Force: 2, Order: firstEnemyOrder},
	}

	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().settleTurn(fs, sess, ops, cmds)

	frames := drainFrames(ch, 600*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("端到端：灵兽清场后英雄的 13 施法包 = %v", casts)
	t.Logf("战斗是否已收场: Finishing=%v Active=%v 存活敌人=%d",
		fs.Finishing, fs.Active, fs.aliveEnemies())
	for _, p := range frames {
		if s := fightMsgPayload(p); s != "" {
			t.Logf("组流: %s", s)
		}
	}

	// 找出英雄的施法包（13 行第一个字段是施法者 fighter_id）
	var heroCasts []string
	for _, c := range casts {
		if strings.HasPrefix(c, "13,"+strconv.Itoa(int(heroID))+",") {
			heroCasts = append(heroCasts, c)
		}
	}
	if len(heroCasts) > 0 {
		t.Errorf("英雄在敌方被灵兽清场后仍发出施法包 %v（落点指向已消失的敌方格位）", heroCasts)
	}
}

// TestAuditPureDamageAreaAfterWipe 对照组：纯伤害 area 技（1220101 翔击，
// 无 heal/debuff 段）在敌方全灭后 —— 组流应因 0 目标行失败，不发 13。
// 若对照组也发包，说明问题不在「效果段残留」而在更上游。
func TestAuditPureDamageAreaAfterWipe(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	sess.actor.State.Skills = []uint32{1220101}
	sess.actor.State.MP = 6400

	for _, e := range fs.Enemies {
		e.HP = 0
	}
	drainFrames(ch, 50*time.Millisecond)
	cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: "1220101", Force: 2, Order: 1}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)

	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("纯伤害 area 技在敌方全灭后的 13 施法包: %v", casts)
	// 打印完整组流，定位是哪一行让 planTargets 非空
	for _, p := range frames {
		if s := fightMsgPayload(p); s != "" {
			t.Logf("组流: %s", s)
		}
	}
}

// TestAuditSelfBuffAreaAfterWipe 对照组②：己方增益技在敌方全灭后是否仍发包
// —— 这是**合法**行为（给队友加血/上状态是有效操作），修复不能一刀切
// 禁掉所有 area 技。
//
// 用真表样本：
//
//	1210101 妙手回春（heal，target=ally/single）
//	1210201 水镜（buff，target=ally/sort）
//
// 两者都不含 damage 段，敌方全灭不影响其目标解析 —— 必须照常发包。
func TestAuditSelfBuffAreaAfterWipe(t *testing.T) {
	for _, tc := range []struct {
		skill string
		name  string
	}{
		{"1210101", "妙手回春(heal ally)"},
		{"1210201", "水镜(buff ally)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, sess, ch, fs := auditFixture(t)
			tables := mustFightTables(t)

			heroID := int32(100002)
			sess.actor.State.Skills = []uint32{1210101, 1210201}
			sess.actor.State.MP = 6400

			for _, e := range fs.Enemies {
				e.HP = 0
			}
			drainFrames(ch, 50*time.Millisecond)
			// 点己方英雄格位（Force=1，order=8 = fightSelfOrder）
			cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: tc.skill, Force: 1, Order: fightSelfOrder}
			srv.Fight().resolveOperatorCmd(sess, cmd, tables)

			frames := drainFrames(ch, 200*time.Millisecond)
			casts := castAnimations(frames)
			t.Logf("%s 的 13 施法包: %v", tc.name, casts)
			if len(casts) == 0 {
				t.Errorf("%s 是合法的己方增益技，敌方全灭也必须照常发包（修复误伤了己方效果）", tc.name)
			}
		})
	}
}

// TestAuditRootCauseMpRow 审查⑧【根因定位 + 回归守卫】：确认「打空仍发包」
// 的真因是施法者自身的扣蓝百分比行（15,iMpPercent）让 planTargets 非空，
// 从而绕过 ComposeCast 的 0 目标检查 —— 而非「效果段残留」。
//
// 修复前：蓝量充足时有扣蓝行 → 组流非空 → 发包；蓝量归零 → 不发包。
// 修复后（2026-12-09）：两种情况都不发包 —— 扣蓝行不再算「有效目标」。
func TestAuditRootCauseMpRow(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	sess.actor.State.Skills = []uint32{1220101}

	for _, e := range fs.Enemies {
		e.HP = 0
	}

	// 情形 A：蓝量充足 → 有扣蓝行
	sess.actor.State.MP = 6400
	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().resolveOperatorCmd(sess, cmdA(heroID, "1220101"), tables)
	withMP := castAnimations(drainFrames(ch, 200*time.Millisecond))
	t.Logf("A) 蓝量充足时: %v", withMP)

	// 情形 B：蓝量归零 → 技能扣不起蓝 → Resolve 报错 → 不发包
	sess.actor.State.MP = 0
	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().resolveOperatorCmd(sess, cmdA(heroID, "1220101"), tables)
	noMP := castAnimations(drainFrames(ch, 200*time.Millisecond))
	t.Logf("B) 蓝量归零时: %v", noMP)

	// 回归断言：修复后两种情况都不得发施法包。
	if len(withMP) != 0 {
		t.Errorf("蓝量充足时仍发出施法包 %v：0 伤害目标时扣蓝行不应算有效目标", withMP)
	}
	if len(noMP) != 0 {
		t.Errorf("蓝量归零时仍发包 %v：说明组流非空另有原因", noMP)
	}
}

// cmdA 造一个 area 技指令（点敌方格位）。
func cmdA(op int32, skill string) FightCmd {
	return FightCmd{OpID: op, Action: "skill", SkillID: skill, Force: 2, Order: 1}
}

// TestAuditFinishingGuardForSummon 审查⑨【收场竞态守卫回归】：
// 收场后**任何**操作者都不应再出手 —— 包括不依赖 p.St 的灵兽/法宝路径。
//
// 这条用例是刻意选的「不靠巧合」路径：英雄路径被 FinishFight 里的
// `fp.St = nil` 副作用挡住，即使没有 Finishing 守卫也不会发包；
// 灵兽路径没有这层遮挡，只有显式守卫才能拦住。
func TestAuditFinishingGuardForSummon(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	_ = mustFightTables(t)

	petID := int32(100003)
	fs.Ctx.RegisterAt(petID, UnitSummon, 1, 9)
	if fs.Summons == nil {
		fs.Summons = map[int32]*SummonInstance{}
	}
	// 化烬 405（持有 5 级）的 need 是 `#k(iGrade)*4*1.5*3.4`，口径 A 下
	// `#k(iGrade)` = 灵兽等级 60 → 1224 点法力；这里法力给足 2000，否则
	// 施法被"蓝量不足"拦掉，本用例要守的收场时序就测不到了。
	fs.Summons[petID] = &SummonInstance{
		SummonID: 100003, TypeID: 3001, Grade: 60,
		HP: 5000, MaxHP: 5000, MP: 2000, MaxMP: 2000,
		Att: 5000, Spe: 300, QiangHuo: 5000,
		Skills: []string{"405"},
	}
	fs.OpOwner = map[int32]uint32{petID: 100002}
	fs.Ctx.SetSource(fs)

	// 只留一个活敌，灵兽一击清场 → 触发即时收场
	for i, e := range fs.Enemies {
		if i == len(fs.Enemies)-1 {
			continue
		}
		e.HP = 0
	}
	last := fs.Enemies[len(fs.Enemies)-1]
	last.HP, last.MaxHP = 1, 1

	drainFrames(ch, 50*time.Millisecond)
	srv.Fight().settleTurn(fs, sess, []int32{petID}, map[int32]FightCmd{
		petID: {OpID: petID, Action: "skill", SkillID: "405", Force: 2, Order: last.Order},
	})
	frames := drainFrames(ch, 300*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("灵兽清场后的施法包: %v（应只有灵兽那一条）", casts)
	if !fs.Finishing {
		t.Fatal("敌方全灭应触发即时收场")
	}
	// 收场后不应再有第二条施法包（法术/普攻都不会）。
	if len(casts) > 1 {
		t.Errorf("收场后仍发出 %d 条施法包 %v：Finishing 守卫失效", len(casts)-1, casts)
	}
}

func TestAuditFabaoAutoAfterWipe(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	for _, e := range fs.Enemies {
		e.HP = 0
	}
	srv.Fight().maybeFinishOnWipe(sess, tables)
	if !fs.Finishing {
		t.Fatal("敌方全灭应即时收场")
	}
	drainFrames(ch, 50*time.Millisecond)
	srv.Fabao().fabaoAutoCast(sess, tables)
	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("收场后法宝自动施放的 13 施法包: %v", casts)
	if len(casts) > 0 {
		t.Errorf("收场后法宝仍发出 %v：不应再发战斗包", casts)
	}
}

// TestAuditSingleTargetDeadRetargets 审查⑤：单体技目标已死时的 retarget
// 兜底 —— 确认改打的是「存活敌人」而不是空白格。
func TestAuditSingleTargetRetargets(t *testing.T) {
	srv, sess, ch, fs := auditFixture(t)
	tables := mustFightTables(t)

	heroID := int32(100002)
	sess.actor.State.Skills = []uint32{1110301} // 单体 damage
	sess.actor.State.MP = 6400

	// 打死第一个敌人，其余存活
	fs.Enemies[0].HP = 0
	deadOrder := fs.Enemies[0].Order

	drainFrames(ch, 50*time.Millisecond)
	cmd := FightCmd{OpID: heroID, Action: "skill", SkillID: "1110301", Force: 2, Order: deadOrder}
	srv.Fight().resolveOperatorCmd(sess, cmd, tables)

	frames := drainFrames(ch, 200*time.Millisecond)
	casts := castAnimations(frames)
	t.Logf("单体技目标已死 → retarget 后 13 施法包: %v", casts)
	for _, c := range casts {
		parts := strings.Split(c, ",")
		if len(parts) < 5 {
			continue
		}
		// 落点 order 应为某个存活敌人的 order，而不是尸体格位
		var dead int32
		fmtSscan(parts[4], &dead)
		if dead == deadOrder {
			t.Errorf("单体技 retarget 后落点仍是尸体格位 order=%d: %s", deadOrder, c)
		}
	}
}
