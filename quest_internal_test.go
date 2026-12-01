package fs2server

import (
	"testing"
)

// quest_internal_test.go —— 斩妖任务接/交、经验升级、移动（M3/Task 7）。

func newQuestSession(t *testing.T, srv *Server) (*session, <-chan []byte) {
	t.Helper()
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100001, UMS: "tester", Name: "测试号", Icon: 10001,
		Level: 30, JIngjie: 2, School: 1,
		Exp: 0, ExpNext: 3700, SceneID: 1002, PosX: 483, PosY: 330,
	}
	sess.actor = &PlayerActor{UID: st.UID, State: st}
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

	// 488 接斩妖任务
	srv.HandleAcceptMission(sess, missionPayload(zhanmoTask))
	st := sess.actor.State
	if st.QuestID != zhanmoTask || st.ZhanmoNeed != 5 || st.ZhanmoKills != 0 {
		t.Fatalf("接任务状态错: %+v", st)
	}

	// 杀怪不足时交任务 -> 不完成
	srv.HandleFinishMission(sess, missionPayload(zhanmoTask))
	st = sess.actor.State
	if st.QuestID != zhanmoTask {
		t.Fatal("未杀够就交任务不应完成")
	}

	// 杀够 5 只后交任务 -> 470/469 + 经验 10000 -> 升级
	st.ZhanmoKills = 5
	srv.HandleFinishMission(sess, missionPayload(zhanmoTask))
	if st.QuestID != "" || st.ZhanmoKills != 0 {
		t.Fatalf("交任务后状态未清: %+v", st)
	}
	if st.Level <= 30 {
		t.Fatalf("应升级，实得 Lv%d", st.Level)
	}
	// ch 里至少有 470/469（不严格断言顺序，防止 NPC 推送干扰）
	seen := map[uint32]bool{}
	for i := 0; i < 20; i++ {
		select {
		case p := <-ch:
			seen[payloadPID(p)] = true
		default:
		}
	}
	if !seen[470] || !seen[469] {
		t.Fatalf("交任务应发 470/469，实得 %v", seen)
	}
}

func TestGrantExpMultiLevel(t *testing.T) {
	st := &PlayerState{UID: 1, Level: 30, ExpNext: 100, JIngjie: 2}
	sess := &session{s: NewServer(nil), actor: &PlayerActor{UID: 1, State: st}}
	GrantExp(sess, 350)
	// 100+100+100 = 300，升 3 级，余 50
	if st.Level != 33 || st.Exp != 50 {
		t.Fatalf("多级升级错: Lv%d exp=%d", st.Level, st.Exp)
	}
}

func TestMoveAndGoto(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := newQuestSession(t, srv)
	st := sess.actor.State

	// 37 单向：payload = [pid][pathLen][方向字节...][timestamp]
	// path 是「当前寻路方向序列」（真机恒 11 步），按净方向×step/n 缩放。
	// C++ 反编译权威方向表（fsrunner.exe 0xC82DE0）：RIGHT(8)=(+1,0), UP(7)=(0,+1), (4)=(+1,+1)
	// 3 步 [8,7,4] 净=(2,2)，step 默认 7 → (2*7/3, 2*7/3) = (104,104)。
	st.PosX, st.PosY = 100, 100
	p := append(le32t(37), le32t(3)...)
	p = append(p, 8, 7, 4)
	p = append(p, le32t(0)...)
	srv.HandleMove(sess, p, false)
	if st.PosX != 104 || st.PosY != 104 {
		t.Fatalf("37 缩放推算坐标错: 期望 (104,104), 实得 (%d,%d)", st.PosX, st.PosY)
	}
	// n=1 单方向包（转向瞬间）必须忽略，否则会多算一整格 step
	st.PosX, st.PosY = 100, 100
	p = append(le32t(37), le32t(1)...)
	p = append(p, 7)
	p = append(p, le32t(0)...)
	srv.HandleMove(sess, p, false)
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

	// 498 点地面：payload = [pid][i32 x][i32 y]，权威坐标，落库 + 回 494
	st.PosX, st.PosY = 100, 100
	p = append(le32t(498), le32t(700)...)
	p = append(p, le32t(800)...)
	srv.HandleMove(sess, p, true)
	if st.PosX != 700 || st.PosY != 800 {
		t.Fatalf("498 权威坐标未更新: 期望 (700,800), 实得 (%d,%d)", st.PosX, st.PosY)
	}
	got := <-ch
	if pid := payloadPID(got); pid != 494 {
		t.Fatalf("498 应回 494，实得 %d", pid)
	}

	// 498 越界坐标：忽略，坐标不变，但仍回 494
	st.PosX, st.PosY = 100, 100
	p = append(le32t(498), le32t(5000)...)
	p = append(p, le32t(800)...)
	srv.HandleMove(sess, p, true)
	if st.PosX != 100 || st.PosY != 100 {
		t.Fatalf("498 越界坐标不应改: (%d,%d)", st.PosX, st.PosY)
	}
	<-ch
}
