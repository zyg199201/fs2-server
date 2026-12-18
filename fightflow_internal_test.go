package fs2server

import (
	"bytes"
	fightpkg "fs2server/internal/fight"
	"log"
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
		HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}, // 1110301（祭剑）：真实表内 cd=3 的单体单公式技，T4.3 CD 收尾测试用
		Skills:     []uint32{1110103, 1110203, 1110301},
		Attrs:      map[string]uint64{"iAttack": testIAttack, "iQiangdi": 120},
		QuestState: QuestState{QuestID: "zhixian_zyM001", ZhanmoKills: 0, ZhanmoNeed: 5},
	}
	st.Normalize()
	// §5.5 接入后 Normalize 会给出默认出战灵兽/法宝；既有战斗测试假设只有玩家
	// 一个操作者，默认清掉出战位保持原语义。需要验证参战单位的新测试自行赋值。
	st.FightSummonID = 0
	st.FightFabaoID = 0
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	// 收场演绎等待/回合尾节奏缓冲注入短阈值（生产 4s/0.9s/0.4s 对齐基线）：
	// 否则收场测试要等 4s、回合推进测试每回合多等 1.3s。
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	// 324 门控兜底注入短阈值：测试不发 324，下一回合靠超时兜底推进，
	// 30ms 足够 drainFrames 捕获且不拖慢套件。
	srv.DrawDoneWait = 30 * time.Millisecond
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
func mustFightTables(t *testing.T) *fightpkg.FightTables {
	t.Helper()
	tables, err := fightpkg.LoadFightTables()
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
	srv.Fight().StartFight(sess, true)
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

// fightCmdLines 收集所有同 cmd 的战斗命令（fightCmdLine 只取第一条）。
func fightCmdLines(frames [][]byte, cmd string) []string {
	out := []string{}
	for _, p := range frames {
		for _, seg := range strings.Split(fightMsgPayload(p), ";") {
			if seg == cmd || strings.HasPrefix(seg, cmd+",") {
				out = append(out, seg)
			}
		}
	}
	return out
}

// 真机修复回归：67/70 按单位单独发（宠物有自己的面板；法宝不是战斗单位，
// 走 64 添加法宝、不发 67/70、不进 66），66 里每个 op 都必须单独发一条 6 就绪帧。
func TestFightPanelsAndReadyFramesForAllOperators(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	st := sess.actor.State

	su := NewSummonInstance(77, 11011)
	su.Name = "测试灵兽"
	su.Resid = 12345
	su.Skills = []string{"9601", "not-a-number", ""} // 短 id 原样发，非数字项过滤
	su.HP, su.MaxHP, su.MP, su.MaxMP = 900, 1000, 50, 100
	st.Summons = []SummonInstance{su}
	st.FightSummonID = su.SummonID
	fa := NewFabaoInstance(104)
	fa.FabaoID = 88
	fa.Name = "黑风袋"
	st.FabaoList = []FabaoInstance{fa}
	st.FightFabaoID = fa.FabaoID

	srv.Fight().StartFight(sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)

	want67 := map[string]bool{
		"67,100002,1110103,1110203,1110301": false,
		"67,77,9601":                        false,
	}
	for _, l := range fightCmdLines(frames, "67") {
		if _, ok := want67[l]; ok {
			want67[l] = true
		}
	}
	for l, ok := range want67 {
		if !ok {
			t.Errorf("缺 67 技能帧 %q；实得 %v", l, fightCmdLines(frames, "67"))
		}
	}
	// 法宝不再是战斗单位：不应有任何 67/70/62 帧指向法宝编码 id，
	// 入场走 64 添加法宝（add_fabao.lua.dec 客户端契约）。
	panelLines := fightCmdLines(frames, "67")
	panelLines = append(panelLines, fightCmdLines(frames, "70")...)
	panelLines = append(panelLines, fightCmdLines(frames, "62")...)
	fabaoFIDStr := strconv.Itoa(int(fabaoFighterID(100002, 88)))
	for _, id := range []string{"67," + fabaoFIDStr, "70," + fabaoFIDStr, "62," + fabaoFIDStr} {
		for _, l := range panelLines {
			if strings.HasPrefix(l, id) {
				t.Errorf("法宝不应再走战士/面板通道，实得 %q", l)
			}
		}
	}
	if want64 := "64," + strconv.Itoa(int(fabaoFighterID(100002, 88))) + ",100002,104,1"; fightCmdLine(frames, "64") != want64 {
		t.Errorf("缺 64 添加法宝帧（fabao_id,owner,type_id,jingjie），期望 %q 实得 %q", want64, fightCmdLine(frames, "64"))
	}

	want70 := map[string]bool{
		"70,100002,attack,skill,defense,item,auto,escape,hold,summon,fabao,catch": false,
		"70,77,attack,skill,defense,hold":                                         false,
	}
	for _, l := range fightCmdLines(frames, "70") {
		if _, ok := want70[l]; ok {
			want70[l] = true
		}
	}
	for l, ok := range want70 {
		if !ok {
			t.Errorf("缺 70 面板帧 %q；实得 %v", l, fightCmdLines(frames, "70"))
		}
	}
	for _, l := range fightCmdLines(frames, "70") {
		for _, fld := range strings.Split(l, ",")[2:] {
			if fld != strings.ToLower(fld) || !strings.Contains(
				"|attack|skill|defense|item|auto|escape|hold|summon|fabao|catch|", "|"+fld+"|") {
				t.Errorf("70 按钮名必须是已知英文小写，实得 %q", l)
			}
		}
	}

	ops := sess.battle.turnOperators()
	if line := fightCmdLine(frames, "66"); line != BuildFightOperatorCmd(ops) {
		t.Fatalf("66 应与 turnOperators 一致，实得 %q want %q", line, BuildFightOperatorCmd(ops))
	}
	ready := fightCmdLines(frames, "6")
	// 开战发两轮 6 就绪帧（Python 帧 70-71 在 66 后、75-76 在 16,60 后）：
	// 客户端只在 16,60 后收到这批 6 才激活输入、玩家点技能才发 325。
	if len(ready) != 2*len(ops) {
		t.Fatalf("6 就绪帧应每 op 两条（66后+16,60后）：实得 %d 条 %v，66 op=%v", len(ready), ready, ops)
	}
	for _, op := range ops {
		want := "6," + strconv.Itoa(int(op))
		count := 0
		for _, l := range ready {
			if l == want {
				count++
			}
		}
		if count != 2 {
			t.Errorf("op %d 应恰好两条 6 就绪帧（一轮 66 后、一轮 16,60 后），实得 %d 条", op, count)
		}
	}
}

// T1.2 接线守卫：325 走 parseFightCmd 严格解析（设计 §3.1）——
// 畸形包（空包/旧 i32 数组格式/白名单外 cmd/截断字符串）一律解析失败即 return，
// 不发战斗帧、不掉血、不推进回合；合法新格式包仍走现有伤害流程。
func TestHandleFightCmd_MalformedIgnored(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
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
		turn := sess.battle.Turn.Load()
		srv.Login().handleLogin(sess, 325, p)
		frames := drainFrames(ch, 50*time.Millisecond)
		if n := countCmd(frames, "20"); n != 0 {
			t.Fatalf("畸形包 #%d 不应触发战斗帧，实得 %d 个 20", i, n)
		}
		if sess.battle.Enemies[0].HP != before || sess.battle.Turn.Load() != turn {
			t.Fatalf("畸形包 #%d 不应改变战斗状态", i)
		}
	}
	// 对照：合法新格式包仍触发施法命令流（force=2 打敌方，FighterAt 寻址口径）
	srv.Login().handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("合法新格式包应触发 1 个 20，实得 %d", n)
	}
}

func TestFightStartAndTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)

	srv.Fight().StartFight(sess, true)
	if sess.battle == nil || !sess.battle.Active || sess.battle.Turn.Load() != 1 {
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
	if !srv.Login().handleLogin(sess, 325, p) {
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
	if sess.battle.Turn.Load() != 2 {
		t.Fatalf("回合应推进到 2，实得 %d", sess.battle.Turn.Load())
	}
}

func TestFightKillAndZhadoCount(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	// 一击必杀（force=2 打敌方）
	sess.battle.Enemies[0].HP = 1
	p := buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13")
	srv.Login().handleLogin(sess, 325, p)
	frames := drainFrames(ch, 80*time.Millisecond)

	if sess.battle.Active {
		t.Fatal("全灭后战斗应结束")
	}
	if sess.actor.State.ZhanmoKills != 1 {
		t.Fatalf("斩妖计数应为 1，实得 %d", sess.actor.State.ZhanmoKills)
	}
	assertFightEndSignal(t, frames, "胜利")
	st := sess.actor.State
	if st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
		t.Fatalf("战后坐标未恢复: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
}

// assertFightEndSignal 收场包断言（2026-12-15 用户口径：演绎播完才回原坐标）。
//
// 收场只发 61「战斗结束」：客户端把它排进演绎队列尾，can_execute_end 闸门等
// 离场/倒地特效与飘字播完才拆场。绝不能同时/改用「战斗立即结束」——它是硬拆场
// （_really_end 直接清命令队列，截断演绎），两者同时发还会二次 _really_end 崩客户端。
func assertFightEndSignal(t *testing.T, frames [][]byte, wantWord string) {
	t.Helper()
	got := ""
	for _, f := range frames {
		s := fightMsgPayload(f)
		if strings.Contains(s, "战斗立即结束") {
			t.Errorf("收场不应再发「战斗立即结束」（绕过演绎闸门的硬拆场）: %q", s)
		}
		if strings.Contains(s, "战斗结束") {
			got = s
		}
	}
	if got == "" {
		t.Fatal("未收到 61「战斗结束」收场包")
	}
	if wantWord != "" && !strings.Contains(got, wantWord) {
		t.Errorf("收场结果词应为 %q，实得 %q", wantWord, got)
	}
}

// T0.2（设计 §3.4）：胜利/失败/逃跑三路径统一 FinishFight 收场口径——
// 只发 61「战斗结束」（UTF-8，走客户端演绎闸门，不再发硬拆场的「战斗立即结束」）；
// 回满血蓝、回原场景；仅胜利且斩妖战计数（设计 §3.2：逃跑不记斩妖）。
func TestFinishFightUnifiedEnding(t *testing.T) {
	startFight := func(t *testing.T) (*Server, *session, <-chan []byte) {
		t.Helper()
		srv := NewServer(nil)
		srv.DisableNPCPush = true
		sess, ch := fightSession(t, srv)
		srv.Fight().StartFight(sess, true)
		drainFrames(ch, 50*time.Millisecond)
		return srv, sess, ch
	}
	assertEnding := func(t *testing.T, sess *session, frames [][]byte, win bool) {
		t.Helper()
		want := "失败"
		if win {
			want = "胜利"
		}
		assertFightEndSignal(t, frames, want)
		st := sess.actor.State
		if st.HP != st.HPMax || st.MP != st.MPMax {
			t.Fatalf("战后应回满血蓝: hp=%d/%d mp=%d/%d", st.HP, st.HPMax, st.MP, st.MPMax)
		}
		if st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
			t.Fatalf("战后坐标未恢复: scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
		}
		wantKills := int32(1)
		if !win {
			wantKills = 0
		}
		if st.ZhanmoKills != wantKills {
			t.Fatalf("斩妖计数应为 %d（仅胜利且斩妖战计数），实得 %d", wantKills, st.ZhanmoKills)
		}
		if sess.battle.Active {
			t.Fatal("收场后战斗应置为结束")
		}
	}

	// 逃跑 / 失败：共用同一收场，不记斩妖
	for _, why := range []string{"逃跑", "失败"} {
		srv, sess, ch := startFight(t)
		sess.actor.State.HP, sess.actor.State.MP = 100, 1
		srv.Fight().FinishFight(sess.battle, sess, false)
		frames := drainFrames(ch, 80*time.Millisecond)
		assertEnding(t, sess, frames, false)
		// 幂等：Finishing 已置位，二次调用不再发收场包
		n := len(drainFrames(ch, 30*time.Millisecond))
		srv.Fight().FinishFight(sess.battle, sess, false)
		if n2 := len(drainFrames(ch, 30*time.Millisecond)); n2 != n {
			t.Fatalf("%s 路径 Finishing 幂等失效: 二次调用多发 %d 帧", why, n2-n)
		}
	}

	// 胜利：同样口径 + 计斩妖
	srv, sess, ch := startFight(t)
	sess.actor.State.HP, sess.actor.State.MP = 100, 1
	srv.Fight().FinishFight(sess.battle, sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)
	assertEnding(t, sess, frames, true)
}

func TestFightSeqGuardBlocksBadTurn(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, false) // 6 怪，不会一回合全灭
	drainFrames(ch, 50*time.Millisecond)

	p := buildFightPayload(int32(sess.actor.State.UID), "skill", "1110103", "2", "13")
	srv.Login().handleLogin(sess, 325, p)
	frames1 := drainFrames(ch, 100*time.Millisecond)
	srv.Login().handleLogin(sess, 325, p)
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
	srv.Fight().StartFight(sess, true) // 斩妖战单怪，单条敌方施法消息
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	uid := int32(sess.actor.State.UID)
	dmgMin := int32(float64(fightEnemyATK) * enemyDmgMin) // 450
	dmgMax := int32(float64(fightEnemyATK) * enemyDmgMax) // 550

	// 基线：无标志全额浮动伤害 [450, 550]
	hp0 := sess.battle.primaryHP()
	srv.Fight().enemyTurn(sess, tables)
	if lost := hp0 - sess.battle.primaryHP(); lost < dmgMin || lost > dmgMax {
		t.Fatalf("无防御标志伤害应为 [%d,%d]，实得 %d", dmgMin, dmgMax, hp0-sess.battle.primaryHP())
	}

	// 防御：置标志后每怪伤害各自减半 [225, 275]
	soloPlayerForTest(sess.battle).HP = hp0
	sess.battle.Ctx.SetFlag(uid, FlagDefending)
	srv.Fight().enemyTurn(sess, tables)
	if lost := hp0 - sess.battle.primaryHP(); lost < dmgMin/2 || lost > dmgMax/2 {
		t.Fatalf("防御后每怪伤害应各自减半 [%d,%d]，实得 %d", dmgMin/2, dmgMax/2, hp0-sess.battle.primaryHP())
	}
	if !sess.battle.Ctx.HasFlag(uid, FlagDefending) {
		t.Fatal("enemyTurn 不应清除防御标志（回合收尾归 settleTurn）")
	}
}

// TestEnemyTurnIndependentCasts 敌方逐怪独立出手（T4.2，设计 §3.3，任务验证项①）：
// 普通遇敌 5 怪（其中 2 个法系，用户 2026-12-03 指定）每只活怪独立一条 7…8
// （casterID 各异——"敌方只有一人动作"根因守卫），每条都走 compareWithPlan
// oracle 回环；物理怪伤害落在 500×(0.9~1.1)，法系怪按法术技能结算。
func TestEnemyTurnIndependentCasts(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, false) // 5 怪（2 个法系）
	drainFrames(ch, 50*time.Millisecond)
	tables := mustFightTables(t)
	hp0 := sess.battle.primaryHP()

	// 直接调敌方回合：返回值即下发计划，与帧序一一对应
	plans := srv.Fight().enemyTurn(sess, tables)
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
		// 物理怪伤害落在 500×[0.9,1.1]；法系怪按法术技能结算（断言计划技能
		// id 与敌人配置一致且伤害 > 0）。
		dmg := -plan.Groups[0].Rows[0].Value
		if e := sess.battle.Enemies[i]; e.SkillID != "" {
			if plan.SkillID != e.SkillID {
				t.Fatalf("第 %d 只法系怪计划技能应为 %s，实得 %s", i, e.SkillID, plan.SkillID)
			}
			if dmg <= 0 {
				t.Fatalf("第 %d 只法系怪伤害应 > 0，实得 %d", i, dmg)
			}
		} else if dmg < int32(float64(fightEnemyATK)*enemyDmgMin) || dmg > int32(float64(fightEnemyATK)*enemyDmgMax) {
			t.Fatalf("第 %d 只怪伤害 %d 超出 [450,550]", i, dmg)
		}
	}
	if len(casters) != len(plans) {
		t.Fatalf("敌方施法 casterID 应互异，实得 %d 个唯一值：%v", len(casters), casters)
	}
	// 落库口径：玩家承伤 = 各怪伤害之和
	if lost := hp0 - sess.battle.primaryHP(); lost <= 0 {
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
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	sess.battle.Ctx.SetFlag(uid, FlagDefending)

	srv.Login().handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	if n := countCmd(frames, "20"); n != 1 {
		t.Fatalf("普攻回合应有 1 个 20，实得 %d", n)
	}
	// T4.2 口径：每怪伤害各自减半，浮动区间 [225, 275]
	lost := int32(sess.actor.State.HPMax) - sess.battle.primaryHP()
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
// Python stub 同口径：escape → 直接结束战斗）。收到 61「战斗结束,失败」、
// 不受敌方反击伤害、斩妖不计数、回合不推进。
func TestFightEscapeFinishesFight(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)
	uid := int32(sess.actor.State.UID)
	sess.battle.Ctx.SetFlag(uid, FlagEscapeRequested)

	srv.Login().handleLogin(sess, 325, buildFightPayload(int32(sess.actor.State.UID), "attack", "attack", "2", "13"))
	frames := drainFrames(ch, 80*time.Millisecond)
	assertFightEndSignal(t, frames, "")
	if sess.battle.Active || !sess.battle.Finishing {
		t.Fatalf("收场后 Active 应为 false、Finishing 应为 true，实得 (%v,%v)",
			sess.battle.Active, sess.battle.Finishing)
	}
	if sess.battle.primaryHP() != int32(sess.actor.State.HPMax) {
		t.Fatalf("逃跑收场应回满血且不受敌方反击，实得 PlayerHP=%d", sess.battle.primaryHP())
	}
	if sess.actor.State.ZhanmoKills != 0 {
		t.Fatalf("逃跑不记斩妖，实得 %d", sess.actor.State.ZhanmoKills)
	}
	if sess.battle.Turn.Load() != 1 {
		t.Fatalf("逃跑收场不推进回合，实得 Turn=%d", sess.battle.Turn.Load())
	}
}

// TestStartFightRegistersSummonFabao §5.5 开战接入：出战灵兽/法宝按存档 id
// 登记为 UnitSummon/UnitFabao（force=1、英雄之后连续站位），灵兽走 62、
// 法宝走 64 添加法宝（客户端契约：法宝不是战士）；15 初始气血只发灵兽；
// 66 可操作列表只含玩家+灵兽（法宝从不出 op=法宝 的 325）。
// 法宝 fighter_id 用实例 id + 偏移编码（T7 C3）。
func TestStartFightRegistersSummonFabao(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	st := sess.actor.State

	su := NewSummonInstance(77, 11011)
	su.Name = "测试灵兽"
	su.Resid = 12345
	su.HP, su.MaxHP, su.MP, su.MaxMP = 900, 1000, 50, 100
	su.Att = 250
	// 本用例只验「战斗取实例 Att」，清空技能库避免「技能收集奖励」的常驻
	// 加攻（431 +117）混进来；收集奖励另由 TestSummonCollect* 覆盖。
	su.SkillLib = nil
	su.Skills = []string{"6455", "not-a-number", ""}
	st.Summons = []SummonInstance{su}
	st.FightSummonID = su.SummonID
	fa := NewFabaoInstance(104)
	fa.FabaoID = 88
	fa.Name = "黑风袋"
	fa.Props[1] = 300 // iAttack
	fa.Props[5] = 120 // iQianghuo
	st.FabaoList = []FabaoInstance{fa}
	st.FightFabaoID = fa.FabaoID

	srv.Fight().StartFight(sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)
	ctx := sess.battle.Ctx

	if ut, ok := ctx.UnitOf(77); !ok || ut != UnitSummon {
		t.Fatalf("出战灵兽应登记为 UnitSummon，实得 (%v,%v)", ut, ok)
	}
	fabaoID := fabaoFighterID(100002, 88)
	if ut, ok := ctx.UnitOf(fabaoID); !ok || ut != UnitFabao {
		t.Fatalf("出战法宝应登记为 UnitFabao（编码 id=%d），实得 (%v,%v)", fabaoID, ut, ok)
	}
	if id, ok := ctx.FighterAt(1, fightSummonOrder); !ok || id != 77 {
		t.Fatalf("FighterAt(1,%d) 应为灵兽 77，实得 (%d,%v)", fightSummonOrder, id, ok)
	}
	if id, ok := ctx.FighterAt(1, fightFabaoOrder); !ok || id != fabaoID {
		t.Fatalf("FighterAt(1,%d) 应为法宝 %d，实得 (%d,%v)", fightFabaoOrder, fabaoID, id, ok)
	}
	// 斩妖战 1 敌 + 玩家 + 灵兽 = 3 条 62（法宝走 64，不再冒充战士）
	if n := countCmd(frames, "62"); n != 3 {
		t.Fatalf("62 添加战士应为 敌+玩家+灵兽 共 3 条，实得 %d", n)
	}
	// 站位对齐 Python：宠物 order=3（玩家正前方）。法宝不再出现在 62 里。
	foundSummon62 := false
	for _, f := range frames {
		p := fightMsgPayload(f)
		if strings.Contains(p, "62,77,测试灵兽,1,3,12345") {
			foundSummon62 = true
		}
		if strings.Contains(p, "62,"+strconv.Itoa(int(fabaoFighterID(100002, 88)))) {
			t.Fatalf("法宝不应再走 62 添加战士，实得 %s", p)
		}
	}
	if !foundSummon62 {
		t.Fatalf("62 帧缺灵兽条目 %q", "62,77,测试灵兽,1,3,12345")
	}
	// 64 添加法宝（fabao_id,owner_id,type_id,jingjie；add_fabao.lua.dec 契约）
	if want64 := "64," + strconv.Itoa(int(fabaoFighterID(100002, 88))) + ",100002,104,1"; fightCmdLine(frames, "64") != want64 {
		t.Fatalf("缺 64 添加法宝帧，期望 %q 实得 %q", want64, fightCmdLine(frames, "64"))
	}
	// 15 初始气血：灵兽取实例 HP/MaxHP/MP/MaxMP，法宝用固定 1/1。
	initPayload := ""
	for _, f := range frames {
		if p := fightMsgPayload(f); strings.Contains(p, "15,77,iHpMax") {
			initPayload = p
			break
		}
	}
	for _, want := range []string{
		"15,77,iHpMax,1000", "15,77,iHp,900", "15,77,iHpPercent,90",
		"15,77,iMpMax,100", "15,77,iMp,50", "15,77,iMpPercent,50",
	} {
		if !strings.Contains(initPayload, want) {
			t.Fatalf("15 初始气血帧缺 %q：%s", want, initPayload)
		}
	}
	// 法宝不是战斗单位：15 对未知 fighter_id 是客户端静默 no-op，服务端不发。
	for _, f := range frames {
		if p := fightMsgPayload(f); strings.Contains(p, "15,"+strconv.Itoa(int(fabaoFighterID(100002, 88)))) {
			t.Fatalf("法宝不应再发 15 属性帧，实得 %s", p)
		}
	}
	// 66：玩家 + 灵兽（法宝从不出 op=法宝 的 325，进了 66 只会每回合等 30s 超时）。
	if line := fightCmdLine(frames, "66"); line != "66,100002,77" {
		t.Fatalf("66 可操作列表应为 [66,玩家,灵兽]，实得 %q", line)
	}

	// UnitStateSource 实例属性/技能表（设计 §5.5）
	if atk, ok := ctx.AttrOf(77, "iAttack"); !ok || atk != 250 {
		t.Fatalf("灵兽 iAttack 应取实例 Att=250，实得 (%d,%v)", atk, ok)
	}
	if hp, maxHP, ok := ctx.HPInfoOf(77); !ok || hp != 900 || maxHP != 1000 {
		t.Fatalf("灵兽血量应为 900/1000，实得 (%d,%d,%v)", hp, maxHP, ok)
	}
	if ids, ok := ctx.SkillsOf(77); !ok || len(ids) != 1 || ids[0] != 6455 {
		t.Fatalf("灵兽技能表应跳过非数字项只留 6455，实得 (%v,%v)", ids, ok)
	}
	if ids, ok := ctx.SkillsOf(fabaoID); !ok || len(ids) != 4 || ids[0] != 1810401 {
		t.Fatalf("法宝技能表应取 info_fabao_config 的 skill1..4，实得 (%v,%v)", ids, ok)
	}
}

// TestDefaultSummonFabaoEndToEnd 默认档（Normalize 生成的灵兽1+法宝1，HP/ID
// 全不手动塞）端到端守卫 T7 三个 Critical + 12-02 客户端契约修正：
//   - C1：灵兽有初始血 → 进 66 → summonHandler 真实路径可达；
//   - C2'：法宝不再进 66（客户端从不出 op=法宝 的 325；法宝走 64 入场，
//     施法由玩家点法宝按钮发 cmd="fabao"，op=玩家 uid）；
//   - C3：灵兽/法宝同实例 id=1 时 fighter_id 编码隔离 → 属性源各读各的
//     （HP 100 vs 1），不会被互相覆盖。
//
// 325 走真实 handleLogin→HandleFightCmd（含 operatorInTurn 前置校验 + 现网
// pid 头格式）；玩家+灵兽两条指令集齐后 settleTurn 结算，法宝编码 id 的 325
// 必须被拒（无 6 熄角标、无施法帧）。
func TestDefaultSummonFabaoEndToEnd(t *testing.T) {
	// 收口日志：法宝路径绝不能再出现"未接入"（旧 skillHandler 的错误分支）。
	var logs bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldWriter)

	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100002, UMS: "tester", Name: "战士", Icon: 10001,
		Level: 60, HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}, Skills: []uint32{1110103},
		Attrs: map[string]uint64{"iAttack": testIAttack},
	}
	st.Normalize() // 默认档：灵兽 1 + 法宝 1，出战位与血蓝全由 Normalize 生成
	// 只补战斗属性，使灵兽普攻的伤害可断言；HP/实例 id 仍是 Normalize 原值。
	st.Summons[0].Att = 250
	// 同上：清技能库，隔离「技能收集奖励」的常驻加攻。
	st.Summons[0].SkillLib = nil

	// 灵兽实例 id 口径 = uid*100+pos（Python 基线 stub_login.py:8061；客户端
	// summon_list 以 summid 为键，1 会与保留实体冲突导致面板点不开）。
	wantSummonID := st.UID*100 + 1
	if len(st.Summons) != 1 || st.Summons[0].SummonID != wantSummonID || st.FightSummonID != wantSummonID ||
		len(st.FabaoList) != 1 || st.FabaoList[0].FabaoID != 1 || st.FightFabaoID != 1 {
		t.Fatalf("默认档应灵兽1+法宝1且均出战，实得 summon=%+v fightSummon=%d fabao=%+v fightFabao=%d",
			st.Summons, st.FightSummonID, st.FabaoList, st.FightFabaoID)
	}
	if st.Summons[0].HP <= 0 || st.Summons[0].MaxHP <= 0 {
		t.Fatalf("C1：Normalize 生成的灵兽应带初始血，实得 %d/%d", st.Summons[0].HP, st.Summons[0].MaxHP)
	}
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	t.Cleanup(func() {
		if sess.battle != nil {
			sess.battle.killTurnTimer()
		}
	})

	srv.Fight().StartFight(sess, true)
	frames := drainFrames(ch, 80*time.Millisecond)
	ctx := sess.battle.Ctx

	// ---- 62/64：force=1 的灵兽必须独立成 62 战士（C3），法宝必须走 64 ----
	summon62, fabao64 := "", ""
	for _, f := range frames {
		for _, seg := range strings.Split(fightMsgPayload(f), ";") {
			fld := strings.Split(seg, ",")
			if len(fld) < 5 {
				continue
			}
			if fld[0] == "62" && len(fld) >= 6 && fld[3] == "1" && fld[4] == strconv.Itoa(int(fightSummonOrder)) {
				summon62 = seg
			}
			if fld[0] == "64" {
				fabao64 = seg
			}
			if fld[0] == "62" && strings.HasPrefix(seg, "62,"+strconv.Itoa(int(fabaoFighterID(100002, 1)))) {
				t.Fatalf("法宝不应再走 62 添加战士（真机'法宝当宠物入场'根因），实得 %q", seg)
			}
		}
	}
	if !strings.HasPrefix(summon62, "62,"+strconv.Itoa(int(wantSummonID))+",") {
		t.Fatalf("C3：62 应有灵兽实例 id=%d 的 force=1 单位，实得 %q", wantSummonID, summon62)
	}
	// 64 添加法宝：fabao_id=编码 id、owner=玩家、type_id=101、jingjie=1
	if fabao64 != "64,"+strconv.Itoa(int(fabaoFighterID(100002, 1)))+",100002,101,1" {
		t.Fatalf("C2'：法宝入场应为 64 添加法宝帧，实得 %q", fabao64)
	}
	fabaoFighter := fabaoFighterID(100002, 1)
	if ut, ok := ctx.UnitOf(int32(wantSummonID)); !ok || ut != UnitSummon {
		t.Fatalf("C3：灵兽 id=%d 应登记 UnitSummon，实得 (%v,%v)", wantSummonID, ut, ok)
	}
	if ut, ok := ctx.UnitOf(fabaoFighter); !ok || ut != UnitFabao {
		t.Fatalf("C3：法宝编码 id=%d 应登记 UnitFabao，实得 (%v,%v)", fabaoFighter, ut, ok)
	}
	if id, ok := ctx.FighterAt(1, fightFabaoOrder); !ok || id != fabaoFighter {
		t.Fatalf("C3：FighterAt(1,%d) 应寻址法宝 %d，实得 (%d,%v)", fightFabaoOrder, fabaoFighter, id, ok)
	}
	// 属性源各读各的：灵兽 HP=初始 100，法宝 HP=固定 1；若仍按实例 id 查，
	// 法宝会被读成灵兽的 100 血（旧的 id 互相覆盖症状）。
	if hp, maxHP, ok := ctx.HPInfoOf(int32(wantSummonID)); !ok || hp != int32(st.Summons[0].HP) || maxHP != int32(st.Summons[0].MaxHP) {
		t.Fatalf("C1：灵兽血量应取实例 %d/%d，实得 (%d,%d,%v)",
			st.Summons[0].HP, st.Summons[0].MaxHP, hp, maxHP, ok)
	}
	if hp, maxHP, ok := ctx.HPInfoOf(fabaoFighter); !ok || hp != 1 || maxHP != 1 {
		t.Fatalf("C3：法宝血量应独立为 1/1，实得 (%d,%d,%v)", hp, maxHP, ok)
	}

	// ---- 66：玩家 + 灵兽 op（法宝不是操作者），且每个字段都是已登记单位 ----
	line66 := fightCmdLine(frames, "66")
	want66 := "66,100002," + strconv.Itoa(int(wantSummonID))
	if line66 != want66 {
		t.Fatalf("66 可操作列表应为 %q（玩家+灵兽，法宝不进 66），实得 %q", want66, line66)
	}
	for _, field := range strings.Split(line66, ",")[1:] {
		id, err := strconv.ParseInt(field, 10, 32)
		if err != nil {
			t.Fatalf("66 字段 %q 非 fighter_id: %v", field, err)
		}
		if _, ok := ctx.UnitOf(int32(id)); !ok {
			t.Fatalf("66 字段 %q 不是已登记单位（客户端会拿到幽灵 op）", field)
		}
	}

	// ---- 真实 325 入口：逐条 handleLogin（→ HandleFightCmd → operatorInTurn）----
	logs.Reset() // 清掉开战日志，只留三条 325 结算期产出，避免误判
	send := func(op int32, cmd, skill, force, order string) []string {
		srv.Login().handleLogin(sess, 325, buildFightPayload(op, cmd, skill, force, order))
		fs := drainFrames(ch, 30*time.Millisecond)
		out := make([]string, 0, len(fs))
		for _, f := range fs {
			out = append(out, fightMsgPayload(f))
		}
		return out
	}
	playerFrames := send(int32(st.UID), "attack", "attack", "2", "13") // 玩家普攻
	summonFrames := send(int32(wantSummonID), "summon", "", "2", "13") // 灵兽普攻（无 SkillID）
	// 客户端契约守卫：op=法宝编码 id 的 325 必须被拒（客户端从不出这种包）；
	// 玩家 cmd="fabao"（真实施法入口）当前由 skillHandler 走 defense 兜底，
	// 待法宝资料包（1098/1099）上线后接入真实施法。
	fabaoOpFrames := send(fabaoFighter, "fabao", "1810101", "2", "13")
	playerFabaoFrames := send(int32(st.UID), "fabao", "1810101", "2", "13")
	cmdPayloads := append(append(playerFrames, summonFrames...), fabaoOpFrames...)
	cmdPayloads = append(cmdPayloads, playerFabaoFrames...)
	all := strings.Join(cmdPayloads, "\n")

	// 玩家/灵兽两条 6,op 熄角标齐 → 两条 325 全部通过 opInList 前置校验（C1）
	for _, op := range []string{"6,100002", "6," + strconv.Itoa(int(wantSummonID))} {
		found := false
		for _, p := range cmdPayloads {
			for _, seg := range strings.Split(p, ";") {
				if seg == op {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("325 op=%s 未通过 HandleFightCmd 列表校验（缺 6,op 熄角标）", op)
		}
	}
	// op=法宝编码 id 的 325：无 6 熄角标（被 opInList 拒绝）
	if strings.Contains(strings.Join(fabaoOpFrames, "\n"), "6,"+strconv.Itoa(int(fabaoFighter))) {
		t.Fatalf("op=法宝 的 325 不应通过列表校验（法宝不是操作者）")
	}

	// 灵兽产出有效 CastPlan：caster=1、skill=1110101、伤害按 Att=250 落库。
	if !strings.Contains(all, "13,"+strconv.Itoa(int(wantSummonID))+",1110101,2,13") {
		t.Fatalf("灵兽普攻未走真实 325 产出施法流（C1 未修通）")
	}
	if !strings.Contains(all, "4,299999,-250") {
		t.Fatalf("灵兽普攻应按实例 Att=250 落 4 伤害行")
	}
	// 法宝编码 id 的 325 与玩家 cmd="fabao" 都不应产出法宝施法流（C2'）。
	// 法宝真实施法（玩家 cmd="fabao" → fabaoCastHandler）待 1098/1099 法宝
	// 资料包上线后接入；当前口径：不 crash、不施法、按 defense 兜底。
	fabaoAll := strings.Join(append(fabaoOpFrames, playerFabaoFrames...), "\n")
	if strings.Contains(fabaoAll, "13,"+strconv.Itoa(int(fabaoFighter))+",1810101") {
		t.Fatalf("法宝不应再经 op=法宝 的 325 施法（旧协议已废）\nPAYLOADS:\n%s", fabaoAll)
	}
	for _, bad := range []string{"未接入", "无 handler", "未登记单位类型", "组流失败", "序列守卫失败"} {
		if strings.Contains(logs.String(), bad) {
			t.Fatalf("法宝路径不应报 %q，日志: %s", bad, logs.String())
		}
	}
}

// TestCastableSkillIDs 真机修复回归（2026-12-02：67 把全门派 29 个技能混发）：
// 过滤管道对齐基线 castable_skill_list——①剔被动/触发技 ②按当前装备系
// （前 3 位）③每组只留最高级 ④升序。玉虚宫 depart=11 → 系 151。
func TestCastableSkillIDs(t *testing.T) {
	st := &PlayerState{
		School: 5, Depart: 11,
		Skills: []uint32{
			1510103, // 系 151 主动（组 15101 最高级）
			1510101, // 同组低级 → 应被组内去重
			1510502, // 瞬息风雷（Passive）→ 剔
			1510201, // 火种（触发技：cd=0 且无耗蓝）→ 剔
			1510902, // 夜焰（系 151 主动）
			1520102, // 日月逆行（系 152，当前系外）→ 剔
			1530901, // 幸运（Passive）→ 剔
		},
	}
	got := castableSkillIDs(st)
	if len(got) != 2 || got[0] != 1510103 || got[1] != 1510902 {
		t.Fatalf("应得 [1510103 1510902]（剔被动/触发/系外/组内低级），实得 %v", got)
	}
	// depart 0 → 回退默认 11（同样 151 系）
	st.Depart = 0
	if got := castableSkillIDs(st); len(got) != 2 {
		t.Fatalf("depart=0 应回退默认系 11，实得 %v", got)
	}
}

// TestNormalizeSummonPosOneBased 真机修复回归（灵兽栏点不开）：客户端
// summon_main_panel.init 用 insert_item(pos-1) 插行，pos=0 → insert_item(-1)
// 把初始化打断。Pos 必须 1 基（基线 "pos": _k+1）。
func TestNormalizeSummonPosOneBased(t *testing.T) {
	st := &PlayerState{}
	st.Summons = []SummonInstance{
		{SummonID: 1, TypeID: 11011}, // 老档 0 基残留：Pos 缺省 0
		{SummonID: 2, TypeID: 11011, Pos: 2},
	}
	st.Normalize()
	if st.Summons[0].Pos != 1 {
		t.Fatalf("Pos=0 老档应钳回 1，实得 %d", st.Summons[0].Pos)
	}
	if st.Summons[1].Pos != 2 {
		t.Fatalf("合法 Pos 不应改动，实得 %d", st.Summons[1].Pos)
	}
}

// TestFinishFightDelayedEnding 收场演绎等待回归（2026-12-02 报告"最后一回合
// 还没演绎动作直接退出战斗" + 2026-12-15 口径"演绎播完才回原坐标"）：FinishFight
// 后 61「战斗结束」不再同步发出——服务端状态（回满血蓝/坐标）同步写，客户端可见
// 的收场包延迟 FinishDelay（生产 4s，对齐基线 stub_login.py _finish_fight），
// 客户端收到 61 后自己等离场/倒地演绎播完才拆场，回场帧排在暂停窗口之后，
// 所以演绎期间不会切坐标。
func TestFinishFightDelayedEnding(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv) // 夹具已注入 srv.FinishDelay=1ms
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	srv.Fight().FinishFight(sess.battle, sess, false)
	// 服务端状态同步写：不等待演绎
	st := sess.actor.State
	if st.HP != st.HPMax || st.SceneID != 1002 {
		t.Fatalf("战后状态应同步恢复: hp=%d scene=%d", st.HP, st.SceneID)
	}
	// 延迟后收到收场包（夹具 1ms 延迟 + 30ms 窗口足够）
	time.Sleep(30 * time.Millisecond)
	assertFightEndSignal(t, drainFrames(ch, 80*time.Millisecond), "失败")
}
