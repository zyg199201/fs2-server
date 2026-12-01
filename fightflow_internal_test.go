package fs2server

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// fightflow_internal_test.go —— 战斗四入口白盒测试（M4/Task 9）。

func fightSession(t *testing.T, srv *Server) (*session, <-chan []byte) {
	t.Helper()
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100002, UMS: "tester", Name: "战士", Icon: 10001,
		Level: 60, JIngjie: 3, School: 1,
		HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400,
		SceneID: 1002, PosX: 483, PosY: 330,
		// 1110301（祭剑）：真实表内 cd=3 的单体单公式技，T4.3 CD 收尾测试用
		Skills:  []uint32{1110103, 1110203, 1110301},
		Attrs:   map[string]uint64{"iAttack": testIAttack, "iQiangdi": 120},
		QuestID: "zhixian_zyM001", ZhanmoKills: 0, ZhanmoNeed: 5,
	}
	st.Normalize()
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	// 测试收尾断链残余 30s 超时定时器：否则测试进程存活期间它会继续驱动
	// 闲置战斗逐回合结算，占住 server 级发送锁卡死后续测试。
	t.Cleanup(func() {
		if sess.battle != nil {
			sess.battle.killTurnTimer()
		}
	})
	return sess, ch
}

func drainFrames(ch <-chan []byte, wait time.Duration) [][]byte {
	out := [][]byte{}
	for {
		select {
		case p := <-ch:
			out = append(out, p)
		case <-time.After(wait):
			return out
		}
	}
}

// fightMsgPayload 从 321 帧里解出命令流字符串。
func fightMsgPayload(p []byte) string {
	if len(p) < 8 || payloadPID(p) != 321 {
		return ""
	}
	n := uint32(p[4]) | uint32(p[5])<<8 | uint32(p[6])<<16 | uint32(p[7])<<24
	if int(n)+8 > len(p) {
		return ""
	}
	return string(p[8 : 8+n])
}

func countCmd(frames [][]byte, cmd string) int {
	n := 0
	for _, p := range frames {
		s := fightMsgPayload(p)
		if s == "" {
			continue
		}
		for _, seg := range strings.Split(s, ";") {
			if seg == cmd || strings.HasPrefix(seg, cmd+",") {
				n++
			}
		}
	}
	return n
}

// mustFightTables 加载战斗客户端资源表（composer 白名单校验用），失败即 Fatal。
func mustFightTables(t *testing.T) *FightTables {
	t.Helper()
	tables, err := LoadFightTables()
	if err != nil {
		t.Fatalf("加载战斗资源表失败: %v", err)
	}
	return tables
}

// fightCmdLine 取以 cmd 开头的那条战斗命令的完整字符串。
func fightCmdLine(frames [][]byte, cmd string) string {
	for _, p := range frames {
		s := fightMsgPayload(p)
		for _, seg := range strings.Split(s, ";") {
			if seg == cmd || strings.HasPrefix(seg, cmd+",") {
				return seg
			}
		}
	}
	return ""
}

// 战斗面板 ??? 根因守卫：67 必须 [67, uid, skill...]；
// 70 必须是英文操作名 [70, uid, "attack","skill",...]，客户端据此查本地文本。
func TestFightPanelCommands(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)

	uid := "100002"
	line67 := fightCmdLine(frames, "67")
	if !strings.HasPrefix(line67, "67,"+uid+",") {
		t.Fatalf("67 技能列表应为 [67,uid,skill...]，实得 %q", line67)
	}
	line70 := fightCmdLine(frames, "70")
	for _, op := range []string{"attack", "skill", "defense", "item", "auto", "escape", "hold"} {
		if !strings.Contains(line70, op) {
			t.Fatalf("70 操作面板缺 %q（客户端显示 ???）：%q", op, line70)
		}
	}
	line66 := fightCmdLine(frames, "66")
	if line66 != "66,"+uid {
		t.Fatalf("66 可操作列表应为 [66,uid]（准备完毕是独立 6 命令），实得 %q", line66)
	}
	// 客户端契约（fight_protocol.lua.dec「可操作列表」分支）：66 逗号分割后
	// 每个字段都必须是已登记 fighter_id，混入其它数字（如准备完毕的 6）
	// 会产生该 id 的幽灵单位。
	registered := map[string]bool{uid: true}
	for _, e := range sess.battle.Enemies {
		registered[strconv.FormatUint(uint64(e.ID), 10)] = true
	}
	for _, f := range strings.Split(line66, ",")[1:] {
		if !registered[f] {
			t.Fatalf("66 字段 %q 不是已登记 fighter_id：%q", f, line66)
		}
	}
	if fightCmdLine(frames, "6") != "6,"+uid {
		t.Fatal("准备完毕应作为独立 6 命令发给玩家（缺失则「准备中…」角标永不消失）")
	}
}

// T1.2 接线守卫：325 走 parseFightCmd 严格解析（设计 §3.1）——
// 畸形包（空包/旧 i32 数组格式/白名单外 cmd/截断字符串）一律解析失败即 return，
// 不发战斗帧、不掉血、不推进回合；合法新格式包仍走现有伤害流程。
func TestHandleFightCmd_MalformedIgnored(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	trunc := []byte{4, 0, 0, 0, 'a'} // skill_id 声称 4 字节只给 1 字节
	malformed := [][]byte{
		nil,                                   // 空包
		append(le32t(325), le32t(1110103)...), // 旧 i32 数组格式
		append(le32t(325), strLE("run")...),   // 白名单外 cmd
		append(append(le32t(325), strLE("attack")...), trunc...), // skill_id 截断
	}
	for i, p := range malformed {
		before := sess.battle.Enemies[0].HP
		turn := sess.battle.Turn
		srv.handleLogin(sess, 325, p)
		frames := drainFrames(ch, 50*time.Millisecond)
		if n := countCmd(frames, "20"); n != 0 {
			t.Fatalf("畸形包 #%d 不应触发战斗帧，实得 %d 个 20", i, n)
		}
		if sess.battle.Enemies[0].HP != before || sess.battle.Turn != turn {
			t.Fatalf("畸形包 #%d 不应改变战斗状态", i)
		}
	}
	// 对照：合法新格式包仍触发施法命令流（force=2 打敌方，FighterAt 寻址口径）
	srv.handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("合法新格式包应触发 1 个 20，实得 %d", n)
	}
}

func TestFightStartAndTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)

	srv.StartFight(sess, true)
	if sess.battle == nil || !sess.battle.Active || sess.battle.Turn != 1 {
		t.Fatalf("开战状态错: %+v", sess.battle)
	}
	if len(sess.battle.Enemies) != 1 {
		t.Fatalf("斩妖战斗应只有 1 只怪，实得 %d", len(sess.battle.Enemies))
	}
	frames := drainFrames(ch, 80*time.Millisecond)
	if len(frames) < 8 {
		t.Fatalf("开战帧太少: %d", len(frames))
	}
	if n := countCmd(frames, "19"); n != 1 {
		t.Fatalf("19 回合开始出现 %d 次，期望 1", n)
	}
	if n := countCmd(frames, "18"); n != 1 {
		t.Fatalf("18 当前回合出现 %d 次，期望 1", n)
	}
	foundGoal := false
	for _, p := range frames {
		s := fightMsgPayload(p)
		if strings.HasPrefix(s, "65,") && strings.Contains(s, "斩妖怪") {
			foundGoal = true
		}
	}
	if !foundGoal {
		t.Fatal("65 战斗目的应含中文「击杀斩妖怪」且 UTF-8 编码")
	}

	// 325 指令（设计 §2.1 新格式）：[i32 opID][str cmd][str skill][str force][str order]
	// force=2 打敌方（FighterAt 寻址口径：1=我方 2=敌方，T4.2 内核起严格校验）
	p := buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13")
	if !srv.handleLogin(sess, 325, p) {
		t.Fatal("325 应由登录链路处理")
	}
	frames2 := drainFrames(ch, 80*time.Millisecond)
	if len(frames2) == 0 {
		t.Fatal("325 后应有战斗命令流帧")
	}
	if n := countCmd(frames2, "20"); n != 1 {
		t.Fatalf("本回合 20 出现 %d 次，期望 1", n)
	}
	hp := sess.battle.Enemies[0].HP
	if hp >= fightEnemyHP {
		t.Fatalf("怪物未掉血: hp=%d", hp)
	}
	if sess.battle.Turn != 2 {
		t.Fatalf("回合应推进到 2，实得 %d", sess.battle.Turn)
	}
}

func TestFightKillAndZhadoCount(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	// 一击必杀（force=2 打敌方）
	sess.battle.Enemies[0].HP = 1
	p := buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13")
	srv.handleLogin(sess, 325, p)
	frames := drainFrames(ch, 80*time.Millisecond)

	if sess.battle.Active {
		t.Fatal("全灭后战斗应结束")
	}
	if sess.actor.State.ZhanmoKills != 1 {
		t.Fatalf("斩妖计数应为 1，实得 %d", sess.actor.State.ZhanmoKills)
	}
	foundEnd := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), "战斗立即结束") {
			foundEnd = true
		}
	}
	if !foundEnd {
		t.Fatal("应发 UTF-8 的「战斗立即结束」")
	}
	if countCmd(frames, "61") > 0 {
		t.Fatal("61 与「战斗立即结束」互斥，不应同时发")
	}
	st := sess.actor.State
	if st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
		t.Fatalf("战后坐标未恢复: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
}

// T0.2（设计 §3.4）：胜利/失败/逃跑三路径统一 FinishFight 收场口径——
// 只发「战斗立即结束」(UTF-8) 不发 61（互斥，_really_end 二次执行崩客户端）；
// 回满血蓝、回原场景；仅胜利且斩妖战计数（设计 §3.2：逃跑不记斩妖）。
func TestFinishFightUnifiedEnding(t *testing.T) {
	startFight := func(t *testing.T) (*Server, *session, <-chan []byte) {
		t.Helper()
		srv := NewServer(nil)
		srv.DisableNPCPush = true
		sess, ch := fightSession(t, srv)
		srv.StartFight(sess, true)
		drainFrames(ch, 50*time.Millisecond)
		return srv, sess, ch
	}
	assertEnding := func(t *testing.T, sess *session, frames [][]byte, win bool) {
		t.Helper()
		foundEnd := false
		for _, f := range frames {
			if strings.Contains(fightMsgPayload(f), "战斗立即结束") {
				foundEnd = true
			}
		}
		if !foundEnd {
			t.Fatal("应发 UTF-8 的「战斗立即结束」")
		}
		if countCmd(frames, "61") > 0 {
			t.Fatal("61 与「战斗立即结束」互斥，不应同时发")
		}
		st := sess.actor.State
		if st.HP != st.HPMax || st.MP != st.MPMax {
			t.Fatalf("战后应回满血蓝: hp=%d/%d mp=%d/%d", st.HP, st.HPMax, st.MP, st.MPMax)
		}
		if st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
			t.Fatalf("战后坐标未恢复: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
		}
		want := int32(1)
		if !win {
			want = 0
		}
		if st.ZhanmoKills != want {
			t.Fatalf("斩妖计数应为 %d（仅胜利且斩妖战计数），实得 %d", want, st.ZhanmoKills)
		}
		if sess.battle.Active {
			t.Fatal("收场后战斗应置为结束")
		}
	}

	// 逃跑 / 失败：共用同一收场，不记斩妖
	for _, why := range []string{"逃跑", "失败"} {
		srv, sess, ch := startFight(t)
		sess.actor.State.HP, sess.actor.State.MP = 100, 1
		srv.FinishFight(sess, false)
		frames := drainFrames(ch, 80*time.Millisecond)
		assertEnding(t, sess, frames, false)
		// 幂等：Finishing 已置位，二次调用不再发收场包
		n := len(drainFrames(ch, 30*time.Millisecond))
		srv.FinishFight(sess, false)
		if n2 := len(drainFrames(ch, 30*time.Millisecond)); n2 != n {
			t.Fatalf("%s 路径 Finishing 幂等失效: 二次调用多发 %d 帧", why, n2-n)
		}
	}

	// 胜利：同样口径 + 计斩妖
	srv, sess, ch := startFight(t)
	sess.actor.State.HP, sess.actor.State.MP = 100, 1
	srv.FinishFight(sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)
	assertEnding(t, sess, frames, true)
}

func TestFightSeqGuardBlocksBadTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, false) // 6 怪，不会一回合全灭
	drainFrames(ch, 50*time.Millisecond)

	p := buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13")
	srv.handleLogin(sess, 325, p)
	frames1 := drainFrames(ch, 100*time.Millisecond)
	srv.handleLogin(sess, 325, p)
	frames := append(frames1, drainFrames(ch, 100*time.Millisecond)...)
	if n := countCmd(frames, "20"); n != 2 {
		t.Fatalf("两回合应有 2 个 20，实得 %d", n)
	}
	if n := countCmd(frames, "19"); n != 2 {
		t.Fatalf("两回合应有 2 个 19（每回合一次），实得 %d", n)
	}
}

// ---------- defense/escape 最小接线（T3.4，设计 §3.2）----------
// 注：HandleFightCmd 接入 handler 注册表属 T4.2 回合引擎；以下集成测试按
// 任务口径「手动置 Flag 后走真实路径」验证消费端行为（enemyTurn 减半、
// 逃跑标记→FinishFight），handler 层产出物由 fighthandler_internal_test.go 覆盖。

// TestEnemyTurnDefenseHalving 防御免伤（设计 §3.2：敌方伤害减半，T4.2 口径：
// 每怪伤害各自减半）：enemyTurn 读 FlagDefending；标志本身不被 enemyTurn 清除
// （回合收尾清除归 settleTurn）。斩妖战单怪，基础伤害 = fightEnemyATK×
// (0.9~1.1 浮动)，浮动断言用区间。
func TestEnemyTurnDefenseHalving(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true) // 斩妖战单怪，单条敌方施法消息
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	dmgMin := int32(float64(fightEnemyATK) * enemyDmgMin) // 450
	dmgMax := int32(float64(fightEnemyATK) * enemyDmgMax) // 550

	// 基线：无标志全额浮动伤害 [450, 550]
	hp0 := sess.battle.PlayerHP
	srv.enemyTurn(sess, tables)
	if lost := hp0 - sess.battle.PlayerHP; lost < dmgMin || lost > dmgMax {
		t.Fatalf("无防御标志伤害应为 [%d,%d]，实得 %d", dmgMin, dmgMax, hp0-sess.battle.PlayerHP)
	}

	// 防御：置标志后每怪伤害各自减半 [225, 275]
	sess.battle.PlayerHP = hp0
	sess.battle.Ctx.SetFlag(uid, FlagDefending)
	srv.enemyTurn(sess, tables)
	if lost := hp0 - sess.battle.PlayerHP; lost < dmgMin/2 || lost > dmgMax/2 {
		t.Fatalf("防御后每怪伤害应各自减半 [%d,%d]，实得 %d", dmgMin/2, dmgMax/2, hp0-sess.battle.PlayerHP)
	}
	if !sess.battle.Ctx.HasFlag(uid, FlagDefending) {
		t.Fatal("enemyTurn 不应清除防御标志（回合收尾归 settleTurn）")
	}
}

// TestEnemyTurnIndependentCasts 敌方逐怪独立出手（T4.2，设计 §3.3，任务验证项①）：
// 6 怪战斗每只活怪独立一条 7…8（casterID 各异——"敌方只有一人动作"根因守卫），
// 每条都走 compareWithPlan oracle 回环；逐怪伤害各自落在 500×(0.9~1.1)。
func TestEnemyTurnIndependentCasts(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, false) // 6 怪
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	hp0 := sess.battle.PlayerHP

	// 直接调敌方回合：返回值即下发计划，与帧序一一对应
	plans := srv.enemyTurn(sess, tables)
	frames := drainFrames(ch, 120*time.Millisecond)
	if len(plans) != len(sess.battle.Enemies) {
		t.Fatalf("每只活怪应独立下发一条 7…8（%d 只），实得 %d 条",
			len(sess.battle.Enemies), len(plans))
	}
	if len(frames) != len(plans) {
		t.Fatalf("敌方帧数应与计划数一致，实得 %d 帧 / %d 计划", len(frames), len(plans))
	}
	casters := map[int32]bool{}
	for i, plan := range plans {
		casters[plan.CasterID] = true
		// casterID = 怪 eid，逐条互异
		if plan.CasterID != sess.battle.Enemies[i].ID {
			t.Fatalf("第 %d 条计划 casterID 应为怪 %d，实得 %d", i, sess.battle.Enemies[i].ID, plan.CasterID)
		}
		// oracle 回环：真实串行化帧解码后与计划意图逐项比对
		if err := compareWithPlan(plan, fightMsgPayload(frames[i])); err != nil {
			t.Fatalf("第 %d 条敌方施法回环比对失败: %v", i, err)
		}
		// 逐怪伤害独立落在 [450, 550]
		dmg := -plan.Groups[0].Rows[0].Value
		if dmg < int32(float64(fightEnemyATK)*enemyDmgMin) || dmg > int32(float64(fightEnemyATK)*enemyDmgMax) {
			t.Fatalf("第 %d 只怪伤害 %d 超出 [450,550]", i, dmg)
		}
	}
	if len(casters) != len(plans) {
		t.Fatalf("敌方施法 casterID 应互异，实得 %d 个唯一值：%v", len(casters), casters)
	}
	// 落库口径：玩家承伤 = 各怪伤害之和
	if lost := hp0 - sess.battle.PlayerHP; lost <= 0 {
		t.Fatalf("敌方逐怪出手应累计扣玩家血，实得 %d", lost)
	}
}

// TestFightDefenseClearedNextTurn 防御标志回合收尾清除（设计 §3.2"回合收尾清除"）：
// 走 HandleFightCmd 真实路径，本回合敌方反击减半（浮动区间断言），
// 下一回合开始前标志已清。
func TestFightDefenseClearedNextTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	sess.battle.Ctx.SetFlag(uid, FlagDefending)

	srv.handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("普攻回合应有 1 个 20，实得 %d", n)
	}
	// T4.2 口径：每怪伤害各自减半，浮动区间 [225, 275]
	lost := int32(sess.actor.State.HPMax) - sess.battle.PlayerHP
	dmgMin := int32(float64(fightEnemyATK)*enemyDmgMin) / 2 // 225
	dmgMax := int32(float64(fightEnemyATK)*enemyDmgMax) / 2 // 275
	if lost < dmgMin || lost > dmgMax {
		t.Fatalf("本回合敌方反击应各自减半落 [%d,%d]，实得扣 %d", dmgMin, dmgMax, lost)
	}
	if sess.battle.Ctx.HasFlag(uid, FlagDefending) {
		t.Fatal("回合推进后防御标志应已清除，否则减伤常驻")
	}
}

// TestFightEscapeFinishesFight 逃跑最小接线（T3.4）：FlagEscapeRequested →
// 敌方反击前直接 FinishFight(false)（设计 §3.2"直接收场回城"、§3.4 不记斩妖；
// Python stub 同口径：escape → 直接结束战斗）。收到「战斗立即结束」、
// 不受敌方反击伤害、斩妖不计数、回合不推进。
func TestFightEscapeFinishesFight(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	sess.battle.Ctx.SetFlag(uid, FlagEscapeRequested)

	srv.handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	foundEnd := false
	for _, f := range frames {
		if strings.Contains(fightMsgPayload(f), "战斗立即结束") {
			foundEnd = true
		}
	}
	if !foundEnd {
		t.Fatal("逃跑应触发 FinishFight：缺「战斗立即结束」收场包")
	}
	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("收场后 Active 应为 false、Finishing 应为 true，实得 (%v,%v)",
			sess.battle.Active, sess.battle.Finishing)
	}
	if sess.battle.PlayerHP != int32(sess.actor.State.HPMax) {
		t.Fatalf("逃跑收场应回满血且不受敌方反击，实得 PlayerHP=%d", sess.battle.PlayerHP)
	}
	if sess.actor.State.ZhanmoKills != 0 {
		t.Fatalf("逃跑不记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	if sess.battle.Turn != 1 {
		t.Fatalf("逃跑收场不推进回合，实得 Turn=%d", sess.battle.Turn)
	}
}
