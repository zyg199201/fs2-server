package fs2server

import (
	"fs2server/internal/config"
	"testing"
	"time"
)

// movePayload 造一个 37 移动包的 payload：8 字节头 + n 个方向字节 + 4 字节尾。
func movePayload(dirs ...byte) []byte {
	p := make([]byte, 0, 12+len(dirs))
	p = append(p, 0, 0, 0, 0)               // pid 占位（HandleMove 传入时已剥掉）
	p = append(p, byte(len(dirs)), 0, 0, 0) // n
	p = append(p, dirs...)                  // 方向序列
	p = append(p, 0, 0, 0, 0)               // timestamp
	return p
}

// TestFlyIgnoresPathIntegration 飞行中不得用 37 方向序列积分位移。
//
// 根因（真机 2026-12-07 12:14 / 11:15 两次飞行卡死）：
// 飞行位移完全由客户端 fs.fmoveaction 用 get_fly_speed() 自主完成，
// 37 包只是稀疏的方向采样（日志实测：dt=1.55s 一次跳 21 格，
// 下一包又倒退 10 格）。服务端拿这些采样按速度积分，必然大幅抖动；
// 而这个抖出来的坐标会被 793/784 当作落地坐标下发，客户端 do_landing
// 的 char.force_to 把角色硬拉到不可走格，于是卡死。
//
// 正确做法：飞行中 st.PosX/PosY 只由 498 绝对坐标上报（⓪ 分支）维护，
// 37 一律不参与积分。
func TestFlyIgnoresPathIntegration(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 1, Name: "飞行者", SceneState: SceneState{SceneID: 1002, PosX: 474, PosY: 162}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, 474, 162)
	sess := &session{s: s, actor: a}
	s.registerSession(1, sess)

	// 进入飞行：FlySpeed=14
	st.FlySpeed = 14

	// 客户端发来一串"往回走"的方向（日志里出现过的倒退场景）
	before := [2]int32{st.PosX, st.PosY}
	payload := movePayload(6, 6, 6, 6, 6, 6) // 6 = LEFT，dx=-1
	s.Quest().HandleMove(sess, payload, false)

	if st.PosX != before[0] || st.PosY != before[1] {
		t.Fatalf("飞行中不应按 37 积分位移：(%d,%d) -> (%d,%d)",
			before[0], before[1], st.PosX, st.PosY)
	}
}

// TestWalkStillIntegratesPath 非飞行时 37 积分必须照旧工作（不能误伤走路）。
func TestWalkStillIntegratesPath(t *testing.T) {
	// 这个测试只验证 37 的积分，不该受真实阻挡图影响（(100,100) 在 1002 可能是墙）
	t.Setenv("FS2_BLOCK_DIR", t.TempDir())
	resetWalkCache()
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 2, Name: "走路者", SceneState: SceneState{SceneID: 1002, PosX: 100, PosY: 100}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, 100, 100)
	sess := &session{s: s, actor: a}
	s.registerSession(2, sess)

	// 非飞行：FlySpeed=0
	st.FlySpeed = 0

	// 第一包建立时间基准（dt=0 -> 按 1 秒计），warn：首包会走 1 秒
	payload := movePayload(8, 8, 8, 8) // 8 = RIGHT
	s.Quest().HandleMove(sess, payload, false)
	if st.PosX <= 100 {
		t.Fatalf("走路时 37 应积分位移，PosX 仍为 %d", st.PosX)
	}

	// 第二包：真实 dt
	time.Sleep(10 * time.Millisecond)
	s.Quest().HandleMove(sess, payload, false)
	if st.PosX <= 100 {
		t.Fatalf("走路第二包仍应积分，PosX=%d", st.PosX)
	}
}

// TestFlyPosFromAbsoluteReport 飞行中 498 绝对坐标上报必须被采纳为权威位置。
func TestFlyPosFromAbsoluteReport(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()

	st := &PlayerState{UID: 3, Name: "飞行者", SceneState: SceneState{SceneID: 1002, PosX: 400, PosY: 150}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, 400, 150)
	sess := &session{s: s, actor: a}
	s.registerSession(3, sess)
	st.FlySpeed = 14

	// 498 target = 10亿 + x*10000 + y
	// payload 布局与 HandleMove 的读取口径一致：offset 4 是 target。
	target := int32(1000000000) + 474*10000 + 162
	payload := make([]byte, 8)
	putI32LE(payload, 0, 498) // pid（HandleMove 已由调用方剥离，这里只为凑长度）
	putI32LE(payload, 4, target)
	// reply=true 才是 498（goto_position）；reply=false 是 37 移动路径。
	s.Quest().HandleMove(sess, payload, true)

	if st.PosX != 474 || st.PosY != 162 {
		t.Fatalf("飞行中 498 绝对坐标应被采纳，实际 (%d,%d)", st.PosX, st.PosY)
	}
}

func putI32LE(b []byte, off int, v int32) {
	b[off] = byte(v)
	b[off+1] = byte(v >> 8)
	b[off+2] = byte(v >> 16)
	b[off+3] = byte(v >> 24)
}
