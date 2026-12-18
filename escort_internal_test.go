package fs2server

// escort_internal_test.go —— 灵隐护送玩法（2026-12-09）。
//
// 覆盖：跨天归一、四档经验、接受/刷新/召唤的校验与写状态、到点完成、
// 第 2 次赏金只加一次、不覆盖 QuestID、星灵任务线、1482 帧字段。

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func newEscortTestState(level uint32) *PlayerState {
	return &PlayerState{
		UID: 100001, UMS: "tester", Name: "护送测试", Icon: 10001,
		Level: level, JIngjie: JingjieByLevel(level), School: 1,
		ExpNext: ExpNextForLevel(level), SceneState: SceneState{SceneID: 1002, PosX: 548, PosY: 182}, // 先归一到今天，避免 NormalizeEscort 把测试刚接的任务当跨天清掉。
		EscortState: EscortState{
			EscortDate:        escortToday(),
			EscortFreeRefresh: EscortFreeRefreshDefault,
		},
	}
}

func newEscortSession(t *testing.T, st *PlayerState) (*session, <-chan []byte) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: st.UID, State: st}
	return sess, ch
}

func escortPayload(fid uint32, args ...uint32) []byte {
	p := le32t(fid)
	for _, a := range args {
		p = append(p, le32t(a)...)
	}
	return p
}

// escortFinishPayload 构造 489 交任务：[str task_id][i32 npcid]。
func escortFinishPayload(taskID string) []byte {
	p := le32t(489)
	p = append(p, le32t(uint32(len(taskID)))...)
	p = append(p, []byte(taskID)...)
	return append(p, le32t(0)...)
}

// collectPIDs 用 drainFrames 等一小段时间再收：sendPacket 的写盘是异步的，
// 直接 select+default 会在发送 goroutine 还没写完时提前返回，全量测试时
// 偶发“发了 1480 但没收到”的假失败。
func collectPIDs(ch <-chan []byte, want int) map[uint32]bool {
	frames := drainFrames(ch, 100*time.Millisecond)
	seen := map[uint32]bool{}
	for _, p := range frames {
		seen[payloadPID(p)] = true
	}
	return seen
}

func TestEscortNormalizeDailyReset(t *testing.T) {
	st := newEscortTestState(28)
	st.EscortDate = "2000-01-01"
	st.EscortDone = 2
	st.EscortFreeRefresh = 0
	st.EscortTaskID = "cg_hslvM001"
	st.EscortKind = 1
	st.EscortEndScene = 1001
	st.LiliangDate = "2000-01-01"
	st.LiliangToday = 15
	st.LiliangTotal = 30

	NormalizeEscort(st)
	if st.EscortDate != escortToday() {
		t.Fatalf("跨天日期未更新: %q", st.EscortDate)
	}
	if st.EscortDone != 0 || st.EscortFreeRefresh != EscortFreeRefreshDefault {
		t.Fatalf("跨天次数未重置: done=%d free=%d", st.EscortDone, st.EscortFreeRefresh)
	}
	if st.EscortTaskID != "" || st.EscortKind != 0 || st.EscortEndScene != 0 {
		t.Fatalf("跨天未清任务: %+v", st)
	}
	if st.LiliangToday != 0 || st.LiliangTotal != 30 {
		t.Fatalf("赏金口径错: today=%d total=%d", st.LiliangToday, st.LiliangTotal)
	}
}

func TestEscortSnapshotExp(t *testing.T) {
	st := newEscortTestState(28)
	st.EscortIndex = 0
	cur, sel, _, _, left, total, exps := escortSnapshot(st)
	if len(exps) != 4 {
		t.Fatalf("经验数组长度 %d", len(exps))
	}
	want := []int32{51025, 43175, 35325, 27475} // 65/55/45/35% of 78500
	for i := range want {
		if exps[i] != want[i] {
			t.Fatalf("exps[%d]=%d want %d（all=%v）", i, exps[i], want[i], exps)
		}
	}
	if cur != want[0] || sel != 0 {
		t.Fatalf("cur=%d sel=%d", cur, sel)
	}
	if left != 2 || total != 2 {
		t.Fatalf("次数口径 left=%d total=%d", left, total)
	}
}

func TestEscortAcceptGuards(t *testing.T) {
	// 等级不足
	st := newEscortTestState(27)
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	if st.EscortTaskID != "" {
		t.Fatal("等级不足不应接任务")
	}

	// 次数用完
	st = newEscortTestState(28)
	st.EscortDone = EscortDailyMax
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	if st.EscortTaskID != "" {
		t.Fatal("次数用完不应接任务")
	}

	// 已有任务
	st = newEscortTestState(28)
	st.EscortTaskID = "cg_hslvM001"
	st.EscortKind = 1
	st.EscortEndScene = 1001
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	if st.EscortTaskID != "cg_hslvM001" {
		t.Fatal("已有任务时不应改任务")
	}
}

func TestEscortAcceptWritesTask(t *testing.T) {
	st := newEscortTestState(28)
	sess, ch := newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 3)) // 客户端第 3 项=紫：千年美狐小唯
	if st.EscortTaskID != "cg_hsziM001" || st.EscortKind != 1 || st.EscortEndScene != 1007 {
		t.Fatalf("接任务状态错: task=%q kind=%d scene=%d", st.EscortTaskID, st.EscortKind, st.EscortEndScene)
	}
	if st.EscortIndex != 1 {
		t.Fatalf("选中索引应保留 1，实得 %d", st.EscortIndex)
	}
	seen := collectPIDs(ch, 10)
	for _, pid := range []uint32{467, 482, 1480} {
		if !seen[pid] {
			t.Fatalf("接任务应发 %d，实得 %v", pid, seen)
		}
	}
}

func TestEscortRefreshFreeAndStone(t *testing.T) {
	// 免费刷新
	st := newEscortTestState(28)
	st.EscortFreeRefresh = 1
	st.EscortIndex = 0
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortRefresh(sess, escortPayload(1486, 1))
	if st.EscortFreeRefresh != 0 {
		t.Fatalf("免费次数应 -1，实得 %d", st.EscortFreeRefresh)
	}
	if st.EscortIndex == 0 {
		t.Fatal("刷新应换一个档位（随机不等于旧值）")
	}

	// 免费次数为 0 时不能白刷
	st = newEscortTestState(28)
	st.EscortFreeRefresh = 0
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortRefresh(sess, escortPayload(1486, 1))
	if st.EscortFreeRefresh != 0 || st.EscortIndex != 0 {
		t.Fatal("免费次数为 0 时不应刷新")
	}

	// 相生石刷新
	st = newEscortTestState(28)
	st.EscortFreeRefresh = 0
	st.EscortIndex = 0
	st.BagStacks = []BagStack{{InstID: 1, CType: EscortStoneType, Amount: 1, Slot: 1}}
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortRefresh(sess, escortPayload(1486, 0))
	var left uint32
	for _, s := range st.BagStacks {
		if s.CType == EscortStoneType {
			left += s.Amount
		}
	}
	if left != 0 {
		t.Fatalf("相生石应扣 1，剩余 %d", left)
	}
	if st.EscortIndex == 0 {
		t.Fatal("相生石刷新应换档位")
	}

	// 相生石不足
	st = newEscortTestState(28)
	st.EscortFreeRefresh = 0
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortRefresh(sess, escortPayload(1486, 0))
	if st.EscortIndex != 0 {
		t.Fatal("相生石不足不应刷新")
	}
}

func TestEscortCallOrange(t *testing.T) {
	st := newEscortTestState(28)
	st.Yuanbao = 5
	st.EscortIndex = 3
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortCallOrange(sess, escortPayload(1485, 4))
	if st.Yuanbao != 3 {
		t.Fatalf("应扣 2 元宝，实得 %d", st.Yuanbao)
	}
	if st.EscortIndex != 0 {
		t.Fatalf("召唤后应选中橙色档 0，实得 %d", st.EscortIndex)
	}

	// 元宝不足
	st = newEscortTestState(28)
	st.Yuanbao = 1
	st.EscortIndex = 3
	sess, _ = newEscortSession(t, st)
	sess.s.escort().HandleEscortCallOrange(sess, escortPayload(1485, 4))
	if st.Yuanbao != 1 || st.EscortIndex != 3 {
		t.Fatal("元宝不足不应扣费/改档")
	}
}

func TestEscortFinishBeforeArriveRejected(t *testing.T) {
	st := newEscortTestState(28)
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 4)) // 橙 → 崇城 1011
	if st.EscortTaskID != "cg_hschengM001" {
		t.Fatalf("接橙档失败: %+v", st)
	}
	// 还在西岐 1002，直接发 489 不应结算。
	sess.s.Quest().HandleFinishMission(sess, escortFinishPayload("cg_hschengM001"))
	if st.EscortTaskID == "" || st.Exp != 0 || st.EscortDone != 0 {
		t.Fatalf("未到达不应结算: task=%q exp=%d done=%d", st.EscortTaskID, st.Exp, st.EscortDone)
	}
}

func TestEscortTrackInfoHasSceneAndCoords(t *testing.T) {
	st := newEscortTestState(28)
	st.EscortTaskID = "cg_hschengM001"
	st.EscortKind = 1

	// 阶段 1：还在西岐，先指向本地图的崇城入口（同场景走路，不瞬移）。
	desc, lines, target, place := escortTrackInfo(st)
	if place != "崇城入口" || target.SceneID != 1002 || target.X != 320 || target.Y != 397 {
		t.Fatalf("阶段1追踪目标错: place=%q target=%+v", place, target)
	}
	if !strings.Contains(desc, "崇城入口") || !strings.Contains(lines[0], "LookNpc,0,1002,320,397") {
		t.Fatalf("阶段1文案/链接错: desc=%q lines=%v", desc, lines)
	}

	// 阶段 2：已在崇城，指向目的地坐标 (202,325)。
	st.SceneID = 1011
	desc, lines, target, place = escortTrackInfo(st)
	if place != "崇城" || target.SceneID != 1011 || target.X != 202 || target.Y != 325 {
		t.Fatalf("阶段2追踪目标错: place=%q target=%+v", place, target)
	}
	if !strings.Contains(desc, "崇城（202,325）") || !strings.Contains(lines[0], "LookNpc,0,1011,202,325") {
		t.Fatalf("阶段2文案/链接错: desc=%q lines=%v", desc, lines)
	}
}

// TestEscortDestLinkFormat 锁住追踪链接的富文本格式。
//
// 客户端 task_on_click_event 按 "," 切 click_id，click[1]=="LookNpc" 时取
// click[3]/[4]/[5] 当 scene/x/y 去 look_npc 自动寻路，所以：
//   - 逗号分隔的字段顺序必须是 npc_id,scene,x,y,task_id；
//   - 结尾必须是 "#c()#n"（`#c()` 闭合链接、`#n` 复位 `#cffdc6400` 颜色）。
//     写成 "#c()#c()" 会漏掉颜色复位，追踪栏该行后面的文字继承高亮色。
//
// 对照官方任务表 data/info/mission/cg_chiyou.lua：
//
//	前往#cffdc6400#c(LookNpc,0,1009,191,121,cg_chiyouM001)黄花山(191,121)#c()#n
func TestEscortDestLinkFormat(t *testing.T) {
	link := escortDestLink("cg_hschengM001", 1011, 202, 325, "崇城")
	want := "#cffdc6400#c(LookNpc,0,1011,202,325,cg_hschengM001)崇城（202,325）#c()#n"
	if link != want {
		t.Fatalf("链接格式错:\n got=%q\nwant=%q", link, want)
	}
	if !strings.HasSuffix(link, "#c()#n") {
		t.Fatalf("链接必须以 #c()#n 结尾，实得 %q", link)
	}
	// 括号内字段顺序：npc_id,scene,x,y,task_id（客户端取 [3][4][5] 当坐标）。
	inner := link[strings.Index(link, "(")+1 : strings.Index(link, ")")]
	fields := strings.Split(inner, ",")
	if len(fields) != 6 || fields[0] != "LookNpc" {
		t.Fatalf("链接字段数/首字段错: %v", fields)
	}
	if fields[2] != "1011" || fields[3] != "202" || fields[4] != "325" {
		t.Fatalf("链接坐标字段错: %v", fields)
	}
}

func TestEscortCompleteAndLiliang(t *testing.T) {
	st := newEscortTestState(28)
	sess, ch := newEscortSession(t, st)

	// 第一次：绿档（安阳 1001）
	st.EscortIndex = 3
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	if st.EscortTaskID != "cg_hslvM001" || st.EscortEndScene != 1001 {
		t.Fatalf("接受绿档失败: %+v", st)
	}
	st.SceneID = 1001
	sess.s.escort().EscortOnSceneEntered(st, sess)
	// 进入目的地只切追踪；走到坐标附近才弹 474。
	if st.EscortArrived {
		t.Fatal("刚进图不应算到达")
	}
	st.PosX, st.PosY = 100, 100
	sess.s.escort().EscortCheckArrive(st, sess)
	if !st.EscortArrived {
		t.Fatal("走到目的地坐标应标记 EscortArrived")
	}
	if st.EscortTaskID == "" {
		t.Fatal("到点只应弹交任务面板，不应清任务")
	}
	if seen := collectPIDs(ch, 30); !seen[474] {
		t.Fatalf("到达应发 474 交任务面板，实得 %v", seen)
	}
	sess.s.Quest().HandleFinishMission(sess, escortFinishPayload("cg_hslvM001"))
	if st.EscortTaskID != "" {
		t.Fatal("提交后任务未清")
	}
	if st.EscortDone != 1 {
		t.Fatalf("完成次数应为 1，实得 %d", st.EscortDone)
	}
	if st.Exp != 27475 {
		t.Fatalf("绿档经验应为 27475，实得 %d", st.Exp)
	}
	if st.LiliangToday != 0 {
		t.Fatalf("第 1 次不应发赏金，实得 %d", st.LiliangToday)
	}
	seen := collectPIDs(ch, 30)
	if !seen[470] || !seen[469] {
		t.Fatalf("完成应发 470/469，实得 %v", seen)
	}

	// 第二次：再完成一次，第 2 次给 15 赏金
	st.SceneID = 1002
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	st.SceneID = 1001
	sess.s.escort().EscortOnSceneEntered(st, sess)
	st.PosX, st.PosY = 100, 100
	sess.s.escort().EscortCheckArrive(st, sess)
	sess.s.Quest().HandleFinishMission(sess, escortFinishPayload("cg_hslvM001"))
	if st.EscortDone != 2 {
		t.Fatalf("完成次数应为 2，实得 %d", st.EscortDone)
	}
	if st.LiliangToday != 15 || st.LiliangTotal != 15 {
		t.Fatalf("第 2 次应发 15 赏金，实得 today=%d total=%d", st.LiliangToday, st.LiliangTotal)
	}

	// 第 3 次不接受（次数用完），防止重复发赏金
	st.SceneID = 1002
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 1))
	if st.EscortTaskID != "" {
		t.Fatal("次数用完仍能接任务")
	}
	if st.LiliangToday != 15 {
		t.Fatalf("不应重复发赏金，实得 %d", st.LiliangToday)
	}
}

func TestEscortDoesNotTouchQuestID(t *testing.T) {
	st := newEscortTestState(28)
	st.QuestID = zhanmoTask
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortAccept(sess, escortPayload(1483, 4))
	if st.QuestID != zhanmoTask {
		t.Fatalf("接护送不应覆盖 QuestID，实得 %q", st.QuestID)
	}
	st.SceneID = 1011
	sess.s.escort().EscortOnSceneEntered(st, sess)
	st.PosX, st.PosY = 202, 325
	sess.s.escort().EscortCheckArrive(st, sess)
	sess.s.Quest().HandleFinishMission(sess, escortFinishPayload("cg_hschengM001"))
	if st.QuestID != zhanmoTask {
		t.Fatalf("完成护送不应覆盖 QuestID，实得 %q", st.QuestID)
	}
}

func TestEscortXgshAcceptComplete(t *testing.T) {
	st := newEscortTestState(28)
	sess, _ := newEscortSession(t, st)
	sess.s.escort().HandleEscortXgshAccept(sess)
	if st.EscortTaskID != EscortXgshTask || st.EscortKind != 2 || st.EscortEndScene != EscortXgshScene {
		t.Fatalf("星灵接取状态错: %+v", st)
	}
	st.SceneID = EscortXgshScene
	sess.s.escort().EscortOnSceneEntered(st, sess)
	st.PosX, st.PosY = EscortXgshX, EscortXgshY
	sess.s.escort().EscortCheckArrive(st, sess)
	if !st.EscortArrived || st.EscortTaskID == "" {
		t.Fatal("星灵到点应标记 Arrived 并保留任务，等 474 提交")
	}
	sess.s.Quest().HandleFinishMission(sess, escortFinishPayload(EscortXgshTask))
	if st.EscortTaskID != "" {
		t.Fatal("星灵提交后任务未清")
	}
	if st.EscortDone != 0 {
		t.Fatalf("星灵不应占每日护送次数，实得 done=%d", st.EscortDone)
	}
	if st.Exp != 35325 {
		t.Fatalf("星灵经验应为 35325，实得 %d", st.Exp)
	}
	if st.Yuanbao < uint64(EscortXgshGainMin) || st.Yuanbao > uint64(EscortXgshGainMax) {
		t.Fatalf("星灵元宝应在 %d..%d，实得 %d", EscortXgshGainMin, EscortXgshGainMax, st.Yuanbao)
	}
}

func TestBuildEscortFlushInfo(t *testing.T) {
	p := BuildEscortFlushInfo(11, 2, 3, 4, 5, []int32{7, 8, 9, 10})
	// 线上格式：[pid 4][5×i32=20][len 4][4×i32=16] = 44。
	// rpc.cfg 1482 的 arg_count=7 含一个隐式调用者，线上只有 5 个 int + 数组；
	// 多发一个 int（cur_exp）会被客户端当成数组长度，导致读包越界崩溃。
	if len(p) != 44 {
		t.Fatalf("1482 长度 %d want 44", len(p))
	}
	if payloadPID(p) != 1482 {
		t.Fatalf("pid=%d", payloadPID(p))
	}
	// 校验前 5 个 int 与数组长度。
	for i, want := range []int32{11, 2, 3, 4, 5} {
		got := int32(binary.LittleEndian.Uint32(p[4+i*4:]))
		if got != want {
			t.Fatalf("1482 字段[%d]=%d want %d", i, got, want)
		}
	}
	if n := int32(binary.LittleEndian.Uint32(p[24:])); n != 4 {
		t.Fatalf("1482 数组长度=%d want 4", n)
	}
}
