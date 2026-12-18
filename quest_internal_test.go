package fs2server

import (
	"encoding/binary"
	"testing"
	"time"
)

// quest_internal_test.go —— 斩妖任务接/交、经验升级、移动（M3/Task 7）。

func newQuestSession(t *testing.T, srv *Server) (*session, <-chan []byte) {
	t.Helper()
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100001, UMS: "tester", Name: "测试号", Icon: 10001,
		Level: 30, JIngjie: 2, School: 1,
		Exp: 0, ExpNext: ExpNextForLevel(30), SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330},
	}
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	// 498 的传送分支走 ReenterSceneFor -> lookupSession(uid)，必须把本会话
	// 登记进 byUID，否则会被判成"会话不存在"退回 494（测试要断言的正是这条路径）。
	srv.registerSession(st.UID, sess)
	return sess, ch
}

func missionPayload(taskID string) []byte {
	p := le32t(488)
	p = append(p, le32t(uint32(len(taskID)))...)
	p = append(p, []byte(taskID)...)
	return append(p, le32t(0)...)
}

func TestQuestAcceptFinishAndLevelUp(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := newQuestSession(t, srv)
	st := sess.actor.State
	// 斩妖经验按当前等级升级需求的 10% 给（1 级 = 20）：交一次不足以升级，
	// 这条断言守住「不能靠反复斩妖一步好几级」的节奏约束。
	st.Level, st.JIngjie, st.ExpNext = 1, 1, ExpNextForLevel(1)

	// 488 接斩妖任务
	srv.Quest().HandleAcceptMission(sess, missionPayload(zhanmoTask))
	if st.QuestID != zhanmoTask || st.ZhanmoNeed != 5 || st.ZhanmoKills != 0 {
		t.Fatalf("接任务状态错: %+v", st)
	}

	// 杀怪不足时交任务 -> 不完成
	srv.Quest().HandleFinishMission(sess, missionPayload(zhanmoTask))
	st = sess.actor.State
	if st.QuestID != zhanmoTask {
		t.Fatal("未杀够就交任务不应完成")
	}

	// 杀够 5 只后交任务 -> 470/469 + 经验 20（1 级的 1/10）
	st.ZhanmoKills = 5
	srv.Quest().HandleFinishMission(sess, missionPayload(zhanmoTask))
	if st.QuestID != "" || st.ZhanmoKills != 0 {
		t.Fatalf("交任务后状态未清: %+v", st)
	}
	if st.Level != 1 || st.Exp != 20 {
		t.Fatalf("1 级斩妖应只给 20 经验、不升级，实得 Lv%d exp=%d", st.Level, st.Exp)
	}
	// ch 里至少有 470/469（不严格断言顺序，防止 NPC 推送干扰）。
	// 发包是异步的，混跑整套测试时非阻塞读会漏包，所以带超时等齐。
	seen := map[uint32]bool{}
	deadline := time.After(2 * time.Second)
	for !seen[470] || !seen[469] {
		select {
		case p := <-ch:
			seen[payloadPID(p)] = true
		case <-deadline:
			t.Fatalf("交任务应发 470/469，实得 %v", seen)
		}
	}
}

func TestGrantExpMultiLevel(t *testing.T) {
	st := &PlayerState{
		UID: 1, Level: 1, JIngjie: 1, ExpNext: ExpNextForLevel(1),
		HPMax: 1000, HP: 1000, MPMax: 500, MP: 500,
		Attrs: map[string]uint64{"iAttack": 12, "iDefence": 6, "iQiangfeng": 100},
	}
	sess := &session{s: NewServer(nil), actor: &PlayerActor{UID: 1, State: st}}
	// 1→2 需 200，2→3 需 500，3→4 需 1000；共 1700，余 50。
	GrantExp(sess, 1750)
	if st.Level != 4 || st.Exp != 50 || st.ExpNext != ExpNextForLevel(4) {
		t.Fatalf("多级升级错: Lv%d exp=%d next=%d", st.Level, st.Exp, st.ExpNext)
	}
	// 每升一级：攻击/强系 +20，其余战斗属性 +5；气血上限 +200、法力上限 +100 并回满。
	if st.Attrs["iAttack"] != 12+3*20 || st.Attrs["iQiangfeng"] != 100+3*20 || st.Attrs["iDefence"] != 6+3*5 {
		t.Fatalf("升级属性成长错: %+v", st.Attrs)
	}
	if st.HPMax != 1000+3*200 || st.HP != st.HPMax || st.MPMax != 500+3*100 || st.MP != st.MPMax {
		t.Fatalf("升级血蓝成长错: hp=%d/%d mp=%d/%d", st.HP, st.HPMax, st.MP, st.MPMax)
	}
}

// TestLevelAttrsBaseZero 属性以 0 为基础按等级计算：
// 攻击/强系 20×等级，其余 5×等级；气血 200×等级、法力 100×等级。
func TestLevelAttrsBaseZero(t *testing.T) {
	a := LevelAttrs(60)
	if a["iAttack"] != 1200 || a["iQiangdi"] != 1200 || a["iQiangfeng"] != 1200 {
		t.Fatalf("60 级攻击/强系应 1200: %+v", a)
	}
	if a["iDefence"] != 300 || a["iSpeed"] != 300 || a["iMingzhong"] != 300 || a["iFashuChuantou"] != 300 {
		t.Fatalf("60 级其余属性应 300: %+v", a)
	}
	if LevelHPMax(60) != 12000 || LevelMPMax(60) != 6000 {
		t.Fatalf("60 级血蓝上限错: hp=%d mp=%d", LevelHPMax(60), LevelMPMax(60))
	}
}

// TestExpNextForLevel 升级门槛只跟等级走：平方成长，系数 100。
func TestExpNextForLevel(t *testing.T) {
	cases := map[uint32]uint32{
		0:  200,    // 0 级按 1 级兜底
		1:  200,    // 100 + 1²×100
		60: 360100, // 100 + 60²×100
		90: 810100, // 100 + 90²×100
	}
	for lv, want := range cases {
		if got := ExpNextForLevel(lv); got != want {
			t.Errorf("ExpNextForLevel(%d)=%d want=%d", lv, got, want)
		}
	}
}

// TestLevelAttrsMaxLevel 150 级硬封顶：属性按 150 计算，暴击键不参与成长，
// 四系抗性纳入成长。
func TestLevelAttrsMaxLevel(t *testing.T) {
	cases := []struct {
		level uint32
		high  uint64 // 攻击/强系
		norm  uint64 // 其余属性
		hp    uint32
		mp    uint32
	}{
		{60, 1200, 300, 12000, 6000},
		{90, 1800, 450, 18000, 9000},
		{120, 2400, 600, 24000, 12000},
		{150, 3000, 750, 30000, 15000},
		{291, 3000, 750, 30000, 15000}, // 超上限按 150 封顶
	}
	for _, tc := range cases {
		a := LevelAttrs(tc.level)
		for _, k := range []string{"iAttack", "iQiangdi", "iQiangshui", "iQiangfeng", "iQianghuo"} {
			if a[k] != tc.high {
				t.Fatalf("Lv%d %s=%d want=%d", tc.level, k, a[k], tc.high)
			}
		}
		for _, k := range []string{
			"iDefence", "iSpeed", "iMingzhong", "iFashuChuantou", "iFashuKangxing",
			"iKangdi", "iKangshui", "iKangfeng", "iKanghuo",
		} {
			if a[k] != tc.norm {
				t.Fatalf("Lv%d %s=%d want=%d", tc.level, k, a[k], tc.norm)
			}
		}
		for _, k := range []string{
			"iWuliBaojiji", "iFashuBaoji", "iWuliBaoji", "iWuliBaojidu", "iFashuBaojidu",
		} {
			if _, ok := a[k]; ok {
				t.Fatalf("Lv%d 不应包含暴击键 %s", tc.level, k)
			}
		}
		if LevelHPMax(tc.level) != tc.hp || LevelMPMax(tc.level) != tc.mp {
			t.Fatalf("Lv%d 血蓝上限错: hp=%d mp=%d", tc.level, LevelHPMax(tc.level), LevelMPMax(tc.level))
		}
	}
}

// TestGrantExpMaxLevel 149→150 正常成长；150 级后经验清零、不再升级、属性不变。
func TestGrantExpMaxLevel(t *testing.T) {
	crit := map[string]uint64{
		"iWuliBaojiji": BaseCritLevelFor(149), "iFashuBaoji": BaseCritLevelFor(149),
		"iWuliBaoji": 0, "iWuliBaojidu": 0, "iFashuBaojidu": 0,
	}
	st := &PlayerState{
		UID: 1, Level: 149, JIngjie: 5, ExpNext: ExpNextForLevel(149),
		HPMax: LevelHPMax(149), HP: 1, MPMax: LevelMPMax(149), MP: 1,
		Attrs: LevelAttrs(149),
	}
	for k, v := range crit {
		st.Attrs[k] = v
	}
	sess := &session{s: NewServer(nil), actor: &PlayerActor{UID: 1, State: st}}
	GrantExp(sess, ExpNextForLevel(149))
	if st.Level != MaxLevel || st.Exp != 0 || st.ExpNext != ExpNextForLevel(MaxLevel) {
		t.Fatalf("149→150 错: Lv%d exp=%d next=%d", st.Level, st.Exp, st.ExpNext)
	}
	if st.Attrs["iAttack"] != 3000 || st.Attrs["iDefence"] != 750 || st.Attrs["iKanghuo"] != 750 {
		t.Fatalf("150 级属性成长错: %+v", st.Attrs)
	}
	if st.HPMax != 30000 || st.HP != 30000 || st.MPMax != 15000 || st.MP != 15000 {
		t.Fatalf("150 级血蓝错: hp=%d/%d mp=%d/%d", st.HP, st.HPMax, st.MP, st.MPMax)
	}
	wantCrit := BaseCritLevelFor(150)
	for _, k := range []string{"iWuliBaojiji", "iFashuBaoji"} {
		if got := st.Attrs[k]; got != wantCrit {
			t.Fatalf("暴击键 %s 应按 150 级基础值同步为 %d，实得 %d", k, wantCrit, got)
		}
	}
	for _, k := range []string{"iWuliBaoji", "iWuliBaojidu", "iFashuBaojidu"} {
		if got := st.Attrs[k]; got != 0 {
			t.Fatalf("暴击键 %s 不应随等级成长，实得 %d", k, got)
		}
	}

	// 满级后继续给经验：等级与属性冻结，经验清零。
	before := map[string]uint64{}
	for k, v := range st.Attrs {
		before[k] = v
	}
	GrantExp(sess, 1_000_000_000)
	if st.Level != MaxLevel || st.Exp != 0 || st.ExpNext != ExpNextForLevel(MaxLevel) {
		t.Fatalf("满级后仍升级: Lv%d exp=%d next=%d", st.Level, st.Exp, st.ExpNext)
	}
	for k, v := range before {
		if st.Attrs[k] != v {
			t.Fatalf("满级后属性变化: %s %d→%d", k, v, st.Attrs[k])
		}
	}
}

// TestMoveAndGoto 见下（保留原移动用例顺序）。
func TestMoveAndGoto(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	// 只看积分口径，别让真实阻挡图参与（(100,100) 在 1002 可能是墙）
	t.Setenv("FS2_BLOCK_DIR", t.TempDir())
	resetWalkCache()
	sess, ch := newQuestSession(t, srv)
	st := sess.actor.State

	// 37 单向：payload = [pid][pathLen][方向字节...][timestamp]
	// path 是「当前寻路方向序列」（真机恒 11 步）；位移按「速度 × 包间隔」积分，
	// 方向取包内净方向。C++ 反编译权威方向表（fsrunner.exe 0xC82DE0）：
	// RIGHT(8)=(+1,0), UP(7)=(0,+1), (4)=(+1,+1)。
	// 3 步 [8,7,4] 净=(2,2)，首包无时间基准按 1s 计（6 格），但单包最多 n 步 → 3 格。
	// 净方向单位化后 ×3 → 每轴 2.12 格，截断得 (2,2) —— 斜向的**位移长度**才是 3 格。
	// 旧口径「主轴吃满 3、副轴等比例」会让 45° 的实际位移变成 4.24 格，比直走快 41%，
	// 与客户端 6 格/秒的定量速度冲突（客户端斜向是归一化的）。
	st.PosX, st.PosY = 100, 100
	p := append(le32t(37), le32t(3)...)
	p = append(p, 8, 7, 4)
	p = append(p, le32t(0)...)
	srv.Quest().HandleMove(sess, p, false)
	if st.PosX != 102 || st.PosY != 102 {
		t.Fatalf("37 时间积分推算坐标错: 期望 (102,102), 实得 (%d,%d)", st.PosX, st.PosY)
	}
	// n=1 单方向包（转向瞬间）必须忽略，否则会多算一整格 step
	st.PosX, st.PosY = 100, 100
	p = append(le32t(37), le32t(1)...)
	p = append(p, 7)
	p = append(p, le32t(0)...)
	srv.Quest().HandleMove(sess, p, false)
	if st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("n=1 单方向包不应改坐标: (%d,%d)", st.PosX, st.PosY)
	}
	select {
	case x := <-ch:
		if payloadPID(x) == 494 {
			t.Fatal("37 是单向路径报告，不应回 494")
		}
	default:
	}

	// 498 rpc_server_goto_position：客户端**只发一个 int32**。
	// 语义是「跨场景传送表的 1-based 索引」或「玩家 uid」，**不是绝对坐标**。
	// 回归防线（A19）：无论收到什么值，都**不得**改写 st.PosX/st.PosY。
	// 旧实现误按 [i32 x][i32 y] 两读，第二值越界得 0 → PosY 被写成 0。

	// ① 不可识别的值：回 494 带自己当前坐标，坐标不变。
	st.PosX, st.PosY = 100, 100
	p = append(le32t(498), le32t(999999)...)
	srv.Quest().HandleMove(sess, p, true)
	if st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("498 不应改写坐标: 期望 (100,100), 实得 (%d,%d)", st.PosX, st.PosY)
	}
	got := <-ch
	if pid := payloadPID(got); pid != 494 {
		t.Fatalf("498 应回 494，实得 %d", pid)
	}

	// ② 传送表索引：**真正切场景**（投 reenterSceneMsg 给 actor），不再回 494。
	//
	// 【回归防线】旧实现只回 494 带 dest 坐标：客户端 goto_dest 收到异场景坐标后
	// 会再走一遍 search_path，第一站又是当前场景的传送点，于是 hero 在传送点
	// 原地打转（真机 2026-12-07 12:14 飞行路过传送阵后卡死）。
	st.PosX, st.PosY = 100, 100
	srv.SceneTransport = testSceneTransport(t)
	sess.actor.In = make(chan Msg, 4)
	p = append(le32t(498), le32t(1)...)
	srv.Quest().HandleMove(sess, p, true)
	if st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("498 传送索引不应在连接 goroutine 改写坐标: (%d,%d)", st.PosX, st.PosY)
	}
	select {
	case m := <-sess.actor.In:
		rm, ok := m.(reenterSceneMsg)
		if !ok {
			t.Fatalf("498 传送索引应投 reenterSceneMsg，实得 %T", m)
		}
		if rm.sceneID != 1005 || rm.x != 35 || rm.y != 134 {
			t.Fatalf("reenterSceneMsg 应为 scene=1005 pos=(35,134)，实得 scene=%d pos=(%d,%d)",
				rm.sceneID, rm.x, rm.y)
		}
	default:
		t.Fatal("498 传送索引未投递 reenterSceneMsg")
	}
	// 传送语义下不得再回 494（回 494 会让客户端在传送点原地打转）。
	select {
	case got := <-ch:
		if pid := payloadPID(got); pid == 494 {
			t.Fatal("498 传送索引不应回 494（应改走 28 切场景）")
		}
	default:
	}

	// ③ 玩家 uid（跟随语义）：回 494 带对方的位置。
	other := &PlayerState{UID: 424242, SceneState: SceneState{SceneID: 1002, PosX: 77, PosY: 88}}
	srv.Players[424242] = other
	st.PosX, st.PosY = 100, 100
	p = append(le32t(498), le32t(424242)...)
	srv.Quest().HandleMove(sess, p, true)
	if st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("498 跟随不应改写自身坐标: (%d,%d)", st.PosX, st.PosY)
	}
	got = <-ch
	if x, y, sc := payload494(got); x != 77 || y != 88 || sc != 1002 {
		t.Fatalf("498 跟随应回对方位置(1002,77,88): 实得 scene=%d pos=(%d,%d)", sc, x, y)
	}
}

// TestApplyMovePathTimeIntegration 37 位移改为时间积分后的关键口径：
// 速度 6 格/秒 × 包间隔；dt 封顶 2 秒；单包上限 n 步；n<2 / 净 0 不算位移。
func TestApplyMovePathTimeIntegration(t *testing.T) {
	mk := func(dirs ...byte) []byte {
		p := append(le32t(37), le32t(uint32(len(dirs)))...)
		p = append(p, dirs...)
		return append(p, le32t(0)...)
	}
	right := make([]byte, 11)
	for i := range right {
		right[i] = 8 // RIGHT
	}
	walk := MoveSpeedHundredths()
	if sx, sy, ok := applyMovePath(mk(right...), time.Second, walk, true); !ok || sx != 6 || sy != 0 {
		t.Fatalf("1s 右移应 6 格: (%d,%d) ok=%v", sx, sy, ok)
	}
	if sx, _, _ := applyMovePath(mk(right...), 500*time.Millisecond, walk, true); sx != 3 {
		t.Fatalf("0.5s 右移应 3 格: %d", sx)
	}
	// dt 封顶 2 秒 → 12 格，但单包最多 n=11 步。
	if sx, _, _ := applyMovePath(mk(right...), 10*time.Second, walk, true); sx != 11 {
		t.Fatalf("dt 封顶 + n 上限应为 11 格: %d", sx)
	}
	// 净方向 0（右 + 左各一步）不算位移。
	if _, _, ok := applyMovePath(mk(8, 6), time.Second, walk, true); ok {
		t.Fatal("净方向为 0 不应产生位移")
	}
	// n=1 转向包忽略。
	if _, _, ok := applyMovePath(mk(7), time.Second, walk, true); ok {
		t.Fatal("n=1 包不应产生位移")
	}
	// 斜向归一化：净(3,2)，单包 n=3 上限缩到 3 格 → 主轴 3、副轴 2。
	if sx, sy, ok := applyMovePath(mk(4, 4, 8), time.Second, walk, true); !ok || sx != 3 || sy != 2 {
		t.Fatalf("斜向归一化错: (%d,%d) ok=%v", sx, sy, ok)
	}
}

// TestApplyMovePathFlightSpeed 守住飞行中的积分口径。
//
// 真机 bug（2026-12-07）：飞行时客户端仍在发 37 方向序列，但位移按
// get_fly_speed()（786 下发的 13/14 格/秒）推进，服务端却按走速 6 格/秒积分，
// 于是坐标越落越远（日志里每次绝对坐标上报都要修正 20~70 格）。落地时 784
// 把这份落后坐标回给客户端，客户端 char.force_to 硬拉角色过去，落点不可走就
// 卡住不能动。本用例要求：同一条路径、同样的 dt，飞行位移必须按飞行速度放大。
func TestApplyMovePathFlightSpeed(t *testing.T) {
	mk := func(dirs ...byte) []byte {
		p := append(le32t(37), le32t(uint32(len(dirs)))...)
		p = append(p, dirs...)
		return append(p, le32t(0)...)
	}
	right := make([]byte, 11)
	for i := range right {
		right[i] = 8
	}
	walk := MoveSpeedHundredths()
	fly := int32(14) // 240% × 6 格/秒，见 handlers.flyMoveSpeed
	dt := time.Second

	wx, _, ok := applyMovePath(mk(right...), dt, walk, true)
	if !ok || wx != 6 {
		t.Fatalf("地面 1s 应 6 格，实得 %d ok=%v", wx, ok)
	}
	fx, fy, ok := applyMovePath(mk(right...), dt, fly*100, false)
	if !ok || fx != 14 || fy != 0 {
		t.Fatalf("飞行 1s 应 14 格，实得 (%d,%d) ok=%v", fx, fy, ok)
	}
	if fx <= wx {
		t.Fatalf("飞行位移 %d 必须大于地面位移 %d", fx, wx)
	}
	// 飞行不再受"单包 n 步"上限约束：0.5s 走 4 步的路径，飞行应给 7 格而不是 4。
	if sx, _, _ := applyMovePath(mk(8, 8, 8, 8), 500*time.Millisecond, fly*100, false); sx != 7 {
		t.Fatalf("飞行 0.5s 应 7 格（不受 n=4 限制），实得 %d", sx)
	}
	if sx, _, _ := applyMovePath(mk(8, 8, 8, 8), 500*time.Millisecond, fly*100, true); sx != 4 {
		t.Fatalf("地面 0.5s 受 n=4 限制应为 4 格，实得 %d", sx)
	}
	// 传 0 速度必须回落到走路速度，避免调用方漏传时位移为 0。
	if sx, _, _ := applyMovePath(mk(right...), dt, 0, true); sx != 6 {
		t.Fatalf("speed01=0 应回落走速 6 格，实得 %d", sx)
	}
}

// testSceneTransport 造一张只含 1 条的传送表，索引 1 = 1001,142,21 → 1005,35,134。
func testSceneTransport(t *testing.T) *SceneTransportDataFile {
	t.Helper()
	d := &SceneTransportDataFile{}
	d.Entries = []*SceneTransportEntry{{
		Start: "1001,142,21", Dest: "1005,35,134",
		StartScene: 1001, StartX: 142, StartY: 21,
		DestScene: 1005, DestX: 35, DestY: 134,
		Type: "npc",
	}}
	return d
}

// payload494 解析 494 回包：[i32 uid][i32 scene][i32 x][i32 y]。
func payload494(p []byte) (x, y, scene int32) {
	if len(p) < 20 {
		return 0, 0, 0
	}
	rd := func(off int) int32 {
		return int32(binary.LittleEndian.Uint32(p[off : off+4]))
	}
	return rd(12), rd(16), rd(8)
}

// TestBuildShowQuestPanelWireFormat 验证 473/474 任务面板包与客户端 rpc.cfg 协议一致。
// 客户端 rpc.cfg 473/474（arg_count:7）解包 6 参：
// [str task_id][str content][i32 isleader][str name][i32 icon][i32 npcid]。
// 旧实现漏发 isleader + 字段错位（name 顶到 isleader 位），客户端 read_string 读到
// 错位长度（38.5 亿）越界崩溃（真机 14:05 铁匠铺领取任务闪退，minidump C0000005
// 网络协议错误）。修复后必须完整 6 字段且无越界。
func TestBuildShowQuestPanelWireFormat(t *testing.T) {
	taskID, name := "zhixian_zyM001", "铁匠默风"
	icon, npcID := int32(10001), int32(12345)
	for _, p := range []uint32{473, 474} {
		b := BuildShowQuestPanel(p, taskID, name, icon, npcID)
		if len(b) < 4 || binary.LittleEndian.Uint32(b[:4]) != p {
			t.Fatalf("pid=%d 包头错: %x", p, b[:4])
		}
		pos := 4
		// str task_id
		gotTask, n := readStrLE(b, pos)
		if n <= pos {
			t.Fatalf("pid=%d task_id 越界", p)
		}
		pos = n
		// str content
		content, n := readStrLE(b, pos)
		if n <= pos {
			t.Fatalf("pid=%d content 越界", p)
		}
		pos = n
		// i32 isleader（客户端未使用，占位 0）
		if pos+4 > len(b) {
			t.Fatalf("pid=%d isleader 越界", p)
		}
		isleader := int32(binary.LittleEndian.Uint32(b[pos:]))
		pos += 4
		// str name
		gotName, n := readStrLE(b, pos)
		if n <= pos {
			t.Fatalf("pid=%d name 越界", p)
		}
		pos = n
		// i32 icon
		if pos+4 > len(b) {
			t.Fatalf("pid=%d icon 越界", p)
		}
		gotIcon := int32(binary.LittleEndian.Uint32(b[pos:]))
		pos += 4
		// i32 npcid
		if pos+4 > len(b) {
			t.Fatalf("pid=%d npcid 越界", p)
		}
		gotNpc := int32(binary.LittleEndian.Uint32(b[pos:]))
		pos += 4
		if pos != len(b) {
			t.Fatalf("pid=%d 包长 %d 应 %d（尾部残留）", p, pos, len(b))
		}
		if gotTask != taskID || gotName != name || gotIcon != icon || gotNpc != npcID {
			t.Fatalf("pid=%d 字段错: task=%q name=%q icon=%d npc=%d", p, gotTask, gotName, gotIcon, gotNpc)
		}
		if isleader != 0 {
			t.Fatalf("pid=%d isleader=%d 应 0（客户端未使用占位）", p, isleader)
		}
		if content != "任务奖励如下。" {
			t.Fatalf("pid=%d content=%q 应 %q（正文不向玩家暴露 taskID）", p, content, "任务奖励如下。")
		}
	}
}

// TestZhanmoExpScalesWithLevel 斩妖经验随等级缩放（当前级升级需求的 10%），
// 不再是固定 10000：固定值在 1 级等于 50 倍升级需求，交一次就跳 3 级。
func TestZhanmoExpScalesWithLevel(t *testing.T) {
	for _, lv := range []uint32{1, 10, 37, 50} {
		want := ExpNextForLevel(lv) / 10
		if got := zhanmoExpFor(lv); got != want {
			t.Fatalf("lv=%d 斩妖经验=%d want %d", lv, got, want)
		}
	}
	if zhanmoExpFor(1) >= ExpNextForLevel(1) {
		t.Fatal("1 级斩妖一次不该顶一整级")
	}
}

// TestZhanmoDailyCapBlocksAccept 每日斩妖次数用完后不再可接，避免无限刷经验。
func TestZhanmoDailyCapBlocksAccept(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := newQuestSession(t, srv)
	st := sess.actor.State
	st.Level, st.JIngjie, st.ExpNext = 20, 1, ExpNextForLevel(20)
	AddActivityDaily(st, ActivityZhanYaoFinish, zhanmoDailyCap)
	srv.Quest().HandleAcceptMission(sess, missionPayload(zhanmoTask))
	if st.QuestID == zhanmoTask {
		t.Fatalf("每日 %d 次用完仍接上了斩妖", zhanmoDailyCap)
	}
	// 次数没用完时照常可接。
	st2 := sess.actor.State
	st2.ActivityDaily[ActivityZhanYaoFinish] = 0
	srv.Quest().HandleAcceptMission(sess, missionPayload(zhanmoTask))
	if st2.QuestID != zhanmoTask {
		t.Fatal("次数未用完时应可接斩妖")
	}
}
